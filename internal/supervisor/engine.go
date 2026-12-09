// engine.go — 监管引擎：workers 表、差量调谐（指纹两档）、孤儿认领初始化、
// 事件/台账落库、启停编排（拓扑拉起 / 逆序停止传播）。
package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/logx"
	"github.com/jiwei-cairn/cairn-platform/internal/runtime"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	"gorm.io/gorm"
)

type Engine struct {
	mu      sync.Mutex
	rt      runtime.Runtime
	db      *gorm.DB
	workers map[int]*worker
	defs    map[int]store.Service
	graph   *Graph
	closed  bool

	// OnRunning 服务进入 running 态时的回调（serviceID, name）。
	// 用途（P1-2）：api 层订阅启动验证通过事件，固化 lastgood 配置快照。
	// 依赖方向：supervisor 不懂配置文件——钩子由 adapt 装配注入。
	// 可为 nil（测试形态）；回调 panic 或阻塞不影响状态迁移（异步调用）。
	OnRunning func(serviceID int, name string)

	// stats 进程指标环形缓冲注册表（P1-1：详情页 sparkline 数据源）。
	// worker 采集差分时写入，api.StatsSource 经 Engine.StatsSeries 读取。
	stats *statsRegistry
}

// NewEngine 构造引擎（不启动；Init 完成装配与拉起）。
func NewEngine(rt runtime.Runtime, db *gorm.DB) *Engine {
	return &Engine{
		rt:      rt,
		db:      db,
		workers: make(map[int]*worker),
		defs:    make(map[int]store.Service),
		graph:   BuildGraph(nil),
		stats:   newStatsRegistry(),
	}
}

// StatsSeries 返回服务的 CPU/内存采样序列（P1-1：api.StatsSource 消费）。
// 服务无数据（从未 running）返回 nil。
func (e *Engine) StatsSeries(serviceID int) (cpu, mem []int, ok bool) {
	e.mu.Lock()
	r, has := e.stats.rings[serviceID]
	e.mu.Unlock()
	if !has {
		return nil, nil, false
	}
	cpu, mem = r.cpuSeries(), r.memSeries()
	return cpu, mem, len(cpu) > 0
}

// StatsDrop 服务移除时清缓冲（防泄漏；由 RemoveUnit 路径调用）。
func (e *Engine) StatsDrop(serviceID int) {
	e.stats.drop(serviceID)
}

// notifyRunning 触发 OnRunning 钩子（异步，不阻塞迁移路径）。
// 必须在持锁段外调用：回调经 api 层会走 DB/文件 IO。
func (e *Engine) notifyRunning(serviceID int, name string) {
	if e.OnRunning == nil {
		return
	}
	fn, id, n := e.OnRunning, serviceID, name
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logx.Module("supervisor").Warn("OnRunning 回调 panic（已吞并，不影响监管）", "id", id, "panic", r)
			}
		}()
		fn(id, n)
	}()
}

// Init 平台启动装配：登记期望态 → 认领对齐（孤儿零中断）→ 启动 workers →
// 自启服务按优先级依次拉起 → 订阅退出事件分发。
//
// 平台进程重启和设备上电都走这里。多个开机自启的服务不再同时抢跑：
// 优先级数值小的先启动，进入运行（或这次启动已经失败）后再拉起下一个。
func (e *Engine) Init() {
	var defs []store.Service
	e.db.Order("priority asc, id asc").Find(&defs)

	e.mu.Lock()
	for _, def := range defs {
		_ = e.rt.EnsureUnit(toUnitDef(def))
		row := e.loadRuntime(def.ID)
		w := newWorker(e, def, row)
		e.workers[def.ID] = w
		e.defs[def.ID] = def
	}
	e.rebuildGraphLocked(defs)
	workers := make(map[int]*worker, len(e.workers))
	for k, w := range e.workers {
		workers[k] = w
	}
	e.mu.Unlock()

	// 认领：平台崩溃存活孤儿 → running 零中断对齐（不追认历史、只对齐现状）。
	adopted := make(map[int]bool)
	ad, canAdopt := e.rt.(runtime.Adopter)
	for _, def := range defs {
		if !def.Enabled || !canAdopt {
			continue
		}
		if ad.Adopt(toUnitDef(def)) {
			adopted[def.ID] = true
			if w := e.workerByID(def.ID); w != nil {
				w.markAdopted()
			}
		}
	}
	// worker 循环启动。
	for _, w := range workers {
		w.start()
	}
	// 退出事件分发（事件驱动感知；通道关闭即退出）。
	if ew, ok := e.rt.(runtime.ExitWatcher); ok {
		go e.dispatch(ew)
	}
	// 自启拉起放在后台：按优先级一个一个来，不挡住管理端口对外服务。
	go e.launchByPriority(defs, adopted)
	logx.Module("supervisor").Info("监管引擎已启动",
		"services", len(defs), "adopted", len(adopted))
}

// launchByPriority 按优先级依次拉起开机自启的服务。认领到的孤儿已经在跑，跳过。
// 数值相同则按服务 id 先后，顺序稳定。
func (e *Engine) launchByPriority(defs []store.Service, adopted map[int]bool) {
	batch := make([]store.Service, 0, len(defs))
	for _, def := range defs {
		if def.Enabled && def.AutoStart && !adopted[def.ID] {
			batch = append(batch, def)
		}
	}
	sort.Slice(batch, func(i, j int) bool {
		if batch[i].Priority != batch[j].Priority {
			return batch[i].Priority < batch[j].Priority
		}
		return batch[i].ID < batch[j].ID
	})
	for i, def := range batch {
		if e.isClosed() {
			return
		}
		w := e.workerByID(def.ID)
		if w == nil || !w.send(workerCmd{kind: cmdStart}) {
			logx.Module("supervisor").Warn("按优先级启动未能发出",
				"id", def.ID, "name", def.Name, "priority", def.Priority)
			continue
		}
		logx.Module("supervisor").Info("按优先级启动",
			"id", def.ID, "name", def.Name, "priority", def.Priority,
			"order", i+1, "total", len(batch))
		if i == len(batch)-1 {
			return
		}
		e.waitBootStage(def)
	}
}

// waitBootStage 等当前服务离开本次启动，再允许拉起优先级更靠后的服务。
// 进入运行或降级视为已经拉起；启动失败、退避或超过该服务自己的启动时限则继续后面的，
// 避免一个服务把整组卡住。平台正在关闭时立即返回。
//
// 服务收到启动指令后会先进 waiting 做依赖检查：依赖已就绪的紧接着就进入
// starting，这里照常等它；停在 waiting 是因为依赖没就绪的，它等的依赖可能排在
// 本次启动序列的后面，在这里等它就是让两者互相等待，直到超时。这种情况放行
// 后面的服务，它会在依赖运行后由对账循环自动继续启动。
func (e *Engine) waitBootStage(def store.Service) {
	budget := bootBudget(ParsePolicy(def))
	deadline := time.Now().Add(budget)
	for {
		if e.isClosed() {
			return
		}
		w := e.workerByID(def.ID)
		if w == nil {
			return
		}
		switch State(w.snapshot().State) {
		case StateStarting:
			// 正在启动：等它出结果。
		case StateRunning, StateDegraded, StateBackoff, StateFailed:
			return
		case StateWaiting:
			if !e.depsReady(def.ID) {
				return // 在等一个还没启动的依赖：不挡后面的服务
			}
		case StateStopped, StateStopping:
			// 尚未处理到启动指令（指令刚发出，状态还是 stopped）：继续等它进入启动。
		}
		if time.Now().After(deadline) {
			logx.Module("supervisor").Warn("按优先级启动等待超时，继续下一个",
				"id", def.ID, "name", def.Name, "budget", budget.String())
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// bootBudget 单个服务在启动序列里最多占用的时间，与 worker 的启动验证超时一致。
func bootBudget(p Policy) time.Duration {
	d := time.Duration(p.IntervalSec+p.ReadyHoldSec+p.TimeoutSec)*time.Second + startTimeoutPad
	if d < 15*time.Second {
		d = 15 * time.Second
	}
	return d
}

func (e *Engine) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

func (e *Engine) dispatch(ew runtime.ExitWatcher) {
	for ev := range ew.Exits() {
		if w := e.workerByID(ev.ServiceID); w != nil {
			if !w.send(workerCmd{kind: cmdExit, ev: &ev}) {
				logx.Module("supervisor").Warn("退出事件投递失败（worker 忙）",
					"id", ev.ServiceID, "exit", ev.ExitCode)
			}
		}
	}
}

// SyncFromDB 读取全量期望态并差量调谐（API 保存/安装/删除后由
// main 的 defsHook 异步触发）。
func (e *Engine) SyncFromDB() {
	var defs []store.Service
	e.db.Order("priority asc, id asc").Find(&defs)
	e.Apply(defs)
}

func (e *Engine) workerByID(id int) *worker {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.workers[id]
}

// ── Engine 接口实现（main 装配 + facade 适配） ───────────

// Apply 差量调谐：期望态变更后按指纹两档决策（架构 §1.4）——
// unitFingerprint 变 → 更新登记，运行中则重启；监管参数变 → 仅热更新 worker。
func (e *Engine) Apply(services []store.Service) {
	e.mu.Lock()
	type action struct {
		add     *store.Service
		update  *store.Service
		restart bool
		remove  int
	}
	var acts []action
	newIDs := make(map[int]bool, len(services))
	for i := range services {
		newIDs[services[i].ID] = true
	}
	for id := range e.workers {
		if !newIDs[id] {
			acts = append(acts, action{remove: id})
		}
	}
	for i := range services {
		def := services[i]
		old, ok := e.defs[def.ID]
		if !ok {
			d := def
			acts = append(acts, action{add: &d})
			continue
		}
		restart := UnitFingerprint(old) != UnitFingerprint(def)
		changed := restart || SuperviseFingerprint(old) != SuperviseFingerprint(def) || old.Name != def.Name
		if changed {
			d := def
			acts = append(acts, action{update: &d, restart: restart})
		}
	}
	// 删除前按旧图快照依赖方停止顺序：重建图后依赖边会被当作悬空引用丢弃，
	// 依赖方将不再被停——这是删除服务前停其依赖方的唯一可靠时机。
	stopOrders := make(map[int][]int)
	for _, a := range acts {
		if a.remove != 0 {
			stopOrders[a.remove] = stopOrderForGraph(e.graph, a.remove, services)
		}
	}
	// 先在锁内更新 defs/graph 快照（worker 增删在锁外执行后回写）。
	var removed []*worker
	for _, a := range acts {
		if a.remove != 0 {
			if w := e.workers[a.remove]; w != nil {
				removed = append(removed, w)
			}
			delete(e.workers, a.remove)
			delete(e.defs, a.remove)
		}
	}
	var added []*worker
	for _, a := range acts {
		if a.add != nil {
			_ = e.rt.EnsureUnit(toUnitDef(*a.add))
			w := newWorker(e, *a.add, e.loadRuntime(a.add.ID))
			e.workers[a.add.ID] = w
			e.defs[a.add.ID] = *a.add
			added = append(added, w)
		}
	}
	for _, a := range acts {
		if a.update != nil {
			e.defs[a.update.ID] = *a.update
		}
	}
	e.rebuildGraphLocked(nil) // 用 e.defs 重建
	updates := acts
	e.mu.Unlock()

	// 锁外执行 worker 侧动作。
	for _, w := range removed {
		for _, x := range stopOrders[w.id] {
			if dw := e.workerByID(x); dw != nil {
				dw.send(workerCmd{kind: cmdStop})
			}
		}
		w.send(workerCmd{kind: cmdDispose})
		_ = e.rt.RemoveUnit(unitKey(w.id))
		e.StatsDrop(w.id) // P1-1：清指标缓冲防泄漏
		e.event("info", "stop", w.id, w.defName(), "服务已删除，移除监管")
	}
	for _, w := range added {
		w.start()
		if d := e.defByID(w.id); d != nil && d.Enabled && d.AutoStart {
			w.send(workerCmd{kind: cmdStart})
		}
		e.event("info", "start", w.id, w.defName(), "服务定义新增，已纳入监管")
	}
	for _, a := range updates {
		if a.update == nil {
			continue
		}
		w := e.workerByID(a.update.ID)
		if w == nil {
			continue
		}
		w.send(workerCmd{kind: cmdUpdateDef, def: a.update})
		_ = e.rt.EnsureUnit(toUnitDef(*a.update))
		if a.restart {
			if snap := w.snapshot(); snap.State == string(StateRunning) || snap.State == string(StateDegraded) {
				if !a.update.Enabled {
					// 取消纳管：语义是"停"，不是"重启"。指纹含 enabled，
					// 若按 restart 处理会把刚禁用的服务重新拉起（doStart 已有
					// Enabled 门控兜底，这里仍显式走停止以免出现无谓的 stop 事件）。
					w.send(workerCmd{kind: cmdStop})
					e.event("info", "stop", a.update.ID, a.update.Name, "已取消纳管，停止运行")
				} else {
					w.send(workerCmd{kind: cmdRestart})
					e.event("info", "restart", a.update.ID, a.update.Name,
						"unitFingerprint 变化（exePath/args/env 等），重启生效")
				}
			}
		}
	}
}

// Start 手动启动（依赖门控后进入 starting）。
func (e *Engine) Start(id int) bool {
	w := e.workerByID(id)
	return w != nil && w.send(workerCmd{kind: cmdStart})
}

// Stop 手动停止：先停依赖方（逆序传播），最后停目标。
func (e *Engine) Stop(id int) bool {
	ok := true
	for _, x := range e.stopOrderFor(id) {
		if w := e.workerByID(x); w != nil {
			if !w.send(workerCmd{kind: cmdStop}) {
				ok = false
			}
		}
	}
	return ok
}

// Restart 手动重启（仅自身；依赖门控只作用于启动路径）。
func (e *Engine) Restart(id int) bool {
	w := e.workerByID(id)
	return w != nil && w.send(workerCmd{kind: cmdRestart})
}

// StopAll 优雅退出：全量逆拓扑序停止（main 关闭链调用）。
func (e *Engine) StopAll() {
	e.mu.Lock()
	var defs []store.Service
	for _, d := range e.defs {
		defs = append(defs, d)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Priority < defs[j].Priority })
	e.mu.Unlock()
	order := e.graph.TopoOrder(defs)
	for i := len(order) - 1; i >= 0; i-- {
		if w := e.workerByID(order[i]); w != nil {
			w.send(workerCmd{kind: cmdStop})
		}
	}
}

// Close 停止引擎：逆序停被管服务 → 等待全部停止完成（带超时） → 关 runtime。
func (e *Engine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	// 收集全部 worker 的 stopDone 通道（停止前快照，防 StopAll 期间增删）。
	workers := make([]*worker, 0, len(e.workers))
	for _, w := range e.workers {
		workers = append(workers, w)
	}
	e.mu.Unlock()

	e.StopAll()

	// 等待全部 worker 停止完成（总超时 15s = stopGrace 10s + killGrace 3s + 余量）。
	deadline := time.After(15 * time.Second)
	for _, w := range workers {
		select {
		case <-w.stopDoneCh():
			// 该 worker 已停止
		case <-deadline:
			logx.Module("supervisor").Warn("等待服务停止超时，强制退出", "id", w.id, "name", w.defName())
			// 不能就这么退出：这些服务进程会继续运行，下次启动被原样接回，
			// 包括用户已手动停掉的。退出前把它们全部强制结束。
			e.rt.KillAll()
			goto done
		}
	}
done:
	e.rt.Close()
}

// ── 快照与辅助（facade 适配器消费） ─────────────────────

// Snapshot 单服务快照。
func (e *Engine) Snapshot(id int) (Snap, bool) {
	w := e.workerByID(id)
	if w == nil {
		return Snap{State: string(StateStopped)}, false
	}
	return w.snapshot(), true
}

// Snapshots 全部服务快照。
func (e *Engine) Snapshots() map[int]Snap {
	e.mu.Lock()
	ids := make([]int, 0, len(e.workers))
	for id := range e.workers {
		ids = append(ids, id)
	}
	e.mu.Unlock()
	out := make(map[int]Snap, len(ids))
	for _, id := range ids {
		if w := e.workerByID(id); w != nil {
			out[id] = w.snapshot()
		}
	}
	return out
}

// depsReady 依赖就绪查询（仅 running 视为就绪；M1 保守口径）。
func (e *Engine) depsReady(id int) bool {
	e.mu.Lock()
	g := e.graph
	e.mu.Unlock()
	return g.Ready(id, func(dep int) bool {
		w := e.workerByID(dep)
		if w == nil {
			return false
		}
		s := w.snapshot()
		return s.State == string(StateRunning)
	})
}

// depNames 依赖名列表（事件文案用）。
func (e *Engine) depNames(id int) []string {
	e.mu.Lock()
	g := e.graph
	defs := e.defs
	e.mu.Unlock()
	var names []string
	for _, dep := range g.Deps(id) {
		if d, ok := defs[dep]; ok {
			names = append(names, d.Name)
		} else {
			names = append(names, fmt.Sprintf("#%d", dep))
		}
	}
	return names
}

// stopOrderFor 停止顺序：依赖方闭包（下游先停）+ 目标最后。
func (e *Engine) stopOrderFor(id int) []int {
	e.mu.Lock()
	g := e.graph
	var defs []store.Service
	for _, d := range e.defs {
		defs = append(defs, d)
	}
	e.mu.Unlock()
	return append(stopOrderForGraph(g, id, defs), id)
}

// stopOrderForGraph 用指定图与定义计算依赖方停止顺序（逆拓扑序，不含目标本身）。
// 供 Apply 删除服务时在旧图上快照——重建后依赖边会被当作悬空引用丢弃，
// 依赖方将不再被停。
func stopOrderForGraph(g *Graph, id int, defs []store.Service) []int {
	closure := map[int]bool{id: true}
	for _, x := range g.DependentsClosure(id) {
		closure[x] = true
	}
	var order []int
	topo := g.TopoOrder(defs)
	for i := len(topo) - 1; i >= 0; i-- {
		if closure[topo[i]] && topo[i] != id {
			order = append(order, topo[i])
		}
	}
	return order
}

func (e *Engine) defByID(id int) *store.Service {
	e.mu.Lock()
	defer e.mu.Unlock()
	if d, ok := e.defs[id]; ok {
		return &d
	}
	return nil
}

func (e *Engine) rebuildGraphLocked(defs []store.Service) {
	if defs == nil {
		for _, d := range e.defs {
			defs = append(defs, d)
		}
	}
	e.graph = BuildGraph(defs)
}

// ── 事件与台账落库 ─────────────────────────────────────

func (e *Engine) event(level, typ string, svcID int, name, msg string) {
	if name == "" {
		if d := e.defByID(svcID); d != nil {
			name = d.Name
		}
	}
	logx.Module("supervisor").Log(context.Background(), slogLevel(level), msg,
		"id", svcID, "service", name, "type", typ)
	e.db.Create(&store.EventLog{
		Type: typ, Level: level, ServiceID: svcID, ServiceName: name, Message: msg,
		CreatedAt: time.Now(),
	})
}

// slogLevel 事件 level → slog 级别（failed=error、backoff/degraded=warn、其余 info）。
func slogLevel(level string) slog.Level {
	switch level {
	case "error":
		return slog.LevelError
	case "warn":
		return slog.LevelWarn
	default:
		return slog.LevelInfo
	}
}

func (e *Engine) saveRuntime(row store.ServiceRuntime) {
	// ServiceID 唯一索引 upsert：查现存主键回填，避免 Save 走 Insert 撞唯一约束。
	var exist store.ServiceRuntime
	if err := e.db.First(&exist, "service_id = ?", row.ServiceID).Error; err == nil {
		row.ID = exist.ID
	}
	if err := e.db.Save(&row).Error; err != nil {
		logx.Module("supervisor").Warn("运行台账落库失败", "serviceId", row.ServiceID, "err", err)
	}
}

func (e *Engine) loadRuntime(svcID int) store.ServiceRuntime {
	var row store.ServiceRuntime
	if err := e.db.First(&row, "service_id = ?", svcID).Error; err != nil {
		row = store.ServiceRuntime{
			ServiceID: svcID, State: string(StateStopped),
			StartedAt: time.Now(), HealthState: "n/a",
		}
		e.db.Create(&row)
	}
	return row
}

// toUnitDef Service 定义 → runtime 期望态。
func toUnitDef(def store.Service) runtime.UnitDef {
	var args []string
	_ = json.Unmarshal(def.Args, &args)
	env := map[string]string{}
	_ = json.Unmarshal(def.Env, &env)
	return runtime.UnitDef{
		ServiceID: def.ID, Name: def.Name,
		ExePath: def.ExePath, Args: args, WorkDir: def.WorkDir, Env: env,
		AutoStart: def.AutoStart, Enabled: def.Enabled,
		LogPolicy: []byte(def.LogPolicy),
	}
}

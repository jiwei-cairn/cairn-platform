package supervisor

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/runtime"
	"github.com/jiwei-cairn/cairn-platform/internal/store"
)

// fakeRuntime 是状态机测试用的进程管理器：可设定「停止失败」，
// 可手动触发退出事件，记录调用次数。
type startMark struct {
	name string
	at   time.Time
}

type fakeRuntime struct {
	mu        sync.Mutex
	running   map[string]bool
	stopFails bool
	stopGate  chan struct{} // 非 nil 时 Stop 阻塞到它关闭（模拟真实停止耗时）
	exits     chan runtime.UnitExit
	starts    int
	killAll   int
	stops     int
	startLog  []startMark
	adopt     map[string]bool // 按服务名认领，模拟平台重启后进程仍在
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{running: map[string]bool{}, exits: make(chan runtime.UnitExit, 64)}
}

func (f *fakeRuntime) EnsureUnit(def runtime.UnitDef) error { return nil }
func (f *fakeRuntime) RemoveUnit(name string) error {
	f.mu.Lock()
	delete(f.running, name)
	f.mu.Unlock()
	return nil
}
func (f *fakeRuntime) Start(name string, _ time.Duration) error {
	f.mu.Lock()
	f.running[name] = true
	f.starts++
	f.startLog = append(f.startLog, startMark{name: name, at: time.Now()})
	f.mu.Unlock()
	return nil
}

func (f *fakeRuntime) Adopt(def runtime.UnitDef) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.adopt[def.Name]
}

func (f *fakeRuntime) startMarks() []startMark {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]startMark, len(f.startLog))
	copy(out, f.startLog)
	return out
}
func (f *fakeRuntime) Stop(name string, _ time.Duration) error {
	f.mu.Lock()
	f.stops++
	gate := f.stopGate
	if f.stopFails {
		f.mu.Unlock()
		return errors.New("kill: permission denied")
	}
	delete(f.running, name)
	f.mu.Unlock()
	// 模拟真实的停止耗时：进程退出后仍要等宽限期/收尾，期间 worker 循环被占住。
	if gate != nil {
		<-gate
	}
	return nil
}
func (f *fakeRuntime) Status(name string) (runtime.UnitStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running[name] {
		return runtime.UnitStatus{Name: name, State: runtime.UnitRunning, MainPID: 4242}, nil
	}
	return runtime.UnitStatus{Name: name, State: runtime.UnitNotFound}, nil
}
func (f *fakeRuntime) Close() {}

// KillAll 记录「退出前强制结束全部」被调用（runtime.Runtime 接口要求）。
func (f *fakeRuntime) KillAll() {
	f.mu.Lock()
	f.killAll++
	f.running = map[string]bool{}
	f.mu.Unlock()
}

// Exits 实现 runtime.ExitWatcher：监管引擎从这里接收进程退出事件。
func (f *fakeRuntime) Exits() <-chan runtime.UnitExit { return f.exits }

func (f *fakeRuntime) counts() (starts, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts, f.stops
}

// exit 人为投递一次「进程已退出」事件。
func (f *fakeRuntime) exit(id int) {
	f.exits <- runtime.UnitExit{ServiceID: id, Name: runtime.UnitKeyFor(id), ExitCode: 1}
}

// newTestEngine 构造只有一个服务的引擎，事件与台账落临时 SQLite。
func newTestEngine(t *testing.T, rt *fakeRuntime, def store.Service) *Engine {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "cairn.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	e := NewEngine(rt, db)
	def.Enabled = true
	def.Name = "svc"
	if def.RestartPolicy == nil {
		def.RestartPolicy = []byte(`{"mode":"backoff"}`)
	}
	// 稳保持期取最小值 1s（无法设 0）：启动只需等 1s 稳定 + 一个对账周期。
	if def.HealthCheck == nil {
		def.HealthCheck = []byte(`{"type":"none","readyHoldSec":1}`)
	}
	row := store.ServiceRuntime{}
	w := newWorker(e, def, row)
	e.mu.Lock()
	e.workers[def.ID] = w
	e.defs[def.ID] = def
	e.rebuildGraphLocked([]store.Service{def})
	e.mu.Unlock()
	w.start()
	go e.dispatch(rt)
	t.Cleanup(func() { e.Close() })
	return e
}

func waitState(t *testing.T, e *Engine, id int, want State) {
	t.Helper()
	// 启动要经过「稳定保持期」（默认 5s）+ 对账周期（2s），等待上限放宽到 15s。
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if snap, ok := e.Snapshot(id); ok && State(snap.State) == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	snap, _ := e.Snapshot(id)
	t.Fatalf("等待状态 %s 超时，当前 %s", want, snap.State)
}

// TestStopRetriesAfterFailedStop 停止失败进入 failed 后，再次停止仍须真正去结束进程。
func TestStopRetriesAfterFailedStop(t *testing.T) {
	rt := newFakeRuntime()
	rt.stopFails = true
	e := newTestEngine(t, rt, store.Service{ID: 1})

	if !e.Start(1) {
		t.Fatal("启动请求应被受理")
	}
	waitState(t, e, 1, StateRunning)

	if !e.Stop(1) {
		t.Fatal("停止请求应被受理")
	}
	waitState(t, e, 1, StateFailed)
	if _, stops := rt.counts(); stops != 1 {
		t.Fatalf("第一次停止应调用一次，得到 %d", stops)
	}

	// 权限问题已解决：第二次停止必须再次尝试结束进程，并最终停掉。
	rt.mu.Lock()
	rt.stopFails = false
	rt.mu.Unlock()
	if !e.Stop(1) {
		t.Fatal("第二次停止请求应被受理")
	}
	waitState(t, e, 1, StateStopped)
	if _, stops := rt.counts(); stops != 2 {
		t.Fatalf("failed 态的停止请求必须再次调用结束进程，得到总调用数 %d", stops)
	}
}

// TestStartAfterStopRelaunches 先停后起的两种路径都必须把进程重新拉起：
// 升级流程（Stop → 等停止完成 → Start）与重启指令（停止后紧接启动）。
// 守卫的是 doStart 对「运行中/停止中」的早退判断：启动一旦落在停止完成之前，
// 就会被当作「已在运行」吞掉，表现为升级成功但服务没起来。
func TestStartAfterStopRelaunches(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stops int
		fire  func(e *Engine)
	}{
		{"升级流程：先停再起", 1, func(e *Engine) { e.Stop(1); e.Start(1) }},
		{"重启指令", 1, func(e *Engine) { e.Restart(1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newFakeRuntime()
			e := newTestEngine(t, rt, store.Service{ID: 1})
			if !e.Start(1) {
				t.Fatal("启动请求应被受理")
			}
			waitState(t, e, 1, StateRunning)
			tc.fire(e)

			deadline := time.Now().Add(15 * time.Second)
			var starts, stops int
			for time.Now().Before(deadline) {
				starts, stops = rt.counts()
				if starts >= 2 {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if starts < 2 || stops != tc.stops {
				t.Fatalf("应停止 %d 次并再次启动，得到启动 %d 次、停止 %d 次", tc.stops, starts, stops)
			}
			waitState(t, e, 1, StateRunning)
		})
	}
}

// TestFuseCounterResetsAfterSuccessfulStart 服务成功运行后，连续失败计数从零重新算。
// 不清零的话，稳定运行很久后的一次偶发崩溃会按历史累计次数退避或触发熔断。
func TestFuseCounterResetsAfterSuccessfulStart(t *testing.T) {
	rt := newFakeRuntime()
	// 熔断上限 3 次：连续失败 3 次进入 failed。退避间隔取最小，让测试跑得快。
	pol := `{"mode":"backoff","maxRetries":3,"backoffBase":1,"backoffMax":2}`
	e := newTestEngine(t, rt, store.Service{ID: 1, RestartPolicy: []byte(pol)})

	waitForState := func(want State) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if s, _ := e.Snapshot(1); State(s.State) == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		s, _ := e.Snapshot(1)
		t.Fatalf("等待状态 %s 超时，当前 %s", want, s.State)
	}
	failures := func() int { s, _ := e.Snapshot(1); return s.ConsecutiveFailures }

	// 只手动启动一次：手动启动带「重置计数」语义，之后由退避到期自动重试，
	// 计数才会真实累加。
	if !e.Start(1) {
		t.Fatal("启动请求应被受理")
	}
	for i := 1; i <= 2; i++ {
		waitForState(StateStarting)
		rt.exit(1)
		waitForState(StateBackoff)
		if got := failures(); got != i {
			t.Fatalf("第 %d 次失败后连续失败计数应为 %d，得到 %d", i, i, got)
		}
	}

	// 退避到期后的自动重试成功并进入运行：计数应清零。
	waitForState(StateRunning)
	if got := failures(); got != 0 {
		t.Fatalf("成功运行后连续失败计数应为 0，得到 %d", got)
	}

	// 运行中崩溃一次：按第 1 次失败计算，而不是第 3 次（否则会直接熔断）。
	rt.exit(1)
	waitForState(StateBackoff)
	if got := failures(); got != 1 {
		t.Fatalf("成功运行后的首次崩溃应计为第 1 次，得到 %d", got)
	}
}

// TestCloseKillsServicesThatFailToStop 退出时停止未在限时内完成，必须强制结束进程，
// 否则这些服务会继续运行并在下次启动时被原样接回。
func TestCloseKillsServicesThatFailToStop(t *testing.T) {
	rt := newFakeRuntime()
	rt.stopFails = true
	e := newTestEngine(t, rt, store.Service{ID: 1})
	if !e.Start(1) {
		t.Fatal("启动请求应被受理")
	}
	waitState(t, e, 1, StateRunning)

	// 直接关闭引擎：停止失败（权限不足）时进程还活着，退出流程不能把它当成
	// 「已停止」放行，必须等到超时后强制结束。
	e.Close()

	time.Sleep(200 * time.Millisecond)
	rt.mu.Lock()
	killed := rt.killAll
	alive := len(rt.running)
	rt.mu.Unlock()
	if killed != 1 {
		t.Fatalf("停止失败的服务应被强制结束，KillAll 调用 %d 次", killed)
	}
	if alive != 0 {
		t.Fatalf("强制结束后不应残留运行中的进程，得到 %d 个", alive)
	}
}

// TestStartTimeoutStopsProcess 启动验证超时后必须结束这次没验证通过的进程。
// 不结束的话进程会一直在后台运行，每次重试都在验证同一个进程。
func TestStartTimeoutStopsProcess(t *testing.T) {
	rt := newFakeRuntime()
	// 探针类型写错：每次探测都失败，必然启动验证超时。缩短时限（间隔1 + 稳定1 + 超时1 + 余量10 = 13 秒）。
	e := newTestEngine(t, rt, store.Service{ID: 1,
		RestartPolicy: []byte(`{"mode":"backoff","backoffBase":1,"backoffMax":1,"maxRetries":2}`),
		HealthCheck:   []byte(`{"type":"bogus","intervalSec":1,"timeoutSec":1,"readyHoldSec":1}`)})

	if !e.Start(1) {
		t.Fatal("启动请求应被受理")
	}
	waitState(t, e, 1, StateStarting)

	// 等到超时裁决（最多 20 秒），然后检查进程是否被结束。
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if _, stops := rt.counts(); stops > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, stops := rt.counts(); stops == 0 {
		s, _ := e.Snapshot(1)
		t.Fatalf("启动验证超时后应结束进程，停止次数仍为 0（当前状态 %s）", s.State)
	}
}

// TestAdoptedServiceIsAwaitedOnShutdown 认领到的服务在退出平台时必须被等待：
// 停止完成信号要在认领时重新打开，否则退出流程把它当成已停止而直接放行。
func TestAdoptedServiceIsAwaitedOnShutdown(t *testing.T) {
	rt := newFakeRuntime()
	e := newTestEngine(t, rt, store.Service{ID: 1})
	w := e.workerByID(1)

	// 未启动时：信号是已关闭状态，表示没有进程需要等。
	select {
	case <-w.stopDoneCh():
	default:
		t.Fatal("未启动时停止完成信号应是已关闭状态")
	}
	w.markAdopted()
	// 认领后：有进程在运行，信号必须是打开的，退出流程才会等它停完。
	select {
	case <-w.stopDoneCh():
		t.Fatal("认领后停止完成信号不应是已关闭状态")
	default:
	}
}

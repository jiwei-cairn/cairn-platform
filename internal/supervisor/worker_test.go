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
type fakeRuntime struct {
	mu        sync.Mutex
	running   map[string]bool
	stopFails bool
	stopGate  chan struct{} // 非 nil 时 Stop 阻塞到它关闭（模拟真实停止耗时）
	exits     chan runtime.UnitExit
	starts    int
	stops     int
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
	f.mu.Unlock()
	return nil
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

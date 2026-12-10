package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/jiwei-cairn/cairn-platform/internal/store"
)

// stubSupervisor 是删除流程测试用的监管器：按脚本返回状态，记录停止调用。
type stubSupervisor struct {
	state  string
	stops  int
	onStop func() // 停止后的状态变化（测试里用来模拟「停不掉」或「停掉」）
	// states 按服务编号返回各自的状态；没登记的服务用 state。
	states []idState
}

type idState struct {
	id    int
	state string
}

func (p *stubSupervisor) Start(int) bool   { return true }
func (p *stubSupervisor) Restart(int) bool { return true }
func (p *stubSupervisor) States() map[int]RunState {
	out := map[int]RunState{}
	for _, s := range p.states {
		out[s.id] = RunState{State: s.state}
	}
	return out
}
func (p *stubSupervisor) State(id int) (RunState, bool) {
	for _, s := range p.states {
		if s.id == id {
			return RunState{State: s.state}, true
		}
	}
	return RunState{State: p.state}, true
}
func (p *stubSupervisor) Stop(id int) bool {
	p.stops++
	if p.onStop != nil {
		p.onStop()
	}
	return true
}

func (p *stubSupervisor) OnDefsSaved(store.Service) {}
func (p *stubSupervisor) OnDefsDeleted(int, string) {}

// seedService 建一个服务记录并在安装目录下放一个文件（模拟已安装产物）。
func seedService(t *testing.T, s *Server, id int) string {
	t.Helper()
	def := store.Service{ID: id, Name: "demo-svc", Version: "1.0.0", Enabled: true}
	if err := s.DB.Create(&def).Error; err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.installRoot(), def.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir // 实际创建并被检查的目录
}

func callDelete(t *testing.T, s *Server, id int) *httptest.ResponseRecorder {
	t.Helper()
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.Itoa(id))
	req := httptest.NewRequest(http.MethodDelete, "/api/services/"+strconv.Itoa(id), nil)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	s.DeleteService(w, req)
	return w
}

func serviceExists(s *Server, id int) bool {
	var n int64
	s.DB.Model(&store.Service{}).Where("id = ?", id).Count(&n)
	return n > 0
}

// TestDeleteServiceRefusedWhenProcessWillNotStop 进程停不掉时拒绝删除：记录和安装目录都保留。
func TestDeleteServiceRefusedWhenProcessWillNotStop(t *testing.T) {
	s := newTestServer(t)
	bin := seedService(t, s, 7)
	svc := &stubSupervisor{state: "running"}
	svc.onStop = func() { svc.state = "failed" }
	s.Supervisor = svc
	s.Defs = svc

	w := callDelete(t, s, 7)
	if w.Code != http.StatusConflict {
		t.Fatalf("停不掉时应返回 409，得到 %d: %s", w.Code, w.Body.String())
	}
	if !serviceExists(s, 7) {
		t.Fatal("停不掉时不应删除服务记录")
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("停不掉时不应删除安装目录: %v", err)
	}
	if svc.stops != 1 {
		t.Fatalf("应尝试停止一次，得到 %d", svc.stops)
	}
}

// TestDeleteServiceStopsBeforeRemoving 进程能停掉时：先停、再删记录和目录。
func TestDeleteServiceStopsBeforeRemoving(t *testing.T) {
	s := newTestServer(t)
	bin := seedService(t, s, 8)
	svc := &stubSupervisor{state: "running"}
	svc.onStop = func() { svc.state = "stopped" }
	s.Supervisor = svc
	s.Defs = svc

	w := callDelete(t, s, 8)
	if w.Code != http.StatusOK {
		t.Fatalf("应删除成功，得到 %d: %s", w.Code, w.Body.String())
	}
	if serviceExists(s, 8) {
		t.Fatal("删除后服务记录应不存在")
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("删除后安装目录应已清理，得到 err=%v", err)
	}
	if svc.stops != 1 {
		t.Fatalf("删除前应停止进程，得到停止次数 %d", svc.stops)
	}
}

// TestDeleteServiceSkipsStopWhenNotRunning 服务未运行时不发停止请求。
func TestDeleteServiceSkipsStopWhenNotRunning(t *testing.T) {
	s := newTestServer(t)
	seedService(t, s, 9)
	svc := &stubSupervisor{state: "stopped"}
	s.Supervisor = svc
	s.Defs = svc

	if w := callDelete(t, s, 9); w.Code != http.StatusOK {
		t.Fatalf("应删除成功，得到 %d: %s", w.Code, w.Body.String())
	}
	if svc.stops != 0 {
		t.Fatalf("未运行的服务不应发停止请求，得到 %d", svc.stops)
	}
}

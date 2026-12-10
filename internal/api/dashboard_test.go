package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/store"
)

// TestDashboardCounts 总览统计：手动停掉的和已停用的服务不算异常；
// 只有真正出问题的（异常、退避、降级）才进告警或异常。
func TestDashboardCounts(t *testing.T) {
	s := newTestServer(t)
	svc := &stubSupervisor{state: "stopped"}
	s.Supervisor = svc
	s.Defs = svc

	mk := func(name string, enabled bool, state string) store.Service {
		d := store.Service{Name: name, Enabled: enabled}
		if err := s.DB.Create(&d).Error; err != nil {
			t.Fatal(err)
		}
		svc.states = append(svc.states, idState{d.ID, state})
		return d
	}
	mk("ok-svc", true, "running")
	mk("stopped-svc", true, "stopped")
	mk("disabled-svc", false, "stopped")
	mk("failed-svc", true, "failed")

	w := httptest.NewRecorder()
	s.GetDashboard(w, httptest.NewRequest(http.MethodGet, "/api/dashboard", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("总览接口应成功，得到 %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			Overview struct {
				Total    int `json:"total"`
				Ok       int `json:"ok"`
				Warn     int `json:"warn"`
				Err      int `json:"err"`
				Disabled int `json:"disabled"`
			} `json:"overview"`
			Abnormal []struct {
				Name string `json:"name"`
			} `json:"abnormal"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	o := resp.Data.Overview
	if o.Total != 4 {
		t.Errorf("总数应为 4，得到 %d", o.Total)
	}
	if o.Ok != 1 || o.Err != 1 || o.Disabled != 1 {
		t.Errorf("应为 正常1 异常1 停用1，得到 正常%d 告警%d 异常%d 停用%d", o.Ok, o.Warn, o.Err, o.Disabled)
	}
	// 已停用的那个服务同时处于「已停止」，所以不计入正常/告警/异常，只计入停用。
	// 每个服务恰好被算一次：正常 + 告警 + 异常 + 停用 + 已停止（且已启用）= 总数。
	if o.Ok+o.Warn+o.Err+o.Disabled != o.Total-1 {
		t.Errorf("统计不符：正常%d 告警%d 异常%d 停用%d 总%d", o.Ok, o.Warn, o.Err, o.Disabled, o.Total)
	}
	if len(resp.Data.Abnormal) != 1 || resp.Data.Abnormal[0].Name != "failed-svc" {
		got := make([]string, 0, len(resp.Data.Abnormal))
		for _, a := range resp.Data.Abnormal {
			got = append(got, a.Name)
		}
		t.Errorf("异常列表应只有 failed-svc，得到 %v", got)
	}
}

func TestStateKind(t *testing.T) {
	want := map[string]string{
		"running": "ok", "starting": "ok", "waiting": "ok", "stopping": "ok",
		"degraded": "warn", "backoff": "warn",
		"stopped": "muted", "disabled": "muted",
		"failed": "err", "unknown": "err", "": "err",
	}
	for state, kind := range want {
		if got := stateKind(state); got != kind {
			t.Errorf("stateKind(%q) = %q，期望 %q", state, got, kind)
		}
	}
}

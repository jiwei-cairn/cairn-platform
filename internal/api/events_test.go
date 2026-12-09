package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/store"
)

func TestListEventsFiltersAndKeepsName(t *testing.T) {
	s := newTestServer(t)
	if err := s.DB.Create(&store.Service{Name: "nats", Enabled: true}).Error; err != nil {
		t.Fatalf("写入服务: %v", err)
	}
	var nats store.Service
	if err := s.DB.First(&nats, "name = ?", "nats").Error; err != nil {
		t.Fatalf("读取服务: %v", err)
	}
	rows := []store.EventLog{
		{Type: "start", Level: "info", ServiceID: nats.ID, ServiceName: "nats", Message: "启动验证通过"},
		{Type: "alert", Level: "warn", ServiceID: nats.ID, ServiceName: "nats", Message: "等待依赖就绪"},
		{Type: "backoff", Level: "error", ServiceID: nats.ID, Message: "旧记录没有服务名"},
		{Type: "publish", Level: "info", ServiceID: 0, ServiceName: "edge-suite", Message: "发布产品套件"},
		{Type: "stop", Level: "warn", ServiceID: 99, Message: "服务已不在"},
	}
	for i := range rows {
		if err := s.DB.Create(&rows[i]).Error; err != nil {
			t.Fatalf("写入事件: %v", err)
		}
	}

	all := getEvents(t, s, "/api/events?level=all")
	if len(all) != 5 {
		t.Fatalf("全部应有 5 条，得到 %d", len(all))
	}
	if all[0].ServiceName != "已删除的服务" {
		t.Fatalf("已卸载且未记名应显示已删除，得到 %q", all[0].ServiceName)
	}

	warns := getEventsQuery(t, s, url.Values{"level": {"warn+"}})
	if len(warns) != 3 {
		t.Fatalf("警告及以上应有 3 条，得到 %d", len(warns))
	}
	for _, ev := range warns {
		if ev.Level == "info" {
			t.Fatalf("警告及以上不应包含 info: %+v", ev)
		}
	}

	one := getEvents(t, s, "/api/events?service="+strconv.Itoa(nats.ID)+"&level=info")
	if len(one) != 1 || one[0].Type != "start" || one[0].ServiceName != "nats" {
		t.Fatalf("按服务和级别筛选不对: %+v", one)
	}
	// 旧记录没写服务名时，用还在的服务表补上。
	legacy := getEvents(t, s, "/api/events?service="+strconv.Itoa(nats.ID)+"&level=error")
	if len(legacy) != 1 || legacy[0].ServiceName != "nats" {
		t.Fatalf("未记名的旧记录应回落到服务表里的名字，得到 %+v", legacy)
	}

	plat := getEvents(t, s, "/api/events?service=platform&level=all")
	if len(plat) != 1 || plat[0].ServiceName != "edge-suite" {
		t.Fatalf("平台级事件筛选不对: %+v", plat)
	}

	w := httptest.NewRecorder()
	s.ListEvents(w, httptest.NewRequest(http.MethodGet, "/api/events?service=nope", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 service 应 400，得到 %d", w.Code)
	}
}

func TestPruneEventLogDropsOlderThanRetention(t *testing.T) {
	s := newTestServer(t)
	old := store.EventLog{Type: "start", Level: "info", ServiceID: 1, ServiceName: "old", Message: "过期"}
	fresh := store.EventLog{Type: "alert", Level: "warn", ServiceID: 1, ServiceName: "now", Message: "仍保留"}
	if err := s.DB.Create(&old).Error; err != nil || s.DB.Create(&fresh).Error != nil {
		t.Fatalf("写入事件失败: %v", err)
	}
	past := time.Now().Add(-(eventRetention + time.Hour))
	if err := s.DB.Model(&store.EventLog{}).Where("id = ?", old.ID).Update("created_at", past).Error; err != nil {
		t.Fatalf("回拨时间失败: %v", err)
	}
	pruneEventLog(s.DB)
	left := getEvents(t, s, "/api/events?level=all")
	if len(left) != 1 || left[0].Message != "仍保留" {
		t.Fatalf("应只留下未过期的一条，得到 %+v", left)
	}
}

func getEventsQuery(t *testing.T, s *Server, q url.Values) []EventView {
	t.Helper()
	return getEvents(t, s, "/api/events?"+q.Encode())
}

func getEvents(t *testing.T, s *Server, rawURL string) []EventView {
	t.Helper()
	w := httptest.NewRecorder()
	s.ListEvents(w, httptest.NewRequest(http.MethodGet, rawURL, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s → %d %s", rawURL, w.Code, w.Body.String())
	}
	var body struct {
		Data []EventView `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析 %s: %v", rawURL, err)
	}
	return body.Data
}

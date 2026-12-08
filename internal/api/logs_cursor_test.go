package api

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/logx"
)

// TestLogStreamCursorNoGapNoOverlap 续接点只按序号判断：快照里已有的行不重发，
// 快照之后到达的行不漏——即使它们与快照里的行处于同一毫秒。
func TestLogStreamCursorNoGapNoOverlap(t *testing.T) {
	// 直接构造同一毫秒内的四行（logx 环形缓冲是全局单例，这里用独立缓冲验证规则）。
	lines := []LogLine{
		{Seq: 1, Ts: 1700000000000, Service: "main", Msg: "a"},
		{Seq: 2, Ts: 1700000000000, Service: "main", Msg: "b"},
		{Seq: 3, Ts: 1700000000000, Service: "main", Msg: "c"},
		{Seq: 1, Ts: 1700000000000, Service: "3", Msg: "svc-line"},
	}
	// 快照拿到前两行 + 服务行；之后同一毫秒又来了第三行。
	snapshot := lines[:2]
	cursor := cursorOf(snapshot)

	var after []string
	for _, l := range lines {
		if cursor.after(l) {
			after = append(after, l.Service+"/"+l.Msg)
		}
	}
	want := "main/c,3/svc-line"
	if got := strings.Join(after, ","); got != want {
		t.Fatalf("续接点之后应只有 %s，得到 %s", want, got)
	}

	// 旧规则（按时间戳）在同一场景下会把第三行漏掉。
	since := snapshot[len(snapshot)-1].Ts
	var byTs []string
	for _, l := range lines {
		if l.Ts > since {
			byTs = append(byTs, l.Service+"/"+l.Msg)
		}
	}
	if len(byTs) != 0 {
		t.Fatalf("对照：按时间戳续接不应推送任何行，得到 %v", byTs)
	}
}

// TestLogCursorRoundTrip 续接点的序列化与解析互逆，非法片段被忽略。
func TestLogCursorRoundTrip(t *testing.T) {
	c := logCursor{"main": 12, "3": 7, "svc": 0}
	parsed := parseCursor(c.String())
	if len(parsed) != len(c) {
		t.Fatalf("解析后应有 %d 个来源，得到 %d", len(c), len(parsed))
	}
	for k, v := range c {
		if parsed[k] != v {
			t.Errorf("来源 %s 序号应为 %d，得到 %d", k, v, parsed[k])
		}
	}
	if got := parseCursor("bad,main:x,main:5").String(); got != "main:5" {
		t.Errorf("非法片段应忽略，得到 %q", got)
	}
}

// TestLogSnapshotCursorIgnoresFilters 快照响应头带续接点，且取自过滤前的完整快照：
// 否则被级别/关键字滤掉的行会在实时流里重新出现。
func TestLogSnapshotCursorIgnoresFilters(t *testing.T) {
	// 日志系统在测试里默认未初始化：先装一个只进缓冲区的配置。
	logx.Init(logx.Options{Level: "info", BufferSize: 500})
	t.Cleanup(logx.Shutdown)

	s := newTestServer(t)
	logx.Module("t").Info("keep-me")
	logx.Module("t").Info("drop-me")

	w := httptest.NewRecorder()
	s.LogSnapshot(w, httptest.NewRequest("GET", "/api/logs?service=platform&keyword=keep", nil))
	cursor := w.Header().Get("X-Log-Cursor")
	if cursor == "" {
		t.Fatal("快照响应应带 X-Log-Cursor")
	}
	// 响应体里只有一行（关键字过滤后的结果），但续接点要覆盖被滤掉的那一行。
	if strings.Count(strings.TrimSpace(w.Body.String()), "msg") != 1 {
		t.Fatalf("关键字过滤后应只返回 1 行，得到 %s", w.Body.String())
	}
	all := platformFeed().recent()
	last := all[len(all)-1]
	if !strings.Contains(cursor, last.Service+":"+strconv.FormatUint(last.Seq, 10)) {
		t.Fatalf("续接点应取自过滤前的最后一行（%s:%d），得到 %q", last.Service, last.Seq, cursor)
	}
}

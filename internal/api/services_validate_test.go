package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckPolicyNumbers(t *testing.T) {
	cases := []struct {
		section, raw, want string
	}{
		{"restartPolicy", `{"mode":"backoff","maxRetries":3,"backoffBase":2}`, ""},
		{"restartPolicy", `{"mode":"backoff","maxRetries":-5}`, "restartPolicy.maxRetries 需在 0–100000 之间"},
		{"restartPolicy", `{"mode":"backoff","backoffBase":-3,"backoffMax":-1}`, "restartPolicy.backoffBase 需在 1–3600 之间"},
		{"restartPolicy", `{"mode":"backoff","periodicSec":"30"}`, "restartPolicy.periodicSec 必须是整数"},
		{"restartPolicy", `42`, ""},   // 结构问题交给 acceptRestartPolicy / ParsePolicy
		{"restartPolicy", `null`, ""}, // 空值跳过
		{"healthCheck", `{"type":"tcp","intervalSec":10,"readyHoldSec":0,"degradedRestartSec":30}`, ""},
		{"healthCheck", `{"type":"tcp","timeoutSec":0}`, "healthCheck.timeoutSec 需在 1–300 之间"},
		{"logPolicy", `{"maxSizeMB":16,"maxBackups":5}`, ""},
		{"logPolicy", `{"maxSizeMB":0}`, "logPolicy.maxSizeMB 需在 1–4096 之间"},
	}
	for _, c := range cases {
		if got := checkPolicyNumbers(c.section, []byte(c.raw)); got != c.want {
			t.Errorf("checkPolicyNumbers(%s, %s) = %q，期望 %q", c.section, c.raw, got, c.want)
		}
	}
}

func TestDedupInts(t *testing.T) {
	got := dedupInts([]int{2, 2, 3, 2, 1})
	want := []int{2, 3, 1}
	if len(got) != len(want) {
		t.Fatalf("dedupInts = %v，期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dedupInts = %v，期望 %v", got, want)
		}
	}
	if d := dedupInts(nil); d != nil {
		t.Fatalf("nil 输入应返回 nil，得到 %v", d)
	}
}

// TestSaveServiceRejectsOversizedBody 服务定义保存请求体有大小上限。
func TestSaveServiceRejectsOversizedBody(t *testing.T) {
	s := newTestServer(t)
	pad := strings.Repeat("x", maxServiceBytes+4096)
	req := httptest.NewRequest(http.MethodPost, "/api/services", strings.NewReader(`{"summary":"`+pad+`"}`))
	w := httptest.NewRecorder()
	s.SaveService(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("超过上限的请求体应返回 400，得到 %d", w.Code)
	}
}

// TestSaveServiceRejectsNegativePolicyNumbers 策略里的负数应被拒绝，不落库。
func TestSaveServiceRejectsNegativePolicyNumbers(t *testing.T) {
	s := newTestServer(t)
	body := `{"name":"demo-svc","serviceType":"native","exePath":"bin/demo",` +
		`"restartPolicy":{"mode":"backoff","maxRetries":-5,"backoffBase":-3,"backoffMax":-1}}`
	req := httptest.NewRequest(http.MethodPost, "/api/services", strings.NewReader(body))
	w := httptest.NewRecorder()
	s.SaveService(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("负数策略应返回 400，得到 %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "restartPolicy.maxRetries") {
		t.Fatalf("应指出不合规的字段，得到: %s", w.Body.String())
	}
}

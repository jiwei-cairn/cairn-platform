package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/store"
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

func TestAcceptHealthCheck(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"", ""},
		{"null", ""},
		{`{"type":"none"}`, ""},
		{`{"intervalSec":10}`, ""},
		{`{"type":"tcp","target":"127.0.0.1:4222"}`, ""},
		{`{"type":"tcp","target":"[::1]:4222"}`, ""},
		{`{"type":"http","target":"http://127.0.0.1:8080/health"}`, ""},
		{`{"type":"https","target":"https://example.com/ready"}`, "healthCheck.type 只支持 none / tcp / http（收到 \"https\"）"},
		{`{"type":"http","target":"https://example.com/ready"}`, ""},
		{`{"type":"tcp"}`, "healthCheck.target 必须是 host:port"},
		{`{"type":"tcp","target":"127.0.0.1"}`, "healthCheck.target 必须是 host:port"},
		{`{"type":"tcp","target":"127.0.0.1:99999"}`, "healthCheck.target 端口需在 1–65535"},
		{`{"type":"http","target":""}`, "healthCheck.target 必须是 http:// 或 https:// 开头"},
		{`{"type":"http","target":"127.0.0.1:8080/health"}`, "healthCheck.target 必须是 http:// 或 https:// 开头"},
		{`{"type":"TCP","target":"127.0.0.1:4222"}`, "healthCheck.type 只支持 none / tcp / http（收到 \"TCP\"）"},
		{"42", "healthCheck 必须是对象"},
	}
	for _, c := range cases {
		err := acceptHealthCheck([]byte(c.raw))
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("acceptHealthCheck(%s) = %q，期望 %q", c.raw, got, c.want)
		}
	}
}

func TestSaveServiceRejectsBadHealth(t *testing.T) {
	s := newTestServer(t)
	for _, body := range []string{
		`{"name":"nats","serviceType":"native","exePath":"bin/nats","healthCheck":{"type":"TCP","target":"127.0.0.1:4222"}}`,
		`{"name":"nats","serviceType":"native","exePath":"bin/nats","healthCheck":{"type":"tcp"}}`,
		`{"name":"nats","serviceType":"native","exePath":"bin/nats","healthCheck":{"type":"http","target":"127.0.0.1:8080"}}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/services", strings.NewReader(body))
		w := httptest.NewRecorder()
		s.SaveService(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法探测应返回 400，得到 %d: %s", w.Code, w.Body.String())
		}
	}
	var n int64
	s.DB.Model(&store.Service{}).Where("name = ?", "nats").Count(&n)
	if n != 0 {
		t.Fatalf("非法探测不应落库，得到 %d 行", n)
	}
}

func TestSaveServiceStoresHealthTarget(t *testing.T) {
	s := newTestServer(t)
	body := `{"name":"nats","serviceType":"native","exePath":"bin/nats","healthCheck":{"type":"tcp","target":"127.0.0.1:4222","intervalSec":15,"timeoutSec":3,"readyHoldSec":5,"failuresThreshold":3,"degradedRestartSec":30}}`
	req := httptest.NewRequest(http.MethodPost, "/api/services", strings.NewReader(body))
	w := httptest.NewRecorder()
	s.SaveService(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("合法 TCP 探测应保存成功，得到 %d: %s", w.Code, w.Body.String())
	}
	var created struct {
		Data struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Data.ID == 0 {
		t.Fatalf("解析新建 id 失败: %v %s", err, w.Body.String())
	}
	update := `{"id":` + strconv.Itoa(created.Data.ID) + `,"name":"nats","serviceType":"native","exePath":"bin/nats","healthCheck":{"type":"http","target":"http://127.0.0.1:8222/healthz","intervalSec":15,"timeoutSec":3,"readyHoldSec":5,"failuresThreshold":3,"degradedRestartSec":30}}`
	req = httptest.NewRequest(http.MethodPost, "/api/services", strings.NewReader(update))
	w = httptest.NewRecorder()
	s.SaveService(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("改为 HTTP 应保存成功，得到 %d: %s", w.Code, w.Body.String())
	}
	var got store.Service
	if err := s.DB.First(&got, "id = ?", created.Data.ID).Error; err != nil {
		t.Fatal(err)
	}
	raw := string(got.HealthCheck)
	if !strings.Contains(raw, `"type":"http"`) || !strings.Contains(raw, "8222") || !strings.Contains(raw, `"intervalSec":15`) {
		t.Fatalf("探测目标和原有间隔应保留，得到 %s", raw)
	}
}

func TestValidateManifestRejectsBadHealth(t *testing.T) {
	s := newTestServer(t)
	m := ServiceManifest{
		Name: "nats", Version: "1.0.0", ServiceType: "native",
		HealthCheck: json.RawMessage(`{"type":"tcp"}`),
	}
	issues := s.validateManifest(&m, installOverrides{})
	found := false
	for _, it := range issues {
		if it.Item == "healthCheck" && strings.Contains(it.Msg, "host:port") {
			found = true
		}
	}
	if !found {
		t.Fatalf("安装清单应拒绝没有目标的 TCP 探测，得到 %#v", issues)
	}
}

// TestHealthCheckTargetRules 探测目标的校验规则。前端表单用同样的规则先拦一次，
// 这里的判断必须与前端一致（tcpTargetOk / httpTargetOk），否则会出现「表单放行、
// 保存被拒」或反过来后端存下一个永远连不上的地址。
func TestHealthCheckTargetRules(t *testing.T) {
	tcp := map[string]bool{
		"127.0.0.1:4222": true, "localhost:8080": true, "[::1]:4222": true,
		"127.0.0.1:0": false, "127.0.0.1:70000": false, "127.0.0.1": false, ":4222": false,
		"127.0.0.1:abc": false, "a b:80": false, "host/path:80": false,
	}
	for target, wantOK := range tcp {
		err := checkTCPTarget(target)
		if wantOK && err != nil {
			t.Errorf("TCP 目标 %q 应通过: %v", target, err)
		}
		if !wantOK && err == nil {
			t.Errorf("TCP 目标 %q 应被拒绝", target)
		}
	}
	http := map[string]bool{
		"http://127.0.0.1:8080/health": true, "https://example.com/health": true,
		"ftp://x/y": false, "http://": false, "http:/x.com": false, "HTTP://X.COM/a": false,
	}
	for target, wantOK := range http {
		err := checkHTTPTarget(target)
		if wantOK && err != nil {
			t.Errorf("HTTP 目标 %q 应通过: %v", target, err)
		}
		if !wantOK && err == nil {
			t.Errorf("HTTP 目标 %q 应被拒绝", target)
		}
	}
}

// TestAcceptHealthCheckTypes 探测方式只接受 none / tcp / http；不认识的类型必须拒绝，
// 不能落成「不探测」。
func TestAcceptHealthCheckTypes(t *testing.T) {
	ok := []string{
		``, `null`, `{}`, `{"type":"none"}`, `{"type":"tcp","target":"127.0.0.1:4222"}`,
		`{"type":"http","target":"http://127.0.0.1:8080/health"}`,
	}
	for _, raw := range ok {
		if err := acceptHealthCheck([]byte(raw)); err != nil {
			t.Errorf("%s 应通过: %v", raw, err)
		}
	}
	bad := map[string]string{
		`42`:                                 "healthCheck 必须是对象",
		`{"type":"TCP"}`:                     "healthCheck.type",
		`{"type":"process"}`:                 "healthCheck.type",
		`{"type":"tcp"}`:                     "healthCheck.target",
		`{"type":"tcp","target":"4222"}`:     "healthCheck.target",
		`{"type":"http","target":"ftp://x"}`: "http://",
	}
	for raw, want := range bad {
		err := acceptHealthCheck([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s 应被拒绝并说明原因（含 %q），得到 %v", raw, want, err)
		}
	}
}

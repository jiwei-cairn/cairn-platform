package api

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestHubCredOnlySentToConfiguredOrigin 账户口令只发给配置的服务器。
func TestHubCredOnlySentToConfiguredOrigin(t *testing.T) {
	cred := hubCred{User: "u", Pass: "p", Origin: originOf("http://hub.local:8090")}

	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer other.Close()

	req, _ := http.NewRequest(http.MethodGet, other.URL+"/x", nil)
	cred.apply(req)
	if _, _, ok := req.BasicAuth(); ok {
		t.Fatal("发往其他主机的请求不应带口令")
	}

	// 同源地址照常附带。
	req, _ = http.NewRequest(http.MethodGet, "http://hub.local:8090/cairn/index.json", nil)
	cred.apply(req)
	if _, _, ok := req.BasicAuth(); !ok {
		t.Fatal("发往配置服务器的请求应带口令")
	}

	// 大小写与默认端口归一：同一台服务器的不同写法视为同源。
	req, _ = http.NewRequest(http.MethodGet, "HTTP://HUB.LOCAL:8090/a", nil)
	cred.apply(req)
	if _, _, ok := req.BasicAuth(); !ok {
		t.Fatal("协议与主机名大小写不同应视为同源")
	}

	// 未配置账户时不附带任何认证。
	req, _ = http.NewRequest(http.MethodGet, "http://hub.local:8090/a", nil)
	hubCred{}.apply(req)
	if _, _, ok := req.BasicAuth(); ok {
		t.Fatal("未配置账户时不应带口令")
	}
}

func TestHubCredSameOriginError(t *testing.T) {
	cred := hubCred{User: "u", Pass: "p", Origin: originOf("http://hub.local:8090")}
	cases := map[string]bool{
		"http://hub.local:8090/cairn/pkg.cairnpkg": true,
		"http://evil.example/pkg.cairnpkg":         false,
		"http://hub.local:8091/pkg.cairnpkg":       false, // 端口不同
		"https://hub.local:8090/pkg.cairnpkg":      false, // 协议不同
	}
	for target, wantOK := range cases {
		err := cred.sameOriginError(target)
		if wantOK && err != nil {
			t.Errorf("同源地址 %s 应通过: %v", target, err)
		}
		if !wantOK && err == nil {
			t.Errorf("不同源地址 %s 应拒绝", target)
		}
	}
	// 未配置账户或无法解析服务器地址时不拦截（没有口令可泄露）。
	if err := (hubCred{}).sameOriginError("http://evil.example/x"); err != nil {
		t.Errorf("未配置账户时不应拦截: %v", err)
	}
	if err := (hubCred{User: "u", Pass: "p"}).sameOriginError("http://evil.example/x"); err != nil {
		t.Errorf("服务器地址为空时不应拦截: %v", err)
	}
}

func TestOriginOf(t *testing.T) {
	cases := map[string]string{
		"http://hub.local:8090/cairn": "http://hub.local:8090",
		"HTTP://Hub.Local":            "http://hub.local",
		"  ":                          "",
		"not a url":                   "not a url", // url.Parse 接受它，但没有主机
	}
	for raw, want := range cases {
		raw, want := raw, want
		got := originOf(raw)
		if raw == "not a url" {
			continue // 无主机 → 空串，单独断言
		}
		if got != want {
			t.Errorf("originOf(%q) = %q，期望 %q", raw, got, want)
		}
	}
	if got := originOf("not a url"); got != "" {
		t.Errorf("没有主机的地址应返回空串，得到 %q", got)
	}
}

package api

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// pubA / pubB 是两把真实格式的 ed25519 公钥（base64），由 mustKey 在初始化时生成。
var (
	pubA = base64.StdEncoding.EncodeToString(mustKey())
	pubB = base64.StdEncoding.EncodeToString(mustKey())
)

func mustKey() ed25519.PublicKey {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		panic(err)
	}
	return pub
}

// callSettings 发起一次设置请求并返回响应。
func callSettings(t *testing.T, s *Server, method string, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body == "" {
		rd = bytes.NewReader(nil)
	} else {
		rd = bytes.NewReader([]byte(body))
	}
	req := httptest.NewRequest(method, "/api/settings", rd)
	w := httptest.NewRecorder()
	switch method {
	case http.MethodGet:
		s.GetSettings(w, req)
	default:
		s.SaveSettings(w, req)
	}
	return w
}

func saveSettingsOK(t *testing.T, s *Server, body string) {
	t.Helper()
	w := callSettings(t, s, http.MethodPut, body)
	if w.Code != http.StatusOK {
		t.Fatalf("保存设置应成功，得到 %d: %s", w.Code, w.Body.String())
	}
}

// TestGetSettingsHidesSecrets 读取视图不得下发口令与内容公钥原值。
func TestGetSettingsHidesSecrets(t *testing.T) {
	s := newTestServer(t)
	saveSettingsOK(t, s, `{"ota":{"username":"hub-user","password":"S3cret-plain",
		"contentKeyId":"content-k1","contentPublicKey":"`+pubA+`"}}`)
	w := callSettings(t, s, http.MethodGet, "")
	if w.Code != http.StatusOK {
		t.Fatalf("读取设置应成功，得到 %d", w.Code)
	}
	got := w.Body.String()
	for _, leak := range []string{"S3cret-plain", pubA} {
		if strings.Contains(got, leak) {
			t.Fatalf("读取视图泄露了原值 %q: %s", leak, got)
		}
	}
	for _, flag := range []string{`"hasPassword":true`, `"hasPublicKey":true`} {
		if !strings.Contains(got, flag) {
			t.Fatalf("读取视图缺少 %s: %s", flag, got)
		}
	}
}

// TestSaveSettingsKeepsSecretsWhenOmitted 留空表示不修改：口令与公钥保持原值。
func TestSaveSettingsKeepsSecretsWhenOmitted(t *testing.T) {
	s := newTestServer(t)
	saveSettingsOK(t, s, `{"ota":{"username":"hub-user","password":"S3cret-plain",
		"contentKeyId":"content-k1","contentPublicKey":"`+pubA+`"}}`)
	// 只改超时：口令与公钥都不提交。
	saveSettingsOK(t, s, `{"ota":{"timeoutSec":45}}`)
	app := s.Settings.Get()
	if app.OTA.Password != "S3cret-plain" || app.OTA.ContentPublicKey != pubA {
		t.Fatalf("未提交的口令/公钥应保持原值，得到 %q / %q", app.OTA.Password, app.OTA.ContentPublicKey)
	}
	if app.OTA.TimeoutSec != 45 {
		t.Fatalf("超时应更新为 45，得到 %d", app.OTA.TimeoutSec)
	}
}

// TestSaveSettingsPublicKeyChangeNeedsConfirmation 替换已保存的内容公钥须确认当前口令。
func TestSaveSettingsPublicKeyChangeNeedsConfirmation(t *testing.T) {
	s := newTestServer(t)
	saveSettingsOK(t, s, `{"ota":{"username":"hub-user","password":"S3cret-plain",
		"contentKeyId":"content-k1","contentPublicKey":"`+pubA+`"}}`)

	// 未带确认口令：拒绝，公钥不变。
	w := callSettings(t, s, http.MethodPut, `{"ota":{"contentKeyId":"content-k1","contentPublicKey":"`+pubB+`"}}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("未确认时应返回 403，得到 %d: %s", w.Code, w.Body.String())
	}
	if got := s.Settings.Get().OTA.ContentPublicKey; got != pubA {
		t.Fatalf("被拒绝的修改不应生效，得到 %q", got)
	}

	// 确认口令错误：拒绝。
	w = callSettings(t, s, http.MethodPut, `{"ota":{"contentKeyId":"content-k1","contentPublicKey":"`+pubB+`"},"currentPassword":"wrong"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("确认口令错误应返回 403，得到 %d", w.Code)
	}

	// 确认口令正确：通过。
	saveSettingsOK(t, s, `{"ota":{"contentKeyId":"content-k1","contentPublicKey":"`+pubB+`"},"currentPassword":"S3cret-plain"}`)
	if got := s.Settings.Get().OTA.ContentPublicKey; got != pubB {
		t.Fatalf("确认后公钥应更新，得到 %q", got)
	}
}

// TestSaveSettingsFirstPublicKeyNeedsNoConfirmation 首次导入公钥（原先没有）不要求确认。
func TestSaveSettingsFirstPublicKeyNeedsNoConfirmation(t *testing.T) {
	s := newTestServer(t)
	saveSettingsOK(t, s, `{"ota":{"contentKeyId":"content-k1","contentPublicKey":"`+pubA+`"}}`)
	if got := s.Settings.Get().OTA.ContentPublicKey; got != pubA {
		t.Fatalf("首次导入应直接保存，得到 %q", got)
	}
}

// TestSaveSettingsClearPasswordWipesUsername 清除口令时用户名一并清掉，公钥不动。
func TestSaveSettingsClearPasswordWipesUsername(t *testing.T) {
	s := newTestServer(t)
	saveSettingsOK(t, s, `{"ota":{"username":"hub-user","password":"S3cret-plain",
		"contentKeyId":"content-k1","contentPublicKey":"`+pubA+`"}}`)
	saveSettingsOK(t, s, `{"clearPassword":true,"ota":{"username":"hub-user","password":""}}`)
	app := s.Settings.Get()
	if app.OTA.Password != "" || app.OTA.Username != "" {
		t.Fatalf("清除口令应同时清掉用户名，得到 user=%q pass=%q", app.OTA.Username, app.OTA.Password)
	}
	if app.OTA.ContentPublicKey != pubA || app.OTA.ContentKeyID != "content-k1" {
		t.Fatalf("清除口令不应动公钥，得到 id=%q key=%q", app.OTA.ContentKeyID, app.OTA.ContentPublicKey)
	}
}

// TestSaveSettingsClearPublicKeyNeedsPassword 清除公钥须当前口令，并同时清掉钥匙编号。
func TestSaveSettingsClearPublicKeyNeedsPassword(t *testing.T) {
	s := newTestServer(t)
	saveSettingsOK(t, s, `{"ota":{"username":"hub-user","password":"S3cret-plain",
		"contentKeyId":"content-k1","contentPublicKey":"`+pubA+`"}}`)

	w := callSettings(t, s, http.MethodPut, `{"clearPublicKey":true}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("未确认清除应返回 403，得到 %d: %s", w.Code, w.Body.String())
	}
	if got := s.Settings.Get().OTA.ContentPublicKey; got != pubA {
		t.Fatalf("被拒绝的清除不应生效，得到 %q", got)
	}

	saveSettingsOK(t, s, `{"clearPublicKey":true,"currentPassword":"S3cret-plain"}`)
	app := s.Settings.Get()
	if app.OTA.ContentPublicKey != "" || app.OTA.ContentKeyID != "" {
		t.Fatalf("确认后应清掉公钥和钥匙编号，得到 id=%q key=%q", app.OTA.ContentKeyID, app.OTA.ContentPublicKey)
	}
	if app.OTA.Password != "S3cret-plain" || app.OTA.Username != "hub-user" {
		t.Fatalf("清除公钥不应动账户，得到 user=%q", app.OTA.Username)
	}
}

// TestSaveSettingsRejectsOversizedBody 保存请求体有大小上限。
func TestSaveSettingsRejectsOversizedBody(t *testing.T) {
	s := newTestServer(t)
	pad := strings.Repeat("x", maxSettingsBytes+1024)
	w := callSettings(t, s, http.MethodPut, `{"ota":{"username":"`+pad+`"}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("超过上限的请求体应返回 400，得到 %d", w.Code)
	}
}

// TestSaveSettingsPublicKeyWithoutPassword 没有设置过口令时，已导入的公钥可以替换和清除：
// 没有口令可用于确认，不能再要求确认。
func TestSaveSettingsPublicKeyWithoutPassword(t *testing.T) {
	s := newTestServer(t)
	saveSettingsOK(t, s, `{"ota":{"contentKeyId":"content-k1","contentPublicKey":"`+pubA+`"}}`)

	// 替换：不需要确认口令。
	saveSettingsOK(t, s, `{"ota":{"contentKeyId":"content-k1","contentPublicKey":"`+pubB+`"}}`)
	if got := s.Settings.Get().OTA.ContentPublicKey; got != pubB {
		t.Fatalf("无口令时应可直接替换公钥，得到 %q", got)
	}
	// 清除：不需要确认口令。
	saveSettingsOK(t, s, `{"clearPublicKey":true}`)
	app := s.Settings.Get()
	if app.OTA.ContentPublicKey != "" || app.OTA.ContentKeyID != "" {
		t.Fatalf("无口令时应可直接清除公钥，得到 keyId=%q", app.OTA.ContentKeyID)
	}
}

// TestSaveSettingsPublicKeyStillNeedsPassword 设置了口令时，替换公钥仍须确认。
func TestSaveSettingsPublicKeyStillNeedsPassword(t *testing.T) {
	s := newTestServer(t)
	saveSettingsOK(t, s, `{"ota":{"username":"hub-user","password":"S3cret-plain",
		"contentKeyId":"content-k1","contentPublicKey":"`+pubA+`"}}`)

	w := callSettings(t, s, http.MethodPut, `{"ota":{"contentKeyId":"content-k1","contentPublicKey":"`+pubB+`"}}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("有口令时未确认应返回 403，得到 %d", w.Code)
	}
	if got := s.Settings.Get().OTA.ContentPublicKey; got != pubA {
		t.Fatalf("被拒绝的修改不应生效，得到 %q", got)
	}
}

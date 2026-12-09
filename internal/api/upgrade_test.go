// upgrade_test.go — M2 收尾项的单元测试：
//
//	M2-4 OTA 下载断点续传 + 失败重试（otaDownload 各分支）
//	M2-5 磁盘余量精确探测（precheckDeploy）
//	M2-6 minPlatformVersion 平台版本门控（precheckDeploy）
//	M2-8 升级台账 UpgradeRecord（recordUpgradeRecord / UpgradeRecords 端点）
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/buildinfo"
	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	goruntime "runtime"
)

/* ═══════════════════ 测试基建 ═══════════════════ */

// newTestServer 为每个用例构造独立数据根 + SQLite + 设置存储的 Server。
// config.ResetRootForTest 保证用例间数据根互不污染（config 包文档要求）。
func newTestServer(t *testing.T) *Server {
	t.Helper()
	root := t.TempDir()
	config.ResetRootForTest(root)
	db, err := store.Open(filepath.Join(root, "data", "cairn.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	settings, err := store.OpenSettings(db)
	if err != nil {
		t.Fatalf("初始化设置失败: %v", err)
	}
	return New(db, settings, time.Now())
}

// waitUntil 轮询等待条件成立（默认 5s 超时）。
func waitUntil(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

// testEntry 构造与 content 匹配的清单条目（绝对 URL）。
func testEntry(url string, content []byte) *pack.IndexEntry {
	sum := sha256.Sum256(content)
	return &pack.IndexEntry{
		Name: "demo-svc", Version: "1.0.0",
		Os: goruntime.GOOS, Arch: goruntime.GOARCH,
		URL: url, Sha256: hex.EncodeToString(sum[:]),
		SizeBytes: int64(len(content)),
	}
}

/* ═══════════════════ M2-4：纯函数 ═══════════════════ */

func TestParseContentRange(t *testing.T) {
	cases := []struct {
		in         string
		start, tot int64
		ok         bool
	}{
		{"bytes 100-199/1000", 100, 1000, true},
		{"bytes 0-11/12", 0, 12, true},
		{"bytes 5-11/*", 5, -1, true},  // 总长未知
		{"bytes=100-", 0, 0, false},    // 分隔符错
		{"items 0-1/2", 0, 0, false},   // 前缀错
		{"bytes 100-199", 0, 0, false}, // 缺总长
		{"bytes x-199/1000", 0, 0, false},
	}
	for _, c := range cases {
		start, tot, ok := parseContentRange(c.in)
		if ok != c.ok || (ok && (start != c.start || tot != c.tot)) {
			t.Errorf("parseContentRange(%q) = (%d,%d,%v), 期望 (%d,%d,%v)",
				c.in, start, tot, ok, c.start, c.tot, c.ok)
		}
	}
}

func TestVerifyPart(t *testing.T) {
	content := []byte("hello cairn package bytes")
	part := filepath.Join(t.TempDir(), "p.part")
	if err := os.WriteFile(part, content, 0o644); err != nil {
		t.Fatal(err)
	}
	good := testEntry("http://x/p.cairnpkg", content)

	if err := verifyPart(part, good); err != nil {
		t.Fatalf("正确包校验应通过: %v", err)
	}

	// 哈希不符 → 可重试的损坏类错误（断点作废、整包重下）。
	bad := testEntry("http://x/p.cairnpkg", []byte("other content"))
	err := verifyPart(part, bad)
	var de *downloadError
	if !errors.As(err, &de) || de.kind != downloadCorrupt {
		t.Fatalf("哈希不符应为 downloadCorrupt，实际 %v", err)
	}

	// 大小不符 → 同为损坏类。
	short := *good
	short.SizeBytes = good.SizeBytes + 1
	err = verifyPart(part, &short)
	if !errors.As(err, &de) || de.kind != downloadCorrupt {
		t.Fatalf("大小不符应为 downloadCorrupt，实际 %v", err)
	}
}

/* ═══════════════════ M2-4：下载链路 ═══════════════════ */

// serveContent 构造支持 Range 的静态内容服务器（模拟规范 OTA 静态托管）。
func serveContent(content []byte) (*httptest.Server, *int32) {
	var requests int32
	mux := http.NewServeMux()
	mux.HandleFunc("/pkg.cairnpkg", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		if rng := r.Header.Get("Range"); rng != "" {
			var start int64
			if _, err := fmt.Sscanf(rng, "bytes=%d-", &start); err != nil || start < 0 || start >= int64(len(content)) {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range",
				fmt.Sprintf("bytes %d-%d/%d", start, int64(len(content))-1, int64(len(content))))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(content[start:])
			return
		}
		_, _ = w.Write(content)
	})
	return httptest.NewServer(mux), &requests
}

func TestOTADownloadFull(t *testing.T) {
	s := newTestServer(t)
	content := []byte("full-package-content-0123456789")
	srv, _ := serveContent(content)
	defer srv.Close()

	path, err := s.otaDownload(context.Background(), nil, testEntry(srv.URL+"/pkg.cairnpkg", content), srv.URL, "", hubCred{})
	if err != nil {
		t.Fatalf("整包下载失败: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("内容不符")
	}
	if _, err := os.Stat(path + ".part"); !os.IsNotExist(err) {
		t.Fatalf(".part 应已落位删除")
	}
}

func TestOTADownloadResume(t *testing.T) {
	s := newTestServer(t)
	content := []byte("resumable-package-content-abcdefghij")
	srv, requests := serveContent(content)
	defer srv.Close()

	// 预置半截 .part：首次 8 字节。
	dir := config.DataDir("upgrade-download")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(dir, "pkg.cairnpkg.part")
	if err := os.WriteFile(part, content[:8], 0o644); err != nil {
		t.Fatal(err)
	}

	path, err := s.otaDownload(context.Background(), nil, testEntry(srv.URL+"/pkg.cairnpkg", content), srv.URL, "", hubCred{})
	if err != nil {
		t.Fatalf("续传下载失败: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("续传拼接内容不符")
	}
	if n := atomic.LoadInt32(requests); n != 1 {
		t.Fatalf("应仅 1 次请求（带 Range 续传），实际 %d", n)
	}
}

func TestOTADownloadServerWithoutRange(t *testing.T) {
	s := newTestServer(t)
	content := []byte("server-ignores-range-content-xyz")
	var requests int32
	mux := http.NewServeMux()
	mux.HandleFunc("/pkg.cairnpkg", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		_, _ = w.Write(content) // 恒 200 整包，忽略 Range
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 预置过期断点（内容已与服务器不一致）：200 回退应整包覆盖。
	dir := config.DataDir("upgrade-download")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.cairnpkg.part"), []byte("stale-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	path, err := s.otaDownload(context.Background(), nil, testEntry(srv.URL+"/pkg.cairnpkg", content), srv.URL, "", hubCred{})
	if err != nil {
		t.Fatalf("无 Range 服务器下载失败: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("断点未作废，内容混入了旧字节")
	}
}

func TestOTADownloadRetryOn5xx(t *testing.T) {
	s := newTestServer(t)
	content := []byte("retry-after-server-error-content")
	var requests int32
	mux := http.NewServeMux()
	mux.HandleFunc("/pkg.cairnpkg", func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&requests, 1) == 1 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(content)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	path, err := s.otaDownload(context.Background(), nil, testEntry(srv.URL+"/pkg.cairnpkg", content), srv.URL, "", hubCred{})
	if err != nil {
		t.Fatalf("5xx 后重试应成功: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("重试后内容不符")
	}
	if n := atomic.LoadInt32(&requests); n != 2 {
		t.Fatalf("应恰好 2 次请求，实际 %d", n)
	}
}

func TestOTADownloadFatalOn404(t *testing.T) {
	s := newTestServer(t)
	var requests int32
	mux := http.NewServeMux()
	mux.HandleFunc("/pkg.cairnpkg", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		http.Error(w, "gone", http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	_, err := s.otaDownload(context.Background(), nil, testEntry(srv.URL+"/pkg.cairnpkg", []byte("x")), srv.URL, "", hubCred{})
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("404 应立即失败，实际 %v", err)
	}
	if n := atomic.LoadInt32(&requests); n != 1 {
		t.Fatalf("确定性失败不应重试，请求了 %d 次", n)
	}
}

func TestOTADownloadCorruptThenGood(t *testing.T) {
	s := newTestServer(t)
	content := []byte("good-package-content-for-corrupt-test")
	corrupt := make([]byte, len(content)) // 等长但内容错 → 过大小校验、败哈希
	for i := range corrupt {
		corrupt[i] = 'x'
	}
	var requests int32
	mux := http.NewServeMux()
	mux.HandleFunc("/pkg.cairnpkg", func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&requests, 1) == 1 {
			_, _ = w.Write(corrupt)
			return
		}
		_, _ = w.Write(content)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	path, err := s.otaDownload(context.Background(), nil, testEntry(srv.URL+"/pkg.cairnpkg", content), srv.URL, "", hubCred{})
	if err != nil {
		t.Fatalf("损坏后重下应成功: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("最终内容不符")
	}
	if n := atomic.LoadInt32(&requests); n != 2 {
		t.Fatalf("应恰好 2 次请求，实际 %d", n)
	}
}

func TestOTADownload416WithCompletePart(t *testing.T) {
	s := newTestServer(t)
	content := []byte("complete-part-content-416-scenario")
	var requests int32
	mux := http.NewServeMux()
	mux.HandleFunc("/pkg.cairnpkg", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		// .part 已收满时 Range 起点越界 → 416；本场景不做其他响应。
		http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 预置完整 .part（内容即整包）：416 → 直接进入最终校验 → 成功。
	dir := config.DataDir("upgrade-download")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.cairnpkg.part"), content, 0o644); err != nil {
		t.Fatal(err)
	}

	path, err := s.otaDownload(context.Background(), nil, testEntry(srv.URL+"/pkg.cairnpkg", content), srv.URL, "", hubCred{})
	if err != nil {
		t.Fatalf("断点已收满的 416 应校验通过: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("内容不符")
	}
	if n := atomic.LoadInt32(&requests); n != 1 {
		t.Fatalf("应仅 1 次请求（不再重下），实际 %d", n)
	}
}

/* ═══════════════════ M2-5 / M2-6：部署预检 ═══════════════════ */

func manifestFor(mindisk int, minPlatform string) *pack.Manifest {
	return &pack.Manifest{
		Schema: 1, Name: "demo-svc", Version: "1.0.0",
		Os: goruntime.GOOS, Arch: goruntime.GOARCH,
		Entrypoint:         "bin/demo",
		MinDiskMB:          mindisk,
		MinPlatformVersion: minPlatform,
	}
}

func TestPrecheckDeployRejectsBadHealth(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}
	m := manifestFor(0, "")
	m.HealthCheck = json.RawMessage(`{"type":"tcp"}`)
	err := s.precheckDeploy(m)
	if err == nil || !strings.Contains(err.Error(), "host:port") {
		t.Fatalf("没有目标的 TCP 探测应被拒绝，实际 %v", err)
	}
	m.HealthCheck = json.RawMessage(`{"type":"TCP","target":"127.0.0.1:4222"}`)
	err = s.precheckDeploy(m)
	if err == nil || !strings.Contains(err.Error(), "healthCheck.type") {
		t.Fatalf("无法识别的探测类型应被拒绝，实际 %v", err)
	}
	m.HealthCheck = json.RawMessage(`{"type":"tcp","target":"127.0.0.1:4222"}`)
	if err = s.precheckDeploy(m); err != nil {
		t.Fatalf("合法 TCP 探测不应被拒绝: %v", err)
	}
}

func TestPrecheckDeployDisk(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}

	if err := s.precheckDeploy(manifestFor(1, "")); err != nil {
		t.Fatalf("1MB 余量要求不应被拒绝: %v", err)
	}
	err := s.precheckDeploy(manifestFor(1<<20, "")) // 1TB：任何测试环境都不够
	if err == nil || !strings.Contains(err.Error(), "磁盘余量不足") {
		t.Fatalf("超额磁盘要求应被拒绝，实际 %v", err)
	}
}

func TestPrecheckDeployMinPlatformVersion(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}

	old := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = old })

	buildinfo.Version = "v1.2.3"
	if err := s.precheckDeploy(manifestFor(0, "1.0.0")); err != nil {
		t.Fatalf("平台 1.2.3 ≥ 要求 1.0.0 应通过: %v", err)
	}
	err := s.precheckDeploy(manifestFor(0, "2.0.0"))
	if err == nil || !strings.Contains(err.Error(), "低于包要求的最低平台版本") {
		t.Fatalf("平台 1.2.3 < 要求 2.0.0 应拒绝，实际 %v", err)
	}
	// 等版本要求：平台版本 == 要求版本 → 通过。
	err = s.precheckDeploy(manifestFor(0, "1.2.3"))
	if err != nil {
		t.Fatalf("平台 1.2.3 ≥ 要求 1.2.3 应通过，实际 %v", err)
	}

	// 平台版本不可解析（开发形态）：跳过门控，不阻断。
	buildinfo.Version = "dev-build"
	if err := s.precheckDeploy(manifestFor(0, "9.9.9")); err != nil {
		t.Fatalf("不可解析版本应跳过门控，实际 %v", err)
	}
}

/* ═══════════════════ M2-8：升级台账 ═══════════════════ */

func TestRecordUpgradeRecordOnTaskFinish(t *testing.T) {
	s := newTestServer(t)

	// 成功任务。
	task := s.Tasks.Submit("upgrade", "local", "svc-ok", "1.0.0", "1.1.0",
		func(ctx context.Context, t *upgradeTask) error { return nil })
	var okRec store.UpgradeRecord
	waitUntil(t, func() bool {
		return s.DB.Where("task_id = ?", task.ID).First(&okRec).Error == nil
	}, "成功任务台账落库")
	if okRec.Status != "success" || okRec.Operator != "user" || okRec.Mode != "upgrade" ||
		okRec.Source != "local" || okRec.FromVersion != "1.0.0" || okRec.ToVersion != "1.1.0" {
		t.Fatalf("成功台账字段不符: %+v", okRec)
	}
	if okRec.DurationMs < 0 {
		t.Fatalf("耗时不应为负: %d", okRec.DurationMs)
	}

	// 失败任务：错误原因入台账（EventLog 旧口径只记成功，这是台账的补位点）。
	task2 := s.Tasks.Submit("install", "ota", "svc-fail", "", "2.0.0",
		func(ctx context.Context, t *upgradeTask) error { return errors.New("boom") })
	var failRec store.UpgradeRecord
	waitUntil(t, func() bool {
		return s.DB.Where("task_id = ?", task2.ID).First(&failRec).Error == nil
	}, "失败任务台账落库")
	if failRec.Status != "failed" || failRec.Detail != "boom" {
		t.Fatalf("失败台账字段不符: %+v", failRec)
	}
}

func TestUpgradeRecordsEndpoint(t *testing.T) {
	s := newTestServer(t)

	// 台账有数据：结构化字段直出。
	s.DB.Create(&store.UpgradeRecord{
		TaskID: "up-abcd1234", ServiceID: 7, ServiceName: "svc-x",
		Mode: "upgrade", Source: "ota", FromVersion: "1.0.0", ToVersion: "1.1.0",
		Status: "success", Operator: "user", DurationMs: 3210,
		Detail:     "部署完成：svc-x 1.0.0 → 1.1.0（source=ota）",
		FinishedAt: time.Now(),
	})

	rec := httptest.NewRecorder()
	s.UpgradeRecords(rec, httptest.NewRequest(http.MethodGet, "/api/upgrade/records", nil))

	var resp struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败: %v\n%s", err, rec.Body.String())
	}
	if resp.Code != 0 || len(resp.Data) != 1 {
		t.Fatalf("应返回 1 条记录: code=%d len=%d", resp.Code, len(resp.Data))
	}
	row := resp.Data[0]
	for key, want := range map[string]any{
		"source": "ota", "mode": "upgrade", "status": "success",
		"operator": "user", "name": "svc-x",
		"fromVersion": "1.0.0", "toVersion": "1.1.0", "level": "info",
	} {
		if row[key] != want {
			t.Fatalf("字段 %s = %v，期望 %v", key, row[key], want)
		}
	}
	if v, ok := row["durationMs"].(float64); !ok || v != 3210 {
		t.Fatalf("durationMs 应为 3210，实际 %v", row["durationMs"])
	}
}

// TestUpgradeRecordsDoNotReadEventLog 升级历史只来自结构化台账：
// 台账为空时返回空列表，不再回落读取事件表里旧的升级事件。
func TestUpgradeRecordsDoNotReadEventLog(t *testing.T) {
	s := newTestServer(t)

	s.DB.Create(&store.EventLog{
		Type: "upgrade", Level: "info", ServiceID: 3,
		Message: "部署完成：old-svc（旧口径）", CreatedAt: time.Now(),
	})

	rec := httptest.NewRecorder()
	s.UpgradeRecords(rec, httptest.NewRequest(http.MethodGet, "/api/upgrade/records", nil))

	var resp struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败: %v", err)
	}
	if len(resp.Data) != 0 {
		t.Fatalf("台账为空时应返回空列表，实际 %d 条: %v", len(resp.Data), resp.Data)
	}
}

func TestSelectIndexEntryPinsVersion(t *testing.T) {
	idx := &pack.ServicesIndex{Packages: []pack.IndexEntry{
		{Name: "demo", Version: "1.0.0", Os: "windows", Arch: "amd64"},
		{Name: "demo", Version: "1.2.0", Os: "windows", Arch: "amd64"},
	}}
	pinned := selectIndexEntry(idx, "demo", "1.0.0", "windows", "amd64")
	if pinned == nil || pinned.Version != "1.0.0" {
		t.Fatalf("指定版本应命中 1.0.0，得到 %#v", pinned)
	}
	latest := selectIndexEntry(idx, "demo", "", "windows", "amd64")
	if latest == nil || latest.Version != "1.2.0" {
		t.Fatalf("未指定版本应取最新，得到 %#v", latest)
	}
	if selectIndexEntry(idx, "demo", "9.9.9", "windows", "amd64") != nil {
		t.Fatal("不存在的锁定版本应为空")
	}
}

// TestUpgradeCheckNoAccountReason 地址已填但没有账户时，不把原因说成服务器不可达。
func TestUpgradeCheckNoAccountReason(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/upgrade/check", nil)
	w := httptest.NewRecorder()
	s.UpgradeCheck(w, req)
	if strings.Contains(w.Body.String(), `"reason"`) {
		t.Fatalf("未配置地址时不应带 reason: %s", w.Body.String())
	}

	saveSettingsOK(t, s, `{"ota":{"serverUrl":"http://127.0.0.1:9"}}`)
	w = httptest.NewRecorder()
	s.UpgradeCheck(w, req)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `"reason":"no_account"`) || !strings.Contains(body, `"offline":true`) {
		t.Fatalf("缺账户应回落内置清单并标明 no_account，得到 %d %s", w.Code, body)
	}
}

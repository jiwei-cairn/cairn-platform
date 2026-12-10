package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	goruntime "runtime"
)

// stagedFile 在上传暂存目录里造一个「已上传」的文件，返回它的绝对路径。
func stagedFile(t *testing.T, name, body string) string {
	t.Helper()
	dir := config.UploadsDir("t-" + name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func callInstall(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/services/install", strings.NewReader(body))
	w := httptest.NewRecorder()
	s.InstallService(w, req)
	return w
}

// TestFormInstallProducesExportablePackage 用表单安装（散装文件）装进来的服务，
// 要带上与安装包同格式的文件清单：之后能导出、能发布。
func TestFormInstallProducesExportablePackage(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := newTestServer(t)

	bin := stagedFile(t, "demo.exe", "binary")
	lib := stagedFile(t, "lib.dll", "dependency")
	conf := stagedFile(t, "app.conf", "k=v\n")
	body := `{"manifest":{"name":"demo","displayName":"示例","version":"1.0.0","serviceType":"native",` +
		`"args":["-c","config/app.conf"],"healthCheck":{"type":"tcp","target":"127.0.0.1:4222"},` +
		`"logPolicy":{"maxSizeMB":16,"maxBackups":5}},` +
		`"overrides":{"enabled":true,"autoStart":false,"localBinary":` + jsonStr(bin) +
		`,"extraBinaries":[` + jsonStr(lib) + `],"initialConfig":` + jsonStr(conf) + `},"source":"manual"}`

	w := callInstall(t, s, body)
	if w.Code != http.StatusOK {
		t.Fatalf("表单安装应成功，得到 %d: %s", w.Code, w.Body.String())
	}

	var def store.Service
	if err := s.DB.First(&def, "name = ?", "demo").Error; err != nil {
		t.Fatal(err)
	}
	var m pack.Manifest
	if err := json.Unmarshal(def.Manifest, &m); err != nil {
		t.Fatalf("存档的清单应能按安装包格式解析: %v", err)
	}
	if m.Entrypoint != "bin/demo.exe" || m.Os == "" || m.Arch == "" {
		t.Fatalf("清单入口或平台信息不符: %+v", m)
	}
	got := map[string]string{}
	for _, f := range m.Files {
		got[f.Path] = f.Role
	}
	want := map[string]string{
		"bin/demo.exe":         pack.RoleBinary,
		"dependencies/lib.dll": pack.RoleDependency,
		"config/app.conf":      pack.RoleConfig,
	}
	for p, role := range want {
		if got[p] != role {
			t.Errorf("清单里 %s 的角色应为 %s，得到 %q（全部：%v）", p, role, got[p], got)
		}
	}
	if _, has := got["manifest.json"]; has {
		t.Errorf("manifest.json 本身不应登记进文件清单: %v", got)
	}
	for _, f := range m.Files {
		if len(f.Sha256) != 64 || f.SizeBytes <= 0 {
			t.Errorf("清单条目 %s 的校验值或大小不完整: %+v", f.Path, f)
		}
	}

	// 表单里填写的运行策略要带进清单。
	var hc struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(m.HealthCheck, &hc)
	if hc.Type != "tcp" || len(m.Args) != 2 {
		t.Errorf("清单应带上表单里的健康检查与启动参数: hc=%s args=%v", hc.Type, m.Args)
	}

	// 能导出安装包。
	pkgPath, name, err := s.buildExportPackage(&def)
	if err != nil {
		t.Fatalf("表单安装的服务应能导出: %v", err)
	}
	defer os.Remove(pkgPath)
	if name != "demo-1.0.0-"+goruntime.GOOS+"-"+goruntime.GOARCH+".cairnpkg" {
		t.Errorf("导出文件名不符: %s", name)
	}
	p, err := pack.Open(pkgPath)
	if err != nil {
		t.Fatalf("导出的包应能正常打开: %v", err)
	}
	defer p.Close()
	if len(p.Manifest.Files) != 3 || p.Manifest.Entrypoint != "bin/demo.exe" {
		t.Errorf("导出包的清单不符: %+v", p.Manifest)
	}
}

// TestFormInstallRejectsBadVersionAndPolicy 表单安装的预检与安装包、保存服务定义同一条规则。
func TestFormInstallRejectsBadVersionAndPolicy(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := newTestServer(t)
	bin := stagedFile(t, "demo.exe", "binary")

	cases := map[string]string{
		"版本号不规范":  `"version":"2026.1"`,
		"重启模式不合法": `"version":"1.0.0","restartPolicy":{"mode":"always"}`,
		"数值超出范围":  `"version":"1.0.0","restartPolicy":{"mode":"backoff","backoffBase":-3}`,
	}
	for name, fields := range cases {
		body := `{"manifest":{"name":"demo","displayName":"示例","serviceType":"native",` + fields + `},` +
			`"overrides":{"localBinary":` + jsonStr(bin) + `},"source":"manual"}`
		w := callInstall(t, s, body)
		if w.Code != http.StatusConflict {
			t.Errorf("%s：应被预检拒绝（409），得到 %d: %s", name, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"issues"`) {
			t.Errorf("%s：应返回具体问题列表", name)
		}
	}
	var n int64
	s.DB.Model(&store.Service{}).Count(&n)
	if n != 0 {
		t.Errorf("被拒绝的安装不应留下服务记录，得到 %d 条", n)
	}
}

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// configfile_test.go — 配置文件路径规范与定位。
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	goruntime "runtime"
)

// TestNormalizeCfgPath 只做去空白与分隔符统一；路径形态本身不被改写。
func TestNormalizeCfgPath(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"  config/app.conf  ", "config/app.conf"},
		{`config\nats.conf`, "config/nats.conf"}, // 反斜杠只是输入写法，统一为 /
		{"./config/app.conf", "config/app.conf"},
		{"", ""},
		// 以下形态原样保留，由 locateConfigFile 判为不合法。
		{"/opt/cairn/services/linux/arm64/svc/config/x.conf", "/opt/cairn/services/linux/arm64/svc/config/x.conf"},
		{`E:\cairn\services\windows\amd64\svc\config\x.conf`, "E:/cairn/services/windows/amd64/svc/config/x.conf"},
		{"services/windows/amd64/nats-server/config/nats-server.conf", "services/windows/amd64/nats-server/config/nats-server.conf"},
		{"svc/app.conf", "svc/app.conf"},
	}
	for _, c := range cases {
		if got := normalizeCfgPath(c.raw); got != c.want {
			t.Errorf("normalizeCfgPath(%q) = %q，期望 %q", c.raw, got, c.want)
		}
	}
}

// seedConfigFile 在服务产物目录下放一个配置文件，返回其绝对路径。
func seedConfigFile(t *testing.T, svcName, rel string) string {
	t.Helper()
	confFile := filepath.Join(config.ServicesDir(goruntime.GOOS, goruntime.GOARCH), svcName, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(confFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(confFile, []byte("port: 4222"), 0o644); err != nil {
		t.Fatal(err)
	}
	return confFile
}

// TestLocateConfigFileRelative 标准相对路径能定位到服务产物目录下的文件。
func TestLocateConfigFileRelative(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}
	svcName := "nats-server"
	confFile := seedConfigFile(t, svcName, "config/nats-server.conf")

	def := &store.Service{Name: svcName,
		ConfigFile: []byte(`{"path":"config/nats-server.conf","applyMode":"restart"}`)}
	abs, rel, loc, err := s.locateConfigFile(def)
	if err != nil {
		t.Fatalf("标准相对路径应能定位: %v", err)
	}
	if rel != "config/nats-server.conf" || loc != "product" {
		t.Fatalf("定位结果不符: rel=%q loc=%q", rel, loc)
	}
	if abs != confFile {
		t.Fatalf("绝对路径不符: %q vs %q", abs, confFile)
	}

	// 数据目录优先：两处都有时取 data。
	dataConf := filepath.Join(config.DataDir(svcName), "config", "nats-server.conf")
	if err := os.MkdirAll(filepath.Dir(dataConf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataConf, []byte("port: 9999"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, loc3, err3 := s.locateConfigFile(def); err3 != nil || loc3 != "data" {
		t.Fatalf("两处都有时应优先数据目录: loc=%q err=%v", loc3, err3)
	}
}

// TestLocateConfigFileRejectsNonRelative 只接受相对服务根的路径；其他写法不再被改写，直接报错。
func TestLocateConfigFileRejectsNonRelative(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}
	svcName := "nats-server"
	// 文件确实存在，但路径写法不合规时仍必须报错。
	seedConfigFile(t, svcName, "config/nats-server.conf")
	abs := filepath.ToSlash(filepath.Join(config.ServicesDir(goruntime.GOOS, goruntime.GOARCH), svcName, "config", "nats-server.conf"))

	bad := map[string]string{
		"绝对路径（POSIX）":      "/opt/cairn/services/linux/arm64/svc/config/nats-server.conf",
		"本机绝对路径":           abs,
		"盘符绝对路径":           "E:/cairn/services/windows/amd64/nats-server/config/nats-server.conf",
		"相对但带 services 前缀": "services/" + goruntime.GOOS + "/" + goruntime.GOARCH + "/" + svcName + "/config/nats-server.conf",
		"带服务名前缀":           svcName + "/config/nats-server.conf",
		"上级目录穿越":           "../../etc/passwd",
	}
	for name, path := range bad {
		def := &store.Service{Name: svcName,
			ConfigFile: []byte(`{"path":"` + path + `","applyMode":"restart"}`)}
		if _, _, _, err := s.locateConfigFile(def); err == nil {
			t.Errorf("%s：路径 %q 应被拒绝", name, path)
		}
	}
}

// TestLocateConfigFileEmpty 未配置路径时的提示。
func TestLocateConfigFileEmpty(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}
	def := &store.Service{Name: "svc", ConfigFile: []byte(`{"applyMode":"restart"}`)}
	if _, _, _, err := s.locateConfigFile(def); err == nil {
		t.Fatal("未配置路径应报错")
	}
}

func shellValidateCmd(fail bool) string {
	if goruntime.GOOS == "windows" {
		if fail {
			return "echo bad-config& exit /b 1"
		}
		return "exit /b 0"
	}
	if fail {
		return "echo bad-config; exit 1"
	}
	return "exit 0"
}

func seedCfgService(t *testing.T, s *Server, validateCmd string) (int, string) {
	t.Helper()
	conf := seedConfigFile(t, "cfg-demo", "config/app.conf")
	raw, err := json.Marshal(map[string]string{
		"path":        "config/app.conf",
		"validateCmd": validateCmd,
		"applyMode":   "restart",
	})
	if err != nil {
		t.Fatal(err)
	}
	def := store.Service{Name: "cfg-demo", Version: "1.0.0", Enabled: true, ConfigFile: raw}
	if err := s.DB.Create(&def).Error; err != nil {
		t.Fatal(err)
	}
	return def.ID, conf
}

func callPutConfig(t *testing.T, s *Server, id int, content string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"content": content})
	if err != nil {
		t.Fatal(err)
	}
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.Itoa(id))
	req := httptest.NewRequest(http.MethodPut, "/api/services/"+strconv.Itoa(id)+"/configfile", bytes.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	s.PutConfigfile(w, req)
	return w
}

// TestPutConfigfileRejectsWhenValidateFails 校验命令失败时不写入。
func TestPutConfigfileRejectsWhenValidateFails(t *testing.T) {
	s := newTestServer(t)
	id, conf := seedCfgService(t, s, shellValidateCmd(true))
	w := callPutConfig(t, s, id, "port: 1\n")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("校验失败应返回 400，得到 %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !bytes.Contains(w.Body.Bytes(), []byte("配置校验未通过")) || !bytes.Contains(w.Body.Bytes(), []byte("bad-config")) {
		t.Fatalf("应带回命令输出: %s", body)
	}
	got, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "port: 4222" {
		t.Fatalf("校验失败不应改文件，得到 %q", got)
	}
}

// TestPutConfigfileSavesWhenValidatePasses 校验通过后才写入。
func TestPutConfigfileSavesWhenValidatePasses(t *testing.T) {
	s := newTestServer(t)
	id, conf := seedCfgService(t, s, shellValidateCmd(false))
	w := callPutConfig(t, s, id, "port: 9\n")
	if w.Code != http.StatusOK {
		t.Fatalf("校验通过应保存，得到 %d: %s", w.Code, w.Body.String())
	}
	got, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "port: 9\n" {
		t.Fatalf("文件应更新，得到 %q", got)
	}
}

// TestPutConfigfileSavesWhenNoValidateCmd 没声明校验命令时仍直接保存。
func TestPutConfigfileSavesWhenNoValidateCmd(t *testing.T) {
	s := newTestServer(t)
	id, conf := seedCfgService(t, s, "")
	w := callPutConfig(t, s, id, "port: 7\n")
	if w.Code != http.StatusOK {
		t.Fatalf("未配置校验命令应直接保存，得到 %d: %s", w.Code, w.Body.String())
	}
	got, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "port: 7\n" {
		t.Fatalf("文件应更新，得到 %q", got)
	}
}

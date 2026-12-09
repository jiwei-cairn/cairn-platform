// configfile_test.go — 配置文件路径规范与定位。
package api

import (
	"os"
	"path/filepath"
	"testing"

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

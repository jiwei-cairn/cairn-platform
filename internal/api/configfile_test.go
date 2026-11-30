// configfile_test.go — 配置文件路径归一与定位。
package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	goruntime "runtime"
)

// TestNormalizeCfgPath 三种历史形态都归一为包内相对路径。
func TestNormalizeCfgPath(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		svc  string
		want string
	}{
		{"标准相对路径", "config/app.conf", "nats-server", "config/app.conf"},
		{"反斜杠相对路径", `config\nats.conf`, "nats-server", "config/nats.conf"},
		// 用户实际报错的形态：相对路径但带完整 services 前缀（无盘符）。
		{"services 前缀相对路径", `services\windows\amd64\nats-server\config\nats-server.conf`,
			"nats-server", "config/nats-server.conf"},
		{"windows 绝对路径", `E:\cairn\services\windows\amd64\nats-server\config\x.conf`,
			"nats-server", "config/x.conf"},
		{"posix 绝对路径", "/opt/cairn/services/linux/arm64/nats-server/config/x.conf",
			"nats-server", "config/x.conf"},
		// deploy 旧实现：带服务名前缀。
		{"服务名前缀", "nats-server/app.conf", "nats-server", "app.conf"},
		{"服务名前缀+子目录", "nats-server/config/app.conf", "nats-server", "config/app.conf"},
		{"空值", "", "svc", ""},
	}
	for _, c := range cases {
		if got := normalizeCfgPath(c.raw, c.svc); got != c.want {
			t.Errorf("%s: normalizeCfgPath(%q) = %q，期望 %q", c.name, c.raw, got, c.want)
		}
	}
}

// TestLocateConfigFileLegacyAbsolutePath 历史绝对路径数据仍能被定位到。
func TestLocateConfigFileLegacyAbsolutePath(t *testing.T) {
	root := t.TempDir()
	config.ResetRootForTest(root)
	s := &Server{}

	svcName := "nats-server"
	prodDir := filepath.Join(config.ServicesDir(goruntime.GOOS, goruntime.GOARCH), svcName)
	confDir := filepath.Join(prodDir, "config")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatal(err)
	}
	confFile := filepath.Join(confDir, "nats-server.conf")
	if err := os.WriteFile(confFile, []byte("port: 4222"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 历史数据：path 存的是绝对路径。
	def := &store.Service{
		Name:       svcName,
		ConfigFile: []byte(`{"path":"` + filepath.ToSlash(confFile) + `","applyMode":"restart"}`),
	}
	abs, rel, loc, err := s.locateConfigFile(def)
	if err != nil {
		t.Fatalf("历史绝对路径应能定位: %v", err)
	}
	if rel != "config/nats-server.conf" {
		t.Fatalf("归一后相对路径不符: %q", rel)
	}
	if loc != "product" {
		t.Fatalf("应命中产物目录，实际 %q", loc)
	}
	if abs != confFile {
		t.Fatalf("绝对路径不符: %q vs %q", abs, confFile)
	}

	// 标准相对路径同样可定位。
	def2 := &store.Service{
		Name:       svcName,
		ConfigFile: []byte(`{"path":"config/nats-server.conf","applyMode":"restart"}`),
	}
	if _, rel2, _, err2 := s.locateConfigFile(def2); err2 != nil || rel2 != "config/nats-server.conf" {
		t.Fatalf("标准相对路径应能定位: rel=%q err=%v", rel2, err2)
	}

	// 数据目录优先：两处都有时取 data。
	dataConf := filepath.Join(config.DataDir(svcName), "config", "nats-server.conf")
	if err := os.MkdirAll(filepath.Dir(dataConf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataConf, []byte("port: 9999"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, loc3, err3 := s.locateConfigFile(def2)
	if err3 != nil {
		t.Fatal(err3)
	}
	if loc3 != "data" {
		t.Fatalf("两处都有时应优先数据目录，实际 %q", loc3)
	}
}

// TestLocateConfigFileTraversalRejected 穿越路径被拒绝。
func TestLocateConfigFileTraversalRejected(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}
	def := &store.Service{
		Name:       "svc",
		ConfigFile: []byte(`{"path":"../../etc/passwd","applyMode":"restart"}`),
	}
	if _, _, _, err := s.locateConfigFile(def); err == nil {
		t.Fatal("穿越路径应被拒绝")
	}
}

// export_test.go — 导出/发布共用的打包路径：以安装清单快照为准。
package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	goruntime "runtime"
)

// seedInstalledService 造一个「经安装包装入」的服务：产物目录 + 清单快照。
func seedInstalledService(t *testing.T, name string) store.Service {
	t.Helper()
	svcDir := filepath.Join(config.ServicesDir(goruntime.GOOS, goruntime.GOARCH), name)
	for _, d := range []string{"bin", "config"} {
		if err := os.MkdirAll(filepath.Join(svcDir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	binBody, cfgBody := []byte("binary"), []byte("k=v\n")
	if err := os.WriteFile(filepath.Join(svcDir, "bin", name+".exe"), binBody, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svcDir, "config", "app.conf"), cfgBody, 0o644); err != nil {
		t.Fatal(err)
	}
	entry := func(b []byte, p, role string) pack.FileEntry {
		sum := sha256.Sum256(b)
		return pack.FileEntry{Path: p, Sha256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(b)), Role: role}
	}
	m := &pack.Manifest{
		Schema: pack.SchemaVersion, Name: name, Version: "1.2.0", Os: goruntime.GOOS, Arch: goruntime.GOARCH,
		Entrypoint: "bin/" + name + ".exe", DisplayName: "示例服务",
		Files: []pack.FileEntry{
			entry(binBody, "bin/"+name+".exe", pack.RoleBinary),
			entry(cfgBody, "config/app.conf", pack.RoleConfig),
		},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return store.Service{
		Name: name, Version: "1.2.0", Summary: "摘要", ServiceType: "native",
		ExePath: filepath.Join(svcDir, "bin", name+".exe"), Manifest: raw,
	}
}

// TestBuildExportPackageFromSnapshot 有清单快照的服务按快照导出，内容与快照一致。
func TestBuildExportPackageFromSnapshot(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}
	def := seedInstalledService(t, "demo")

	pkgPath, name, err := s.buildExportPackage(&def)
	if err != nil {
		t.Fatalf("应可导出: %v", err)
	}
	defer os.Remove(pkgPath)
	if name != "demo-1.2.0-"+goruntime.GOOS+"-"+goruntime.GOARCH+".cairnpkg" {
		t.Fatalf("命名不符: %s", name)
	}
	p, err := pack.Open(pkgPath)
	if err != nil {
		t.Fatalf("产物包打开失败: %v", err)
	}
	defer p.Close()
	m := p.Manifest
	if m.Name != "demo" || m.Version != "1.2.0" || m.Entrypoint != "bin/demo.exe" || m.DisplayName != "示例服务" {
		t.Fatalf("清单字段不符: %+v", m)
	}
	roles := map[string]string{}
	for _, f := range m.Files {
		roles[f.Path] = f.Role
	}
	if roles["bin/demo.exe"] != pack.RoleBinary || roles["config/app.conf"] != pack.RoleConfig || len(roles) != 2 {
		t.Fatalf("包内文件不符: %v", roles)
	}
}

// TestBuildExportPackageRequiresSnapshot 没有清单快照的服务不能导出：不再从磁盘合成清单。
func TestBuildExportPackageRequiresSnapshot(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}
	def := seedInstalledService(t, "demo")

	cases := map[string]func(*store.Service){
		"没有清单记录":        func(d *store.Service) { d.Manifest = nil },
		"清单里没有文件列表":     func(d *store.Service) { d.Manifest = []byte(`{"name":"demo","entrypoint":"bin/demo.exe"}`) },
		"清单里没有入口程序":     func(d *store.Service) { d.Manifest = []byte(`{"name":"demo","files":[{"path":"bin/demo.exe"}]}`) },
		"清单内容不是合法 JSON": func(d *store.Service) { d.Manifest = []byte(`{broken`) },
		"没有版本记录":        func(d *store.Service) { d.Version = "" },
	}
	for name, mutate := range cases {
		d := def
		mutate(&d)
		if _, _, err := s.buildExportPackage(&d); err == nil {
			t.Errorf("%s：不应能导出", name)
		} else if !strings.Contains(err.Error(), "导出") {
			t.Errorf("%s：报错应说明无法导出，得到 %v", name, err)
		}
	}
}

// TestBuildExportPackageMissingFile 快照里登记的文件在磁盘上缺失时报错。
func TestBuildExportPackageMissingFile(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}
	def := seedInstalledService(t, "demo")
	if err := os.Remove(filepath.Join(config.ServicesDir(goruntime.GOOS, goruntime.GOARCH), "demo", "config", "app.conf")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.buildExportPackage(&def); err == nil {
		t.Fatal("登记文件缺失时不应能导出")
	}
}

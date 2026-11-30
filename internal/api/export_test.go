// export_test.go — 导出/发布共用的打包路径：快照优先、无快照时磁盘合成。
package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	goruntime "runtime"
)

// TestBuildExportPackageSynthesized 旧式安装（无 files[] 快照）：
// 从磁盘现场合成清单并打包，entrypoint/角色分类正确。
func TestBuildExportPackageSynthesized(t *testing.T) {
	config.ResetRootForTest(t.TempDir())
	s := &Server{}

	svcDir := filepath.Join(config.ServicesDir(goruntime.GOOS, goruntime.GOARCH), "legacy")
	if err := os.MkdirAll(filepath.Join(svcDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(svcDir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svcDir, "bin", "legacy.exe"), []byte("legacy-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svcDir, "config", "app.conf"), []byte("k=v\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 元文件与过渡文件不应入包。
	if err := os.WriteFile(filepath.Join(svcDir, "manifest.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svcDir, "bin", "legacy.exe.old"), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	def := store.Service{
		Name: "legacy", Version: "0.9.0",
		ExePath: filepath.Join(svcDir, "bin", "legacy.exe"),
		Summary: "旧式服务", ServiceType: "native",
		// Manifest / ConfigFile 均为空：旧式安装无 files[] 快照。
	}
	pkgPath, name, err := s.buildExportPackage(&def)
	if err != nil {
		t.Fatalf("无快照服务应可导出（磁盘合成）: %v", err)
	}
	defer os.Remove(pkgPath)
	if name != "legacy-0.9.0-"+goruntime.GOOS+"-"+goruntime.GOARCH+".cairnpkg" {
		t.Fatalf("命名不符: %s", name)
	}

	p, err := pack.Open(pkgPath)
	if err != nil {
		t.Fatalf("产物包打开失败: %v", err)
	}
	defer p.Close()
	m := p.Manifest
	if m.Name != "legacy" || m.Version != "0.9.0" || m.Entrypoint != "bin/legacy.exe" {
		t.Fatalf("清单字段不符: %+v", m)
	}
	if m.DisplayName != "旧式服务" {
		t.Fatalf("展示名应取自服务摘要: %q", m.DisplayName)
	}
	roles := map[string]string{}
	for _, f := range m.Files {
		roles[f.Path] = f.Role
	}
	if roles["bin/legacy.exe"] != pack.RoleBinary {
		t.Fatalf("entrypoint 应为 binary 角色: %v", roles)
	}
	if roles["config/app.conf"] != pack.RoleConfig {
		t.Fatalf("config/ 前缀应为 config 角色: %v", roles)
	}
	if _, has := roles["manifest.json"]; has {
		t.Fatalf("manifest.json 不应入包: %v", roles)
	}
	if _, has := roles["bin/legacy.exe.old"]; has {
		t.Fatalf(".old 过渡文件不应入包: %v", roles)
	}
}

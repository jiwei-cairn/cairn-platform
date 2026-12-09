// linux_compat_test.go — Linux 兼容性回归测试。
//
// 覆盖本轮排查出的三个平台相关缺陷：
//  1. writeFileAtomicPath 的 umask 权限削减（Linux 特有）
//  2. 配置路径的盘符判定（"a:b" 不是绝对路径）
//  3. posixShell 在非标准 rootfs 下的探测
//
// 权限相关用例在 Windows 上自动跳过（chmod 语义不同）。
package api

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWriteFileAtomicPathPreservesMode Linux 上保存配置必须保留原权限。
//
// 关键点：os.WriteFile 的 perm 会被 umask 削减，而 rename 后新文件权限
// 取自临时文件——若不显式 Chmod，0640 的报告类配置会被降级为 0644。
func TestWriteFileAtomicPathPreservesMode(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("权限语义仅 POSIX 有意义（Windows 无 Unix 权限位）")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "app.conf")
	if err := os.WriteFile(path, []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	// 确保起始权限正确（umask 可能已影响 WriteFile）。
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}

	if err := writeFileAtomicPath(path, []byte("new"), 0o640); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0o640 {
		t.Fatalf("权限未保留：期望 0640，实际 %04o（umask 削减未被补偿）", got)
	}
	// 内容确实更新。
	if raw, _ := os.ReadFile(path); string(raw) != "new" {
		t.Fatalf("内容未更新: %q", string(raw))
	}
	// 临时文件不残留。
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("残留 .tmp 临时文件")
	}
}

// TestHasDrivePrefix 盘符判定只认「字母 + 冒号 + 分隔符」：
// "a:b" 在 Linux 上是合法的相对路径，不能被当成绝对路径。
func TestHasDrivePrefix(t *testing.T) {
	yes := []string{"C:/x", "d:/conf", "Z:/a/b"}
	no := []string{"a:b/c", "d:conf", "", "ab:/x", ":/x", "/c:/x"}
	for _, p := range yes {
		if !hasDrivePrefix(p) {
			t.Errorf("hasDrivePrefix(%q) 应为真", p)
		}
	}
	for _, p := range no {
		if hasDrivePrefix(p) {
			t.Errorf("hasDrivePrefix(%q) 应为假", p)
		}
	}
}

// TestPosixShellResolvable 探测到的 shell 必须真实存在（POSIX 平台）。
func TestPosixShellResolvable(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("仅 POSIX 平台")
	}
	sh := posixShell()
	st, err := os.Stat(sh)
	if err != nil {
		t.Fatalf("posixShell() 返回不可用的路径 %q: %v", sh, err)
	}
	if st.IsDir() {
		t.Fatalf("posixShell() 返回了目录 %q", sh)
	}
}

// TestWriteFileAtomicPathOnLinuxSlashPaths 正斜杠相对路径在 Linux 上可正常保存。
func TestWriteFileAtomicPathOnLinuxSlashPaths(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("仅 POSIX 平台")
	}
	dir := t.TempDir()
	sub := filepath.Join(dir, "config")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sub, "app.conf")
	if err := os.WriteFile(path, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomicPath(path, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "b" {
		t.Fatalf("内容未更新: %q", string(raw))
	}
}

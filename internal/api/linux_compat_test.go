// linux_compat_test.go — Linux 兼容性回归测试。
//
// 覆盖本轮排查出的三个平台相关缺陷：
//  1. writeFileAtomicPath 的 umask 权限削减（Linux 特有）
//  2. normalizeCfgPath 的盘符误判（"a:b" 不是绝对路径）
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

// TestNormalizeCfgPathNoDriveFalsePositive 盘符判定要求「字母 + 冒号 + 分隔符」。
//
// 注意：含裸冒号的路径（"conf:backup/x.conf"）在 Windows 上会被 filepath.Clean
// 前置 "./"（冒号是 Windows 非法文件名字符），Linux 上则原样保留——因此
// 冒号用例只在 POSIX 平台断言，跨平台的盘符用例两边都跑。
func TestNormalizeCfgPathNoDriveFalsePositive(t *testing.T) {
	// 跨平台可断言的：真正的盘符形态必须被剥离。
	if got := normalizeCfgPath("C:/root/services/linux/amd64/svc/config/x.conf", "svc"); got != "config/x.conf" {
		t.Errorf("盘符绝对路径未剥离: %q", got)
	}
	if got := normalizeCfgPath("svc/app.conf", "svc"); got != "app.conf" {
		t.Errorf("服务名前缀未剥离: %q", got)
	}

	if os.PathSeparator != '/' {
		return // 以下用例依赖 POSIX 对冒号的处理
	}
	// Linux 上 "a:b" 是合法相对路径：不是盘符（缺分隔符），不应被当作绝对路径。
	for _, c := range []struct{ raw, want string }{
		{"a:b", "a:b"},
		{"conf:backup/x.conf", "conf:backup/x.conf"},
	} {
		if got := normalizeCfgPath(c.raw, "svc"); got != c.want {
			t.Errorf("normalizeCfgPath(%q) = %q，期望 %q（盘符误判）", c.raw, got, c.want)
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

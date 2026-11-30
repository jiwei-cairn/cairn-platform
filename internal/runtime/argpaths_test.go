// argpaths_test.go — 启动参数相对路径解析（方案 A）与预检探针。
package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

// setupDirs 构造「数据目录 / 产物目录」两棵树。
func setupDirs(t *testing.T) (workDir, prodDir string) {
	t.Helper()
	base := t.TempDir()
	workDir = filepath.Join(base, "data", "svc")
	prodDir = filepath.Join(base, "services", "svc")
	for _, d := range []string{workDir, prodDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveArgsProductDirFallback(t *testing.T) {
	workDir, prodDir := setupDirs(t)
	// 配置只在产物目录（随包发行）——即 nats-server 的实际情形。
	writeFile(t, filepath.Join(prodDir, "config", "nats.conf"), "port: 4222")

	args := []string{"-c", "./config/nats.conf", "-m", "8222"}
	out, rewrites := ResolveArgs(args, workDir, prodDir)

	if out[1] == "./config/nats.conf" {
		t.Fatalf("应改写为产物目录绝对路径，实际仍为原值")
	}
	if !filepath.IsAbs(out[1]) {
		t.Fatalf("改写结果应为绝对路径: %q", out[1])
	}
	if filepath.Base(out[1]) != "nats.conf" {
		t.Fatalf("改写后文件名不符: %q", out[1])
	}
	if _, err := os.Stat(out[1]); err != nil {
		t.Fatalf("改写后的路径不可访问: %v", err)
	}
	if len(rewrites) != 1 || rewrites[0].From != "./config/nats.conf" {
		t.Fatalf("改写记录不符: %+v", rewrites)
	}
	// 非路径参数不得改动。
	if out[0] != "-c" || out[2] != "-m" || out[3] != "8222" {
		t.Fatalf("非路径参数被误改: %v", out)
	}
	// 入参不被就地修改。
	if args[1] != "./config/nats.conf" {
		t.Fatalf("入参被就地修改: %q", args[1])
	}
}

func TestResolveArgsWorkDirPriority(t *testing.T) {
	workDir, prodDir := setupDirs(t)
	// 两处都有：数据目录优先（服务自改的配置在 data 下，尊重 P2）。
	writeFile(t, filepath.Join(workDir, "config", "nats.conf"), "from-data")
	writeFile(t, filepath.Join(prodDir, "config", "nats.conf"), "from-product")

	out, rewrites := ResolveArgs([]string{"-c", "./config/nats.conf"}, workDir, prodDir)
	if out[1] != "./config/nats.conf" {
		t.Fatalf("数据目录已存在时应保持原样，实际 %q", out[1])
	}
	if len(rewrites) != 0 {
		t.Fatalf("不应有改写: %+v", rewrites)
	}
}

func TestResolveArgsMissingKeptAsIs(t *testing.T) {
	workDir, prodDir := setupDirs(t)
	out, rewrites := ResolveArgs([]string{"-c", "./config/nope.conf"}, workDir, prodDir)
	if out[1] != "./config/nope.conf" {
		t.Fatalf("两处都不存在时应保持原样（由服务自己报错），实际 %q", out[1])
	}
	if len(rewrites) != 0 {
		t.Fatalf("不应有改写: %+v", rewrites)
	}
}

func TestResolveArgsSkipsNonPaths(t *testing.T) {
	workDir, prodDir := setupDirs(t)
	args := []string{
		"-m", "8222",
		"nats://127.0.0.1:4222", // URL
		"--debug",
		"plain-value",
	}
	out, rewrites := ResolveArgs(args, workDir, prodDir)
	for i := range args {
		if out[i] != args[i] {
			t.Fatalf("非路径参数 %q 被改为 %q", args[i], out[i])
		}
	}
	if len(rewrites) != 0 {
		t.Fatalf("不应有改写: %+v", rewrites)
	}
}

func TestResolveArgsAbsoluteUnchanged(t *testing.T) {
	workDir, prodDir := setupDirs(t)
	abs := filepath.Join(prodDir, "config", "nats.conf")
	writeFile(t, abs, "x")
	out, rewrites := ResolveArgs([]string{"-c", abs}, workDir, prodDir)
	if out[1] != abs || len(rewrites) != 0 {
		t.Fatalf("绝对路径不应改写: %q %+v", out[1], rewrites)
	}
}

func TestMissingArgPaths(t *testing.T) {
	workDir, prodDir := setupDirs(t)
	writeFile(t, filepath.Join(prodDir, "config", "ok.conf"), "x")

	// ok.conf 可解析；missing.conf 两处都无。
	missing := MissingArgPaths(
		[]string{"-c", "./config/ok.conf", "-c", "./config/missing.conf"},
		workDir, prodDir, true)
	if len(missing) != 1 || missing[0] != "./config/missing.conf" {
		t.Fatalf("缺失清单不符: %v", missing)
	}

	// 产物目录未定稿（安装前）：缺失不报（避免首次安装误伤）。
	preMissing := MissingArgPaths(
		[]string{"-c", "./config/ok.conf", "-c", "./config/missing.conf"},
		workDir, prodDir, false)
	for _, m := range preMissing {
		if m == "./config/ok.conf" {
			t.Fatalf("安装前不应把产物目录配置报为缺失: %v", preMissing)
		}
	}
}

func TestServiceRoot(t *testing.T) {
	sep := string(filepath.Separator)
	exe := "root" + sep + "services" + sep + "windows" + sep + "amd64" + sep + "nats-server" + sep + "bin" + sep + "nats-server.exe"
	got := ServiceRoot(exe, "nats-server")
	want := "root" + sep + "services" + sep + "windows" + sep + "amd64" + sep + "nats-server"
	if got != want {
		t.Fatalf("ServiceRoot = %q，期望 %q", got, want)
	}

	// 找不到同名祖先：回退为可执行文件所在目录。
	fallback := ServiceRoot(exe, "other-name")
	if fallback != filepath.Dir(exe) {
		t.Fatalf("回退结果错误: %q", fallback)
	}
}

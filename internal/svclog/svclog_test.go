package svclog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInferLevel(t *testing.T) {
	cases := map[string]string{
		"hello world":                         "INFO",
		"ERROR: boom":                         "ERROR",
		"2026-11-17 14:30:00 WARN disk low":   "WARN",
		"2026-11-17T14:30:00+08:00 ERROR x":   "ERROR",
		"[ERROR] connection refused":          "ERROR",
		"[worker] [WARN] queue full":          "WARN",
		"level=debug msg=x":                   "DEBUG",
		"INFO started":                        "INFO",
		"FATAL panic elsewhere":               "ERROR",
		"WARNING: deprecated":                 "WARN",
		"app: 2026-11-17 10:00:00 INFO ready": "INFO",
	}
	for in, want := range cases {
		if got := inferLevel(in); got != want {
			t.Errorf("inferLevel(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestSinkWriteLineAssembly(t *testing.T) {
	dir := t.TempDir()
	s := newSink(1, "demo", Policy{}, dir)
	defer s.close()
	// 跨 Write 残段拼接 + CRLF 清理 + 空行跳过
	if _, err := s.Write([]byte("print")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write([]byte("er line 1\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write([]byte("printer line 2\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond) // 异步落盘
	es := s.Snapshot()
	if len(es) != 2 || es[0].Msg != "printer line 1" || es[1].Msg != "printer line 2" {
		t.Fatalf("unexpected snapshot: %+v", es)
	}
	if es[0].Level != "INFO" {
		t.Fatalf("level = %s, want INFO", es[0].Level)
	}
	b, err := os.ReadFile(filepath.Join(dir, "svc-1.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "[INFO] printer line 1") {
		t.Errorf("file content missing enriched line: %q", b)
	}
	if _, _, _, ok := ParseEnriched(strings.SplitN(string(b), "\n", 2)[0]); !ok {
		t.Errorf("落盘行无法被 ParseEnriched 解析回来: %q", b)
	}
}

func TestRingCap(t *testing.T) {
	s := newSink(2, "cap", Policy{}, t.TempDir())
	defer s.close()
	var sb strings.Builder
	for i := 0; i < RingLines+50; i++ {
		sb.WriteString("x\n")
	}
	if _, err := s.Write([]byte(sb.String())); err != nil {
		t.Fatal(err)
	}
	if got := len(s.Snapshot()); got != RingLines {
		t.Fatalf("ring = %d, want %d", got, RingLines)
	}
}

func TestPreloadAfterRestart(t *testing.T) {
	dir := t.TempDir()
	s1 := newSink(3, "pl", Policy{}, dir)
	if _, err := s1.Write([]byte("before restart\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	s1.close()
	// 模拟平台重启：同一文件目录新建出口，历史从平台侧文件回填
	s2 := newSink(3, "pl", Policy{}, dir)
	defer s2.close()
	es := s2.Snapshot()
	if len(es) != 1 || es[0].Msg != "before restart" {
		t.Fatalf("preload snapshot: %+v", es)
	}
}

func TestEnforceQuota(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	write("svc-1.log", strings.Repeat("a", 100), 0)              // 活动文件：受保护
	write("svc-1-b1.log", strings.Repeat("b", 50), 72*time.Hour) // 最老备份
	write("svc-2-b1.log", strings.Repeat("d", 50), 24*time.Hour) // 次老备份
	write("svc-1-b2.log", strings.Repeat("c", 50), 1*time.Hour)  // 较新备份

	// 总占用 250，配额 160：删最老两份（72h、24h）回到 150 ≤ 160 即停。
	freed, deleted := enforceQuota(dir, 160, map[string]bool{"svc-1.log": true})
	if deleted != 2 || freed != 100 {
		t.Fatalf("deleted=%d freed=%d, want 2/100", deleted, freed)
	}
	if _, err := os.Stat(filepath.Join(dir, "svc-1.log")); err != nil {
		t.Fatal("活动文件被误删")
	}
	if _, err := os.Stat(filepath.Join(dir, "svc-1-b2.log")); err != nil {
		t.Fatal("回到配额内后不应继续删除较新备份")
	}
}

// TestAttachUpdatesRotationPolicy 出口已存在时再次 Attach 要更新轮转参数：
// 服务的日志策略可以在运行期间修改且不重启进程，新参数必须立即生效。
func TestAttachUpdatesRotationPolicy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAIRN_ROOT", dir)

	id := 9001
	s := newSink(id, "svc-rotate", Policy{MaxSizeMB: 5, MaxBackups: 1}, dir)
	mgrMu.Lock()
	sinks[id] = s
	mgrMu.Unlock()
	t.Cleanup(func() {
		mgrMu.Lock()
		delete(sinks, id)
		mgrMu.Unlock()
		s.close()
	})

	current := func() (int, int) { return s.rotation() }
	if size, backups := current(); size != 5 || backups != 1 {
		t.Fatalf("初始参数应为 5/1，得到 %d/%d", size, backups)
	}

	// 同一服务带上新参数再次获取出口：必须返回同一个实例并更新参数。
	again := Attach(id, "svc-rotate", Policy{MaxSizeMB: 64, MaxBackups: 7})
	if again != s {
		t.Fatal("再次获取应返回同一出口实例")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if size, backups := current(); size == 64 && backups == 7 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if size, backups := current(); size != 64 || backups != 7 {
		t.Fatalf("新参数应已生效为 64/7，得到 %d/%d", size, backups)
	}
	if got := s.FilePath(); !strings.HasSuffix(got, "svc-9001.log") {
		t.Fatalf("更新参数不应改变日志文件路径，得到 %s", got)
	}
}

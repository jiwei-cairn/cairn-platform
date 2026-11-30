package hostmetrics

import (
	"path/filepath"
	"testing"
)

// TestDiskFree 存在目录：可用/总量均为正，且可用 ≤ 总量。
func TestDiskFree(t *testing.T) {
	dir := t.TempDir()
	free, total, err := DiskFree(dir)
	if err != nil {
		t.Fatalf("DiskFree(%q) 报错: %v", dir, err)
	}
	if total == 0 {
		t.Fatalf("总量为 0（不合理）")
	}
	if free == 0 {
		t.Fatalf("可用为 0（临时目录不可能无空间）")
	}
	if free > total {
		t.Fatalf("可用 %d > 总量 %d（口径错乱）", free, total)
	}
}

// TestDiskFreeMissingDir 不存在的目录：应返回错误而非零值假成功。
func TestDiskFreeMissingDir(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-dir")
	if _, _, err := DiskFree(missing); err == nil {
		t.Fatalf("DiskFree(不存在目录) 应报错，实际 nil")
	}
}

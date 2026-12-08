package api

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestWriteFileAtomicPathConcurrent 同一个文件的并发写入互不覆盖：
// 每次写入都用独立的临时文件，最终内容是其中一次写入的完整结果。
func TestWriteFileAtomicPathConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.conf")
	if err := os.WriteFile(path, []byte("initial"), 0o640); err != nil {
		t.Fatal(err)
	}

	const writers, rounds = 8, 40
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			body := []byte(string(rune('A'+w)) + "-content-that-is-long-enough\n")
			for r := 0; r < rounds; r++ {
				unlock := lockConfigFile(path)
				err := writeFileAtomicPath(path, body, 0o640)
				unlock()
				if err != nil {
					t.Errorf("写入失败: %v", err)
					return
				}
			}
		}(w)
	}
	wg.Wait()

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || string(got) != string(rune(got[0]))+"-content-that-is-long-enough\n" {
		t.Fatalf("最终内容应为某次写入的完整结果，得到 %q", got)
	}

	// 目录里不应残留临时文件。
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "app.conf" {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}

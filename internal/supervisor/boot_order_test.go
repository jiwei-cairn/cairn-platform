package supervisor

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/runtime"
	"github.com/jiwei-cairn/cairn-platform/internal/store"
)

// 平台重启 / 设备上电：开机自启的服务按优先级依次拉起。
// 数值小的先进入运行，之后才拉起下一个；未勾选自启的、以及已被认领的不重复启动。
func TestInitLaunchesAutoStartByPriority(t *testing.T) {
	rt := newFakeRuntime()
	rt.adopt = map[string]bool{"kept": true}
	db, err := store.Open(filepath.Join(t.TempDir(), "cairn.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close(db) })

	policy := []byte(`{"mode":"backoff"}`)
	health := []byte(`{"type":"none","readyHoldSec":1,"intervalSec":1}`)
	mk := func(name string, priority int, auto bool) {
		t.Helper()
		row := store.Service{
			Name: name, Priority: priority, AutoStart: auto, Enabled: true,
			RestartPolicy: policy, HealthCheck: health,
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatalf("写入 %s: %v", name, err)
		}
	}
	mk("late", 50, true)
	mk("skip", 1, false)
	mk("early", 10, true)
	mk("mid", 20, true)
	mk("kept", 5, true)

	var defs []store.Service
	if err := db.Find(&defs).Error; err != nil {
		t.Fatalf("读取服务: %v", err)
	}
	nameOf := map[string]string{}
	for _, d := range defs {
		nameOf[runtime.UnitKeyFor(d.ID)] = d.Name
	}

	e := NewEngine(rt, db)
	e.Init()
	t.Cleanup(func() { e.Close() })

	deadline := time.Now().Add(20 * time.Second)
	var marks []startMark
	for time.Now().Before(deadline) {
		marks = rt.startMarks()
		if len(marks) >= 3 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(marks) < 3 {
		t.Fatalf("应拉起 early/mid/late 三个服务，实际 %d 次启动", len(marks))
	}
	time.Sleep(400 * time.Millisecond)
	marks = rt.startMarks()
	if len(marks) != 3 {
		t.Fatalf("未勾选自启的 skip、已认领的 kept 不应再启动，实际 %d 次", len(marks))
	}
	got := []string{nameOf[marks[0].name], nameOf[marks[1].name], nameOf[marks[2].name]}
	want := []string{"early", "mid", "late"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("启动顺序 = %v，期望 %v（优先级 10、20、50）", got, want)
		}
	}
	if gap := marks[1].at.Sub(marks[0].at); gap < time.Second {
		t.Fatalf("mid 在 early 进入运行前就启动了，间隔 %s", gap)
	}
	if gap := marks[2].at.Sub(marks[1].at); gap < time.Second {
		t.Fatalf("late 在 mid 进入运行前就启动了，间隔 %s", gap)
	}
}

// 优先级与依赖方向不一致时，依赖门控仍然生效：
// 依赖方即使优先级更小、先被拉起，也必须等被依赖的服务进入运行后才能启动。
func TestInitKeepsDependencyGateWithPriorityOrder(t *testing.T) {
	rt := newFakeRuntime()
	db, err := store.Open(filepath.Join(t.TempDir(), "cairn.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close(db) })

	policy := []byte(`{"mode":"backoff"}`)
	health := []byte(`{"type":"none","readyHoldSec":1,"intervalSec":1}`)
	dep := store.Service{Name: "dependency", Priority: 20, AutoStart: true, Enabled: true,
		RestartPolicy: policy, HealthCheck: health}
	if err := db.Create(&dep).Error; err != nil {
		t.Fatal(err)
	}
	// 依赖方优先级 10：先被拉起，但它的依赖（优先级 20）此时还没启动。
	user := store.Service{Name: "dependent", Priority: 10, AutoStart: true, Enabled: true,
		DependsOn:     []byte(`[` + strconv.Itoa(dep.ID) + `]`),
		RestartPolicy: policy, HealthCheck: health}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}

	var defs []store.Service
	if err := db.Find(&defs).Error; err != nil {
		t.Fatal(err)
	}
	nameOf := map[string]string{} // 进程名 → 服务名
	for _, d := range defs {
		nameOf[runtime.UnitKeyFor(d.ID)] = d.Name
	}
	e := NewEngine(rt, db)
	e.Init()
	t.Cleanup(func() { e.Close() })

	deadline := time.Now().Add(20 * time.Second)
	var marks []startMark
	for time.Now().Before(deadline) {
		marks = rt.startMarks()
		if len(marks) >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(marks) < 2 {
		t.Fatalf("两个服务都应被拉起，实际 %d 次启动", len(marks))
	}
	first, second := marks[0], marks[1]
	if nameOf[first.name] != "dependency" || nameOf[second.name] != "dependent" {
		t.Fatalf("被依赖的服务应先于依赖方启动，实际 %s → %s", nameOf[first.name], nameOf[second.name])
	}
}

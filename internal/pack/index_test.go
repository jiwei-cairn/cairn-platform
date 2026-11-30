package pack

import "testing"

func TestFindAndLatest(t *testing.T) {
	idx := &ServicesIndex{Packages: []IndexEntry{
		{Name: "demo", Version: "1.0.0", Os: "windows", Arch: "amd64"},
		{Name: "demo", Version: "1.2.0", Os: "windows", Arch: "amd64"},
		{Name: "demo", Version: "1.2.0", Os: "linux", Arch: "amd64"},
	}}
	if got := idx.Find("demo", "1.0.0", "windows", "amd64"); got == nil || got.Version != "1.0.0" {
		t.Fatalf("应命中锁定版本，得到 %#v", got)
	}
	if got := idx.Find("demo", "9.9.9", "windows", "amd64"); got != nil {
		t.Fatalf("不存在的版本应为空")
	}
	if got := idx.LatestFor("demo", "windows", "amd64"); got == nil || got.Version != "1.2.0" {
		t.Fatalf("最新版应为 1.2.0，得到 %#v", got)
	}
}

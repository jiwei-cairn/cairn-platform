// main_test.go — -add 参数解析（盘符冒号不得破坏切分）。
package main

import "testing"

func TestParseAdd(t *testing.T) {
	cases := []struct {
		in      string
		src     string
		pkg     string
		role    string
		wantErr bool
	}{
		// 核心场景：Windows 源路径带盘符。
		{`E:\build\svc.exe:bin/svc.exe:binary`, `E:\build\svc.exe`, "bin/svc.exe", "binary", false},
		{`E:\build\svc.exe:bin/svc.exe`, `E:\build\svc.exe`, "bin/svc.exe", "", false},
		// 无盘符的普通形态。
		{`./build/svc:bin/svc:binary`, "./build/svc", "bin/svc", "binary", false},
		{`./conf/app.conf:config/app.conf:config`, "./conf/app.conf", "config/app.conf", "config", false},
		// 包内路径写反斜杠 → 归一为正斜杠。
		{`./conf/app.conf:config\app.conf:config`, "./conf/app.conf", "config/app.conf", "config", false},
		// 最后一段不是已知角色 → 属于包内路径。
		{`E:\a\b.exe:bin/weird`, `E:\a\b.exe`, "bin/weird", "", false},
		// POSIX 绝对路径。
		{`/opt/build/svc:bin/svc:binary`, "/opt/build/svc", "bin/svc", "binary", false},
		// 非法：缺包内路径。
		{`E:\build\svc.exe`, "", "", "", true},
		{"", "", "", "", true},
	}
	for _, c := range cases {
		src, pkg, role, err := parseAdd(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("parseAdd(%q) 应报错", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseAdd(%q) 意外报错: %v", c.in, err)
			continue
		}
		if src != c.src || pkg != c.pkg || role != c.role {
			t.Errorf("parseAdd(%q) = (%q,%q,%q)，期望 (%q,%q,%q)",
				c.in, src, pkg, role, c.src, c.pkg, c.role)
		}
	}
}

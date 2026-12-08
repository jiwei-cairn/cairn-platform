package pack

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSafeRel(t *testing.T) {
	ok := []string{
		"bin/demo", "bin/demo.exe", "config/app.conf", "a-b_c.d/e",
		"nats-server.conf.lastgood", "lib/libfoo.so.1", "console-app/main",
	}
	bad := map[string]string{
		"":                  "空路径",
		"/etc/passwd":       "绝对路径",
		"bin/../x":          "上级目录",
		"bin/./x":           "当前目录",
		"C:/x":              "盘符",
		"bin/svc.exe:$DATA": "备用数据流",
		"bin/svc.exe.":      "末尾带点：Windows 会写到 svc.exe 本体",
		"bin/svc.exe ":      "末尾带空格",
		"bin/NUL":           "保留设备名",
		"bin/con.txt":       "带扩展名的保留设备名",
		"bin/LPT1":          "保留设备名",
		"bin/a*b":           "非法字符",
		"bin//x":            "空路径段",
		`bin\svc.exe.`:      "反斜杠归一后末尾带点",
	}
	for _, p := range ok {
		if !safeRel(p) {
			t.Errorf("safeRel(%q) 应通过", p)
		}
	}
	for p, why := range bad {
		if safeRel(p) {
			t.Errorf("safeRel(%q) 应拒绝：%s", p, why)
		}
	}
}

// buildTestPkg 生成一个最小合规包；hook 可在写出前改清单（清单改动后不再补 zip 条目）。
func buildTestPkg(t *testing.T, files map[string][]byte, hook func(*Manifest)) []byte {
	t.Helper()
	m := &Manifest{
		Schema: SchemaVersion, Name: "demo", Version: "1.0.0", Os: "linux", Arch: "amd64",
		Entrypoint: "bin/demo",
	}
	for path, body := range files {
		sum := sha256.Sum256(body)
		m.Files = append(m.Files, FileEntry{
			Path: path, Sha256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(body)),
			Mode: "0755", Role: RoleBinary,
		})
	}
	if hook != nil {
		hook(m)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	if _, err := w.Write(raw); err != nil {
		t.Fatal(err)
	}
	for path, body := range files {
		w, err := zw.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// openBytes 把包字节写到临时文件，走真实的 Open 流程。
func openBytes(t *testing.T, b []byte) (*Package, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.cairnpkg")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return Open(p)
}

// Open 在校验阶段就拒绝不安全的条目名：清单与 zip 条目名共用 safeRel，
// 「末尾带点」这类名字在 Validate 里先被拦下，走不到解包。
func TestOpenRejectsTrailingDotName(t *testing.T) {
	pkg := buildTestPkg(t, map[string][]byte{"bin/demo": []byte("x"), "bin/demo.": []byte("evil")}, nil)
	if _, err := openBytes(t, pkg); err == nil {
		t.Fatal("清单里末尾带点的路径应被拒绝")
	}
}

func TestOpenRejectsTooManyFiles(t *testing.T) {
	pkg := buildTestPkg(t, map[string][]byte{"bin/demo": []byte("x")}, func(m *Manifest) {
		for i := 0; len(m.Files) <= maxFiles; i++ {
			m.Files = append(m.Files, FileEntry{
				Path: fmt.Sprintf("data/f%d", i), Sha256: m.Files[0].Sha256, SizeBytes: 1, Role: RoleData,
			})
		}
	})
	if _, err := openBytes(t, pkg); err == nil {
		t.Fatal("超过文件数上限应被拒绝")
	}
}

func TestOpenRejectsOversizedPackage(t *testing.T) {
	pkg := buildTestPkg(t, map[string][]byte{"bin/demo": []byte("x")}, func(m *Manifest) {
		m.Files[0].SizeBytes = maxTotalBytes + 1
	})
	if _, err := openBytes(t, pkg); err == nil {
		t.Fatal("超过总大小上限应被拒绝")
	}
}

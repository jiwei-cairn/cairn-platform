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

// buildRawZip 按给定条目直接写一个 zip（可指定条目类型），用来构造不合规的包。
func buildRawZip(t *testing.T, entries []struct {
	name string
	body []byte
	mode os.FileMode
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestOpenRejectsSymlinkEntries 包里的符号链接条目必须被拒绝，不能当成普通文件写出。
func TestOpenRejectsSymlinkEntries(t *testing.T) {
	body := []byte("x")
	sum := sha256.Sum256(body)
	manifest := fmt.Sprintf(`{"schema":1,"name":"demo","version":"1.0.0","os":"linux","arch":"amd64",`+
		`"entrypoint":"bin/demo","files":[{"path":"bin/demo","sha256":"%s","sizeBytes":1,"role":"binary"},`+
		`{"path":"bin/link","sha256":"%s","sizeBytes":1,"role":"dependency"}]}`,
		hex.EncodeToString(sum[:]), hex.EncodeToString(sum[:]))
	pkg := buildRawZip(t, []struct {
		name string
		body []byte
		mode os.FileMode
	}{
		{"manifest.json", []byte(manifest), 0o644},
		{"bin/demo", body, 0o755},
		{"bin/link", []byte("demo"), os.ModeSymlink | 0o777},
	})
	if _, err := openBytes(t, pkg); err == nil {
		t.Fatal("含符号链接条目的包应被拒绝")
	}
}

// TestOpenRejectsBadFileMode 清单里的权限写错或带特殊权限位时必须报错。
func TestOpenRejectsBadFileMode(t *testing.T) {
	body := []byte("x")
	sum := sha256.Sum256(body)
	for name, mode := range map[string]string{
		"权限不是八进制": "abc",
		"带特殊权限位":  "4755",
	} {
		manifest := fmt.Sprintf(`{"schema":1,"name":"demo","version":"1.0.0","os":"linux","arch":"amd64",`+
			`"entrypoint":"bin/demo","files":[{"path":"bin/demo","sha256":"%s","sizeBytes":1,"mode":"%s","role":"binary"}]}`,
			hex.EncodeToString(sum[:]), mode)
		pkg := buildRawZip(t, []struct {
			name string
			body []byte
			mode os.FileMode
		}{{"manifest.json", []byte(manifest), 0o644}, {"bin/demo", body, 0o755}})
		if _, err := openBytes(t, pkg); err == nil {
			t.Errorf("%s（mode=%s）：应被拒绝", name, mode)
		}
	}
}

// TestExtractToAppliesExecutableBit 正常的权限照常生效：主程序带执行位。
func TestExtractToAppliesExecutableBit(t *testing.T) {
	body := []byte("x")
	sum := sha256.Sum256(body)
	manifest := fmt.Sprintf(`{"schema":1,"name":"demo","version":"1.0.0","os":"linux","arch":"amd64",`+
		`"entrypoint":"bin/demo","files":[{"path":"bin/demo","sha256":"%s","sizeBytes":1,"mode":"0755","role":"binary"}]}`,
		hex.EncodeToString(sum[:]))
	pkg := buildRawZip(t, []struct {
		name string
		body []byte
		mode os.FileMode
	}{{"manifest.json", []byte(manifest), 0o644}, {"bin/demo", body, 0o755}})
	p, err := openBytes(t, pkg)
	if err != nil {
		t.Fatalf("合规的包应能打开: %v", err)
	}
	defer p.Close()
	dest := t.TempDir()
	if err := p.ExtractTo(dest); err != nil {
		t.Fatalf("解包应成功: %v", err)
	}
	if st, err := os.Stat(filepath.Join(dest, "bin", "demo")); err != nil {
		t.Fatal(err)
	} else if os.PathSeparator == '/' && st.Mode().Perm()&0o100 == 0 {
		t.Errorf("主程序应带执行位，实际 %04o", st.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(dest, "manifest.json")); !os.IsNotExist(err) {
		t.Errorf("manifest.json 不应被解出: %v", err)
	}
}

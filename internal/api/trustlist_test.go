package api

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/trust"
)

// signManifestForTest 按 trust.canonical 的口径（剔除 signature、顶层键名排序）
// 给清单签名，复现 hub 发布时的签名字节。
func signManifestForTest(t *testing.T, m *pack.Manifest, priv ed25519.PrivateKey, keyID string) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	delete(obj, "signature")
	msg, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	rawSig, err := json.Marshal(trust.Signature{
		Algo: "ed25519", KeyID: keyID,
		Sig: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
	})
	if err != nil {
		t.Fatal(err)
	}
	m.Signature = rawSig
}

func testManifest() *pack.Manifest {
	return &pack.Manifest{
		Schema: 1, Name: "demo", Version: "1.0.0", Os: "windows", Arch: "amd64",
		Entrypoint: "bin/demo.exe",
		Files: []pack.FileEntry{{
			Path: "bin/demo.exe", Sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			SizeBytes: 4, Mode: "0755", Role: pack.RoleBinary,
		}},
	}
}

// TestVerifySignatureBySource 验签策略守卫：
// 远程（OTA/市场）必须带签名且命中设置中导入的公钥；本地包不验签。
func TestVerifySignatureBySource(t *testing.T) {
	s := newTestServer(t)
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := testManifest()

	// 无签名：远程拒绝、本地放行。
	if err := verifyContentSignature(m, true, testRing(t, s)); err == nil {
		t.Fatal("远程包无签名应拒绝")
	}
	if err := verifyContentSignature(m, false, testRing(t, s)); err != nil {
		t.Fatalf("本地包无签名应放行: %v", err)
	}

	// 远程带签名但未导入公钥：拒绝并提示导入。
	signManifestForTest(t, m, priv, "content-test")
	if err := verifyContentSignature(m, true, testRing(t, s)); err == nil {
		t.Fatal("远程包带签名而未导入公钥应拒绝")
	}
	// 本地包不验签：未导入公钥也放行。
	if err := verifyContentSignature(m, false, testRing(t, s)); err != nil {
		t.Fatalf("本地包不应验签: %v", err)
	}

	// 导入公钥后：远程通过。
	app := s.Settings.Get()
	app.OTA.ContentKeyID = "content-test"
	app.OTA.ContentPublicKey = base64.StdEncoding.EncodeToString(pub)
	if err := s.Settings.Save(app); err != nil {
		t.Fatal(err)
	}
	if err := verifyContentSignature(m, true, testRing(t, s)); err != nil {
		t.Fatalf("导入公钥后远程包应通过: %v", err)
	}

	// 公钥不匹配：远程拒绝；本地不受影响。
	otherPub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	app.OTA.ContentPublicKey = base64.StdEncoding.EncodeToString(otherPub)
	if err := s.Settings.Save(app); err != nil {
		t.Fatal(err)
	}
	if err := verifyContentSignature(m, true, testRing(t, s)); err == nil {
		t.Fatal("公钥不匹配应拒绝")
	}
	if err := verifyContentSignature(m, false, testRing(t, s)); err != nil {
		t.Fatalf("公钥不匹配时本地包仍应放行: %v", err)
	}
}

// testRing 从测试服务器的设置里读出已导入的公钥。
func testRing(t *testing.T, s *Server) trust.KeyRing {
	t.Helper()
	ring, err := contentKeyRing(s.Settings.Get().OTA)
	if err != nil {
		t.Fatal(err)
	}
	return ring
}

// signIndexForTest 给下载清单签名，口径与安装包清单相同。
func signIndexForTest(t *testing.T, v any, sigField *json.RawMessage, priv ed25519.PrivateKey, keyID string) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(raw, &obj)
	delete(obj, "signature")
	msg, _ := json.Marshal(obj)
	rs, _ := json.Marshal(trust.Signature{Algo: "ed25519", KeyID: keyID,
		Sig: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))})
	*sigField = rs
}

func testIndex() *pack.ServicesIndex {
	return &pack.ServicesIndex{Schema: 1, GeneratedAt: time.Now(), Packages: []pack.IndexEntry{
		{Name: "demo", Version: "1.0.0", Os: "linux", Arch: "amd64", URL: "pkg/demo.cairnpkg",
			Sha256: strings.Repeat("a", 64), SizeBytes: 10},
	}}
}

// TestIndexVerifySigned 下载清单本身要验签：没有签名、签名不匹配都拒绝，正确签名通过。
func TestIndexVerifySigned(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	ota := config.OTA{ContentKeyID: "content-test", ContentPublicKey: base64.StdEncoding.EncodeToString(pub)}

	idx := testIndex()
	if err := verifyIndex(idx, idx.Signature, ota, "服务清单"); err == nil {
		t.Fatal("没有签名的清单应被拒绝")
	}
	signIndexForTest(t, idx, &idx.Signature, priv, "content-test")
	if err := verifyIndex(idx, idx.Signature, ota, "服务清单"); err != nil {
		t.Fatalf("签名正确的清单应通过: %v", err)
	}
	idx.Packages[0].Version = "9.9.9" // 签名后被篡改
	if err := verifyIndex(idx, idx.Signature, ota, "服务清单"); err == nil {
		t.Fatal("内容被改动后验签应失败")
	}
	// 没有导入公钥时不能放行。
	if err := verifyIndex(idx, idx.Signature, config.OTA{}, "服务清单"); err == nil {
		t.Fatal("未导入公钥时应拒绝")
	}
}

func TestIndexValidate(t *testing.T) {
	bad := map[string]func(*pack.ServicesIndex){
		"名称不合法":    func(i *pack.ServicesIndex) { i.Packages[0].Name = "Bad Name" },
		"版本号不规范":   func(i *pack.ServicesIndex) { i.Packages[0].Version = "2026.1" },
		"系统不合法":    func(i *pack.ServicesIndex) { i.Packages[0].Os = "macos" },
		"架构不合法":    func(i *pack.ServicesIndex) { i.Packages[0].Arch = "arm32" },
		"缺少下载地址":   func(i *pack.ServicesIndex) { i.Packages[0].URL = "" },
		"校验值不合法":   func(i *pack.ServicesIndex) { i.Packages[0].Sha256 = "abc" },
		"同一条目重复出现": func(i *pack.ServicesIndex) { i.Packages = append(i.Packages, i.Packages[0]) },
	}
	for name, mutate := range bad {
		idx := testIndex()
		mutate(idx)
		if err := idx.Validate(); err == nil {
			t.Errorf("%s：应被拒绝", name)
		}
	}
	if err := testIndex().Validate(); err != nil {
		t.Errorf("合规的清单应通过: %v", err)
	}
}

package api

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"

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
	if err := verifyContentSignatureDB(s.DB, m, true); err == nil {
		t.Fatal("远程包无签名应拒绝")
	}
	if err := verifyContentSignatureDB(s.DB, m, false); err != nil {
		t.Fatalf("本地包无签名应放行: %v", err)
	}

	// 远程带签名但未导入公钥：拒绝并提示导入。
	signManifestForTest(t, m, priv, "content-test")
	if err := verifyContentSignatureDB(s.DB, m, true); err == nil {
		t.Fatal("远程包带签名而未导入公钥应拒绝")
	}
	// 本地包不验签：未导入公钥也放行。
	if err := verifyContentSignatureDB(s.DB, m, false); err != nil {
		t.Fatalf("本地包不应验签: %v", err)
	}

	// 导入公钥后：远程通过。
	app := s.Settings.Get()
	app.OTA.ContentKeyID = "content-test"
	app.OTA.ContentPublicKey = base64.StdEncoding.EncodeToString(pub)
	if err := s.Settings.Save(app); err != nil {
		t.Fatal(err)
	}
	if err := verifyContentSignatureDB(s.DB, m, true); err != nil {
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
	if err := verifyContentSignatureDB(s.DB, m, true); err == nil {
		t.Fatal("公钥不匹配应拒绝")
	}
	if err := verifyContentSignatureDB(s.DB, m, false); err != nil {
		t.Fatalf("公钥不匹配时本地包仍应放行: %v", err)
	}
}

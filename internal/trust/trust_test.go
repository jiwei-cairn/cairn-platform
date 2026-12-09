package trust

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/pack"
)

func testManifest() *pack.Manifest {
	return &pack.Manifest{
		Schema: 1, Name: "demo", Version: "1.0.0", Os: "windows", Arch: "amd64",
		Entrypoint: "bin/demo.exe",
		Files: []pack.FileEntry{{
			Path: "bin/demo.exe", Sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			SizeBytes: 4, Mode: "0755", Role: pack.RoleBinary,
		}},
		DisplayName: "示例",
	}
}

// sign 用给定的待验签字节给清单签名。
func sign(t *testing.T, m *pack.Manifest, priv ed25519.PrivateKey, msg []byte) {
	t.Helper()
	raw, err := json.Marshal(Signature{Algo: "ed25519", KeyID: "content-test",
		Sig: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))})
	if err != nil {
		t.Fatal(err)
	}
	m.Signature = raw
}

func TestVerifyManifest(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	ring := KeyRing{"content-test": pub}
	msg, err := canonical(testManifest())
	if err != nil {
		t.Fatal(err)
	}

	m := testManifest()
	sign(t, m, priv, msg)
	if err := VerifyManifest(m, ring); err != nil {
		t.Fatalf("现行口径的签名应通过: %v", err)
	}
}

// TestVerifyManifestRejectsLegacyPayload 不再兼容已废弃的旧口径：
// signature 置 null、嵌套键名递归排序的字节签出来的包必须被拒绝。
func TestVerifyManifestRejectsLegacyPayload(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	ring := KeyRing{"content-test": pub}
	m := testManifest()

	// 复现旧口径：顶层原样（不剔除 signature）、signature 为 null。
	raw, _ := json.Marshal(m)
	var obj map[string]any
	_ = json.Unmarshal(raw, &obj)
	obj["signature"] = nil
	legacy, _ := json.Marshal(obj)

	sign(t, m, priv, legacy)
	if err := VerifyManifest(m, ring); err == nil {
		t.Fatal("旧口径的签名应被拒绝")
	}
}

func TestVerifyManifestOtherCases(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	msg, _ := canonical(testManifest())

	// 无签名。
	if err := VerifyManifest(testManifest(), KeyRing{"content-test": pub}); err == nil {
		t.Fatal("没有签名应被拒绝")
	}
	// nil 清单。
	if err := VerifyManifest(nil, KeyRing{"content-test": pub}); err == nil {
		t.Fatal("空清单应被拒绝")
	}
	// 公钥不匹配。
	m := testManifest()
	sign(t, m, priv, msg)
	otherPub, _, _ := ed25519.GenerateKey(nil)
	if err := VerifyManifest(m, KeyRing{"content-test": otherPub}); err == nil {
		t.Fatal("公钥不匹配应被拒绝")
	}
	// 签名对应的内容被改动。
	m = testManifest()
	sign(t, m, priv, msg)
	m.DisplayName = "被篡改"
	if err := VerifyManifest(m, KeyRing{"content-test": pub}); err == nil {
		t.Fatal("内容被改动后签名应失效")
	}
}

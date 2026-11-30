package trust

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/pack"
)

func TestVerifyAcceptsCurrentAndLegacyPayloads(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &pack.Manifest{
		Schema: 1, Name: "demo", Version: "1.0.0", Os: "windows", Arch: "amd64",
		Entrypoint: "bin/demo.exe",
		Files: []pack.FileEntry{{
			Path: "bin/demo.exe", Sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			SizeBytes: 4, Mode: "0755", Role: pack.RoleBinary,
		}},
		DisplayName: "示例",
	}
	sigRaw, err := signJSON(m, priv, "content-test")
	if err != nil {
		t.Fatal(err)
	}
	m.Signature = sigRaw
	ring := KeyRing{"content-test": pub}
	if err := VerifyManifest(m, ring); err != nil {
		t.Fatal(err)
	}

	legacy, err := canonicalWithNullSignature(m)
	if err != nil {
		t.Fatal(err)
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, legacy))
	raw, err := json.Marshal(Signature{Algo: "ed25519", KeyID: "content-test", Sig: sig})
	if err != nil {
		t.Fatal(err)
	}
	m.Signature = raw
	if err := VerifyManifest(m, ring); err != nil {
		t.Fatalf("旧格式签名应通过: %v", err)
	}
}

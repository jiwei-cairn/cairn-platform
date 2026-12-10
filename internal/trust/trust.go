// Package trust 是内容签名和密钥编码。登录账户不走这里。
package trust

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jiwei-cairn/cairn-platform/internal/pack"
)

// Signature 一条 ed25519 签名。
type Signature struct {
	Algo  string `json:"algo"`
	KeyID string `json:"keyId"`
	Sig   string `json:"sig"`
}

// KeyRing keyId → 公钥。
type KeyRing map[string]ed25519.PublicKey

// DecodePublicKey 解析 PKIX 公钥的 base64。也接受 32 字节原始公钥的 base64。
func DecodePublicKey(s string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	if len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), nil
	}
	k, err := x509.ParsePKIXPublicKey(raw)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("不是 ed25519 公钥")
	}
	return pub, nil
}

// ErrNoSignature 表示对象上没有签名。调用方据此区分「没有签名」和「签名验证失败」。
var ErrNoSignature = errors.New("缺少签名")

// ErrSignatureInvalid 表示有签名但没有一条通过验证。
var ErrSignatureInvalid = errors.New("签名验证失败")

// VerifySigned 用信任列表验证一个带 signature 字段的对象。至少一条签名命中即可。
// 安装包清单与下载清单共用这一套：两边都从自身取出 signature 字段，按同一种口径
// 计算待验签字节后验证。
func VerifySigned(v any, sig json.RawMessage, ring KeyRing) error {
	if v == nil {
		return fmt.Errorf("清单为空")
	}
	sigs, err := parseSignatures(sig)
	if err != nil {
		return err
	}
	if len(sigs) == 0 {
		return ErrNoSignature
	}
	msg, err := canonical(v)
	if err != nil {
		return err
	}
	for _, s := range sigs {
		pub, ok := ring[s.KeyID]
		if !ok {
			continue
		}
		blob, err := base64.StdEncoding.DecodeString(s.Sig)
		if err != nil {
			continue
		}
		if ed25519.Verify(pub, msg, blob) {
			return nil
		}
	}
	return ErrSignatureInvalid
}

// VerifyManifest 用信任列表验证服务包清单。
//
// 待验签字节只有一种口径：从清单里剔除 signature 字段后，顶层键名按字母序
// 序列化为紧凑 JSON。不再兼容已废弃的旧口径（signature 置 null、嵌套键名
// 递归排序）：用旧口径签名的包须重新发布。
func VerifyManifest(m *pack.Manifest, ring KeyRing) error {
	if m == nil {
		return fmt.Errorf("清单为空")
	}
	return VerifySigned(m, m.Signature, ring)
}

// canonical 给出待验签字节：剔除 signature 后，顶层键名按字母序序列化。
func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	delete(m, "signature")
	return json.Marshal(m)
}

func parseSignatures(raw json.RawMessage) ([]Signature, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if raw[0] == '[' {
		var list []Signature
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("签名不是合法 JSON")
		}
		for _, s := range list {
			if err := checkSig(s); err != nil {
				return nil, err
			}
		}
		return list, nil
	}
	var one Signature
	if err := json.Unmarshal(raw, &one); err != nil {
		return nil, fmt.Errorf("签名不是合法 JSON")
	}
	if err := checkSig(one); err != nil {
		return nil, err
	}
	return []Signature{one}, nil
}

func checkSig(s Signature) error {
	if s.Algo != "ed25519" || s.KeyID == "" || s.Sig == "" {
		return fmt.Errorf("签名字段不完整")
	}
	return nil
}

// ManifestSignatures 读出服务包清单上的签名。没有签名时返回空列表。结构损坏则报错。
func ManifestSignatures(m *pack.Manifest) ([]Signature, error) {
	if m == nil {
		return nil, fmt.Errorf("清单为空")
	}
	return parseSignatures(m.Signature)
}

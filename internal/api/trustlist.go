// trustlist.go — 内容签名信任列表（设备侧入口）。
//
// 信任来源：设置中的内容公钥（ota.contentKeyId / ota.contentPublicKey）。
// 公钥由 hub 管理员随业务账户创建/重置一次性交付，客户导入平台设置；
// 市场用户从官方公示获取同一公钥。信任锚独立于下载通道——不再从服务器
// 动态获取公钥（服务器被入侵时无法连公钥一起换）。
//
// 验签策略（按安装来源）：
//   - 远程（OTA / 市场）：必须带签名且命中已配置公钥；无签名拒绝。
//   - 本地包（本地上传安装与升级）：不验签，由使用者自行确认包的来源。
package api

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/trust"
)

// contentKeyRing 把设置里的内容公钥解析成验签用的信任列表。
// 未导入时返回空列表：带签名的对象会被拒绝并提示导入公钥。
func contentKeyRing(ota config.OTA) (trust.KeyRing, error) {
	id := strings.TrimSpace(ota.ContentKeyID)
	if id == "" || ota.ContentPublicKey == "" {
		return trust.KeyRing{}, nil
	}
	pub, err := trust.DecodePublicKey(strings.TrimSpace(ota.ContentPublicKey))
	if err != nil {
		return nil, fmt.Errorf("设置中的内容公钥无效: %w", err)
	}
	return trust.KeyRing{id: pub}, nil
}

func verifyContentSignature(m *pack.Manifest, remote bool, ring trust.KeyRing) error {
	if !remote {
		return nil
	}
	if len(ring) == 0 {
		return errors.New("尚未导入内容公钥（设置 → 业务账户与内容公钥）：带签名的包需要公钥才能核验")
	}
	err := trust.VerifySigned(m, m.Signature, ring)
	switch {
	case errors.Is(err, trust.ErrNoSignature):
		return errors.New("远程包必须带内容签名：请改用 hub 发布的包（发布时自动签名），或走本地包安装")
	default:
		return err
	}
}

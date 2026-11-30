// trustlist.go — 内容签名信任列表（设备侧入口）。
//
// 信任来源：设置中的内容公钥（ota.contentKeyId / ota.contentPublicKey）。
// 公钥由 hub 管理员随业务账户创建/重置一次性交付，客户导入平台设置；
// 市场用户从官方公示获取同一公钥。信任锚独立于下载通道——不再从服务器
// 动态获取公钥（服务器被入侵时无法连公钥一起换）。
//
// 验签策略（按安装来源）：
//   - 远程（OTA / 市场）：必须带签名且命中已配置公钥；无签名拒绝。
//   - 本地包：带签名必须验过；无签名放行（自研/第三方包）。
package api

import (
	"fmt"
	"strings"

	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/trust"

	"gorm.io/gorm"
)

// contentKeyRing 从设置读取已导入的内容公钥，构成验签 KeyRing。
// 未配置时返回空环（带签名的包会被拒绝并提示导入公钥）。
// db 可以为 nil（测试形态：无配置）。
func contentKeyRing(db *gorm.DB) (trust.KeyRing, error) {
	if db == nil {
		return trust.KeyRing{}, nil
	}
	var rec struct{ ConfigJSON []byte }
	if err := db.Table("settings").Select("config_json").First(&rec).Error; err != nil {
		return trust.KeyRing{}, nil
	}
	var cfg struct {
		OTA struct {
			ContentKeyID     string `json:"contentKeyId"`
			ContentPublicKey string `json:"contentPublicKey"`
		} `json:"ota"`
	}
	if err := jsonUnmarshalLenient(rec.ConfigJSON, &cfg); err != nil {
		return trust.KeyRing{}, nil
	}
	id := strings.TrimSpace(cfg.OTA.ContentKeyID)
	pubB64 := strings.TrimSpace(cfg.OTA.ContentPublicKey)
	if id == "" || pubB64 == "" {
		return trust.KeyRing{}, nil
	}
	pub, err := trust.DecodePublicKey(pubB64)
	if err != nil {
		return nil, fmt.Errorf("设置中的内容公钥无效: %w", err)
	}
	return trust.KeyRing{id: pub}, nil
}

// verifyContentSignatureDB 部署管线的内容验签入口。
// remote=true（OTA / 市场）：无签名拒绝；remote=false（本地包）：无签名放行。
// 带签名一律须命中已配置公钥并通过验证。
func verifyContentSignatureDB(db *gorm.DB, m *pack.Manifest, remote bool) error {
	sigs, err := trust.ManifestSignatures(m)
	if err != nil {
		return fmt.Errorf("包签名结构无效: %w", err)
	}
	if len(sigs) == 0 {
		if remote {
			return fmt.Errorf("远程包必须带内容签名：请改用 hub 发布的包（发布时自动签名），或走本地包安装")
		}
		return nil
	}
	ring, err := contentKeyRing(db)
	if err != nil {
		return err
	}
	if len(ring) == 0 {
		return fmt.Errorf("尚未导入内容公钥（设置 → 业务账户与内容公钥）：带签名的包需要公钥才能核验")
	}
	return trust.VerifyManifest(m, ring)
}

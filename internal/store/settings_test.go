package store

import (
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
)

// TestDecodeSettings 在默认值基础上读取保存的配置，缺失字段保持默认。
func TestDecodeSettings(t *testing.T) {
	app, err := decodeSettings([]byte(`{"web":{"port":8088},"ota":{"timeoutSec":45}}`))
	if err != nil {
		t.Fatal(err)
	}
	def := config.Default()
	if app.Web.Port != 8088 || app.OTA.TimeoutSec != 45 {
		t.Errorf("已保存的字段应生效：port=%d timeout=%d", app.Web.Port, app.OTA.TimeoutSec)
	}
	if app.LogQuota != def.LogQuota || app.Collect != def.Collect || app.OTA.ServerURL != def.OTA.ServerURL {
		t.Errorf("缺失的段应保持默认值：logQuota=%+v collect=%+v ota=%+v", app.LogQuota, app.Collect, app.OTA)
	}
}

// TestDecodeSettingsRejectsMalformed 内容不合法或字段类型不符时返回错误，不静默改写。
func TestDecodeSettingsRejectsMalformed(t *testing.T) {
	for name, raw := range map[string]string{
		"不是 JSON": `not json`,
		"不是对象":    `[1,2,3]`,
		"字段类型不符":  `{"ota":{"timeoutSec":"30"}}`,
		"段落类型不符":  `{"ota":"oops"}`,
	} {
		if _, err := decodeSettings([]byte(raw)); err == nil {
			t.Errorf("%s：应返回错误", name)
		}
	}
}

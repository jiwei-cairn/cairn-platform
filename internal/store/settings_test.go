package store

import (
	"testing"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
)

// TestDecodeSettingsSectionFallback 某一段格式不符时，只有这一段回落默认值，
// 其余段照常生效（旧版本存下的配置不能让平台启动失败）。
func TestDecodeSettingsSectionFallback(t *testing.T) {
	def := config.Default()
	app, err := decodeSettings([]byte(`{
		"web":     {"port": 8088},
		"ota":     {"timeoutSec": "30"},
		"logQuota": {"platformMaxMB": 64},
		"collect": {"intervalSec": 10}
	}`))
	if err != nil {
		t.Fatalf("格式不符的段不应让解码失败: %v", err)
	}
	if app.Web.Port != 8088 {
		t.Errorf("正常的段应生效：port = %d", app.Web.Port)
	}
	if app.OTA != def.OTA {
		t.Errorf("格式不符的段应回落默认值：ota = %+v", app.OTA)
	}
	if app.LogQuota.PlatformMaxMB != 64 || app.Collect.IntervalSec != 10 {
		t.Errorf("其余段应生效：logQuota=%+v collect=%+v", app.LogQuota, app.Collect)
	}
}

// TestDecodeSettingsMissingSectionsKeepDefaults 缺失的段保持默认值。
func TestDecodeSettingsMissingSectionsKeepDefaults(t *testing.T) {
	app, err := decodeSettings([]byte(`{"web":{"port":9000}}`))
	if err != nil {
		t.Fatal(err)
	}
	def := config.Default()
	if app.OTA != def.OTA || app.LogQuota != def.LogQuota || app.Collect != def.Collect {
		t.Errorf("缺失的段应保持默认值：ota=%+v logQuota=%+v collect=%+v", app.OTA, app.LogQuota, app.Collect)
	}
}

// TestDecodeSettingsRejectsNonObject 整份内容不是对象（库文件损坏）时才报错。
func TestDecodeSettingsRejectsNonObject(t *testing.T) {
	if _, err := decodeSettings([]byte(`[1,2,3]`)); err == nil {
		t.Fatal("非对象内容应报错")
	}
	if _, err := decodeSettings([]byte(`not json`)); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
}

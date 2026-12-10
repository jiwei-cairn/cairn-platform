package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/logx"
)

// maxSettingsBytes 设置保存请求体上限（防止无上限请求体占内存）。
const maxSettingsBytes = 1 << 20

// settingsOTAView 是设置读取视图里的远程升级段：口令与内容公钥只返回
// 「是否已设置」，不返回原值。两者都是敏感信息（hub 业务账户口令、验签
// 信任锚）；平台无登录认证，原值一旦下发到浏览器，任何能打开管理页的
// 人都拿得到。
type settingsOTAView struct {
	ServerURL    string `json:"serverUrl"`
	TimeoutSec   int    `json:"timeoutSec"`
	Username     string `json:"username,omitempty"`
	HasPassword  bool   `json:"hasPassword"`
	ContentKeyID string `json:"contentKeyId,omitempty"`
	HasPublicKey bool   `json:"hasPublicKey"`
}

// settingsView 设置页读取视图。
type settingsView struct {
	Web      config.Web      `json:"web"`
	LogQuota config.LogQuota `json:"logQuota"`
	Collect  config.Collect  `json:"collect"`
	OTA      settingsOTAView `json:"ota"`
}

// GetSettings 返回平台配置（Setting 单行表快照，缺失字段已回落默认值）。
func (s *Server) GetSettings(w http.ResponseWriter, r *http.Request) {
	app := s.Settings.Get()
	ok(w, settingsView{
		Web:      app.Web,
		LogQuota: app.LogQuota,
		Collect:  app.Collect,
		OTA: settingsOTAView{
			ServerURL:    app.OTA.ServerURL,
			TimeoutSec:   app.OTA.TimeoutSec,
			Username:     app.OTA.Username,
			HasPassword:  app.OTA.Password != "",
			ContentKeyID: app.OTA.ContentKeyID,
			HasPublicKey: app.OTA.ContentPublicKey != "",
		},
	})
}

// needRestartItem 是“保存成功但需重启平台生效”的字段提示。
type needRestartItem struct {
	Field string `json:"field"`
	Label string `json:"label"`
}

// SaveSettings 保存平台配置（POST/PUT 均可）。
//
// 请求体在当前配置上做 JSON 覆盖（缺失字段保持原值）。口令与内容公钥留空
// 表示不修改（服务端补回原值）：读取视图不下发这两个原值，前端无法回填。
// 修改内容公钥须同时提交 currentPassword（当前口令）确认，防止未经授权
// 替换验签信任锚。
// 校验失败返回 400 + issues[]（field 用 ota.serverUrl 式路径）；保存成功返回
// {applied, needRestart}——web.port 变更需重启平台，其余热应用
// （日志配额立即重建 logx 输出）。
func (s *Server) SaveSettings(w http.ResponseWriter, r *http.Request) {
	prev := s.Settings.Get()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxSettingsBytes))
	if err != nil {
		fail(w, http.StatusBadRequest, "读取请求体失败")
		return
	}
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		ClearPassword   bool   `json:"clearPassword"`
		ClearPublicKey  bool   `json:"clearPublicKey"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		fail(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
		return
	}
	next := prev // 值类型拷贝；在当前配置上覆盖，缺失字段保持原值
	if err := json.Unmarshal(raw, &next); err != nil {
		fail(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
		return
	}
	// 口令留空 = 不修改：读取视图不下发原值，前端无法回填，由服务端补回。
	// 显式 clearPassword 才是清除，并同时清掉用户名（成对规则）。
	if next.OTA.Password == "" && !body.ClearPassword {
		next.OTA.Password = prev.OTA.Password
	}
	// 公钥留空且仍带钥匙编号 = 不修改。clearPublicKey 同时清掉钥匙编号。
	if next.OTA.ContentPublicKey == "" && next.OTA.ContentKeyID != "" && !body.ClearPublicKey {
		next.OTA.ContentPublicKey = prev.OTA.ContentPublicKey
	}
	if body.ClearPassword {
		next.OTA.Password = ""
		next.OTA.Username = ""
	}
	if body.ClearPublicKey {
		next.OTA.ContentPublicKey = ""
		next.OTA.ContentKeyID = ""
	}
	// 替换或清除已保存的内容公钥须确认当前口令。确认用的是清除前的口令。
	// 首次导入（原先没有公钥）不要求确认；没有设置过口令时也不要求——
	// 公钥可以单独导入，此时没有口令可用于确认，再要求确认就永远无法替换或清除。
	if prev.OTA.ContentPublicKey != "" && next.OTA.ContentPublicKey != prev.OTA.ContentPublicKey && prev.OTA.Password != "" {
		if body.CurrentPassword != prev.OTA.Password {
			msg := "修改内容公钥需要输入当前口令确认"
			if body.ClearPublicKey {
				msg = "清除内容公钥需要输入当前口令确认"
			}
			fail(w, http.StatusForbidden, msg)
			return
		}
	}
	if issues := config.Validate(next); len(issues) > 0 {
		failIssues(w, fmt.Sprintf("%d 处字段无效", len(issues)), issues)
		return
	}

	// 变更归类：这些字段需重启平台才真正生效，其余则热应用。
	// collect.intervalSec 归入需重启：主机指标采样器的 ticker 在启动时定死
	//（StartHostSampler 幂等，不会因保存而重建节拍），原先谎报为"已热应用"。
	needRestartFields := map[string]string{
		"web.port":            "Web 端口",
		"collect.intervalSec": "指标采集周期",
	}
	applied := []string{}
	needRestart := []needRestartItem{}
	for _, section := range []struct {
		name string
		a, b any
	}{
		{"ota", prev.OTA, next.OTA},
		{"web", prev.Web, next.Web},
		{"logQuota", prev.LogQuota, next.LogQuota},
		{"collect", prev.Collect, next.Collect},
	} {
		for _, field := range diffFields(section.a, section.b) {
			path := section.name + "." + field
			if label, ok := needRestartFields[path]; ok {
				needRestart = append(needRestart, needRestartItem{Field: path, Label: label})
				continue
			}
			applied = append(applied, path)
		}
	}

	if err := s.Settings.Save(next); err != nil {
		fail(w, http.StatusInternalServerError, "保存平台配置失败: "+err.Error())
		return
	}
	// 日志配额热应用：swapHandler 只换内层，已建立的 SSE 订阅不受影响。
	if !reflect.DeepEqual(prev.LogQuota, next.LogQuota) {
		logx.Init(next.LogOptions())
		logx.Module("api").Info("日志配额已热应用")
	}
	ok(w, map[string]any{"applied": applied, "needRestart": needRestart})
}

// diffFields 对比两个同类型结构体，返回值不同的 json 字段名（camelCase）。
func diffFields(a, b any) []string {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Kind() != reflect.Struct || vb.Kind() != reflect.Struct || va.NumField() != vb.NumField() {
		return nil
	}
	t := va.Type()
	var out []string
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name := tag
		for j := 0; j < len(name); j++ {
			if name[j] == ',' {
				name = name[:j]
				break
			}
		}
		if name == "" {
			continue
		}
		if !reflect.DeepEqual(va.Field(i).Interface(), vb.Field(i).Interface()) {
			out = append(out, name)
		}
	}
	return out
}

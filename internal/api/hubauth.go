package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
)

// hubCred 是平台访问 hub 升级和发布接口时使用的业务账户。零值表示不附带认证。
type hubCred struct {
	User string
	Pass string
	// Origin 是账户所属的服务器（scheme://host:port）。清单里的地址可以指向
	// 任意主机，口令只能发给配置的这一台，否则被篡改的清单能把账户口令
	// 送到别的主机。为空表示不限制（调用方已确认同源）。
	Origin string
}

func hubCredFrom(ota config.OTA) hubCred {
	return hubCred{User: strings.TrimSpace(ota.Username), Pass: ota.Password, Origin: originOf(ota.ServerURL)}
}

// originOf 取 scheme://host:port；无法解析或没有主机时返回空串。
func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func (c hubCred) configured() bool {
	return strings.TrimSpace(c.User) != "" && c.Pass != ""
}

func (c hubCred) apply(req *http.Request) {
	if req == nil || !c.configured() {
		return
	}
	// 目标与账户所属服务器不同源：不附带口令。
	if c.Origin != "" && originOf(req.URL.String()) != c.Origin {
		return
	}
	req.SetBasicAuth(strings.TrimSpace(c.User), c.Pass)
}

// sameOriginError 在请求目标与服务器不同源时返回错误（调用方据此提示用户）。
func (c hubCred) sameOriginError(target string) error {
	if !c.configured() || c.Origin == "" {
		return nil
	}
	if originOf(target) != c.Origin {
		return fmt.Errorf("下载地址与服务器不同源，已拒绝：只从配置的服务器下载（%s）", c.Origin)
	}
	return nil
}

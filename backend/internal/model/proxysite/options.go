package proxysite

import (
	"fmt"
	"strings"
)

// ProxyOptions 以一个 JSON 列保存可选规则，旧站点的零值沿用 Caddy 默认行为。
type ProxyOptions struct {
	BlockedPrefixes []string `json:"blocked_prefixes,omitempty"`
	Stream          bool     `json:"stream,omitempty"`
	DialSeconds     int      `json:"dial_seconds,omitempty" minimum:"0" maximum:"86400"`
	ReadSeconds     int      `json:"read_seconds,omitempty" minimum:"0" maximum:"86400"`
	WriteSeconds    int      `json:"write_seconds,omitempty" minimum:"0" maximum:"86400"`
	Redirect301     bool     `json:"redirect_301,omitempty"`
	Realm           string   `json:"realm,omitempty" maxLength:"128"`
	CertificateFile string   `json:"certificate_file,omitempty" maxLength:"1024"`
	KeyFile         string   `json:"key_file,omitempty" maxLength:"1024"`
}

func (options ProxyOptions) RedirectCode() int {
	if options.Redirect301 {
		return 301
	}
	return 308
}

func (options ProxyOptions) Validate(fileTLS bool) error {
	if fileTLS && (strings.TrimSpace(options.CertificateFile) == "" || strings.TrimSpace(options.KeyFile) == "") {
		return fmt.Errorf("请同时填写证书和私钥文件路径")
	}
	for _, value := range []string{options.CertificateFile, options.KeyFile, options.Realm} {
		if strings.ContainsAny(value, "\r\n\x00{}") {
			return fmt.Errorf("证书路径或认证区域包含不支持的字符")
		}
	}
	for _, prefix := range options.BlockedPrefixes {
		if !strings.HasPrefix(prefix, "/") || strings.ContainsAny(prefix, "*?#{}\r\n\t ") {
			return fmt.Errorf("拦截前缀必须以 / 开头且不能包含通配符、空格或查询参数")
		}
	}
	for _, seconds := range []int{options.DialSeconds, options.ReadSeconds, options.WriteSeconds} {
		if seconds < 0 || seconds > 86400 {
			return fmt.Errorf("超时须为 0 到 86400 秒")
		}
	}
	return nil
}

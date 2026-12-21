package nginximport

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var simplePrefix = regexp.MustCompile(`^/[a-zA-Z0-9/_-]*$`)

func seconds(value string) int {
	if number, err := strconv.Atoi(value); err == nil {
		return number
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return 0
	}
	return int((duration + time.Second - 1) / time.Second)
}

func importProxyRules(site *Site, server directive, warnings *[]string) {
	warn := func(message string) { *warnings = append(*warnings, fmt.Sprintf("%s：%s", site.Domains[0], message)) }
	rules := append([]directive{}, server.children...)
	for _, location := range server.children {
		if location.name != "location" || len(location.args) == 0 {
			continue
		}
		if location.args[0] == "/" {
			rules = append(rules, location.children...)
			continue
		}
		for _, item := range location.children {
			if item.name != "return" || len(item.args) == 0 || item.args[0] != "404" {
				continue
			}
			prefix := strings.Join(location.args, " ")
			if strings.HasPrefix(prefix, "~ ^/") {
				prefix = strings.TrimPrefix(prefix, "~ ^")
			}
			if simplePrefix.MatchString(prefix) {
				site.Options.BlockedPrefixes = append(site.Options.BlockedPrefixes, prefix)
			} else {
				warn("复杂路径拦截规则需手动核对")
			}
		}
	}
	site.Headers = map[string]string{}
	for _, item := range rules {
		if len(item.args) == 0 {
			continue
		}
		value := item.args[0]
		switch item.name {
		case "ssl_certificate":
			site.Options.CertificateFile = value
		case "ssl_certificate_key":
			site.Options.KeyFile = value
		case "auth_basic":
			if value != "off" {
				site.AuthRequired = true
				site.Options.Realm = value
				warn("已保留 Basic Auth，启用前请绑定密码本账号")
			}
		case "proxy_buffering":
			site.Options.Stream = value == "off"
		case "proxy_read_timeout":
			site.Options.ReadSeconds = seconds(value)
		case "proxy_send_timeout":
			site.Options.WriteSeconds = seconds(value)
		case "proxy_connect_timeout":
			site.Options.DialSeconds = seconds(value)
		case "proxy_set_header":
			if len(item.args) != 2 {
				continue
			}
			switch strings.ToLower(value) {
			case "upgrade", "connection", "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto":
				continue
			case "host", "origin", "x-real-ip", "x-forwarded-ssl", "x-nginx-proxy":
				header := strings.NewReplacer("$host", "{http.request.host}", "$remote_addr", "{http.request.remote.host}", "$scheme", "{http.request.scheme}").Replace(item.args[1])
				if !strings.Contains(header, "$") {
					site.Headers[value] = header
					continue
				}
			}
			warn("存在未自动迁移的请求头，请检查配置")
		}
	}

}

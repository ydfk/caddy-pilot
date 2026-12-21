package caddygen

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"go-fiber-starter/internal/model/proxysite"
)

func TestMultiSiteCaddyfile(t *testing.T) {
	const adapted = `{"apps":{
		"http":{"servers":{
			"srv0":{"listen":[":443"],"routes":[
				{"match":[{"host":["admin.example.com"]}],"handle":[{"handler":"authentication"}]},
				{"match":[{"host":["hub.example.com"]}],"handle":[{"handler":"subroute","routes":[
					{"match":[{"path":["/-/*"]}],"handle":[{"handler":"static_response","status_code":404}]},
					{"handle":[{"handler":"reverse_proxy","headers":{"request":{"set":{"Host":["docker.io"]}}},"flush_interval":-1}]}]}]}
			],"tls_connection_policies":[{"match":{"sni":["admin.example.com","hub.example.com"]},"certificate_selection":{"any_tag":["cert0"]}},{}]},
			"srv1":{"listen":[":80"],"routes":[
				{"match":[{"host":["admin.example.com"]}],"handle":[{"handler":"static_response","status_code":301}]},
				{"match":[{"host":["hub.example.com"]}],"handle":[{"handler":"reverse_proxy"}]}
			]}
		}},
		"tls":{"certificates":{"load_files":[{"certificate":"example.crt","key":"example.key","tags":["cert0"]}]}}
	}}`
	var sites []proxysite.ProxySite
	for _, suffix := range []string{"example.com", "example.org"} {
		encoded, domains, https, err := ParseSiteCaddyfile([]byte(strings.ReplaceAll(adapted, "example.com", suffix)))
		if err != nil || !https || !slices.Equal(domains, []string{"admin." + suffix, "hub." + suffix}) {
			t.Fatalf("解析多域名失败: %v %v", domains, err)
		}
		sites = append(sites, proxysite.ProxySite{ConfigMode: "custom", CustomFormat: "caddyfile", CustomJSON: encoded, Enabled: true})
	}
	payload, err := Generate(sites)
	if err != nil || !HasManagementEntry(payload) {
		t.Fatalf("管理入口丢失: %v", err)
	}
	var config customConfig
	if err := json.Unmarshal(payload, &config); err != nil {
		t.Fatal(err)
	}
	plain, secure := config.routesFor(":80"), config.routesFor(":443")
	if len(plain) != 4 || len(secure) != 4 {
		t.Fatal("路由被截断")
	}
	httpJSON, _ := json.Marshal(plain)
	httpsJSON, _ := json.Marshal(secure)
	if bytes.Contains(httpJSON, []byte("authentication")) || !bytes.Contains(httpJSON, []byte(`"status_code":301`)) || bytes.Contains(httpsJSON, []byte(`"status_code":301`)) {
		t.Fatal("HTTP 和 HTTPS 管理路由混用")
	}
	for _, fragment := range []string{"authentication", "/-/*", `"status_code":404`, "docker.io", `"flush_interval":-1`} {
		if bytes.Count(httpsJSON, []byte(fragment)) != 2 {
			t.Fatalf("缺少规则 %s", fragment)
		}
	}
	policies := config.Apps.HTTP.Servers["proxy-https"].Policies
	if config.Apps.TLS == nil || len(config.Apps.TLS.Certificates.Files) != 2 || len(policies) != 3 || len(policies[2]) != 0 {
		t.Fatal("文件证书或默认策略丢失")
	}
	files := config.Apps.TLS.Certificates.Files
	if files[0].Tags[0] == files[1].Tags[0] {
		t.Fatal("独立适配的证书标签冲突")
	}
	for i, file := range files {
		selection := policies[i]["certificate_selection"].(map[string]any)
		if selection["any_tag"].([]any)[0] != file.Tags[0] {
			t.Fatal("证书选择器未同步")
		}
	}
}

func TestCustomCaddyfileListenerBoundaries(t *testing.T) {
	const simple = `{"apps":{"http":{"servers":{"srv0":{"listen":[":80"],"routes":[{"handle":[{"handler":"static_response","body":"plain"}]}]}}}}}`
	encoded, _, https, err := ParseSiteCaddyfile([]byte(simple))
	if err != nil || https {
		t.Fatalf("HTTP 站点解析失败: %v", err)
	}
	site := proxysite.ProxySite{Enabled: true, ConfigMode: "custom", CustomFormat: "caddyfile", CustomJSON: encoded}
	payload, err := Generate([]proxysite.ProxySite{site})
	if err != nil || bytes.Contains(payload, []byte("proxy-https")) || !bytes.Contains(payload, []byte("plain")) {
		t.Fatal("HTTP 路由错误地复制到了 HTTPS")
	}
	site.CustomJSON = `{"handle":[{"handler":"static_response","body":"legacy"}]}`
	payload, err = Generate([]proxysite.ProxySite{site})
	if err != nil || !bytes.Contains(payload, []byte("legacy")) {
		t.Fatal("旧版单路由失效")
	}
	for _, invalid := range []string{
		strings.Replace(simple, ":80", ":8080", 1),
		strings.Replace(simple, `"apps":`, `"admin":{"disabled":true},"apps":`, 1),
		`{"apps":{"http":{"servers":{}}}}`,
	} {
		if _, _, _, err := ParseSiteCaddyfile([]byte(invalid)); err == nil {
			t.Fatal("应拒绝非站点配置")
		}
	}
}

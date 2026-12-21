package caddygen

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/internal/model/proxysite"
)

func Generate(sites []proxysite.ProxySite) ([]byte, error) {
	return GenerateWithTransport(sites, nil, "")
}

func GenerateWithTransport(sites []proxysite.ProxySite, rules []TransportRule, directory string) ([]byte, error) {
	if err := ValidateTransport(rules); err != nil {
		return nil, err
	}
	if err := validateSiteOverlap(sites, rules); err != nil {
		return nil, err
	}
	httpRoutes := make([]map[string]any, 0)
	httpsRoutes := make([]map[string]any, 0)
	loggedDomains := make(map[string]struct{})
	managedSubjects := make(map[string]struct{})
	tlsPolicies := newTLSPolicyAccumulator()
	var manualTLS customTLS
	for index, site := range sites {
		if !site.Enabled {
			continue
		}
		if site.EnableLog {
			domains, err := decodeStringList(site.Domains)
			if err != nil {
				return nil, fmt.Errorf("解析站点 %q 日志域名失败: %w", site.Name, err)
			}
			for _, domain := range domains {
				loggedDomains[domain] = struct{}{}
			}
		}
		if site.ConfigMode == "custom" && site.CustomFormat == "caddyfile" && site.CustomJSON != "" {
			config, err := decodeSiteCaddyfile(site.CustomJSON)
			if err != nil {
				return nil, fmt.Errorf("解析站点 %q 适配结果失败: %w", site.Name, err)
			}
			if config != nil {
				httpRoutes = append(httpRoutes, config.routesFor(":80")...)
				httpsRoutes = append(httpsRoutes, config.routesFor(":443")...)
				manualTLS.merge(*config, index)
				continue
			}
		}
		route, err := GenerateSiteRoute(site)
		if err != nil {
			return nil, fmt.Errorf("生成站点 %q 配置失败: %w", site.Name, err)
		}

		if !site.EnableHTTPS || !site.ForceHTTPS {
			httpRoutes = append(httpRoutes, route)
		} else {
			redirect, err := generateRedirectRoute(site)
			if err != nil {
				return nil, err
			}
			httpRoutes = append(httpRoutes, redirect)
		}
		if site.EnableHTTPS {
			httpsRoutes = append(httpsRoutes, route)
			if site.CertificateType == "file" {
				domains, err := decodeStringList(site.Domains)
				if err != nil {
					return nil, err
				}
				if err := site.ProxyOptions.Validate(true); err != nil {
					return nil, err
				}
				manualTLS.addFiles(domains, site.ProxyOptions.CertificateFile, site.ProxyOptions.KeyFile)
				continue
			}
			policy, err := siteTLSPolicy(site)
			if err != nil {
				return nil, fmt.Errorf("生成站点 %q TLS 配置失败: %w", site.Name, err)
			}
			if policy != nil {
				if err := tlsPolicies.Add(policy); err != nil {
					return nil, fmt.Errorf("生成站点 %q TLS 配置失败: %w", site.Name, err)
				}
				if site.CertificateType == "wildcard" {
					for _, subject := range policy["subjects"].([]string) {
						managedSubjects[subject] = struct{}{}
					}
				}
			}
		}
	}

	servers := map[string]any{ManagementServerName: managementServer()}
	if len(httpRoutes) > 0 {
		servers["proxy-http"] = siteServer(":80", httpRoutes, loggedDomains)
	}
	webPolicies := slices.Clone(manualTLS.policies)
	var sharedRoutes, wrappers, sharedPolicies []map[string]any
	apps := map[string]any{"http": map[string]any{"servers": servers}}
	layers := map[string]any{}
	var excludedLogs []string
	var forward, layer4 bool
	groups := map[string][]map[string]any{}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		policy, err := rule.connectionPolicy(&manualTLS, tlsPolicies, managedSubjects)
		if err != nil {
			return nil, fmt.Errorf("生成代理 %q 的 TLS 策略失败: %w", rule.Name, err)
		}
		if rule.Protocol == "forward" {
			forward = true
			excludedLogs = append(excludedLogs, "http.handlers.forward_proxy", "http.log.access")
			if !rule.Forward.Registry {
				servers["forward-"+rule.ID] = rule.forwardServer(policy)
				continue
			}
			routes := rule.registryRoutes()
			if rule.Listen == ":443" {
				sharedRoutes = append(sharedRoutes, routes...)
				sharedPolicies = append(sharedPolicies, policy)
			} else {
				servers["forward-"+rule.ID] = map[string]any{"listen": []string{rule.Listen}, "protocols": []string{"h1", "h2"}, "automatic_https": map[string]bool{"disable": true}, "tls_connection_policies": []map[string]any{policy}, "routes": append(routes, denyConnect(map[string]any{}))}
			}
			continue
		}
		layer4 = true
		excludedLogs = append(excludedLogs, "layer4.matchers.remote_ip_list", "layer4.handlers.proxy")
		if rule.Listen == ":443" {
			route := rule.layerRoute(directory, policy)
			// TLS-ALPN-01 挑战交回 HTTPS 监听，由 Caddy 选择验证证书。
			skipChallenge := []map[string]any{{"tls": map[string]any{"alpn": []string{"acme-tls/1"}}}}
			route["match"].([]map[string]any)[0]["not"] = skipChallenge
			wrappers = append(wrappers, route)
			if len(rule.Sources) > 0 {
				wrappers = append(wrappers, map[string]any{"match": []map[string]any{{"tls": map[string]any{"sni": rule.Domains}, "not": skipChallenge}}, "handle": []map[string]any{{"handler": "close"}}})
			}
			continue
		}
		listen := rule.Protocol + "/" + rule.Listen
		groups[listen] = append(groups[listen], rule.layerRoute(directory, policy))
	}
	if len(sharedRoutes) > 0 {
		// 未匹配仓库 SNI 的 CONNECT 不属于代理规则。
		fallback := denyWithLog(map[string]any{"method": []string{"CONNECT"}}, map[string]any{"handler": "vars", "log_skip": true})
		sharedRoutes = append(sharedRoutes, fallback)
	}
	if len(httpsRoutes)+len(sharedRoutes)+len(wrappers) > 0 {
		httpsServer := siteServer(":443", append(sharedRoutes, httpsRoutes...), loggedDomains)
		if len(httpsRoutes) == 0 {
			httpsServer["protocols"] = []string{"h1", "h2"}
		}
		httpsServer["tls_connection_policies"] = append(append(sharedPolicies, webPolicies...), map[string]any{})
		if len(wrappers) > 0 {
			httpsServer["listener_wrappers"] = []map[string]any{{"wrapper": "layer4", "routes": wrappers}, {"wrapper": "tls"}}
		}
		if len(sharedRoutes) > 0 && httpsServer["logs"] == nil {
			httpsServer["logs"] = map[string]any{}
		}
		servers["proxy-https"] = httpsServer
	}
	for name, server := range servers {
		if strings.HasPrefix(name, "forward-") {
			server.(map[string]any)["logs"] = map[string]any{"default_logger_name": "forward"}
		}
	}
	slices.Sort(excludedLogs)
	excludedLogs = slices.Compact(excludedLogs)
	for listen, routes := range groups {
		layers[listen] = map[string]any{"listen": []string{listen}, "routes": routes}
	}
	if len(layers) > 0 {
		apps["layer4"] = map[string]any{"servers": layers}
	}
	if policies := tlsPolicies.Values(); len(policies) > 0 || len(manualTLS.files) > 0 || len(managedSubjects) > 0 {
		tlsApp := map[string]any{}
		if len(policies) > 0 {
			tlsApp["automation"] = map[string]any{"policies": policies}
		}
		certificates := map[string]any{}
		if len(manualTLS.files) > 0 {
			certificates["load_files"] = manualTLS.files
		}
		if len(managedSubjects) > 0 {
			subjects := make([]string, 0, len(managedSubjects))
			for subject := range managedSubjects {
				subjects = append(subjects, subject)
			}
			sort.Strings(subjects)
			certificates["automate"] = subjects
		}
		if len(certificates) > 0 {
			tlsApp["certificates"] = certificates
		}
		apps["tls"] = tlsApp
	}
	config := map[string]any{
		"admin": localAdminConfig(),
		"apps":  apps,
	}
	if len(loggedDomains) > 0 || len(excludedLogs) > 0 {
		logging := accessLoggingConfig(len(loggedDomains) > 0, excludedLogs)
		if len(excludedLogs) > 0 {
			for _, item := range logging["logs"].(map[string]any) {
				item.(map[string]any)["encoder"] = transportLogEncoder()
			}
		}
		logs := logging["logs"].(map[string]any)
		if forward {
			logs["forward"] = proxyLog("forward", "http.log.access.forward", "INFO")
		}
		if layer4 {
			logs["layer4"] = proxyLog("layer4", "layer4.handlers.proxy", "DEBUG")
		}
		config["logging"] = logging
	}
	return json.MarshalIndent(config, "", "  ")
}

func generateRedirectRoute(site proxysite.ProxySite) (map[string]any, error) {
	domains, err := decodeStringList(site.Domains)
	if err != nil {
		return nil, fmt.Errorf("生成站点 %q 跳转失败: %w", site.Name, err)
	}
	if len(domains) == 0 {
		return nil, fmt.Errorf("生成站点 %q 跳转失败: 域名不能为空", site.Name)
	}
	location, err := httpsRedirectLocation()
	if err != nil {
		return nil, fmt.Errorf("生成站点 %q 跳转失败: %w", site.Name, err)
	}
	return map[string]any{
		"match": []map[string]any{{"host": domains}},
		"handle": []map[string]any{{
			"handler":     "static_response",
			"headers":     map[string][]string{"Location": {location}},
			"status_code": site.ProxyOptions.RedirectCode(),
		}},
		"terminal": true,
	}, nil
}

func httpsRedirectLocation() (string, error) {
	port, err := strconv.Atoi(environmentValue("CADDYPILOT_HTTPS_PORT", "443"))
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("CADDYPILOT_HTTPS_PORT 必须是 1 到 65535 之间的端口")
	}
	location := "https://{http.request.host}"
	if port != 443 {
		location += ":" + strconv.Itoa(port)
	}
	return location + "{http.request.uri}", nil
}

func siteServer(listen string, routes []map[string]any, loggedDomains map[string]struct{}) map[string]any {
	server := map[string]any{
		"listen": []string{listen},
		"routes": routes,
		"automatic_https": map[string]any{
			"disable_redirects": true,
		},
	}
	if len(loggedDomains) > 0 {
		domains := make([]string, 0, len(loggedDomains))
		for domain := range loggedDomains {
			domains = append(domains, domain)
		}
		sort.Strings(domains)
		loggerNames := make(map[string][]string, len(domains))
		for _, domain := range domains {
			loggerNames[domain] = []string{"sites"}
		}
		server["logs"] = map[string]any{"logger_names": loggerNames}
	}
	return server
}

func accessLoggingConfig(sites bool, excluded []string) map[string]any {
	if !sites {
		return map[string]any{"logs": map[string]any{"default": map[string]any{"exclude": excluded}}}
	}
	return map[string]any{"logs": map[string]any{
		"default": map[string]any{"exclude": append(excluded, "http.log.access.sites")},
		"sites": map[string]any{
			"include": []string{"http.log.access.sites"},
			"encoder": map[string]any{"format": "json"},
			"writer": map[string]any{
				"output": "file", "filename": accessLogFilename(),
				"roll_size_mb": 20, "roll_keep": 5, "roll_keep_days": 30,
			},
		},
	}}
}

// 在写入日志之前移除凭据、查询参数和连接两端的内部地址。
func transportLogEncoder() map[string]any {
	fields := map[string]any{}
	for _, key := range []string{"request>headers", "resp_headers", "request>remote_ip", "request>client_ip", "remote_addr", "local_addr", "upstream", "dial", "address", "headers"} {
		fields[key] = map[string]string{"filter": "delete"}
	}
	for _, key := range []string{"request>uri", "uri"} {
		fields[key] = map[string]string{"filter": "regexp", "regexp": "[?].*$", "value": ""}
	}
	return map[string]any{"format": "filter", "wrap": map[string]string{"format": "json"}, "fields": fields}
}

func accessLogFilename() string {
	return filepath.ToSlash(filepath.Join(environmentValue("CADDYPILOT_LOG_DIR", filepath.Join("data", "logs")), "access.log"))
}

func siteTLSPolicy(site proxysite.ProxySite) (map[string]any, error) {
	if site.ACMEChallengeType != "dns" {
		return nil, nil
	}
	domains, err := decodeStringList(site.Domains)
	if err != nil {
		return nil, err
	}
	subjects := domains
	if site.CertificateType == "wildcard" {
		if site.ResolvedCertificateSubjects != "" {
			subjects, err = decodeStringList(site.ResolvedCertificateSubjects)
			if err != nil {
				return nil, fmt.Errorf("解析证书配置域名失败: %w", err)
			}
		} else if site.CertificateDomain != "" {
			subjects = []string{site.CertificateDomain}
		} else {
			return nil, fmt.Errorf("通配符证书域名不能为空")
		}
	}
	provider, err := dnsChallengeProvider(site)
	if err != nil {
		return nil, err
	}
	issuer := map[string]any{
		"module":     "acme",
		"challenges": map[string]any{"dns": map[string]any{"provider": provider}},
	}
	return map[string]any{"subjects": subjects, "issuers": []map[string]any{issuer}}, nil
}

func dnsChallengeProvider(site proxysite.ProxySite) (map[string]any, error) {
	if site.DNSProvider == dnsprovider.Cloudflare {
		if site.DNSProviderID == nil {
			return nil, fmt.Errorf("Cloudflare DNS-01 缺少 DNS Provider ID")
		}
		return map[string]any{
			"name":      dnsprovider.Cloudflare,
			"api_token": "{env." + dnsprovider.CloudflareTokenEnv(*site.DNSProviderID) + "}",
		}, nil
	}
	if site.DNSProvider != "" && site.DNSProvider != dnsprovider.AliDNS {
		return nil, fmt.Errorf("不支持的 DNS 服务商")
	}
	provider := map[string]any{
		"name": dnsprovider.AliDNS, "access_key_id": "{env.ALIYUN_ACCESS_KEY_ID}",
		"access_key_secret": "{env.ALIYUN_ACCESS_KEY_SECRET}",
	}
	if site.DNSProviderID != nil {
		idName, secretName, regionName := dnsprovider.EnvNames(*site.DNSProviderID)
		provider["access_key_id"] = "{env." + idName + "}"
		provider["access_key_secret"] = "{env." + secretName + "}"
		provider["region_id"] = "{env." + regionName + "}"
	}
	return provider, nil
}

func localAdminConfig() map[string]any {
	return map[string]any{
		"listen": "127.0.0.1:2019",
		"config": map[string]any{"persist": false},
	}
}

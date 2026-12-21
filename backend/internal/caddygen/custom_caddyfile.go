package caddygen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// 只接收受管监听端口内的站点路由和按域名选择的文件证书。
// 不将自定义站点的全局选项、管理接口或额外监听器并入主配置。
type customServer struct {
	Listen   []string         `json:"listen"`
	Routes   []map[string]any `json:"routes"`
	Policies []map[string]any `json:"tls_connection_policies,omitempty"`
}

type customCertificate struct {
	Certificate string   `json:"certificate"`
	Key         string   `json:"key"`
	Tags        []string `json:"tags,omitempty"`
}

type customConfig struct {
	Apps struct {
		HTTP struct {
			Servers map[string]customServer `json:"servers"`
		} `json:"http"`
		TLS *struct {
			Certificates struct {
				Files []customCertificate `json:"load_files"`
			} `json:"certificates"`
		} `json:"tls,omitempty"`
	} `json:"apps"`
}

func (server customServer) collectHosts(hosts map[string]bool) {
	for _, route := range server.Routes {
		matchers, _ := route["match"].([]any)
		for _, matcher := range matchers {
			fields, _ := matcher.(map[string]any)
			names, _ := fields["host"].([]any)
			for _, name := range names {
				if domain, ok := name.(string); ok {
					hosts[domain] = true
				}
			}
		}
	}
}

func (config *customConfig) routesFor(listen string) []map[string]any {
	for _, server := range config.Apps.HTTP.Servers {
		if len(server.Listen) == 1 && server.Listen[0] == listen {
			return server.Routes
		}
	}
	return nil
}

// 旧记录的 CustomJSON 只包含一条路由，没有 apps 节点，继续走原来的生成逻辑。
func decodeSiteCaddyfile(payload string) (*customConfig, error) {
	var config customConfig
	if err := json.Unmarshal([]byte(payload), &config); err != nil {
		return nil, err
	}
	if config.Apps.HTTP.Servers == nil {
		return nil, nil
	}
	return &config, nil
}

func ParseSiteCaddyfile(adapted []byte) (string, []string, bool, error) {
	var config customConfig
	decoder := json.NewDecoder(bytes.NewReader(adapted))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return "", nil, false, fmt.Errorf("自定义站点仅支持 HTTP/HTTPS 路由及文件证书，请移除全局或未支持的选项: %w", err)
	}
	listeners := make(map[string]bool)
	hosts := make(map[string]bool)
	for _, server := range config.Apps.HTTP.Servers {
		if len(server.Listen) != 1 || (server.Listen[0] != ":80" && server.Listen[0] != ":443") {
			return "", nil, false, fmt.Errorf("自定义站点仅支持 :80 和 :443 监听")
		}
		listen := server.Listen[0]
		if listeners[listen] || len(server.Routes) == 0 {
			return "", nil, false, fmt.Errorf("自定义站点监听重复或缺少路由: %s", listen)
		}
		listeners[listen] = true
		server.collectHosts(hosts)
		for _, policy := range server.Policies {
			if len(policy) == 0 {
				continue
			}
			match, _ := policy["match"].(map[string]any)
			sni, _ := match["sni"].([]any)
			if listen != ":443" || len(sni) == 0 {
				return "", nil, false, fmt.Errorf("自定义 TLS 策略必须限定 HTTPS 站点域名")
			}
		}
	}
	if len(listeners) == 0 {
		return "", nil, false, fmt.Errorf("Caddyfile 中没有可用的站点路由")
	}
	domains := make([]string, 0, len(hosts))
	for domain := range hosts {
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	payload, err := json.Marshal(config)
	return string(payload), domains, listeners[":443"], err
}

type customTLS struct {
	policies []map[string]any
	files    []customCertificate
}

// 多个站点可以共用同一组证书文件，只加载一次。
func (tls *customTLS) addFiles(domains []string, certificate, key string) {
	tag := ""
	for _, file := range tls.files {
		if file.Certificate == certificate && file.Key == key && len(file.Tags) > 0 {
			tag = file.Tags[0]
			break
		}
	}
	if tag == "" {
		tag = fmt.Sprintf("visual%d", len(tls.files))
		tls.files = append(tls.files, customCertificate{Certificate: certificate, Key: key, Tags: []string{tag}})
	}
	tls.policies = append(tls.policies, map[string]any{
		"match":                 map[string]any{"sni": domains},
		"certificate_selection": map[string]any{"any_tag": []string{tag}},
		"protocol_min":          "tls1.2", "protocol_max": "tls1.3",
	})
}

// 每次独立适配都会从 cert0 开始编号，合并时同步修改证书标签和选择器。
func (tls *customTLS) merge(config customConfig, index int) {
	prefix := fmt.Sprintf("site%d-", index)
	if config.Apps.TLS != nil {
		for _, file := range config.Apps.TLS.Certificates.Files {
			for i, tag := range file.Tags {
				file.Tags[i] = prefix + tag
			}
			tls.files = append(tls.files, file)
		}
	}
	for _, server := range config.Apps.HTTP.Servers {
		for _, policy := range server.Policies {
			if len(policy) == 0 {
				continue
			}
			selection, _ := policy["certificate_selection"].(map[string]any)
			tags, _ := selection["any_tag"].([]any)
			for i, tag := range tags {
				tags[i] = prefix + fmt.Sprint(tag)
			}
			tls.policies = append(tls.policies, policy)
		}
	}
}

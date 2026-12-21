package caddygen

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go-fiber-starter/internal/model/proxysite"
)

type TransportRule struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Enabled         bool           `json:"enabled"`
	Protocol        string         `json:"protocol"`
	Listen          string         `json:"listen"`
	Targets         []string       `json:"targets"`
	Domains         []string       `json:"domains"`
	Terminate       bool           `json:"terminate"`
	Certificate     string         `json:"certificate"`
	CertFile        string         `json:"cert_file"`
	KeyFile         string         `json:"key_file"`
	Sources         []string       `json:"sources" maxItems:"128"`
	DisabledSources []string       `json:"disabled_sources,omitempty"`
	Refresh         int            `json:"refresh"`
	Forward         ForwardOptions `json:"forward"`

	TLSProfile proxysite.ProxySite `json:"-"`
}

type ForwardAccount struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type ForwardOptions struct {
	Registry     bool             `json:"registry,omitempty"`
	Registries   []string         `json:"registries,omitempty"`
	Destinations []string         `json:"destinations,omitempty"`
	HTTP3        bool             `json:"http3"`
	Accounts     []ForwardAccount `json:"accounts"`
	PACPath      string           `json:"pac_path"`
	HideIP       bool             `json:"hide_ip"`
	HideVia      bool             `json:"hide_via"`
	Probe        bool             `json:"probe"`
	ProbeDomain  string           `json:"probe_domain"`
	DialTimeout  int              `json:"dial_timeout"`
	MaxIdle      int              `json:"max_idle"`
	PerHost      int              `json:"per_host"`
	Upstream     string           `json:"upstream"`
	Insecure     bool             `json:"insecure"`
	Ports        []int            `json:"ports"`
	ACL          []string         `json:"acl"`
}

var hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func validHost(host string, wildcard bool) bool {
	if wildcard {
		host = strings.TrimPrefix(host, "*.")
	}
	if len(host) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func addressParts(address string, listen bool) (string, int, error) {
	host, raw, err := net.SplitHostPort(address)
	port, parseErr := strconv.Atoi(raw)
	if err != nil || parseErr != nil || port < 1 || port > 65535 || strconv.Itoa(port) != raw {
		return "", 0, fmt.Errorf("请填写地址和有效端口")
	}
	if host == "" && listen {
		return host, port, nil
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return ip.String(), port, nil
	}
	if !listen && validHost(host, false) {
		return host, port, nil
	}
	return "", 0, fmt.Errorf("监听地址仅支持 IP，上游支持 IP 或域名")
}

func reservedPort(port int) bool {
	return port == 443 || port == 80 || strconv.Itoa(port) == environmentValue("CADDYPILOT_HTTPS_PORT", "443") || internalPort(port)
}
func internalPort(port int) bool {
	for _, address := range []string{":2019", managementListen(), backendUpstream(), normalizeDial(environmentValue("CADDYPILOT_FRONTEND_PROXY", "")), ":" + environmentValue("CADDYPILOT_HTTP_PORT", "80")} {
		_, raw, _ := net.SplitHostPort(address)
		if n, _ := strconv.Atoi(raw); n == port {
			return true
		}
	}
	return false
}

func isRange(source string) bool {
	if addr, err := netip.ParseAddr(source); err == nil {
		return addr.Zone() == ""
	}
	_, err := netip.ParsePrefix(source)
	return err == nil
}

func (rule TransportRule) Dynamic() bool {
	for _, source := range rule.Sources {
		if !isRange(source) {
			return true
		}
	}
	return false
}

type AllowList struct {
	Strict  bool     `json:"strict,omitempty"`
	Sources []string `json:"sources"`
	Refresh int      `json:"refresh"`
}

func (list AllowList) Key() string {
	raw, _ := json.Marshal(list)
	return fmt.Sprintf("ddns-%x", sha256.Sum256(raw))
}

func (rule TransportRule) AllowList() AllowList {
	return AllowList{Sources: rule.Sources, Refresh: rule.Refresh, Strict: rule.Protocol == "forward" && rule.Forward.Registry}
}

func ValidateTransport(rules []TransportRule) error {
	ids := map[string]bool{}
	listeners := map[int][]TransportRule{}
	for _, r := range rules {
		if r.ID == "" || ids[r.ID] || strings.TrimSpace(r.Name) == "" {
			return fmt.Errorf("请填写规则名称并确保 ID 唯一")
		}
		ids[r.ID] = true
		_, port, err := addressParts(r.Listen, true)
		if err != nil {
			return fmt.Errorf("%s：%w", r.Name, err)
		}
		shared := r.Listen == ":443" && len(r.Domains) > 0 && (r.Protocol == "tcp" || (r.Protocol == "forward" && r.Forward.Registry))
		if internalPort(port) || (reservedPort(port) && !shared) {
			return fmt.Errorf("%s：端口 %d 已为网站或管理服务保留", r.Name, port)
		}
		if err := r.validate(); err != nil {
			return fmt.Errorf("%s：%w", r.Name, err)
		}
		if !r.Enabled {
			continue
		}
		for _, prior := range listeners[port] {
			if (!shared && (prior.Protocol != "tcp" || r.Protocol != "tcp")) || prior.Listen != r.Listen || len(prior.Domains) == 0 || len(r.Domains) == 0 {
				return fmt.Errorf("端口 %d 冲突，只有同一 TCP 监听的不同 SNI 可共用端口", port)
			}
			// 禁止白名单未命中后落入更宽泛的通配符路由。
			for _, a := range prior.Domains {
				for _, b := range r.Domains {
					if a == b || covers(a, b) || covers(b, a) {
						return fmt.Errorf("端口 %d 的 SNI 重叠", port)
					}
				}
			}
		}
		listeners[port] = append(listeners[port], r)
	}
	return nil
}

func covers(pattern, host string) bool {
	return strings.HasPrefix(pattern, "*.") && strings.HasSuffix(host, pattern[1:]) && strings.Count(host, ".") == strings.Count(pattern, ".")
}

func (r TransportRule) validate() error {
	if r.Protocol != "tcp" && r.Protocol != "udp" && r.Protocol != "forward" {
		return fmt.Errorf("协议无效")
	}
	if r.Protocol == "udp" && (len(r.Domains) > 0 || r.Terminate) {
		return fmt.Errorf("UDP 不支持 TLS 或 SNI")
	}
	for _, name := range r.Domains {
		if !validHost(name, true) {
			return fmt.Errorf("域名格式无效，请使用小写域名")
		}
	}
	if r.Terminate {
		if len(r.Domains) == 0 {
			return fmt.Errorf("TLS 终止需要域名")
		}
		if r.Certificate == "file" && (strings.TrimSpace(r.CertFile) == "" || strings.TrimSpace(r.KeyFile) == "") {
			return fmt.Errorf("请填写证书和私钥路径")
		}
		if r.Certificate == "auto" && slices.ContainsFunc(r.Domains, func(name string) bool { return strings.HasPrefix(name, "*.") }) {
			return fmt.Errorf("通配符需要 DNS 证书配置或证书文件")
		}
	}
	if r.Enabled && len(r.Sources) == 0 && len(r.DisabledSources) > 0 {
		return fmt.Errorf("所有来源均已停用，请停用规则或至少启用一个来源")
	}
	if r.Dynamic() && r.Protocol == "forward" {
		host, _, err := net.SplitHostPort(backendUpstream())
		if err != nil || (!net.ParseIP(host).IsLoopback() && host != "localhost") {
			return fmt.Errorf("动态代理校验要求管理后端使用回环地址")
		}
	}
	for _, source := range slices.Concat(r.Sources, r.DisabledSources) {
		if !isRange(source) && (!validHost(source, false) || !strings.Contains(source, ".")) {
			return fmt.Errorf("来源白名单格式无效")
		}
	}
	if r.Dynamic() && (r.Refresh < 10 || r.Refresh > 86400) {
		return fmt.Errorf("刷新间隔应在 10 到 86400 秒之间")
	}
	if r.Protocol == "forward" {
		return r.Forward.validate(r)
	}
	if len(r.Targets) == 0 {
		return fmt.Errorf("至少需要一个上游")
	}
	for _, target := range r.Targets {
		host, port, err := addressParts(target, false)
		if err != nil {
			return err
		}
		ip, _ := netip.ParseAddr(host)
		if internalPort(port) || ((ip.IsLoopback() || ip.IsUnspecified() || host == "localhost") && (reservedPort(port) || strings.HasSuffix(r.Listen, ":"+strconv.Itoa(port)))) {
			return fmt.Errorf("不能回环转发到自身或本地保留端口")
		}
	}
	return nil
}

func (f ForwardOptions) validate(r TransportRule) error {
	if f.Registry {
		if err := r.validateRegistry(); err != nil {
			return err
		}
	}
	if f.HTTP3 && !r.Terminate {
		return fmt.Errorf("HTTP/3 需要 HTTPS 代理")
	}
	if len(f.Accounts) == 0 {
		if len(r.Sources) == 0 || f.Probe {
			return fmt.Errorf("请设置代理账号，免认证时须配置受限来源且不能开启探测防护")
		}
		for _, source := range r.Sources {
			if strings.HasSuffix(source, "/0") {
				return fmt.Errorf("免认证时不能放行全部来源")
			}
		}
	}
	names := map[string]bool{}
	for _, a := range f.Accounts {
		if strings.TrimSpace(a.Username) == "" || strings.ContainsAny(a.Username, ":\r\n") || names[a.Username] || a.Password == "" {
			return fmt.Errorf("请填写唯一的用户名及密码，用户名不能包含冒号")
		}
		names[a.Username] = true
	}
	if f.PACPath != "" && (!strings.HasPrefix(f.PACPath, "/") || len(r.Domains) == 0) {
		return fmt.Errorf("PAC 路径须以 / 开头且需要代理域名")
	}
	if f.ProbeDomain != "" && !validHost(f.ProbeDomain, false) {
		return fmt.Errorf("探测防护域名无效")
	}
	if f.DialTimeout < 0 || f.DialTimeout > 86400 || f.MaxIdle < -1 || f.PerHost < 0 {
		return fmt.Errorf("超时或连接池数值无效")
	}
	for _, port := range f.Ports {
		if port < 1 || port > 65535 {
			return fmt.Errorf("目标端口须在 1 到 65535 之间")
		}
	}
	if f.Upstream != "" {
		u, err := url.Parse(f.Upstream)
		if err != nil || u.Hostname() == "" || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, u.Scheme) || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
			return fmt.Errorf("请输入有效的上级代理 URL")
		}
		if len(f.ACL) > 0 || len(f.Ports) > 0 {
			return fmt.Errorf("上级代理会跳过本地 ACL 和端口检查，请清空限制并在上级配置")
		}
	}
	for _, line := range f.ACL {
		parts := strings.Fields(line)
		if len(parts) < 2 || (parts[0] != "allow" && parts[0] != "deny") {
			return fmt.Errorf("ACL 每行以 allow 或 deny 开头，后接目标")
		}
		for _, subject := range parts[1:] {
			if !isRange(subject) && !validHost(subject, true) {
				return fmt.Errorf("ACL 目标无效")
			}
		}
	}
	return nil
}

func (r TransportRule) connectionPolicy(files *customTLS, policies *tlsPolicyAccumulator, managed map[string]struct{}) (map[string]any, error) {
	if !r.Terminate {
		return nil, nil
	}
	policy := map[string]any{"match": map[string]any{"sni": r.Domains}}
	switch r.Certificate {
	case "file":
		files.addFiles(r.Domains, r.CertFile, r.KeyFile)
		return files.policies[len(files.policies)-1], nil
	case "reuse":
		return policy, nil
	case "auto":
		for _, name := range r.Domains {
			managed[name] = struct{}{}
		}
		return policy, nil
	}
	if r.TLSProfile.CertificateProfileID == nil {
		return nil, fmt.Errorf("未解析代理证书配置")
	}
	automation, err := siteTLSPolicy(r.TLSProfile)
	if err != nil {
		return nil, err
	}
	subjects := r.Domains
	if automation != nil {
		if err := policies.Add(automation); err != nil {
			return nil, err
		}
		subjects = automation["subjects"].([]string)
	}
	for _, name := range subjects {
		managed[name] = struct{}{}
	}
	return policy, nil
}

func (r TransportRule) layerRoute(directory string, policy map[string]any) map[string]any {
	match := map[string]any{}
	if len(r.Domains) > 0 {
		match["tls"] = map[string]any{"sni": r.Domains}
	}
	if r.Dynamic() {
		match["remote_ip_list"] = map[string]any{"remote_ip_file": filepath.Join(directory, r.AllowList().Key())}
	} else if len(r.Sources) > 0 {
		match["remote_ip"] = map[string]any{"ranges": r.Sources}
	}
	handlers := []map[string]any{}
	if r.Terminate {
		handlers = append(handlers, map[string]any{"handler": "tls", "connection_policies": []map[string]any{policy}})
	}
	upstreams := []map[string]any{}
	for _, target := range r.Targets {
		if r.Protocol == "udp" {
			target = "udp/" + target
		}
		upstreams = append(upstreams, map[string]any{"dial": []string{target}})
	}
	handlers = append(handlers, map[string]any{"handler": "proxy", "upstreams": upstreams})
	route := map[string]any{"handle": handlers}
	if len(match) > 0 {
		route["match"] = []map[string]any{match}
	}
	return route
}

func (r TransportRule) forwardHandler() map[string]any {
	f := r.Forward
	handler := map[string]any{
		"handler": "forward_proxy", "hosts": r.Domains, "hide_ip": f.HideIP, "hide_via": f.HideVia,
		"pac_path": f.PACPath, "upstream": f.Upstream, "disable_insecure_upstreams_check": f.Insecure,
		"allowed_ports": f.Ports, "max_idle_conns": f.MaxIdle, "max_idle_conns_per_host": f.PerHost,
		"dial_timeout": fmt.Sprintf("%ds", f.DialTimeout),
	}
	if f.Probe {
		handler["probe_resistance"] = map[string]string{"domain": f.ProbeDomain}
	}
	if len(f.Accounts) > 0 {
		// 插件按字节比较 Basic 请求头，[][]byte 在 JSON 中还会再编码一次。
		credentials := [][]byte{}
		for _, account := range f.Accounts {
			credentials = append(credentials, []byte(base64.StdEncoding.EncodeToString([]byte(account.Username+":"+account.Password))))
		}
		handler["auth_credentials"] = credentials
	}
	acl := []map[string]any{}
	if !f.Registry && f.Upstream == "" && len(f.ACL) == 0 {
		acl = append(acl, map[string]any{"subjects": blockedNetworks, "allow": false})
	}
	for _, line := range f.ACL {
		fields := strings.Fields(line)
		acl = append(acl, map[string]any{"allow": fields[0] == "allow", "subjects": fields[1:]})
	}
	handler["acl"] = acl
	return handler
}
func (r TransportRule) forwardServer(policy map[string]any) map[string]any {
	f := r.Forward
	route := map[string]any{"handle": r.authorized(r.forwardHandler())}
	if len(r.Sources) > 0 && !r.Dynamic() {
		route["match"] = []map[string]any{{"remote_ip": map[string]any{"ranges": r.Sources}}}
	}
	protocols := []string{"h1", "h2"}
	if f.HTTP3 {
		protocols = append(protocols, "h3")
	}
	server := map[string]any{
		"listen": []string{r.Listen}, "automatic_https": map[string]bool{"disable": true},
		"protocols": protocols,
		"routes":    []map[string]any{route, {"handle": []map[string]any{{"handler": "static_response", "status_code": 404}}}},
	}
	if r.Terminate {
		server["tls_connection_policies"] = []map[string]any{policy}
	}
	return server
}

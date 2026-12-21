package caddygen

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"go-fiber-starter/internal/model/proxysite"
)

const SourceCheckPath = "/internal/transport/"

// 仅允许精确的仓库、令牌和分发域名。区域性重定向可按需追加。
var RegistryHosts = map[string][]string{
	"Docker Hub": {"registry-1.docker.io", "registry.docker.io", "auth.docker.io", "production.cloudflare.docker.com", "production.cloudfront.docker.com", "docker-images-prod.6aa30f8b08e16409b46e0173d6de2f56.r2.cloudflarestorage.com"},
	"GHCR":       {"ghcr.io", "pkg-containers.githubusercontent.com", "objects.githubusercontent.com"},
	"GCR":        {"gcr.io", "us.gcr.io", "eu.gcr.io", "asia.gcr.io", "mirror.gcr.io", "storage.googleapis.com", "oauth2.googleapis.com"},
	"Quay":       {"quay.io", "cdn.quay.io", "cdn01.quay.io", "cdn02.quay.io", "cdn03.quay.io", "cdn04.quay.io", "cdn05.quay.io", "cdn06.quay.io"},
	"Kubernetes": {"registry.k8s.io", "k8s.gcr.io", "us-west1-docker.pkg.dev", "us-east1-docker.pkg.dev", "us-central1-docker.pkg.dev", "europe-west1-docker.pkg.dev", "asia-east1-docker.pkg.dev", "storage.googleapis.com"},
	"MCR":        {"mcr.microsoft.com", "mcr-0001.mcr-msedge.net", "mcr-0001.mcr-msedge.net.edgesuite.net", "eastus.data.mcr.microsoft.com", "westus.data.mcr.microsoft.com"},
}

var blockedNetworks = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "168.63.129.16/32",
	"::/3", "4000::/2", "8000::/1", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
}

func PublicSource(source string) bool {
	prefix, err := netip.ParsePrefix(source)
	if err != nil {
		ip, err := netip.ParseAddr(source)
		if err != nil || ip.Zone() != "" {
			return false
		}
		prefix = netip.PrefixFrom(ip, ip.BitLen())
	}
	if prefix.Addr().Is4In6() || prefix != prefix.Masked() {
		return false
	}
	for _, cidr := range blockedNetworks {
		if prefix.Overlaps(netip.MustParsePrefix(cidr)) {
			return false
		}
	}
	return true
}

func (f ForwardOptions) registryHosts() []string {
	hosts := slices.Clone(f.Destinations)
	for _, name := range f.Registries {
		hosts = append(hosts, RegistryHosts[name]...)
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

func (r TransportRule) validateRegistry() error {
	f := r.Forward
	if !r.Terminate || len(r.Domains) != 1 || !validHost(r.Domains[0], false) || !strings.Contains(r.Domains[0], ".") {
		return fmt.Errorf("仓库代理需要独立的精确 HTTPS 域名")
	}
	if f.Upstream != "" || f.Insecure || len(f.ACL) > 0 || f.HTTP3 || f.PACPath != "" || f.Probe || f.ProbeDomain != "" {
		return fmt.Errorf("仓库代理仅支持受限的 HTTPS CONNECT，不能启用上级代理、PAC、探测防护、HTTP/3 或自定义 ACL")
	}
	if len(r.Sources) == 0 {
		return fmt.Errorf("仓库代理必须至少启用一个公网 IP、CIDR 或 DDNS 来源")
	}
	for _, s := range r.Sources {
		if isRange(s) && !PublicSource(s) {
			return fmt.Errorf("仓库代理仅允许公网来源，CIDR 请填写网络地址")
		}
	}
	for _, name := range f.Registries {
		if _, ok := RegistryHosts[name]; !ok {
			return fmt.Errorf("未知仓库预设")
		}
	}
	hosts := f.registryHosts()
	if len(hosts) == 0 {
		return fmt.Errorf("至少选择一个仓库或填写目标域名")
	}
	for _, host := range hosts {
		if !validHost(host, false) || !strings.Contains(host, ".") || host == r.Domains[0] || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
			return fmt.Errorf("目标必须为独立的精确公网域名")
		}
	}
	for _, port := range f.Ports {
		if internalPort(port) || port == 80 || (port != 443 && (reservedPort(port) || strings.HasSuffix(r.Listen, fmt.Sprintf(":%d", port)))) {
			return fmt.Errorf("不能连接管理或本机保留端口")
		}
	}
	return nil
}

func (r TransportRule) authorized(handler map[string]any) []map[string]any {
	chain := []map[string]any{{"handler": "vars", "access_logger_names": []string{"forward"}}}
	if r.Dynamic() {
		// 每次 CONNECT 都重新校验真实对端，包括同一条 HTTP/2 连接上的新流。
		chain = append(chain, map[string]any{
			"handler": "reverse_proxy", "rewrite": map[string]string{"method": "GET", "uri": SourceCheckPath + r.AllowList().Key()},
			"headers":         map[string]any{"request": map[string]any{"delete": []string{"Authorization", "Cookie", "Proxy-Authorization", "Forwarded", "X-Forwarded-*"}, "set": map[string][]string{"Host": {"localhost"}, "X-Pilot-Peer": {"{http.request.remote.host}"}}}},
			"upstreams":       []map[string]string{{"dial": backendUpstream()}},
			"handle_response": []map[string]any{{"match": map[string]any{"status_code": []int{204}}, "routes": []map[string]any{{"handle": []map[string]any{{"handler": "vars"}}}}}},
		})
	}
	return append(chain, handler)
}
func denyConnect(match map[string]any) map[string]any {
	return denyWithLog(match, map[string]any{"handler": "vars", "access_logger_names": []string{"forward"}})
}
func denyWithLog(match, logHandler map[string]any) map[string]any {
	return map[string]any{"match": []map[string]any{match}, "terminal": true, "handle": []map[string]any{logHandler, {"handler": "static_response", "status_code": 403}}}
}

func (r TransportRule) registryRoutes() []map[string]any {
	h := r.forwardHandler()
	hosts := r.Forward.registryHosts()
	ports := r.Forward.Ports
	if len(ports) == 0 {
		ports = []int{443}
	}
	h["allowed_ports"] = ports
	deny := slices.Clone(blockedNetworks)
	if addresses, err := net.InterfaceAddrs(); err == nil {
		for _, address := range addresses {
			if prefix, err := netip.ParsePrefix(address.String()); err == nil && PublicSource(prefix.Addr().String()) {
				deny = append(deny, prefix.Addr().String())
			}
		}
	}
	slices.Sort(deny)
	// forwardproxy 会在解析后按以下顺序检查每个地址，再直接拨号该 IP。
	h["acl"] = []map[string]any{{"subjects": deny, "allow": false}, {"subjects": hosts, "allow": true}, {"subjects": []string{"all"}, "allow": false}}
	sni := "{http.request.tls.server_name} == '" + r.Domains[0] + "'"
	encoded, _ := json.Marshal(hosts)
	match := map[string]any{"method": []string{"CONNECT"}, "expression": sni + " && {http.request.proto} in ['HTTP/1.1','HTTP/2.0'] && {http.request.host} in " + string(encoded)}
	if !r.Dynamic() {
		match["remote_ip"] = map[string]any{"ranges": r.Sources}
	}
	return []map[string]any{
		{"match": []map[string]any{match}, "handle": r.authorized(h), "terminal": true},
		denyConnect(map[string]any{"expression": sni}),
	}
}

func validateSiteOverlap(sites []proxysite.ProxySite, rules []TransportRule) error {
	for _, r := range rules {
		if !r.Enabled || r.Listen != ":443" {
			continue
		}
		for _, site := range sites {
			if !site.Enabled {
				continue
			}
			domains, err := decodeStringList(site.Domains)
			if err != nil {
				return err
			}
			for _, domain := range domains {
				domain = strings.TrimSuffix(strings.ToLower(domain), ".")
				for _, name := range r.Domains {
					if domain == name || domain == "*" || covers(domain, name) || covers(name, domain) {
						return fmt.Errorf("%s 的共享 SNI 与网站 %s 冲突", r.Name, site.Name)
					}
				}
			}
		}
	}
	return nil
}

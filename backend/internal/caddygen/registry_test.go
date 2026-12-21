package caddygen

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"go-fiber-starter/internal/model/proxysite"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// HTTPS 默认同时启用 QUIC。Windows 的 TCP 与 UDP 保留范围可能不同。
func sharedTestAddress(t *testing.T) string {
	t.Helper()
	for i := 0; i < 64; i++ {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := listener.Addr().String()
		socket, err := net.ListenPacket("udp4", addr)
		listener.Close()
		if err == nil {
			socket.Close()
			return addr
		}
	}
	t.Fatal("无可用的 TCP/UDP 共用测试端口")
	return ""
}

func registryRule() TransportRule {
	return TransportRule{ID: "drp", Name: "仓库", Enabled: true, Listen: ":443", Protocol: "forward", Domains: []string{"drp.example.test"}, Terminate: true, Certificate: "auto", Sources: []string{"8.8.8.8"}, Refresh: 60, Forward: ForwardOptions{Registry: true, Registries: []string{"Docker Hub", "GHCR"}, Ports: []int{443}, HideIP: true, HideVia: true}}
}
func TestRegistryConstraints(t *testing.T) {
	for _, change := range []func(*TransportRule){
		func(r *TransportRule) { r.Sources = nil }, func(r *TransportRule) { r.Sources = []string{"::ffff:127.0.0.1"} }, func(r *TransportRule) { r.Sources = []string{"10.0.0.0/8"} }, func(r *TransportRule) { r.Forward.Upstream = "https://upper.test" }, func(r *TransportRule) { r.Forward.Destinations = []string{"*"} }, func(r *TransportRule) { r.Forward.Ports = []int{2019} }, func(r *TransportRule) { r.Forward.Registries = nil }, func(r *TransportRule) { r.Terminate = false },
	} {
		r := registryRule()
		change(&r)
		if ValidateTransport([]TransportRule{r}) == nil {
			t.Error("危险规则通过校验")
		}
	}
	site := testSite(true, []string{"localhost:3000"})
	site.Domains = mustJSON([]string{"*.example.test"})
	if _, err := GenerateWithTransport([]proxysite.ProxySite{site}, []TransportRule{registryRule()}, ""); err == nil {
		t.Fatal("未检测网站冲突")
	}
}

// 在本机回环验证共享端口。通过显式的独立测试目录可另外导出容器专用配置。
func TestGeneratedRegistry(t *testing.T) {
	dir := t.TempDir()
	lab := os.Getenv("CADDYPILOT_DIND_TEST_DIR")
	if lab == "" {
		t.Setenv("CADDYPILOT_LOG_DIR", dir)
	}
	if lab != "" {
		if err := os.Mkdir(lab, 0700); err != nil {
			t.Fatal(err)
		}
		dir = lab
	}
	cert, key, roots := localCertificate(t, dir)
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "website") }))
	defer web.Close()
	pass := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "pass") }))
	pass.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	pass.StartTLS()
	defer pass.Close()
	addr, admin := sharedTestAddress(t), transportTestAddress(t)
	r := registryRule()
	if lab != "" {
		cert, key = "/tmp/local.pem", "/tmp/local.key"
	}
	r.Certificate, r.CertFile, r.KeyFile = "file", cert, key
	site := testSite(true, []string{web.Listener.Addr().String()})
	site.Domains = mustJSON([]string{"web.example.test"})
	site.EnableHTTPS = true
	site.CertificateType = "file"
	site.ProxyOptions.CertificateFile = cert
	site.ProxyOptions.KeyFile = key
	l4 := TransportRule{ID: "pass", Name: "透传", Protocol: "tcp", Listen: ":443", Enabled: true, Domains: []string{"pass.example.test"}, Targets: []string{pass.Listener.Addr().String()}, Sources: []string{"127.0.0.1"}}
	raw, err := GenerateWithTransport([]proxysite.ProxySite{site}, []TransportRule{r, l4}, dir)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	servers, _ := serverMap(config)
	delete(servers, "proxy-http")
	delete(servers, ManagementServerName)
	if len(servers) != 1 {
		t.Fatal("重复监听 443")
	}
	server := servers["proxy-https"].(map[string]any)
	server["automatic_https"] = map[string]bool{"disable": true}
	config["admin"] = map[string]any{"listen": admin, "config": map[string]bool{"persist": false}}
	if lab != "" {
		config["admin"] = map[string]bool{"disabled": true}
		routes := server["routes"].([]any)
		routes[len(routes)-1].(map[string]any)["handle"] = []any{map[string]any{"handler": "static_response", "body": "website"}}
		server["logs"] = map[string]any{}
		payload, _ := json.Marshal(config)
		if err := os.WriteFile(filepath.Join(dir, "lab.json"), payload, 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	server["listen"] = []string{addr}
	payload, _ := json.Marshal(config)
	stop := runLocalCaddy(t, dir, payload, addr)
	request := func(name, source string) string {
		d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}}
		client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{ForceAttemptHTTP2: true, DialContext: d.DialContext, TLSClientConfig: &tls.Config{ServerName: name, RootCAs: roots}}}
		defer client.CloseIdleConnections()
		req, _ := http.NewRequest("GET", "https://"+addr, nil)
		req.Host = name
		resp, err := client.Do(req)
		if err != nil {
			if name == "web.example.test" || source == "127.0.0.1" {
				t.Logf("请求失败 %s: %v", name, err)
			}
			return ""
		}
		defer resp.Body.Close()
		if name == "web.example.test" && resp.ProtoMajor != 2 {
			t.Error("网站未保留 HTTP/2")
		}
		if resp.StatusCode != 200 {
			t.Logf("响应 %s: %d", name, resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	verify := func() {
		if got := request("web.example.test", "127.0.0.2"); got != "website" {
			t.Fatalf("非白名单网站响应 %q", got)
		}
		if got := request("pass.example.test", "127.0.0.1"); got != "pass" {
			t.Fatalf("透传响应 %q", got)
		}
		if got := request("pass.example.test", "127.0.0.2"); got != "" {
			t.Fatal("透传来源绕过")
		}
		for _, name := range []string{"web.example.test", "drp.example.test", "other.example.test"} {
			for _, target := range []string{"ghcr.io:443", "127.0.0.1:2019", "[::1]:443", "169.254.169.254:80"} {
				conn, status, err := openTunnel(addr, name, "127.0.0.2", target, roots)
				if err != nil {
					t.Fatal(err)
				}
				conn.Close()
				if !strings.HasPrefix(status, "403") {
					t.Fatal(name, status)
				}
			}
		}
	}
	verify()
	logged, err := os.ReadFile(filepath.Join(dir, "forward.log"))
	if err != nil || bytes.Count(logged, []byte("handled request")) != 4 || bytes.Contains(logged, []byte("ghcr.io")) {
		t.Fatalf("仓库代理日志分流错误，记录数 %d: %v", bytes.Count(logged, []byte("handled request")), err)
	}
	reload := func(raw []byte) int {
		resp, err := http.Post("http://"+admin+"/load", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if reload(bytes.Replace(payload, []byte("forward_proxy"), []byte("missing_handler"), 1)) < 400 {
		t.Fatal("无效配置被接受")
	}
	verify()
	if reload(bytes.Replace(payload, []byte("8.8.8.8"), []byte("8.8.4.4"), 1)) != 200 {
		t.Fatal("热加载失败")
	}
	verify()
	stop()
	runLocalCaddy(t, dir, payload, addr)
	verify()
}

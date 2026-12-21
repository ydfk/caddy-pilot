package caddygen

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func transportTestAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// 使用临时证书、回环端口和关闭管理 API 的独立进程，避免连接或替换现有服务。
func TestTransportCaddyIntegration(t *testing.T) {
	binary := os.Getenv("CADDYPILOT_TRANSPORT_TEST_BINARY")
	if binary == "" {
		t.Skip("未指定带代理模块的 Caddy")
	}
	dir := t.TempDir()
	t.Setenv("CADDYPILOT_LOG_DIR", dir)
	t.Setenv("CADDYPILOT_MANAGE_ADDR", transportTestAddress(t))
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(key, "")
	}
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "terminated") }))
	defer plain.Close()
	certPath, keyPath, roots := localCertificate(t, dir)
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	secure := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "passthrough") }))
	secure.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	secure.StartTLS()
	defer secure.Close()
	write := func(name string, content []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	listen := transportTestAddress(t)
	forward := transportTestAddress(t)
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		buf := make([]byte, 64)
		n, addr, err := udp.ReadFrom(buf)
		if err == nil {
			udp.WriteTo(buf[:n], addr)
		}
	}()
	udpPort, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	udpListen := udpPort.LocalAddr().String()
	udpPort.Close()
	rules := []TransportRule{
		{ID: "a", Name: "TLS", Enabled: true, Listen: listen, Protocol: "tcp", Targets: []string{plain.Listener.Addr().String()}, Domains: []string{"example.com"}, Terminate: true, Certificate: "file",
			CertFile: certPath, KeyFile: keyPath, Sources: []string{"home.example.com"}, Refresh: 60},
		{ID: "b", Name: "SNI", Enabled: true, Listen: listen, Protocol: "tcp", Targets: []string{secure.Listener.Addr().String()}, Domains: []string{"other.example.com"}, Sources: []string{"127.0.0.1"}},
		{ID: "c", Name: "代理", Enabled: true, Listen: forward, Protocol: "forward", Sources: []string{"127.0.0.1"}, Forward: ForwardOptions{Accounts: []ForwardAccount{{Username: "test", Password: "test-only"}}, ACL: []string{"allow 127.0.0.1", "deny all"}}},
		{ID: "d", Name: "UDP", Enabled: true, Listen: udpListen, Protocol: "udp", Targets: []string{udp.LocalAddr().String()}},
	}
	httpsProxy := rules[2]
	httpsProxy.ID = "https"
	httpsProxy.Listen = transportTestAddress(t)
	httpsProxy.Domains = []string{"example.com"}
	httpsProxy.Terminate = true
	httpsProxy.Certificate = "file"
	httpsProxy.CertFile = rules[0].CertFile
	httpsProxy.KeyFile = rules[0].KeyFile
	httpsProxy.Forward.Probe = true
	httpsProxy.Forward.ProbeDomain = "hidden.example.test"
	httpsProxy.Forward.PACPath = "/proxy.pac"
	rules = append(rules, httpsProxy)
	list := rules[0].AllowList().Key()
	write(list, []byte("127.0.0.1\n"))
	raw, err := GenerateWithTransport(nil, rules, dir)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	config["admin"] = map[string]bool{"disabled": true}
	payload, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	path := write("test.json", payload)
	cmd := exec.CommandContext(t.Context(), binary, "run", "--config", path)
	cmd.Dir = dir
	var logs bytes.Buffer
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
		if strings.Contains(logs.String(), "hidden.example.test") {
			t.Error("探测域名进入运行日志")
		}
		if t.Failed() && !strings.Contains(logs.String(), "hidden.example.test") {
			t.Log(logs.String())
		}
	}()
	for i := 0; i < 100; i++ {
		conn, err := net.DialTimeout("tcp", forward, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	request := func(name string) (string, error) {
		dialer := net.Dialer{Timeout: 2 * time.Second}
		conn, err := tls.DialWithDialer(&dialer, "tcp", listen, &tls.Config{ServerName: name, RootCAs: roots})
		if err != nil {
			return "", err
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", name)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		return string(body), err
	}
	for name, want := range map[string]string{"example.com": "terminated", "other.example.com": "passthrough"} {
		if got, err := request(name); err != nil || got != want {
			t.Fatalf("SNI %s: %s %v", name, got, err)
		}
	}
	if err := os.Rename(write("next-list", []byte("\n")), filepath.Join(dir, list)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)
	if _, err := request("example.com"); err == nil {
		t.Fatal("撤销白名单后连接仍被放行")
	}
	for _, auth := range []bool{false, true} {
		conn, err := net.DialTimeout("tcp", forward, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		target := plain.Listener.Addr().String()
		header := ""
		want := "407"
		if auth {
			header = "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("test:test-only")) + "\r\n"
			want = "200"
		}
		fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s\r\n", target, target, header)
		line, err := bufio.NewReader(conn).ReadString('\n')
		conn.Close()
		if err != nil || !strings.Contains(line, want) {
			t.Fatalf("CONNECT 期望 %s，得到 %s %v", want, line, err)
		}
	}
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{ServerName: "example.com", RootCAs: roots}}}
	defer client.CloseIdleConnections()
	pac, err := http.NewRequest(http.MethodGet, "https://"+httpsProxy.Listen+"/proxy.pac", nil)
	if err != nil {
		t.Fatal(err)
	}
	pac.Host = "example.com"
	response, err := client.Do(pac)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || !bytes.Contains(body, []byte("FindProxyForURL")) {
		t.Fatalf("HTTPS PAC 返回异常 %d %v", response.StatusCode, err)
	}
	conn, err := net.DialTimeout("udp", udpListen, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	conn.Write([]byte("echo"))
	buf := make([]byte, 4)
	if _, err := conn.Read(buf); err != nil || string(buf) != "echo" {
		t.Fatalf("UDP 转发失败: %v", err)
	}
	// 关闭本地上游，确认失败拨号只记录结果，不泄露地址。
	secure.Close()
	if _, err := request("other.example.com"); err == nil {
		t.Fatal("上游关闭后仍然可用")
	}
	for _, name := range []string{"forward", "layer4"} {
		raw, err := os.ReadFile(filepath.Join(dir, name+".log"))
		if err != nil || len(raw) == 0 {
			t.Fatalf("%s 日志为空: %v", name, err)
		}
		if bytes.Contains(raw, []byte("127.0.0.1")) || bytes.Contains(raw, []byte("test-only")) || bytes.Contains(raw, []byte("Proxy-Authorization")) {
			t.Fatalf("%s 日志未脱敏", name)
		}
		if name == "layer4" && !bytes.Contains(raw, []byte(`"error":"failed"`)) {
			t.Error("缺少脱敏后的失败记录")
		}
		if name == "layer4" && bytes.Count(raw, []byte("dial upstream")) < 3 {
			t.Error("缺少 TCP 或 UDP 拨号日志")
		}
		if name == "forward" && !bytes.Contains(raw, []byte(`"status":407`)) {
			t.Error("未记录认证失败")
		}
	}
}

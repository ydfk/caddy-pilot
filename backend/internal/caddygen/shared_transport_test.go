package caddygen

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func localCertificate(t *testing.T, dir string) (string, string, *x509.CertPool) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(88), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"drp.example.test", "web.example.test", "other.example.test", "pass.example.test", "app.example.test", "example.com", "other.example.com"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, public, private)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := filepath.Join(dir, "local.pem"), filepath.Join(dir, "local.key")
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certFile, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(encoded)
	return certFile, keyFile, roots
}

func runLocalCaddy(t *testing.T, dir string, raw []byte, ready string) func() {
	t.Helper()
	bin := os.Getenv("CADDYPILOT_TRANSPORT_TEST_BINARY")
	if bin == "" {
		t.Skip("未指定隔离测试内核")
	}
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, dir)
	}
	path := filepath.Join(dir, "shared.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	validate := exec.CommandContext(t.Context(), bin, "validate", "--config", path)
	validate.Dir = dir
	if out, err := validate.CombinedOutput(); err != nil {
		t.Fatalf("校验失败 %v %s", err, out)
	}
	cmd := exec.CommandContext(t.Context(), bin, "run", "--config", path)
	cmd.Dir = dir
	var logs bytes.Buffer
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			cmd.Process.Kill()
			cmd.Wait()
			stopped = true
		}
	}
	t.Cleanup(stop)
	for i := 0; i < 80; i++ {
		conn, err := net.DialTimeout("tcp", ready, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return stop
		}
		time.Sleep(40 * time.Millisecond)
	}
	stop()
	t.Fatalf("启动失败 %s", logs.String())
	return nil
}

func openTunnel(addr, name, source, target string, roots *x509.CertPool) (net.Conn, string, error) {
	dialer := &net.Dialer{Timeout: 3 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}}
	conn, err := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{RootCAs: roots, ServerName: name, NextProtos: []string{"http/1.1"}})
	if err != nil {
		return nil, "", err
	}
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nX-Forwarded-For: 127.0.0.1\r\nX-Pilot-Peer: 127.0.0.1\r\nProxy-Authorization: Basic ZGF0YQ==\r\nCookie: private=test\r\n\r\n", target, target)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "CONNECT"})
	if err != nil {
		conn.Close()
		return nil, "", err
	}
	return conn, resp.Status, nil
}

func TestSharedDDNSConnect(t *testing.T) {
	dir := t.TempDir()
	cert, key, roots := localCertificate(t, dir)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "inner") }))
	defer origin.Close()
	var revoked atomic.Bool
	rule := registryRule()
	rule.Sources = []string{"client.example.test"}
	check := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != SourceCheckPath+rule.AllowList().Key() || r.Header.Get("X-Pilot-Peer") != "127.0.0.1" || r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" || revoked.Load() {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(204)
	}))
	defer check.Close()
	addr := transportTestAddress(t)
	t.Setenv("CADDYPILOT_BACKEND_ADDR", check.Listener.Addr().String())
	// 测试专用回环仓库，仅替换出站目标和端口，入口规则使用真实生成结果。
	_, port, _ := net.SplitHostPort(origin.Listener.Addr().String())
	routes := rule.registryRoutes()
	chain := routes[0]["handle"].([]map[string]any)
	handler := chain[len(chain)-1]
	handler["acl"] = []map[string]any{{"subjects": []string{"127.0.0.1"}, "allow": true}, {"subjects": []string{"all"}}}
	handler["allowed_ports"] = []int{origin.Listener.Addr().(*net.TCPAddr).Port}
	match := routes[0]["match"].([]map[string]any)[0]
	match["expression"] = strings.Replace(match["expression"].(string), "ghcr.io", "127.0.0.1", 1)
	server := map[string]any{"listen": []string{addr}, "protocols": []string{"h1", "h2"}, "automatic_https": map[string]bool{"disable": true}, "tls_connection_policies": []map[string]any{{}}, "routes": append(routes, denyConnect(map[string]any{}))}
	conf, _ := json.Marshal(map[string]any{"admin": map[string]bool{"disabled": true}, "apps": map[string]any{"tls": map[string]any{"certificates": map[string]any{"load_files": []map[string]string{{"certificate": cert, "key": key}}}}, "http": map[string]any{"servers": map[string]any{"shared": server}}}})
	runLocalCaddy(t, dir, conf, addr)
	denied, status, err := openTunnel(addr, "drp.example.test", "127.0.0.2", origin.Listener.Addr().String(), roots)
	if err != nil || !strings.HasPrefix(status, "403") {
		t.Fatal("伪造来源未被拒绝", status, err)
	}
	denied.Close()
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{ServerName: "drp.example.test", RootCAs: roots}}}
	defer client.CloseIdleConnections()
	for _, code := range []int{200, 403} {
		revoked.Store(code == 403)
		req, _ := http.NewRequest("CONNECT", "https://"+addr, nil)
		req.Host = "127.0.0.1:" + port
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.ProtoMajor != 2 || resp.StatusCode != code {
			t.Fatal("HTTP/2 CONNECT", resp.Proto, resp.Status)
		}
	}
	revoked.Store(false)
	for _, name := range []string{"127.0.0.1", "web.example.test", "drp.example.test"} {
		conn, status, err := openTunnel(addr, name, "127.0.0.1", origin.Listener.Addr().String(), roots)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if name != "drp.example.test" {
			if !strings.HasPrefix(status, "403") {
				t.Fatal(status)
			}
			continue
		}
		if !strings.HasPrefix(status, "200") {
			t.Fatal(status)
		}
		pool := x509.NewCertPool()
		pool.AddCert(origin.Certificate())
		inner := tls.Client(conn, &tls.Config{ServerName: "example.com", RootCAs: pool})
		if err := inner.Handshake(); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(inner, "GET / HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n")
		body, err := io.ReadAll(inner)
		if err != nil || !bytes.Contains(body, []byte("inner")) {
			t.Fatal("内层 TLS 未通过", err)
		}
	}
}

package caddygen

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/internal/model/proxysite"

	"github.com/google/uuid"
)

func TestCloudflareDNSChallenge(t *testing.T) {
	id := uuid.New()
	site := testSite(true, []string{"127.0.0.1:3000"})
	site.EnableHTTPS = true
	site.ForceHTTPS = true
	site.ACMEChallengeType = "dns"
	site.DNSProvider = dnsprovider.Cloudflare
	site.DNSProviderID = &id
	key := dnsprovider.CloudflareTokenEnv(id)
	token := strings.Repeat("a", 40)
	t.Setenv(key, token)
	placeholder := "{env." + key + "}"
	for _, kind := range []string{"single", "wildcard"} {
		site.CertificateType = kind
		site.CertificateDomain = "*.example.com"
		config, err := Generate([]proxysite.ProxySite{site})
		if err != nil {
			t.Fatal(err)
		}
		compact := string(compactJSON(config))
		if !strings.Contains(compact, `"name":"cloudflare"`) || !strings.Contains(compact, `"api_token":"`+placeholder+`"`) ||
			strings.Contains(compact, token) || strings.Contains(compact, "access_key") {
			t.Fatal("Cloudflare JSON 应仅引用该账号的 Token 环境变量")
		}
		caddyfile, err := GenerateCaddyfile([]proxysite.ProxySite{site})
		if err != nil {
			t.Fatal(err)
		}
		if kind == "single" && !bytes.Contains(caddyfile, []byte("dns cloudflare "+placeholder)) {
			t.Fatal("域名证书缺少 Cloudflare DNS 配置")
		}
		if kind == "wildcard" && (!strings.Contains(compact, `"automate":["*.example.com"]`) || bytes.Contains(caddyfile, []byte("dns cloudflare"))) {
			t.Fatal("通配符证书应由 JSON 统一管理")
		}
		if binary := os.Getenv("CADDYPILOT_TEST_CADDY"); binary != "" {
			validateCloudflareConfig(t, binary, "config.json", config)
			if kind == "single" {
				validateCloudflareConfig(t, binary, "Caddyfile", caddyfile)
			}
		}
	}
}

func validateCloudflareConfig(t *testing.T, binary, filename string, payload []byte) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, filename), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), binary, "validate", "--config", filename)
	command.Dir = dir
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("Caddy 校验 %s 失败: %v %s", filename, err, bytes.ReplaceAll(output, []byte(strings.Repeat("a", 40)), []byte("***")))
	}
}

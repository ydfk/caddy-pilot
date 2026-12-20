package dnsprovider

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"go-fiber-starter/internal/model/certificate"
	model "go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/internal/model/proxysite"
	"go-fiber-starter/internal/service"
	"go-fiber-starter/pkg/db"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestCloudflareProviderLifecycle(t *testing.T) {
	previous := db.DB
	t.Cleanup(func() { db.DB = previous })
	t.Setenv("CADDYPILOT_SECRET_KEY", "test-only")
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	db.DB = database
	if err := database.AutoMigrate(&model.DNSProvider{}, &certificate.CertificateProfile{}, &proxysite.ProxySite{}); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	RegisterRoutes(humago.New(mux, huma.DefaultConfig("DNS 测试", "1")))
	token := strings.Repeat("a", 40)
	replacement := "cfut_" + strings.Repeat("b", 64)
	request := func(method, path string, body map[string]any, status int) []byte {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/dns-providers"+path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		mux.ServeHTTP(result, req)
		if result.Code != status {
			t.Fatalf("%s 期望 %d，实际 %d", method, status, result.Code)
		}
		for _, forbidden := range []string{token, replacement, "bad-token", "api_token"} {
			if strings.Contains(result.Body.String(), forbidden) {
				t.Fatal("响应中不应包含 Token 或凭据字段")
			}
		}
		return result.Body.Bytes()
	}

	body := map[string]any{"provider_type": "cloudflare", "name": "测试", "enabled": false}
	request("POST", "", body, 400)
	body["api_token"] = "bad-token"
	request("POST", "", body, 400)
	body["api_token"] = token
	var created DNSProviderResponse
	if err := json.Unmarshal(request("POST", "", body, 201), &created); err != nil {
		t.Fatal(err)
	}
	key := model.CloudflareTokenEnv(created.ID)
	t.Cleanup(func() { os.Unsetenv(key) })
	if created.Enabled || created.ProviderType != model.Cloudflare || created.AccessKeyIDHint != "" || os.Getenv(key) != "" {
		t.Fatal("停用的 Cloudflare 账号初始状态错误")
	}
	var saved model.DNSProvider
	if err := database.First(&saved, "id = ?", created.ID).Error; err != nil || strings.Contains(saved.EncryptedConfig, token) {
		t.Fatal("Token 未加密保存")
	}
	path := "/" + created.ID.String()
	body["enabled"], body["api_token"] = true, ""
	request("PUT", path, body, 200)
	if os.Getenv(key) != token {
		t.Fatal("留空未保留原 Token")
	}
	body["api_token"] = replacement
	request("PUT", path, body, 200)
	request("GET", "", nil, 200)
	if os.Getenv(key) != replacement {
		t.Fatal("未更新 Token")
	}
	body["enabled"] = false
	request("PUT", path, body, 200)
	if _, ok := os.LookupEnv(key); ok {
		t.Fatal("停用后未清理 Token")
	}
	body["enabled"] = true
	request("PUT", path, body, 200)
	request("DELETE", path, nil, 204)
	if _, ok := os.LookupEnv(key); ok {
		t.Fatal("删除后未清理 Token")
	}
}

func TestCloudflareInActiveConfig(t *testing.T) {
	provider := model.DNSProvider{ProviderType: model.Cloudflare}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"api_token":"{env.` + model.CloudflareTokenEnv(provider.Id) + `}"}`))
	}))
	defer server.Close()
	t.Setenv("CADDY_ADMIN_API", server.URL)
	previous := service.ManagedCaddy()
	defer service.SetManagedCaddy(previous)
	service.SetManagedCaddy(service.NewCaddyManager())
	if err := checkActiveProvider(t.Context(), provider); err == nil {
		t.Fatal("不能移除正在使用的 Cloudflare 凭据")
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/model/systemsetting"
	"go-fiber-starter/internal/model/user"
	"go-fiber-starter/internal/service"
	"go-fiber-starter/pkg/config"
	"go-fiber-starter/pkg/db"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestTransportRoundTrip(t *testing.T) {
	previous, settings := db.DB, config.Current
	defer func() { db.DB = previous; config.Current = settings }()
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.AutoMigrate(&systemsetting.Setting{}); err != nil {
		t.Fatal(err)
	}
	db.DB = database
	config.Current.Jwt.Secret = "test-only"
	config.Current.Jwt.Expiration = 60
	token, err := service.GenerateJWT(&user.User{})
	if err != nil {
		t.Fatal(err)
	}
	app := newApp()
	const path = "/api/caddy/transport"
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
	if err != nil || resp.StatusCode != 401 {
		t.Fatal("未认证访问未被拦截", err)
	}
	resp.Body.Close()
	rule := caddygen.TransportRule{ID: "test", Protocol: "tcp", Listen: ":8443", Name: "测试", Sources: []string{"home.example.com"}, Refresh: 60,
		Domains: []string{}, Targets: []string{"backend.example.com:1234"}, Forward: caddygen.ForwardOptions{Accounts: []caddygen.ForwardAccount{}, Ports: []int{}, ACL: []string{}}}
	draft := service.TransportDraft{Rules: []caddygen.TransportRule{rule}}
	for i := 0; i < 2; i++ {
		payload, err := json.Marshal(draft)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := app.Test(request)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != 200 {
			t.Fatalf("保存失败 %d %s", response.StatusCode, raw)
		}
		var output struct {
			Draft service.TransportDraft `json:"draft"`
		}
		if err := json.Unmarshal(raw, &output); err != nil || len(output.Draft.Rules) != 1 || output.Draft.Revision == "" {
			t.Fatal("草稿响应不完整", err)
		}
		draft = output.Draft
		draft.Rules[0].Enabled = true
	}
}

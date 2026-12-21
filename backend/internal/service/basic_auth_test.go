package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"go-fiber-starter/internal/model/basicauth"
	"go-fiber-starter/internal/model/proxysite"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestBasicAuthRejectsMissingAccountsAndPreservesLegacyUsers(t *testing.T) {
	site := proxysite.ProxySite{BasicAuthEnabled: true, BasicAuthCredentialIDs: "[]", BasicAuthUsers: "{}"}
	if err := ResolveBasicAuthCredentials(t.Context(), nil, []proxysite.ProxySite{site}); err == nil {
		t.Fatal("空账号应阻止发布")
	}
	site.BasicAuthUsers = `{"legacy":"test-hash"}`
	if err := ResolveBasicAuthCredentials(t.Context(), nil, []proxysite.ProxySite{site}); err != nil {
		t.Fatalf("旧版内联账号应继续可用: %v", err)
	}
}

func TestResolveBasicAuthCredentials(t *testing.T) {
	database, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if err := database.AutoMigrate(&basicauth.Credential{}); err != nil {
		t.Fatalf("迁移测试数据库失败: %v", err)
	}
	credential := basicauth.Credential{Name: "运维", Username: "admin", PasswordHash: "$2a$10$hash"}
	if err := database.Create(&credential).Error; err != nil {
		t.Fatalf("创建密码条目失败: %v", err)
	}
	ids, _ := json.Marshal([]uuid.UUID{credential.Id})
	sites := []proxysite.ProxySite{{Name: "example.com", BasicAuthEnabled: true, BasicAuthCredentialIDs: string(ids)}}
	if err := ResolveBasicAuthCredentials(context.Background(), database, sites); err != nil {
		t.Fatalf("解析密码条目失败: %v", err)
	}
	if !strings.Contains(sites[0].BasicAuthUsers, credential.PasswordHash) {
		t.Fatal("站点未写入密码哈希")
	}
	duplicate := basicauth.Credential{Name: "另一个账号", Username: credential.Username, PasswordHash: "test-hash"}
	if err := database.Create(&duplicate).Error; err != nil {
		t.Fatal(err)
	}
	ids, _ = json.Marshal([]uuid.UUID{credential.Id, duplicate.Id})
	sites[0].BasicAuthCredentialIDs = string(ids)
	if err := ResolveBasicAuthCredentials(t.Context(), database, sites); err == nil {
		t.Fatal("同一站点不应接受重复用户名")
	}
}

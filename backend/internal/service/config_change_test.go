package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"go-fiber-starter/internal/model/basicauth"
	"go-fiber-starter/internal/model/certificate"
	"go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/internal/model/proxysite"
)

func TestConfigStatusTracksDependenciesAndActiveVersion(t *testing.T) {
	ctx := context.Background()
	database := configServiceTestDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(database.AutoMigrate(&certificate.CertificateProfile{}, &dnsprovider.DNSProvider{}, &basicauth.Credential{}))
	ali := dnsprovider.DNSProvider{ProviderType: "alidns", Enabled: true}
	cf := dnsprovider.DNSProvider{ProviderType: "cloudflare", Enabled: true}
	check(database.Create(&ali).Error)
	check(database.Create(&cf).Error)
	profile := certificate.CertificateProfile{CertificateType: "wildcard", Subjects: `["*.example.com"]`, ChallengeType: "dns", DNSProviderID: &ali.Id, Enabled: true}
	check(database.Create(&profile).Error)
	account := basicauth.Credential{Username: "example", PasswordHash: "test-hash"}
	check(database.Create(&account).Error)
	ids, err := json.Marshal([]string{account.Id.String()})
	check(err)
	createEnabledTestSite(t, database)
	var site proxysite.ProxySite
	check(database.First(&site).Error)
	site.Domains = `["app.example.com"]`
	site.EnableHTTPS = true
	site.CertificateType = "wildcard"
	site.CertificateProfileID = &profile.Id
	site.ACMEChallengeType = "dns"
	site.BasicAuthEnabled = true
	site.BasicAuthCredentialIDs = string(ids)
	check(database.Save(&site).Error)

	admin := &fakeCaddyAdmin{}
	svc := NewConfigService(database, admin)
	manager := NewCaddyManager()
	manager.configPath = filepath.Join(t.TempDir(), "active.json")
	previous := ManagedCaddy()
	SetManagedCaddy(manager)
	defer SetManagedCaddy(previous)
	assertState := func(state string, dirty bool) ConfigChangeStatus {
		t.Helper()
		status, err := svc.ChangeStatus(ctx)
		check(err)
		if status.Dirty != dirty || status.State != state {
			t.Fatalf("应为 %s, dirty=%v，实际 %+v", state, dirty, status)
		}
		return status
	}
	first, err := svc.Publish(ctx, "首次发布")
	check(err)
	check(os.WriteFile(manager.configPath, admin.loaded, 0600))
	assertState("in_sync", false)
	check(database.Model(&account).Update("name", "修改备注").Error)
	assertState("in_sync", false)
	check(database.Model(&account).Update("password_hash", "changed-hash").Error)
	assertState("unpublished_changes", true)
	check(database.Model(&account).Update("password_hash", "test-hash").Error)
	assertState("in_sync", false)
	check(database.Model(&profile).Update("dns_provider_id", cf.Id).Error)
	assertState("unpublished_changes", true)
	latest, err := svc.Publish(ctx, "切换账号")
	check(err)
	assertState("runtime_drift", false)
	check(os.WriteFile(manager.configPath, admin.loaded, 0600))
	assertState("in_sync", false)
	check(database.Model(&profile).Update("subjects", `["*.example.com","*.other.example"]`).Error)
	assertState("unpublished_changes", true)
	check(database.Model(&profile).Update("subjects", `["*.example.com"]`).Error)
	admin.loaded = []byte(first.CaddyJSON)
	check(os.WriteFile(manager.configPath, admin.loaded, 0600))
	status := assertState("runtime_drift", false)
	if status.ActiveVersion != first.Version || status.LatestVersion != latest.Version || status.RuntimeInSync || !status.PersistentConfigInSync {
		t.Fatalf("旧版配置被误判为同步: %+v", status)
	}

	admin.loaded = []byte(latest.CaddyJSON)
	check(os.WriteFile(manager.configPath, admin.loaded, 0600))
	check(database.Delete(&account).Error)
	if status := assertState("unpublished_changes", true); status.ErrorMessage == "" {
		t.Fatal("密码本引用失效时应提供错误提示")
	}
	if _, err := svc.Publish(ctx, "失效引用"); err == nil || string(admin.loaded) != latest.CaddyJSON {
		t.Fatal("失效的密码本引用不应改变运行配置")
	}
}

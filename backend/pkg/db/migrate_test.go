package db

import (
	"testing"

	"go-fiber-starter/internal/model/basicauth"
	"go-fiber-starter/internal/model/configversion"
	"go-fiber-starter/internal/model/proxysite"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestUpgradeExistingSiteAndVersion(t *testing.T) {
	previous := DB
	defer func() { DB = previous }()
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	DB = database
	// 仅在内存库中重建新增两个字段之前的结构。
	if err := autoMigrate(); err != nil {
		t.Fatal(err)
	}
	if err := database.Create(&proxysite.ProxySite{Name: "old", Domains: "[]", Upstreams: "[]"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.Create(&configversion.ConfigVersion{Version: 1, Status: "published", CaddyJSON: "{}", BusinessConfig: "[]"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"ALTER TABLE proxy_sites DROP COLUMN proxy_options",
		"DROP INDEX idx_config_versions_config_digest",
		"ALTER TABLE config_versions DROP COLUMN config_digest",
	} {
		if err := database.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := autoMigrate(); err != nil {
		t.Fatal(err)
	}
	var site proxysite.ProxySite
	var version configversion.ConfigVersion
	if err := database.Take(&site).Error; err != nil || site.Name != "old" || site.ProxyOptions.Stream {
		t.Fatalf("旧站点读取失败: %v", err)
	}
	if err := database.Take(&version).Error; err != nil || version.CaddyJSON != "{}" || version.ConfigDigest != "" {
		t.Fatalf("旧历史版本读取失败: %v", err)
	}
}

func TestAutoMigrateCreatesBusinessTables(t *testing.T) {
	previousDB := DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	DB = database
	t.Cleanup(func() { DB = previousDB })

	if err := autoMigrate(); err != nil {
		t.Fatalf("执行数据库迁移失败: %v", err)
	}

	for _, table := range []string{"users", "proxy_sites", "config_versions", "credentials", "passkey_credentials", "settings"} {
		if !database.Migrator().HasTable(table) {
			t.Fatalf("缺少数据表 %s", table)
		}
	}
	for _, column := range []string{"enable_https", "force_https", "proxy_options"} {
		if !database.Migrator().HasColumn(&proxysite.ProxySite{}, column) {
			t.Fatalf("proxy_sites 缺少字段 %s", column)
		}
	}

	if !database.Migrator().HasColumn(&basicauth.Credential{}, "password_hash") {
		t.Fatal("credentials 缺少 password_hash 字段")
	}
}

package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/model/configversion"
	"go-fiber-starter/pkg/logger"

	"gorm.io/gorm"
)

func StartupCaddyConfig(ctx context.Context, database *gorm.DB, activePath string) ([]byte, error) {
	if payload, err := os.ReadFile(activePath); err == nil {
		if protected, protectErr := caddygen.EnsureManagementEntry(payload); protectErr == nil {
			return prepareStartupLists(ctx, database, protected)
		}
	}

	var latest configversion.ConfigVersion
	err := database.WithContext(ctx).
		Where("status IN ?", []string{ConfigStatusPublished, ConfigStatusRollback}).
		Order("version DESC").First(&latest).Error
	if err == nil {
		raw, err := openProxyConfig(latest.CaddyJSON)
		if err != nil {
			return nil, err
		}
		protected, protectErr := caddygen.EnsureManagementEntry(raw)
		if protectErr != nil {
			return nil, fmt.Errorf("恢复最近成功配置失败: %w", protectErr)
		}
		return prepareStartupLists(ctx, database, protected)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("读取最近成功配置失败: %w", err)
	}
	return caddygen.Generate(nil)
}

// 数据库中缺失历史清单时拒绝动态来源，仍允许网站和管理入口启动。
func prepareStartupLists(ctx context.Context, database *gorm.DB, raw []byte) ([]byte, error) {
	keys, err := activeAllowLists(raw)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if err := refreshResolvedLists(ctx, database, []string{key}, true, net.DefaultResolver.LookupNetIP); err != nil {
			if writeErr := writeFileAtomic(filepath.Join(allowListDirectory(), key), []byte("\n"), 0600); writeErr != nil {
				return nil, writeErr
			}
			ddnsMu.Lock()
			delete(ddnsStatuses, key)
			ddnsMu.Unlock()
			logger.Error("启动时无法恢复一条 DDNS 白名单，已暂停该清单访问")
		}
	}
	return raw, nil
}

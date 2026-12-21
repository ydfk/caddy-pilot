package proxysite

import (
	"context"

	model "go-fiber-starter/internal/model/proxysite"
	"go-fiber-starter/pkg/db"

	"gorm.io/gorm"
)

func createSites(ctx context.Context, sites ...*model.ProxySite) error {
	return db.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, site := range sites {
			// GORM 会用数据库默认值 true 覆盖显式传入的 false，在同一事务内恢复原值。
			gzip, ws := site.EnableGzip, site.EnableWS
			if err := tx.Create(site).Error; err != nil {
				return err
			}
			if site.EnableGzip == gzip && site.EnableWS == ws {
				continue
			}
			site.EnableGzip, site.EnableWS = gzip, ws
			if err := tx.Model(site).Select("enable_gzip", "enable_ws").UpdateColumns(site).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/model/configversion"
	"go-fiber-starter/internal/model/proxysite"

	"gorm.io/gorm"
)

const (
	ConfigStatusDraft     = "draft"
	ConfigStatusPublished = "published"
	ConfigStatusFailed    = "failed"
	ConfigStatusRollback  = "rollback"
)

type ConfigService struct {
	DB    *gorm.DB
	Caddy CaddyAdmin
}

type ConfigChangeStatus struct {
	Dirty                  bool
	State                  string
	LatestVersion          uint
	LatestVersionID        uint
	ActiveVersion          uint
	RuntimeInSync          bool
	PersistentConfigInSync bool
	ErrorMessage           string
}

func NewConfigService(database *gorm.DB, caddy CaddyAdmin) *ConfigService {
	return &ConfigService{DB: database, Caddy: caddy}
}

func (service *ConfigService) Preview(ctx context.Context) ([]byte, error) {
	sites, err := service.enabledSites(ctx)
	if err != nil {
		return nil, err
	}
	return service.generateResolvedConfig(ctx, sites)
}

func (service *ConfigService) PreviewCaddyfile(ctx context.Context) ([]byte, error) {
	sites, err := service.enabledSites(ctx)
	if err != nil {
		return nil, err
	}
	if err := service.resolveDependencies(ctx, sites); err != nil {
		return nil, err
	}
	payload, err := caddygen.GenerateCaddyfile(sites)
	if err != nil {
		return nil, err
	}
	if err := ValidateCaddyfile(ctx, payload); err != nil {
		return nil, err
	}
	raw, err := service.generateTransport(ctx, sites)
	if err != nil {
		return nil, err
	}
	return markTransportPreview(payload, raw), nil
}

func (service *ConfigService) ChangeStatus(ctx context.Context) (ConfigChangeStatus, error) {
	sites, err := service.enabledSites(ctx)
	if err != nil {
		return ConfigChangeStatus{}, err
	}
	current, err := encodeBusinessConfig(sites)
	if err != nil {
		return ConfigChangeStatus{}, fmt.Errorf("编码业务配置失败: %w", err)
	}

	var latest configversion.ConfigVersion
	result := service.DB.WithContext(ctx).Select("id, version, business_config, config_digest, CASE WHEN COALESCE(config_digest,'')='' THEN caddy_json ELSE '' END AS caddy_json").
		Where("status IN ?", []string{ConfigStatusPublished, ConfigStatusRollback}).
		Order("version DESC").Limit(1).Find(&latest)
	err = result.Error
	if err != nil {
		return ConfigChangeStatus{}, fmt.Errorf("读取最近发布配置失败: %w", err)
	}
	if result.RowsAffected == 0 {
		draft, err := readTransport(service.DB.WithContext(ctx))
		if err != nil {
			return ConfigChangeStatus{}, err
		}
		dirty := len(sites) > 0
		for _, rule := range draft.Rules {
			dirty = dirty || rule.Enabled
		}
		return ConfigChangeStatus{Dirty: dirty, State: "no_version"}, nil
	}
	latestDigest := latest.ConfigDigest
	if latestDigest == "" {
		latestDigest = configDigest([]byte(latest.CaddyJSON))
		if err := service.DB.WithContext(ctx).Model(&latest).UpdateColumn("config_digest", latestDigest).Error; err != nil {
			return ConfigChangeStatus{}, fmt.Errorf("补充当前版本摘要失败: %w", err)
		}
	}
	status := ConfigChangeStatus{
		Dirty:           !sameJSON(current, []byte(latest.BusinessConfig)),
		LatestVersion:   latest.Version,
		LatestVersionID: latest.ID,
	}
	// 站点快照只记录关联 ID，证书和密码本内容变化需比较实际生成结果。
	if !status.Dirty {
		candidate, err := service.generateResolvedConfig(ctx, sites)
		if err != nil {
			status.Dirty = true
			status.ErrorMessage = err.Error()
		} else {
			status.Dirty = configDigest(candidate) != latestDigest
		}
	}
	if service.Caddy == nil {
		status.State = "offline"
		status.ErrorMessage = "Caddy Admin API Client 未配置"
		return status, nil
	}
	runtimeConfig, runtimeErr := service.Caddy.GetConfig(ctx)
	if runtimeErr != nil {
		status.State = "offline"
		status.ErrorMessage = runtimeErr.Error()
		return status, nil
	}
	runtimeHash := normalizedJSONHash(runtimeConfig)
	if fmt.Sprintf("%x", runtimeHash) == latestDigest {
		status.ActiveVersion = latest.Version
	} else {
		status.ActiveVersion, err = service.matchHistoricalVersion(ctx, fmt.Sprintf("%x", runtimeHash), latest.Version)
		if err != nil {
			return ConfigChangeStatus{}, fmt.Errorf("查询运行版本失败: %w", err)
		}
	}
	status.RuntimeInSync = status.ActiveVersion == status.LatestVersion && status.ActiveVersion > 0
	status.PersistentConfigInSync = runtimeMatchesActiveConfig(runtimeHash)
	switch {
	case !status.RuntimeInSync || !status.PersistentConfigInSync:
		status.State = "runtime_drift"
	case status.Dirty:
		status.State = "unpublished_changes"
	default:
		status.State = "in_sync"
	}

	return status, nil
}

func (service *ConfigService) Publish(ctx context.Context, reason string) (configversion.ConfigVersion, error) {
	sites, err := service.enabledSites(ctx)
	if err != nil {
		return configversion.ConfigVersion{}, err
	}
	businessConfig, err := encodeBusinessConfig(sites)
	if err != nil {
		return configversion.ConfigVersion{}, fmt.Errorf("编码业务配置失败: %w", err)
	}
	if err := service.resolveDependencies(ctx, sites); err != nil {
		return configversion.ConfigVersion{}, err
	}
	caddyJSON, generateErr := service.generateTransport(ctx, sites)
	caddyfile, caddyfileErr := caddygen.GenerateCaddyfile(sites)
	caddyfile = markTransportPreview(caddyfile, caddyJSON)
	var validationErr error
	if generateErr == nil && caddyfileErr == nil && service.Caddy != nil {
		// 先校验候选配置，避免无效草稿触发不必要的凭据重载。
		validationErr = refreshAllowLists(ctx, service.DB, caddyJSON, true)
		if validationErr == nil {
			validationErr = service.Caddy.ValidateConfig(ctx, caddyJSON)
		}
		if validationErr == nil {
			if err := prepareDNSForConfig(service.Caddy, caddyJSON); err != nil {
				return configversion.ConfigVersion{}, err
			}
		}
	}
	version, err := service.createAttempt(ctx, defaultReason(reason, "手动发布"), businessConfig, caddyJSON, caddyfile)
	if err != nil {
		return version, err
	}
	if generateErr != nil {
		return service.failAttempt(ctx, version, generateErr)
	}
	if caddyfileErr != nil {
		return service.failAttempt(ctx, version, caddyfileErr)
	}
	if !caddygen.HasManagementEntry(caddyJSON) {
		return service.failAttempt(ctx, version, errors.New("生成配置缺少 CaddyPilot 管理入口"))
	}
	if service.Caddy == nil {
		return service.failAttempt(ctx, version, errors.New("Caddy Admin API Client 未配置"))
	}
	if validationErr != nil {
		return service.failAttempt(ctx, version, validationErr)
	}
	if err := service.Caddy.LoadConfig(ctx, caddyJSON); err != nil {
		return service.failAttempt(ctx, version, err)
	}
	return service.completeAttempt(ctx, version, ConfigStatusPublished)
}

func (service *ConfigService) Rollback(ctx context.Context, id uint) (configversion.ConfigVersion, error) {
	var target configversion.ConfigVersion
	if err := service.DB.WithContext(ctx).First(&target, id).Error; err != nil {
		return configversion.ConfigVersion{}, err
	}
	raw, err := openProxyConfig(target.CaddyJSON)
	if err != nil {
		return configversion.ConfigVersion{}, err
	}
	protectedJSON, protectErr := caddygen.EnsureManagementEntry(raw)
	if protectErr == nil {
		protectErr = refreshAllowLists(ctx, service.DB, protectedJSON, true)
	}
	if protectErr == nil && service.Caddy != nil && requiredTransport(raw) != (TransportModules{}) {
		protectErr = service.Caddy.ValidateConfig(ctx, protectedJSON)
	}
	if protectErr == nil {
		if err := prepareDNSForConfig(service.Caddy, protectedJSON); err != nil {
			return configversion.ConfigVersion{}, err
		}
	}
	version, err := service.createAttempt(
		ctx,
		fmt.Sprintf("回滚到版本 %d", target.Version),
		[]byte(target.BusinessConfig),
		protectedJSON,
		[]byte(target.Caddyfile),
	)
	if err != nil {
		return version, err
	}
	if protectErr != nil {
		return service.failAttempt(ctx, version, fmt.Errorf("历史配置校验失败: %w", protectErr))
	}
	if service.Caddy == nil {
		return service.failAttempt(ctx, version, errors.New("Caddy Admin API Client 未配置"))
	}
	if err := service.Caddy.LoadConfig(ctx, protectedJSON); err != nil {
		return service.failAttempt(ctx, version, err)
	}
	return service.completeAttempt(ctx, version, ConfigStatusRollback)
}

func ValidateCaddyJSON(payload []byte) error {
	if !json.Valid(payload) {
		return errors.New("Caddy JSON 格式无效")
	}
	if !caddygen.HasManagementEntry(payload) {
		return errors.New("Caddy JSON 缺少 CaddyPilot 管理入口")
	}
	return nil
}

func (service *ConfigService) enabledSites(ctx context.Context) ([]proxysite.ProxySite, error) {
	var sites []proxysite.ProxySite
	if err := service.DB.WithContext(ctx).Where("enabled = ?", true).Order("created_at ASC").Find(&sites).Error; err != nil {
		return nil, fmt.Errorf("读取启用站点失败: %w", err)
	}
	return sites, nil
}

func (service *ConfigService) createAttempt(ctx context.Context, reason string, businessConfig, caddyJSON, caddyfile []byte) (configversion.ConfigVersion, error) {
	versionNumber, err := service.nextVersion(ctx)
	if err != nil {
		return configversion.ConfigVersion{}, err
	}
	version := configversion.ConfigVersion{
		Version:        versionNumber,
		Reason:         reason,
		BusinessConfig: string(businessConfig),
		CaddyJSON:      string(caddyJSON),
		ConfigDigest:   configDigest(caddyJSON),
		Caddyfile:      string(caddyfile),
		Status:         ConfigStatusDraft,
	}
	if requiredTransport(caddyJSON).Forward {
		version.CaddyJSON, err = sealProxyConfig(caddyJSON)
		if err != nil {
			return version, err
		}
	}
	if err := service.DB.WithContext(ctx).Create(&version).Error; err != nil {
		return version, fmt.Errorf("保存配置版本失败: %w", err)
	}
	return version, nil
}

func (service *ConfigService) generateResolvedConfig(ctx context.Context, sites []proxysite.ProxySite) ([]byte, error) {
	if err := service.resolveDependencies(ctx, sites); err != nil {
		return nil, err
	}
	return service.generateTransport(ctx, sites)
}

func (service *ConfigService) resolveDependencies(ctx context.Context, sites []proxysite.ProxySite) error {
	if err := ResolveBasicAuthCredentials(ctx, service.DB, sites); err != nil {
		return err
	}
	return ResolveCertificateProfiles(ctx, service.DB, sites)
}

func (service *ConfigService) nextVersion(ctx context.Context) (uint, error) {
	var latest uint
	if err := service.DB.WithContext(ctx).Model(&configversion.ConfigVersion{}).Select("COALESCE(MAX(version), 0)").Scan(&latest).Error; err != nil {
		return 0, fmt.Errorf("生成配置版本号失败: %w", err)
	}
	return latest + 1, nil
}

func (service *ConfigService) failAttempt(ctx context.Context, version configversion.ConfigVersion, cause error) (configversion.ConfigVersion, error) {
	version.Status = ConfigStatusFailed
	version.ErrorMessage = cause.Error()
	if err := service.DB.WithContext(ctx).Model(&version).Updates(map[string]any{
		"status": version.Status, "error_message": version.ErrorMessage,
	}).Error; err != nil {
		return version, fmt.Errorf("%v；保存失败记录时出错: %w", cause, err)
	}
	return version, cause
}

func (service *ConfigService) completeAttempt(ctx context.Context, version configversion.ConfigVersion, status string) (configversion.ConfigVersion, error) {
	now := time.Now()
	version.Status = status
	version.PublishedAt = &now
	version.ErrorMessage = ""
	if err := service.DB.WithContext(ctx).Model(&version).Updates(map[string]any{
		"status": status, "published_at": now, "error_message": "",
	}).Error; err != nil {
		return version, fmt.Errorf("更新配置版本状态失败: %w", err)
	}
	return version, nil
}

func defaultReason(value, fallback string) string {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		return trimmed
	}
	return fallback
}

func encodeBusinessConfig(sites []proxysite.ProxySite) ([]byte, error) {
	normalized := append([]proxysite.ProxySite(nil), sites...)
	for index := range normalized {
		site := &normalized[index]
		site.CreatedAt = time.Time{}
		site.UpdatedAt = time.Time{}
		if site.SiteType == "" {
			site.SiteType = "proxy"
		}
		if site.ConfigMode == "" {
			site.ConfigMode = "visual"
		}
		if site.APIPath == "" {
			site.APIPath = "/api/*"
		}
		if site.UpstreamType == "" {
			site.UpstreamType = "http"
		}
		if site.CertificateType == "" {
			site.CertificateType = "single"
		}
		if site.ACMEChallengeType == "" {
			site.ACMEChallengeType = "http"
		}
	}
	return json.Marshal(normalized)
}

func normalizeStoredBusinessConfig(payload []byte) []byte {
	var sites []proxysite.ProxySite
	if json.Unmarshal(payload, &sites) != nil {
		return payload
	}
	normalized, err := encodeBusinessConfig(sites)
	if err != nil {
		return payload
	}
	return normalized
}

func sameJSON(left, right []byte) bool {
	left = normalizeStoredBusinessConfig(left)
	right = normalizeStoredBusinessConfig(right)
	var leftValue, rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return bytes.Equal(bytes.TrimSpace(left), bytes.TrimSpace(right))
	}
	leftNormalized, _ := json.Marshal(leftValue)
	rightNormalized, _ := json.Marshal(rightValue)
	return bytes.Equal(leftNormalized, rightNormalized)
}

func configDigest(payload []byte) string { return fmt.Sprintf("%x", normalizedJSONHash(payload)) }

// 正常同步时不查历史。出现偏差时按摘要匹配，旧记录分批补齐摘要。
func (service *ConfigService) matchHistoricalVersion(ctx context.Context, digest string, before uint) (uint, error) {
	db := service.DB.WithContext(ctx)
	for {
		var versions []configversion.ConfigVersion
		if err := db.Select("id, version, config_digest, CASE WHEN COALESCE(config_digest,'')='' THEN caddy_json ELSE '' END AS caddy_json").
			Where("version < ? AND status IN ?", before, []string{ConfigStatusPublished, ConfigStatusRollback}).
			Where("config_digest=? OR config_digest IS NULL OR config_digest=''", digest).
			Order("version DESC").Limit(10).Find(&versions).Error; err != nil {
			return 0, err
		}
		if len(versions) == 0 {
			return 0, nil
		}
		for _, version := range versions {
			before = version.Version
			if version.ConfigDigest == "" {
				version.ConfigDigest = configDigest([]byte(version.CaddyJSON))
				if err := db.Model(&version).UpdateColumn("config_digest", version.ConfigDigest).Error; err != nil {
					return 0, err
				}
			}
			if version.ConfigDigest == digest {
				return version.Version, nil
			}
		}
	}
}

func normalizedJSONHash(payload []byte) [sha256.Size]byte {
	var value any
	if json.Unmarshal(payload, &value) == nil {
		payload, _ = json.Marshal(value)
	}
	return sha256.Sum256(bytes.TrimSpace(payload))
}

func runtimeMatchesActiveConfig(runtimeHash [sha256.Size]byte) bool {
	manager := ManagedCaddy()
	if manager == nil {
		return false
	}
	payload, err := os.ReadFile(manager.ActiveConfigPath())
	return err == nil && runtimeHash == normalizedJSONHash(payload)
}

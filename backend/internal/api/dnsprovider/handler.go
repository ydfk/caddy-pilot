package dnsprovider

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"go-fiber-starter/internal/model/certificate"
	model "go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/internal/model/proxysite"
	"go-fiber-starter/internal/service"
	"go-fiber-starter/pkg/db"

	"github.com/danielgtaylor/huma/v2"
	"gorm.io/gorm"
)

func List(_ context.Context, _ *struct{}) (*DNSProviderListOutput, error) {
	var providers []model.DNSProvider
	if err := db.DB.Order("created_at DESC").Find(&providers).Error; err != nil {
		return nil, huma.Error500InternalServerError("查询 DNS Provider 失败")
	}
	output := &DNSProviderListOutput{Body: make([]DNSProviderResponse, 0, len(providers))}
	for _, provider := range providers {
		config, err := service.DecryptDNSProviderConfig(provider.EncryptedConfig)
		if err != nil {
			return nil, huma.Error500InternalServerError("解密 DNS Provider 失败")
		}
		output.Body = append(output.Body, responseFromModel(provider, config.AccessKeyID, config.RegionID))
	}
	return output, nil
}

func Create(ctx context.Context, input *DNSProviderCreateInput) (*DNSProviderOutput, error) {
	var config service.DNSProviderConfig
	if err := input.Body.applyCredentials(&config, input.Body.ProviderType); err != nil {
		return nil, err
	}
	encrypted, err := service.EncryptDNSProviderConfig(config)
	if err != nil {
		return nil, huma.Error500InternalServerError("加密 DNS Provider 失败")
	}
	provider := model.DNSProvider{
		Name: strings.TrimSpace(input.Body.Name), ProviderType: input.Body.ProviderType,
		EncryptedConfig: encrypted, Enabled: input.Body.Enabled,
	}
	if err := db.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&provider).Error; err != nil {
			return err
		}
		// GORM 创建时会将 false 替换为模型默认值 true。
		if !input.Body.Enabled {
			return tx.Model(&provider).Update("enabled", false).Error
		}
		return nil
	}); err != nil {
		return nil, huma.Error500InternalServerError("创建 DNS Provider 失败", err)
	}
	if err := service.LoadDNSProviderEnvironment(ctx, db.DB); err != nil {
		return nil, huma.Error500InternalServerError(err.Error())
	}
	return &DNSProviderOutput{Body: responseFromModel(provider, config.AccessKeyID, config.RegionID)}, nil
}

func Update(ctx context.Context, input *DNSProviderUpdateInput) (*DNSProviderOutput, error) {
	provider, err := find(input.ID)
	if err != nil {
		return nil, err
	}
	config, err := service.DecryptDNSProviderConfig(provider.EncryptedConfig)
	if err != nil {
		return nil, huma.Error500InternalServerError("解密 DNS Provider 失败")
	}
	oldConfig, wasEnabled := config, provider.Enabled
	if input.Body.ProviderType != "" && input.Body.ProviderType != provider.ProviderType {
		return nil, huma.Error400BadRequest("不能更改已有账号的 DNS 服务商")
	}
	if err := input.Body.applyCredentials(&config, provider.ProviderType); err != nil {
		return nil, err
	}
	if provider.Enabled && !input.Body.Enabled {
		if err := checkActiveProvider(ctx, provider); err != nil {
			return nil, err
		}
	}
	provider.Name = strings.TrimSpace(input.Body.Name)
	provider.Enabled = input.Body.Enabled
	if config == oldConfig && wasEnabled == provider.Enabled {
		if err := db.DB.WithContext(ctx).Model(&provider).Update("name", provider.Name).Error; err != nil {
			return nil, huma.Error500InternalServerError("更新 DNS Provider 名称失败")
		}
		return &DNSProviderOutput{Body: responseFromModel(provider, config.AccessKeyID, config.RegionID)}, nil
	}
	provider.EncryptedConfig, err = service.EncryptDNSProviderConfig(config)
	if err != nil {
		return nil, huma.Error500InternalServerError("加密 DNS Provider 失败")
	}
	if err := db.DB.Save(&provider).Error; err != nil {
		return nil, huma.Error500InternalServerError("更新 DNS Provider 失败", err)
	}
	if err := service.ApplyDNSProviderRuntime(ctx, db.DB, provider); err != nil {
		return nil, huma.Error500InternalServerError(err.Error())
	}
	response := responseFromModel(provider, config.AccessKeyID, config.RegionID)
	response.RuntimePending = service.DNSRuntime().Pending
	return &DNSProviderOutput{Body: response}, nil
}

func Delete(ctx context.Context, input *DNSProviderIDInput) (*struct{}, error) {
	provider, err := find(input.ID)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := db.DB.Model(&certificate.CertificateProfile{}).Where("dns_provider_id = ?", provider.Id).Count(&count).Error; err != nil {
		return nil, huma.Error500InternalServerError("检查 DNS Provider 引用失败")
	}
	if count == 0 {
		if err := db.DB.Model(&proxysite.ProxySite{}).Where("dns_provider_id = ?", provider.Id).Count(&count).Error; err != nil {
			return nil, huma.Error500InternalServerError("检查 DNS Provider 引用失败")
		}
	}
	if count > 0 {
		return nil, huma.Error400BadRequest("DNS Provider 仍被证书或代理站点引用，无法删除")
	}
	if err := checkActiveProvider(ctx, provider); err != nil {
		return nil, err
	}
	if err := db.DB.Delete(&provider).Error; err != nil {
		return nil, huma.Error500InternalServerError("删除 DNS Provider 失败", err)
	}
	if err := service.LoadDNSProviderEnvironment(ctx, db.DB); err != nil {
		return nil, huma.Error500InternalServerError(err.Error())
	}
	return nil, nil
}

// 草稿可能已解绑，但运行中的配置仍在使用该账号。
func checkActiveProvider(ctx context.Context, provider model.DNSProvider) error {
	manager := service.ManagedCaddy()
	if manager == nil {
		return nil
	}
	active, err := manager.GetConfig(ctx)
	if err != nil {
		return huma.Error500InternalServerError("检查 Caddy 当前 DNS Provider 引用失败")
	}
	if service.ReferencesDNSProvider(active, provider) {
		return huma.Error400BadRequest("Caddy 仍在使用此 DNS 账号，请先解除引用并发布配置")
	}
	return nil
}

func find(id string) (model.DNSProvider, error) {
	var provider model.DNSProvider
	if err := db.DB.First(&provider, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return provider, huma.Error404NotFound("DNS Provider 不存在")
		}
		return provider, huma.Error500InternalServerError("查询 DNS Provider 失败")
	}
	return provider, nil
}

// 与 caddy-dns/cloudflare v0.2.4 保持一致，避免插件在格式错误时将 Token 写入报错。
var cloudflareTokenPattern = regexp.MustCompile(`^([A-Za-z0-9_-]{35,50}|cf(ut|at)_[A-Za-z0-9_-]{32,256})$`)

func (fields DNSProviderFields) applyCredentials(config *service.DNSProviderConfig, providerType string) error {
	switch providerType {
	case model.Cloudflare:
		if fields.AccessKeyID != "" || fields.AccessKeySecret != "" || fields.RegionID != "" {
			return huma.Error400BadRequest("Cloudflare 仅使用 API Token")
		}
		if token := strings.TrimSpace(fields.APIToken); token != "" {
			config.APIToken = token
		}
		if !cloudflareTokenPattern.MatchString(config.APIToken) {
			return huma.Error400BadRequest("请填写有效的 Cloudflare API Token")
		}
	case model.AliDNS:
		if fields.APIToken != "" {
			return huma.Error400BadRequest("阿里云 DNS 不支持 API Token")
		}
		if keyID := strings.TrimSpace(fields.AccessKeyID); keyID != "" {
			config.AccessKeyID = keyID
		}
		if fields.AccessKeySecret != "" {
			config.AccessKeySecret = fields.AccessKeySecret
		}
		if config.AccessKeyID == "" || strings.TrimSpace(config.AccessKeySecret) == "" {
			return huma.Error400BadRequest("请填写阿里云 AccessKey ID 和 AccessKey Secret")
		}
		if fields.RegionID != "" || config.RegionID == "" {
			config.RegionID = defaultRegion(fields.RegionID)
		}
	default:
		return huma.Error400BadRequest("不支持的 DNS 服务商")
	}
	return nil
}

func defaultRegion(value string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return "cn-hangzhou"
}

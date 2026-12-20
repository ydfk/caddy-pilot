package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/pkg/logger"

	"gorm.io/gorm"
)

type DNSProviderConfig struct {
	APIToken        string `json:"api_token,omitempty"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	AccessKeySecret string `json:"access_key_secret,omitempty"`
	RegionID        string `json:"region_id,omitempty"`
}

func EncryptDNSProviderConfig(value DNSProviderConfig) (string, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	box, err := NewSecretBox()
	if err != nil {
		return "", err
	}
	return box.Encrypt(payload)
}

func DecryptDNSProviderConfig(value string) (DNSProviderConfig, error) {
	box, err := NewSecretBox()
	if err != nil {
		return DNSProviderConfig{}, err
	}
	payload, err := box.Decrypt(value)
	if err != nil {
		return DNSProviderConfig{}, err
	}
	var result DNSProviderConfig
	if err := json.Unmarshal(payload, &result); err != nil {
		return DNSProviderConfig{}, err
	}
	return result, nil
}

func LoadDNSProviderEnvironment(ctx context.Context, database *gorm.DB) error {
	var providers []dnsprovider.DNSProvider
	if err := database.WithContext(ctx).Unscoped().Find(&providers).Error; err != nil {
		return fmt.Errorf("读取 DNS Provider 失败: %w", err)
	}
	for _, provider := range providers {
		idName, secretName, regionName := dnsprovider.EnvNames(provider.Id)
		tokenName := dnsprovider.CloudflareTokenEnv(provider.Id)
		for _, name := range []string{idName, secretName, regionName, tokenName} {
			if err := os.Unsetenv(name); err != nil {
				return err
			}
		}
		if !provider.Enabled || provider.DeletedAt.Valid {
			continue
		}
		if !dnsprovider.Supported(provider.ProviderType) {
			continue
		}
		config, err := DecryptDNSProviderConfig(provider.EncryptedConfig)
		if err != nil {
			return fmt.Errorf("解密 DNS Provider %s 失败: %w", provider.Name, err)
		}
		if provider.ProviderType == dnsprovider.Cloudflare {
			if err := os.Setenv(tokenName, config.APIToken); err != nil {
				return err
			}
			continue
		}
		if err := os.Setenv(idName, config.AccessKeyID); err != nil {
			return err
		}
		if err := os.Setenv(secretName, config.AccessKeySecret); err != nil {
			return err
		}
		if err := os.Setenv(regionName, config.RegionID); err != nil {
			return err
		}
	}
	return nil
}

func ApplyDNSProviderRuntime(ctx context.Context, database *gorm.DB) error {
	if err := LoadDNSProviderEnvironment(ctx, database); err != nil {
		return err
	}
	manager := ManagedCaddy()
	if manager == nil {
		return nil
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		restartContext, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := manager.Restart(restartContext); err != nil {
			logger.Error("应用 DNS Provider 后重启 Caddy 失败: %v", err)
		}
	}()
	return nil
}

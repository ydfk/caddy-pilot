package dnsprovider

import (
	"go-fiber-starter/internal/model/base"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	AliDNS     = "alidns"
	Cloudflare = "cloudflare"
)

func Supported(providerType string) bool {
	return providerType == AliDNS || providerType == Cloudflare
}

func envPrefix(id uuid.UUID) string {
	return "CADDYPILOT_DNS_" + strings.ToUpper(strings.ReplaceAll(id.String(), "-", "_"))
}

func CloudflareTokenEnv(id uuid.UUID) string {
	return envPrefix(id) + "_API_TOKEN"
}

func EnvNames(id uuid.UUID) (string, string, string) {
	prefix := envPrefix(id)
	return prefix + "_ACCESS_KEY_ID", prefix + "_ACCESS_KEY_SECRET", prefix + "_REGION_ID"
}

type DNSProvider struct {
	base.BaseModel
	Name            string         `gorm:"size:128;not null" json:"name"`
	ProviderType    string         `gorm:"size:32;not null;index" json:"provider_type"`
	EncryptedConfig string         `gorm:"type:text;not null" json:"-"`
	Enabled         bool           `gorm:"not null;default:true;index" json:"enabled"`
	DeletedAt       gorm.DeletedAt `gorm:"index" json:"-"`
}

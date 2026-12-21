package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/model/certificate"
	"go-fiber-starter/internal/model/proxysite"
	"go-fiber-starter/internal/model/systemsetting"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const transportKey = "caddy.transport"
const MaskedProxyValue = "••••••••"

func markTransportPreview(file, raw []byte) []byte {
	if requiredTransport(raw) != (TransportModules{}) {
		return append([]byte("# 此处仅展示网站和管理入口。四层与正向代理请查看完整 JSON。\n"), file...)
	}
	return file
}

type TransportDraft struct {
	Revision string                   `json:"revision"`
	Rules    []caddygen.TransportRule `json:"rules" maxItems:"256"`
}

func readTransport(database *gorm.DB) (TransportDraft, error) {
	draft := TransportDraft{Rules: []caddygen.TransportRule{}}
	var setting systemsetting.Setting
	if err := database.Where(&systemsetting.Setting{Key: transportKey}).Limit(1).Find(&setting).Error; err != nil {
		return draft, err
	}
	if setting.Value == "" {
		return draft, nil
	}
	draft.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(setting.Value)))
	decoded, err := openProxyConfig(setting.Value)
	if err != nil {
		return draft, err
	}
	if err := json.Unmarshal(decoded, &draft.Rules); err != nil {
		return draft, fmt.Errorf("读取代理规则失败")
	}
	if draft.Rules == nil {
		draft.Rules = []caddygen.TransportRule{}
	}
	return draft, nil
}

func LoadTransport(database *gorm.DB) (TransportDraft, error) {
	draft, err := readTransport(database)
	if err != nil {
		return TransportDraft{}, err
	}
	for i := range draft.Rules {
		f := &draft.Rules[i].Forward
		for j := range f.Accounts {
			f.Accounts[j].Password = ""
		}
		if f.Upstream != "" {
			f.Upstream = MaskedProxyValue
		}
		if f.ProbeDomain != "" {
			f.ProbeDomain = MaskedProxyValue
		}
	}
	return draft, nil
}

func restoreForwardSecrets(rules, prior []caddygen.TransportRule) error {
	saved := map[string]caddygen.ForwardOptions{}
	for _, r := range prior {
		saved[r.ID] = r.Forward
	}
	for i := range rules {
		r := &rules[i]
		if r.Protocol != "forward" {
			r.Forward = caddygen.ForwardOptions{Accounts: []caddygen.ForwardAccount{}, Ports: []int{}, ACL: []string{}}
			continue
		}
		old := saved[r.ID]
		f := &r.Forward
		if f.Upstream == MaskedProxyValue {
			f.Upstream = old.Upstream
		}
		if f.ProbeDomain == MaskedProxyValue {
			f.ProbeDomain = old.ProbeDomain
		}
		for j := range f.Accounts {
			a := &f.Accounts[j]
			if a.Password != "" {
				continue
			}
			for _, original := range old.Accounts {
				if original.Username == a.Username {
					a.Password = original.Password
					break
				}
			}
			if a.Password == "" {
				return fmt.Errorf("新账号或改名后请填写密码")
			}
		}
	}
	return nil
}

func SaveTransport(ctx context.Context, database *gorm.DB, draft TransportDraft) error {
	return database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := readTransport(tx)
		if err != nil {
			return err
		}
		if current.Revision != draft.Revision {
			return fmt.Errorf("代理草稿已变更，请刷新后再保存")
		}
		if err := restoreForwardSecrets(draft.Rules, current.Rules); err != nil {
			return err
		}
		if err := caddygen.ValidateTransport(draft.Rules); err != nil {
			return err
		}
		if err := resolveTransportTLS(ctx, tx, draft.Rules); err != nil {
			return err
		}
		for _, rule := range draft.Rules {
			if !rule.Dynamic() {
				continue
			}
			list := rule.AllowList()
			encoded, _ := json.Marshal(list)
			// 文件名绑定不可变的来源清单，编辑草稿不会改变正在运行或历史版本的规则。
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&systemsetting.Setting{Key: list.Key(), Value: string(encoded)}).Error; err != nil {
				return err
			}
		}
		raw, err := json.Marshal(draft.Rules)
		if err != nil {
			return err
		}
		value := string(raw)
		if slices.ContainsFunc(draft.Rules, func(r caddygen.TransportRule) bool { return r.Protocol == "forward" }) {
			value, err = sealProxyConfig(raw)
			if err != nil {
				return err
			}
		}
		record := systemsetting.Setting{Key: transportKey, Value: value}
		if current.Revision == "" {
			return tx.Create(&record).Error
		}
		return tx.Save(&record).Error
	})
}

func TransportCertificateSites(rules []caddygen.TransportRule) ([]proxysite.ProxySite, error) {
	sites := []proxysite.ProxySite{}
	for _, rule := range rules {
		if !rule.Terminate || slices.Contains([]string{"auto", "file", "reuse"}, rule.Certificate) {
			continue
		}
		id, err := uuid.Parse(rule.Certificate)
		if err != nil {
			return nil, fmt.Errorf("请选择 TLS 证书")
		}
		domains, _ := json.Marshal(rule.Domains)
		sites = append(sites, proxysite.ProxySite{Name: rule.Name, Enabled: rule.Enabled, EnableHTTPS: true, Domains: string(domains), CertificateProfileID: &id})
	}
	return sites, nil
}

func resolveTransportTLS(ctx context.Context, database *gorm.DB, rules []caddygen.TransportRule) error {
	for i := range rules {
		sites, err := TransportCertificateSites(rules[i : i+1])
		if err != nil {
			return err
		}
		if len(sites) == 0 || !rules[i].Enabled {
			continue
		}
		var profile certificate.CertificateProfile
		if err := database.WithContext(ctx).First(&profile, "id = ?", *sites[0].CertificateProfileID).Error; err != nil {
			return fmt.Errorf("代理引用的证书不存在")
		}
		sites[0].CertificateType = profile.CertificateType
		if err := ResolveCertificateProfiles(ctx, database, sites); err != nil {
			return err
		}
		rules[i].TLSProfile = sites[0]
	}
	return nil
}

func (service *ConfigService) generateTransport(ctx context.Context, sites []proxysite.ProxySite) ([]byte, error) {
	draft, err := readTransport(service.DB.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	if err := resolveTransportTLS(ctx, service.DB, draft.Rules); err != nil {
		return nil, err
	}
	return caddygen.GenerateWithTransport(sites, draft.Rules, allowListDirectory())
}

func sealProxyConfig(raw []byte) (string, error) {
	box, err := NewSecretBox()
	if err != nil {
		return "", err
	}
	return box.Encrypt(raw)
}

func openProxyConfig(value string) ([]byte, error) {
	if !strings.HasPrefix(value, encryptedValuePrefix) {
		return []byte(value), nil
	}
	box, err := NewSecretBox()
	if err != nil {
		return nil, err
	}
	raw, err := box.Decrypt(value)
	if err != nil {
		return nil, fmt.Errorf("无法解密代理配置，请检查加密密钥")
	}
	return raw, nil
}

// 正向代理需要可恢复的凭据。配置预览、当前配置和历史详情均不返回这些字段。
func PublicCaddyConfig(raw []byte) []byte {
	if !bytes.Contains(raw, []byte("forward_proxy")) {
		return raw
	}
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return []byte("null")
	}
	var mask func(any)
	mask = func(node any) {
		switch item := node.(type) {
		case map[string]any:
			if item["handler"] == "forward_proxy" {
				for _, key := range []string{"auth_credentials", "upstream", "probe_resistance"} {
					if value, ok := item[key]; ok && value != "" {
						item[key] = MaskedProxyValue
					}
				}
			}
			for _, child := range item {
				mask(child)
			}
		case []any:
			for _, child := range item {
				mask(child)
			}
		}
	}
	mask(root)
	encoded, _ := json.Marshal(root)
	return encoded
}

func PublicVersionConfig(value string) []byte {
	raw, err := openProxyConfig(value)
	if err != nil {
		return []byte("null")
	}
	return PublicCaddyConfig(raw)
}

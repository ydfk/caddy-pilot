package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go-fiber-starter/internal/model/certificate"
	"go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/internal/model/proxysite"

	"gorm.io/gorm"
)

func CheckCertificateDomains(profile certificate.CertificateProfile, domains []string) error {
	var subjects []string
	if err := json.Unmarshal([]byte(profile.Subjects), &subjects); err != nil {
		return fmt.Errorf("证书域名格式不正确")
	}
	for _, domain := range domains {
		host := normalizedSubject(domain)
		matched := false
		for _, subject := range subjects {
			name := normalizedSubject(subject)
			if host == name || (profile.CertificateType == "wildcard" && strings.HasPrefix(name, "*.") && strings.HasSuffix(host, name[1:]) && strings.Count(host, ".") == strings.Count(name, ".")) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("所选证书未覆盖域名 %s", domain)
		}
	}
	return nil
}

func ResolveCertificateProfiles(ctx context.Context, database *gorm.DB, sites []proxysite.ProxySite) error {
	for index := range sites {
		site := &sites[index]
		if !site.EnableHTTPS || site.CertificateType == "file" {
			continue
		}
		if site.CertificateProfileID != nil {
			var profile certificate.CertificateProfile
			if err := database.WithContext(ctx).Where("id = ? AND enabled = ?", *site.CertificateProfileID, true).First(&profile).Error; err != nil {
				return fmt.Errorf("站点 %s 引用的证书配置不存在或未启用", site.Name)
			}
			if profile.CertificateType != site.CertificateType {
				return fmt.Errorf("站点 %s 与证书类型不匹配", site.Name)
			}
			if site.Domains != "" {
				var domains []string
				if err := json.Unmarshal([]byte(site.Domains), &domains); err != nil {
					return err
				}
				if err := CheckCertificateDomains(profile, domains); err != nil {
					return err
				}
			}
			site.ACMEChallengeType = profile.ChallengeType
			if site.CertificateType == "wildcard" {
				site.ACMEChallengeType = "dns"
			}
			site.ResolvedCertificateSubjects = profile.Subjects
			site.DNSProviderID = profile.DNSProviderID
		}
		if site.ACMEChallengeType != "dns" {
			continue
		}
		if site.DNSProviderID == nil {
			return fmt.Errorf("站点 %s 的 DNS-01 未配置 DNS Provider", site.Name)
		}
		var provider dnsprovider.DNSProvider
		if err := database.WithContext(ctx).Where("id = ? AND enabled = ?", *site.DNSProviderID, true).First(&provider).Error; err != nil {
			return fmt.Errorf("站点 %s 引用的 DNS Provider 不存在或未启用", site.Name)
		}
		if !dnsprovider.Supported(provider.ProviderType) {
			return fmt.Errorf("站点 %s 使用了暂不支持的 DNS Provider", site.Name)
		}
		site.DNSProvider = provider.ProviderType
	}
	return nil
}

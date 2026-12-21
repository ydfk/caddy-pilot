package certificate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	model "go-fiber-starter/internal/model/certificate"
	"go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/internal/model/proxysite"
	"go-fiber-starter/internal/service"
	"go-fiber-starter/pkg/db"

	"github.com/danielgtaylor/huma/v2"
	"gorm.io/gorm"
)

func List(ctx context.Context, _ *struct{}) (*CertificateProfileListOutput, error) {
	var profiles []model.CertificateProfile
	if err := db.DB.Order("created_at DESC").Find(&profiles).Error; err != nil {
		return nil, huma.Error500InternalServerError("查询证书配置失败")
	}
	responses, err := buildCertificateResponses(ctx, profiles)
	if err != nil {
		return nil, huma.Error500InternalServerError("读取证书运行状态失败", err)
	}
	return &CertificateProfileListOutput{Body: responses}, nil
}

func Create(ctx context.Context, input *CertificateProfileCreateInput) (*CertificateProfileOutput, error) {
	profile, _, err := profileFromPayload(input.Body)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if err := db.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&profile).Error; err != nil {
			return err
		}
		// 显式停用时覆盖 GORM 在创建阶段填入的默认值。
		if !input.Body.Enabled {
			return tx.Model(&profile).UpdateColumn("enabled", false).Error
		}
		return nil
	}); err != nil {
		return nil, huma.Error500InternalServerError("创建证书配置失败", err)
	}
	responses, err := buildCertificateResponses(ctx, []model.CertificateProfile{profile})
	if err != nil {
		return nil, huma.Error500InternalServerError("读取证书运行状态失败", err)
	}
	return &CertificateProfileOutput{Body: responses[0]}, nil
}

func Update(ctx context.Context, input *CertificateProfileUpdateInput) (*CertificateProfileOutput, error) {
	existing, err := find(input.ID)
	if err != nil {
		return nil, err
	}
	profile, _, payloadErr := profileFromPayload(input.Body)
	if payloadErr != nil {
		return nil, huma.Error400BadRequest(payloadErr.Error())
	}
	profile.Id, profile.CreatedAt = existing.Id, existing.CreatedAt
	if err := db.DB.Model(&existing).Select("*").Omit("id", "created_at", "deleted_at").Updates(&profile).Error; err != nil {
		return nil, huma.Error500InternalServerError("更新证书配置失败", err)
	}
	responses, err := buildCertificateResponses(ctx, []model.CertificateProfile{profile})
	if err != nil {
		return nil, huma.Error500InternalServerError("读取证书运行状态失败", err)
	}
	return &CertificateProfileOutput{Body: responses[0]}, nil
}

type certificateUsage struct {
	total   int
	active  int
	domains []string
}

func buildCertificateResponses(ctx context.Context, profiles []model.CertificateProfile) ([]CertificateProfileResponse, error) {
	issued, err := service.LoadIssuedCertificates()
	if err != nil {
		return nil, err
	}
	var sites []proxysite.ProxySite
	if err := db.DB.WithContext(ctx).Find(&sites).Error; err != nil {
		return nil, err
	}
	draft, err := service.LoadTransport(db.DB.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	transport, err := service.TransportCertificateSites(draft.Rules)
	if err != nil {
		return nil, err
	}
	sites = append(sites, transport...)
	usage := make(map[string]certificateUsage)
	for _, site := range sites {
		if site.CertificateProfileID == nil {
			continue
		}
		key := site.CertificateProfileID.String()
		value := usage[key]
		value.total++
		if site.Enabled && site.EnableHTTPS {
			value.active++
			var domains []string
			if json.Unmarshal([]byte(site.Domains), &domains) == nil {
				value.domains = append(value.domains, domains...)
			}
		}
		usage[key] = value
	}
	runtimeConfig, _ := service.ActiveCaddyAdmin().GetConfig(ctx)
	runtimeErrors := service.LoadRecentCertificateErrors()
	responses := make([]CertificateProfileResponse, 0, len(profiles))
	for _, profile := range profiles {
		subjects, decodeErr := decodeSubjects(profile.Subjects)
		if decodeErr != nil {
			return nil, decodeErr
		}
		counts := usage[profile.Id.String()]
		matched := service.MatchIssuedCertificates(subjects, issued)
		status := service.EvaluateCertificateIssuance(subjects, matched, counts.total, counts.active, runtimeConfig, runtimeErrors)
		if counts.active > 0 && (len(matched) == 0 || status.State == "partial" || status.State == "expired" || status.State == "expiring") {
			probes := certificateProbeDomains(subjects, counts.domains)
			if live := service.LoadLiveCertificates(ctx, probes); len(live) > 0 {
				matched = service.MatchIssuedCertificates(subjects, append(matched, live...))
				status = service.EvaluateCertificateIssuance(subjects, matched, counts.total, counts.active, runtimeConfig, runtimeErrors)
			}
		}
		responses = append(responses, responseFromModel(profile, subjects, matched, status, counts.total))
	}
	return responses, nil
}

func certificateProbeDomains(subjects, siteDomains []string) []string {
	probes := append([]string{}, siteDomains...)
	for _, subject := range subjects {
		if strings.HasPrefix(subject, "*.") {
			probes = append(probes, "caddypilot-probe."+strings.TrimPrefix(subject, "*."))
		}
	}
	return compactStrings(probes)
}

func Delete(_ context.Context, input *CertificateProfileIDInput) (*struct{}, error) {
	profile, err := find(input.ID)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := db.DB.Model(&proxysite.ProxySite{}).Where("certificate_profile_id = ?", profile.Id).Count(&count).Error; err != nil {
		return nil, huma.Error500InternalServerError("检查证书引用失败")
	}
	draft, err := service.LoadTransport(db.DB)
	if err != nil {
		return nil, huma.Error500InternalServerError("检查代理证书引用失败")
	}
	for _, rule := range draft.Rules {
		if rule.Terminate && rule.Certificate == profile.Id.String() {
			return nil, huma.Error400BadRequest("证书配置仍被四层或正向代理引用，无法删除")
		}
	}
	if count > 0 {
		return nil, huma.Error400BadRequest("证书配置仍被代理站点引用，无法删除")
	}
	if err := db.DB.Delete(&profile).Error; err != nil {
		return nil, huma.Error500InternalServerError("删除证书配置失败", err)
	}
	return nil, nil
}

func profileFromPayload(payload CertificateProfilePayload) (model.CertificateProfile, []string, error) {
	subjects := compactStrings(payload.Subjects)
	if len(subjects) == 0 {
		return model.CertificateProfile{}, nil, errors.New("证书域名不能为空")
	}
	if payload.CertificateType != "single" && payload.CertificateType != "wildcard" {
		return model.CertificateProfile{}, nil, errors.New("不支持的证书类型")
	}
	challengeType := payload.ChallengeType
	if payload.CertificateType == "wildcard" {
		challengeType = "dns"
		for _, subject := range subjects {
			if !strings.HasPrefix(subject, "*.") {
				return model.CertificateProfile{}, nil, errors.New("通配符证书域名必须以 *. 开头")
			}
		}
	}
	if challengeType != "http" && challengeType != "dns" {
		return model.CertificateProfile{}, nil, errors.New("不支持的验证方式")
	}
	if challengeType == "dns" {
		if payload.DNSProviderID == nil {
			return model.CertificateProfile{}, nil, errors.New("DNS-01 必须选择 DNS Provider")
		}
		var provider dnsprovider.DNSProvider
		if err := db.DB.Where("id = ? AND enabled = ?", *payload.DNSProviderID, true).First(&provider).Error; err != nil {
			return model.CertificateProfile{}, nil, errors.New("选择的 DNS Provider 不存在或未启用")
		}
		if !dnsprovider.Supported(provider.ProviderType) {
			return model.CertificateProfile{}, nil, errors.New("不支持的 DNS 服务商")
		}
	}
	encoded, _ := json.Marshal(subjects)
	return model.CertificateProfile{
		Name: strings.TrimSpace(payload.Name), CertificateType: payload.CertificateType,
		Subjects: string(encoded), ChallengeType: challengeType,
		DNSProviderID: payload.DNSProviderID, Enabled: payload.Enabled,
	}, subjects, nil
}

func find(id string) (model.CertificateProfile, error) {
	var profile model.CertificateProfile
	if err := db.DB.First(&profile, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return profile, huma.Error404NotFound("证书配置不存在")
		}
		return profile, huma.Error500InternalServerError("查询证书配置失败")
	}
	return profile, nil
}

func decodeSubjects(value string) ([]string, error) {
	var subjects []string
	err := json.Unmarshal([]byte(value), &subjects)
	return subjects, err
}

func compactStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			result = append(result, value)
		}
	}
	return result
}

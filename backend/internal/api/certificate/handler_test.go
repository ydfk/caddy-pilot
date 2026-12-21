package certificate

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	model "go-fiber-starter/internal/model/certificate"
	"go-fiber-starter/internal/model/proxysite"
	"go-fiber-starter/internal/model/systemsetting"
	"go-fiber-starter/pkg/db"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestCreateDisabledProfile(t *testing.T) {
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.AutoMigrate(&model.CertificateProfile{}, &proxysite.ProxySite{}, &systemsetting.Setting{}); err != nil {
		t.Fatal(err)
	}
	previous := db.DB
	db.DB = database
	defer func() { db.DB = previous }()
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	t.Setenv("CADDY_ADMIN_API", server.URL)
	t.Setenv("CADDY_DATA_DIR", t.TempDir())
	t.Setenv("CADDYPILOT_LOG_DIR", t.TempDir())
	result, err := Create(t.Context(), &CertificateProfileCreateInput{Body: CertificateProfilePayload{
		Name: "测试", CertificateType: "single", Subjects: []string{"example.com"}, ChallengeType: "http", Enabled: false,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var stored model.CertificateProfile
	if err := database.First(&stored, "id = ?", result.Body.ID).Error; err != nil {
		t.Fatal(err)
	}
	if result.Body.Enabled || stored.Enabled {
		t.Fatal("证书配置未保持停用")
	}
}

func TestCertificateProbeDomainsIncludesWildcardProbe(t *testing.T) {
	probes := certificateProbeDomains([]string{"*.example.com"}, []string{"app.example.com"})
	for _, expected := range []string{"app.example.com", "caddypilot-probe.example.com"} {
		if !slices.Contains(probes, expected) {
			t.Fatalf("证书探测域名缺少 %s: %+v", expected, probes)
		}
	}
}

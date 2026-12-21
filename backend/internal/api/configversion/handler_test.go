package configversion

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go-fiber-starter/internal/model/configversion"
	"go-fiber-starter/internal/service"
	"go-fiber-starter/pkg/db"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestRollbackPersistsActiveConfig(t *testing.T) {
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	previousDB := db.DB
	db.DB = database
	defer func() { db.DB = previousDB }()
	if err = database.AutoMigrate(&configversion.ConfigVersion{}); err != nil {
		t.Fatal(err)
	}
	first := configversion.ConfigVersion{Version: 1, Status: "published", CaddyJSON: `{"apps":{"http":{"servers":{"business-one":{}}}}}`, BusinessConfig: "[]"}
	if err = database.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := configversion.ConfigVersion{Version: 2, Status: "published", CaddyJSON: `{"apps":{"http":{"servers":{"business-two":{}}}}}`, BusinessConfig: "[]"}
	if err = database.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	active := second.CaddyJSON
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "POST" {
			payload, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			active = string(payload)
		}
		w.Write([]byte(active))
	}))
	defer server.Close()
	t.Setenv("CADDY_ADMIN_API", server.URL)
	t.Setenv("CADDYPILOT_RUNTIME_DIR", t.TempDir())
	manager := service.NewCaddyManager()
	previous := service.ManagedCaddy()
	service.SetManagedCaddy(manager)
	defer service.SetManagedCaddy(previous)
	if err = os.MkdirAll(filepath.Dir(manager.ActiveConfigPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(manager.ActiveConfigPath(), []byte(active), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := Rollback(t.Context(), &VersionIDInput{ID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	after, err := service.StartupCaddyConfig(t.Context(), database, manager.ActiveConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if result.Body.Status != "rollback" || !strings.Contains(active, "business-one") || !strings.Contains(string(after), "business-one") || strings.Contains(string(after), "business-two") {
		t.Fatal("回滚后运行配置与重启恢复配置应一致")
	}
}

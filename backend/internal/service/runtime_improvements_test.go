package service

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go-fiber-starter/internal/model/configversion"
	"go-fiber-starter/internal/model/dnsprovider"
)

func TestAccessStatsIncrementalRotation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CADDYPILOT_LOG_DIR", dir)
	path := filepath.Join(dir, "access.log")
	line := func(second int) string {
		return fmt.Sprintf("{\"ts\":%d,\"size\":20,\"request\":{\"host\":\"a.example.com\"}}\n", second)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	assert := func(since, requests int64) {
		t.Helper()
		stats, err := LoadAccessStats(time.Unix(since, 0), 5)
		check(err)
		if stats.RequestCount != requests || stats.Bytes != 20*requests {
			t.Fatalf("统计结果错误: %+v", stats)
		}
	}
	check(os.WriteFile(path, []byte(line(100)+line(102)[:8]), 0600))
	assert(90, 1)
	assert(90, 1)
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	check(err)
	_, err = file.WriteString(line(102)[8:] + line(102))
	check(err)
	check(file.Close())
	assert(90, 3)
	assert(101, 2)
	rotated := filepath.Join(dir, "access-2026-12-20.log.gz")
	file, err = os.Create(rotated)
	check(err)
	writer := gzip.NewWriter(file)
	_, err = writer.Write([]byte(line(100) + line(102) + line(102)))
	check(err)
	check(writer.Close())
	check(file.Close())
	check(os.WriteFile(path, []byte(line(104)), 0600))
	assert(101, 3)
	assert(90, 4)
	assert(103, 1)
}

func TestDNSRefreshOnlyForChangedActiveValues(t *testing.T) {
	provider := dnsprovider.DNSProvider{ProviderType: "cloudflare"}
	provider.Id = uuid.New()
	key := dnsprovider.CloudflareTokenEnv(provider.Id)
	active := []byte("{env." + key + "}")
	t.Setenv(key, "new")
	if !ReferencesDNSProvider(active, provider) || !dnsEnvironmentChanged(active, nil) || !dnsEnvironmentChanged(active, []string{key + "=old"}) {
		t.Fatal("未检测到待应用的凭据")
	}
	if dnsEnvironmentChanged([]byte("{}"), nil) || dnsEnvironmentChanged(active, []string{key + "=new"}) {
		t.Fatal("未引用或未改变的凭据不应重启")
	}
	id, _, _ := dnsprovider.EnvNames(provider.Id)
	if !ReferencesDNSProvider([]byte("{env."+id+"}"), provider) {
		t.Fatal("未识别阿里云引用")
	}
}

func TestProgressThrottlesSmallReads(t *testing.T) {
	var calls int
	reader := downloadProgressReader{reader: strings.NewReader("abcd"), report: func(int64, int64) { calls++ }}
	for i := 0; i < 4; i++ {
		if _, err := reader.Read(make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 || reader.downloaded != 4 {
		t.Fatal("下载进度未按时间合并")
	}
}

type invalidAdmin struct{ fakeCaddyAdmin }

func (*invalidAdmin) ValidateConfig(context.Context, []byte) error { return errors.New("校验拒绝") }
func TestValidationStopsPublishAndRecordsFailure(t *testing.T) {
	database := configServiceTestDB(t)
	admin := &invalidAdmin{}
	svc := NewConfigService(database, admin)
	result, err := svc.Publish(t.Context(), "验证")
	if err == nil || result.Status != ConfigStatusFailed || len(admin.loaded) > 0 {
		t.Fatal("校验失败时不能加载配置")
	}
}

func TestHistoricalDigestBackfill(t *testing.T) {
	database := configServiceTestDB(t)
	svc := NewConfigService(database, nil)
	for index := 1; index <= 12; index++ {
		version := configversion.ConfigVersion{Version: uint(index), CaddyJSON: fmt.Sprintf(`{"n":%d}`, index), Status: ConfigStatusPublished}
		if err := database.Create(&version).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		version, err := svc.matchHistoricalVersion(t.Context(), configDigest([]byte(`{"n":1}`)), 13)
		if err != nil || version != 1 {
			t.Fatalf("历史版本未匹配: %d %v", version, err)
		}
	}
	var total int64
	if err := database.Model(&configversion.ConfigVersion{}).Where("config_digest <> ''").Count(&total).Error; err != nil || total != 12 {
		t.Fatalf("摘要写回异常: %d %v", total, err)
	}
}

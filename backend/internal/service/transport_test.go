package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/model/systemsetting"
)

func TestTransportDraftPublishAndRollback(t *testing.T) {
	t.Setenv("CADDYPILOT_SECRET_KEY", "test-only")
	database := configServiceTestDB(t)
	ctx := t.Context()
	admin := &fakeCaddyAdmin{}
	svc := NewConfigService(database, admin)
	proxy := caddygen.TransportRule{ID: "test", Name: "测试", Enabled: true, Protocol: "forward", Listen: ":3128", Forward: caddygen.ForwardOptions{
		Accounts: []caddygen.ForwardAccount{{Username: "user", Password: "test-only"}},
		Upstream: "https://private.example:443", Probe: true, ProbeDomain: "hidden.example",
	}}
	draft := TransportDraft{Rules: []caddygen.TransportRule{proxy}}
	if err := SaveTransport(ctx, database, draft); err != nil {
		t.Fatal(err)
	}
	if len(admin.loaded) > 0 {
		t.Fatal("保存草稿改变了运行配置")
	}
	status, err := svc.ChangeStatus(ctx)
	if err != nil || !status.Dirty {
		t.Fatal("仅代理变更未被检测", err)
	}
	var record systemsetting.Setting
	if err := database.First(&record).Error; err != nil || !strings.HasPrefix(record.Value, encryptedValuePrefix) {
		t.Fatal("草稿未加密")
	}
	masked, err := LoadTransport(database)
	if err != nil {
		t.Fatal(err)
	}
	f := masked.Rules[0].Forward
	if f.Accounts[0].Password != "" || f.Upstream != MaskedProxyValue || f.ProbeDomain != MaskedProxyValue {
		t.Fatal("草稿未脱敏")
	}
	if err := SaveTransport(ctx, database, masked); err != nil {
		t.Fatal(err)
	}
	if err := SaveTransport(ctx, database, masked); err == nil {
		t.Fatal("未拦截过期草稿")
	}
	version, err := svc.Publish(ctx, "测试")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(version.CaddyJSON, encryptedValuePrefix) || !bytes.Contains(admin.loaded, []byte("auth_credentials")) {
		t.Fatal("配置未加密或未加载")
	}
	safe := PublicVersionConfig(version.CaddyJSON)
	if !json.Valid(safe) || !bytes.Contains(safe, []byte("forward_proxy")) || bytes.Contains(safe, []byte("private.example")) || bytes.Contains(safe, []byte("hidden.example")) || !bytes.Contains(safe, []byte(`"auth_credentials":"`+MaskedProxyValue+`"`)) {
		t.Fatal("版本展示异常")
	}
	status, err = svc.ChangeStatus(ctx)
	if err != nil || status.Dirty || !status.RuntimeInSync {
		t.Fatal("发布后状态异常", err)
	}
	before := admin.loaded
	restored, err := StartupCaddyConfig(ctx, database, filepath.Join(t.TempDir(), "missing.json"))
	if err != nil || configDigest(restored) != configDigest(before) {
		t.Fatal("无法从加密版本恢复", err)
	}
	masked, err = LoadTransport(database)
	if err != nil {
		t.Fatal(err)
	}
	masked.Rules = []caddygen.TransportRule{}
	if err := SaveTransport(ctx, database, masked); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(ctx, "删除"); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(admin.loaded, []byte("forward_proxy")) {
		t.Fatal("代理未移除")
	}
	if _, err := svc.Rollback(ctx, version.ID); err != nil || configDigest(admin.loaded) != configDigest(before) {
		t.Fatal("代理回滚失败", err)
	}
}

func TestDDNSAddressChangesAndFailure(t *testing.T) {
	list := caddygen.AllowList{Refresh: 60, Sources: []string{"192.0.2.0/24", "home.example"}}
	var addresses []netip.Addr
	lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if network != "ip" || host != "home.example." {
			t.Fatal("应查询完整域名的 A 和 AAAA 记录")
		}
		if addresses == nil {
			return nil, errors.New("解析错误")
		}
		return addresses, nil
	}
	addresses = []netip.Addr{netip.MustParseAddr("2606:4700:4700::1111"), netip.MustParseAddr("8.8.4.1"), netip.MustParseAddr("8.8.4.1")}
	first := resolveAllowList(t.Context(), list, lookup)
	if len(first.Addresses) != 3 {
		t.Fatal(first)
	}
	addresses = []netip.Addr{netip.MustParseAddr("8.8.4.2")}
	second := resolveAllowList(t.Context(), list, lookup)
	if !slices.Equal(second.Addresses, []string{"192.0.2.0/24", "8.8.4.2"}) {
		t.Fatal(second)
	}
	addresses = nil
	last := resolveAllowList(t.Context(), list, lookup)
	if len(last.Failed) != 1 || !slices.Equal(last.Addresses, []string{"192.0.2.0/24"}) {
		t.Fatal(last)
	}
}

func TestDDNSUsesOnlyPublishedSources(t *testing.T) {
	t.Setenv("CADDYPILOT_RUNTIME_DIR", t.TempDir())
	ctx := t.Context()
	database := configServiceTestDB(t)
	draft := TransportDraft{Rules: []caddygen.TransportRule{{
		ID: "home", Name: "家庭", Enabled: true, Listen: ":8443", Protocol: "tcp",
		Targets: []string{"app.example:9000"}, Sources: []string{"home.example"}, Refresh: 60,
	}}}
	if err := SaveTransport(ctx, database, draft); err != nil {
		t.Fatal(err)
	}
	original, err := NewConfigService(database, nil).Preview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := activeAllowLists(original)
	if err != nil || len(keys) != 1 {
		t.Fatal("未找到动态清单", err)
	}
	need := requiredTransport(original)
	if !need.DDNS || !need.Layer4 || need.Forward {
		t.Fatal("模块依赖检测错误")
	}
	edited, err := LoadTransport(database)
	if err != nil {
		t.Fatal(err)
	}
	edited.Rules[0].Sources = []string{"draft.example"}
	if err := SaveTransport(ctx, database, edited); err != nil {
		t.Fatal(err)
	}
	lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if host != "home.example." {
			return nil, errors.New("不应读取草稿域名")
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.9")}, nil
	}
	if err := refreshResolvedLists(ctx, database, keys, true, lookup); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(allowListDirectory(), keys[0])
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "8.8.8.9\n" {
		t.Fatal("活动名单受草稿干扰", err)
	}
	if err := database.Delete(&systemsetting.Setting{Key: keys[0]}).Error; err != nil {
		t.Fatal(err)
	}
	startup, err := prepareStartupLists(ctx, database, original)
	if err != nil || !caddygen.HasManagementEntry(startup) {
		t.Fatal("历史名单缺失导致管理服务不可用", err)
	}
	if raw, err := os.ReadFile(path); err != nil || len(bytes.TrimSpace(raw)) != 0 {
		t.Fatal("未清除失效来源", err)
	}
}

package service

import (
	"bytes"
	"context"
	"go-fiber-starter/internal/caddygen"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func registryDraft() caddygen.TransportRule {
	return caddygen.TransportRule{ID: "docker", Name: "仓库", Enabled: true, Listen: ":443", Protocol: "forward", Terminate: true, Certificate: "auto", Domains: []string{"drp.example.test"}, Sources: []string{"one.example.test", "two.example.test", "8.8.8.0/24"}, Refresh: 60, Forward: caddygen.ForwardOptions{Registry: true, Registries: []string{"Docker Hub", "GHCR"}}}
}

func TestRegistrySourcesAndModules(t *testing.T) {
	t.Setenv("CADDYPILOT_RUNTIME_DIR", t.TempDir())
	t.Setenv("CADDYPILOT_SECRET_KEY", "test-only")
	rule := registryDraft()
	db := configServiceTestDB(t)
	if err := SaveTransport(t.Context(), db, TransportDraft{Rules: []caddygen.TransportRule{rule}}); err != nil {
		t.Fatal(err)
	}
	raw, err := NewConfigService(db, nil).Preview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("one.example.test")) || !hasDynamicSources(raw) {
		t.Fatal("动态来源未隔离")
	}
	keys, err := activeAllowLists(raw)
	if err != nil || len(keys) != 1 {
		t.Fatal(err)
	}
	key := keys[0]
	if (TransportModules{}).check(raw) == nil || (TransportModules{Forward: true}).check(raw) == nil || (TransportModules{Forward: true, Expression: true}).check(raw) != nil {
		t.Fatal("共享端口依赖判定错误")
	}
	changed := false
	lookup := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		if host == "two.example.test." {
			return []netip.Addr{netip.MustParseAddr("2606:4700:4700::1111")}, nil
		}
		if changed {
			return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("169.254.169.254")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	refresh := func() {
		if err := refreshResolvedLists(t.Context(), db, keys, true, lookup); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if !AllowTransportPeer(key, "1.1.1.1") || AllowTransportPeer(key, "127.0.0.1") {
		t.Fatal("初始来源错误")
	}
	path := filepath.Join(allowListDirectory(), key)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	refresh()
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("IP 未变时替换了文件")
	}
	changed = true
	refresh()
	if AllowTransportPeer(key, "1.1.1.1") || !AllowTransportPeer(key, "2606:4700:4700::1111") || !AllowTransportPeer(key, "8.8.8.8") {
		t.Fatal("异常解析影响其他来源")
	}
	ddnsMu.Lock()
	status := ddnsStatuses[key]
	status.Expires = time.Now().Add(-time.Minute)
	ddnsStatuses[key] = status
	ddnsMu.Unlock()
	if len(status.Failed) != 1 || status.LastSuccess["one.example.test"].IsZero() {
		t.Fatal("未保留上次成功状态")
	}
	expireAllowLists()
	if AllowTransportPeer(key, "2606:4700:4700::1111") || !AllowTransportPeer(key, "8.8.8.8") {
		t.Fatal("过期检查失败")
	}
}

func TestProxyRuntimeSelectionAndUpload(t *testing.T) {
	binary := os.Getenv("CADDYPILOT_TRANSPORT_TEST_BINARY")
	if binary == "" {
		t.Skip("未指定本地测试内核")
	}
	t.Setenv("CADDYPILOT_RUNTIME_DIR", t.TempDir())
	t.Setenv("CADDY_BINARY", binary)
	installer := NewCaddyInstaller()
	current, err := installer.Ensure(t.Context())
	if err != nil || !current.Modules.complete() || samePath(current.BinaryPath, binary) {
		t.Fatal("未从托管路径检查内核", err)
	}
	rule := registryDraft()
	rule.Sources = []string{"8.8.8.8"}
	raw, err := caddygen.GenerateWithTransport(nil, []caddygen.TransportRule{rule}, "")
	if err != nil {
		t.Fatal(err)
	}
	installer.activeConfig = raw
	next, err := installer.InstallUpload(t.Context(), binary, installer.binaryName())
	if err != nil || !next.Modules.complete() || samePath(next.BinaryPath, current.BinaryPath) {
		t.Fatal("同版本上传覆盖了原内核", err)
	}
	if selected, ok := installer.selectedBinary(); !ok || !samePath(selected, current.BinaryPath) {
		t.Fatal("启动验证前切换了内核")
	}
	if err := installer.Select(filepath.Base(filepath.Dir(next.BinaryPath))); err != nil {
		t.Fatal(err)
	}
	restored, err := installer.Ensure(t.Context())
	if err != nil || !samePath(next.BinaryPath, restored.BinaryPath) {
		t.Fatal("重启后未采用选定文件", err)
	}
}

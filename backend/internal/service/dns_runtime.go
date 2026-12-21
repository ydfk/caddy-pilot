package service

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/model/dnsprovider"
	"go-fiber-starter/pkg/logger"
)

var ErrDNSApplying = errors.New("正在应用 DNS 凭据，请等待 Caddy 就绪后重试")
var dnsEnvironmentMu sync.RWMutex

type DNSRuntimeStatus struct {
	Pending bool   `json:"pending"`
	Error   string `json:"error,omitempty"`
}

func DNSRuntime() DNSRuntimeStatus {
	manager := ManagedCaddy()
	if manager == nil {
		return DNSRuntimeStatus{}
	}
	manager.dnsStatusMu.Lock()
	defer manager.dnsStatusMu.Unlock()
	return manager.dnsStatus
}

func ReferencesDNSProvider(payload []byte, provider dnsprovider.DNSProvider) bool {
	id, secret, region := dnsprovider.EnvNames(provider.Id)
	for _, name := range []string{id, secret, region, dnsprovider.CloudflareTokenEnv(provider.Id)} {
		if bytes.Contains(payload, []byte("{env."+name+"}")) {
			return true
		}
	}
	return false
}

func dnsEnvironment() []string {
	dnsEnvironmentMu.RLock()
	defer dnsEnvironmentMu.RUnlock()
	return os.Environ()
}

func dnsEnvironmentChanged(payload []byte, running []string) bool {
	previous := make(map[string]string)
	for _, pair := range running {
		if strings.HasPrefix(pair, "CADDYPILOT_DNS_") {
			name, value, _ := strings.Cut(pair, "=")
			previous[name] = value
		}
	}
	for _, pair := range dnsEnvironment() {
		if !strings.HasPrefix(pair, "CADDYPILOT_DNS_") {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		if previous[name] != value && bytes.Contains(payload, []byte("{env."+name+"}")) {
			return true
		}
	}
	return false
}

// 管理请求也经过 Caddy。先让响应返回，再合并短时间内的凭据修改。
func (manager *CaddyManager) prepareDNS(payload []byte) bool {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.command == nil || !dnsEnvironmentChanged(payload, manager.command.Env) {
		return false
	}
	manager.dnsStatusMu.Lock()
	defer manager.dnsStatusMu.Unlock()
	if !manager.dnsStatus.Pending {
		manager.dnsStatus = DNSRuntimeStatus{Pending: true}
		time.AfterFunc(500*time.Millisecond, manager.applyDNS)
	}
	return true
}

func (manager *CaddyManager) applyDNS() {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	// 状态轮询也经由受管进程，不能等待重启锁，否则优雅退出会被请求阻塞。
	var result DNSRuntimeStatus
	defer func() {
		manager.dnsStatusMu.Lock()
		manager.dnsStatus = result
		manager.dnsStatusMu.Unlock()
	}()
	if manager.command == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := manager.restartDNSLocked(ctx); err != nil {
		result.Error = err.Error()
		logger.Error("应用 DNS 凭据失败: %v", err)
	}
}

func (manager *CaddyManager) restartDNSLocked(ctx context.Context) error {
	active, err := manager.Admin.GetConfig(ctx)
	if err != nil {
		return errors.New("无法读取活动配置，DNS 凭据尚未应用")
	}
	protected, err := caddygen.EnsureManagementEntry(active)
	if err != nil {
		return errors.New("活动配置无效，DNS 凭据尚未应用")
	}
	if err := manager.validateConfigLocked(ctx, protected); err != nil {
		return errors.New("新凭据未通过 Caddy 校验，原进程仍在运行")
	}
	oldEnv := manager.command.Env
	runtime := manager.Runtime
	if err := manager.stopLocked(ctx); err == nil {
		if err := manager.startLocked(ctx, runtime, protected); err == nil {
			return nil
		}
	}
	restore, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	manager.closeCaddyLog()
	if err := manager.startWithEnvironmentLocked(restore, runtime, protected, oldEnv); err != nil {
		return errors.New("应用 DNS 凭据和恢复旧进程均失败，请检查托管服务")
	}
	return errors.New("新凭据已保存但未生效，已恢复原运行环境，请检查后重新发布")
}

func prepareDNSForConfig(admin CaddyAdmin, payload []byte) error {
	if manager, ok := admin.(*CaddyManager); ok && manager.prepareDNS(payload) {
		return ErrDNSApplying
	}
	return nil
}

package service

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type CaddyRuntimeInfo struct {
	BinaryPath string
	Version    string
	Modules    TransportModules
}

type TransportModules struct {
	Listener   bool `json:"listener"`
	Expression bool `json:"expression"`
	Layer4     bool `json:"layer4"`
	Forward    bool `json:"forward"`
	DDNS       bool `json:"ddns"`
}

func (modules TransportModules) complete() bool {
	return modules.Layer4 && modules.Forward && modules.DDNS && modules.Expression && modules.Listener
}
func CurrentTransportModules() TransportModules {
	if manager := ManagedCaddy(); manager != nil {
		manager.mu.Lock()
		defer manager.mu.Unlock()
		return manager.Runtime.Modules
	}
	return TransportModules{}
}

func CheckCaddyRuntime(ctx context.Context) (CaddyRuntimeInfo, error) {
	return NewCaddyInstaller().Ensure(ctx)
}

func inspectCaddyBinary(ctx context.Context, path string) (CaddyRuntimeInfo, error) {
	return inspectRuntime(ctx, path, true)
}
func inspectRuntime(ctx context.Context, path string, requireDNS bool) (CaddyRuntimeInfo, error) {
	checkContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(checkContext, path, "version").CombinedOutput()
	if err != nil {
		return CaddyRuntimeInfo{}, fmt.Errorf("执行 Caddy 版本检查失败: %w", err)
	}
	fields := strings.Fields(string(output))
	if len(fields) == 0 {
		return CaddyRuntimeInfo{}, fmt.Errorf("Caddy 版本输出为空")
	}
	modules, err := exec.CommandContext(checkContext, path, "list-modules").CombinedOutput()
	if err != nil {
		return CaddyRuntimeInfo{}, fmt.Errorf("检查 Caddy 模块失败: %w", err)
	}
	installed := strings.Fields(string(modules))
	for _, module := range []string{"dns.providers.alidns", "dns.providers.cloudflare"} {
		if requireDNS && !slices.Contains(installed, module) {
			return CaddyRuntimeInfo{}, fmt.Errorf("Caddy 缺少 DNS 模块 %s", module)
		}
	}
	return CaddyRuntimeInfo{BinaryPath: path, Version: normalizeVersion(fields[0]), Modules: TransportModules{
		Listener:   slices.Contains(installed, "caddy.listeners.layer4") && slices.Contains(installed, "layer4.handlers.close") && slices.Contains(installed, "layer4.matchers.not") && slices.Contains(installed, "tls.handshake_match.alpn"),
		Expression: slices.Contains(installed, "http.matchers.expression"),
		Layer4:     slices.Contains(installed, "layer4") && slices.Contains(installed, "layer4.handlers.proxy") && slices.Contains(installed, "layer4.handlers.tls") && slices.Contains(installed, "layer4.matchers.tls") && slices.Contains(installed, "layer4.matchers.remote_ip"),
		Forward:    slices.Contains(installed, "http.handlers.forward_proxy"),
		DDNS:       slices.Contains(installed, "layer4.matchers.remote_ip_list"),
	}}, nil
}

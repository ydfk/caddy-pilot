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
}

func CheckCaddyRuntime(ctx context.Context) (CaddyRuntimeInfo, error) {
	return NewCaddyInstaller().Ensure(ctx)
}

func inspectCaddyBinary(ctx context.Context, path string) (CaddyRuntimeInfo, error) {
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
		if !slices.Contains(installed, module) {
			return CaddyRuntimeInfo{}, fmt.Errorf("Caddy 缺少 DNS 模块 %s", module)
		}
	}
	return CaddyRuntimeInfo{BinaryPath: path, Version: normalizeVersion(fields[0])}, nil
}

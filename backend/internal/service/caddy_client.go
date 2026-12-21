package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const DefaultCaddyAdminAPI = "http://127.0.0.1:2019"

type CaddyAdmin interface {
	ValidateConfig(context.Context, []byte) error
	GetConfig(context.Context) ([]byte, error)
	LoadConfig(context.Context, []byte) error
	GetStatus(context.Context) error
}

type CaddyClient struct {
	AdminAPI   string
	HTTPClient *http.Client
}

// 托管时统一走管理器，使发布与回滚共用进程锁和活动配置持久化逻辑。
func ActiveCaddyAdmin() CaddyAdmin {
	if manager := ManagedCaddy(); manager != nil {
		return manager
	}
	return NewCaddyClient()
}

func (client *CaddyClient) ValidateConfig(ctx context.Context, payload []byte) error {
	if err := ValidateCaddyJSON(payload); err != nil {
		return err
	}
	return ValidateCaddyConfig(ctx, payload)
}

func (manager *CaddyManager) ValidateConfig(ctx context.Context, payload []byte) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.validateConfigLocked(ctx, payload)
}

// 调用方必须持有 manager.mu，确保校验期间核心和模块信息一致。
func (manager *CaddyManager) validateConfigLocked(ctx context.Context, payload []byte) error {
	if err := manager.Runtime.Modules.check(payload); err != nil {
		return err
	}
	if err := ValidateCaddyJSON(payload); err != nil {
		return err
	}
	return validateWithBinary(ctx, manager.Runtime.BinaryPath, payload)
}

func requiredTransport(payload []byte) TransportModules {
	var need TransportModules
	if !bytes.Contains(payload, []byte(`"layer4"`)) && !bytes.Contains(payload, []byte("forward_proxy")) {
		return need
	}
	var root struct {
		Apps struct {
			Layer4 json.RawMessage `json:"layer4"`
			HTTP   struct {
				Servers map[string]json.RawMessage `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	if json.Unmarshal(payload, &root) != nil {
		return need
	}
	need.Layer4 = len(root.Apps.Layer4) > 0
	need.DDNS = bytes.Contains(payload, []byte(`"remote_ip_list"`))
	for _, server := range root.Apps.HTTP.Servers {
		if bytes.Contains(server, []byte(`"layer4"`)) && bytes.Contains(server, []byte(`"listener_wrappers"`)) {
			need.Layer4 = true
			need.Listener = true
		}
		if bytes.Contains(server, []byte(`"forward_proxy"`)) {
			need.Forward = true
			need.Expression = need.Expression || bytes.Contains(server, []byte(`"expression"`))
		}
	}
	return need
}

func (modules TransportModules) check(payload []byte) error {
	need := requiredTransport(payload)
	if !modules.Layer4 && need.Layer4 {
		return fmt.Errorf("请先安装包含 caddy-l4 的 Caddy")
	}
	if need.Listener && !modules.Listener {
		return fmt.Errorf("共享 443 需要带 layer4 监听包装器、ALPN 和 close 的 Caddy")
	}
	if need.Expression && !modules.Expression {
		return fmt.Errorf("仓库代理需要 Caddy expression 匹配器")
	}
	if !modules.DDNS && need.DDNS {
		return fmt.Errorf("请先安装支持 remote_ip_list 的 caddy-l4")
	}
	if !modules.Forward && need.Forward {
		return fmt.Errorf("请先安装包含 forwardproxy 的 Caddy")
	}
	return nil
}

func NewCaddyClient() *CaddyClient {
	adminAPI := strings.TrimSpace(os.Getenv("CADDY_ADMIN_API"))
	if adminAPI == "" {
		adminAPI = DefaultCaddyAdminAPI
	}
	return &CaddyClient{
		AdminAPI:   strings.TrimRight(adminAPI, "/"),
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
	}
}

func (client *CaddyClient) GetConfig(ctx context.Context) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, client.AdminAPI+"/config/", nil)
	if err != nil {
		return nil, fmt.Errorf("创建 Caddy 配置请求失败: %w", err)
	}
	return client.do(request)
}

func (client *CaddyClient) LoadConfig(ctx context.Context, config []byte) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.AdminAPI+"/load", bytes.NewReader(config))
	if err != nil {
		return fmt.Errorf("创建 Caddy 发布请求失败: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if _, err := client.do(request); err != nil {
		return fmt.Errorf("发布 Caddy 配置失败: %w", err)
	}
	return nil
}

func (client *CaddyClient) GetStatus(ctx context.Context) error {
	if _, err := client.GetConfig(ctx); err != nil {
		return fmt.Errorf("Caddy Admin API 不可用: %w", err)
	}
	return nil
}

func (client *CaddyClient) do(request *http.Request) ([]byte, error) {
	response, err := client.HTTPClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("请求 Caddy Admin API 失败: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 Caddy Admin API 响应失败: %w", err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		message := strings.TrimSpace(string(body))
		if message == "" {
			message = response.Status
		}
		return nil, fmt.Errorf("Caddy Admin API 返回 %d: %s", response.StatusCode, message)
	}
	return body, nil
}

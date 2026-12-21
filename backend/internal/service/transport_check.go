package service

import (
	"context"
	"crypto/tls"
	"fmt"
	"go-fiber-starter/internal/caddygen"
	"gorm.io/gorm"
	"net"
	"slices"
	"strings"
	"time"
)

// 只允许探测已发布的本机监听，不接受用户在测试接口提交的主机、端口或 URL。
func TestTransportConnection(ctx context.Context, database *gorm.DB, id string) (string, error) {
	draft, err := readTransport(database.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("无法读取规则")
	}
	index := slices.IndexFunc(draft.Rules, func(r caddygen.TransportRule) bool { return r.ID == id && r.Enabled })
	if index < 0 {
		return "", fmt.Errorf("请先启用规则并发布")
	}
	status, err := NewConfigService(database, ActiveCaddyAdmin()).ChangeStatus(ctx)
	if err != nil || status.Dirty || !status.RuntimeInSync {
		return "", fmt.Errorf("请先发布草稿并确认运行配置同步")
	}
	r := draft.Rules[index]
	host, port, err := net.SplitHostPort(r.Listen)
	if err != nil {
		return "", fmt.Errorf("监听地址无效")
	}
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	} else if host == "::" {
		host = "::1"
	}
	addr := net.JoinHostPort(host, port)
	if r.Protocol == "udp" {
		// 无通用 UDP 握手，避免把任意测试字节发送给业务上游。
		return "UDP 规则与运行配置一致。请使用对应协议的客户端验证收发。", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("本机 TCP 连接失败，请检查监听状态")
	}
	defer conn.Close()
	if len(r.Domains) == 0 || (r.Protocol == "forward" && !r.Terminate) {
		return "本机 TCP 连接成功，未测试业务响应。", nil
	}
	name := r.Domains[0]
	if strings.HasPrefix(name, "*.") {
		return "TCP 已连接。请用匹配通配符的实际域名验证 TLS。", nil
	}
	secure := tls.Client(conn, &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12})
	if err := secure.HandshakeContext(ctx); err != nil {
		return "", fmt.Errorf("TLS 握手或证书校验失败，请检查证书、SNI 和本机来源限制")
	}
	return "本机 TLS 连接和证书校验通过。请从授权客户端验证实际流量。", nil
}

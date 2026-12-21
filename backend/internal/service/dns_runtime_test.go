package service

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestApplyDNSReleasesLockAfterValidationFailure(t *testing.T) {
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"apps":{"http":{"servers":{}}}}`))
	}))
	defer admin.Close()

	// 用不存在的核心触发校验失败，避免启动或停止真实进程。
	original := &exec.Cmd{}
	manager := &CaddyManager{
		Admin:     &CaddyClient{AdminAPI: admin.URL, HTTPClient: admin.Client()},
		Runtime:   CaddyRuntimeInfo{BinaryPath: filepath.Join(t.TempDir(), "missing-caddy")},
		command:   original,
		dnsStatus: DNSRuntimeStatus{Pending: true},
	}
	done := make(chan struct{})
	go func() {
		manager.applyDNS()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("应用 DNS 凭据超时，请检查校验是否重复获取进程锁")
	}
	if !manager.mu.TryLock() {
		t.Fatal("应用 DNS 凭据后未释放进程锁")
	}
	defer manager.mu.Unlock()
	if manager.command != original || manager.dnsStatus.Pending || manager.dnsStatus.Error != "新凭据未通过 Caddy 校验，原进程仍在运行" {
		t.Fatalf("校验失败后应保留原进程并结束等待，状态为 %+v", manager.dnsStatus)
	}
}

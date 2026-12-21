package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEvaluateCertificateIssuanceStates(t *testing.T) {
	subjects := []string{"*.example.com"}
	runtimeConfig := []byte(`{"subjects":["*.example.com"]}`)
	cases := []struct {
		name     string
		issued   []IssuedCertificate
		usage    int
		active   int
		config   []byte
		errors   []CertificateRuntimeError
		expected string
	}{
		{name: "未引用", expected: "unused"},
		{name: "等待启用", usage: 1, expected: "pending_publish"},
		{name: "等待发布", usage: 1, active: 1, expected: "pending_publish"},
		{name: "签发中", usage: 1, active: 1, config: runtimeConfig, expected: "issuing"},
		{name: "失败", usage: 1, active: 1, config: runtimeConfig, errors: []CertificateRuntimeError{{Payload: `{"domain":"example.com"}`, Message: "acme failed"}}, expected: "failed"},
		{name: "已签发", usage: 1, active: 1, config: runtimeConfig, issued: []IssuedCertificate{{Subjects: subjects, Status: "valid"}}, expected: "issued"},
		{name: "实际证书优先于配置探测", usage: 1, active: 1, issued: []IssuedCertificate{{Subjects: subjects, Status: "valid"}}, expected: "issued"},
		{name: "即将到期", usage: 1, active: 1, config: runtimeConfig, issued: []IssuedCertificate{{Subjects: subjects, Status: "expiring"}}, expected: "expiring"},
		{name: "已过期", usage: 1, active: 1, config: runtimeConfig, issued: []IssuedCertificate{{Subjects: subjects, Status: "expired"}}, expected: "expired"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			status := EvaluateCertificateIssuance(subjects, testCase.issued, testCase.usage, testCase.active, testCase.config, testCase.errors)
			if status.State != testCase.expected {
				t.Fatalf("状态不正确: %+v", status)
			}
		})
	}
}

func TestCertificateSubjectCoverage(t *testing.T) {
	subjects := []string{"a.example.com", "*.example.com"}
	valid := IssuedCertificate{Subjects: []string{"A.EXAMPLE.COM."}, Status: "valid"}
	old := IssuedCertificate{Subjects: subjects[:1], Status: "expired"}
	wildcard := IssuedCertificate{Subjects: subjects[1:], Status: "expiring"}
	expired := IssuedCertificate{Subjects: subjects[1:], Status: "expired"}
	multi := IssuedCertificate{Subjects: subjects, Status: "valid"}
	for _, scenario := range []struct {
		name  string
		certs []IssuedCertificate
		state string
		count int
	}{
		{"缺少通配符", []IssuedCertificate{valid}, "partial", 1},
		{"部分过期", []IssuedCertificate{valid, expired}, "partial", 2},
		{"续签后历史证书失效", []IssuedCertificate{old, valid, wildcard}, "expiring", 2},
		{"多域名证书去重", []IssuedCertificate{multi, old, expired}, "issued", 1},
		{"全部过期", []IssuedCertificate{old, expired}, "expired", 2},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			matched := MatchIssuedCertificates(subjects, scenario.certs)
			state := EvaluateCertificateIssuance(subjects, matched, 1, 1, nil, nil)
			if len(matched) != scenario.count || state.State != scenario.state {
				t.Fatalf("匹配 %d，状态 %+v", len(matched), state)
			}
			if state.State == "partial" && !strings.Contains(state.Message, subjects[1]) {
				t.Fatal("未提示缺少有效证书的域名")
			}
		})
	}
}

func TestLoadRecentCertificateErrorsIgnoresProxyRequestErrors(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("CADDYPILOT_LOG_DIR", directory)
	now := float64(time.Now().Unix())
	payload := fmt.Sprintf("{\"ts\":%f,\"level\":\"error\",\"logger\":\"http.log.error\",\"msg\":\"request error\",\"host\":\"app.example.com\"}\n", now) +
		fmt.Sprintf("{\"ts\":%f,\"level\":\"error\",\"logger\":\"tls.handshake\",\"msg\":\"remote error: tls: bad certificate\",\"host\":\"app.example.com\"}\n", now) +
		fmt.Sprintf("{\"ts\":%f,\"level\":\"error\",\"logger\":\"tls.obtain\",\"msg\":\"could not get certificate\",\"error\":\"ACME challenge failed for example.com\"}\n", now)
	if err := os.WriteFile(filepath.Join(directory, "caddy.log"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	errors := LoadRecentCertificateErrors()
	if len(errors) != 1 || errors[0].Message != "ACME challenge failed for example.com" {
		t.Fatalf("证书错误筛选不正确: %+v", errors)
	}
}

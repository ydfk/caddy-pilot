package caddygen

import (
	"bytes"
	"encoding/json"
	"testing"

	"go-fiber-starter/internal/model/proxysite"
)

func TestTransportPreservesWebServers(t *testing.T) {
	sites := []proxysite.ProxySite{testSite(true, []string{"127.0.0.1:3000"})}
	original, err := Generate(sites)
	if err != nil {
		t.Fatal(err)
	}
	layer := TransportRule{ID: "one", Name: "数据库", Listen: ":8443", Protocol: "tcp", Targets: []string{"db.example.com:5432"}, Domains: []string{"db.example.com"}, Terminate: true, Certificate: "auto"}
	disabled, err := GenerateWithTransport(sites, []TransportRule{layer}, "")
	if err != nil || !bytes.Equal(original, disabled) {
		t.Fatal("停用规则改变了网站配置", err)
	}
	layer.Enabled = true
	forward := TransportRule{ID: "two", Name: "出口", Listen: ":3128", Protocol: "forward", Sources: []string{"192.0.2.0/24"}, Enabled: true}
	next, err := GenerateWithTransport(sites, []TransportRule{layer, forward}, "")
	if err != nil {
		t.Fatal(err)
	}
	servers := func(raw []byte) map[string]json.RawMessage {
		var config struct {
			Apps struct {
				HTTP struct{ Servers map[string]json.RawMessage }
			}
		}
		if err := json.Unmarshal(raw, &config); err != nil {
			t.Fatal(err)
		}
		return config.Apps.HTTP.Servers
	}
	active := servers(next)
	for name, server := range servers(original) {
		if !bytes.Equal(active[name], server) {
			t.Fatalf("原服务 %s 被更改", name)
		}
	}
	if !HasManagementEntry(next) || !bytes.Contains(next, []byte("automate")) {
		t.Fatal("管理入口或自动签发缺失")
	}
}

func TestTransportRejectsConflicts(t *testing.T) {
	t.Setenv("CADDYPILOT_MANAGE_ADDR", ":18080")
	first := TransportRule{ID: "one", Name: "数据库", Listen: ":8443", Protocol: "tcp", Targets: []string{"db.example.com:5432"}, Domains: []string{"db.example.com"}, Enabled: true}
	other := first
	other.ID = "two"
	other.Domains = []string{"*.example.com"}
	if ValidateTransport([]TransportRule{first, other}) == nil {
		t.Fatal("未阻止重叠的 SNI")
	}
	other.Domains = []string{"other.example.com"}
	if err := ValidateTransport([]TransportRule{first, other}); err != nil {
		t.Fatal(err)
	}
	first.Domains = nil
	for _, port := range []string{":80", ":443", ":18080", ":2019", ":25610", "127.0.0.1:443"} {
		first.Listen = port
		if ValidateTransport([]TransportRule{first}) == nil {
			t.Fatalf("未拦截 %s", port)
		}
	}
	other.Protocol = "udp"
	if ValidateTransport([]TransportRule{other}) == nil {
		t.Fatal("UDP 不应支持 SNI")
	}
	other.Protocol = "forward"
	for _, sources := range [][]string{nil, {"0.0.0.0/0"}, {"::/0"}} {
		other.Sources = sources
		if ValidateTransport([]TransportRule{other}) == nil {
			t.Fatal("未阻止开放代理")
		}
	}
}

func TestForwardUDPIsOptIn(t *testing.T) {
	r := TransportRule{ID: "https", Name: "HTTPS", Enabled: true, Listen: ":8443", Protocol: "forward", Terminate: true, Certificate: "auto", Domains: []string{"proxy.example"}, Sources: []string{"127.0.0.1"}}
	for _, enabled := range []bool{false, true} {
		r.Forward.HTTP3 = enabled
		raw, err := GenerateWithTransport(nil, []TransportRule{r}, "")
		if err != nil || bytes.Contains(raw, []byte(`"h3"`)) != enabled {
			t.Fatal("HTTP/3 开关未生效", err)
		}
	}
}

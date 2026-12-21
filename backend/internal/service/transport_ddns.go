package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/model/systemsetting"
	"go-fiber-starter/pkg/logger"

	"gorm.io/gorm"
)

func allowListDirectory() string {
	return filepath.Join(NewCaddyInstaller().RuntimeDir, "caddy", "allowlists")
}

type DDNSStatus struct {
	LastSuccess map[string]time.Time `json:"last_success"`
	Expires     time.Time            `json:"expires"`
	fixed       []string
	Updated     time.Time `json:"updated"`
	Addresses   []string  `json:"addresses"`
	Failed      []string  `json:"failed"`
}

var ddnsMu sync.Mutex
var ddnsRefreshMu sync.Mutex
var ddnsStatuses = map[string]DDNSStatus{}

func TransportStatus(rules []caddygen.TransportRule) map[string]DDNSStatus {
	ddnsMu.Lock()
	defer ddnsMu.Unlock()
	result := map[string]DDNSStatus{}
	for _, r := range rules {
		if status, ok := ddnsStatuses[r.AllowList().Key()]; ok && r.Dynamic() {
			result[r.ID] = status
		}
	}
	return result
}

type lookupAddresses func(context.Context, string, string) ([]netip.Addr, error)

var resolverSlots = make(chan struct{}, 32)

type sourceResolution struct {
	addresses []string
	fixed     bool
}

func resolveSource(ctx context.Context, source string, lookup lookupAddresses) sourceResolution {
	if _, err := netip.ParsePrefix(source); err == nil {
		return sourceResolution{[]string{source}, true}
	}
	if _, err := netip.ParseAddr(source); err == nil {
		return sourceResolution{[]string{source}, true}
	}
	select {
	case resolverSlots <- struct{}{}:
		defer func() { <-resolverSlots }()
	case <-ctx.Done():
		return sourceResolution{}
	}
	timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := lookup(timeout, "ip", source+".")
	if err != nil || len(ips) == 0 || len(ips) > 64 {
		return sourceResolution{}
	}
	var result sourceResolution
	for _, ip := range ips {
		if !ip.IsValid() || !caddygen.PublicSource(ip.Unmap().String()) {
			return sourceResolution{}
		}
		result.addresses = append(result.addresses, ip.Unmap().String())
	}
	return result
}

func resolveAllowList(ctx context.Context, list caddygen.AllowList, lookup lookupAddresses) DDNSStatus {
	status := DDNSStatus{Addresses: []string{}, Failed: []string{}, LastSuccess: map[string]time.Time{}}
	results := make([]sourceResolution, len(list.Sources))
	var group sync.WaitGroup
	for i, source := range list.Sources {
		group.Go(func() { results[i] = resolveSource(ctx, source, lookup) })
	}
	group.Wait()
	for i, result := range results {
		source := list.Sources[i]
		if len(result.addresses) == 0 {
			status.Failed = append(status.Failed, source)
			continue
		}
		if result.fixed {
			status.fixed = append(status.fixed, source)
		} else {
			status.LastSuccess[source] = time.Now()
		}
		status.Addresses = append(status.Addresses, result.addresses...)
	}
	slices.Sort(status.Addresses)
	status.Addresses = slices.Compact(status.Addresses)
	status.Updated = time.Now()
	status.Expires = status.Updated.Add(time.Duration(2*list.Refresh) * time.Second)
	return status
}

// 校验由 Caddy 在回环接口发起。接口只能返回允许或拒绝，不能代转请求。
func AllowTransportPeer(key, peer string) bool {
	addr, err := netip.ParseAddr(peer)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	ddnsMu.Lock()
	status, ok := ddnsStatuses[key]
	ddnsMu.Unlock()
	if !ok {
		return false
	}
	entries := status.Addresses
	if !status.Expires.After(time.Now()) {
		entries = status.fixed
	}
	for _, entry := range entries {
		if ip, err := netip.ParseAddr(entry); err == nil && ip.Unmap() == addr {
			return true
		}
		if prefix, err := netip.ParsePrefix(entry); err == nil && prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func hasDynamicSources(raw []byte) bool {
	return bytes.Contains(raw, []byte("remote_ip_list")) || bytes.Contains(raw, []byte(caddygen.SourceCheckPath+"ddns-"))
}

var validListKey = regexp.MustCompile("^ddns-[a-f0-9]{64}$")

func activeAllowLists(raw []byte) ([]string, error) {
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	var keys []string
	var walk func(any) error
	walk = func(node any) error {
		switch v := node.(type) {
		case map[string]any:
			var key string
			if file, ok := v["remote_ip_file"].(string); ok {
				key = filepath.Base(file)
				if file != filepath.Join(allowListDirectory(), key) {
					return fmt.Errorf("白名单文件不在托管目录中")
				}
			} else if uri, ok := v["uri"].(string); ok && strings.HasPrefix(uri, caddygen.SourceCheckPath+"ddns-") {
				key = strings.TrimPrefix(uri, caddygen.SourceCheckPath)
			}
			if key != "" {
				if !validListKey.MatchString(key) {
					return fmt.Errorf("无效白名单标识")
				}
				if !slices.Contains(keys, key) {
					keys = append(keys, key)
				}
			}
			for _, child := range v {
				if err := walk(child); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range v {
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err := walk(root)
	return keys, err
}

func refreshAllowLists(ctx context.Context, database *gorm.DB, raw []byte, force bool) error {
	if !hasDynamicSources(raw) {
		return nil
	}
	keys, err := activeAllowLists(raw)
	if err != nil || len(keys) == 0 {
		return err
	}
	return refreshResolvedLists(ctx, database, keys, force, net.DefaultResolver.LookupNetIP)
}

func refreshResolvedLists(ctx context.Context, database *gorm.DB, keys []string, force bool, lookup lookupAddresses) error {
	ddnsRefreshMu.Lock()
	defer ddnsRefreshMu.Unlock()
	var records []systemsetting.Setting
	if err := database.WithContext(ctx).Where("key IN ?", keys).Find(&records).Error; err != nil {
		return fmt.Errorf("读取 DDNS 来源清单失败")
	}
	lists := make(map[string]caddygen.AllowList)
	for _, setting := range records {
		var list caddygen.AllowList
		if json.Unmarshal([]byte(setting.Value), &list) == nil && setting.Key == list.Key() {
			lists[setting.Key] = list
		}
	}
	var group sync.WaitGroup
	failures := make(chan error, len(keys))
	slots := make(chan struct{}, 16)
	for _, key := range keys {
		list, ok := lists[key]
		if !ok {
			failures <- fmt.Errorf("DDNS 来源清单缺失或损坏")
			continue
		}
		ddnsMu.Lock()
		last := ddnsStatuses[key].Updated
		ddnsMu.Unlock()
		if !force && time.Since(last) < time.Duration(list.Refresh)*time.Second {
			continue
		}
		slots <- struct{}{}
		group.Go(func() {
			defer func() { <-slots }()
			if err := updateAllowList(ctx, key, list, lookup); err != nil {
				failures <- err
			}
		})
	}
	group.Wait()
	close(failures)
	var combined error
	for err := range failures {
		combined = errors.Join(combined, err)
	}
	return combined
}

func updateAllowList(ctx context.Context, key string, list caddygen.AllowList, lookup lookupAddresses) error {
	status := resolveAllowList(ctx, list, lookup)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	path := filepath.Join(allowListDirectory(), key)
	content := []byte(strings.Join(status.Addresses, "\n") + "\n")
	if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, content) {
		if err := writeFileAtomic(path, content, 0600); err != nil {
			return fmt.Errorf("更新 DDNS 白名单失败: %w", err)
		}
	}
	ddnsMu.Lock()
	for _, source := range status.Failed {
		if last, ok := ddnsStatuses[key].LastSuccess[source]; ok {
			status.LastSuccess[source] = last
		}
	}
	ddnsStatuses[key] = status
	ddnsMu.Unlock()
	return nil
}

func RefreshActiveAllowLists(ctx context.Context, database *gorm.DB, force bool) error {
	manager := ManagedCaddy()
	if manager == nil {
		return fmt.Errorf("未启用托管 Caddy")
	}
	if !manager.hasDDNS.Load() {
		return nil
	}
	raw, err := os.ReadFile(manager.ActiveConfigPath())
	if err != nil {
		return err
	}
	return refreshAllowLists(ctx, database, raw, force)
}

// 即使数据库不可用也撤销过期的动态地址。静态来源保持有效。
func expireAllowLists() {
	ddnsRefreshMu.Lock()
	defer ddnsRefreshMu.Unlock()
	ddnsMu.Lock()
	defer ddnsMu.Unlock()
	for key, status := range ddnsStatuses {
		if status.Expires.IsZero() || time.Now().Before(status.Expires) {
			continue
		}
		if err := writeFileAtomic(filepath.Join(allowListDirectory(), key), []byte(strings.Join(status.fixed, "\n")+"\n"), 0600); err != nil {
			logger.Error("过期白名单文件更新失败")
			continue
		}
		status.Addresses = append([]string{}, status.fixed...)
		status.Failed = slices.Clone(status.Failed)
		for source := range status.LastSuccess {
			if !slices.Contains(status.Failed, source) {
				status.Failed = append(status.Failed, source)
			}
		}
		status.Expires = time.Time{}
		ddnsStatuses[key] = status
	}
}
func WatchAllowLists(ctx context.Context, database *gorm.DB) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			expireAllowLists()
			if err := RefreshActiveAllowLists(ctx, database, false); err != nil && ctx.Err() == nil {
				logger.Error("代理白名单刷新失败")
			}
		}
	}
}

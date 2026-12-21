package service

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type SiteAccessStats struct {
	Domain       string
	RequestCount int64
	ErrorCount   int64
	Bytes        int64
}

type AccessStats struct {
	RequestCount int64
	ErrorCount   int64
	Bytes        int64
	TopSites     []SiteAccessStats
}

type accessLogEntry struct {
	Message   string  `json:"msg"`
	Error     string  `json:"error"`
	Timestamp float64 `json:"ts"`
	Status    int     `json:"status"`
	Size      int64   `json:"size"`
	Request   struct {
		Host string `json:"host"`
	} `json:"request"`
}

func LoadAccessStats(since time.Time, topLimit int) (AccessStats, error) {
	return accessCache.load("access", since, topLimit)
}

func (cache *logCache) load(source string, since time.Time, topLimit int) (AccessStats, error) {
	directory := environmentValue("CADDYPILOT_LOG_DIR", filepath.Join("data", "logs"))
	cache.Lock()
	defer cache.Unlock()
	files, err := os.ReadDir(directory)
	if err != nil && !os.IsNotExist(err) {
		return AccessStats{}, err
	}
	next := make(map[string]*accessFile)
	for _, entry := range files {
		name := entry.Name()
		if !isAccessLog(name, source) || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(directory, name)
		stat, err := entry.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return AccessStats{}, err
		}
		cached := cache.files[path]
		if cached == nil || !os.SameFile(stat, cached.stat) || stat.Size() < cached.stat.Size() || since.Before(cached.since) || (stat.Size() == cached.stat.Size() && !stat.ModTime().Equal(cached.stat.ModTime())) {
			cached = &accessFile{buckets: make(map[accessBucket]SiteAccessStats)}
		}
		if cached.stat == nil || cached.stat.Size() != stat.Size() {
			if err := cached.read(path, stat, since, source); err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return AccessStats{}, err
			}
		}
		next[path] = cached
	}
	cache.files = next
	stats := AccessStats{TopSites: []SiteAccessStats{}}
	bySite := make(map[string]SiteAccessStats)
	for _, cached := range next {
		cached.since = since
		for bucket, value := range cached.buckets {
			if time.Unix(bucket.second, 0).Before(since) {
				delete(cached.buckets, bucket)
				continue
			}
			site := bySite[bucket.host]
			site.Domain = bucket.host
			site.RequestCount += value.RequestCount
			site.Bytes += value.Bytes
			site.ErrorCount += value.ErrorCount
			bySite[bucket.host] = site
		}
	}
	for _, site := range bySite {
		stats.RequestCount += site.RequestCount
		stats.ErrorCount += site.ErrorCount
		stats.Bytes += site.Bytes
		stats.TopSites = append(stats.TopSites, site)
	}
	sort.Slice(stats.TopSites, func(left, right int) bool {
		if stats.TopSites[left].RequestCount == stats.TopSites[right].RequestCount {
			return stats.TopSites[left].Domain < stats.TopSites[right].Domain
		}
		return stats.TopSites[left].RequestCount > stats.TopSites[right].RequestCount
	})
	if topLimit > 0 && len(stats.TopSites) > topLimit {
		stats.TopSites = stats.TopSites[:topLimit]
	}
	return stats, nil
}

type accessBucket struct {
	second int64
	host   string
}
type accessFile struct {
	stat    os.FileInfo
	offset  int64
	since   time.Time
	buckets map[accessBucket]SiteAccessStats
}

var accessCache, forwardCache, layerCache logCache

type logCache struct {
	sync.Mutex
	files map[string]*accessFile
}

func isAccessLog(name, source string) bool {
	name = strings.TrimSuffix(name, ".gz")
	if name == source+".log" || strings.HasPrefix(name, source+"-") && strings.HasSuffix(name, ".log") {
		return true
	}
	if !strings.HasPrefix(name, source+".log.") {
		return false
	}
	_, err := strconv.Atoi(strings.TrimPrefix(name, source+".log."))
	return err == nil
}

// 只提交完整行的字节偏移，轮转或截断后按新文件重新统计。
func (cached *accessFile) read(path string, stat os.FileInfo, since time.Time, source string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	offset := cached.offset
	compressed := strings.HasSuffix(path, ".gz")
	if compressed {
		offset = 0
	}
	input := io.Reader(io.NewSectionReader(file, offset, stat.Size()-offset))
	if compressed {
		reader, err := gzip.NewReader(input)
		if err != nil {
			return err
		}
		defer reader.Close()
		input = reader
	}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	scanner.Split(func(payload []byte, atEOF bool) (int, []byte, error) {
		end := bytes.IndexByte(payload, '\n') + 1
		if end == 0 && atEOF && compressed {
			end = len(payload)
		}
		if end == 0 {
			return 0, nil, nil
		}
		return end, payload[:end], nil
	})
	delta := map[accessBucket]SiteAccessStats{}
	for scanner.Scan() {
		offset += int64(len(scanner.Bytes()))
		var entry accessLogEntry
		if json.Unmarshal(scanner.Bytes(), &entry) != nil || entry.Timestamp <= 0 || time.Unix(int64(entry.Timestamp), 0).Before(since) {
			continue
		}
		host := normalizeAccessHost(entry.Request.Host)
		failed := entry.Status >= 500
		switch source {
		case "forward":
			if entry.Message != "handled request" {
				continue
			}
			host = source
			failed = entry.Status >= 400
		case "layer4":
			if entry.Message != "dial upstream" {
				continue
			}
			host = source
			failed = entry.Error != ""
		}
		key := accessBucket{int64(entry.Timestamp), host}
		if key.host == "" {
			continue
		}
		value, ok := delta[key]
		if !ok && !compressed {
			value = cached.buckets[key]
		}
		value.RequestCount++
		value.Bytes += entry.Size
		if failed {
			value.ErrorCount++
		}
		delta[key] = value
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if compressed {
		cached.buckets = delta
	} else {
		for key, value := range delta {
			cached.buckets[key] = value
		}
	}
	cached.offset = offset
	cached.stat = stat
	return nil
}

func normalizeAccessHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if index := strings.LastIndex(host, ":"); index > 0 && !strings.Contains(host[index+1:], "]") {
		host = host[:index]
	}
	return strings.Trim(host, "[]")
}

func LoadProxyStats(since time.Time) (AccessStats, AccessStats, error) {
	forward, err := forwardCache.load("forward", since, 0)
	if err != nil {
		return AccessStats{}, AccessStats{}, err
	}
	layer, err := layerCache.load("layer4", since, 0)
	return forward, layer, err
}

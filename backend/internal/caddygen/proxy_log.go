package caddygen

import "path/filepath"

// 仅记录请求结果和拨号结果，避免将目标、认证信息和内部地址写入代理日志。
func proxyLog(name, namespace, level string) map[string]any {
	fields := map[string]any{}
	for _, key := range []string{"request", "resp_headers", "user_id", "local_address", "remote_address", "remote", "upstream", "local", "address", "dial", "headers", "uri", "err_trace", "err_id"} {
		fields[key] = map[string]string{"filter": "delete"}
	}
	fields["error"] = map[string]string{"filter": "replace", "value": "failed"}
	return map[string]any{
		"include": []string{namespace}, "level": level,
		"encoder": map[string]any{"format": "filter", "wrap": map[string]string{"format": "json"}, "fields": fields},
		"writer":  map[string]any{"output": "file", "filename": filepath.ToSlash(filepath.Join(filepath.Dir(accessLogFilename()), name+".log")), "roll_size_mb": 20, "roll_keep": 5, "roll_keep_days": 30},
	}
}

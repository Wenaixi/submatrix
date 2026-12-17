package producer

import (
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceMihomo 输出 Clash.Meta (mihomo) 配置。
//
// 官方 clashmeta 生产者的清理规则（clashmeta.js:420-439）：
//   - 删除内部专用字段：subName / collectionName / id / resolved / no-resolve
//     / ip-cidr / ipv6-cidr
//   - 当 type 不为 internal 或显式要求时，删除全部 _ 前缀字段与空值字段
//
// 这里按同一口径处理，保证下游 mihomo 不会读到非法字段。
func produceMihomo(ps []model.Proxy, opts Options) ([]byte, error) {
	cleaned := make([]map[string]any, 0, len(ps))
	skipped := 0
	for _, p := range ps {
		if normalizedServer(p) == "" || !p.ValidPort() {
			skipped++
			continue
		}
		m := p.ToMap()
		m = sanitizeMihomoProxy(m, opts)
		cleaned = append(cleaned, m)
	}
	if skipped > 0 {
		slog.Warn("端口或 server 非法节点已跳过", "数量", skipped)
	}

	doc := map[string]any{"proxies": cleaned}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// sanitizeMihomoProxy 按官方规则清理单个节点字段。
func sanitizeMihomoProxy(m map[string]any, opts Options) map[string]any {
	// 固定要删的内部键
	for _, k := range []string{
		"subName", "collectionName", "id", "resolved",
		"no-resolve", "ip-cidr", "ipv6-cidr",
		"_subName", "_subDisplayName",
		"_collectionName", "_collectionDisplayName",
	} {
		delete(m, k)
	}

	// tls 必须是布尔值，非布尔写法（如 "tls" 字符串）一律丢弃
	if v, ok := m["tls"]; ok {
		if _, isBool := v.(bool); !isBool {
			delete(m, "tls")
		}
	}

	// 对外输出时删除 _ 前缀与空值
	if !opts.Internal || opts.DeleteUnderscoreFields {
		for k, v := range m {
			if v == nil || strings.HasPrefix(k, "_") {
				delete(m, k)
				continue
			}
			m[k] = normalizeValueAndStripUnderscore(v)
		}
	}
	return m
}

// normalizeValueAndStripUnderscore 归一 map[string]string/[]map 等异型到 map[string]any
// 并递归删 _ 前缀键（S3 同型缺口：headers 等 map[string]string 里的 _键此前透传）。
func normalizeValueAndStripUnderscore(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, inner := range val {
			if strings.HasPrefix(k, "_") {
				continue
			}
			out[k] = normalizeValueAndStripUnderscore(inner)
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(val))
		for k, inner := range val {
			if strings.HasPrefix(k, "_") {
				continue
			}
			out[k] = normalizeValueAndStripUnderscore(inner)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = normalizeValueAndStripUnderscore(e)
		}
		return out
	case []map[string]any:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = normalizeValueAndStripUnderscore(e)
		}
		return out
	case []map[string]string:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = normalizeValueAndStripUnderscore(e)
		}
		return out
	case []string:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = e
		}
		return out
	default:
		return v
	}
}

// produceJSON 输出结构化节点 JSON，便于调试与脚本消费。
func produceJSON(ps []model.Proxy, opts Options) ([]byte, error) {
	clean := make([]map[string]any, 0, len(ps))
	skipped := 0
	for _, p := range ps {
		if normalizedServer(p) == "" || !p.ValidPort() {
			skipped++
			continue
		}
		m := p.ToMap()
		if !opts.Internal || opts.DeleteUnderscoreFields {
			for k, v := range m {
				if v == nil || strings.HasPrefix(k, "_") {
					delete(m, k)
				}
			}
		}
		clean = append(clean, m)
	}
	if skipped > 0 {
		slog.Warn("端口或 server 非法节点已跳过", "数量", skipped)
	}
	return json.MarshalIndent(clean, "", "  ")
}

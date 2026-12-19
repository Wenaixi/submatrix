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
		if normalizedServer(p) == "" || !p.ValidPort() || realityShortIDInvalid(p) || invalidPluginOptsTLS(p) {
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
	// plugin-opts.tls 同样只接受布尔值：字符串在输出前删除，
	// 与 sing-box/URI/行式的「字符串 tls 不可用」口径一致。
	m = sanitizePluginOptsTLS(m).(map[string]any)

	// reality-opts.short-id 必须是字符串：本路径走 ToMap 透传，
	// 不经过 realityOptString，裸数字会以 uint64 落进产物。
	m = normalizeRealityShortID(m)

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

// sanitizePluginOptsTLS 递归复制并清理 plugin-opts 内的非布尔 tls 字段。
// 返回新结构，避免修改 Proxy 底层 map 影响同批其他格式的产物。
func sanitizePluginOptsTLS(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, inner := range val {
			if k == "plugin-opts" {
				out[k] = cleanPluginOptsTLS(inner)
				continue
			}
			out[k] = sanitizePluginOptsTLS(inner)
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(val))
		for k, inner := range val {
			if k == "plugin-opts" {
				out[k] = cleanPluginOptsTLS(inner)
				continue
			}
			out[k] = sanitizePluginOptsTLS(inner)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = sanitizePluginOptsTLS(e)
		}
		return out
	case []map[string]any:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = sanitizePluginOptsTLS(e)
		}
		return out
	case []map[string]string:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = sanitizePluginOptsTLS(e)
		}
		return out
	case []string:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = e
		}
		return out
	default:
		return val
	}
}

func cleanPluginOptsTLS(v any) any {
	switch po := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(po))
		for k, inner := range po {
			if k == "tls" {
				if _, isBool := inner.(bool); !isBool {
					continue
				}
			}
			out[k] = inner
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(po))
		for k, inner := range po {
			if k == "tls" {
				continue
			}
			out[k] = inner
		}
		return out
	default:
		return v
	}
}

// invalidPluginOptsTLS 报告 plugin-opts.tls 是否为非布尔异型值。
func invalidPluginOptsTLS(p model.Proxy) bool {
	opts, known := pluginOptsMap(p)
	if !known || opts == nil {
		return false
	}
	v, present := opts["tls"]
	if !present {
		return false
	}
	_, isBool := v.(bool)
	return !isBool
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
	case map[string][]string:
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
		if normalizedServer(p) == "" || !p.ValidPort() || realityShortIDInvalid(p) || invalidPluginOptsTLS(p) {
			skipped++
			continue
		}
		m := p.ToMap()
		if !opts.Internal || opts.DeleteUnderscoreFields {
			for k, v := range m {
				if v == nil || strings.HasPrefix(k, "_") {
					delete(m, k)
					continue
				}
				m[k] = normalizeValueAndStripUnderscore(v)
			}
		}
		clean = append(clean, m)
	}
	if skipped > 0 {
		slog.Warn("端口或 server 非法节点已跳过", "数量", skipped)
	}
	return json.MarshalIndent(clean, "", "  ")
}

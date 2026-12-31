package producer

import "strings"

// normalizeStashNaive 把 Mihomo/Clash 形态的 naive 字段归一为 Stash 可读形态。
//
// 对应 Sub-Store 官方 proxy-utils/naive.js 与 producers/stash.js 的 naive 分支：
// protocol 优先于 quic（只认 https/quic，非法时保留原 protocol 并返回 false，
// 由调用方按 IncludeUnsupportedProxy 决定丢弃还是保留）；quic 真值表严格匹配、
// 不做大小写/空白归一；quic-congestion-control → congestion-controller；
// udp/uot → udp-over-tcp；extra-headers 字符串按行转成对象。
//
// 返回 false 表示 protocol 非法；其余字段仍会完成归一（官方在保留非法节点时
// 也照常执行这些清理）。
func normalizeStashNaive(m map[string]any) bool {
	protocol, ok := stashNaiveProtocol(m)
	if ok {
		quic := protocol == "quic"
		if protocol == "" {
			quic = stashNaiveQuic(m["quic"])
		}
		m["quic"] = quic
		delete(m, "protocol")
	}

	// 官方对源值只判 != null（空串也算存在）；目标键已有值（含空串/false）优先。
	if stashPresent(m, "quic-congestion-control") && !stashPresent(m, "congestion-controller") {
		m["congestion-controller"] = m["quic-congestion-control"]
	}
	delete(m, "quic-congestion-control")

	if v, present := m["extra-headers"]; present {
		if headers, ok := stashNaiveHeaders(v); ok {
			m["extra-headers"] = headers
		} else {
			delete(m, "extra-headers")
		}
	}

	// udp-over-tcp 显式 false/0/"" 也算存在，优先于 uot；只在原值非 null 时写键。
	if v, present := m["udp"]; present && v != nil {
		m["udp"] = stashUDPFlag(v)
	}
	if v, present := m["udp-over-tcp"]; present && v != nil {
		m["udp-over-tcp"] = stashUDPFlag(v)
	} else if v, present := m["uot"]; present && v != nil {
		m["udp-over-tcp"] = stashUDPFlag(v)
	}
	delete(m, "uot")

	return ok
}

// stashNaiveProtocol 返回归一后的 protocol（"quic" / "https" / "" 表示按 quic 判定）
// 与它是否合法。非字符串的显式 protocol 按非法处理，不回退到 quic 判定。
func stashNaiveProtocol(m map[string]any) (string, bool) {
	raw, present := m["protocol"]
	if !present || raw == nil {
		return "", true
	}
	s, isString := raw.(string)
	if !isString {
		return "", false
	}
	p := strings.ToLower(strings.TrimSpace(s))
	if p == "" || p == "https" || p == "quic" {
		return p, true
	}
	return "", false
}

// stashNaiveQuic 按官方 [true, 1, '1', 'true', 'on'] 严格判定 quic 真值：
// 字符串不做 trim/lower（" TRUE " 为 false）；整数/浮点整值 1 为 true。
func stashNaiveQuic(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "1" || x == "true" || x == "on"
	default:
		return numericString(v) == "1"
	}
}

// stashUDPFlag 对应官方 parseUdpFlag：
// 字符串先 trim+lower 后只认 true/1/on；布尔原值；数值只认 1；其余均 false。
func stashUDPFlag(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true", "1", "on":
			return true
		default:
			return false
		}
	default:
		return numericString(v) == "1"
	}
}

// stashNaiveHeaders 对应官方 parseNaiveHeaders：
// 对象原样保留（空对象也算有效）；字符串按 \r?\n 分行、首个冒号切分，
// 键大小写不敏感去重且后一条的原大小写与 trim 值胜出；无有效行或其它类型返回 false。
func stashNaiveHeaders(v any) (map[string]any, bool) {
	switch val := v.(type) {
	case map[string]any:
		return val, true
	case map[string]string:
		out := make(map[string]any, len(val))
		for k, s := range val {
			out[k] = s
		}
		return out, true
	case string:
		out := make(map[string]any)
		actual := make(map[string]string, 4)
		for _, line := range strings.Split(strings.ReplaceAll(val, "\r\n", "\n"), "\n") {
			idx := strings.IndexByte(line, ':')
			if idx < 1 {
				continue
			}
			name := strings.TrimSpace(line[:idx])
			if name == "" {
				continue
			}
			lower := strings.ToLower(name)
			if prev, exists := actual[lower]; exists && prev != name {
				delete(out, prev)
			}
			out[name] = strings.TrimSpace(line[idx+1:])
			actual[lower] = name
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	default:
		return nil, false
	}
}

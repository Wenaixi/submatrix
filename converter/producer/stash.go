package producer

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceStash 输出 Stash 配置。
//
// 官方 Stash 生产者（stash.js）的做法是：按 Stash 支持的协议白名单过滤，
// 然后把节点对象直接序列化进 proxies 数组。Stash 的字段名与 Clash.Meta 高度
// 接近（都源自 Clash 体系），因此这里复用 mihomo 的字段清理逻辑，只把
// 协议白名单换成 Stash 的。
func produceStash(ps []model.Proxy, opts Options) ([]byte, error) {
	// Stash 支持的协议白名单，取自官方 stash.js
	supported := map[string]bool{
		"ss": true, "ssr": true, "vmess": true, "socks5": true, "http": true,
		"snell": true, "trojan": true, "tuic": true, "vless": true, "naive": true,
		"wireguard": true, "hysteria": true, "hysteria2": true, "ssh": true,
		"juicity": true, "anytls": true, "tailscale": true,
		"trusttunnel": true, "masque": true, "mieru": true,
	}

	cleaned := make([]map[string]any, 0, len(ps))
	skipped := 0
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			continue
		}
		if normalizedServer(p) == "" || !p.ValidPort() || realityShortIDInvalid(p) || invalidPluginOptsTLS(p) {
			skipped++
			continue
		}
		m := p.ToMap()
		m = sanitizeMihomoProxy(m, opts)
		if t == "naive" && !normalizeStashNaive(m) && !opts.IncludeUnsupportedProxy {
			continue
		}
		m = sanitizeStashProxy(m, t)
		cleaned = append(cleaned, m)
	}
	if skipped > 0 {
		slog.Warn("端口或 server 非法节点已跳过", "数量", skipped)
	}

	doc := map[string]any{"proxies": cleaned}
	return yaml.Marshal(doc)
}

// sanitizeStashProxy 按官方 stash.js 的字段约定清洗单个节点（在 mihomo 清洗之后）。
//
// Stash 与 mihomo 同属 Clash 体系，多数字段一致，但若干协议有专属名字：
// hysteria2 认 auth 不认 password，vmess 认 servername 不认 sni（vless 相反，认 sni），
// tuic 无 token 时需补 version 5，trojan/tuic/hysteria/hysteria2/anytls 等
// TLS 隐含协议不接受 tls 字段。
//
// ponytail: 只移植了会改变节点可用性的映射；ss/ssr cipher 白名单、
// REALITY 传输限制、带宽单位换算尚未移植，需要时按 stash.js 继续补。
func sanitizeStashProxy(m map[string]any, t string) map[string]any {
	switch t {
	case "vmess":
		if v, ok := m["aead"]; ok {
			if b, isBool := v.(bool); isBool && b {
				m["alterId"] = 0
			}
			delete(m, "aead")
		}
		if stashPresent(m, "sni") {
			m["servername"] = m["sni"]
			delete(m, "sni")
		}
	case "vless":
		// 官方 stash.js 与 Stash 文档认 sni（与 vmess 相反）：sni ??= servername 后删 servername；
		// 已有 sni 优先，只在 sni 缺失/null 时迁入 servername。
		if stashPresent(m, "servername") {
			if !stashPresent(m, "sni") {
				m["sni"] = m["servername"]
			}
			delete(m, "servername")
		}
	case "tuic":
		m["alpn"] = stashALPN(m["alpn"])
		stashMove(m, "tfo", "fast-open")
		// 官方：无 token（或空 token）且未写 version 时补 5。
		token, hasToken := m["token"].(string)
		if (!hasToken || token == "") && !stashPresent(m, "version") {
			m["version"] = 5
		}
	case "hysteria":
		stashMove(m, "auth_str", "auth-str")
		if stashPresent(m, "alpn") {
			m["alpn"] = stashALPNList(m["alpn"])
		}
		stashMove(m, "tfo", "fast-open")
		stashSpeed(m)
	case "hysteria2":
		stashMove(m, "password", "auth")
		stashMove(m, "tfo", "fast-open")
		// 官方 stash.js:191-212：与 hysteria 同口径，down/up 归一为
		// down-speed/up-speed 并收敛成第一段数字。
		stashSpeed(m)
	case "wireguard":
		// 官方两个键都写同一个值，而不是只搬单向。
		stashMirror(m, "keepalive", "persistent-keepalive")
		stashMirror(m, "preshared-key", "pre-shared-key")
	case "snell":
		if s := numericString(m["version"]); s != "" {
			if n, err := strconv.Atoi(s); err == nil && n < 3 {
				delete(m, "udp")
			}
		}
	case "ssh":
		stashMove(m, "username", "user")
	}

	// TLS 是协议隐含的，Stash 不接受这个字段。
	switch t {
	case "trojan", "tuic", "hysteria", "hysteria2", "juicity", "anytls", "trusttunnel", "naive":
		delete(m, "tls")
	}

	if v, ok := m["tls-fingerprint"]; ok {
		m["server-cert-fingerprint"] = v
		delete(m, "tls-fingerprint")
	}
	stashMove(m, "underlying-proxy", "dialer-proxy")
	stashMove(m, "test-url", "benchmark-url")
	stashMove(m, "test-timeout", "benchmark-timeout")

	// tls 只接受布尔值（mihomo 清洗已处理，这里兜底）。
	if v, ok := m["tls"]; ok {
		if _, isBool := v.(bool); !isBool {
			delete(m, "tls")
		}
	}

	// ws 的空路径补 /（官方 stash.js）。network 可能带大写或首尾空白：
	// 判据与输出必须同口径，先把 map 里的 network 归一，再按归一值决定是否补 path。
	// 只在原本存在 network 键时归一，不给无 network 的节点凭空加 network: tcp。
	// 用输出 map 自己的 network 归一（networkLower(p) 会把显式空串补成 tcp）。
	if s, ok := m["network"].(string); ok {
		n := strings.ToLower(strings.TrimSpace(s))
		m["network"] = n
		if n == "ws" {
			opts, ok := m["ws-opts"].(map[string]any)
			if !ok {
				opts = map[string]any{}
				m["ws-opts"] = opts
			}
			if !stashPresent(opts, "path") {
				opts["path"] = "/"
			}
		}
	}
	return m
}

// stashPresent 对应官方 isPresent：键存在且值非 nil。
func stashPresent(m map[string]any, key string) bool {
	v, ok := m[key]
	return ok && v != nil
}

// stashMove 把 from 搬到 to：to 已存在时不覆盖，from 始终删除（官方 ??= 语义）。
func stashMove(m map[string]any, from, to string) {
	v, ok := m[from]
	if !ok {
		return
	}
	if !stashPresent(m, to) {
		m[to] = v
	}
	delete(m, from)
}

// stashALPN 归一 alpn 为字符串数组，缺省 h3（官方 tuic 分支）。
func stashALPN(v any) []any {
	out := stashALPNList(v)
	if len(out) == 0 {
		out = append(out, "h3")
	}
	return out
}

// stashALPNList 归一 alpn 为字符串数组，不补默认值（官方 hysteria 分支）。
func stashALPNList(v any) []any {
	out := make([]any, 0, 2)
	appendStr := func(s string) {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	switch val := v.(type) {
	case []string:
		for _, s := range val {
			appendStr(s)
		}
	case []any:
		for _, e := range val {
			if s, ok := e.(string); ok {
				appendStr(s)
			}
		}
	case string:
		appendStr(val)
	}
	return out
}

// stashMirror 对应官方 `a = a ?? b; b = a;`：两个键最终都写同一个值。
func stashMirror(m map[string]any, a, b string) {
	v := m[a]
	if !stashPresent(m, a) {
		v = m[b]
	}
	if v == nil {
		return
	}
	m[a] = v
	m[b] = v
}

// stashSpeed 对应官方 hysteria 的带宽归一：
// down/up 仅在目标键不存在时搬运（此处不像 ??= 那样总是删除来源），
// 然后把 down-speed/up-speed 收敛为第一段数字。
func stashSpeed(m map[string]any) {
	for _, pair := range [][2]string{{"down", "down-speed"}, {"up", "up-speed"}} {
		if stashPresent(m, pair[0]) && !stashPresent(m, pair[1]) {
			m[pair[1]] = m[pair[0]]
			delete(m, pair[0])
		}
	}
	for _, k := range []string{"down-speed", "up-speed"} {
		if stashPresent(m, k) {
			m[k] = stashFirstDigits(m[k])
		}
	}
}

// stashFirstDigits 对应官方 `${v}`.match(/\d+/)?.[0] || 0：
// 取第一段连续数字，取不到则 0。
func stashFirstDigits(v any) any {
	s := fmt.Sprint(v)
	start := -1
	for i, r := range s {
		if r >= '0' && r <= '9' {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			return s[start:i]
		}
	}
	if start >= 0 {
		return s[start:]
	}
	return 0
}

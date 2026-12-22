package parser

import (
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// parsePairList 解析 Loon / Surge / QX 的行式订阅格式。
//
// 三种格式的共同点：一行一个节点，字段用逗号分隔。差别在写法：
//
//	Loon : 名称 = 类型, host, port, k=v, k=v
//	Surge: 名称 = 类型, host, port, k=v, k=v
//	QX   : type=host:port, k=v, k=v, tag=名称
func parsePairList(input string) ([]model.Proxy, error) {
	var out []model.Proxy
	for _, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || isSkipLine(line) {
			continue
		}
		if p, ok := parsePairLine(line); ok {
			out = append(out, p)
		}
	}
	return out, nil
}

// isSkipLine 判断是否是应跳过的行：注释、段落标题、客户端配置指令。
func isSkipLine(line string) bool {
	if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, ";") {
		return true
	}
	// Surge 的 [Proxy] / [Proxy Group] 之类的段头
	if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
		return true
	}
	return false
}

func parsePairLine(line string) (model.Proxy, bool) {
	// 分支一：QX 写法，第一段是 type=host:port
	if p, ok := parseQXLine(line); ok {
		return p, true
	}
	// 分支二：Loon / Surge 写法，name = type, host, port, ...
	return parseNameEqLine(line)
}

func parseQXLine(line string) (model.Proxy, bool) {
	parts := splitTopLevel(line)
	if len(parts) < 2 {
		return model.Proxy{}, false
	}
	first := strings.TrimSpace(parts[0])
	if !strings.Contains(first, "=") {
		return model.Proxy{}, false
	}
	typ, addr, ok := strings.Cut(first, "=")
	if !ok || strings.Contains(first, ", ") {
		return model.Proxy{}, false
	}
	typ = normalizeProxyType(strings.TrimSpace(typ))
	if typ == "" {
		return model.Proxy{}, false
	}
	host, port, ok := splitHostPort(strings.TrimSpace(addr))
	if !ok {
		return model.Proxy{}, false
	}

	fields := map[string]any{"type": typ, "server": host, "port": port}
	var name string
	for _, seg := range parts[1:] {
		k, v, ok := strings.Cut(seg, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "tag" {
			name = v
			continue
		}
		applyPairKey(fields, k, v)
	}
	fields["name"] = name
	return model.Normalize(fields), true
}

func parseNameEqLine(line string) (model.Proxy, bool) {
	i := strings.Index(line, "=")
	if i <= 0 {
		return model.Proxy{}, false
	}
	name := strings.TrimSpace(line[:i])
	rest := strings.TrimSpace(line[i+1:])
	if name == "" || rest == "" {
		return model.Proxy{}, false
	}

	parts := splitTopLevel(rest)
	if len(parts) < 2 {
		return model.Proxy{}, false
	}
	typ := normalizeProxyType(strings.TrimSpace(parts[0]))
	if typ == "" {
		return model.Proxy{}, false
	}
	host := strings.TrimSpace(parts[1])

	fields := map[string]any{"name": name, "type": typ}
	var port int
	if len(parts) >= 3 {
		if h, p, ok := splitHostPort(host + ":" + strings.TrimSpace(parts[2])); ok {
			host, port = h, p
		}
	}
	if port == 0 {
		// 少数写法把 host:port 合并在一段
		h, p, ok := splitHostPort(host)
		if !ok {
			return model.Proxy{}, false
		}
		host, port = h, p
		fields["server"], fields["port"] = host, port
		// 第三段及之后都是 k=v
		for _, seg := range parts[2:] {
			k, v, ok := strings.Cut(seg, "=")
			if !ok {
				continue
			}
			applyPairKey(fields, strings.TrimSpace(k), strings.TrimSpace(v))
		}
	} else {
		fields["server"], fields["port"] = host, port
		rest := parts[3:]
		// Loon 与 Surge 的 SS / SSR 写法把 cipher 与 password 放在位置参数里：
		//   name = Shadowsocks, host, port, cipher, password
		//   name = ShadowsocksR, host, port, cipher, password, protocol=..., obfs=...
		// 位置参数之后才是 k=v，因此先按位置吃掉前两段，再处理剩余。
		if needsPositionalCredentials(typ) {
			if len(rest) > 0 && !strings.Contains(rest[0], "=") {
				fields["cipher"] = strings.TrimSpace(rest[0])
				rest = rest[1:]
			}
			if len(rest) > 0 && !strings.Contains(rest[0], "=") {
				fields["password"] = strings.TrimSpace(rest[0])
				rest = rest[1:]
			}
		}
		for _, seg := range rest {
			k, v, ok := strings.Cut(seg, "=")
			if !ok {
				continue
			}
			applyPairKey(fields, strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
	return model.Normalize(fields), true
}

// needsPositionalCredentials 判断该协议是否使用位置式 cipher/password。
func needsPositionalCredentials(typ string) bool {
	switch typ {
	case "ss", "ssr", "vmess", "snell":
		return true
	default:
		return false
	}
}

// splitTopLevel 按逗号切分，但不切括号内的逗号（如 alpn=h2,http/1.1）。
func splitTopLevel(s string) []string {
	var out []string
	depth := 0
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '(', '[':
			depth++
		case ')', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, b.String())
				b.Reset()
				continue
			}
		}
		b.WriteRune(r)
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// normalizeProxyType 把各客户端的协议别名归一成 mihomo 的类型名。
func normalizeProxyType(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ss", "shadowsocks":
		return "ss"
	case "ssr", "shadowsocksr":
		return "ssr"
	case "vmess":
		return "vmess"
	case "vless":
		return "vless"
	case "trojan":
		return "trojan"
	case "hysteria2", "hy2":
		return "hysteria2"
	case "hysteria":
		return "hysteria"
	case "tuic":
		return "tuic"
	case "http", "https":
		return "http"
	case "socks5", "socks":
		return "socks5"
	case "anytls":
		return "anytls"
	case "snell":
		return "snell"
	case "wireguard":
		return "wireguard"
	default:
		return ""
	}
}

// applyPairKey 把行式格式的 key 映射到 mihomo 字段名。
func applyPairKey(fields map[string]any, k, v string) {
	switch strings.ToLower(k) {
	case "encrypt-method", "method", "cipher":
		fields["cipher"] = v
	case "password", "passwd":
		fields["password"] = v
	case "udp-relay", "udp":
		fields["udp"] = isTruthy(v)
	case "fast-open", "tfo":
		fields["tfo"] = isTruthy(v)
	case "tls", "over-tls":
		fields["tls"] = isTruthy(v)
	case "sni", "tls-host", "servername":
		// Surge / Loon 统一写 sni。对 Trojan 而言官方字段名就是 sni，
		// 对其它协议则等价 servername，这里两个都写以保持字段不丢。
		fields["sni"] = v
		fields["servername"] = v
	case "skip-cert-verify", "insecure":
		fields["skip-cert-verify"] = isTruthy(v)
	case "obfs":
		fields["obfs"] = v
	case "obfs-host":
		fields["obfs-host"] = v
	case "obfs-uri", "path":
		fields["obfs-uri"] = v
	case "ws-path", "ws-path=":
		ensureWsOpts(fields)["path"] = v
	case "ws-headers", "ws-host":
		mergeWsHeader(ensureWsOpts(fields), v)
	case "uuid", "id":
		fields["uuid"] = v
	case "alterid", "aid":
		fields["alterId"] = atoiSafe(v)
	case "vmess-aead":
		fields["alterId"] = 0
	case "protocol":
		fields["protocol"] = v
	case "protocol-param", "protocolparam":
		fields["protocol-param"] = v
	case "obfs-param", "obfsparam":
		fields["obfs-param"] = v
	case "flow":
		fields["flow"] = v
	case "alpn":
		fields["alpn"] = strings.Split(v, ",")
	case "client-fingerprint", "fp":
		fields["client-fingerprint"] = v
	default:
		fields[k] = v
	}
}

// ensureWsOpts 取出或创建 ws-opts 子 map。
// ws-path 与 ws-headers 可能出现在同一行，必须按键合并而不是整体覆盖。
func ensureWsOpts(fields map[string]any) map[string]any {
	if m, ok := fields["ws-opts"].(map[string]any); ok {
		return m
	}
	m := make(map[string]any, 2)
	fields["ws-opts"] = m
	return m
}

// mergeWsHeader 把 ws-headers / ws-host 的值并入 ws-opts.headers。
// 值形态与 proxy/parse 的 parseWsHeaderString 一致：
// `Host:a.com|X-Real-IP:1.2.3.4` 按 '|' 分组、每组按首个 ':' 切分；
// 整组没有 ':' 时按 Host 处理，兼容只有一个主机名的历史写法。
func mergeWsHeader(opts map[string]any, v string) {
	headers, ok := opts["headers"].(map[string]any)
	if !ok {
		headers = make(map[string]any, 2)
		opts["headers"] = headers
	}
	for _, part := range strings.Split(v, "|") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, val, ok := strings.Cut(part, ":")
		if !ok {
			headers["Host"] = part
			continue
		}
		if k = strings.TrimSpace(k); k == "" {
			continue
		}
		headers[k] = strings.TrimSpace(val)
	}
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// looksLikePairLine 快速判断一行是否像行式格式，用于格式识别。
func looksLikePairLine(line string) bool {
	if line == "" {
		return false
	}
	// QX 的 type=host:port 形态
	if i := strings.Index(line, "="); i > 0 {
		left := strings.TrimSpace(line[:i])
		if normalizeProxyType(left) != "" {
			return true
		}
		// Loon/Surge 的 name = type, ... 形态
		comma := strings.Index(line, ",")
		if comma > i {
			afterEq := strings.TrimSpace(line[i+1 : comma])
			if normalizeProxyType(afterEq) != "" {
				return true
			}
		}
	}
	return false
}

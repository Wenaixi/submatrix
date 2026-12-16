package producer

import (
	"log/slog"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceQX 输出 Quantumult X 配置。
//
// QX 的节点写法是：
//
//	shadowsocks=host:port, method=cipher, password=pw, tag=名称
//
// 第一段是「协议类型=host:port」，之后是逗号分隔的 key=value。
func produceQX(ps []model.Proxy, opts Options) ([]byte, error) {
	supported := map[string]bool{
		"ss": true, "ssr": true, "trojan": true, "vmess": true, "http": true,
		"socks5": true, "vless": true, "anytls": true, "hysteria2": true,
	}

	var b strings.Builder
	skipped := 0
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			continue
		}
		// REALITY / 无法表达的 ss 混淆 / hysteria2 混淆：整条跳过，不写降级行。
		if lineSkipReason(p) != "" {
			skipped++
			continue
		}
		line, ok := qxLine(p)
		if !ok {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	if skipped > 0 {
		slog.Warn("节点无法被 Quantumult X 如实表达，已跳过", "数量", skipped)
	}
	return []byte(b.String()), nil
}

// appendQXWS 按 ws / tls 组合补 QX 的 obfs 键。
//
// QX 的 vmess 与 vless 一行只能有一个 obfs=：这个键同时承载「传输层」与「TLS 包装」，
// ws 时取 wss（带 TLS）或 ws，非 ws 且带 TLS 时才取 over-tls。
// 此前 vmess 先追加 obfs=over-tls、ws 分支再追加 obfs=ws，同一行出现两个 obfs 键，
// 严格解析的客户端会整行丢弃；vmess+ws+tls 是免费订阅里最常见的组合。
func appendQXWS(parts []string, p model.Proxy) []string {
	if networkOf(p) == "ws" {
		obfs := "ws"
		if p.Get("tls") == true {
			obfs = "wss"
		}
		parts = append(parts, "obfs="+obfs)
		if path := pathOf(p); path != "" {
			parts = append(parts, "obfs-uri="+sanitizeLineValue(path))
		}
		if host := hostOf(p); host != "" {
			parts = append(parts, "obfs-host="+sanitizeLineValue(host))
		}
	} else if p.Get("tls") == true {
		parts = append(parts, "obfs=over-tls")
	}
	if p.Get("tls") == true {
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-host="+sanitizeLineValue(sni))
		}
	}
	return parts
}

// qxLine 把单个节点转成 QX 的一行配置。
func qxLine(p model.Proxy) (string, bool) {
	hostPort, hpOK := joinHostPort(sanitizeLineValue(normalizedServer(p)), p.Port())
	if !hpOK {
		return "", false
	}

	var parts []string
	switch strings.ToLower(p.Type()) {
	case "ss":
		parts = []string{"shadowsocks=" + hostPort, "method=" + sanitizeLineValue(cipherOf(p)), "password=" + sanitizeLineValue(p.GetString("password"))}
		obfs, _ := parseSSObfs(p)
		parts = append(parts, ssObfsParams(obfs)...)

	case "ssr":
		parts = []string{"shadowsocks=" + hostPort,
			"method=" + sanitizeLineValue(cipherOf(p)), "password=" + sanitizeLineValue(p.GetString("password"))}
		// protocol / obfs 来自外部订阅源，同样是行式结构字符的承载者。
		if proto := p.GetString("protocol"); proto != "" {
			parts = append(parts, "protocol="+sanitizeLineValue(proto))
		}
		if obfs := p.GetString("obfs"); obfs != "" {
			parts = append(parts, "obfs="+sanitizeLineValue(obfs))
		}

	case "trojan":
		parts = []string{"trojan=" + hostPort, "password=" + sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-host="+sanitizeLineValue(sni))
		}
		if p.Get("skip-cert-verify") == true {
			parts = append(parts, "tls-verification=false")
		}

	case "vmess":
		parts = []string{"vmess=" + hostPort, "method=" + sanitizeLineValue(cipherOf(p)), "password=" + sanitizeLineValue(p.GetString("uuid"))}
		parts = appendQXWS(parts, p)

	case "vless":
		parts = []string{"vless=" + hostPort, "method=none", "password=" + sanitizeLineValue(p.GetString("uuid"))}
		parts = appendQXWS(parts, p)
		if flow := p.GetString("flow"); flow != "" {
			parts = append(parts, "flow="+sanitizeLineValue(flow))
		}

	case "hysteria2":
		parts = []string{"hysteria2=" + hostPort, "password=" + sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-host="+sanitizeLineValue(sni))
		}

	case "http", "socks5":
		typ := "http"
		if p.Type() == "socks5" {
			typ = "socks5"
		}
		parts = []string{typ + "=" + hostPort}
		if user := p.GetString("username"); user != "" {
			parts = append(parts, "username="+sanitizeLineValue(user))
		}
		if pass := p.GetString("password"); pass != "" {
			parts = append(parts, "password="+sanitizeLineValue(pass))
		}

	case "anytls":
		parts = []string{"anytls=" + hostPort, "password=" + sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-host="+sanitizeLineValue(sni))
		}

	default:
		return "", false
	}

	// tag 放最后
	// 【安全修复 2026-11-30】QX 用 ", " 分隔参数，名称里的逗号会被解析成新参数键。
	// sanitizeLineName 去掉换行与 =，但**逗号仍需转义**——这里用 PathEscape 处理名称。
	// 注意 QX 的 tag= 是参数值位置，用 sanitizeLineValue 更贴切（会转义逗号）。
	parts = append(parts, "tag="+sanitizeLineValue(p.Name()))
	return strings.Join(parts, ", "), true
}

package producer

import (
	"fmt"
	"log/slog"
	"strconv"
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
		// 官方 qx.js:568-573：anytls 不支持非 tcp 传输，整条跳过并计数。
		if t == "anytls" && !qxAnytlsNetworkOK(p) {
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

// qxAppendKV 是 QX 行参数的唯一拼装入口：键与值都先经 sanitizeLineValue。
//
// QX 用逗号分隔参数、用换行分隔记录，值里出现这两类字符就会改变行结构。
// 此前 tls-verification / fast-open / udp-relay 用 fmt.Sprint 直接拼接，
// 一个带换行的值即可注入整条伪造代理行。逐个 append 点自行决定是否清理迟早会漏，
// 因此统一收敛到这里。
func qxAppendKV(parts []string, key, value string) []string {
	return append(parts, sanitizeLineValue(key)+"="+sanitizeLineValue(value))
}

// qxBoolValue 校验 QX 的布尔参数。
//
// QX 的 tls-verification 是布尔，而 mihomo 侧 name-cert-verify 的语义是
// 证书 DNSName 字符串：非布尔值即使不含换行也是非法配置，一律丢弃并告警，
// 不降级成 "false"（那会把「不校验证书」伪装成用户的选择）。
func qxBoolValue(key string, v any) (bool, bool) {
	b, ok := v.(bool)
	if !ok {
		slog.Warn("Quantumult X 参数只接受布尔值，已丢弃", "键", key, "值", fmt.Sprint(v))
	}
	return b, ok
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
		parts = qxAppendKV(parts, "obfs", obfs)
		if path := pathOf(p); path != "" {
			parts = qxAppendKV(parts, "obfs-uri", path)
		}
		if host := hostOf(p); host != "" {
			parts = qxAppendKV(parts, "obfs-host", host)
		}
	} else if p.Get("tls") == true {
		parts = qxAppendKV(parts, "obfs", "over-tls")
	}
	if p.Get("tls") == true {
		parts = appendQXTLSVerification(parts, p)
		if sni := sniOf(p); sni != "" {
			parts = qxAppendKV(parts, "tls-host", sni)
		}
	}
	return parts
}

// appendQXTLSVerification 对应官方 qx.js:103-112：name-cert-verify 优先，
// 其次输出 skip-cert-verify 的反值；两者都不存在时不输出。
// 只接受布尔值：字符串值（mihomo 的 name-cert-verify 是证书 DNSName）在 QX 里没有合法表示。
func appendQXTLSVerification(parts []string, p model.Proxy) []string {
	if v := p.Get("name-cert-verify"); v != nil {
		if b, ok := qxBoolValue("tls-verification", v); ok {
			return qxAppendKV(parts, "tls-verification", strconv.FormatBool(b))
		}
		return parts
	}
	if v := p.Get("skip-cert-verify"); v != nil {
		if b, ok := qxBoolValue("tls-verification", v); ok {
			return qxAppendKV(parts, "tls-verification", strconv.FormatBool(!b))
		}
	}
	return parts
}

// appendQXNetOpts 对应官方各协议分支共有的 tfo / udp 段：
// 键存在（值非 nil）即输出，值统一经 qxAppendKV 清理。
func appendQXNetOpts(parts []string, p model.Proxy) []string {
	if v := p.Get("tfo"); v != nil {
		parts = qxAppendKV(parts, "fast-open", fmt.Sprint(v))
	}
	if v := p.Get("udp"); v != nil {
		parts = qxAppendKV(parts, "udp-relay", fmt.Sprint(v))
	}
	return parts
}

// qxAnytlsNetworkOK 对应官方 qx.js:568-573：anytls 只支持 tcp 传输。
func qxAnytlsNetworkOK(p model.Proxy) bool {
	n := strings.ToLower(strings.TrimSpace(networkOf(p)))
	return n == "" || n == "tcp"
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
		parts = appendQXNetOpts(parts, p)

	case "ssr":
		parts = []string{"shadowsocks=" + hostPort,
			"method=" + sanitizeLineValue(cipherOf(p)), "password=" + sanitizeLineValue(p.GetString("password"))}
		// protocol / obfs 来自外部订阅源，同样是行式结构字符的承载者。
		if proto := p.GetString("protocol"); proto != "" {
			parts = qxAppendKV(parts, "protocol", proto)
		}
		if obfs := p.GetString("obfs"); obfs != "" {
			parts = qxAppendKV(parts, "obfs", obfs)
		}
		parts = appendQXNetOpts(parts, p)

	case "trojan":
		parts = []string{"trojan=" + hostPort, "password=" + sanitizeLineValue(p.GetString("password"))}
		// 官方 qx.js:305-315：ws 时用 obfs 承载传输层（TLS 时 wss），并带 uri/host。
		if networkOf(p) == "ws" {
			obfs := "ws"
			if p.Get("tls") == true {
				obfs = "wss"
			}
			parts = qxAppendKV(parts, "obfs", obfs)
			if path := pathOf(p); path != "" {
				parts = qxAppendKV(parts, "obfs-uri", path)
			}
			if host := hostOf(p); host != "" {
				parts = qxAppendKV(parts, "obfs-host", host)
			}
		}
		// ws 的 TLS 已由 obfs=wss 表达，官方只在非 ws 时才追加 over-tls。
		if p.Get("tls") == true && networkOf(p) != "ws" {
			parts = qxAppendKV(parts, "over-tls", "true")
		}
		// 官方 qx.js:328-350：tls-host 与 tls-verification 只在 tls 时输出。
		if p.Get("tls") == true {
			parts = appendQXTLSVerification(parts, p)
			if sni := sniOf(p); sni != "" {
				parts = qxAppendKV(parts, "tls-host", sni)
			}
		}
		parts = appendQXNetOpts(parts, p)

	case "vmess":
		parts = []string{"vmess=" + hostPort, "method=" + sanitizeLineValue(cipherOf(p)), "password=" + sanitizeLineValue(p.GetString("uuid"))}
		parts = appendQXWS(parts, p)
		parts = appendQXNetOpts(parts, p)

	case "vless":
		parts = []string{"vless=" + hostPort, "method=none", "password=" + sanitizeLineValue(p.GetString("uuid"))}
		parts = appendQXWS(parts, p)
		if flow := p.GetString("flow"); flow != "" {
			parts = qxAppendKV(parts, "vless-flow", flow)
		}
		parts = appendQXNetOpts(parts, p)

	case "hysteria2":
		parts = []string{"hysteria2=" + hostPort, "password=" + sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = qxAppendKV(parts, "tls-host", sni)
		}
		// 官方 qx.js:655-658：hysteria2 有 tls-verification 与 udp-relay，无 fast-open。
		parts = appendQXTLSVerification(parts, p)
		if v := p.Get("udp"); v != nil {
			parts = qxAppendKV(parts, "udp-relay", fmt.Sprint(v))
		}

	case "http", "socks5":
		typ := "http"
		if p.Type() == "socks5" {
			typ = "socks5"
		}
		parts = []string{typ + "=" + hostPort}
		if user := p.GetString("username"); user != "" {
			parts = qxAppendKV(parts, "username", user)
		}
		if pass := p.GetString("password"); pass != "" {
			parts = qxAppendKV(parts, "password", pass)
		}
		// 官方 qx.js：非 ws 且启用 TLS 时补 over-tls 与 tls-host，否则客户端按明文连接。
		if p.Get("tls") == true {
			if networkOf(p) != "ws" {
				parts = qxAppendKV(parts, "over-tls", "true")
			}
			parts = appendQXTLSVerification(parts, p)
			if sni := sniOf(p); sni != "" {
				parts = qxAppendKV(parts, "tls-host", sni)
			}
		}
		parts = appendQXNetOpts(parts, p)

	case "anytls":
		parts = []string{"anytls=" + hostPort, "password=" + sanitizeLineValue(p.GetString("password"))}
		// 官方 qx.js：anytls 隐含 TLS，恒写 over-tls=true，与显式 tls 字段无关。
		parts = qxAppendKV(parts, "over-tls", "true")
		parts = appendQXTLSVerification(parts, p)
		if sni := sniOf(p); sni != "" {
			parts = qxAppendKV(parts, "tls-host", sni)
		}
		parts = appendQXNetOpts(parts, p)

	default:
		return "", false
	}

	// tag 放最后
	// 【安全修复 2026-11-30】QX 用 ", " 分隔参数，名称里的逗号会被解析成新参数键。
	// sanitizeLineName 去掉换行与 =，但**逗号仍需转义**——这里用 PathEscape 处理名称。
	// 注意 QX 的 tag= 是参数值位置，用 sanitizeLineValue 更贴切（会转义逗号）。
	parts = qxAppendKV(parts, "tag", p.Name())
	return strings.Join(parts, ", "), true
}

package producer

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceLoon 输出 Loon 配置。
//
// Loon 的行式格式与 Surge 同源，差别在字段名约定：
//
//	Loon 用 cipher / password / obfs / tls，而 Surge 用 encrypt-method / udp-relay。
//
// 因此这里不复用 Surge 的映射，而是按 Loon 的写法单独输出。
func produceLoon(ps []model.Proxy, opts Options) ([]byte, error) {
	// supported 必须严格等于 loonLine 里真正实现的分支集合。
	// 此前列了 snell/wireguard/tailscale，但 loonLine 的 switch 无对应 case，
	// 会走到 default 被静默丢弃。要新增协议时先写 case 再加名字。
	supported := map[string]bool{
		"ss": true, "ssr": true, "trojan": true, "vmess": true,
		"vless": true, "http": true, "socks5": true, "hysteria2": true,
		"anytls": true,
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
		// 官方 loon.js 的 anytls 只支持 tcp/空 network；通用闸放行 ws，
		// 必须在协议入口拒绝，否则会写出客户端按裸 TCP 连接的坏行。
		if t == "anytls" && !anytlsNetworkOK(p) {
			skipped++
			continue
		}
		line, ok := loonLine(p)
		if !ok {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	if skipped > 0 {
		slog.Warn("节点无法被 Loon 如实表达，已跳过", "数量", skipped)
	}
	return []byte(b.String()), nil
}

// loonLine 把单个节点转成 Loon 的一行配置。
func loonLine(p model.Proxy) (string, bool) {
	name := p.Name()
	if name == "" {
		name = normalizedServer(p)
	}
	// 【安全修复 2026-11-30】名称参与行式格式，清理换行与 =（详见 producer.go 说明）。
	name = sanitizeLineName(name)

	switch strings.ToLower(p.Type()) {
	case "ss":
		parts := []string{"Shadowsocks", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(cipherOf(p)), sanitizeLineValue(p.GetString("password"))}
		obfs, _ := parseSSObfs(p)
		parts = append(parts, ssObfsParams(obfs)...)
		// 官方 loon.js shadowsocks：UDP-over-TCP 只在 truthy、version 严格数值 2、
		// 且没有 obfs 插件时输出；其它情况仅报错，不写该键。
		if jsTruthy(p.Get("udp-over-tcp")) && numericString(p.Get("udp-over-tcp-version")) == "2" && obfs.mode == "" {
			parts = append(parts, "udp-over-tcp=true")
		}
		parts = appendLoonCommon(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	case "ssr":
		parts := []string{"ShadowsocksR", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(cipherOf(p)), sanitizeLineValue(p.GetString("password"))}
		// protocol / obfs 来自外部订阅源，同样是行式结构字符的承载者：
		// 含换行会凭空多出一条代理行，含逗号会注入额外参数。
		if proto := p.GetString("protocol"); proto != "" {
			parts = append(parts, "protocol="+sanitizeLineValue(proto))
		}
		if obfs := p.GetString("obfs"); obfs != "" {
			parts = append(parts, "obfs="+sanitizeLineValue(obfs))
		}
		parts = appendLoonL4Flags(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	case "trojan":
		parts := []string{"Trojan", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(p.GetString("password"))}
		// 官方 loon.js 的 trojan ws 分支：transport=ws + path + host。
		// trojan 的 TLS 是隐含的，官方不输出 over-tls，这里也不加。
		if networkLower(p) == "ws" {
			parts = append(parts, "transport=ws")
			if path := pathOf(p); path != "" {
				parts = append(parts, "path="+sanitizeLineValue(path))
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "host="+sanitizeLineValue(host))
			}
		}
		// 官方 loon.js:423：trojan 的 SNI 键是 tls-name（socks5 才是 sni）。
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-name="+sanitizeLineValue(sni))
		}
		if p.Get("skip-cert-verify") == true {
			parts = append(parts, "skip-cert-verify=true")
		}
		parts = appendLoonTLSProfileALPN(parts, p)
		parts = appendLoonTLSCertPins(parts, p)
		parts = appendLoonL4Flags(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	case "vmess":
		parts := []string{"vmess", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(loonVmessSecurity(p)), sanitizeLineValue(p.GetString("uuid"))}
		if p.Get("tls") == true {
			parts = append(parts, "over-tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "tls-name="+sanitizeLineValue(sni))
			}
			if p.Get("skip-cert-verify") == true {
				parts = append(parts, "skip-cert-verify=true")
			}
		}
		if networkLower(p) == "ws" {
			parts = append(parts, "transport=ws")
			if path := pathOf(p); path != "" {
				parts = append(parts, "path="+sanitizeLineValue(path))
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "host="+sanitizeLineValue(host))
			}
		}
		parts = appendLoonTLSProfileALPN(parts, p)
		parts = appendLoonTLSCertPins(parts, p)
		alterID := "0"
		if s := numericString(p.Get("alterId")); s != "" {
			alterID = s
		}
		// 官方 isPresent('aead') 时以 JS 真值覆盖 alterId：true→0，false→1。
		if v := p.Get("aead"); v != nil {
			if jsTruthy(v) {
				alterID = "0"
			} else {
				alterID = "1"
			}
		}
		parts = append(parts, "alterId="+alterID)
		parts = appendLoonL4Flags(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	case "vless":
		parts := []string{"VLESS", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(p.GetString("uuid"))}
		if p.Get("tls") == true {
			parts = append(parts, "over-tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "tls-name="+sanitizeLineValue(sni))
			}
			if p.Get("skip-cert-verify") == true {
				parts = append(parts, "skip-cert-verify=true")
			}
		}
		// vless 的 ws 传输此前完全没处理，vless+ws 节点被降级成裸 TCP。
		if networkLower(p) == "ws" {
			parts = append(parts, "transport=ws")
			if path := pathOf(p); path != "" {
				parts = append(parts, "path="+sanitizeLineValue(path))
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "host="+sanitizeLineValue(host))
			}
		}
		if flow := p.GetString("flow"); flow != "" {
			parts = append(parts, "flow="+sanitizeLineValue(flow))
		}
		parts = appendLoonTLSProfileALPN(parts, p)
		parts = appendLoonTLSCertPins(parts, p)
		parts = appendLoonL4Flags(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	case "hysteria2":
		parts := []string{"Hysteria2", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-name="+sanitizeLineValue(sni))
		}
		// hysteria2 隐含 TLS：与 Surge 同一口径，skip-cert-verify 不依赖节点的 tls 字段。
		if p.Get("skip-cert-verify") == true {
			parts = append(parts, "skip-cert-verify=true")
		}
		parts = appendLoonTLSProfileALPN(parts, p)
		parts = appendLoonTLSCertPins(parts, p)
		parts = appendLoonL4Flags(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	case "anytls":
		// 官方 loon.js anytls：隐含 TLS，位置参数是 server/port/password，
		// 不写 over-tls/transport；只输出当前官方分支仍保留的字段。
		parts := []string{"anytls", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(p.GetString("password"))}
		for _, key := range []string{"idle-session-timeout", "max-stream-count"} {
			// Number.isInteger 语义：只接受整数值（含整值浮点/无符号量），数字字符串不写。
			if v := numericString(p.Get(key)); v != "" {
				parts = append(parts, key+"="+v)
			}
		}
		if p.Get("skip-cert-verify") == true {
			parts = append(parts, "skip-cert-verify=true")
		}
		parts = appendLoonTLSProfileALPN(parts, p)
		parts = appendLoonTLSCertPins(parts, p)
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-name="+sanitizeLineValue(sni))
		}
		parts = appendLoonL4Flags(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	case "http", "socks5":
		typ := "HTTP"
		if strings.EqualFold(p.Type(), "socks5") {
			typ = "Socks5"
		}
		// 官方 loon.js：HTTP 启用 TLS 时类型直接写 HTTPS；Socks5 类型不变，
		// 另行追加 over-tls 与 tls-name。此前两者都忽略 tls，只产出明文行。
		if p.Get("tls") == true && typ == "HTTP" {
			typ = "HTTPS"
		}
		parts := []string{typ, sanitizeLineValue(normalizedServer(p)), itoa(p.Port())}
		// Loon 的 http/socks5 是位置参数：类型, 主机, 端口, 用户名, 密码。
		// 用户名与密码必须成对占位——只有密码没有用户名时，若把它们按
		// 「非空才追加」的方式排列，密码会落到用户名位置，配置直接非法。
		user := sanitizeLineValue(p.GetString("username"))
		pass := sanitizeLineValue(p.GetString("password"))
		if user != "" || pass != "" {
			// 用户名可为空，但位置不能省，否则密码错位
			parts = append(parts, user, pass)
		}
		// 官方 loon.js：Socks5 不改类型名，over-tls 取 tls 的布尔值；
		// http/socks5 的 sni 与 skip-cert-verify 都不依赖 tls，键是 sni=。
		if typ == "Socks5" {
			if tls, ok := p.Get("tls").(bool); ok {
				parts = append(parts, "over-tls="+strconv.FormatBool(tls))
			}
		}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sanitizeLineValue(sni))
		}
		if p.Get("skip-cert-verify") == true {
			parts = append(parts, "skip-cert-verify=true")
		}
		parts = appendLoonTLSProfileALPN(parts, p)
		parts = appendLoonL4Flags(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	default:
		return "", false
	}
}

// appendLoonL4Flags 只追加与 TLS 无关的传输开关，按协议把键名差异收在一处：
// ss/ssr/trojan/vmess/vless/hysteria2/anytls 用 udp=true / fast-open=true（true-only）；
// http/socks5 的 TCP Fast Open 键是 tfo=（官方 appendIfPresent：存在即写，
// tfo=false 也写，不依赖 tls）；http 不认 udp，socks5 在 udp=true 时写 udp=true。
// 所有行式协议还共用 block-quic（只认字符串 on/off）与 ip-mode（ip-version 映射）。
// tls-name 仍由各协议分支自己写：整段复用 appendLoonCommon 会把 tls-name 写重复。
func appendLoonL4Flags(parts []string, p model.Proxy) []string {
	switch strings.ToLower(p.Type()) {
	case "http":
		if v := p.Get("tfo"); v != nil {
			parts = append(parts, "tfo="+fmt.Sprint(v))
		}
	case "socks5":
		if v := p.Get("tfo"); v != nil {
			parts = append(parts, "tfo="+fmt.Sprint(v))
		}
		if p.Get("udp") == true {
			parts = append(parts, "udp=true")
		}
	default:
		if p.Get("udp") == true {
			parts = append(parts, "udp=true")
		}
		if p.Get("tfo") == true {
			parts = append(parts, "fast-open=true")
		}
	}
	switch p.GetString("block-quic") {
	case "on":
		parts = append(parts, "block-quic=true")
	case "off":
		parts = append(parts, "block-quic=false")
	}
	if v := loonIPMode(p); v != "" {
		parts = append(parts, "ip-mode="+sanitizeLineValue(v))
	}
	return parts
}

// appendLoonTLSProfileALPN 按官方 loon.js 的协议条件追加 tls-profile/alpn：
// http/socks5/vmess 仅 tls；vless 仅 tls 或 flow；trojan/hysteria2/anytls
// 隐含 TLS 无条件。REALITY 已被 lineSkipReason 整条拒绝，不在此处理。
func appendLoonTLSProfileALPN(parts []string, p model.Proxy) []string {
	var enabled bool
	switch strings.ToLower(p.Type()) {
	case "http", "socks5", "vmess":
		enabled = p.Get("tls") == true
	case "vless":
		enabled = p.Get("tls") == true || p.GetString("flow") != ""
	case "trojan", "hysteria2", "anytls":
		enabled = true
	}
	if !enabled {
		return parts
	}
	if profile := loonTLSProfile(p); profile != "" {
		parts = append(parts, "tls-profile="+profile)
	}
	if alpn := loonALPN(p); alpn != "" {
		parts = append(parts, `alpn="`+loonALPNReplacer.Replace(alpn)+`"`)
	}
	return parts
}

// appendLoonTLSCertPins 追加证书钉：tls-cert-sha256 取官方 tls-fingerprint，
// 缺失时回退 Clash/Mihomo 常用的 fingerprint；tls-pubkey-sha256 同名读取。
func appendLoonTLSCertPins(parts []string, p model.Proxy) []string {
	fingerprint := p.GetString("tls-fingerprint")
	if fingerprint == "" {
		fingerprint = p.GetString("fingerprint")
	}
	if fingerprint != "" {
		parts = append(parts, "tls-cert-sha256="+sanitizeLineValue(fingerprint))
	}
	if pubkey := p.GetString("tls-pubkey-sha256"); pubkey != "" {
		parts = append(parts, "tls-pubkey-sha256="+sanitizeLineValue(pubkey))
	}
	return parts
}

// jsTruthy 对应 JS 对常见标量的真值语义（aead、udp-over-tcp 官方条件用）。
// nil/空串/false/数值 0/NaN 为假，其余标量与非空对象为真。
func jsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0 && x == x
	case float32:
		return x != 0 && x == x
	}
	if s := numericString(v); s != "" {
		f, err := strconv.ParseFloat(s, 64)
		return err != nil || f != 0
	}
	return true
}

func appendLoonCommon(parts []string, p model.Proxy) []string {
	parts = appendLoonL4Flags(parts, p)
	if p.Get("tls") == true {
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-name="+sanitizeLineValue(sni))
		}
	}
	return parts
}

// loonVmessSecurity 把节点 cipher 归一成 Loon 的 VMess security 写法。
// Loon 官方取值是 auto / aes-128-gcm / chacha20-ietf-poly1305 / none：
// 内部规范名 chacha20-poly1305 要换成 chacha20-ietf-poly1305，zero 与未知值回退 auto。
func loonVmessSecurity(p model.Proxy) string {
	switch c := vmessSecurity(p); c {
	case "zero":
		return "auto"
	case "chacha20-poly1305":
		return "chacha20-ietf-poly1305"
	default:
		return c
	}
}

// loonTLSProfile 对应官方 getLoonTlsProfile：显式 _loon_tls_profile 命中白名单
// 优先，否则按 client-fingerprint 映射；x25519mlkem768 的 reality 强制最新指纹。
func loonTLSProfile(p model.Proxy) string {
	switch v := strings.TrimSpace(p.GetString("_loon_tls_profile")); v {
	case "global", "default", "safari-ios18", "safari-ios-26", "chrome", "chrome147":
		return v
	}
	fp := strings.TrimSpace(p.GetString("client-fingerprint"))
	if ro, ok := p.Get("reality-opts").(map[string]any); ok && ro["support-x25519mlkem768"] != nil {
		if fp == "safari" || fp == "ios" {
			return "safari-ios-26"
		}
		return "chrome147"
	}
	switch fp {
	case "chrome":
		return "chrome"
	case "safari", "ios":
		return "safari-ios18"
	}
	return ""
}

// loonALPNReplacer 清理 alpn 里的双引号与换行（官方 loon.js 输出时同样处理）。
// strings.Replacer 无状态且并发安全，提到包级只构造一次。
var loonALPNReplacer = strings.NewReplacer("\"", "", "\r", "", "\n", "")

// loonALPN 对应官方 getLoonAlpn：数组逐项 trim，字符串按逗号拆，
// 丢弃空项后用逗号连接。
func loonALPN(p model.Proxy) string {
	var values []string
	switch v := p.Get("alpn").(type) {
	case []string:
		values = v
	case []any:
		for _, e := range v {
			values = append(values, fmt.Sprint(e))
		}
	case string:
		values = strings.Split(v, ",")
	}
	out := make([]string, 0, len(values))
	for _, s := range values {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, ",")
}

// loonIPMode 按官方 loon.js 的 ipVersions 映射输出 ip-mode；
// 未知值原样保留，字段缺失/null 不输出。
func loonIPMode(p model.Proxy) string {
	v := p.Get("ip-version")
	if v == nil {
		return ""
	}
	switch s := fmt.Sprint(v); s {
	case "dual":
		return "dual"
	case "ipv4":
		return "v4-only"
	case "ipv6":
		return "v6-only"
	case "ipv4-prefer":
		return "prefer-v4"
	case "ipv6-prefer":
		return "prefer-v6"
	default:
		return s
	}
}

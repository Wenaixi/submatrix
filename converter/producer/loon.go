package producer

import (
	"log/slog"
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
		return name + " = " + strings.Join(parts, ","), true

	case "trojan":
		parts := []string{"Trojan", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sanitizeLineValue(sni))
		}
		if p.Get("skip-cert-verify") == true {
			parts = append(parts, "skip-cert-verify=true")
		}
		return name + " = " + strings.Join(parts, ","), true

	case "vmess":
		parts := []string{"vmess", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(cipherOf(p)), sanitizeLineValue(p.GetString("uuid"))}
		if p.Get("tls") == true {
			parts = append(parts, "over-tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "tls-name="+sanitizeLineValue(sni))
			}
		}
		if networkOf(p) == "ws" {
			parts = append(parts, "transport=ws")
			if path := pathOf(p); path != "" {
				parts = append(parts, "path="+sanitizeLineValue(path))
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "host="+sanitizeLineValue(host))
			}
		}
		return name + " = " + strings.Join(parts, ","), true

	case "vless":
		parts := []string{"VLESS", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(p.GetString("uuid"))}
		if p.Get("tls") == true {
			parts = append(parts, "over-tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "tls-name="+sanitizeLineValue(sni))
			}
		}
		// vless 的 ws 传输此前完全没处理，vless+ws 节点被降级成裸 TCP。
		if networkOf(p) == "ws" {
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
		return name + " = " + strings.Join(parts, ","), true

	case "hysteria2":
		parts := []string{"Hysteria2", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-name="+sanitizeLineValue(sni))
		}
		return name + " = " + strings.Join(parts, ","), true

	case "http", "socks5":
		typ := "HTTP"
		if p.Type() == "socks5" {
			typ = "Socks5"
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
		return name + " = " + strings.Join(parts, ","), true

	default:
		return "", false
	}
}

func appendLoonCommon(parts []string, p model.Proxy) []string {
	if p.Get("udp") == true {
		parts = append(parts, "udp=true")
	}
	if p.Get("tfo") == true {
		parts = append(parts, "fast-open=true")
	}
	if p.Get("tls") == true {
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-name="+sanitizeLineValue(sni))
		}
	}
	return parts
}

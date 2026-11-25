package producer

import (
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
	supported := map[string]bool{
		"ss": true, "ssr": true, "snell": true, "trojan": true, "vmess": true,
		"vless": true, "http": true, "socks5": true, "wireguard": true,
		"tailscale": true, "hysteria2": true,
	}

	var b strings.Builder
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			continue
		}
		line, ok := loonLine(p)
		if !ok {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return []byte(b.String()), nil
}

// loonLine 把单个节点转成 Loon 的一行配置。
func loonLine(p model.Proxy) (string, bool) {
	name := p.Name()
	if name == "" {
		name = p.Server()
	}

	switch strings.ToLower(p.Type()) {
	case "ss":
		parts := []string{"Shadowsocks", p.Server(), itoa(p.Port()), cipherOf(p), p.GetString("password")}
		parts = appendLoonCommon(parts, p)
		return name + " = " + strings.Join(parts, ","), true

	case "ssr":
		parts := []string{"ShadowsocksR", p.Server(), itoa(p.Port()), cipherOf(p), p.GetString("password")}
		if proto := p.GetString("protocol"); proto != "" {
			parts = append(parts, "protocol="+proto)
		}
		if obfs := p.GetString("obfs"); obfs != "" {
			parts = append(parts, "obfs="+obfs)
		}
		return name + " = " + strings.Join(parts, ","), true

	case "trojan":
		parts := []string{"Trojan", p.Server(), itoa(p.Port()), p.GetString("password")}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sni)
		}
		if p.Get("skip-cert-verify") == true {
			parts = append(parts, "skip-cert-verify=true")
		}
		return name + " = " + strings.Join(parts, ","), true

	case "vmess":
		parts := []string{"vmess", p.Server(), itoa(p.Port()), cipherOf(p), p.GetString("uuid")}
		if p.Get("tls") == true {
			parts = append(parts, "over-tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "tls-name="+sni)
			}
		}
		if networkOf(p) == "ws" {
			parts = append(parts, "transport=ws")
			if path := pathOf(p); path != "" {
				parts = append(parts, "path="+path)
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "host="+host)
			}
		}
		return name + " = " + strings.Join(parts, ","), true

	case "vless":
		parts := []string{"VLESS", p.Server(), itoa(p.Port()), p.GetString("uuid")}
		if p.Get("tls") == true {
			parts = append(parts, "over-tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "tls-name="+sni)
			}
		}
		if flow := p.GetString("flow"); flow != "" {
			parts = append(parts, "flow="+flow)
		}
		return name + " = " + strings.Join(parts, ","), true

	case "hysteria2":
		parts := []string{"Hysteria2", p.Server(), itoa(p.Port()), p.GetString("password")}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "tls-name="+sni)
		}
		return name + " = " + strings.Join(parts, ","), true

	case "http", "socks5":
		typ := "HTTP"
		if p.Type() == "socks5" {
			typ = "Socks5"
		}
		parts := []string{typ, p.Server(), itoa(p.Port())}
		if user := p.GetString("username"); user != "" {
			parts = append(parts, user)
		}
		if pass := p.GetString("password"); pass != "" {
			parts = append(parts, pass)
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
			parts = append(parts, "tls-name="+sni)
		}
	}
	return parts
}

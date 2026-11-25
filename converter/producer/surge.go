package producer

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceSurge 输出 Surge 配置。
//
// Surge 的节点是行式格式，每行形如：
//
//	名称 = 类型, host, port, key=value, key=value
//
// 与 Clash 体系的差别主要在字段名映射（cipher -> encrypt-method 等）。
func produceSurge(ps []model.Proxy, opts Options) ([]byte, error) {
	supported := map[string]bool{
		"ss": true, "vmess": true, "trojan": true, "http": true,
		"socks5": true, "snell": true, "vless": true, "hysteria2": true,
		"tuic": true, "wireguard": true, "anytls": true,
	}

	var b strings.Builder
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			continue
		}
		line, ok := surgeLine(p)
		if !ok {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return []byte(b.String()), nil
}

// surgeLine 把单个节点转成 Surge 的一行配置。
func surgeLine(p model.Proxy) (string, bool) {
	name := p.Name()
	if name == "" {
		name = fmt.Sprintf("%s:%d", p.Server(), p.Port())
	}

	switch strings.ToLower(p.Type()) {
	case "ss":
		parts := []string{
			"ss", p.Server(), itoa(p.Port()),
			"encrypt-method=" + cipherOf(p),
			"password=" + p.GetString("password"),
		}
		parts = appendCommonSurge(parts, p)
		return name + " = " + strings.Join(parts, ", "), true

	case "trojan":
		parts := []string{"trojan", p.Server(), itoa(p.Port()), "password=" + p.GetString("password")}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sni)
		}
		if p.Get("skip-cert-verify") == true {
			parts = append(parts, "skip-cert-verify=true")
		}
		return name + " = " + strings.Join(parts, ", "), true

	case "vmess":
		parts := []string{
			"vmess", p.Server(), itoa(p.Port()),
			"username=" + p.GetString("uuid"),
		}
		if p.Get("tls") == true {
			parts = append(parts, "tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "sni="+sni)
			}
		}
		if n := networkOf(p); n == "ws" {
			parts = append(parts, "ws=true")
			if path := pathOf(p); path != "" {
				parts = append(parts, "ws-path="+path)
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "ws-headers=Host:"+host)
			}
		}
		return name + " = " + strings.Join(parts, ", "), true

	case "vless":
		parts := []string{"vless", p.Server(), itoa(p.Port()), "username=" + p.GetString("uuid")}
		if p.Get("tls") == true {
			parts = append(parts, "tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "sni="+sni)
			}
		}
		if flow := p.GetString("flow"); flow != "" {
			parts = append(parts, "flow="+flow)
		}
		return name + " = " + strings.Join(parts, ", "), true

	case "hysteria2":
		parts := []string{"hysteria2", p.Server(), itoa(p.Port()), "password=" + p.GetString("password")}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sni)
		}
		return name + " = " + strings.Join(parts, ", "), true

	case "http", "socks5":
		typ := p.Type()
		parts := []string{typ, p.Server(), itoa(p.Port())}
		if user := p.GetString("username"); user != "" {
			parts = append(parts, "username="+url.PathEscape(user))
		}
		if pass := p.GetString("password"); pass != "" {
			parts = append(parts, "password="+url.PathEscape(pass))
		}
		return name + " = " + strings.Join(parts, ", "), true

	default:
		return "", false
	}
}

func appendCommonSurge(parts []string, p model.Proxy) []string {
	if p.Get("udp") == true {
		parts = append(parts, "udp-relay=true")
	}
	if p.Get("tfo") == true {
		parts = append(parts, "tfo=true")
	}
	if p.Get("tls") == true {
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sni)
		}
	}
	if p.Get("skip-cert-verify") == true {
		parts = append(parts, "skip-cert-verify=true")
	}
	return parts
}

func cipherOf(p model.Proxy) string {
	if c := p.GetString("cipher"); c != "" {
		return c
	}
	return p.GetString("method")
}

func sniOf(p model.Proxy) string {
	if s := p.GetString("sni"); s != "" {
		return s
	}
	return p.GetString("servername")
}

func itoa(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprint(n)
}

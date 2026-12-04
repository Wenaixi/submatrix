package producer

import (
	"fmt"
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
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			continue
		}
		line, ok := qxLine(p)
		if !ok {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return []byte(b.String()), nil
}

// qxLine 把单个节点转成 QX 的一行配置。
func qxLine(p model.Proxy) (string, bool) {
	hostPort := fmt.Sprintf("%s:%d", sanitizeLineValue(p.Server()), p.Port())

	var parts []string
	switch strings.ToLower(p.Type()) {
	case "ss":
		parts = []string{"shadowsocks=" + hostPort, "method=" + sanitizeLineValue(cipherOf(p)), "password=" + sanitizeLineValue(p.GetString("password"))}

	case "ssr":
		parts = []string{"shadowsocks=" + hostPort,
			"method=" + sanitizeLineValue(cipherOf(p)), "password=" + sanitizeLineValue(p.GetString("password"))}
		if proto := p.GetString("protocol"); proto != "" {
			parts = append(parts, "protocol="+proto)
		}
		if obfs := p.GetString("obfs"); obfs != "" {
			parts = append(parts, "obfs="+obfs)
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
		if p.Get("tls") == true {
			parts = append(parts, "obfs=over-tls")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "tls-host="+sanitizeLineValue(sni))
			}
		}
		if networkOf(p) == "ws" {
			parts = append(parts, "obfs=ws")
			if path := pathOf(p); path != "" {
				parts = append(parts, "obfs-uri="+sanitizeLineValue(path))
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "obfs-host="+sanitizeLineValue(host))
			}
		}

	case "vless":
		parts = []string{"vless=" + hostPort, "method=none", "password=" + sanitizeLineValue(p.GetString("uuid"))}
		if p.Get("tls") == true {
			parts = append(parts, "obfs=over-tls")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "tls-host="+sanitizeLineValue(sni))
			}
		}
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

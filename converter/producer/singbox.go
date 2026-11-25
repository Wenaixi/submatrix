package producer

import (
	"encoding/json"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceSingBox 输出 sing-box 的 outbounds 数组。
//
// 字段映射按 sing-box 的 outbound 结构：
//
//	ss      -> shadowsocks（cipher 改名 method）
//	vmess   -> vmess
//	vless   -> vless
//	trojan  -> trojan
//	hysteria2 -> hysteria2
//	tuic    -> tuic
//
// tls 相关字段统一收进 tls 对象；传输层收进 transport 对象。
func produceSingBox(ps []model.Proxy, opts Options) ([]byte, error) {
	outs := make([]map[string]any, 0, len(ps))
	for _, p := range ps {
		ob, ok := toSingBoxOutbound(p)
		if !ok {
			// 不支持的协议跳过，而不是让整份配置失败
			continue
		}
		outs = append(outs, ob)
	}
	if !opts.Internal || opts.DeleteUnderscoreFields {
		for _, ob := range outs {
			stripUnderscoreAndNil(ob)
		}
	}
	doc := map[string]any{"outbounds": outs}
	return json.MarshalIndent(doc, "", "  ")
}

// toSingBoxOutbound 把单个节点转成 sing-box outbound。
func toSingBoxOutbound(p model.Proxy) (map[string]any, bool) {
	var stype string
	switch strings.ToLower(p.Type()) {
	case "ss":
		stype = "shadowsocks"
	case "vmess", "vless", "trojan", "hysteria2", "tuic", "anytls":
		stype = strings.ToLower(p.Type())
	case "ssr", "hysteria", "socks5", "http":
		// P1 阶段补齐；当前跳过避免产出非法配置
		return nil, false
	default:
		return nil, false
	}

	ob := map[string]any{
		"type":        stype,
		"tag":         p.Name(),
		"server":      p.Server(),
		"server_port": p.Port(),
	}

	switch strings.ToLower(p.Type()) {
	case "ss":
		cipher := p.GetString("cipher")
		if cipher == "" {
			cipher = p.GetString("method")
		}
		ob["method"] = cipher
		ob["password"] = p.GetString("password")
	case "vmess":
		ob["uuid"] = p.GetString("uuid")
		ob["security"] = "auto"
		ob["alter_id"] = p.Get("alterId")
	case "vless":
		ob["uuid"] = p.GetString("uuid")
		if flow := p.GetString("flow"); flow != "" {
			ob["flow"] = flow
		}
	case "trojan", "hysteria2", "anytls":
		ob["password"] = p.GetString("password")
	case "tuic":
		ob["uuid"] = p.GetString("uuid")
		ob["password"] = p.GetString("password")
	}

	// TLS 对象
	if tls := buildSingBoxTLS(p); tls != nil {
		ob["tls"] = tls
	}
	// 传输层对象
	if tr := buildSingBoxTransport(p); tr != nil {
		ob["transport"] = tr
	}
	return ob, true
}

func buildSingBoxTLS(p model.Proxy) map[string]any {
	if p.Get("tls") != true {
		return nil
	}
	tls := map[string]any{"enabled": true}
	if sni := p.GetString("servername"); sni != "" {
		tls["server_name"] = sni
	} else if sni := p.GetString("sni"); sni != "" {
		tls["server_name"] = sni
	}
	if p.Get("skip-cert-verify") == true {
		tls["insecure"] = true
	}
	if alpn := p.Get("alpn"); alpn != nil {
		tls["alpn"] = alpn
	}
	if fp := p.GetString("client-fingerprint"); fp != "" {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
	}
	return tls
}

func buildSingBoxTransport(p model.Proxy) map[string]any {
	switch networkOf(p) {
	case "ws":
		tr := map[string]any{"type": "ws"}
		if path := pathOf(p); path != "" {
			tr["path"] = path
		}
		if host := hostOf(p); host != "" {
			tr["headers"] = map[string]any{"Host": host}
		}
		return tr
	case "grpc":
		tr := map[string]any{"type": "grpc"}
		if svc := pathOf(p); svc != "" {
			tr["service_name"] = svc
		}
		return tr
	case "h2":
		tr := map[string]any{"type": "http"}
		if path := pathOf(p); path != "" {
			tr["path"] = path
		}
		if host := hostOf(p); host != "" {
			tr["host"] = []any{host}
		}
		return tr
	default:
		return nil
	}
}

// stripUnderscoreAndNil 递归删除 _ 前缀字段与 nil 值。
func stripUnderscoreAndNil(m map[string]any) {
	for k, v := range m {
		if v == nil || strings.HasPrefix(k, "_") {
			delete(m, k)
			continue
		}
		if child, ok := v.(map[string]any); ok {
			stripUnderscoreAndNil(child)
		}
	}
}

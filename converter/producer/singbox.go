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
	case "trojan", "anytls":
		ob["password"] = p.GetString("password")
	case "hysteria2":
		ob["password"] = p.GetString("password")
		// 【修复 2026-12-04】hysteria2 的 obfs 此前完全没输出，
		// 带 salamander 混淆的节点转成 sing-box 后连不上（服务端期望混淆握手）。
		// sing-box 的字段形态是 obfs: {type, password}，与我们的平铺
		// obfs / obfs-password 不同，需要重排。
		if obfsType := p.GetString("obfs"); obfsType != "" {
			obfs := map[string]any{"type": obfsType}
			if pw := p.GetString("obfs-password"); pw != "" {
				obfs["password"] = pw
			}
			ob["obfs"] = obfs
		}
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
	// 【修复 2026-12-04】hysteria2 / tuic / anytls 协议本身就强制 TLS，
	// 节点数据里通常没有 `tls: true`（解析层不写该字段）。
	// 原先一律以 `p.Get("tls") != true` 返回 nil，这三种协议产出的 outbound
	// 完全没有 tls 对象，sing-box 会拒绝连接——是功能性缺陷而非格式瑕疵。
	tlsImplied := map[string]bool{"hysteria2": true, "tuic": true, "anytls": true}
	if p.Get("tls") != true && !tlsImplied[strings.ToLower(p.Type())] {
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
	// reality：sing-box 用 tls.reality 子对象承载。
	// 解析层产出 `reality-opts: {public-key, short-id}`，这里按字段存在性输出，
	// 不额外判断 security 是否为 reality——字段在就说明节点确实是 reality。
	if ro, ok := p.Get("reality-opts").(map[string]any); ok {
		reality := map[string]any{"enabled": true}
		if pbk, ok := ro["public-key"].(string); ok && pbk != "" {
			reality["public_key"] = pbk
		}
		if sid, ok := ro["short-id"].(string); ok && sid != "" {
			reality["short_id"] = sid
		}
		tls["reality"] = reality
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
	// 【修复 2026-12-04】httpupgrade 此前落进 default 返回 nil，
	// 节点被静默降级成裸 TCP——服务端期望 upgrade 握手，必然连不上。
	case "httpupgrade":
		tr := map[string]any{"type": "httpupgrade"}
		if path := pathOf(p); path != "" {
			tr["path"] = path
		}
		if host := hostOf(p); host != "" {
			tr["host"] = host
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

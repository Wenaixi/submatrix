package producer

import (
	"encoding/json"
	"log/slog"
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
	skipped := 0
	for _, p := range ps {
		if normalizedServer(p) == "" || !p.ValidPort() || realityShortIDInvalid(p) || invalidPluginOptsTLS(p) {
			skipped++
			continue
		}
		ob, ok := toSingBoxOutbound(p)
		if !ok {
			skipped++
			continue
		}
		outs = append(outs, ob)
	}
	if skipped > 0 {
		slog.Warn("节点无法被 sing-box 如实表达，已跳过", "数量", skipped)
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
	case "vmess", "vless", "trojan", "hysteria2", "tuic", "anytls", "http":
		stype = strings.ToLower(p.Type())
	case "socks5":
		// sing-box 的 outbound type 名是 socks，不是 socks5
		stype = "socks"
	case "ssr", "hysteria":
		// sing-box 无对应 outbound 类型，整条跳过（由 produceSingBox 统一计数告警）
		return nil, false
	default:
		return nil, false
	}

	ob := map[string]any{
		"type":        stype,
		"tag":         p.Name(),
		"server":      normalizedServer(p),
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
		// plugin 纯空白 TrimSpace 后为空按「无插件裸 ss」处理（既有语义：视为无混淆、正常输出），不计入跳过。
		if plugin := strings.TrimSpace(p.GetString("plugin")); plugin != "" {
			lower := strings.ToLower(plugin)
			optsMap, known := pluginOptsMap(p)
			// path 按分支收窄：obfs 不查 path，仅 v2ray-plugin 分支内查。
			if !known || pluginValueWrongType(optsMap, "mode", "host", "tls") {
				return nil, false
			}
			optStr := func(key string) string {
				if optsMap == nil {
					return ""
				}
				v, _ := optsMap[key].(string)
				return v
			}
			switch lower {
			case "obfs", "simple-obfs":
				mode := strings.ToLower(strings.TrimSpace(optStr("mode")))
				if mode == "" {
					mode = "http"
				}
				if mode != "http" && mode != "tls" {
					return nil, false
				}
				ob["plugin"] = "obfs-local"
				po := "obfs=" + mode
				if host := optStr("host"); host != "" {
					if !validPluginField(host) {
						return nil, false
					}
					po += ";obfs-host=" + host
				}
				// sing-box plugin_opts 是字符串（如 "obfs=tls;obfs-host=x"），不是对象
				ob["plugin_opts"] = po
			case "v2ray-plugin":
				if pluginValueWrongType(optsMap, "path", "tls") {
					return nil, false
				}
				if m := strings.ToLower(strings.TrimSpace(optStr("mode"))); m != "" && m != "websocket" {
					return nil, false
				}
				ob["plugin"] = "v2ray-plugin"
				po := "mode=websocket"
				if host := optStr("host"); host != "" {
					if !validPluginField(host) {
						return nil, false
					}
					po += ";host=" + host
				}
				if path := optStr("path"); path != "" {
					if !validPluginField(path) {
						return nil, false
					}
					po += ";path=" + path
				}
				if optsMap != nil {
					if tlsV, ok := optsMap["tls"].(bool); ok && tlsV {
						po += ";tls"
					}
				}
				ob["plugin_opts"] = po
			default:
				return nil, false
			}
		}
	case "vmess":
		ob["uuid"] = p.GetString("uuid")
		ob["security"] = "auto"
		// alterId 已由 NormalizeNode 归一成 int 或省略；nil 时不写 null，
		// sing-box 的 alter_id 是整数，缺省即 0。
		if aid := p.Get("alterId"); aid != nil {
			ob["alter_id"] = aid
		}
	case "vless":
		ob["uuid"] = p.GetString("uuid")
		if flow := p.GetString("flow"); flow != "" {
			ob["flow"] = flow
		}
	case "trojan", "anytls":
		ob["password"] = p.GetString("password")
	case "http", "socks5":
		if u := p.GetString("username"); u != "" {
			ob["username"] = u
		}
		if pw := p.GetString("password"); pw != "" {
			ob["password"] = pw
		}
	case "hysteria2":
		ob["password"] = p.GetString("password")
		// 【修复 2026-12-04】hysteria2 的 obfs 此前完全没输出，
		// 带 salamander 混淆的节点转成 sing-box 后连不上（服务端期望混淆握手）。
		// sing-box 的字段形态是 obfs: {type, password}，与我们的平铺
		// obfs / obfs-password 不同，需要重排。
		// sing-box 只认 salamander / gecko（option/hysteria2.go 的 enum）。
		// 其它混淆类型透传会让 sing-box 启动即 FATAL，整条跳过并由
		// produceSingBox 统一计数告警。
		if obfsType := strings.ToLower(strings.TrimSpace(p.GetString("obfs"))); obfsType != "" {
			if obfsType != "salamander" && obfsType != "gecko" {
				return nil, false
			}
			obfs := map[string]any{"type": obfsType}
			if pw := p.GetString("obfs-password"); pw != "" {
				obfs["password"] = pw
			}
			ob["obfs"] = obfs
		}
	case "tuic":
		// TUIC v4 只有 token、没有 uuid；sing-box 的 tuic outbound 只认
		// uuid/password（option/tuic.go 无 token 字段），写空 uuid 会被判
		// invalid uuid。整条跳过并由 produceSingBox 统一计数告警。
		uuid := strings.TrimSpace(p.GetString("uuid"))
		if uuid == "" {
			return nil, false
		}
		ob["uuid"] = uuid
		ob["password"] = p.GetString("password")
	}

	// REALITY 缺 public-key 整条跳过（r8saveconv-1，对齐 uri.go 的 vlessToURI）：
	// 不得降级成只有 enabled:true 的 reality 对象——语法合法但连不上且无线索。
	// 返回 false 由 produceSingBox 统一计数告警。
	if hasReality(p) && (realityPublicKey(p) == "" || realityShortIDInvalid(p)) {
		return nil, false
	}

	// TLS 对象
	if tls := buildSingBoxTLS(p); tls != nil {
		ob["tls"] = tls
	}
	// 传输层对象。buildSingBoxTransport 只覆盖它能如实表达的协议；
	// 其余（xhttp / http 等）若照常输出，节点会变成没有任何传输信息的裸 TCP，
	// 客户端必然连不上且日志无线索。宁可整条跳过，由 produceSingBox 统一计数告警。
	if tr := buildSingBoxTransport(p); tr != nil {
		ob["transport"] = tr
	} else if n := strings.ToLower(networkOf(p)); n != "" && n != "tcp" {
		return nil, false
	}
	return ob, true
}

// singBoxUTLSFingerprints 是 sing-box 1.14.10 实际接受的 uTLS 指纹名。
//
// 来源：sing-box 源码 common/tls/utls_client.go 的 uTLSClientHelloID switch
// （option/tls.go 的 Fingerprint enum 是同一份名单）。名单之外的值会让
// sing-box 启动即 FATAL（unknown uTLS fingerprint），绝不能原样透传。
var singBoxUTLSFingerprints = map[string]struct{}{
	"chrome": {}, "firefox": {}, "edge": {}, "safari": {}, "360": {},
	"qq": {}, "ios": {}, "android": {}, "random": {}, "randomized": {},
	"chrome_psk": {}, "chrome_psk_shuffle": {}, "chrome_padding_psk_shuffle": {},
	"chrome_pq": {}, "chrome_pq_psk": {},
}

// singBoxUTLSFingerprint 归一化 uTLS 指纹，不在支持集内返回空串。
func singBoxUTLSFingerprint(raw string) string {
	fp := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := singBoxUTLSFingerprints[fp]; !ok {
		return ""
	}
	return fp
}

func buildSingBoxTLS(p model.Proxy) map[string]any {
	// 【修复 2026-12-04】hysteria2 / tuic / anytls 协议本身就强制 TLS，
	// 节点数据里通常没有 `tls: true`（解析层不写该字段）。
	// 原先一律以 `p.Get("tls") != true` 返回 nil，这三种协议产出的 outbound
	// 完全没有 tls 对象，sing-box 会拒绝连接——是功能性缺陷而非格式瑕疵。
	tlsImplied := map[string]bool{"hysteria2": true, "tuic": true, "anytls": true}
	// reality-opts 存在同样隐含 TLS：解析层只在 security == "tls" 时补 tls 字段，
	// reality 节点常常没有 tls:true。缺 tls 时不能静默降级成明文 outbound。
	if p.Get("tls") != true && !tlsImplied[strings.ToLower(p.Type())] && !hasReality(p) {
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
	reality := p.Get("reality-opts") != nil
	rawFP := strings.TrimSpace(p.GetString("client-fingerprint"))
	knownFP := singBoxUTLSFingerprint(rawFP)
	fp := knownFP
	if fp == "" && reality {
		// REALITY 客户端强制 uTLS（common/tls/reality_client.go 在 utls 未启用时
		// 直接报错），因此无论用户是否配置指纹都必须写出 utls；缺省/未知一律
		// 回退到 sing-box 的安全默认 chrome。
		fp = "chrome"
	}
	if rawFP != "" && knownFP == "" {
		slog.Warn("uTLS 指纹不在 sing-box 支持集内", "节点", p.Name(), "指纹", rawFP, "实际输出", fp)
	}
	if fp != "" {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
	}
	// reality：sing-box 用 tls.reality 子对象承载。
	// 解析层产出 `reality-opts: {public-key, short-id}`，这里按字段存在性输出，
	// 不额外判断 security 是否为 reality——字段在就说明节点确实是 reality。
	// 复用 realityOptString 双形态取值，map[string]string 合法 pbk 同样写出
	// public_key，不得丢 key 降级普通 TLS。
	// 注意：sing-box 的 reality 选项没有 spider_x 字段（option/tls.go 严格解码），
	// 写出即 unknown field FATAL，故不再输出；URI 侧的 spx 另行保留。
	if reality {
		realityObj := map[string]any{"enabled": true}
		if pbk := realityOptString(p, "public-key"); pbk != "" {
			realityObj["public_key"] = pbk
		}
		if sid := realityOptString(p, "short-id"); sid != "" {
			realityObj["short_id"] = sid
		}
		tls["reality"] = realityObj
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

// normalizeValueForOutput 归一 map[string]string/[]map 等切片形态到 map[string]any（S3 同型缺口）。
func normalizeValueForOutput(v any) any {
	switch val := v.(type) {
	case map[string]string:
		out := make(map[string]any, len(val))
		for k, inner := range val {
			out[k] = normalizeValueForOutput(inner)
		}
		return out
	case []any:
		// []any 内的异型 map 元素（如 map[string]string）须递归归一，否则 strip 时透传 _ 键。
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = normalizeValueForOutput(e)
		}
		return out
	case []map[string]any:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = normalizeValueForOutput(e)
		}
		return out
	case []map[string]string:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = normalizeValueForOutput(e)
		}
		return out
	case []string:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = e
		}
		return out
	default:
		return v
	}
}

// stripUnderscoreAndNil 递归删除 _ 前缀字段与 nil 值（先归一异型 map/slice 再递归）。
func stripUnderscoreAndNil(m map[string]any) {
	for k, v := range m {
		if v == nil || strings.HasPrefix(k, "_") {
			delete(m, k)
			continue
		}
		v = normalizeValueForOutput(v)
		m[k] = v
		if child, ok := v.(map[string]any); ok {
			stripUnderscoreAndNil(child)
		}
		if list, ok := v.([]any); ok {
			for _, e := range list {
				if em, ok := e.(map[string]any); ok {
					stripUnderscoreAndNil(em)
				}
			}
		}
	}
}

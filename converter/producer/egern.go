package producer

import (
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceEgern 输出 Egern 配置。
//
// Egern 的节点不是行式文本，而是 YAML 对象列表：每个列表项是以协议名为键的
// map（官方 egern.js 在唯一返回点构造 {[协议]: {...}}，再由 utils.js 的
// produceProxyListOutput 拼成 `proxies:` + `- <协议>: {...}`）。字段名也是
// Egern 自己的（skip_tls_verify / udp_relay / user_id / auth），与 mihomo、
// Surge 都不同，因此不能复用 surgeLine。
func produceEgern(ps []model.Proxy, opts Options) ([]byte, error) {
	list := make([]map[string]any, 0, len(ps))
	skipped := 0
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if normalizedServer(p) == "" || !p.ValidPort() || realityShortIDInvalid(p) || invalidPluginOptsTLS(p) {
			skipped++
			continue
		}
		// Egern 有 reality 字段，也支持 hysteria2 的 salamander 混淆，
		// 不能套用行式格式的 lineSkipReason；只有确实无法表达的才整跳。
		if egernSkipReason(p) != "" {
			skipped++
			continue
		}
		// vmess/vless 的传输层若没有 Egern 能表达的形态，宁可跳过也不写成裸 TCP。
		if (t == "vmess" || t == "vless") && !egernTransportSupported(p) {
			skipped++
			continue
		}
		// 先走 mihomo 的字段清理：_ 前缀内部字段与非布尔 tls 都不会漏进产物。
		m := sanitizeMihomoProxy(p.ToMap(), opts)
		obj, ok := egernProxyObject(p, m)
		if !ok {
			skipped++
			continue
		}
		list = append(list, obj)
	}
	if skipped > 0 {
		slog.Warn("节点无法被 Egern 如实表达，已跳过", "数量", skipped)
	}
	return yaml.Marshal(map[string]any{"proxies": list})
}

// egernProxyObject 把一个节点映射成 Egern 的「协议名为键」的对象。
//
// 字段名与结构对齐官方 egern.js：对象内部不再带 type（协议名就是外层键），
// TLS 参数用 sni / skip_tls_verify，vmess/vless 的传输层收进 transport。
// 返回 false 表示协议没有如实映射，调用方整条跳过。
func egernProxyObject(p model.Proxy, m map[string]any) (map[string]any, bool) {
	t := strings.ToLower(p.Type())
	obj := map[string]any{
		"name":   p.Name(),
		"server": normalizedServer(p),
		"port":   p.Port(),
	}

	suppressUDPRelay := false
	var key string
	switch t {
	case "ss":
		key = "shadowsocks"
		obj["method"] = egernSSMethod(cipherOf(p))
		obj["password"] = p.GetString("password")
		if obfs, ok := parseSSObfs(p); ok && obfs.mode != "" {
			obj["obfs"] = obfs.mode
			if obfs.host != "" {
				obj["obfs_host"] = obfs.host
			}
			if opts, known := pluginOptsMap(p); known && opts != nil {
				if path, ok := opts["path"].(string); ok && path != "" {
					obj["obfs_uri"] = path
				}
			}
		}
	case "ssr":
		key = "shadowsocksr"
		obj["method"] = cipherOf(p)
		obj["password"] = p.GetString("password")
		egernCopyString(obj, "protocol", p.GetString("protocol"))
		egernCopyString(obj, "protocol_param", p.GetString("protocol-param"))
		egernCopyString(obj, "obfs", p.GetString("obfs"))
		egernCopyString(obj, "obfs_param", p.GetString("obfs-param"))
	case "vmess":
		key = "vmess"
		obj["user_id"] = p.GetString("uuid")
		obj["security"] = vmessSecurity(p)
		if egernVmessLegacy(p) {
			obj["legacy"] = true
		}
		if tr := egernTransport(p); tr != nil {
			obj["transport"] = tr
		}
	case "vless":
		key = "vless"
		obj["user_id"] = p.GetString("uuid")
		egernCopyString(obj, "security", p.GetString("cipher"))
		// 官方 egern.js:455-466 只在 tcp（或无 network）分支里给 flow 赋值，
		// ws / h2 / http / grpc 即使节点带了 flow 也不输出。
		if flow := p.GetString("flow"); flow != "" {
			if n := networkLower(p); n == "" || n == "tcp" {
				obj["flow"] = flow
			}
		}
		if tr := egernTransport(p); tr != nil {
			obj["transport"] = tr
		}
	case "trojan":
		key = "trojan"
		// 官方 egern.js:85-87 只接受 http / ws / tcp 传输。
		// 守卫与下方分支必须同口径（都走 networkLower），否则 network=WS / " WS "
		// 会被放行却丢掉 ws。
		network := networkLower(p)
		if network != "" && network != "tcp" && network != "ws" && network != "http" {
			return nil, false
		}
		obj["password"] = p.GetString("password")
		egernTLSOptions(obj, p, m)
		egernReality(obj, p)
		switch network {
		case "ws":
			obj["websocket"] = map[string]any{"path": pathOf(p), "host": hostOf(p)}
		case "http":
			// http 此前被守卫放行却什么都不写，节点静默降级为 TCP。
			// 复用 egernTransport 的 http1 分支（method / path / Host 来自 http-opts）。
			if tr := egernTransport(p); tr != nil {
				obj["transport"] = tr
			}
		}
	case "hysteria2":
		key = "hysteria2"
		obj["auth"] = p.GetString("password")
		// 官方 egern.js:248-255：up 存在时取第一段数字写进 bandwidth。
		if up := p.Get("up"); up != nil {
			if n, err := strconv.Atoi(fmt.Sprint(stashFirstDigits(up))); err == nil {
				obj["bandwidth"] = n
			}
		}
		egernTLSOptions(obj, p, m)
		if strings.EqualFold(p.GetString("obfs"), "salamander") {
			if pw := p.GetString("obfs-password"); pw != "" {
				obj["obfs"] = "salamander"
				obj["obfs_password"] = pw
			}
		}
		egernCopyAny(obj, "port_hopping", p.Get("ports"))
		egernCopyAny(obj, "port_hopping_interval", p.Get("hop-interval"))
	case "tuic":
		key = "tuic"
		// 官方 egern.js:98-100 拒绝带 token 的 tuic 节点。
		if p.GetString("token") != "" {
			return nil, false
		}
		obj["uuid"] = p.GetString("uuid")
		obj["password"] = p.GetString("password")
		obj["alpn"] = egernALPN(p)
		egernTLSOptions(obj, p, m)
		egernCopyAny(obj, "port_hopping", p.Get("ports"))
		egernCopyAny(obj, "port_hopping_interval", p.Get("hop-interval"))
	case "http", "https":
		key = "http"
		if m["tls"] == true || t == "https" {
			key = "https"
		}
		egernCopyString(obj, "username", p.GetString("username"))
		egernCopyString(obj, "password", p.GetString("password"))
		if headers, ok := egernHeaders(p); ok {
			obj["headers"] = headers
		}
		if key == "https" {
			egernTLSOptions(obj, p, m)
			egernReality(obj, p)
		}
	case "socks5":
		key = "socks5"
		if m["tls"] == true {
			key = "socks5_tls"
		}
		egernCopyString(obj, "username", p.GetString("username"))
		egernCopyString(obj, "password", p.GetString("password"))
		if key == "socks5_tls" {
			egernTLSOptions(obj, p, m)
			egernReality(obj, p)
		}
	case "anytls":
		// 官方 Egern 的 anytls 只支持 tcp 传输。
		if n := networkLower(p); n != "" && n != "tcp" {
			return nil, false
		}
		key = "anytls"
		obj["password"] = p.GetString("password")
		egernTLSOptions(obj, p, m)
		egernReality(obj, p)
	case "wireguard":
		key = "wireguard"
		// ponytail: 未移植官方 peers[0] 覆盖；输入统一为 mihomo 口径时字段都在顶层。
		if addr := egernWGAddress(p, "ipv4"); addr != "" {
			obj["local_ipv4"] = addr
		}
		if addr := egernWGAddress(p, "ipv6"); addr != "" {
			obj["local_ipv6"] = addr
		}
		egernCopyString(obj, "private_key", p.GetString("private-key"))
		egernCopyString(obj, "peer_public_key", p.GetString("public-key"))
		egernCopyString(obj, "preshared_key", egernFirstString(p, "preshared-key", "pre-shared-key"))
		if reserved := egernStringList(p.Get("reserved"), "/"); reserved != nil {
			obj["reserved"] = reserved
		}
		if dns := egernStringList(p.Get("dns"), ","); dns != nil {
			obj["dns_servers"] = dns
		}
		egernCopyAny(obj, "mtu", p.Get("mtu"))
		egernCopyAny(obj, "keepalive", p.Get("keepalive"))
	case "ssh":
		key = "ssh"
		egernCopyString(obj, "username", p.GetString("username"))
		egernCopyString(obj, "password", p.GetString("password"))
		egernCopyString(obj, "private_key", p.GetString("private-key"))
		egernCopyAny(obj, "host_keys", p.Get("host-key"))
	case "snell":
		key = "snell"
		ver, ok := egernSnellVersion(p.Get("version"))
		if !ok {
			return nil, false
		}
		egernCopyString(obj, "psk", p.GetString("psk"))
		if ver > 0 {
			obj["version"] = ver
		}
		// 官方：版本缺省或 >=3 才有 udp_relay；更老的版本即使写了 udp 也不输出。
		if ver > 0 && ver < 3 {
			suppressUDPRelay = true
		}
		obfs := p.GetString("obfs")
		if opts, ok := p.Get("obfs-opts").(map[string]any); ok {
			if v, ok := opts["mode"].(string); ok && v != "" {
				obfs = v
			}
			if h, ok := opts["host"].(string); ok && h != "" {
				obj["obfs_host"] = h
			}
		}
		egernCopyString(obj, "obfs", obfs)
		if _, has := obj["obfs_host"]; !has {
			egernCopyString(obj, "obfs_host", egernFirstString(p, "obfs-host", "obfs_host"))
		}
		egernCopyAny(obj, "reuse", p.Get("reuse"))
	default:
		return nil, false
	}

	if m["tfo"] == true {
		obj["tfo"] = true
	}
	// 官方 tuic 映射不写 udp_relay，其余支持 UDP 的协议照搬。
	if t != "tuic" && !suppressUDPRelay && m["udp"] == true {
		obj["udp_relay"] = true
	}
	for _, field := range []string{"prev_hop", "underlying-proxy", "dialer-proxy", "detour"} {
		if hop := p.GetString(field); hop != "" {
			obj["prev_hop"] = hop
			break
		}
	}
	return map[string]any{key: obj}, true
}

// egernTLSOptions 写 Egern 的 TLS 参数。官方在映射前统一做
// `if (tls && !sni) sni = server`，这里保持同一口径。
func egernTLSOptions(obj map[string]any, p model.Proxy, m map[string]any) {
	sni := sniOf(p)
	if sni == "" && m["tls"] == true {
		sni = normalizedServer(p)
	}
	if sni != "" {
		obj["sni"] = sni
	}
	if scv, ok := m["skip-cert-verify"].(bool); ok {
		obj["skip_tls_verify"] = scv
	}
}

// egernSkipReason 返回 Egern 无法如实表达该节点的原因；空串表示可以写。
//
// 与行式格式的 lineSkipReason 的区别只在于 Egern 的能力更强：它有 reality
// 字段，也认 hysteria2 的 salamander 混淆。ss 插件混淆等确实没有等价字段的
// 仍然整条跳过并计数，不降级成另一种协议。
func egernSkipReason(p model.Proxy) string {
	if normalizedServer(p) == "" {
		return "server为空"
	}
	if !p.ValidPort() {
		return "端口非法"
	}
	// reality-opts 存在但拿不到可用 public-key 时仍不可表达。
	if hasReality(p) && realityOptString(p, "public-key") == "" {
		return "REALITY 缺 public-key"
	}
	if _, ok := parseSSObfs(p); !ok {
		return "ss 插件混淆"
	}
	if strings.EqualFold(p.Type(), "hysteria2") && p.GetString("obfs") != "" {
		if !strings.EqualFold(p.GetString("obfs"), "salamander") || p.GetString("obfs-password") == "" {
			return "hysteria2 混淆"
		}
	}
	return ""
}

// egernReality 对应官方 getReality：只写非空的 public-key / short-id。
func egernReality(obj map[string]any, p model.Proxy) {
	if !hasReality(p) {
		return
	}
	reality := map[string]any{}
	if pk := realityOptString(p, "public-key"); pk != "" {
		reality["public_key"] = pk
	}
	if sid := realityOptString(p, "short-id"); sid != "" {
		reality["short_id"] = sid
	}
	if len(reality) > 0 {
		obj["reality"] = reality
	}
}

// egernHeaders 取 http/https 的 headers（官方 hasHeaders：非空对象才写）。
func egernHeaders(p model.Proxy) (map[string]any, bool) {
	switch h := p.Get("headers").(type) {
	case map[string]any:
		return h, len(h) > 0
	case map[string]string:
		out := make(map[string]any, len(h))
		for k, v := range h {
			out[k] = v
		}
		return out, len(out) > 0
	}
	return nil, false
}

// egernFirstString 返回第一个非空字符串字段。
func egernFirstString(p model.Proxy, keys ...string) string {
	for _, k := range keys {
		if v := p.GetString(k); v != "" {
			return v
		}
	}
	return ""
}

// egernStringList 对应官方对 reserved / dns 的处理：数组原样返回；
// 字符串按分隔符切开、去空白、丢空项；其它形态返回 nil。
func egernStringList(v any, sep string) []any {
	switch val := v.(type) {
	case []any:
		return val
	case []string:
		out := make([]any, 0, len(val))
		for _, s := range val {
			out = append(out, s)
		}
		return out
	case string:
		if strings.TrimSpace(val) == "" {
			return nil
		}
		parts := strings.Split(val, sep)
		out := make([]any, 0, len(parts))
		for _, part := range parts {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// egernWGAddress 对应官方 getWireGuardAddressWithCIDR：
// 地址（可带 /前缀长度）经 family 校验后，前缀取 ip-cidr/ipv6-cidr 覆盖，
// 其次地址自带值，最后默认 32/128。
func egernWGAddress(p model.Proxy, family string) string {
	addrKey, cidrKey, defaultCIDR, maxCIDR := "ip", "ip-cidr", 32, 32
	if family == "ipv6" {
		addrKey, cidrKey, defaultCIDR, maxCIDR = "ipv6", "ipv6-cidr", 128, 128
	}
	raw := strings.TrimSpace(p.GetString(addrKey))
	if raw == "" {
		return ""
	}
	host, cidrPart, _ := strings.Cut(raw, "/")
	host = strings.Trim(strings.TrimSpace(host), "[]")
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	if family == "ipv4" {
		if ip.To4() == nil || strings.Contains(host, ":") {
			return ""
		}
	} else if !strings.Contains(host, ":") || ip.To16() == nil {
		return ""
	}
	cidr, ok := egernCIDRBits(p.Get(cidrKey), maxCIDR)
	if !ok {
		if cidr, ok = egernCIDRBits(cidrPart, maxCIDR); !ok {
			cidr = defaultCIDR
		}
	}
	return fmt.Sprintf("%s/%d", host, cidr)
}

// egernCIDRBits 解析 0..max 的前缀长度；nil、空串、非数字、越界都返回 false。
func egernCIDRBits(v any, max int) (int, bool) {
	if v == nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(v)))
	if err != nil || n < 0 || n > max {
		return 0, false
	}
	return n, true
}

// egernSnellVersion 对应官方 normalizeSnellVersion：
// 缺省返回 (0,true)（不写 version），1-5 返回版本号，其它值返回 false（整条跳过）。
func egernSnellVersion(v any) (int, bool) {
	if v == nil {
		return 0, true
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	switch s {
	case "1", "2", "3", "4", "5":
		n, _ := strconv.Atoi(s)
		return n, true
	}
	return 0, false
}

// egernTransport 按官方 egern.js 构造 vmess/vless 的 transport。
func egernTransport(p model.Proxy) map[string]any {
	network := networkLower(p)
	tls := p.Get("tls") == true
	sni := sniOf(p)
	scv, hasSCV := p.Get("skip-cert-verify").(bool)

	addTLS := func(o map[string]any) {
		if !tls {
			return
		}
		if sni != "" {
			o["sni"] = sni
		}
		if hasSCV {
			o["skip_tls_verify"] = scv
		}
	}

	switch network {
	case "", "tcp":
		o := map[string]any{}
		if tls {
			addTLS(o)
		}
		// 官方只在 vless 的 tcp 传输里写 reality；vmess 没有这个字段。
		if strings.EqualFold(p.Type(), "vless") {
			egernReality(o, p)
		}
		if len(o) == 0 {
			return nil
		}
		if tls {
			return map[string]any{"tls": o}
		}
		return map[string]any{"tcp": o}
	case "ws":
		o := map[string]any{}
		if path := pathOf(p); path != "" {
			o["path"] = path
		}
		if host := hostOf(p); host != "" {
			o["headers"] = map[string]any{"Host": host}
		}
		addTLS(o)
		if tls {
			return map[string]any{"wss": o}
		}
		return map[string]any{"ws": o}
	case "http":
		o := map[string]any{}
		// 官方 egern.js:338：http1 传输带 method。
		if method := egernHTTPOpt(p, "method"); method != "" {
			o["method"] = method
		}
		if path := egernHTTPOpt(p, "path"); path != "" {
			o["path"] = path
		}
		if host := egernHTTPOpt(p, "host"); host != "" {
			o["headers"] = map[string]any{"Host": host}
		}
		if hasSCV {
			o["skip_tls_verify"] = scv
		}
		return map[string]any{"http1": o}
	case "h2":
		o := map[string]any{}
		if path := pathOf(p); path != "" {
			o["path"] = path
		}
		if host := hostOf(p); host != "" {
			o["headers"] = map[string]any{"Host": host}
		}
		if sni != "" {
			o["sni"] = sni
		}
		if hasSCV {
			o["skip_tls_verify"] = scv
		}
		return map[string]any{"http2": o}
	case "grpc":
		o := map[string]any{}
		if sn := pathOf(p); sn != "" {
			o["service_name"] = sn
		}
		if sni != "" {
			o["sni"] = sni
		}
		if hasSCV {
			o["skip_tls_verify"] = scv
		}
		egernReality(o, p)
		return map[string]any{"grpc": o}
	default:
		return nil
	}
}

// egernTransportSupported 报告传输层是否有 Egern 可表达的形态。
func egernTransportSupported(p model.Proxy) bool {
	switch networkLower(p) {
	case "", "tcp", "ws", "http", "h2", "grpc":
		return true
	default:
		return false
	}
}

// egernHTTPOpt 读 http-opts 的 path / Host，兼容字符串与数组两种官方写法。
func egernHTTPOpt(p model.Proxy, field string) string {
	opts, ok := p.Get("http-opts").(map[string]any)
	if !ok {
		return ""
	}
	first := func(v any) string {
		switch val := v.(type) {
		case string:
			return val
		case []any:
			if len(val) > 0 {
				if s, ok := val[0].(string); ok {
					return s
				}
			}
		}
		return ""
	}
	switch field {
	case "path":
		return first(opts["path"])
	case "host":
		if headers, ok := opts["headers"].(map[string]any); ok {
			return first(headers["Host"])
		}
	case "method":
		return first(opts["method"])
	}
	return ""
}

// egernALPN 归一 alpn：官方 tuic 缺省为 ["h3"]。
func egernALPN(p model.Proxy) []any {
	out := make([]any, 0, 2)
	appendStr := func(s string) {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	switch v := p.Get("alpn").(type) {
	case []string:
		for _, s := range v {
			appendStr(s)
		}
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				appendStr(s)
			}
		}
	case string:
		appendStr(v)
	}
	if len(out) == 0 {
		out = append(out, "h3")
	}
	return out
}

// egernSSMethod 对齐官方 ss 分支：chacha20-ietf-poly1305 在 Egern 里叫
// chacha20-poly1305，其余原样。
func egernSSMethod(method string) string {
	if strings.EqualFold(method, "chacha20-ietf-poly1305") {
		return "chacha20-poly1305"
	}
	return method
}

// vmessSecurity 取 vmess 的 security 字段：节点 cipher 有值就用它，缺省 auto。
// 只接受 VMess 标准的 security 取值，未知值一律回退 auto——把任意字符串原样
// 写进严格解码的客户端配置，会让整份产物的解析直接失败。
func vmessSecurity(p model.Proxy) string {
	switch c := strings.ToLower(strings.TrimSpace(cipherOf(p))); c {
	case "chacha20-poly1305", "chacha20-ietf-poly1305":
		return "chacha20-poly1305"
	case "auto", "none", "zero", "aes-128-gcm":
		return c
	default:
		return "auto"
	}
}

// egernVmessLegacy 对应官方 legacy 判定：aead 显式为 false，或 alterId 非 0。
func egernVmessLegacy(p model.Proxy) bool {
	if v, ok := p.Get("aead").(bool); ok && !v {
		return true
	}
	if aid := numericString(p.Get("alterId")); aid != "" && aid != "0" {
		return true
	}
	return false
}

func egernCopyString(dst map[string]any, key, v string) {
	if v != "" {
		dst[key] = v
	}
}

func egernCopyAny(dst map[string]any, key string, v any) {
	if v == nil {
		return
	}
	if s, ok := v.(string); ok && s == "" {
		return
	}
	dst[key] = v
}

// produceSurgeMac 输出 SurgeMac 配置。
//
// 官方对 SurgeMac 的做法是「用 mihomo 支援 Surge 自身不支持的协议」：
// 当出现 VLESS / SSR 这类 Surge 原生不支持的协议时，客户端需要外挂 mihomo。
// 因此产物本身就是 mihomo 配置（proxies 列表），由 SurgeMac 侧配合使用。
func produceSurgeMac(ps []model.Proxy, opts Options) ([]byte, error) {
	// 直接复用 mihomo 生产者：字段体系一致，
	// 额外协议（vless/ssr）也天然包含在内，正符合官方语义。
	return produceMihomo(ps, opts)
}

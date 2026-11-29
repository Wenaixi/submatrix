package parser

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// parseURIs 逐行解析节点 URI。跳过空行、注释行与无法识别协议的行。
// 单行解析失败不会中断整批，因为真实订阅里常混入一两个残缺链接。
func parseURIs(input string) ([]model.Proxy, error) {
	var out []model.Proxy
	for _, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		ps, err := parseOneURI(line)
		if err != nil || len(ps) == 0 {
			continue
		}
		out = append(out, ps...)
	}
	return out, nil
}

func parseOneURI(line string) ([]model.Proxy, error) {
	scheme, rest, ok := splitScheme(line)
	if !ok {
		return nil, fmt.Errorf("不是 URI: %s", line)
	}
	switch strings.ToLower(scheme) {
	case "ss":
		return parseSS(rest)
	case "ssr":
		return parseSSR(rest)
	case "vmess":
		return parseVMess(rest)
	case "vless":
		return parseVLESS(rest)
	case "trojan":
		return parseTrojan(rest)
	case "hysteria2", "hy2":
		return parseHysteria2(rest)
	case "hysteria", "hy":
		return parseHysteria(rest)
	case "tuic":
		return parseTUIC(rest)
	case "anytls":
		return parseAnyTLS(rest)
	case "socks5", "socks":
		return parseSocks(rest)
	case "http", "https":
		return parseHTTPProxy(rest, scheme)
	default:
		return nil, fmt.Errorf("不支持的协议: %s", scheme)
	}
}

func splitScheme(line string) (scheme, rest string, ok bool) {
	i := strings.Index(line, "://")
	if i <= 0 {
		return "", "", false
	}
	return line[:i], line[i+3:], true
}

// splitFragment 拆出 #name 片段并返回解码后的节点名。
func splitFragment(s string) (main, name string) {
	if i := strings.LastIndex(s, "#"); i >= 0 {
		return s[:i], decodePct(s[i+1:])
	}
	return s, ""
}

func decodePct(s string) string {
	if d, err := url.PathUnescape(s); err == nil {
		return d
	}
	if d, err := url.QueryUnescape(s); err == nil {
		return d
	}
	return s
}

// parseSS 支持 SIP002（userinfo 为 base64(method:password)）与旧式整段 base64 两种写法。
func parseSS(rest string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)

	// 旧式：ss://base64(method:password@host:port)
	if !strings.Contains(main, "@") {
		main = strings.TrimRight(main, "/")
		if raw, err := decodeBase64Loose(main); err == nil {
			main = raw
			if at := strings.LastIndex(main, "@"); at > 0 {
				userinfo, hostport := main[:at], main[at+1:]
				host, port, ok := splitHostPort(hostport)
				if !ok {
					return nil, fmt.Errorf("SS 地址不合法")
				}
				cipher, password, ok := splitUserInfo(userinfo)
				if !ok {
					return nil, fmt.Errorf("SS 用户信息不合法")
				}
				return []model.Proxy{model.Normalize(map[string]any{
					"name": name, "type": "ss", "server": host, "port": port,
					"cipher": cipher, "password": password,
				})}, nil
			}
		}
		return nil, fmt.Errorf("SS 格式无法识别")
	}

	// SIP002：userinfo@host:port?plugin=...
	at := strings.LastIndex(main, "@")
	userinfo, hostpart := main[:at], main[at+1:]

	// userinfo 有两种合法写法（官方两种都支持）：
	//   1. base64(method:password)，最常见
	//   2. 明文 method:password，密码可含 URL 编码字符
	// 先尝试 base64 解码；解出的内容不像 method:password 时回退到明文解析。
	var cipher, password string
	if decoded, err := decodeBase64Loose(userinfo); err == nil {
		if c, p, ok := splitUserInfo(decoded); ok {
			cipher, password = c, p
		}
	}
	if cipher == "" {
		// 明文形态：整段 URL 解码后按第一个冒号切开（密码里允许再出现冒号）
		plain := decodePct(userinfo)
		if c, p, ok := splitUserInfo(plain); ok {
			cipher, password = c, p
		} else {
			return nil, fmt.Errorf("SS 用户信息不合法")
		}
	}

	hostpartNoQuery, query, _ := strings.Cut(hostpart, "?")
	host, port, ok := splitHostPort(strings.TrimRight(hostpartNoQuery, "/"))
	if !ok {
		return nil, fmt.Errorf("SS 地址不合法")
	}

	fields := map[string]any{
		"name": name, "type": "ss", "server": host, "port": port,
		"cipher": cipher, "password": password,
	}
	if query != "" {
		applySSPlugin(fields, query)

		// SS 的布尔查询参数：显式 false 也要写进字段（不能因为"假"就跳过）。
		// 官方测试明确要求 udp=0 / udp=false 时 udp 字段必须是 false 而非缺失。
		if q, err := url.ParseQuery(query); err == nil {
			for _, key := range []string{"udp", "tfo", "fast-open", "uot"} {
				if raw, ok := q[key]; ok && len(raw) > 0 {
					fields[key] = parseBoolLoose(raw[len(raw)-1])
				}
			}
			if raw, ok := q["udp-over-tcp"]; ok && len(raw) > 0 {
				fields["udp-over-tcp"] = parseBoolLoose(raw[len(raw)-1])
			}
		}
	}
	return []model.Proxy{model.Normalize(fields)}, nil
}

// parseBoolLoose 按官方口径解析布尔参数：0 / false / no / off 视为假。
func parseBoolLoose(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "0", "false", "no", "off", "":
		return false
	default:
		return true
	}
}

// applySSPlugin 解析 SIP002 的 plugin 参数（obfs / v2ray-plugin）。
func applySSPlugin(fields map[string]any, query string) {
	vals, err := url.ParseQuery(query)
	if err != nil {
		return
	}
	plugin := vals.Get("plugin")
	if plugin == "" {
		return
	}
	parts := strings.Split(plugin, ";")
	name := parts[0]
	opts := map[string]any{}
	for _, kv := range parts[1:] {
		if kv == "" {
			continue
		}
		if strings.Contains(kv, "=") {
			k, v, _ := strings.Cut(kv, "=")
			opts[k] = v
		} else {
			opts[kv] = true
		}
	}
	switch name {
	case "obfs-local", "simple-obfs":
		fields["plugin"] = "obfs"
		if m := opts["obfs"]; m != nil {
			fields["plugin-opts"] = map[string]any{"mode": m, "host": opts["obfs-host"]}
		}
	case "v2ray-plugin":
		fields["plugin"] = "v2ray-plugin"
		fields["plugin-opts"] = map[string]any{
			"mode": "websocket", "host": opts["host"], "path": opts["path"],
			"tls": opts["tls"] == true,
		}
	}
}

// parseSSR 解析 SSR 的 base64(host:port:protocol:method:obfs:base64pass/?params) 形态。
func parseSSR(rest string) ([]model.Proxy, error) {
	main, _ := splitFragment(rest)
	raw, err := decodeBase64Loose(strings.TrimRight(main, "/"))
	if err != nil {
		return nil, err
	}
	body, query, _ := strings.Cut(raw, "/?")
	parts := strings.SplitN(body, ":", 6)
	if len(parts) < 6 {
		return nil, fmt.Errorf("SSR 字段不足: %s", body)
	}
	host, portStr, protocol, method, obfs, passB64 := parts[0], parts[1], parts[2], parts[3], parts[4], parts[5]
	port, _ := strconv.Atoi(portStr)
	password, _ := decodeBase64Loose(passB64)

	fields := map[string]any{
		"name": "", "type": "ssr", "server": host, "port": port,
		"cipher": method, "password": password,
		"protocol": protocol, "obfs": obfs,
	}
	if query != "" {
		q, _ := url.ParseQuery(query)
		if v := q.Get("remarks"); v != "" {
			fields["name"] = decodeBase64IfNeeded(v)
		}
		if v := q.Get("obfs-param"); v != "" {
			fields["obfs-param"] = decodeBase64IfNeeded(v)
		}
		if v := q.Get("protoparam"); v != "" {
			fields["protocol-param"] = decodeBase64IfNeeded(v)
		}
	}
	if fields["name"] == "" {
		_, name := splitFragment(rest)
		fields["name"] = name
	}
	return []model.Proxy{model.Normalize(fields)}, nil
}

// parseVMess 解析 vmess://base64(json) 形态。
func parseVMess(rest string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)
	raw, err := decodeBase64Loose(strings.TrimRight(main, "/"))
	if err != nil {
		return nil, err
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, fmt.Errorf("VMess JSON 解析失败: %w", err)
	}

	get := func(k string) string {
		if s, ok := v[k].(string); ok {
			return s
		}
		if v[k] != nil {
			return fmt.Sprint(v[k])
		}
		return ""
	}
	srv := get("add")
	port := atoiSafe(get("port"))
	nodeName := get("ps")
	if nodeName == "" {
		nodeName = name
	}

	aid := atoiSafe(get("aid"))
	fields := map[string]any{
		"name": nodeName, "type": "vmess", "server": srv, "port": port,
		"uuid": get("id"), "alterId": aid, "cipher": "auto",
	}
	switch get("net") {
	case "ws":
		fields["network"] = "ws"
		opts := map[string]any{"path": get("path")}
		if h := get("host"); h != "" {
			opts["headers"] = map[string]any{"Host": h}
		}
		fields["ws-opts"] = opts
	case "grpc":
		fields["network"] = "grpc"
		fields["grpc-opts"] = map[string]any{"grpc-service-name": get("path")}
	case "h2", "http":
		fields["network"] = "h2"
		opts := map[string]any{"path": get("path")}
		if h := get("host"); h != "" {
			opts["host"] = []any{h}
		}
		fields["h2-opts"] = opts
	}
	if get("tls") == "tls" {
		fields["tls"] = true
		if sni := get("sni"); sni != "" {
			fields["servername"] = sni
		} else if h := get("host"); h != "" {
			fields["servername"] = h
		}
	}
	if fp := get("fp"); fp != "" {
		fields["client-fingerprint"] = fp
	}
	return []model.Proxy{model.Normalize(fields)}, nil
}

// parseVLESS 解析 vless://uuid@host:port?params#name。
func parseVLESS(rest string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)
	at := strings.LastIndex(main, "@")
	if at <= 0 {
		return nil, fmt.Errorf("VLESS 缺少用户标识")
	}
	uuid := main[:at]
	hostpart := main[at+1:]
	hostpartNoQuery, query, _ := strings.Cut(hostpart, "?")
	host, port, ok := splitHostPort(strings.TrimRight(hostpartNoQuery, "/"))
	if !ok {
		return nil, fmt.Errorf("VLESS 地址不合法")
	}

	fields := map[string]any{
		"name": name, "type": "vless", "server": host, "port": port, "uuid": uuid,
	}
	applyQueryParams(fields, query)
	return []model.Proxy{model.Normalize(fields)}, nil
}

func parseTrojan(rest string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)
	at := strings.LastIndex(main, "@")
	if at <= 0 {
		return nil, fmt.Errorf("Trojan 缺少密码")
	}
	password := decodePct(main[:at])
	hostpart := main[at+1:]
	hostpartNoQuery, query, _ := strings.Cut(hostpart, "?")
	host, port, ok := splitHostPort(strings.TrimRight(hostpartNoQuery, "/"))
	if !ok {
		return nil, fmt.Errorf("Trojan 地址不合法")
	}

	fields := map[string]any{
		"name": name, "type": "trojan", "server": host, "port": port, "password": password,
	}
	applyQueryParams(fields, query)
	// 官方 Trojan 解析器把 sni / peer 写到 proxy.sni（而非 servername）
	applySniAlias(fields, query, "sni")
	return []model.Proxy{model.Normalize(fields)}, nil
}

func parseHysteria2(rest string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)
	at := strings.LastIndex(main, "@")
	if at <= 0 {
		return nil, fmt.Errorf("Hysteria2 缺少认证信息")
	}
	password := decodePct(main[:at])
	hostpart := main[at+1:]
	hostpartNoQuery, query, _ := strings.Cut(hostpart, "?")
	host, port, ok := splitHostPort(strings.TrimRight(hostpartNoQuery, "/"))
	if !ok {
		return nil, fmt.Errorf("Hysteria2 地址不合法")
	}

	fields := map[string]any{
		"name": name, "type": "hysteria2", "server": host, "port": port, "password": password,
	}
	applyQueryParams(fields, query)
	return []model.Proxy{model.Normalize(fields)}, nil
}

func parseHysteria(rest string) ([]model.Proxy, error) {
	ps, err := parseHysteria2(rest)
	if err != nil {
		return nil, err
	}
	for i := range ps {
		ps[i].Set("type", "hysteria")
		// hysteria v1 的认证字段名是 auth-str
		if pw := ps[i].GetString("password"); pw != "" {
			ps[i].Set("auth-str", pw)
			ps[i].Delete("password")
		}
	}
	return ps, nil
}

func parseTUIC(rest string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)
	at := strings.LastIndex(main, "@")
	if at <= 0 {
		return nil, fmt.Errorf("TUIC 缺少认证信息")
	}
	userinfo := main[:at]
	uuid, password, _ := strings.Cut(userinfo, ":")
	hostpart := main[at+1:]
	hostpartNoQuery, query, _ := strings.Cut(hostpart, "?")
	host, port, ok := splitHostPort(strings.TrimRight(hostpartNoQuery, "/"))
	if !ok {
		return nil, fmt.Errorf("TUIC 地址不合法")
	}

	fields := map[string]any{
		"name": name, "type": "tuic", "server": host, "port": port,
		"uuid": decodePct(uuid), "password": decodePct(password),
	}
	applyQueryParams(fields, query)
	return []model.Proxy{model.Normalize(fields)}, nil
}

func parseAnyTLS(rest string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)
	at := strings.LastIndex(main, "@")
	if at <= 0 {
		return nil, fmt.Errorf("AnyTLS 缺少密码")
	}
	password := decodePct(main[:at])
	hostpart := main[at+1:]
	hostpartNoQuery, query, _ := strings.Cut(hostpart, "?")
	host, port, ok := splitHostPort(strings.TrimRight(hostpartNoQuery, "/"))
	if !ok {
		return nil, fmt.Errorf("AnyTLS 地址不合法")
	}
	fields := map[string]any{
		"name": name, "type": "anytls", "server": host, "port": port, "password": password,
	}
	applyQueryParams(fields, query)
	return []model.Proxy{model.Normalize(fields)}, nil
}

func parseSocks(rest string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)
	var user, pass string
	if at := strings.LastIndex(main, "@"); at > 0 {
		userinfo := main[:at]
		user, pass, _ = strings.Cut(userinfo, ":")
		user, pass = decodePct(user), decodePct(pass)
		main = main[at+1:]
	}
	hostpartNoQuery, _, _ := strings.Cut(main, "?")
	host, port, ok := splitHostPort(strings.TrimRight(hostpartNoQuery, "/"))
	if !ok {
		return nil, fmt.Errorf("SOCKS 地址不合法")
	}
	fields := map[string]any{"name": name, "type": "socks5", "server": host, "port": port}
	if user != "" {
		fields["username"] = user
		fields["password"] = pass
	}
	return []model.Proxy{model.Normalize(fields)}, nil
}

func parseHTTPProxy(rest, scheme string) ([]model.Proxy, error) {
	main, name := splitFragment(rest)
	var user, pass string
	if at := strings.LastIndex(main, "@"); at > 0 {
		userinfo := main[:at]
		user, pass, _ = strings.Cut(userinfo, ":")
		user, pass = decodePct(user), decodePct(pass)
		main = main[at+1:]
	}
	hostpartNoQuery, _, _ := strings.Cut(main, "?")
	host, port, ok := splitHostPort(strings.TrimRight(hostpartNoQuery, "/"))
	if !ok {
		return nil, fmt.Errorf("HTTP 代理地址不合法")
	}
	fields := map[string]any{"name": name, "type": "http", "server": host, "port": port}
	if scheme == "https" {
		fields["tls"] = true
	}
	if user != "" {
		fields["username"] = user
		fields["password"] = pass
	}
	return []model.Proxy{model.Normalize(fields)}, nil
}

// applyQueryParams 把 URI 查询参数映射到 mihomo 口径字段名。
// 各家客户端写法不统一，这里同时接受常见别名。
func applyQueryParams(fields map[string]any, query string) {
	if query == "" {
		return
	}
	vals, err := url.ParseQuery(query)
	if err != nil {
		return
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := vals.Get(k); v != "" {
				return v
			}
		}
		return ""
	}

	// 传输层
	switch net := first("type", "network", "obfs"); net {
	case "ws", "websocket":
		fields["network"] = "ws"
		opts := map[string]any{}
		if p := first("path"); p != "" {
			opts["path"] = p
		}
		if h := first("host", "ws-host"); h != "" {
			opts["headers"] = map[string]any{"Host": h}
		}
		if len(opts) > 0 {
			fields["ws-opts"] = opts
		}
	case "grpc":
		fields["network"] = "grpc"
		if n := first("serviceName", "service-name", "grpc-service-name"); n != "" {
			fields["grpc-opts"] = map[string]any{"grpc-service-name": n}
		}
	case "h2", "http":
		fields["network"] = "h2"
		opts := map[string]any{}
		if p := first("path"); p != "" {
			opts["path"] = p
		}
		if h := first("host"); h != "" {
			opts["host"] = []any{h}
		}
		if len(opts) > 0 {
			fields["h2-opts"] = opts
		}
	case "tcp", "":
		// 默认 tcp，不写字段
	}

	// 传输安全
	sec := first("security")
	if sec == "tls" || sec == "reality" {
		fields["tls"] = true
	}
	if sec == "reality" {
		ro := map[string]any{}
		if p := first("pbk", "public-key"); p != "" {
			ro["public-key"] = p
		}
		if s := first("sid", "short-id"); s != "" {
			ro["short-id"] = s
		}
		if sp := first("spx", "spider-x"); sp != "" {
			ro["spider-x"] = sp
		}
		if len(ro) > 0 {
			fields["reality-opts"] = ro
		}
	}
	// sni 与 servername 双写。
	//
	// mihomo 的字段 tag 按协议不同：vless/vmess 认 servername，
	// 而 trojan/hysteria2/tuic/anytls 只认 sni（已核对 mihomo v1.19.33 的
	// adapter/outbound/trojan.go:52 与 hysteria2.go:53，均为 proxy:"sni"）。
	// 此前这里两个分支写了一模一样的内容（if sec=="tls"||sec=="reality"
	// 的两支都是 fields["servername"]），说明本意是按协议区分但没实现。
	// 后四类节点的 SNI 被静默丢弃后，serverName 回落到 server IP，
	// 证书绑域名时握手直接失败。双写对 mihomo 无害（未知键被忽略）。
	if sni := first("sni", "peer", "servername"); sni != "" {
		fields["servername"] = sni
		fields["sni"] = sni
	}
	if fp := first("fp", "fingerprint"); fp != "" {
		fields["client-fingerprint"] = fp
	}
	if alpn := first("alpn"); alpn != "" {
		fields["alpn"] = strings.Split(alpn, ",")
	}
	if flow := first("flow"); flow != "" {
		fields["flow"] = flow
	}
	if ic := first("insecure", "allowInsecure", "skip-cert-verify"); ic != "" {
		fields["skip-cert-verify"] = ic == "1" || strings.EqualFold(ic, "true")
	}

	// 其余协议专有字段
	for _, kv := range [][2]string{
		{"obfs", "obfs"},
		{"obfs-password", "obfs-password"},
		{"obfs-password", "obfs-password"},
		{"up", "up"},
		{"down", "down"},
		{"auth", "auth-str"},
		{"auth-str", "auth-str"},
		{"congestion-controller", "congestion-controller"},
		{"udp-relay-mode", "udp-relay-mode"},
		{"reduce-rtt", "reduce-rtt"},
		{"disable-sni", "disable-sni"},
	} {
		if v := vals.Get(kv[0]); v != "" {
			fields[kv[1]] = v
		}
	}
}

// applySniAlias 按官方口径把 sni / peer 写到指定字段名。
//
// 官方各协议写法并不统一：Trojan 用 proxy.sni，VLESS / Hysteria2 用 servername。
// 这里显式区分，避免一股脑写成 servername 导致输出端丢字段。
func applySniAlias(fields map[string]any, query, key string) {
	if query == "" {
		return
	}
	vals, err := url.ParseQuery(query)
	if err != nil {
		return
	}
	v := vals.Get("sni")
	if v == "" {
		v = vals.Get("peer")
	}
	if v == "" {
		return
	}
	fields[key] = v
}

// splitHostPort 拆分 host:port，兼容 IPv6 的 [::1]:443 写法。
func splitHostPort(s string) (string, int, bool) {
	if strings.HasPrefix(s, "[") {
		if i := strings.Index(s, "]"); i > 0 {
			host := s[1:i]
			rest := s[i+1:]
			if strings.HasPrefix(rest, ":") {
				port, err := strconv.Atoi(rest[1:])
				if err != nil {
					return "", 0, false
				}
				return host, port, true
			}
			return "", 0, false
		}
		return "", 0, false
	}
	i := strings.LastIndex(s, ":")
	if i <= 0 {
		return "", 0, false
	}
	port, err := strconv.Atoi(s[i+1:])
	if err != nil {
		return "", 0, false
	}
	return s[:i], port, true
}

func splitUserInfo(s string) (string, string, bool) {
	i := strings.Index(s, ":")
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// decodeBase64Loose 兼容标准 / URL 安全两套字母表，并自动补 padding。
func decodeBase64Loose(s string) (string, error) {
	s = strings.TrimSpace(s)
	// 先用 PathUnescape 处理 URL 中的 %3D 之类
	if d, err := url.PathUnescape(s); err == nil {
		s = d
	}
	// 统一 URL 安全字母表到标准字母表
	s = strings.NewReplacer("-", "+", "_", "/").Replace(s)
	// 去掉可能的空白
	s = strings.Join(strings.Fields(s), "")
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if b, err := enc.DecodeString(strings.TrimRight(s, "=")); err == nil {
			return string(b), nil
		}
	}
	return "", fmt.Errorf("base64 解码失败")
}

func tryBase64Decode(s string) (string, bool) {
	out, err := decodeBase64Loose(s)
	return out, err == nil
}

func decodeBase64IfNeeded(s string) string {
	if d, err := decodeBase64Loose(s); err == nil && d != "" && !strings.ContainsAny(d, "\x00\x01") {
		return d
	}
	return s
}

func atoiSafe(s string) int {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return 0
}

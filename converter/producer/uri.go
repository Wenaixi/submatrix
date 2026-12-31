package producer

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceURI 把节点转成各自协议的 URI，每行一个。
func produceURI(ps []model.Proxy, _ Options) ([]byte, error) {
	var b strings.Builder
	skippedUnsupported := 0
	skippedUnrepresentable := 0
	skippedBuildFailed := 0
	for _, p := range ps {
		if normalizedServer(p) == "" || !p.ValidPort() || realityShortIDInvalid(p) || invalidPluginOptsTLS(p) {
			skippedUnrepresentable++
			continue
		}
		uri, err := nodeToURI(p)
		if err != nil {
			switch uriSkipReason(err) {
			case "unsupported":
				skippedUnsupported++
			case "build_failed":
				skippedBuildFailed++
			default:
				skippedUnrepresentable++
			}
			continue // 单节点失败不中断整批
		}
		b.WriteString(uri)
		b.WriteString("\n")
	}
	skipped := skippedUnsupported + skippedUnrepresentable + skippedBuildFailed
	if skipped > 0 {
		slog.Warn("无法被 URI 如实表达的节点已跳过",
			"数量", skipped,
			"unsupported", skippedUnsupported,
			"unrepresentable", skippedUnrepresentable,
			"build_failed", skippedBuildFailed,
		)
	}
	return []byte(b.String()), nil
}

func uriSkipReason(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "不支持"), strings.Contains(msg, "暂不输出该协议"):
		return "unsupported"
	case strings.Contains(msg, "序列化失败"), strings.Contains(msg, "编码失败"):
		return "build_failed"
	default:
		return "unrepresentable"
	}
}

// produceBase64 输出 base64 编码的 URI 列表，这是最常见的订阅分发形态。
func produceBase64(ps []model.Proxy, opts Options) ([]byte, error) {
	raw, err := produceURI(ps, opts)
	if err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	return []byte(encoded), nil
}

// nodeToURI 按节点类型生成对应的 URI 文本。
func nodeToURI(p model.Proxy) (string, error) {
	name := url.PathEscape(p.Name())
	switch strings.ToLower(p.Type()) {
	case "ss":
		return ssToURI(p, name)
	case "ssr":
		return ssrToURI(p, name)
	case "vmess":
		return vmessToURI(p)
	case "vless":
		u, err := vlessToURI(p, name)
		if err != nil {
			return "", err
		}
		return u, nil
	case "trojan":
		return trojanToURI(p, name), nil
	case "hysteria":
		return hysteriaToURI(p, name), nil
	case "hysteria2":
		return hysteria2ToURI(p, name), nil
	case "tuic":
		return tuicToURI(p, name), nil
	case "anytls":
		return anytlsToURI(p, name), nil
	case "socks5":
		return socksToURI(p, name)
	case "http", "https":
		return httpToURI(p, name)
	default:
		return "", fmt.Errorf("暂不输出该协议的 URI: %s", p.Type())
	}
}

func ssToURI(p model.Proxy, name string) (string, error) {
	cipher := p.GetString("cipher")
	if cipher == "" {
		cipher = p.GetString("method")
	}
	// SIP4/SIP002：userinfo 必须用 URL 安全字母表且不带填充。
	// 标准 base64 在某个 6 位组为 63 时输出 '/'，拼出的 URI 会被
	// URL 解析器把主机与端口吞进 path（ss://user/@host:port 形态）。
	// 解析端 decodeBase64Loose 同时兼容两套字母表，无需改动。
	userinfo := base64.RawURLEncoding.EncodeToString([]byte(cipher + ":" + p.GetString("password")))
	hostPort, ok := joinURIHostPort(p.Server(), p.Port())
	if !ok {
		return "", fmt.Errorf("server 为空")
	}
	base := fmt.Sprintf("ss://%s@%s", userinfo, hostPort)
	plugin := strings.TrimSpace(p.GetString("plugin"))
	if plugin == "" {
		return base + "#" + name, nil
	}
	opts, known := pluginOptsMap(p)
	if !known || pluginValueWrongType(opts, "mode", "host", "tls") {
		return "", fmt.Errorf("ss plugin-opts 形态不可识别")
	}
	pluginOptStr := func(key string) string {
		if opts == nil {
			return ""
		}
		v, _ := opts[key].(string)
		return v
	}
	pluginValue := ""
	switch strings.ToLower(plugin) {
	case "obfs", "simple-obfs":
		mode := strings.ToLower(strings.TrimSpace(pluginOptStr("mode")))
		if mode == "" {
			mode = "http"
		}
		if mode != "http" && mode != "tls" {
			slog.Warn("ss 混淆 mode 无法用 URI 表达，跳过节点", "节点", p.Name(), "mode", mode)
			return "", fmt.Errorf("ss plugin mode 不可表达: %s", mode)
		}
		pluginValue = "obfs-local;obfs=" + mode
		if host := pluginOptStr("host"); host != "" {
			if !validPluginField(host) {
				return "", fmt.Errorf("ss plugin host 不合法")
			}
			pluginValue += ";obfs-host=" + host
		}
	case "v2ray-plugin":
		if pluginValueWrongType(opts, "path", "tls") {
			return "", fmt.Errorf("ss plugin-opts path 形态不可识别")
		}
		pluginValue = "v2ray-plugin"
		if host := pluginOptStr("host"); host != "" {
			if !validPluginField(host) {
				return "", fmt.Errorf("ss plugin host 不合法")
			}
			pluginValue += ";host=" + host
		}
		if path := pluginOptStr("path"); path != "" {
			if !validPluginField(path) {
				return "", fmt.Errorf("ss plugin path 不合法")
			}
			pluginValue += ";path=" + path
		}
		if opts != nil {
			if tlsV, ok := opts["tls"].(bool); ok && tlsV {
				pluginValue += ";tls"
			}
		}
		// 记债：上游会在 plugin 值内带 ;skip-cert-verify=true，
		// 但本仓解析端 applySSPlugin 不读该子参数，只写生产端仍是半修，暂不输出。
	default:
		slog.Warn("ss 未知 plugin 无法用 URI 表达，跳过节点", "节点", p.Name(), "plugin", plugin)
		return "", fmt.Errorf("ss plugin 不可表达: %s", plugin)
	}
	q := url.Values{}
	q.Set("plugin", pluginValue)
	// url.QueryEscape 对 ; 会编码成 %3B，这是 SIP002 常见写法；多数客户端可识别。
	return base + "?" + q.Encode() + "#" + name, nil
}

func vmessToURI(p model.Proxy) (string, error) {
	aid := p.Get("alterId")
	if aid == nil {
		aid = 0
	}
	// VMess 用 JSON 结构描述，字段名沿用 v2rayN 的约定
	obj := map[string]any{
		"v":    "2",
		"ps":   p.Name(),
		"add":  normalizedServer(p),
		"port": strconv.Itoa(p.Port()),
		"id":   p.GetString("uuid"),
		"aid":  aid,
		"scy":  vmessSecurity(p),
		"net":  networkLower(p),
		"type": "none",
		"host": hostOf(p),
		"path": pathOf(p),
	}
	if p.Get("tls") == true {
		obj["tls"] = "tls"
		obj["sni"] = p.GetString("servername")
	}
	// 不写 allowInsecure：v2rayN 的 vmess 约定字段是 insecure:"1"，
	// 而 mihomo 的 V2Ray 转换器对 vmess 硬编码忽略它，写了也是无效字段。
	// 用 json.Marshal 而不是手写 %q：Go 的 %q 对控制字符输出 \xNN，
	// 而 JSON 只认 \uNNNN，节点名带控制字符时整条 URI 在客户端解析失败。
	raw, err := json.Marshal(obj)
	if err != nil {
		return "", fmt.Errorf("vmess URI 载荷序列化失败: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	encoded = strings.TrimRight(encoded, "=")
	return "vmess://" + encoded, nil
}

func vlessToURI(p model.Proxy, name string) (string, error) {
	q := url.Values{}
	if n := networkLower(p); n != "tcp" {
		q.Set("type", n)
	}
	if path := pathOf(p); path != "" {
		q.Set("path", path)
	}
	if host := hostOf(p); host != "" {
		q.Set("host", host)
	}
	if hasReality(p) {
		if realityShortIDInvalid(p) {
			slog.Warn("vless reality short-id 非法，跳过节点", "节点", p.Name())
			return "", fmt.Errorf("vless reality short-id 非法")
		}
		pbk := realityPublicKey(p)
		if pbk == "" {
			// 【修复 saveconv-3】REALITY 缺 public-key 时整条跳过（由 produceURI 统一计数），
			// 与行式格式的整条跳过口径一致。不得降级成 security=tls 行：
			// 那条 URI 语法合法但连不上（服务端是 REALITY 端口），且无任何线索。
			slog.Warn("vless reality 缺 public-key，跳过节点", "节点", p.Name())
			return "", fmt.Errorf("vless reality 缺 public-key")
		}
		q.Set("security", "reality")
		q.Set("pbk", pbk)
		if sid := realityOptString(p, "short-id"); sid != "" {
			q.Set("sid", sid)
		}
		if spx := realityOptString(p, "spider-x"); spx != "" {
			q.Set("spx", spx)
		}
	} else if p.Get("tls") == true {
		q.Set("security", "tls")
	}
	if sni := p.GetString("servername"); sni != "" {
		q.Set("sni", sni)
	}
	if flow := p.GetString("flow"); flow != "" {
		q.Set("flow", flow)
	}
	if fp := p.GetString("client-fingerprint"); fp != "" {
		q.Set("fp", fp)
	}
	if insecureTrue(p) {
		q.Set("allowInsecure", "1")
	}
	hostPort, _ := joinURIHostPort(p.Server(), p.Port())
	return fmt.Sprintf("vless://%s@%s?%s#%s", p.GetString("uuid"), hostPort, q.Encode(), name), nil
}

func trojanToURI(p model.Proxy, name string) string {
	q := url.Values{}
	if sni := p.GetString("sni"); sni != "" {
		q.Set("sni", sni)
	} else if sni := p.GetString("servername"); sni != "" {
		q.Set("sni", sni)
	}
	if n := networkLower(p); n != "tcp" {
		q.Set("type", n)
	}
	if path := pathOf(p); path != "" {
		q.Set("path", path)
	}
	if host := hostOf(p); host != "" {
		q.Set("host", host)
	}
	if insecureTrue(p) {
		q.Set("allowInsecure", "1")
	}
	hostPort, _ := joinURIHostPort(p.Server(), p.Port())
	return fmt.Sprintf("trojan://%s@%s?%s#%s", url.PathEscape(p.GetString("password")), hostPort, q.Encode(), name)
}

func hysteria2ToURI(p model.Proxy, name string) string {
	q := url.Values{}
	if sni := p.GetString("sni"); sni != "" {
		q.Set("sni", sni)
	} else if sni := p.GetString("servername"); sni != "" {
		q.Set("sni", sni)
	}
	if obfs := p.GetString("obfs"); obfs != "" {
		q.Set("obfs", obfs)
	}
	if op := p.GetString("obfs-password"); op != "" {
		q.Set("obfs-password", op)
	}
	if insecureTrue(p) {
		q.Set("insecure", "1")
	}
	hostPort, _ := joinURIHostPort(p.Server(), p.Port())
	return fmt.Sprintf("hysteria2://%s@%s?%s#%s", url.PathEscape(p.GetString("password")), hostPort, q.Encode(), name)
}

// insecureTrue 判定节点是否要求跳过证书校验。
// 只采信显式布尔 true，不认字符串 "true" / 1 这类宽松形态，
// 避免把机场填写的 "false" 误判成真。
func insecureTrue(p model.Proxy) bool {
	return p.Get("skip-cert-verify") == true
}

func tuicToURI(p model.Proxy, name string) string {
	q := url.Values{}
	if sni := p.GetString("sni"); sni != "" {
		q.Set("sni", sni)
	}
	// 复用 loonALPN：YAML 解码得到的 alpn 是 []any，只认 []string 会让该分支恒不命中。
	if alpn := loonALPN(p); alpn != "" {
		q.Set("alpn", alpn)
	}
	hostPort, _ := joinURIHostPort(p.Server(), p.Port())
	return fmt.Sprintf("tuic://%s:%s@%s?%s#%s",
		url.PathEscape(p.GetString("uuid")), url.PathEscape(p.GetString("password")),
		hostPort, q.Encode(), name)
}

func ssrToURI(p model.Proxy, name string) (string, error) {
	host := normalizedServer(p)
	if host == "" {
		return "", fmt.Errorf("ssr server 为空")
	}
	password := base64.RawURLEncoding.EncodeToString([]byte(p.GetString("password")))
	body := fmt.Sprintf("%s:%d:%s:%s:%s:%s",
		host,
		p.Port(),
		p.GetString("protocol"),
		cipherOf(p),
		p.GetString("obfs"),
		password,
	)
	q := url.Values{}
	q.Set("remarks", base64.RawURLEncoding.EncodeToString([]byte(p.Name())))
	if v := p.GetString("obfs-param"); v != "" {
		// parser 同时兼容 obfs-param；写两种键名降低外部客户端差异风险。
		q.Set("obfs-param", base64.RawURLEncoding.EncodeToString([]byte(v)))
		q.Set("obfsparam", base64.RawURLEncoding.EncodeToString([]byte(v)))
	}
	if v := p.GetString("protocol-param"); v != "" {
		q.Set("protoparam", base64.RawURLEncoding.EncodeToString([]byte(v)))
	}
	// 兼容 parser：主体 base64，可带 /?params；parser 也会从 fragment 读 name。
	raw := body + "/?" + q.Encode()
	encoded := base64.RawURLEncoding.EncodeToString([]byte(raw))
	return "ssr://" + encoded + "#" + name, nil
}

func hysteriaToURI(p model.Proxy, name string) string {
	q := url.Values{}
	// parser 读取 auth/auth-str/obfs 等通用参数；hysteria v1 认证字段是 auth-str。
	auth := p.GetString("auth-str")
	if auth == "" {
		auth = p.GetString("password")
	}
	if sni := sniOf(p); sni != "" {
		q.Set("peer", sni)
	}
	if alpn := loonALPN(p); alpn != "" {
		q.Set("alpn", alpn)
	}
	if obfs := p.GetString("obfs"); obfs != "" {
		q.Set("obfs", obfs)
	}
	if p.Get("up") != nil {
		q.Set("up", fmt.Sprint(p.Get("up")))
	}
	if p.Get("down") != nil {
		q.Set("down", fmt.Sprint(p.Get("down")))
	}
	if insecureTrue(p) {
		q.Set("insecure", "1")
	}
	hostPort, _ := joinURIHostPort(p.Server(), p.Port())
	// 现有 parser 走 parseHysteria2 分支，要求 userinfo@host:port 形态。
	return fmt.Sprintf("hysteria://%s@%s?%s#%s", url.PathEscape(auth), hostPort, q.Encode(), name)
}

func anytlsToURI(p model.Proxy, name string) string {
	q := url.Values{}
	if sni := sniOf(p); sni != "" {
		q.Set("sni", sni)
	}
	if alpn := loonALPN(p); alpn != "" {
		q.Set("alpn", alpn)
	}
	if insecureTrue(p) {
		q.Set("insecure", "1")
	}
	hostPort, _ := joinURIHostPort(p.Server(), p.Port())
	return fmt.Sprintf("anytls://%s@%s?%s#%s", url.PathEscape(p.GetString("password")), hostPort, q.Encode(), name)
}

func socksToURI(p model.Proxy, name string) (string, error) {
	hostPort, ok := joinURIHostPort(p.Server(), p.Port())
	if !ok {
		return "", fmt.Errorf("socks5 server 为空")
	}
	user := p.GetString("username")
	pass := p.GetString("password")
	if user != "" || pass != "" {
		return fmt.Sprintf("socks5://%s:%s@%s#%s", url.PathEscape(user), url.PathEscape(pass), hostPort, name), nil
	}
	return fmt.Sprintf("socks5://%s#%s", hostPort, name), nil
}

func httpToURI(p model.Proxy, name string) (string, error) {
	hostPort, ok := joinURIHostPort(p.Server(), p.Port())
	if !ok {
		return "", fmt.Errorf("http server 为空")
	}
	scheme := "http"
	if p.Get("tls") == true {
		scheme = "https"
	}
	user := p.GetString("username")
	pass := p.GetString("password")
	if user != "" || pass != "" {
		return fmt.Sprintf("%s://%s:%s@%s#%s", scheme, url.PathEscape(user), url.PathEscape(pass), hostPort, name), nil
	}
	return fmt.Sprintf("%s://%s#%s", scheme, hostPort, name), nil
}

// networkOf 读取传输层类型，兼容 nil。
func networkOf(p model.Proxy) string {
	if v := p.GetString("network"); v != "" {
		return v
	}
	return "tcp"
}

// networkLower 返回归一化（小写、去空白）的传输层名，供所有「按 network 分支」
// 的判据统一使用。
//
// 判据与写出必须同口径：安全闸 lineSkipReason 用小写判定放行 ws，写出侧若再拿
// 原始 networkOf 精确比较 "ws"，network=WS 就会通过闸门却被写成语法合法、却
// 连不上的裸 TCP 行（日志也不会有线索）。Egern 早已因此修过一次，其余平台
// 一并收进这里，不得再各自 ToLower 或各自比较。
func networkLower(p model.Proxy) string {
	return strings.ToLower(strings.TrimSpace(networkOf(p)))
}

// hostOf 从 ws-opts / h2-opts 里读出 host 头。
func hostOf(p model.Proxy) string {
	for _, key := range []string{"ws-opts", "h2-opts"} {
		opts, ok := p.Get(key).(map[string]any)
		if !ok {
			continue
		}
		if h, ok := opts["headers"].(map[string]any); ok {
			if s, ok := h["Host"].(string); ok && s != "" {
				return s
			}
		}
		if hs, ok := opts["host"].([]any); ok && len(hs) > 0 {
			if s, ok := hs[0].(string); ok {
				return s
			}
		}
		if s, ok := opts["host"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// pathOf 从 ws-opts / h2-opts / grpc-opts 里读出路径。
func pathOf(p model.Proxy) string {
	for _, key := range []string{"ws-opts", "h2-opts", "grpc-opts"} {
		opts, ok := p.Get(key).(map[string]any)
		if !ok {
			continue
		}
		for _, f := range []string{"path", "grpc-service-name"} {
			if s, ok := opts[f].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

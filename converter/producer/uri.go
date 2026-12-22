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
	skipped := 0
	for _, p := range ps {
		if normalizedServer(p) == "" || !p.ValidPort() || realityShortIDInvalid(p) || invalidPluginOptsTLS(p) {
			skipped++
			continue
		}
		uri, err := nodeToURI(p)
		if err != nil {
			skipped++
			continue // 单节点失败不中断整批
		}
		b.WriteString(uri)
		b.WriteString("\n")
	}
	if skipped > 0 {
		slog.Warn("无法被 URI 如实表达的节点已跳过", "数量", skipped)
	}
	return []byte(b.String()), nil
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
	case "hysteria2":
		return hysteria2ToURI(p, name), nil
	case "tuic":
		return tuicToURI(p, name), nil
	default:
		return "", fmt.Errorf("P0 暂不输出该协议的 URI: %s", p.Type())
	}
}

func ssToURI(p model.Proxy, name string) (string, error) {
	cipher := p.GetString("cipher")
	if cipher == "" {
		cipher = p.GetString("method")
	}
	userinfo := base64.StdEncoding.EncodeToString([]byte(cipher + ":" + p.GetString("password")))
	userinfo = strings.TrimRight(userinfo, "=")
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
		"net":  networkOf(p),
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
	if n := networkOf(p); n != "" && n != "tcp" {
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
	if n := networkOf(p); n != "" && n != "tcp" {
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

// networkOf 读取传输层类型，兼容 nil。
func networkOf(p model.Proxy) string {
	if v := p.GetString("network"); v != "" {
		return v
	}
	return "tcp"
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

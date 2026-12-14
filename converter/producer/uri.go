package producer

import (
	"encoding/base64"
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
		return vlessToURI(p, name), nil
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
	base := fmt.Sprintf("ss://%s@%s:%d", userinfo, p.Server(), p.Port())
	plugin := strings.TrimSpace(p.GetString("plugin"))
	if plugin == "" {
		return base + "#" + name, nil
	}
	opts, _ := p.Get("plugin-opts").(map[string]any)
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
			pluginValue += ";obfs-host=" + host
		}
	case "v2ray-plugin":
		pluginValue = "v2ray-plugin"
		if host := pluginOptStr("host"); host != "" {
			pluginValue += ";host=" + host
		}
		if path := pluginOptStr("path"); path != "" {
			pluginValue += ";path=" + path
		}
		if opts != nil {
			if tlsV, ok := opts["tls"].(bool); ok && tlsV {
				pluginValue += ";tls"
			}
		}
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
		"add":  p.Server(),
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
	raw := fmt.Sprintf(`{"v":%q,"ps":%q,"add":%q,"port":%q,"id":%q,"aid":%q,"net":%q,"type":"none","host":%q,"path":%q}`,
		"2", obj["ps"], obj["add"], obj["port"], obj["id"], fmt.Sprint(obj["aid"]), obj["net"], obj["host"], obj["path"])
	if p.Get("tls") == true {
		raw = strings.TrimSuffix(raw, "}") + fmt.Sprintf(`,"tls":"tls","sni":%q}`, p.GetString("servername"))
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(raw))
	encoded = strings.TrimRight(encoded, "=")
	return "vmess://" + encoded, nil
}

func vlessToURI(p model.Proxy, name string) string {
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
		ro, _ := p.Get("reality-opts").(map[string]any)
		pbk, _ := ro["public-key"].(string)
		if pbk != "" {
			q.Set("security", "reality")
			q.Set("pbk", pbk)
			if sid, _ := ro["short-id"].(string); sid != "" {
				q.Set("sid", sid)
			}
			if spx, _ := ro["spider-x"].(string); spx != "" {
				q.Set("spx", spx)
			}
		} else {
			slog.Warn("vless reality 缺 public-key，保持 tls", "节点", p.Name())
			if p.Get("tls") == true {
				q.Set("security", "tls")
			}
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
	return fmt.Sprintf("vless://%s@%s:%d?%s#%s", p.GetString("uuid"), p.Server(), p.Port(), q.Encode(), name)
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
	return fmt.Sprintf("trojan://%s@%s:%d?%s#%s", url.PathEscape(p.GetString("password")), p.Server(), p.Port(), q.Encode(), name)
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
	return fmt.Sprintf("hysteria2://%s@%s:%d?%s#%s", url.PathEscape(p.GetString("password")), p.Server(), p.Port(), q.Encode(), name)
}

func tuicToURI(p model.Proxy, name string) string {
	q := url.Values{}
	if sni := p.GetString("sni"); sni != "" {
		q.Set("sni", sni)
	}
	if alpn := p.Get("alpn"); alpn != nil {
		if list, ok := alpn.([]string); ok {
			q.Set("alpn", strings.Join(list, ","))
		}
	}
	return fmt.Sprintf("tuic://%s:%s@%s:%d?%s#%s",
		url.PathEscape(p.GetString("uuid")), url.PathEscape(p.GetString("password")),
		p.Server(), p.Port(), q.Encode(), name)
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

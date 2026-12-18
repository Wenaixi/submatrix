package producer

import (
	"encoding/base64"
	"log/slog"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
)

// yamlMarshalProxies 把 {proxies: [...]} 序列化成 YAML。
// mihomo / Stash / Surfboard 的输出结构一致，共用这一个序列化点。
func yamlMarshalProxies(doc map[string]any) ([]byte, error) {
	return yaml.Marshal(doc)
}

// produceShadowrocket 输出 Shadowrocket 订阅内容。
//
// Shadowrocket 接受的就是节点 URI 列表，因此复用 produceURI 的实现。
// 官方 shadowrocket.js 额外做一些字段清洗（去掉 Shadowrocket 不认的字段），
// 但在 P1 范围内「URI 列表本身正确」已能满足客户端导入，因此先按此实现，
// 深度字段清洗留待后续按需补充。
func produceShadowrocket(ps []model.Proxy, opts Options) ([]byte, error) {
	return produceURI(ps, opts)
}

// produceShadowrocketBase64 输出 base64 包裹的 Shadowrocket 订阅。
// Shadowrocket 也支持 base64 形态，部分场景下更稳妥。
func produceShadowrocketBase64(ps []model.Proxy, opts Options) ([]byte, error) {
	raw, err := produceURI(ps, opts)
	if err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(string(raw))))
	return []byte(encoded), nil
}

// produceSurfboard 输出 Surfboard 配置。
//
// Surfboard 是同源自 Clash 体系的客户端，字段名与 mihomo 高度一致，
// 因此复用 mihomo 的字段清理，只把协议白名单换成 Surfboard 支持的集合。
func produceSurfboard(ps []model.Proxy, opts Options) ([]byte, error) {
	supported := map[string]bool{
		"ss": true, "trojan": true, "vmess": true, "vless": true, "http": true,
		"snell": true, "tuic": true, "socks5": true, "hysteria2": true,
		"wireguard": true,
	}

	cleaned := make([]map[string]any, 0, len(ps))
	skipped := 0
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			continue
		}
		if normalizedServer(p) == "" || !p.ValidPort() || realityShortIDInvalid(p) || invalidPluginOptsTLS(p) {
			skipped++
			continue
		}
		m := p.ToMap()
		m = sanitizeMihomoProxy(m, opts)
		cleaned = append(cleaned, m)
	}
	if skipped > 0 {
		slog.Warn("端口或 server 非法节点已跳过", "数量", skipped)
	}

	doc := map[string]any{"proxies": cleaned}
	return yamlMarshalProxies(doc)
}

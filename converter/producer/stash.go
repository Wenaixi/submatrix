package producer

import (
	"log/slog"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceStash 输出 Stash 配置。
//
// 官方 Stash 生产者（stash.js）的做法是：按 Stash 支持的协议白名单过滤，
// 然后把节点对象直接序列化进 proxies 数组。Stash 的字段名与 Clash.Meta 高度
// 接近（都源自 Clash 体系），因此这里复用 mihomo 的字段清理逻辑，只把
// 协议白名单换成 Stash 的。
func produceStash(ps []model.Proxy, opts Options) ([]byte, error) {
	// Stash 支持的协议白名单，取自官方 stash.js
	supported := map[string]bool{
		"ss": true, "ssr": true, "vmess": true, "socks5": true, "http": true,
		"snell": true, "trojan": true, "tuic": true, "vless": true,
		"wireguard": true, "hysteria": true, "hysteria2": true, "ssh": true,
		"juicity": true, "anytls": true, "tailscale": true,
		"trusttunnel": true, "masque": true, "mieru": true,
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
	return yaml.Marshal(doc)
}

package producer

import (
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceEgern 输出 Egern 配置。
//
// Egern 与 Surge 同源（都是行式格式），字段约定也接近，因此复用 Surge 的
// 行生成逻辑，只把协议白名单换成 Egern 支持的集合。
func produceEgern(ps []model.Proxy, opts Options) ([]byte, error) {
	supported := map[string]bool{
		"ss": true, "ssr": true, "vmess": true, "vless": true, "trojan": true,
		"http": true, "socks5": true, "snell": true, "wireguard": true,
		"hysteria2": true, "tuic": true, "anytls": true, "ssh": true,
	}

	var b strings.Builder
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			continue
		}
		line, ok := surgeLine(p)
		if !ok {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return []byte(b.String()), nil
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

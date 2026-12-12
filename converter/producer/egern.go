package producer

import (
	"log/slog"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceEgern 输出 Egern 配置。
//
// Egern 与 Surge 同源（都是行式格式），字段约定也接近，因此复用 Surge 的
// 行生成逻辑，只把协议白名单换成 Egern 支持的集合。
func produceEgern(ps []model.Proxy, opts Options) ([]byte, error) {
	// supported 必须严格等于「surgeLine 实际实现的协议」，因为本函数复用 surgeLine。
	//
	// 此前这里列了 ssr/snell/wireguard/tuic/anytls/ssh，但 surgeLine 的 switch
	// 没有这些 case（它只实现 ss/vmess/trojan/vless/hysteria2/http/socks5），
	// 于是这些协议走到 default 被静默丢弃。Egern 若确实需要多协议支持，
	// 应该单独实现 egernLine，而不是把协议名加进这份白名单。
	supported := map[string]bool{
		"ss": true, "vmess": true, "trojan": true,
		"vless": true, "http": true, "socks5": true, "hysteria2": true,
	}

	var b strings.Builder
	skipped := 0
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			continue
		}
		// REALITY / 无法表达的 ss 混淆 / hysteria2 混淆：整条跳过，不写降级行。
		if lineSkipReason(p) != "" {
			skipped++
			continue
		}
		line, ok := surgeLine(p)
		if !ok {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	if skipped > 0 {
		slog.Warn("节点无法被 Egern 如实表达，已跳过", "数量", skipped)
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

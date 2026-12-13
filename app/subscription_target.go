package app

import "strings"

// subscriptionTarget 是「通用订阅链接」的一个分发目标。
//
// 每个目标对应一个已落盘的产物文件（由 save 层在检测时生成），
// 通用链接只负责按客户端类型挑一份发出去 —— 运行时绝不重新转换，
// 否则同一次请求的耗时会随节点数线性增长，且与磁盘产物可能不一致。
type subscriptionTarget struct {
	// file 是组产物目录下的文件名。
	file string
	// mediaType 是响应的 Content-Type。
	mediaType string
	// label 用于日志与 /share 页面展示。
	label string
}

// subscriptionTargets 是通用链接支持的分发目标。
//
// 键名同时接受 Sub-Store 风格的 target 参数（如 clash / sing-box / qx），
// 便于用户从旧链接迁移过来。
var subscriptionTargets = map[string]subscriptionTarget{
	"mihomo":        {file: "mihomo.yaml", mediaType: "text/yaml; charset=utf-8", label: "Clash/Mihomo(规则+节点)"},
	"clash":         {file: "mihomo.yaml", mediaType: "text/yaml; charset=utf-8", label: "Clash/Mihomo(规则+节点)"},
	"clashmeta":     {file: "mihomo.yaml", mediaType: "text/yaml; charset=utf-8", label: "Clash/Mihomo(规则+节点)"},
	"stash":         {file: "stash.yaml", mediaType: "text/yaml; charset=utf-8", label: "Stash"},
	"surge":         {file: "surge.conf", mediaType: "text/plain; charset=utf-8", label: "Surge"},
	"qx":            {file: "qx.conf", mediaType: "text/plain; charset=utf-8", label: "Quantumult X"},
	"quantumultx":   {file: "qx.conf", mediaType: "text/plain; charset=utf-8", label: "Quantumult X"},
	"loon":          {file: "loon.conf", mediaType: "text/plain; charset=utf-8", label: "Loon"},
	"sing-box":      {file: "singbox.json", mediaType: "application/json; charset=utf-8", label: "sing-box"},
	"singbox":       {file: "singbox.json", mediaType: "application/json; charset=utf-8", label: "sing-box"},
	"egern":         {file: "egern.yaml", mediaType: "text/yaml; charset=utf-8", label: "Egern"},
	"all":           {file: "all.yaml", mediaType: "text/yaml; charset=utf-8", label: "仅节点(Clash 格式)"},
	"all-raw":       {file: "all-raw.yaml", mediaType: "text/yaml; charset=utf-8", label: "全量节点(含被过滤协议)"},
}

// defaultSubscriptionTarget 是 UA 无法识别时的兜底目标。
//
// 选 mihomo.yaml 而不是 all.yaml：前者是规则 + 节点的完整配置，
// 绝大多数客户端（含不认识的新客户端）导入后行为最接近预期；
// 而只有节点列表会让用户以为「规则丢了」。
const defaultSubscriptionTarget = "mihomo"

// uaRules 是按 User-Agent 识别客户端的分发规则。
//
// 顺序敏感：必须把「更具体的 UA」排在「更宽泛的 UA」之前。
// 例如 sing-box 的 UA 里可能带 clash 字样（部分第三方客户端混用），
// 而 Quantumult X 的 UA 含 "Quantumult"，不先匹配会被后面的通用规则抢走。
//
// 匹配方式是小写子串包含：比正则更便宜，且 UA 里这些品牌名从不出现在
// 别的客户端里 —— 唯一例外是 Shadowrocket 与 Surge 都有 "Subscription"，
// 所以这里只匹配品牌名本身。
var uaRules = []struct {
	substrings []string
	target     string
}{
	// sing-box 系（含 Hiddify 及其衍生客户端）
	{[]string{"sing-box", "singbox", "hiddify", "sfi/", "sfa/"}, "sing-box"},
	// Stash
	{[]string{"stash"}, "stash"},
	// Surge（含 Surge Mac / Surge iOS）
	{[]string{"surge"}, "surge"},
	// Quantumult X / Quantumult
	{[]string{"quantumult"}, "qx"},
	// Loon
	{[]string{"loon"}, "loon"},
	// Egern
	{[]string{"egern"}, "egern"},
	// Shadowrocket：返回 base64 节点列表，这是它唯一接受的订阅格式
	{[]string{"shadowrocket"}, "shadowrocket"},
	// v2rayN / v2rayNG / 各类 base64 订阅客户端
	{[]string{"v2ray", "v2rayng", "v2rayn"}, "base64"},
	// Clash 系放最后：Family / Verge / FlClash / Meta 都含 clash 或 mihomo
	{[]string{"clash", "mihomo", "flclash", "clashx", "verge", "clashforwindows"}, "mihomo"},
}

// shadowrocket 与 base64 这两个目标没有对应的落盘文件，
// 需要由 all.yaml 的节点列表即时编码；在 target 表里单独标记。
var runtimeEncodedTargets = map[string]string{
	"shadowrocket": "base64",
	"base64":       "base64",
}

// resolveSubscriptionTarget 根据显式 target 参数或 User-Agent 选出分发目标。
//
// 优先级：显式 ?target= > UA 识别 > 默认 mihomo。
// 显式参数给了无法识别自己客户端的人一条退路，也让旧订阅链接
// （带 ?target=clash 之类）可以平滑迁移。
func resolveSubscriptionTarget(target, userAgent string) (name string, resolved subscriptionTarget) {
	if t := strings.ToLower(strings.TrimSpace(target)); t != "" {
		if enc, ok := runtimeEncodedTargets[t]; ok {
			return enc + ":runtime", subscriptionTarget{
				mediaType: "text/plain; charset=utf-8",
				label:     "Base64 节点列表",
			}
		}
		if tg, ok := subscriptionTargets[t]; ok {
			return t, tg
		}
		// 未知 target 不报错，落回 UA 识别：用户手抖写错一个值，
		// 不该让整条订阅链接失效。
	}

	ua := strings.ToLower(userAgent)
	for _, rule := range uaRules {
		for _, sub := range rule.substrings {
			if strings.Contains(ua, sub) {
				if enc, ok := runtimeEncodedTargets[rule.target]; ok {
					return enc + ":runtime", subscriptionTarget{
						mediaType: "text/plain; charset=utf-8",
						label:     "Base64 节点列表",
					}
				}
				return rule.target, subscriptionTargets[rule.target]
			}
		}
	}

	return defaultSubscriptionTarget, subscriptionTargets[defaultSubscriptionTarget]
}

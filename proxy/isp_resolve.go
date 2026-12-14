package proxies

import (
	"context"
	"net/http"
	"strings"

	"github.com/Wenaixi/submatrix/assets"
)

// ISP 检测模式。
//
// 设计取舍：用户可能只想用零密钥的本地判定（省流量、离线可用），也可能
// 想完全关掉 ISP 打标（节点多、检测要快）。因此三档而非一个布尔开关。
const (
	// ISPModeAuto 在线优先、失败降级本地 ASN。默认值。
	ISPModeAuto = "auto"
	// ISPModeLocal 只用本地 ASN 库粗判，不发任何外部请求。
	ISPModeLocal = "local"
	// ISPModeOff 完全不查 ISP 类型，节点名不出现 ISP 标签。
	ISPModeOff = "off"
)

// localISPCountryTag 是上游 checkip 对 CN 节点硬编码返回的假国家码。
//
// 它不是国家码也不是国家名，而是「本地 ISP」这句人话。原样传给 Rename 会
// 因不匹配两位字母正则而退化成海盗旗，节点名变成 🏴‍☠Local ISP_1。
const localISPCountryTag = "Local ISP"

// ISPModeOf 解析实际生效的 ISP 模式。
//
// 「显示 ISP 标签」的总开关仍是组级/全局的 isp-check：
// 它关闭时无论 isp-mode 配成什么都一律不查——否则用户明明关了打标，
// 却还在为此消耗网络请求。
func ISPModeOf(ispCheckEnabled bool, mode string) string {
	if !ispCheckEnabled {
		return ISPModeOff
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ISPModeLocal:
		return ISPModeLocal
	case ISPModeOff:
		return ISPModeOff
	default:
		// 未配置、配错、或 auto 都走默认：在线优先、本地兜底。
		return ISPModeAuto
	}
}

// finalizeAnalysis 统一收尾位置分析与 ISP 判定。
//
// 之所以收成一个函数：GetProxyCountry 有多个 return 点（MeAPI 成功、
// 混合检测成功、两者都失败）。把「Local ISP 修复」和「ISP 优先级」
// 写在这个唯一出口，才能保证每个返回路径行为一致——否则修补的往往只是
// 用户碰巧走到的那一条分支。
func finalizeAnalysis(httpClient *http.Client, ispMode, loc, ip, countryCodeTag, ispTag string) (string, string, string, string, error) {
	code := fixLocalISPCountryTag(countryCodeTag, loc)
	if ispMode == ISPModeOff {
		return loc, ip, code, "", nil
	}
	return loc, ip, code, resolveISPTag(httpClient, ispMode, ip, ispTag), nil
}

// fixLocalISPCountryTag 修掉上游 CN 分支返回的 "Local ISP" 假国家码。
//
// 契约：res.Country 必须是两位 ISO 国家码（见 rename_preview_contract_test.go），
// 传中文名会让 CountryCodeToFlag 退化成海盗旗。因此这里不产出「中国」这种
// 文本，而是把假标签换成真实国家码：优先用上游已给出的 loc（仍是 "CN"），
// 其次退回其首两字母（"Local ISP" 的首两字母是 "Lo"，不可直接用，故不取）。
// 两者都拿不到时返回空——宁可显示未知，也不要显示一句不是国家的东西。
func fixLocalISPCountryTag(countryCodeTag, loc string) string {
	if !strings.EqualFold(strings.TrimSpace(countryCodeTag), localISPCountryTag) {
		return countryCodeTag
	}
	if code := normalizeCountryCode(loc); code != "" {
		return code
	}
	return ""
}

// normalizeCountryCode 校验并归一化两位 ISO 国家码。
//
// 传入的可能是 "cn"、"CN²" 等形态。两个必须挡住的坑：
//
//  1. 假标签 "Local ISP" 的前两位恰好是字母 LO —— 只取前两位会把它当成
//     国家码「LO」，从而把一个异常文本洗成一个看似合法的错误国家码。
//  2. 中文名或任意非两位字母的文本都不该被当作国家码。
//
// 因此：整体不是「两位字母 + 可选角标」形态就返回空。
func normalizeCountryCode(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	// 假标签本身一律拒绝，别让它靠「前两位是字母」蒙混过关。
	if strings.EqualFold(v, localISPCountryTag) {
		return ""
	}
	// 允许上游的角标后缀（CN² / HK¹ / HK¹-US⁰），但要求国家码之后
	// 不再是字母——否则 "Local ISP" 这类长文本会再次被截断成两字母。
	if len(v) >= 2 && isTwoASCIILetters(v[:2]) {
		rest := strings.TrimSpace(v[2:])
		if rest == "" || !isASCIILetter(rest[0]) {
			return strings.ToUpper(v[:2])
		}
	}
	return ""
}

// isASCIILetter 判断单个字节是否为 ASCII 字母。
func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// isTwoASCIILetters 判断前两位是否都是 ASCII 字母。
func isTwoASCIILetters(s string) bool {
	if len(s) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

// resolveISPTag 决定最终 ISP 标签。
//
// 优先级（对应 isp-mode）：
//
//	auto  ：在线六源竞速 → 全失败降级本地 ASN → 再失败用上游 checkip 结果
//	local ：只用本地 ASN
//	off   ：返回空（由调用方保证不会走到这里）
//
// 关于上游 ispTag：它是依赖包在用户配置了付费 key 时的结果，格式为
// "[原生|机房]" 这类方括号串。它排在在线免费源之后，因为绝大多数部署
// 根本没配 key（恒为空）；一旦有值，说明做了更精确的判定，值得采用。
//
// 【为何 ip 为空仍要查】六个源里 ident.me 等本来就是「查询请求方自己出口」，
// 不需要 IP 参数；探测请求又总是经节点代理发出，所以「我的 IP 是多少」
// 天然等于节点出口 IP。若因为没有外部 IP 就完全不查，会让一多半节点
// 白白丢掉 ISP 标签——而这正是零密钥方案的价值所在。
func resolveISPTag(httpClient *http.Client, ispMode, ip, upstreamTag string) string {
	if ispMode == ISPModeLocal {
		return localISPTag(ip)
	}

	if online := queryISPOnline(context.Background(), httpClient, ip); online != "" {
		return online
	}
	if local := localISPTag(ip); local != "" {
		return local
	}
	return normalizeUpstreamISPTag(upstreamTag)
}

// normalizeUpstreamISPTag 把上游 checkip 的方括号标签归一化到四分类。
//
// 上游来源（已查依赖包 checkip@v0.5.6 pkg/ipinfo）：
//   - formatISPInfo() 拼 "[原生|机房]" / "[广播|住宅拨号]" 等，左段是原生/广播，
//     右段是 Details（移动/政府/银行/军事/教育/商宽/住宅拨号/住宅/机房/未知）。
//   - mergeISPTag() 在 CF 双出口时才拼成 "[A|机房]¹[B|住宅]⁰" 这类复合串。
//
// 归一化只取第一个方括号里的右段映射，认不出返回空串——绝不把
// 方括号脏串原样透传进节点名。已是四分类原字面也直接认（防御性）。
func normalizeUpstreamISPTag(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// 已是四分类：直接返回
	switch s {
	case assets.ISPResidential, assets.ISPMobile, assets.ISPBusiness, assets.ISPHosting:
		return s
	}
	// 抽第一个 [... ] 段
	start := strings.IndexByte(s, '[')
	if start < 0 {
		return ""
	}
	rest := s[start+1:]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return ""
	}
	inner := strings.TrimSpace(rest[:end])
	if inner == "" {
		return ""
	}
	// "[原生|机房]"：右段才是分类；单段如 "[未知]" 直接映
	parts := strings.Split(inner, "|")
	detail := strings.TrimSpace(parts[len(parts)-1])
	// 上游 Details → 本仓四分类
	switch detail {
	case "移动":
		return assets.ISPMobile
	case "住宅", "住宅拨号":
		return assets.ISPResidential
	case "机房":
		return assets.ISPHosting
	case "商宽", "政府", "银行", "军事", "教育":
		return assets.ISPBusiness
	}
	// 认不出（未知类）：返回空，不打标签
	return ""
}

// localISPTag 用内嵌/已下载的 ASN 库做零成本粗判。
//
// 库缺失、IP 非法、无记录时返回空串，绝不报错——本地库是降级路径，
// 它的缺席不应该让一次节点检测失败。
func localISPTag(ip string) string {
	_, org, ok := assets.LookupASN(nil, ip)
	if !ok {
		return ""
	}
	return assets.ClassifyOrgByASN(org)
}

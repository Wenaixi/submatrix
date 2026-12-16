package assets

import (
	"regexp"
	"strings"
)

// ISP 类型本地降级已删除（r8glue-11，二选一取「只留在线判定」）：
// GeoLite2-ASN 库的下载更新（UpdateGeoLite2ASNDB）与本地 LookupASN 降级路径
// 整段删除，reader 替换竞态随之消失、不再需要修复。ISP 标签只由在线免费源
// 与上游 checkip 结果判定，全失败时不打标签——名称口径与此一致：
// isp-mode 的 auto/local 都只描述在线路径（见 proxy/isp_resolve.go）。
// ClassifyOrgByASN 与四分类常量保留：它们是纯函数，不依赖任何库文件，
// 在线源返回组织名时仍可复用其分类逻辑。

// ISP 四分类文案的唯一真值来源。
//
// 放在 assets 是因为 proxy 已经 import 本包（反向 import 会成环），
// proxy/isp_quality.go 对这组常量做别名引用，保证在线判定与本地降级
// 输出的标签字符串绝不会各写一份、慢慢漂移。
const (
	ISPResidential = "住宅"
	ISPMobile      = "移动网络"
	ISPBusiness    = "商业"
	ISPHosting     = "机房"
)

// 主机商关键字：命中即判机房。
//
// 收窄说明：裸 "cloud" / "server" 子串会误伤 Google LLC（搜索业务）、
// Google Cloud 之外的含「cloud」子串的住宅运营商品牌名（如 Cloudflare
// 本身是 CDN 不是机房出口定义域），故改为词界匹配 + 具体厂商短语。
// 具体厂商名（vultr/digitalocean 等）几乎不与住宅运营商撞名，仍可用子串。
var hostingOrgKeywords = []string{
	"vultr", "digitalocean", "digital ocean", "amazon", "aws", "azure",
	"microsoft", "oracle", "linode",
	"hetzner", "ovh", "contabo", "bandwagon", "racknerd",
	"colocation", "choopa", "leaseweb", "equinix",
	"datacenter", "data center", "vps", "idc", "ionos", "scaleway",
	"upcloud", "kamatera", "hostwinds", "hostinger", "fastly",
	"ucloud",
}

// hostingOrgWordBoundary 需要词界匹配的词：单独 "cloud" / "server" /
// "hosting" / "google" / "akamai" / "cloudflare" 等泛词，子串命中过宽
// （hosting 含 google 子串已单列；裸 cloud 会命中含 cloud 子串的任意品牌）。
var hostingOrgWordRE = regexp.MustCompile(`(?i)(^|[^a-z0-9])(google cloud|tencent cloud|huawei cloud|kingsoft cloud|baidu cloud|alibaba cloud|aliyun|google llc|cloudflare|akamai|hosting|cloud|server)([^a-z0-9]|$)`)

// 移动运营商关键字：命中即判移动网络。
// 需排在主机商之后判断，避免 "China Mobile Cloud" 这类混合名字抢跑。
var mobileOrgKeywords = []string{
	"china mobile", "china unicom", "china telecom", "cmcc",
	"mobile", "wireless", "cellular", "t-mobile", "verizon wireless",
	"at&t mobility", "vodafone", "orange sa", "telefonica", "kddi",
}

// ClassifyOrgByASN 用 ASN 组织名做本地粗判：主机商 → 机房，运营商 → 移动网络，
// 组织名能识别为商用网络的关键字 → 商业，其余按住宅兜底。
//
// 返回空字符串表示无法判定（组织名为空），此时调用方不打 ISP 标签。
func ClassifyOrgByASN(org string) string {
	o := strings.ToLower(strings.TrimSpace(org))
	if o == "" {
		return ""
	}
	for _, kw := range hostingOrgKeywords {
		if strings.Contains(o, kw) {
			return ISPHosting
		}
	}
	if hostingOrgWordRE.MatchString(org) {
		// 词界命中 cloud/server/hosting 等泛词，或 google llc / akamai 等具体短语。
		// 例外：纯 "Google LLC"（搜索公司本体）与 "Google Cloud Platform" 的云业务
		// 都算机房侧，这是有意的——Google Cloud 与 Google LLC 的 ASN 多为云网段。
		return ISPHosting
	}
	for _, kw := range mobileOrgKeywords {
		if strings.Contains(o, kw) {
			return ISPMobile
		}
	}
	// 常见商用/机构关键字（教育、政府、银行、企业专线）。
	// 注意：不收裸 "company" / "corporation" 子串——Comcast Corporation、
	// Verizon Communications 等住宅/移动运营商都带 Corporation 后缀，
	// 收了它们会把住宅宽带误判成商业。大学/银行/政府等词边界更具体。
	businessOrgs := []string{
		"university", "college", "school", "government", "gov", "ministry",
		"bank", "financial", "education", "research", "institute",
		"enterprise",
	}
	for _, kw := range businessOrgs {
		if strings.Contains(o, kw) {
			return ISPBusiness
		}
	}
	// 剩下的大多是国家运营商宽带（如 Chinanet、China169、Comcast 等），按住宅。
	return ISPResidential
}

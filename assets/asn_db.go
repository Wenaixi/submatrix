package assets

import (
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/oschwald/maxminddb-golang/v2"
)

// ASN 记录结构（GeoLite2-ASN.mmdb 的 record 字段）。
//
// 只需自治域号与组织名：判定「机房还是住宅/商用」靠的就是组织名里的主机商
// 关键字，不需要更细的网段元数据。
type asnRecord struct {
	ASN uint   `maxminddb:"autonomous_system_number"`
	Org string `maxminddb:"autonomous_system_organization"`
}

// asnReader 缓存已打开的 ASN 库，避免每个节点都重新打开 / 解压。
//
// 为什么缓存：一次检测可能跑上千个节点，每次都 os.Stat + maxminddb.Open
// 是纯浪费；库整体只读，共享一个 Reader 是安全的。
var (
	asnOnce   sync.Mutex
	asnReader *maxminddb.Reader
	asnPath   string
)

// LookupASN 查询 IP 的自治域号与组织名，供本地 ISP 判定作为降级路径使用。
//
// 返回 ok=false 的情形包括：未打开数据库、IP 不合法、
// 或该 IP 在库中无记录。调用方据此继续走在线结果或干脆不打标签——
// 本函数绝不返回错误，也绝不 panic。
func LookupASN(db *maxminddb.Reader, ip string) (asn uint, org string, ok bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || !addr.IsValid() {
		return 0, "", false
	}

	reader := db
	if reader == nil {
		reader = openASNReader()
	}
	if reader == nil {
		return 0, "", false
	}

	var rec asnRecord
	res := reader.Lookup(addr.Unmap())
	if !res.Found() {
		return 0, "", false
	}
	if err := res.Decode(&rec); err != nil {
		return 0, "", false
	}
	if rec.ASN == 0 && rec.Org == "" {
		return 0, "", false
	}
	return rec.ASN, strings.TrimSpace(rec.Org), true
}

// openASNReader 按需打开一次 ASN 库。
//
// 库是运行时下载的可选资源，因此「找不到」是正常状态而非错误：
// 返回 nil 让上层静默降级，不阻塞检测、不打错误日志刷屏。
func openASNReader() *maxminddb.Reader {
	asnOnce.Lock()
	defer asnOnce.Unlock()

	if asnReader != nil {
		return asnReader
	}
	if asnPath == "" {
		asnPath = resolveASNPath()
	}
	if asnPath == "" {
		return nil
	}
	if _, err := os.Stat(asnPath); err != nil {
		return nil
	}
	reader, err := maxminddb.Open(asnPath)
	if err != nil {
		return nil
	}
	asnReader = reader
	return asnReader
}

// resolveASNPath 返回 ASN 库应存放的位置，与 Country 库同目录。
func resolveASNPath() string {
	countryPath, err := resolveDBPath()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(countryPath), "GeoLite2-ASN.mmdb")
}

// CloseASNReader 关闭缓存的 ASN 库阅读器，供测试与优雅退出时释放句柄。
func CloseASNReader() {
	asnOnce.Lock()
	defer asnOnce.Unlock()
	if asnReader != nil {
		_ = asnReader.Close()
		asnReader = nil
	}
}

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

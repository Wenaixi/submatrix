package assets

import (
	"net/netip"
	"os"
	"path/filepath"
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
// 返回 ok=false 的情形包括：未打开数据库、库文件缺失、IP 不合法、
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
// 覆盖主流 VPS／云厂商与常见机场落地机房。顺序无意义，
// 统一转小写后做子串匹配——组织名字段通常是
// "DigitalOcean, LLC" / "Vultr Holdings Corporation" 这类全称。
var hostingOrgKeywords = []string{
	"vultr", "digitalocean", "digital ocean", "amazon", "aws", "azure",
	"microsoft", "google cloud", "google llc", "google", "oracle", "linode",
	"hetzner", "ovh", "contabo", "cloudflare", "bandwagon", "racknerd",
	"colocation", "choopa", "leaseweb", "equinix", "hosting", "datacenter",
	"data center", "server", "vps", "cloud", "idc", "ionos", "scaleway",
	"upcloud", "kamatera", "hostwinds", "hostinger", "akamai", "fastly",
	"tencent cloud", "alibaba", "aliyun", "huawei cloud", "ucloud",
	"kingsoft cloud", "bytedance", "baidu cloud",
}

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
	for _, kw := range mobileOrgKeywords {
		if strings.Contains(o, kw) {
			return ISPMobile
		}
	}
	// 常见商用/机构关键字（教育、政府、银行、企业专线）。
	businessOrgs := []string{
		"university", "college", "school", "government", "gov", "ministry",
		"bank", "financial", "education", "research", "institute",
		"enterprise", "corporation", "company", "business",
	}
	for _, kw := range businessOrgs {
		if strings.Contains(o, kw) {
			return ISPBusiness
		}
	}
	// 剩下的大多是国家运营商宽带（如 Chinanet、China169、Comcast 等），按住宅。
	return ISPResidential
}

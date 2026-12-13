package proxies

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wenaixi/submatrix/assets"
)

// ISP 类型标签。
//
// 四分类对齐 FlClash 的 IpType 枚举（residential/mobile/business/hosting），
// 项目里节点名是中文界面，故直接用中文文案作为 ISP 标签值。
//
// 为什么不要「家宽」：原始需求曾写作「家宽/机房」，但家宽只是住宅的一种；
// 移动网络同样跑在住宅/家庭场景下，若硬塞进「家宽」会把「这是机场机房」
// 与「这是运营商住宅出口」两类最关键的信息混为一谈。四分类各自独立，
// 用户一眼能分出「机房 IP（易被封）」和「真住宅 IP」。
//
// 真值定义在 assets 包（本包已依赖它），这里只做别名，避免两处各写一份中文串。
const (
	// ISPResidential 住宅/家宽出口，通常来自运营商宽带。
	ISPResidential = assets.ISPResidential
	// ISPMobile 移动网络出口（4G/5G 热点、运营商移动 APN）。
	ISPMobile = assets.ISPMobile
	// ISPBusiness 商用网络出口（企业专线、教育网、政府、银行等）。
	ISPBusiness = assets.ISPBusiness
	// ISPHosting 机房/云主机出口，机场 VPS 绝大多数落在这里。
	ISPHosting = assets.ISPHosting
)

// ispSourceTimeout 是单个探源的超时。
//
// 取 4 秒：免费公共 API 的响应通常在 100ms~1.5s，但被限流或走代理链路时
// 会明显变慢。再长就会把整轮节点检测拖住——ISP 只是标签，不值得为它排队。
const ispSourceTimeout = 4 * time.Second

// ispMaxConcurrent 限制同时在飞的探源数量（对齐 FlClash 的 outboundIpConcurrency）。
//
// 一个节点要打三条不同域名的请求，节点数 × 源数会瞬间放大连接数；
// 3 路并发足够让最快的一个先回来，又不至于把代理链路和小鸡带宽打满。
const ispMaxConcurrent = 3

// ispMaxBody 限制单次响应体大小，防止大 JSON／错误页吃内存。
const ispMaxBody = 64 << 10

// ispSourceResult 是单个探源的归一化结果。
//
// 所有源字段名各不相同，直接在各解析函数里归约成这几个语义位，
// 归并逻辑（classifyISPType）因此只需写一遍，新增源只加一个解析函数。
type ispSourceResult struct {
	// Hosting 为 true 表示该源明确声明这是机房/数据中心出口。
	Hosting bool
	// Mobile 为 true 表示该源明确声明这是移动网络出口。
	Mobile bool
	// DeclaredType 是源直接声明的类型原值（hosting/mobile/isp/business/...），
	// 小写、已裁剪；为空表示该源没有给出类型。
	DeclaredType string
	// ResidentialHint 表示该源给了「既非机房也非移动」的明确住宅信号。
	// ip-api 的 hosting=false && mobile=false 属于此类推断值。
	ResidentialHint bool
}

// ispDeclaredType 把各源五花八门的类型串归一化成四分类之一。
//
// 返回空字符串表示「无法归类」，交给上层继续尝试别的源，
// 而不是猜一个值污染节点名。
func ispDeclaredType(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "hosting", "datacenter", "data-center", "data center":
		return ISPHosting
	case "mobile", "cellular":
		return ISPMobile
	case "isp", "residential", "residence", "household":
		return ISPResidential
	case "business", "commercial", "education", "government", "banking", "organization":
		return ISPBusiness
	}
	return ""
}

// classifyISPType 是所有探源共用的归并逻辑，对齐 FlClash 的 _pickType：
//
//  1. 任一方明确声明机房 → 机房（机房信号最强，误判代价最低）
//  2. 否则任一方声明移动 → 移动网络
//  3. 否则按各源声明的类型值映射（isp→住宅，business 等→商业，hosting→机房）
//  4. 最后，若只有 ip-api 那种「hosting=false && mobile=false」的推断值 → 住宅
//
// 顺序不能颠倒：hosting 与 mobile 都可能为真（移动运营商的机房出口），
// 此时按「机房」判更符合用户选节点的目的（避开被流媒体封禁的 IP）。
func classifyISPType(results []ispSourceResult) string {
	declared := ""
	hasResidentialHint := false
	for _, r := range results {
		if r.Hosting {
			return ISPHosting
		}
		if declared == "" {
			declared = ispDeclaredType(r.DeclaredType)
		}
		if r.ResidentialHint {
			hasResidentialHint = true
		}
	}
	for _, r := range results {
		if r.Mobile {
			return ISPMobile
		}
	}
	if declared != "" {
		return declared
	}
	// 没有任何源明确给出类型，但有人给了「非机房非移动」的否定信号：
	// 这只能推出「不太像机房」，仍然是住宅的合理兜底。
	if hasResidentialHint {
		return ISPResidential
	}
	// 完全没有任何可用信号：返回空，调用方退回本地 ASN 或干脆不显示标签。
	return ""
}

// 探源定义与此前梳理的 FlClash 六个免费端点一致。
//
// 为什么全都查「请求方自己的出口 IP」：本项目的探测请求本身就经过节点代理发出去
// （caller 传入的是挂了该节点 transport 的 httpClient），所以「我的 IP 是什么」
// 天然等于节点出口 IP，无需额外解析节点内网地址。ident.me 这类只回自己的源
// 因此同样是有效数据源。
var ispProbes = []struct {
	name    string
	needsIP bool
	build   func(ip string) string
	parse   func(body []byte) (ispSourceResult, bool)
}{
	{"ip-api.com", true, func(ip string) string {
		// fields 限定只取需要的字段，响应体更小、更快。
		return "http://ip-api.com/json/" + ip + "?fields=status,isp,org,as,mobile,proxy,hosting"
	}, parseIPAPI},
	{"ipquery.io", true, func(ip string) string {
		return "https://api.ipquery.io/" + ip + "?format=json"
	}, parseIPQuery},
	{"iplocate.io", true, func(ip string) string {
		return "https://iplocate.io/api/lookup/" + ip
	}, parseIPLocate},
	{"proxycheck.io", true, func(ip string) string {
		return "https://proxycheck.io/v3/" + ip
	}, parseProxyCheck},
	{"ipapi.is", true, func(ip string) string {
		return "https://api.ipapi.is/?q=" + ip
	}, parseIPAPIIs},
	{"ident.me", false, func(string) string {
		// ident.me 只回答「请求方自己」，没有 IP 路径参数。
		return "https://ident.me/json"
	}, parseIdentMe},
}

// queryISPOnline 并发竞速查询，返回先到且能归类的结果。
//
// 语义：并发上限 ispMaxConcurrent，某一路成功即取消其余（对齐 FlClash 的
// 「先到先得，取消败者」，避免无谓地继续占用代理链路与免费额度）。
// 全部失败返回空字符串，调用方据此降级到本地 ASN。
//
// ip 为空时只跑「查询请求方自己」的源：带 IP 路径参数的端点拼空串会
// 打到非法 URL，白白浪费一次请求。ident.me 这类源恰好不需要 IP。
func queryISPOnline(ctx context.Context, client *http.Client, ip string) string {
	if client == nil {
		return ""
	}

	probes := ispProbes
	if strings.TrimSpace(ip) == "" {
		probes = nil
		for _, p := range ispProbes {
			if p.needsIP {
				continue
			}
			probes = append(probes, p)
		}
		if len(probes) == 0 {
			return ""
		}
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type answer struct {
		result ispSourceResult
		ok     bool
	}
	answers := make(chan answer, len(probes))

	var wg sync.WaitGroup
	sem := make(chan struct{}, ispMaxConcurrent)
	for _, p := range probes {
		// 快照循环变量：Go 1.22 起 for-range 变量按轮次新建，此处再显式拷贝
		// 只是为了可读性，不影响正确性。
		probe := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-cctx.Done():
				return
			}

			res, ok := fetchISPProbe(cctx, client, probe.build(ip), probe.parse)
			select {
			case answers <- answer{result: res, ok: ok}:
			case <-cctx.Done():
			}
		}()
	}

	go func() {
		wg.Wait()
		close(answers)
	}()

	// 收集全部可用结果再统一归并：多源交叉比「单个最快源说了算」稳。
	// 机房信号尤其如此：一个源说机房就该判机房，不必等其它源。
	var collected []ispSourceResult
	for a := range answers {
		if !a.ok {
			continue
		}
		collected = append(collected, a.result)
		// 拿到明确的机房信号即可提前收工，取消剩余探源。
		if a.result.Hosting {
			cancel()
			return ISPHosting
		}
	}
	return classifyISPType(collected)
}

// fetchISPProbe 执行单个探源请求并解析。
//
// 任何一步失败都返回 ok=false：ISP 标签是锦上添花，宁可不打标，
// 也不能让一次超时或一段 HTML 错误页打断节点检测。
func fetchISPProbe(ctx context.Context, client *http.Client, url string, parse func([]byte) (ispSourceResult, bool)) (ispSourceResult, bool) {
	var zero ispSourceResult

	sctx, cancel := context.WithTimeout(ctx, ispSourceTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(sctx, http.MethodGet, url, nil)
	if err != nil {
		return zero, false
	}
	// 部分免费源对非浏览器 UA 更严格，统一带一个常见 UA。
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return zero, false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return zero, false
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, ispMaxBody))
	if err != nil {
		return zero, false
	}
	return parse(body)
}

// parseIPAPI 解析 ip-api.com。
//
// 字段：status / isp / org / as / mobile / proxy / hosting。
// 判定：hosting、mobile 是明确布尔；二者皆 false 时属于「住宅推断值」。
func parseIPAPI(body []byte) (ispSourceResult, bool) {
	var raw struct {
		Status  string `json:"status"`
		Isp     string `json:"isp"`
		Org     string `json:"org"`
		As      string `json:"as"`
		Mobile  bool   `json:"mobile"`
		Proxy   bool   `json:"proxy"`
		Hosting bool   `json:"hosting"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ispSourceResult{}, false
	}
	if !strings.EqualFold(raw.Status, "success") {
		return ispSourceResult{}, false
	}
	res := ispSourceResult{Hosting: raw.Hosting, Mobile: raw.Mobile}
	// proxy=true 且既非机房也非移动，说明是 VPN/代理池，按机房处理更稳妥。
	if raw.Proxy && !raw.Hosting && !raw.Mobile {
		res.Hosting = true
	}
	if !raw.Hosting && !raw.Mobile {
		res.ResidentialHint = true
	}
	return res, true
}

// parseIPQuery 解析 ipquery.io：risk.is_datacenter、risk.is_mobile。
func parseIPQuery(body []byte) (ispSourceResult, bool) {
	var raw struct {
		Risk struct {
			IsDatacenter bool `json:"is_datacenter"`
			IsMobile     bool `json:"is_mobile"`
		} `json:"risk"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ispSourceResult{}, false
	}
	if !raw.Risk.IsDatacenter && !raw.Risk.IsMobile {
		// 该源没有给出任何类型信号，交回上层继续看别的源。
		return ispSourceResult{}, false
	}
	return ispSourceResult{
		Hosting: raw.Risk.IsDatacenter,
		Mobile:  raw.Risk.IsMobile,
	}, true
}

// parseIPLocate 解析 iplocate.io：privacy.is_hosting、company.type、asn.type。
func parseIPLocate(body []byte) (ispSourceResult, bool) {
	var raw struct {
		Privacy struct {
			IsHosting bool `json:"is_hosting"`
		} `json:"privacy"`
		Company struct {
			Type string `json:"type"`
		} `json:"company"`
		Asn struct {
			Type string `json:"type"`
		} `json:"asn"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ispSourceResult{}, false
	}
	res := ispSourceResult{
		Hosting:      raw.Privacy.IsHosting,
		DeclaredType: raw.Company.Type,
	}
	if res.DeclaredType == "" {
		res.DeclaredType = raw.Asn.Type
	}
	// company.type / asn.type 里出现 hosting 也直接算机房。
	if ispDeclaredType(res.DeclaredType) == ISPHosting {
		res.Hosting = true
	}
	if ispDeclaredType(res.DeclaredType) == ISPMobile {
		res.Mobile = true
	}
	if !res.Hosting && !res.Mobile && res.DeclaredType == "" {
		return ispSourceResult{}, false
	}
	return res, true
}

// parseProxyCheck 解析 proxycheck.io v3：detections.hosting、network.type。
func parseProxyCheck(body []byte) (ispSourceResult, bool) {
	var raw struct {
		Detections struct {
			Hosting bool `json:"hosting"`
		} `json:"detections"`
		Network struct {
			Type string `json:"type"`
		} `json:"network"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ispSourceResult{}, false
	}
	res := ispSourceResult{
		Hosting:      raw.Detections.Hosting,
		DeclaredType: raw.Network.Type,
	}
	if ispDeclaredType(res.DeclaredType) == ISPMobile {
		res.Mobile = true
	}
	if !res.Hosting && !res.Mobile && res.DeclaredType == "" {
		return ispSourceResult{}, false
	}
	return res, true
}

// parseIPAPIIs 解析 ipapi.is：is_datacenter、is_mobile、company.type。
func parseIPAPIIs(body []byte) (ispSourceResult, bool) {
	var raw struct {
		IsDatacenter bool `json:"is_datacenter"`
		IsMobile     bool `json:"is_mobile"`
		Company      struct {
			Type string `json:"type"`
		} `json:"company"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ispSourceResult{}, false
	}
	res := ispSourceResult{
		Hosting:      raw.IsDatacenter,
		Mobile:       raw.IsMobile,
		DeclaredType: raw.Company.Type,
	}
	if !res.Hosting && !res.Mobile && res.DeclaredType == "" {
		return ispSourceResult{}, false
	}
	return res, true
}

// parseIdentMe 解析 ident.me/json：type 字段（residential/hosting/...）。
func parseIdentMe(body []byte) (ispSourceResult, bool) {
	var raw struct {
		Type string `json:"type"`
		Aso  string `json:"aso"`
		Asn  int    `json:"asn"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ispSourceResult{}, false
	}
	if raw.Type == "" {
		return ispSourceResult{}, false
	}
	res := ispSourceResult{DeclaredType: raw.Type}
	switch ispDeclaredType(raw.Type) {
	case ISPHosting:
		res.Hosting = true
	case ISPMobile:
		res.Mobile = true
	}
	return res, true
}

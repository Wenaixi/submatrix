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
//  1. hosting/mobile 同门槛：≥2 源声明（或仅一源有信号且为该类）才定性；
//     单源 hosting/mobile 均不得一票否决，须集齐后按声明投票归并。
//  2. 否则按各源声明的类型值映射多数票（isp→住宅，business 等→商业，
//     hosting→机房，mobile→移动）
//  3. 最后，若只有 ip-api 那种「hosting=false && mobile=false」的推断值 → 住宅
//
// 顺序不能颠倒：hosting 与 mobile 都可能为真（移动运营商的机房出口），
// 此时按「机房」判更符合用户选节点的目的（避开被流移动封禁的 IP）。
//
// hosting 归一化统一收口于此（r8checkplat-10）：各解析器只填 DeclaredType，
// 不再直转 Hosting/Mobile 布尔（删 parseIPLocate 的布尔直转等）；
// 本函数把 DeclaredType 的 hosting/mobile 变体一并算入优先序，
// 与布尔字段同口径——解析器改口径只改 DeclaredType 填写，不碰归并。
func classifyISPType(results []ispSourceResult) string {
	declared := ""
	hasResidentialHint := false
	// 机房门槛：hosting 须 ≥2 源，或集齐后仅一源有信号且为 hosting 才定性机房；
	// 单源 hosting 不得一票否决压过其余源（1 hosting + 2 residential 走下方投票）。
	hostingVotes, mobileVotes, signalCount := 0, 0, 0
	for _, r := range results {
		if r.Hosting || ispDeclaredType(r.DeclaredType) == ISPHosting {
			hostingVotes++
		}
		if r.Mobile || ispDeclaredType(r.DeclaredType) == ISPMobile {
			mobileVotes++
		}
		if r.ResidentialHint {
			hasResidentialHint = true
		}
		if r.Hosting || r.Mobile || r.ResidentialHint || ispDeclaredType(r.DeclaredType) != "" {
			signalCount++
		}
	}
	if hostingVotes >= 2 || (signalCount == 1 && hostingVotes == 1) {
		return ISPHosting
	}
	if mobileVotes >= 2 || (signalCount == 1 && mobileVotes == 1) {
		return ISPMobile
	}
	// 多源投票（修复 declared 漂移破口）：统计各源归一化声明的票数取多数，
	// 而非取第一个非空声明——到达顺序由 sem 与网络决定，先到先得会让同一 IP
	// 时而住宅时而商业。平局时按固定序 商业&gt;移动&gt;住宅&gt;机房 打破，与到达序无关；
	// 机房须严格多票（或上方 ≥2 门槛）才胜出，单票平局不判机房；Mobile 同门槛。
	// Mobile 与 hosting 同门槛：≥2 源 mobile（或仅一源有信号且为 mobile）
	// 才定性移动；单源 mobile 不得一票否决，落下方投票（1 mobile+2 isp→住宅）。
	votes := map[string]int{}
	for _, r := range results {
		if d := ispDeclaredType(r.DeclaredType); d != "" {
			votes[d]++
		}
		// Mobile 布尔（无 DeclaredType 时）亦计一票，与 DeclaredType=="mobile" 同口径；
		// 两者同时出现只计一次（DeclaredType 已计入 mobile 时不重复计布尔）。
		if r.Mobile && ispDeclaredType(r.DeclaredType) != ISPMobile {
			votes[ISPMobile]++
		}
	}
	best := 0
	// 平局固定序 商业&gt;移动&gt;住宅&gt;机房：机房须严格多票才胜出，单票平局不判机房。
	for _, cand := range []string{ISPBusiness, ISPMobile, ISPResidential, ISPHosting} {
		if votes[cand] > best {
			best, declared = votes[cand], cand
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

// 探源定义：原 FlClash 六源中 ip-api.com 已移出——其免费端点只有明文 HTTP，
// HTTPS 属付费 Pro（pro.ip-api.com 需 key），免费 HTTPS 请求直接 403；
// 明文查询会把节点出口 IP 裸发给第三方，故整源移除（parseIPAPI 保留仅供单测/将来 Pro 接入）。
// 余下五源均为 HTTPS。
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
	// 不再单源 hosting 即提前 return——单源声明可能误报，须集齐后由
	// classifyISPType 按 ≥2 源/多数票定性（见该函数门槛注释）。
	var collected []ispSourceResult
	for a := range answers {
		if !a.ok {
			continue
		}
		collected = append(collected, a.result)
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
	// 只填 DeclaredType（r8checkplat-10）：hosting/mobile 布尔归一为声明，
	// 归一化统一交 classifyISPType。双 false 的住宅推断仍保留 ResidentialHint。
	// proxy 字段刻意不采信：探测请求本身就经节点代理发出，该标志对本项目近乎恒真，
	// 拿它冒充机房信号会系统性高报「机房」；只认 hosting/mobile 两个明确字段。
	res := ispSourceResult{}
	switch {
	case raw.Hosting:
		res.DeclaredType = "hosting"
	case raw.Mobile:
		res.DeclaredType = "mobile"
	}
	_ = raw.Proxy
	if !raw.Hosting && !raw.Mobile {
		res.ResidentialHint = true
	}
	return res, true
}

// parseIPQuery 解析 ipquery.io：risk.is_datacenter、risk.is_mobile（及
// is_residential 若有）。用 *bool 区分字段缺失与显式 false：显式双 false
// （is_datacenter=false 且 is_mobile=false，或等价 is_residential=true）
// 产 ResidentialHint 票交归并兜底为住宅；字段缺失不产信号。
// ipquery 真实返回还带 risk.is_residential/is_business 等，顺带兼容。
func parseIPQuery(body []byte) (ispSourceResult, bool) {
	var raw struct {
		Risk struct {
			IsDatacenter  *bool `json:"is_datacenter"`
			IsMobile      *bool `json:"is_mobile"`
			IsResidential *bool `json:"is_residential"`
			IsBusiness    *bool `json:"is_business"`
			IsHosting     *bool `json:"is_hosting"`
		} `json:"risk"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ispSourceResult{}, false
	}
	dc := raw.Risk.IsDatacenter != nil && *raw.Risk.IsDatacenter
	mob := raw.Risk.IsMobile != nil && *raw.Risk.IsMobile
	hr := raw.Risk.IsHosting != nil && *raw.Risk.IsHosting
	if dc || hr {
		return ispSourceResult{DeclaredType: "hosting"}, true
	}
	if mob {
		return ispSourceResult{DeclaredType: "mobile"}, true
	}
	if raw.Risk.IsBusiness != nil && *raw.Risk.IsBusiness {
		return ispSourceResult{DeclaredType: "business"}, true
	}
	// 显式双 false => ResidentialHint（需两字段都出现，缺失不算）。
	explicitBothFalse := raw.Risk.IsDatacenter != nil && raw.Risk.IsMobile != nil && !dc && !mob
	if explicitBothFalse || (raw.Risk.IsResidential != nil && *raw.Risk.IsResidential) {
		return ispSourceResult{ResidentialHint: true}, true
	}
	if raw.Risk.IsDatacenter == nil && raw.Risk.IsMobile == nil && raw.Risk.IsResidential == nil {
		return ispSourceResult{}, false
	}
	// 仅一字段显式 false、另一缺失：不产结论。
	return ispSourceResult{}, false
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
	// 只填 DeclaredType 与原始 is_hosting 布尔，不再在此把 type 字符串
	// 直转 Hosting/Mobile（r8checkplat-10）：hosting/mobile 归一化统一
	// 收口 classifyISPType，两处口径漂移的坑只留一个入口。
	declared := raw.Company.Type
	if declared == "" {
		declared = raw.Asn.Type
	}
	if raw.Privacy.IsHosting {
		declared = "hosting"
	}
	if declared == "" {
		return ispSourceResult{}, false
	}
	return ispSourceResult{DeclaredType: declared}, true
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
	// 只填 DeclaredType（r8checkplat-10）：hosting 布尔归一为 "hosting" 声明，
	// mobile 归一化交 classifyISPType，不再在此直转 布尔字段。
	declared := raw.Network.Type
	if raw.Detections.Hosting {
		declared = "hosting"
	}
	if declared == "" {
		return ispSourceResult{}, false
	}
	return ispSourceResult{DeclaredType: declared}, true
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
	// 只填 DeclaredType（r8checkplat-10）：is_datacenter/is_mobile 布尔
	// 优先于 company.type 归一为声明，归一化统一交 classifyISPType。
	declared := raw.Company.Type
	switch {
	case raw.IsDatacenter:
		declared = "hosting"
	case raw.IsMobile:
		declared = "mobile"
	}
	if declared == "" {
		return ispSourceResult{}, false
	}
	return ispSourceResult{DeclaredType: declared}, true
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
	// 只填 DeclaredType（r8checkplat-10）：hosting/mobile 归一化交
	// classifyISPType，不再在此直转 Hosting/Mobile 布尔。
	return ispSourceResult{DeclaredType: raw.Type}, true
}

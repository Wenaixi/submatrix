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
// 3 路并发只限制在飞请求数（收齐全部结果后统一投票），
// 又不至于把代理链路和小鸡带宽打满。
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
// 单轮投票：每个源至多投一票。优先取 DeclaredType 归一化后的类别；声明缺失时
// 依次回退 Hosting / Mobile / ResidentialHint 布尔与推断，避免同源跨类别双票。
// 票数严格多者胜出；平局按固定序 商业>移动>住宅>机房 打破，与到达序无关。
// 若没有任何信号，返回空串由调用方降级处理。
//
// ResidentialHint（hosting=false && mobile=false 类推断）正式计入住宅票：
// 旧实现只把它当「所有源都没有任何声明」时的无票兜底，导致
// 1 hosting + 2 ResidentialHint 时 hosting 独占 1 票被判机房，
// 与「1 hosting + 2 residential 应为住宅」的承诺相悖。
// 计入住宅票后：1h+2hint→住宅、1h+1hint→住宅（平局序住宅>机房）、
// 1 mobile+2hint→住宅、1 business+2hint→住宅、
// 2 hosting+2 residential/hint→住宅（平局序住宅>机房）、
// 2 hosting+2 mobile→移动（平局序移动>机房）、
// 单源 hosting（无 hint）仍判机房、hosting+商业按平局序判商业。
//
// hosting 归一化统一收口于此（r8checkplat-10）：各解析器只填 DeclaredType，
// 不再直转 Hosting/Mobile 布尔；本函数把 DeclaredType 的 hosting/mobile 变体
// 与布尔字段按同一口径归并。
func classifyISPType(results []ispSourceResult) string {
	votes := map[string]int{}
	for _, r := range results {
		d := ispDeclaredType(r.DeclaredType)
		if d == "" {
			// 声明缺失时才回退旧布尔/推断位；生产解析器只填其中一种信号。
			switch {
			case r.Hosting:
				d = ISPHosting
			case r.Mobile:
				d = ISPMobile
			case r.ResidentialHint:
				d = ISPResidential
			}
		}
		if d != "" {
			votes[d]++
		}
	}
	declared := ""
	best := 0
	// 平局固定序 商业>移动>住宅>机房：仅严格大于当前最高票才替换。
	for _, cand := range []string{ISPBusiness, ISPMobile, ISPResidential, ISPHosting} {
		if votes[cand] > best {
			best, declared = votes[cand], cand
		}
	}
	return declared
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

// queryISPOnline 并发查询全部探源，收齐后统一投票归类。
//
// 语义：并发上限 ispMaxConcurrent（3），单源超时 ispSourceTimeout（4s），
// 不因某一路先成功就取消其余——多源交叉比「单个最快源说了算」稳，首胜取消
// 会把其余源的票一并丢掉。耗时上界约 8s（5 个源 / 并发 3 = 两轮 × 4s），
// 这是 ISP 标签可以接受的代价。全部失败返回空字符串，调用方据此降级到本地 ASN。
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
	// 不再单源 hosting 即提前 return——单源声明可能误报，须集齐后交由
	// classifyISPType 统一单轮投票：每源至多一票，票数严格多者胜出，
	// 平局按固定序 商业>移动>住宅>机房 打破。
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
	// is_residential 显式 false 时否决该推断：否则机房/移动都为 false 的
	// 非住宅 IP 也投住宅票，平局序住宅>机房会把机房节点误判成住宅。
	explicitBothFalse := raw.Risk.IsDatacenter != nil && raw.Risk.IsMobile != nil && !dc && !mob
	residentialDenied := raw.Risk.IsResidential != nil && !*raw.Risk.IsResidential
	if (explicitBothFalse && !residentialDenied) || (raw.Risk.IsResidential != nil && *raw.Risk.IsResidential) {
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

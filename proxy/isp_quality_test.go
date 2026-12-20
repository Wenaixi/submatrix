package proxies

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wenaixi/submatrix/assets"
)

// 本组测试守护 ISP 四分类归并逻辑，全部用构造的假响应喂给解析函数，
// 不依赖任何真实库文件或外网。
//
// 为什么用假响应而不是打真 API：免费公共源的响应结构会变、会限流、
// 会按地区返回不同内容。测试若依赖它们，必然间歇性变红，
// 最终被人关掉——那样等于没有测试。

// TestClassifyISPTypePriority 覆盖归并优先级：
// hosting/mobile 同门槛（≥2 源或单源信号）> 声明值多数票 > ip-api 的「非机房非移动」推断。
func TestClassifyISPTypePriority(t *testing.T) {
	cases := []struct {
		desc string
		in   []ispSourceResult
		want string
	}{
		{
			desc: "Mobile+Hosting 各一信号(signalCount=2,各1票)落投票：平局序移动>住宅/机房",
			in: []ispSourceResult{
				{Mobile: true},
				{Hosting: true},
			},
			want: ISPMobile,
		},
		{
			desc: "单源mobile(1移动+1住宅,平局)按固定序移动胜出，非一票否决",
			in: []ispSourceResult{
				{DeclaredType: "isp"},
				{Mobile: true},
			},
			want: ISPMobile,
		},
		{
			desc: "只有声明值时按声明映射，isp 归住宅",
			in:   []ispSourceResult{{DeclaredType: "isp"}},
			want: ISPResidential,
		},
		{
			desc: "business 映射为商业",
			in:   []ispSourceResult{{DeclaredType: "business"}},
			want: ISPBusiness,
		},
		{
			desc: "education 映射为商业",
			in:   []ispSourceResult{{DeclaredType: "education"}},
			want: ISPBusiness,
		},
		{
			desc: "hosting 声明值归机房",
			in:   []ispSourceResult{{DeclaredType: "hosting"}},
			want: ISPHosting,
		},
		{
			desc: "ip-api 双 false 的推断值兜底为住宅",
			in:   []ispSourceResult{{ResidentialHint: true}},
			want: ISPResidential,
		},
		{
			desc: "完全无信号返回空，交由降级路径处理",
			in:   []ispSourceResult{{}},
			want: "",
		},
		{
			desc: "空列表返回空",
			in:   nil,
			want: "",
		},
	}
	for _, c := range cases {
		if got := classifyISPType(c.in); got != c.want {
			t.Errorf("%s: classifyISPType() = %q，期望 %q", c.desc, got, c.want)
		}
	}
}

// TestISPParsersMapToClassification 验证每个源的真实字段能被解析成对应分类。
// 这里的 JSON 片段取自各源的实际响应结构（字段名不能改，改了就是静默失效）。
func TestISPParsersMapToClassification(t *testing.T) {
	t.Run("ip-api 机房", func(t *testing.T) {
		body := []byte(`{"status":"success","isp":"Google LLC","org":"Google Public DNS","as":"AS15169 Google LLC","mobile":false,"proxy":true,"hosting":true}`)
		res, ok := parseIPAPI(body)
		if !ok {
			t.Fatal("合法响应必须解析成功")
		}
		if got := classifyISPType([]ispSourceResult{res}); got != ISPHosting {
			t.Errorf("hosting=true 应判机房，得到 %q", got)
		}
	})
	t.Run("ip-api 住宅推断", func(t *testing.T) {
		body := []byte(`{"status":"success","isp":"Comcast","mobile":false,"proxy":false,"hosting":false}`)
		res, ok := parseIPAPI(body)
		if !ok {
			t.Fatal("合法响应必须解析成功")
		}
		if got := classifyISPType([]ispSourceResult{res}); got != ISPResidential {
			t.Errorf("双 false 应判住宅，得到 %q", got)
		}
	})
	t.Run("ip-api 失败状态", func(t *testing.T) {
		body := []byte(`{"status":"fail","message":"reserved range"}`)
		if _, ok := parseIPAPI(body); ok {
			t.Fatal("status=fail 不应被采纳")
		}
	})
	t.Run("ipquery 机房", func(t *testing.T) {
		body := []byte(`{"ip":"1.2.3.4","risk":{"is_datacenter":true,"is_mobile":false}}`)
		res, ok := parseIPQuery(body)
		if !ok || classifyISPType([]ispSourceResult{res}) != ISPHosting {
			t.Errorf("is_datacenter=true 应判机房")
		}
	})
	t.Run("ipquery 移动", func(t *testing.T) {
		body := []byte(`{"risk":{"is_datacenter":false,"is_mobile":true}}`)
		res, ok := parseIPQuery(body)
		if !ok || classifyISPType([]ispSourceResult{res}) != ISPMobile {
			t.Errorf("is_mobile=true 应判移动网络")
		}
	})
	t.Run("ipquery 显式双false住宅票", func(t *testing.T) {
		body := []byte(`{"risk":{"is_datacenter":false,"is_mobile":false}}`)
		res, ok := parseIPQuery(body)
		if !ok || !res.ResidentialHint || classifyISPType([]ispSourceResult{res}) != ISPResidential {
			t.Fatalf("显式双false应产ResidentialHint并判住宅, ok=%v res=%+v", ok, res)
		}
	})
	t.Run("ipquery 缺失不采纳", func(t *testing.T) {
		if _, ok := parseIPQuery([]byte(`{"risk":{}}`)); ok {
			t.Fatal("字段缺失不得冒充显式false")
		}
		if _, ok := parseIPQuery([]byte(`{}`)); ok {
			t.Fatal("无risk不得采纳")
		}
	})
	t.Run("iplocate 机房", func(t *testing.T) {
		body := []byte(`{"privacy":{"is_hosting":true},"company":{"type":"hosting"},"asn":{"type":"hosting"}}`)
		res, ok := parseIPLocate(body)
		if !ok || classifyISPType([]ispSourceResult{res}) != ISPHosting {
			t.Errorf("is_hosting=true 应判机房")
		}
	})
	t.Run("iplocate 商宽", func(t *testing.T) {
		body := []byte(`{"privacy":{"is_hosting":false},"company":{"type":"business"},"asn":{"type":"business"}}`)
		res, ok := parseIPLocate(body)
		if !ok || classifyISPType([]ispSourceResult{res}) != ISPBusiness {
			t.Errorf("company.type=business 应判商业")
		}
	})
	t.Run("ident.me 住宅", func(t *testing.T) {
		body := []byte(`{"ip":"1.2.3.4","aso":"Chinanet","asn":4134,"type":"residential"}`)
		res, ok := parseIdentMe(body)
		if !ok || classifyISPType([]ispSourceResult{res}) != ISPResidential {
			t.Errorf("type=residential 应判住宅")
		}
	})
	t.Run("ipapi.is 机房", func(t *testing.T) {
		body := []byte(`{"ip":"8.8.8.8","is_datacenter":true,"is_mobile":false,"company":{"type":"hosting"}}`)
		res, ok := parseIPAPIIs(body)
		if !ok || classifyISPType([]ispSourceResult{res}) != ISPHosting {
			t.Errorf("is_datacenter=true 应判机房")
		}
	})
	t.Run("proxycheck 机房", func(t *testing.T) {
		body := []byte(`{"detections":{"hosting":true},"network":{"type":"hosting"}}`)
		res, ok := parseProxyCheck(body)
		if !ok || classifyISPType([]ispSourceResult{res}) != ISPHosting {
			t.Errorf("detections.hosting=true 应判机房")
		}
	})
}

// TestASNOrgClassification 覆盖 assets.ClassifyOrgByASN 的「ASN 组织名 → 分类」映射。
// 用构造的组织名，不依赖真实库文件。
//
// 注意：resolveISPTag 已删除本地 ASN 降级，该函数当前不在 ISP 生产链路上，
// 本测试守的是 dormant 能力。保留是为了将来接回本地降级时映射仍然正确；
// 若随 assets 的 ASN 能力一起移除，本测试应同步删除。
func TestASNOrgClassification(t *testing.T) {
	cases := []struct {
		desc string
		org  string
		want string
	}{
		{"Vultr 判机房", "Vultr Holdings Corporation", ISPHosting},
		{"DigitalOcean 判机房", "DigitalOcean, LLC", ISPHosting},
		{"AWS 判机房", "Amazon Web Services", ISPHosting},
		{"阿里云判机房", "Alibaba Cloud LLC", ISPHosting},
		{"Google Cloud 判机房", "Google Cloud Platform", ISPHosting},
		{"中国移动判移动网络", "China Mobile Communications", ISPMobile},
		{"中国联通判移动网络", "China Unicom", ISPMobile},
		{"Verizon Wireless 判移动网络", "Verizon Wireless", ISPMobile},
		{"大学判商业", "Tsinghua University", ISPBusiness},
		{"银行判商业", "China Merchants Bank", ISPBusiness},
		{"未知运营商兜底住宅", "Chinanet", ISPResidential},
		{"空组织名返回空", "", ""},
	}
	for _, c := range cases {
		if got := assets.ClassifyOrgByASN(c.org); got != c.want {
			t.Errorf("%s: ClassifyOrgByASN(%q) = %q，期望 %q", c.desc, c.org, got, c.want)
		}
	}
}

// TestResolveISPTagDegradeWithoutDB 守护在线判定全失败时的空标签：
// 本地 ASN 降级已删除（r8glue-11），没有任何数据源可用时不得 panic、
// 不得阻塞，且返回空串让节点名不带 ISP 标签。
func TestResolveISPTagDegradeWithoutDB(t *testing.T) {
	// 指向一个必然失败的客户端：所有探源都会立刻出错。
	failing := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})}

	got := resolveISPTag(context.Background(), failing, ISPModeAuto, "1.2.3.4", "")
	if got != "" {
		t.Errorf("无任何可用数据源时应返回空串，得到 %q", got)
	}

	// local 模式删除本地降级后与 auto 等价，同样不得 panic。
	if got := resolveISPTag(context.Background(), nil, ISPModeLocal, "1.2.3.4", ""); got != "" {
		t.Errorf("local 模式在线无源时应返回空串，得到 %q", got)
	}
}

// TestQueryISPOnlineWithoutIPUsesSelfProbes 守护「拿不到出口 IP 时仍能判 ISP」。
//
// 六个免费源里有一部分是「查请求方自己」，不需要 IP 参数。若因为 ip 为空
// 就完全不查，会让大量节点丢掉 ISP 标签——而探测请求本就经节点发出，
// 「我的 IP 是多少」天然等于节点出口 IP。
func TestQueryISPOnlineWithoutIPUsesSelfProbes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"hosting"}`))
	}))
	defer srv.Close()

	orig := ispProbes
	ispProbes = []struct {
		name    string
		needsIP bool
		build   func(ip string) string
		parse   func(body []byte) (ispSourceResult, bool)
	}{
		// 只保留不需要 IP 的源，模拟 ident.me 这类端点。
		{"self", false, func(string) string { return srv.URL + "/self" }, parseIdentMe},
	}
	defer func() { ispProbes = orig }()

	if got := queryISPOnline(context.Background(), srv.Client(), ""); got != ISPHosting {
		t.Errorf("无 IP 时应仍能用「查自己」的源判定，得到 %q", got)
	}
}

// r8checkplat-10：解析器只填 DeclaredType，不再直转 Hosting/Mobile 布尔，
// hosting/mobile 归一化统一收口 classifyISPType。
func TestISPParsersOnlyFillDeclaredType(t *testing.T) {
	// iplocate：company.type=business、is_hosting=false → 只填声明，不碰布尔。
	res, ok := parseIPLocate([]byte(`{"privacy":{"is_hosting":false},"company":{"type":"business"},"asn":{"type":"business"}}`))
	if !ok {
		t.Fatal("应解析成功")
	}
	if res.Hosting || res.Mobile {
		t.Fatalf("解析器不得直转布尔，实际 Hosting=%v Mobile=%v", res.Hosting, res.Mobile)
	}
	if res.DeclaredType != "business" {
		t.Fatalf("应只填 DeclaredType=business，实际 %q", res.DeclaredType)
	}
	// iplocate 机房型声明经 classifyISPType 归一为机房标签。
	res2, ok := parseIPLocate([]byte(`{"privacy":{"is_hosting":false},"company":{"type":"hosting"},"asn":{"type":"hosting"}}`))
	if !ok || classifyISPType([]ispSourceResult{res2}) != ISPHosting {
		t.Fatalf("type=hosting 应经归并判机房，res=%+v ok=%v", res2, ok)
	}
	// ident.me：只填 DeclaredType。
	res3, ok := parseIdentMe([]byte(`{"ip":"1.2.3.4","type":"hosting"}`))
	if !ok || res3.Hosting || res3.Mobile || res3.DeclaredType != "hosting" {
		t.Fatalf("ident.me 应只填 DeclaredType，res=%+v ok=%v", res3, ok)
	}
	// proxycheck 机房布尔归一为 hosting 声明，不直写 Hosting。
	res4, ok := parseProxyCheck([]byte(`{"detections":{"hosting":true},"network":{"type":"isp"}}`))
	if !ok || res4.Hosting || res4.DeclaredType != "hosting" {
		t.Fatalf("proxycheck 应归一为 hosting 声明，res=%+v ok=%v", res4, ok)
	}
}

// checkplat-03：proxy=true 不得冒充机房（探测本身经代理，近乎恒真）。
func TestParseIPAPIDoesNotTreatProxyAsHosting(t *testing.T) {
	body := []byte(`{"status":"success","isp":"Example VPN","mobile":false,"proxy":true,"hosting":false}`)
	res, ok := parseIPAPI(body)
	if !ok {
		t.Fatal("合法响应必须解析成功")
	}
	if res.Hosting {
		t.Fatal("proxy=true && hosting=false 不得判 Hosting")
	}
	if got := classifyISPType([]ispSourceResult{res}); got == ISPHosting {
		t.Fatalf("proxy 不得冒充机房，结果 %q", got)
	}
}

// checkplat-07：多源 declared 异答时结论与到达序无关（多数投票 + 固定平局序）。
func TestClassifyISPTypeStableAcrossOrder(t *testing.T) {
	// 同 IP 三源异答：商业(2) vs 住宅(1)，两种排列必须得同一结论。
	a := []ispSourceResult{{DeclaredType: "business"}, {DeclaredType: "isp"}, {DeclaredType: "business"}}
	b := []ispSourceResult{{DeclaredType: "isp"}, {DeclaredType: "business"}, {DeclaredType: "business"}}
	if classifyISPType(a) != ISPBusiness || classifyISPType(b) != ISPBusiness {
		t.Fatalf("多数投票应稳定为商业: a=%q b=%q", classifyISPType(a), classifyISPType(b))
	}
	// 平局 1:1 时固定顺序（商业>移动>住宅）打破，不看谁先到。
	c := []ispSourceResult{{DeclaredType: "isp"}, {DeclaredType: "business"}}
	d := []ispSourceResult{{DeclaredType: "business"}, {DeclaredType: "isp"}}
	if classifyISPType(c) != ISPBusiness || classifyISPType(d) != ISPBusiness {
		t.Fatalf("平局应按固定序为商业: c=%q d=%q", classifyISPType(c), classifyISPType(d))
	}
	// 机房须 ≥2 源才定性：单 Hosting:true + 2 business 不再一票否决。
	e := []ispSourceResult{{DeclaredType: "business"}, {DeclaredType: "business"}, {Hosting: true}}
	if classifyISPType(e) != ISPBusiness {
		t.Fatalf("单源机房不得压过多数商业，得到 %q", classifyISPType(e))
	}
}

// checkplat-02：明文 ip-api 已移出探源表，余下端点必须全为 https。
func TestISPProbesAllHTTPS(t *testing.T) {
	for _, p := range ispProbes {
		if p.name == "ip-api.com" {
			t.Fatal("ip-api.com 明文源应已移出探源表")
		}
		u := p.build("1.2.3.4")
		if u[:8] != "https://" {
			t.Errorf("探源 %s 非 https: %s", p.name, u)
		}
	}
}

// roundTripFunc 让测试用假 Transport 控制每个请求的结果。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestQueryISPOnlineSingleHostingSource 守护「收齐后统一投票」：
// 单个源明确报机房、其它源全失败时，机房是唯一有效票，结果应为机房。
// （实现已不再竞速首胜，而是收齐全部结果后由 classifyISPType 投票。）
func TestQueryISPOnlineSingleHostingSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 只模拟机房信号；其它路径一律 500，验证「一源成功即足够」。
		if r.URL.Path == "/json/1.2.3.4" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","hosting":true,"proxy":false,"mobile":false}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	// 把探源表换成只打本地测试服务器的版本，避免真实外网请求。
	orig := ispProbes
	ispProbes = []struct {
		name    string
		needsIP bool
		build   func(ip string) string
		parse   func(body []byte) (ispSourceResult, bool)
	}{
		{"fake-host", true, func(ip string) string { return srv.URL + "/json/" + ip }, parseIPAPI},
		{"fake-500", true, func(ip string) string { return srv.URL + "/500/" + ip }, parseIPAPI},
	}
	defer func() { ispProbes = orig }()

	got := queryISPOnline(context.Background(), srv.Client(), "1.2.3.4")
	if got != ISPHosting {
		t.Errorf("机房信号应判机房，得到 %q", got)
	}
}

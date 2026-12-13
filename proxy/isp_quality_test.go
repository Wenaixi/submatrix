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
// 机房 > 移动 > 声明值映射 > ip-api 的「非机房非移动」推断。
func TestClassifyISPTypePriority(t *testing.T) {
	cases := []struct {
		desc string
		in   []ispSourceResult
		want string
	}{
		{
			desc: "任一方报机房即机房，优先于移动",
			in: []ispSourceResult{
				{Mobile: true},
				{Hosting: true},
			},
			want: ISPHosting,
		},
		{
			desc: "无人报机房，有人报移动则是移动网络",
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
	t.Run("ipquery 无信号不采纳", func(t *testing.T) {
		body := []byte(`{"risk":{"is_datacenter":false,"is_mobile":false}}`)
		if _, ok := parseIPQuery(body); ok {
			t.Fatal("两个 flag 都 false 时该源没有给出类型，不应采纳")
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

// TestASNOrgClassification 覆盖本地降级路径的「ASN 组织名 → 分类」映射。
// 用构造的组织名，不依赖真实库文件。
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

// TestResolveISPTagDegradeWithoutDB 守护降级路径：没有任何数据源可用时
// 不得 panic、不得阻塞，且返回空串让节点名不带 ISP 标签。
func TestResolveISPTagDegradeWithoutDB(t *testing.T) {
	// 确保本地 ASN 缓存为空（测试进程内没有库文件时 LookupASN 返回 ok=false）。
	assets.CloseASNReader()

	// 指向一个必然失败的客户端：所有探源都会立刻出错。
	failing := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})}

	got := resolveISPTag(failing, ISPModeAuto, "1.2.3.4", "")
	if got != "" {
		t.Errorf("无任何可用数据源时应返回空串，得到 %q", got)
	}

	// local 模式同样不得 panic。
	if got := resolveISPTag(nil, ISPModeLocal, "1.2.3.4", ""); got != "" {
		t.Errorf("本地库缺失时 local 模式应返回空串，得到 %q", got)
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

// roundTripFunc 让测试用假 Transport 控制每个请求的结果。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestQueryISPOnlineUsesFirstHostingAnswer 守护竞速路径：某源明确报机房时，
// 即使其它源全失败也应得到「机房」。
func TestQueryISPOnlineUsesFirstHostingAnswer(t *testing.T) {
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

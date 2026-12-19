package proxies

import "testing"

// 6: 单源 hosting 不得一票否决——1 hosting + 2 residential 应为住宅口径，
// ≥2 hosting 或集齐多数票才定性机房。
func TestClassifySingleHostingNotDatacenter(t *testing.T) {
	single := []ispSourceResult{
		{DeclaredType: "hosting"},
		{DeclaredType: "isp"},
		{DeclaredType: "isp"},
	}
	if got := classifyISPType(single); got == ISPHosting {
		t.Fatalf("1 hosting + 2 residential 不应判机房: got=%q", got)
	}

	multi := []ispSourceResult{
		{DeclaredType: "hosting"},
		{DeclaredType: "hosting"},
		{DeclaredType: "isp"},
	}
	if got := classifyISPType(multi); got != ISPHosting {
		t.Fatalf("2 hosting 应判机房: got=%q", got)
	}

	only := []ispSourceResult{{DeclaredType: "hosting"}}
	if got := classifyISPType(only); got != ISPHosting {
		t.Fatalf("仅一源且为 hosting 应判机房: got=%q", got)
	}
}

// 6b(复验): Mobile 与 hosting 同门槛——单源 mobile 不得一票否决。
// 1 mobile + 2 residential → residential；2 mobile → mobile；单源 mobile → mobile。
func TestClassifySingleMobileNotVeto(t *testing.T) {
	oneMobileTwoRes := []ispSourceResult{
		{Mobile: true},
		{DeclaredType: "isp"},
		{DeclaredType: "isp"},
	}
	if got := classifyISPType(oneMobileTwoRes); got != ISPResidential {
		t.Fatalf("1 mobile + 2 residential 应判住宅: got=%q", got)
	}

	twoMobile := []ispSourceResult{
		{Mobile: true},
		{DeclaredType: "mobile"},
		{DeclaredType: "isp"},
	}
	if got := classifyISPType(twoMobile); got != ISPMobile {
		t.Fatalf("2 mobile 应判移动: got=%q", got)
	}

	onlyMobile := []ispSourceResult{{Mobile: true}}
	if got := classifyISPType(onlyMobile); got != ISPMobile {
		t.Fatalf("单源 mobile（仅一源有信号）应判移动: got=%q", got)
	}
}

// 6c(第三轮)：ResidentialHint 正式计入住宅票，不再只做无票兜底。
// 单源 hosting 未集齐多数不得压过住宅信号；平局按 商业>移动>住宅>机房 打破，
// 仅严格大于当前最高票才替换。
func TestClassifyISPTypeResidentialHintVotes(t *testing.T) {
	cases := []struct {
		desc string
		in   []ispSourceResult
		want string
	}{
		{
			desc: "1 hosting + 2 ResidentialHint 判住宅",
			in: []ispSourceResult{
				{DeclaredType: "hosting"},
				{ResidentialHint: true},
				{ResidentialHint: true},
			},
			want: ISPResidential,
		},
		{
			desc: "1 hosting + 1 ResidentialHint 平局按住宅优先判住宅",
			in: []ispSourceResult{
				{DeclaredType: "hosting"},
				{ResidentialHint: true},
			},
			want: ISPResidential,
		},
		{
			desc: "单源 hosting 且无 hint 仍判机房",
			in:   []ispSourceResult{{DeclaredType: "hosting"}},
			want: ISPHosting,
		},
		{
			desc: "hosting + 商业平局按商业优先判商业",
			in: []ispSourceResult{
				{DeclaredType: "hosting"},
				{DeclaredType: "business"},
			},
			want: ISPBusiness,
		},
		{
			desc: "2 hosting + 2 ResidentialHint 平局按住宅优先判住宅",
			in: []ispSourceResult{
				{DeclaredType: "hosting"},
				{DeclaredType: "hosting"},
				{ResidentialHint: true},
				{ResidentialHint: true},
			},
			want: ISPResidential,
		},
		{
			desc: "2 hosting + 2 residential 平局按住宅优先判住宅",
			in: []ispSourceResult{
				{DeclaredType: "hosting"},
				{DeclaredType: "hosting"},
				{DeclaredType: "isp"},
				{DeclaredType: "isp"},
			},
			want: ISPResidential,
		},
		{
			desc: "2 hosting + 2 mobile 平局按移动优先判移动",
			in: []ispSourceResult{
				{DeclaredType: "hosting"},
				{DeclaredType: "hosting"},
				{DeclaredType: "mobile"},
				{DeclaredType: "mobile"},
			},
			want: ISPMobile,
		},
		{
			desc: "1 mobile + 2 ResidentialHint 判住宅",
			in: []ispSourceResult{
				{DeclaredType: "mobile"},
				{ResidentialHint: true},
				{ResidentialHint: true},
			},
			want: ISPResidential,
		},
		{
			desc: "1 business + 2 ResidentialHint 判住宅",
			in: []ispSourceResult{
				{DeclaredType: "business"},
				{ResidentialHint: true},
				{ResidentialHint: true},
			},
			want: ISPResidential,
		},
		{
			desc: "同源 DeclaredType=hosting + Mobile 只计一票判机房",
			in:   []ispSourceResult{{DeclaredType: "hosting", Mobile: true}},
			want: ISPHosting,
		},
	}
	for _, c := range cases {
		if got := classifyISPType(c.in); got != c.want {
			t.Errorf("%s: classifyISPType() = %q，期望 %q", c.desc, got, c.want)
		}
	}
}

// 4(第六轮): is_residential 显式 false 时不得再由 dc/mobile 双 false 推断住宅；
// 只有 is_residential=true 才产住宅票。
func TestISPParseIPQueryResidentialExplicitFalse(t *testing.T) {
	res, ok := parseIPQuery([]byte(`{"risk":{"is_datacenter":false,"is_mobile":false,"is_residential":false}}`))
	if ok || res.ResidentialHint {
		t.Fatalf("is_residential 显式 false 不应产住宅票: ok=%v res=%+v", ok, res)
	}

	res, ok = parseIPQuery([]byte(`{"risk":{"is_datacenter":false,"is_mobile":false,"is_residential":true}}`))
	if !ok || !res.ResidentialHint {
		t.Fatalf("is_residential true 应产住宅票: ok=%v res=%+v", ok, res)
	}
}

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

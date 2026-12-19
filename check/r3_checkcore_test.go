package check

import (
	"slices"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check/platform"
)

// TestR3MediaGateBudgetCoversSerialRequests 锁定全平台最坏串行口径：
// serialRequestsPerAttempt 取各平台最大值（来源核算见 check.go 常量注释），
// 最坏持有 = t×串行总数 + (MaxRetries-1)×60s，串行总数随 sub-urls-retry 增长。
// 旧公式写死 9 段，N=6 时 iprisk 需 10 段，本测会红。
func TestR3MediaGateBudgetCoversSerialRequests(t *testing.T) {
	// disney 单次尝试串行三段（devices→token→graphql）是常量下限。
	if serialRequestsPerAttempt < 3 {
		t.Fatalf("serialRequestsPerAttempt=%d 低于 disney 单次尝试的 3 段串行", serialRequestsPerAttempt)
	}
	// 默认重试 3 时与旧公式精确一致：9t+120s。
	for _, tm := range []int{1, 10, 30} {
		want := time.Duration(tm)*time.Second*time.Duration(serialRequestsPerAttempt)*time.Duration(MediaCheckMaxRetries) +
			time.Duration(MediaCheckMaxRetries-1)*60*time.Second
		if got := mediaGateBudget(tm, 3); got != want {
			t.Fatalf("mediaGateBudget(%d,3)=%v，默认最坏占用应为 %v", tm, got, want)
		}
	}
	// N 必须真入参：iprisk 整条许可最坏 max(1,N)+1+MaxRetries 段，逐 N 断言覆盖。
	for _, n := range []int{0, 1, 3, 5, 6, 9} {
		iprisk := max(1, n) + 1 + MediaCheckMaxRetries
		want := time.Duration(iprisk)*10*time.Second + time.Duration(MediaCheckMaxRetries-1)*60*time.Second
		if got := mediaGateBudget(10, n); got < want {
			t.Fatalf("mediaGateBudget(10,%d)=%v 未覆盖 iprisk 最坏 %d 段（需 ≥%v）", n, got, iprisk, want)
		}
	}
	// 关键下限：N=6 时旧公式 9t+120s 不再够，必须 ≥10t+120s。
	if got := mediaGateBudget(10, 6); got < 10*time.Second+120*time.Second {
		t.Fatalf("N=6 时预算 %v 应 ≥10t+120s", got)
	}
	if b0, b10 := mediaGateBudget(0, 3), mediaGateBudget(10, 3); b0 != b10 {
		t.Fatalf("0 应回退 10s 兜底：%v vs %v", b0, b10)
	}
}

// TestR3ResolveYoutubeRegion 表驱动：空/CN（大小写不敏感）不产地区，
// 其余原样返回实测地区，且不拿 GoogleCountry 冒充。
func TestR3ResolveYoutubeRegion(t *testing.T) {
	cases := []struct {
		name             string
		yt, google, want string
	}{
		{"空地区", "", "HK", ""},
		{"CN 封锁", "CN", "HK", ""},
		{"cn 小写封锁", "cn", "HK", ""},
		{"实测地区优先", "US", "HK", "US"},
		{"GoogleCountry 为空", "JP", "", "JP"},
		{"异地一致", "HK", "HK", "HK"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveYoutubeRegion(tc.yt, tc.google); got != tc.want {
				t.Fatalf("resolveYoutubeRegion(%q,%q)=%q，期望 %q", tc.yt, tc.google, got, tc.want)
			}
		})
	}
}

// TestR3PlatformTagsRegionCaseAndYoutubePremium 表驱动：
// - Gemini / YouTube / TikTok 地区比较均大小写不敏感
// - YouTube 空/CN 地区不产标签；异区产 YT-<region>；noPremium 在最终地区码后补 ⁻
// - US⁻ 异区不得被 YT-US 覆盖丢 ⁻
func TestR3PlatformTagsRegionCaseAndYoutubePremium(t *testing.T) {
	cases := []struct {
		name      string
		platforms []string
		res       *Result
		want      []string
	}{
		{
			name:      "YT异区",
			platforms: []string{"youtube"},
			res:       &Result{Youtube: "US", Country: "HK"},
			want:      []string{"YT-US"},
		},
		{
			name:      "YT异区保留noPremium",
			platforms: []string{"youtube"},
			res:       &Result{Youtube: "US⁻", Country: "HK"},
			want:      []string{"YT-US⁻"},
		},
		{
			name:      "YT同区保留noPremium",
			platforms: []string{"youtube"},
			res:       &Result{Youtube: "HK⁻", Country: "HK"},
			want:      []string{"YT⁻"},
		},
		{
			name:      "YT大小写同区",
			platforms: []string{"youtube"},
			res:       &Result{Youtube: "US⁻", Country: "us"},
			want:      []string{"YT⁻"},
		},
		{
			name:      "YT空不产",
			platforms: []string{"youtube"},
			res:       &Result{Youtube: "", Country: "HK"},
			want:      nil,
		},
		{
			name:      "YT CN不产",
			platforms: []string{"youtube"},
			res:       &Result{Youtube: "CN", Country: "HK"},
			want:      nil,
		},
		{
			name:      "YT cn不产",
			platforms: []string{"youtube"},
			res:       &Result{Youtube: "cn", Country: "HK"},
			want:      nil,
		},
		{
			name:      "YT只有noPremium空地区不产",
			platforms: []string{"youtube"},
			res:       &Result{Youtube: "⁻", Country: "HK"},
			want:      nil,
		},
		{
			name:      "GM大小写同区",
			platforms: []string{"gemini"},
			res: &Result{
				Gemini:  platform.GeminiStatus{Region: "US", Access: platform.AccessNormal},
				Country: "us",
			},
			want: []string{"GM"},
		},
		{
			name:      "GM大小写异区",
			platforms: []string{"gemini"},
			res: &Result{
				Gemini:  platform.GeminiStatus{Region: "JP", Access: platform.AccessNormal},
				Country: "us",
			},
			want: []string{"GM-JP"},
		},
		{
			name:      "GM EU大小写同区",
			platforms: []string{"gemini"},
			res: &Result{
				Gemini:  platform.GeminiStatus{Region: "de", IsEU: true, Access: platform.AccessNormal},
				Country: "DE",
			},
			want: []string{"GM⁻"},
		},
		{
			name:      "GM EU异区",
			platforms: []string{"gemini"},
			res: &Result{
				Gemini:  platform.GeminiStatus{Region: "DE", IsEU: true, Access: platform.AccessNormal},
				Country: "HK",
			},
			want: []string{"GM⁻-DE"},
		},
		{
			name:      "GM Blocked不产",
			platforms: []string{"gemini"},
			res: &Result{
				Gemini:  platform.GeminiStatus{Region: "US", Access: platform.AccessBlocked},
				Country: "US",
			},
			want: nil,
		},
		{
			name:      "TK大小写同区",
			platforms: []string{"tiktok"},
			res:       &Result{TikTok: "US", Country: "us"},
			want:      []string{"TK"},
		},
		{
			name:      "TK异区",
			platforms: []string{"tiktok"},
			res:       &Result{TikTok: "US", Country: "HK"},
			want:      []string{"TK-US"},
		},
		{
			name:      "TK空不产",
			platforms: []string{"tiktok"},
			res:       &Result{TikTok: "", Country: "HK"},
			want:      nil,
		},
		{
			name:      "多平台组合顺序与标记",
			platforms: []string{"youtube", "gemini", "tiktok"},
			res: &Result{
				Youtube: "US⁻",
				Gemini:  platform.GeminiStatus{Region: "US", Access: platform.AccessNormal},
				TikTok:  "HK",
				Country: "HK",
			},
			want: []string{"YT-US⁻", "GM-US", "TK"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := platformTagsFor(tc.platforms, tc.res, "")
			if !slices.Equal(got, tc.want) {
				t.Fatalf("platformTagsFor(%v)=%v，期望 %v", tc.platforms, got, tc.want)
			}
		})
	}
}

package check

import (
	"testing"

	"github.com/Wenaixi/submatrix/check/platform"
)

// TestGeminiTag 五态表驱动：空 Region / Blocked / Suspect / Normal+EU / Normal同区。
// 直接测生产 GeminiTag（platformTagsFor 共用同一函数）。
func TestGeminiTag(t *testing.T) {
	cases := []struct {
		name        string
		g           platform.GeminiStatus
		nodeCountry string
		want        string
	}{
		{"空Region无标签", platform.GeminiStatus{Region: "", Access: platform.AccessNormal}, "US", ""},
		{"Blocked无标签", platform.GeminiStatus{Region: "US", Access: platform.AccessBlocked}, "US", ""},
		{"Suspect", platform.GeminiStatus{Region: "US", Access: platform.AccessSuspect}, "US", "GMˀ"},
		{"Normal同区", platform.GeminiStatus{Region: "US", Access: platform.AccessNormal}, "US", "GM"},
		{"Normal异区", platform.GeminiStatus{Region: "JP", Access: platform.AccessNormal}, "US", "GM-JP"},
		{"NormalEU同区", platform.GeminiStatus{Region: "DE", Access: platform.AccessNormal, IsEU: true}, "DE", "GM⁻"},
		{"NormalEU异区", platform.GeminiStatus{Region: "DE", Access: platform.AccessNormal, IsEU: true}, "US", "GM⁻-DE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := GeminiTag(tc.g, tc.nodeCountry); got != tc.want {
				t.Errorf("GeminiTag(%+v, %q) = %q，期望 %q", tc.g, tc.nodeCountry, got, tc.want)
			}
		})
	}
}

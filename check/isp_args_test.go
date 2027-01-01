package check

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/oschwald/maxminddb-golang/v2"
)

// TestUpdateProxyNamePassesResolvedIspSettings 钉在 updateProxyName 调位置查询时的真实实参：
// 传给 locInfoQuery 的 ispCheck 与 ispMode 必须精确等于 ResolveGroup 输出的
// resolved.ISPCheck 与 resolved.ISPMode，不得退回 false 或全局原始值。
//
// 这是基线护栏：现行生产实现已正确传参，基线应绿；把实参临时改成 false 或
// config.Current() 的全局值会变红。
// 不并行：locInfoQuery 是包级替身，全局配置快照也需在用例间切换并在结束时恢复。
func TestUpdateProxyNamePassesResolvedIspSettings(t *testing.T) {
	prev := config.Current()
	t.Cleanup(func() { config.Store(prev) })

	boolPtr := func(v bool) *bool { return &v }
	strPtr := func(v string) *string { return &v }

	cases := []struct {
		name           string
		globalISPCheck bool
		globalISPMode  string
		groupISPCheck  *bool
		groupISPMode   *string
		wantISPCheck   bool
		wantISPMode    string
	}{
		{
			name:           "全局true_组级继承",
			globalISPCheck: true,
			globalISPMode:  "local",
			wantISPCheck:   true,
			wantISPMode:    "local",
		},
		{
			name:           "全局true_组级显式false",
			globalISPCheck: true,
			globalISPMode:  "local",
			groupISPCheck:  boolPtr(false),
			groupISPMode:   strPtr("off"),
			wantISPCheck:   false,
			wantISPMode:    "off",
		},
		{
			name:           "全局true_组级显式true",
			globalISPCheck: true,
			globalISPMode:  "local",
			groupISPCheck:  boolPtr(true),
			groupISPMode:   strPtr("auto"),
			wantISPCheck:   true,
			wantISPMode:    "auto",
		},
		{
			name:           "全局false_组级继承",
			globalISPCheck: false,
			globalISPMode:  "local",
			wantISPCheck:   false,
			wantISPMode:    "local",
		},
		{
			name:           "全局false_组级显式false",
			globalISPCheck: false,
			globalISPMode:  "local",
			groupISPCheck:  boolPtr(false),
			groupISPMode:   strPtr("off"),
			wantISPCheck:   false,
			wantISPMode:    "off",
		},
		{
			name:           "全局false_组级显式true",
			globalISPCheck: false,
			globalISPMode:  "local",
			groupISPCheck:  boolPtr(true),
			groupISPMode:   strPtr(" AUTO "),
			wantISPCheck:   true,
			wantISPMode:    "auto",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			config.Store(&config.Config{ISPCheck: c.globalISPCheck, ISPMode: c.globalISPMode})
			grp := config.GroupConfig{
				Name:       "g",
				MediaCheck: boolPtr(true),
				ISPCheck:   c.groupISPCheck,
				ISPMode:    c.groupISPMode,
			}
			resolved := config.ResolveGroup(grp, *config.Current())
			if resolved.ISPCheck != c.wantISPCheck {
				t.Fatalf("ResolveGroup 的 ISPCheck 应为 %v，实际 %v", c.wantISPCheck, resolved.ISPCheck)
			}
			if resolved.ISPMode != c.wantISPMode {
				t.Fatalf("ResolveGroup 的 ISPMode 应为 %q，实际 %q", c.wantISPMode, resolved.ISPMode)
			}

			orig := locInfoQuery
			var calls int
			var gotISPCheck bool
			var gotISPMode string
			locInfoQuery = func(_ *http.Client, _ *maxminddb.Reader, _ context.Context, _, _ string, ispCheck bool, ispMode string) (string, string, string, string, error) {
				calls++
				gotISPCheck = ispCheck
				gotISPMode = ispMode
				return "", "", "", "", nil
			}
			t.Cleanup(func() { locInfoQuery = orig })

			pc := &ProxyChecker{grp: resolved}
			res := &Result{Proxy: map[string]any{"name": "n"}}
			pc.updateProxyName(res, &ProxyClient{Client: &http.Client{}}, 0, nil, "", "", context.Background())

			if calls != 1 {
				t.Fatalf("位置查询应恰好触发一次，实际 %d 次（检查组的 MediaCheck 是否生效）", calls)
			}
			if gotISPCheck != resolved.ISPCheck {
				t.Fatalf("updateProxyName 传给 locInfoQuery 的 ispCheck=%v，期望等于 resolved.ISPCheck=%v", gotISPCheck, resolved.ISPCheck)
			}
			if gotISPMode != resolved.ISPMode {
				t.Fatalf("updateProxyName 传给 locInfoQuery 的 ispMode=%q，期望等于 resolved.ISPMode=%q", gotISPMode, resolved.ISPMode)
			}
		})
	}
}

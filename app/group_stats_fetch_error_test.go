package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
)

// TestGroupStatsCarriesFetchError 锁死「拉取失败原因必须传到前端」这条契约，
// 但数据源已改为组级完成/失败快照：不再读取活的全局 SubStats。
//
// 覆盖两件不同的事：
//   - g1 已完成：顶层来源错误来自完成摘要，清空 SubStats 也不受影响；
//   - g2 本轮失败且从未完成：错误在 run.sources 与 run.error 里可见。
//
// 整份响应体不得携带配置里的查询串 token。
func TestGroupStatsCarriesFetchError(t *testing.T) {
	rawG1 := "https://broken.example.com/sub?token=supersecret"
	rawG2 := "https://never.example.com/feed?token=hidden"
	g1Key := proxies.CanonicalSourceKey(rawG1)
	g2Key := proxies.CanonicalSourceKey(rawG2)
	app := newGroupRunsTestApp(t, []config.GroupConfig{
		{Name: "g1", URLs: []string{rawG1}},
		{Name: "g2", URLs: []string{rawG2}},
	}, nil)
	stubCheckGroupForApp(t, func(grp config.ResolvedGroupConfig) ([]check.Result, []map[string]any, check.GroupOutcome, error) {
		switch grp.Name {
		case "g1":
			return []check.Result{testNodeResult("n1", rawG1)}, nil, check.GroupOutcome{
				Candidates: 2,
				Sources: []proxies.SourceOutcome{{
					Source: g1Key,
					Error:  "网络超时: dial tcp 10.0.0.1:443: i/o timeout",
				}},
			}, nil
		case "g2":
			return nil, nil, check.GroupOutcome{
				Candidates: 0,
				Sources: []proxies.SourceOutcome{{
					Source: g2Key,
					Error:  "HTTP 404: not found",
				}},
			}, errors.New("拉取失败: HTTP 404")
		default:
			return nil, nil, check.GroupOutcome{}, errors.New("unexpected group: " + grp.Name)
		}
	})

	if err := app.checkProxies("g1"); err != nil {
		t.Fatalf("g1 检查不应返回错误: %v", err)
	}
	if err := app.checkProxies("g2"); err != nil {
		t.Fatalf("g2 检查不应返回错误: %v", err)
	}

	body, resp := callGroupStats(t, app)
	g1, ok := resp.Groups["g1"]
	if !ok {
		t.Fatalf("响应缺少 g1: %s", body)
	}
	if g1.Completed == nil || g1.Run == nil || g1.Run.State != "completed" {
		t.Fatalf("g1 应已完成并带完成记录，实际 run=%+v completed=%+v", g1.Run, g1.Completed)
	}
	if msg, ok := sourceError(g1, g1Key); !ok || !strings.Contains(msg, "i/o timeout") {
		t.Fatalf("g1 顶层失败原因应含 i/o timeout，实际 ok=%v msg=%q body=%s", ok, msg, body)
	}

	g2, ok := resp.Groups["g2"]
	if !ok {
		t.Fatalf("响应缺少 g2: %s", body)
	}
	if g2.Completed != nil {
		t.Fatalf("g2 本轮失败且从未完成，不应有 completed: %+v", g2.Completed)
	}
	if g2.Run == nil || g2.Run.State != "failed" {
		t.Fatalf("g2 应带本轮失败 run，实际 %+v", g2.Run)
	}
	if !strings.Contains(g2.Run.Error, "404") {
		t.Fatalf("g2 的 run.error 应含 404，实际 %q", g2.Run.Error)
	}
	if len(g2.Run.Sources) != 1 || g2.Run.Sources[0].Source != g2Key || !strings.Contains(g2.Run.Sources[0].Error, "404") {
		t.Fatalf("g2 的当前失败来源应在 run.sources 中可见，实际 %+v", g2.Run.Sources)
	}
	if len(g2.Sources) != 1 || g2.Sources[0].Source != g2Key || g2.Sources[0].Error != "" {
		t.Fatalf("g2 没有完成记录，顶层只是纯磁盘来源且不带完成错误，实际 %+v", g2.Sources)
	}

	for _, leak := range []string{"supersecret", "hidden", "?token="} {
		if strings.Contains(body, leak) {
			t.Errorf("响应体泄漏了敏感片段 %q：%s", leak, body)
		}
	}
}

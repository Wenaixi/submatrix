package proxies

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestFetchGroupProxiesReturnsGroupLocalSourceOutcomes 锁定每次拉取的来源结果只属于本次调用：
// 同净键的 A/B 两组用不同拉取代理访问同一 URL，A 组失败的脱敏错误不得粘到 B 组的本组结果上，
// 即使全局 SubStats 里仍保留 A 组的失败记录。
func TestFetchGroupProxiesReturnsGroupLocalSourceOutcomes(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-entry.example.com", SubscriptionKey: "k"})
	const (
		subKey = "https://sub-outcome.example.com/feed.yaml"
		proxyA = "http://proxy-a-user:proxy-a-pass@127.0.0.1:17890"
		proxyB = "http://proxy-b-user:proxy-b-pass@127.0.0.1:17891"
	)
	rawURL := subKey + "?token=RAW-SUBSCRIPTION-TOKEN"
	clearSubStatsForTest([]string{subKey})
	t.Cleanup(func() { clearSubStatsForTest([]string{subKey}) })

	installFakeGroupFetcher(t, func(rawURLArg, proxyURL string, _ bool) ([]byte, error) {
		if proxyURL == proxyA {
			return nil, fmt.Errorf("拉取 %s 经代理 %s: 连接超时", rawURLArg, proxyURL)
		}
		return fakeSubYAML(7, 1), nil
	})

	grpA := config.ResolvedGroupConfig{Name: "outcome-a", URLs: []string{rawURL}, FetchProxy: proxyA, FetchProxyExplicit: true}
	grpB := config.ResolvedGroupConfig{Name: "outcome-b", URLs: []string{rawURL}, FetchProxy: proxyB, FetchProxyExplicit: true}

	resA, errA := FetchGroupProxies(grpA)
	if errA == nil {
		t.Fatal("A 组唯一来源拉取失败，整体应返回非 nil error")
	}
	if len(resA.Sources) != 1 {
		t.Fatalf("A 组失败时必须仍返回本次来源结果，实际 %d 条: %+v", len(resA.Sources), resA.Sources)
	}
	outA := resA.Sources[0]
	if outA.Source != subKey {
		t.Fatalf("A 组来源净键=%q，期望 %q", outA.Source, subKey)
	}
	if outA.Error == "" || !strings.Contains(outA.Error, "连接超时") {
		t.Fatalf("A 组来源应带脱敏后的连接超时错误，实际 %q", outA.Error)
	}
	for _, secret := range []string{"RAW-SUBSCRIPTION-TOKEN", "proxy-a-user", "proxy-a-pass"} {
		if strings.Contains(outA.Error, secret) {
			t.Fatalf("A 组来源错误泄露凭据 %q: %q", secret, outA.Error)
		}
		if strings.Contains(outA.Source, secret) {
			t.Fatalf("A 组来源净键不得含凭据 %q: %q", secret, outA.Source)
		}
	}
	if st := readSubStatForTest(subKey); !strings.Contains(st.ErrMsg, "连接超时") {
		t.Fatalf("前置条件：A 组应把失败写入全局 SubStats，实际 ErrMsg=%q", st.ErrMsg)
	}

	resB, errB := FetchGroupProxies(grpB)
	if errB != nil {
		t.Fatalf("B 组应拉取成功，实际 error=%v", errB)
	}
	if len(resB.Nodes) != 1 {
		t.Fatalf("B 组应得到 1 个节点，实际 %d", len(resB.Nodes))
	}
	if len(resB.Sources) != 1 {
		t.Fatalf("B 组应返回 1 条本次来源结果，实际 %d: %+v", len(resB.Sources), resB.Sources)
	}
	outB := resB.Sources[0]
	if outB.Source != outA.Source {
		t.Fatalf("不同拉取代理访问同一 URL 的净键必须一致：A=%q B=%q", outA.Source, outB.Source)
	}
	if outB.Error != "" {
		t.Fatalf("B 组本次成功，来源错误应为空，不得粘上 A 组或全局 SubStats 的历史失败，实际 %q", outB.Error)
	}
	for _, secret := range []string{"RAW-SUBSCRIPTION-TOKEN", "proxy-b-user", "proxy-b-pass"} {
		if strings.Contains(outB.Source, secret) {
			t.Fatalf("B 组来源净键不得含凭据 %q: %q", secret, outB.Source)
		}
	}
	if st := readSubStatForTest(subKey); !strings.Contains(st.ErrMsg, "连接超时") {
		t.Fatalf("全局 SubStats 的历史失败仍应保留（证明 B 的空错误不是靠清全局得到），实际 ErrMsg=%q", st.ErrMsg)
	}
}

// TestFetchGroupProxiesOutcomesOnAllFailed 锁定全部来源失败时：
// 整体返回非 nil error，但仍带回本次 Sources（含来源净键与错误）和原始节点计数 RawCount。
func TestFetchGroupProxiesOutcomesOnAllFailed(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-entry.example.com", SubscriptionKey: "k"})
	const subKey = "https://bad-outcome.example.com/sub"
	rawURL := subKey + "?token=BAD-SUB-TOKEN"
	clearSubStatsForTest([]string{subKey})
	t.Cleanup(func() { clearSubStatsForTest([]string{subKey}) })

	installFakeGroupFetcher(t, func(_, _ string, _ bool) ([]byte, error) {
		return []byte("proxies:\n" +
			"  - name: bad-1\n    type: invalid\n    server: 1.2.3.4\n    port: 443\n" +
			"  - name: bad-2\n    type: invalid\n    server: 1.2.3.5\n    port: 443\n"), nil
	})

	grp := config.ResolvedGroupConfig{Name: "outcome-all-failed", URLs: []string{rawURL}}
	res, err := FetchGroupProxies(grp)
	if err == nil {
		t.Fatal("全部来源都没有可用节点时应返回非 nil error")
	}
	if len(res.Nodes) != 0 {
		t.Fatalf("全部失败时不应有节点，实际 %d", len(res.Nodes))
	}
	if res.RawCount != 2 {
		t.Fatalf("原始节点计数应保留为 2，实际 %d", res.RawCount)
	}
	if len(res.Sources) != 1 {
		t.Fatalf("全部失败时仍必须列出本次来源，实际 %d: %+v", len(res.Sources), res.Sources)
	}
	out := res.Sources[0]
	if out.Source != subKey {
		t.Fatalf("来源净键=%q，期望 %q", out.Source, subKey)
	}
	if out.Error == "" || !strings.Contains(out.Error, "解析无效节点 2") {
		t.Fatalf("来源应带清洗失败原因（解析无效节点 2），实际 %q", out.Error)
	}
	if strings.Contains(out.Source, "BAD-SUB-TOKEN") || strings.Contains(out.Error, "BAD-SUB-TOKEN") {
		t.Fatalf("失败来源的净键与错误都不得含查询凭据，实际 Source=%q Error=%q", out.Source, out.Error)
	}
}

package proxies

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 空壳响应的判据必须只有一个实现，且正式拉取链不得静默。
//
// 历史形态（§63.2 三路证伪已证实）：正式拉取链对「HTTP 200、内容非空、
// 解析无错、但 0 个可用节点」这一形态完全静默 —— 四类失败计数全为零，
// subStatErrParts 返回空切片，ErrMsg 落空串。前端 /api/groups/stats 因此
// 显示「0 节点、无原因」，用户分不清链接失效 / 代理不通 / 被墙 / 空壳，
// 四者修法完全不同。
// 而预检链对同一份输入能报「无可识别节点（空壳响应）」。
//
// 先能红验证：删掉 FetchGroupProxies 里那段 EmptyShellMessage 分支，
// 第一条子用例立刻失败（ErrMsg 为空）；删掉本地路那段，第二条失败。
func TestEmptyShellMessageContract(t *testing.T) {
	// 空壳：0 可用、内容非空、无任何失败计数、无解析错误。
	got := EmptyShellMessage(0, 1024, 0, 0, nil)
	if got == "" {
		t.Fatal("0 可用节点 + 内容非空 + 无失败计数，必须判为空壳")
	}
	if !strings.Contains(got, "无可识别节点") {
		t.Fatalf("空壳文案应说明「无可识别节点」，得到 %q", got)
	}

	// 有可用节点就不是空壳。
	if m := EmptyShellMessage(3, 1024, 0, 0, nil); m != "" {
		t.Fatalf("有可用节点时不得报空壳，得到 %q", m)
	}
	// 有任何一类失败痕迹，就不算「静默空壳」——失败已由各自的计数留痕。
	if m := EmptyShellMessage(0, 1024, 1, 0, nil); m != "" {
		t.Fatalf("已有分块失败计数时不得报空壳，得到 %q", m)
	}
	if m := EmptyShellMessage(0, 1024, 0, 1, nil); m != "" {
		t.Fatalf("已有清洗无效计数时不得报空壳，得到 %q", m)
	}
	// 彻底空 body 属「空响应」另一分支，不在这里报空壳。
	if m := EmptyShellMessage(0, 0, 0, 0, nil); m != "" {
		t.Fatalf("空 body 应走空响应分支，不得报空壳，得到 %q", m)
	}
}

// 正式链：空壳必须在 SubStats 留痕，不能静默落空串。
func TestFetchGroupProxiesRecordsEmptyShell(t *testing.T) {
	const rawURL = "https://empty-shell.example.com/sub.yaml"
	clearSubStatsForTest([]string{rawURL})
	t.Cleanup(func() { clearSubStatsForTest([]string{rawURL}) })

	installFakeGroupFetcher(t, func(_, _ string, _ bool) ([]byte, error) {
		// 合法的 Clash YAML、解析无错、但一个节点都没有 —— 典型空壳。
		return []byte("proxies: []\n"), nil
	})

	grp := config.ResolvedGroupConfig{Name: "empty-shell", URLs: []string{rawURL}}
	if _, _, err := FetchGroupProxies(grp); err == nil {
			// 整组零节点时返回 error 属既有语义，这里不关心正文。
		_ = err
	}

	// 空壳的判据是「来源在 SubStats 里有一条、Total 为 0、但 ErrMsg 非空」。
	// 修复前 ErrMsg 恒为空串，用户只看到「0 节点」而无原因。
	st := readSubStatForTest(rawURL)
	if st.Total != 0 {
		t.Fatalf("空壳来源的 Total 应为 0，得到 %d", st.Total)
	}
	if strings.TrimSpace(st.ErrMsg) == "" {
		t.Fatal("空壳来源必须留下失败原因，否则前端只能显示「0 节点、无原因」")
	}
	if !strings.Contains(st.ErrMsg, "无可识别节点") {
		t.Fatalf("空壳原因应与判据同源（含「无可识别节点」），得到 %q", st.ErrMsg)
	}
}

// 本地路同一判据：粘贴了错格式文本导致 0 节点时也要留痕。
func TestFetchGroupProxiesRecordsLocalEmptyShell(t *testing.T) {
	const localKey = "local://local-shell"
	clearSubStatsForTest([]string{localKey})
	t.Cleanup(func() { clearSubStatsForTest([]string{localKey}) })

	grp := config.ResolvedGroupConfig{
		Name: "local-shell",
		// 只有注释行：解析不报错，但没有节点。
		LocalContent: "# 只有注释，没有任何节点\n",
	}
	if _, _, err := FetchGroupProxies(grp); err == nil {
		_ = err
	}

	st := readSubStatForTest(localKey)
	if st.Total != 0 {
		t.Fatalf("本地空壳来源的 Total 应为 0，得到 %d", st.Total)
	}
	if strings.TrimSpace(st.ErrMsg) == "" {
		t.Fatal("本地空壳来源同样必须留下失败原因")
	}
}

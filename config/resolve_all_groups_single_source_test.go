package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// resolveAllGroupsBody 从 group.go 源码里截出 ResolveAllGroups 的函数体。
// 找不到函数或结束大括号时直接失败：锚点缺失时必须报错，不能静默放行。
func resolveAllGroupsBody(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("group.go")
	if err != nil {
		t.Fatalf("读取 group.go 失败: %v", err)
	}
	s := string(src)
	start := strings.Index(s, "func ResolveAllGroups(")
	if start < 0 {
		t.Fatal("group.go 里找不到 ResolveAllGroups —— 函数改名后本守卫失效，请同步更新")
	}
	rest := s[start:]
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		t.Fatal("ResolveAllGroups 函数体没有找到结束大括号")
	}
	return rest[:end+2]
}

// TestResolveAllGroupsDefaultBranchDelegates 锁定「默认组与普通组只有一份解析实现」。
//
// 为什么只能扫源码：两条路径当前产出完全等价（下一条测试用 DeepEqual 钉了这一点），
// 行为断言区分不出「已经收成一处」还是「两份手抄刚好抄得一样」。能区分的是实现位置——
// 只要有人重新在 ResolveAllGroups 里手写一份 ResolvedGroupConfig 字面量，这里立刻报红。
//
// 先能红验证：收口前本函数体内有 `def := ResolvedGroupConfig{`（31 个字段）且不调用
// ResolveGroup，两条断言都会失败；改为委托 ResolveGroup 后转绿。
func TestResolveAllGroupsDefaultBranchDelegates(t *testing.T) {
	body := resolveAllGroupsBody(t)
	// 剥掉「切片元素类型」这种用法（[]ResolvedGroupConfig{...}），
	// 剩下的 ResolvedGroupConfig{ 才是构造字面量——那正是要防的手抄本。
	body = strings.ReplaceAll(body, "[]ResolvedGroupConfig{", "")
	if strings.Contains(body, "ResolvedGroupConfig{") {
		t.Fatal("ResolveAllGroups 里出现了 ResolvedGroupConfig 字面量：默认组必须走 ResolveGroup，" +
			"不得再手写一份字段对照表（两份实现必然漂移）")
	}
	if !strings.Contains(body, "ResolveGroup(GroupConfig{") {
		t.Fatal("ResolveAllGroups 的默认组分支没有调用 ResolveGroup(GroupConfig{...})")
	}
}

// TestResolveAllGroupsDefaultGroupMatchesResolveGroup 钉住默认组的字段与
// ResolveGroup(等价入参) 完全一致：这是行为层的兜底，即使实现位置变了，
// 「默认组等价于把全局配置当一个组来解析」这条语义也不能丢。
func TestResolveAllGroupsDefaultGroupMatchesResolveGroup(t *testing.T) {
	cases := []Config{
		{},
		{SubUrls: []string{" https://a.example/x ", "", "  ", "https://b.example/y"}},
		{SpeedTestURL: "   ", MinSpeed: 5, MediaCheck: true, EnhancedTag: true, ISPCheck: true, ISPMode: " off ", SuccessLimit: 7},
		{SpeedTestURL: "https://speed.example/x", NameBlocks: []NameBlock{{Type: NameBlockCountryTag}, {Type: PlatformNameBlockType("netflix")}}, Platforms: []string{"openai"}, Separator: "/", NodePrefix: "P", Suffix: "S", UnifyName: true},
		{Timeout: 20000, MinSpeed: 999, SuccessLimit: 0},
	}
	for i, g := range cases {
		got := ResolveAllGroups(g)
		if len(got) != 1 {
			t.Fatalf("case %d: 期望 1 个默认组，实际 %d", i, len(got))
		}
		want := ResolveGroup(GroupConfig{
			Name:   "default",
			Remark: "默认组",
			URLs:   filterCleanUrls(g.SubUrls),
		}, g)
		if !reflect.DeepEqual(got[0], want) {
			t.Errorf("case %d: 默认组与 ResolveGroup 不一致\n got=%+v\nwant=%+v", i, got[0], want)
		}
	}
}

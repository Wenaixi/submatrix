package config

import (
	"reflect"
	"testing"
)

func TestResolveAllGroups_DefaultAndProtocols(t *testing.T) {
	global := Config{
		Timeout:  3000,
		MinSpeed: 1024,
		SubUrls:  []string{"http://legacy.url"},
	}

	// 1. 测试未定义任何 groups 时，默认组自动继承 filter_protocols = ["http"]
	//    与 rule_preset = DefaultRulePreset（2026-12-27 起为 mrs）
	groups := ResolveAllGroups(global)
	if len(groups) != 1 {
		t.Fatalf("expected 1 default group, got %d", len(groups))
	}
	def := groups[0]
	if !reflect.DeepEqual(def.FilterProtocols, []string{"http"}) {
		t.Errorf("expected default FilterProtocols = [http], got %v", def.FilterProtocols)
	}
	if def.RulePreset != DefaultRulePreset {
		t.Errorf("expected default RulePreset = %s, got %s", DefaultRulePreset, def.RulePreset)
	}
	if !def.MatchesProtocol("http") || !def.MatchesProtocol("HTTP") {
		t.Errorf("expected MatchesProtocol(http) to be true")
	}
	if def.MatchesProtocol("vless") {
		t.Errorf("expected MatchesProtocol(vless) to be false")
	}

	// 2. 测试显式配置组代理、规则预设与多协议过滤
	customFilter := []string{"http", "socks5", "ssr"}
	global.Groups = []GroupConfig{
		{
			Name:            "custom-a",
			Proxy:           "http://127.0.0.1:10808",
			RulePreset:      RulePresetProLite,
			FilterProtocols: customFilter,
			URLs:            []string{"https://example.com/sub"},
		},
		{
			Name:            "custom-b",
			FilterProtocols: []string{}, // 显式允许所有协议
			URLs:            []string{"https://example.com/sub2"},
		},
	}

	groups = ResolveAllGroups(global)
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(groups))
	}

	ga := groups[0]
	if ga.Proxy != "http://127.0.0.1:10808" {
		t.Errorf("expected Proxy http://127.0.0.1:10808, got %s", ga.Proxy)
	}
	if ga.RulePreset != RulePresetProLite {
		t.Errorf("expected custom-a RulePreset pro_lite, got %s", ga.RulePreset)
	}
	if !ga.MatchesProtocol("SOCKS5") || !ga.MatchesProtocol("ssr") {
		t.Errorf("expected custom-a to match socks5 and ssr")
	}

	gb := groups[1]
	if gb.RulePreset != DefaultRulePreset {
		t.Errorf("expected custom-b fallback RulePreset %s, got %s", DefaultRulePreset, gb.RulePreset)
	}
}

func TestResolveAllGroupsSortsByPriority(t *testing.T) {
	g := Config{
		Groups: []GroupConfig{
			{Name: "b", URLs: []string{"https://b"}, Priority: 20},
			{Name: "a", URLs: []string{"https://a"}, Priority: 10},
			{Name: "c", URLs: []string{"https://c"}, Priority: 10}, // 同 10，应保持声明顺序
		},
	}
	got := ResolveAllGroups(g)
	want := []string{"a", "c", "b"}
	for i, w := range want {
		if got[i].Name != w {
			t.Fatalf("ResolveAllGroups 排序错: got[%d]=%s want %s (全序 %v)", i, got[i].Name, w, names(got))
		}
	}
}

func names(gs []ResolvedGroupConfig) []string {
	out := make([]string, len(gs))
	for i, g := range gs {
		out[i] = g.Name
	}
	return out
}

func TestResolveAllGroupsPriorityEdge(t *testing.T) {
	// 极端：负数 priority、同 priority、零值混合排序
	g := Config{
		Groups: []GroupConfig{
			{Name: "neg", URLs: []string{"https://neg"}, Priority: -5},
			{Name: "zero", URLs: []string{"https://zero"}, Priority: 0},
			{Name: "same1", URLs: []string{"https://s1"}, Priority: 10},
			{Name: "same2", URLs: []string{"https://s2"}, Priority: 10},
			{Name: "large", URLs: []string{"https://lg"}, Priority: 900},
		},
	}
	got := ResolveAllGroups(g)
	want := []string{"neg", "zero", "same1", "same2", "large"} // 负数最前，同值稳定
	for i, w := range want {
		if got[i].Name != w {
			t.Fatalf("极端排序错: got[%d]=%s want %s (全序 %v)", i, got[i].Name, w, names(got))
		}
	}
}

// 【r8proxyconf-5 删除】原 TestFindGroupByTagOrURLNoMatch 锁定了「未匹配回退第一个组」
// 的外溢语义；函数已删，此测试一并删除（潜伏解除，见 group.go 删除说明）。

// TestResolveGroupEnhancedTagInheritance 校验 enhanced-tag 的组级继承：
// 未配置时跟随全局；显式 true 可打开；显式 false 必须能覆盖全局的 true。
func TestResolveGroupEnhancedTagInheritance(t *testing.T) {
	on, off := true, false

	cases := []struct {
		name   string
		global bool
		group  *bool
		want   bool
	}{
		{"全局开、组未配", true, nil, true},
		{"全局关、组未配", false, nil, false},
		{"全局关、组显式开", false, &on, true},
		{"全局开、组显式关", true, &off, false},
	}
	for _, tc := range cases {
		got := ResolveGroup(GroupConfig{Name: "g", EnhancedTag: tc.group}, Config{EnhancedTag: tc.global})
		if got.EnhancedTag != tc.want {
			t.Errorf("%s: EnhancedTag = %v, want %v", tc.name, got.EnhancedTag, tc.want)
		}
	}

	// 未配置任何 groups 时，default 组等价于全局配置
	for _, global := range []bool{true, false} {
		groups := ResolveAllGroups(Config{EnhancedTag: global})
		if len(groups) != 1 || groups[0].EnhancedTag != global {
			t.Errorf("default 组应继承全局 EnhancedTag=%v，实际 %v", global, groups[0].EnhancedTag)
		}
	}
}

// TestGroupTimeoutNoGlobalInheritance 锁定 2026-11-21 的语义变更：
// 组级 timeout <= 0 时取 GroupDefaultTimeout，全局 Config.Timeout 不再参与任何计算。
func TestGroupTimeoutNoGlobalInheritance(t *testing.T) {
	cases := []struct {
		name          string
		globalTimeout int
		groupTimeout  int
		want          int
	}{
		{"组未配置、全局有值也不继承", 20000, 0, GroupDefaultTimeout},
		{"组显式填 5000 用组值", 20000, 5000, 5000},
		{"全局为 0、组未配置取默认", 0, 0, GroupDefaultTimeout},
		{"组负值视为未配置", 20000, -1, GroupDefaultTimeout},
	}
	for _, tc := range cases {
		got := ResolveGroup(
			GroupConfig{Name: "g", Timeout: tc.groupTimeout},
			Config{Timeout: tc.globalTimeout},
		)
		if got.Timeout != tc.want {
			t.Errorf("%s: Timeout = %d, want %d", tc.name, got.Timeout, tc.want)
		}
	}

	// 无 groups 时的 default 组同样不受全局 timeout 影响
	for _, globalTimeout := range []int{0, 20000} {
		groups := ResolveAllGroups(Config{Timeout: globalTimeout, SubUrls: []string{"https://example.com/sub"}})
		if len(groups) != 1 {
			t.Fatalf("expected 1 default group, got %d", len(groups))
		}
		if groups[0].Timeout != GroupDefaultTimeout {
			t.Errorf("global timeout=%d: default 组 Timeout = %d, want %d",
				globalTimeout, groups[0].Timeout, GroupDefaultTimeout)
		}
	}
}

func TestValidateGroupNameAndSubURL(t *testing.T) {
	for _, name := range []string{"hneko", "mtf-1", "a_b"} {
		if err := ValidateGroupName(name); err != nil {
			t.Errorf("ValidateGroupName(%q) 不应报错: %v", name, err)
		}
	}
	for _, name := range []string{"", "a/b", "含空格 a", "CON", "com1", "LPT9"} {
		if err := ValidateGroupName(name); err == nil {
			t.Errorf("ValidateGroupName(%q) 应报错", name)
		}
	}
	for _, u := range []string{"https://example.com/sub", "http://x/y", "/group/free-a/all.yaml"} {
		if err := ValidateSubURL(u); err != nil {
			t.Errorf("ValidateSubURL(%q) 不应报错: %v", u, err)
		}
	}
	for _, u := range []string{"", "file:///etc/passwd", "ftp://x", "/other/path", "ss://abc"} {
		if err := ValidateSubURL(u); err == nil {
			t.Errorf("ValidateSubURL(%q) 应报错", u)
		}
	}
}

// TestValidateSubURLPROXY4 回归 PROXY-4：回环拒绝、fragment/query 放行、history 定死不一致拒绝。
func TestValidateSubURLPROXY4(t *testing.T) {
	for _, u := range []string{
		"http://127.0.0.1:8199/group/x/all.yaml",
		"http://localhost:8199/group/x/all.yaml",
		"http://[::1]:8199/group/x/all.yaml",
	} {
		if err := ValidateSubURL(u); err == nil {
			t.Errorf("ValidateSubURL(%q) 应拒绝回环绝对地址", u)
		}
	}
	for _, u := range []string{
		"/group/x/all.yaml#tag",
		"/group/x/all.yaml?foo=1",
		"https://mirror.example.com/group/x/history.yaml",
	} {
		if err := ValidateSubURL(u); err != nil {
			t.Errorf("ValidateSubURL(%q) 不应报错: %v", u, err)
		}
	}
	if err := ValidateSubURL("/group/x/history.yaml"); err == nil {
		t.Error("相对 history 应被拒绝（与运行时一致）")
	}
}

func TestEffectiveNameBlocksAllUnknownReturnsNil(t *testing.T) {
	r := ResolvedGroupConfig{NameBlocks: []NameBlock{{Type: "bogus"}}}
	if got := r.EffectiveNameBlocks(); got != nil {
		t.Errorf("全未知块应返回 nil（走旧命名），实际 %#v", got)
	}
}

// TestListenPortNumber 覆盖 listen-port 的各种写法，确保本机口径。
func TestListenPortNumber(t *testing.T) {
	cases := []struct{ raw, want string }{
		{":8199", "8199"},
		{"8199", "8199"},
		{"0.0.0.0:9000", "9000"},
		{"127.0.0.1:9100", "9100"},
		{"", DefaultListenPort},
		{"abc", DefaultListenPort},
		{":0", DefaultListenPort},
		{":99999", DefaultListenPort},
	}
	for _, tc := range cases {
		if got := ListenPortNumber(tc.raw); got != tc.want {
			t.Errorf("ListenPortNumber(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

// TestLoopbackLiteralCrossCheck 锁定回环判定的单一口径（R5 网络修复）：
// 校验层（ValidateSubURL）放行当且仅当主机不是回环字面量，
// 且 inet_aton 形态（点分八进制/多段/末段展开/纯整数/十六进制）都按
// inet_aton 语义展开。修复前 ValidateSubURL 只认 netip 与单段整数，
// http://127.1/、http://0177.0.0.1/、http://0x7f.1/ 能存进配置，
// 运行期拉取却被 isLoopbackIPLiteral 拒绝。
func TestLoopbackLiteralCrossCheck(t *testing.T) {
	cases := []struct {
		host     string
		loopback bool
		// expand 非空时断言 parseInetAton 展开结果（点分四元组）。
		expand string
		// urlHost 非空时用它拼 URL（IPv6 字面量必须是 [::1] 形态）。
		urlHost string
	}{
		{"127.0.0.1", true, "127.0.0.1", ""},
		{"127.1", true, "127.0.0.1", ""},
		{"0177.0.0.1", true, "127.0.0.1", ""},
		{"0x7f.1", true, "127.0.0.1", ""},
		{"0x7f000001", true, "127.0.0.1", ""},
		{"2130706433", true, "127.0.0.1", ""},
		{"localhost", true, "", ""},
		{"LOCALHOST.", true, "", ""},
		{"0.0.0.0", true, "0.0.0.0", ""},
		{"0", true, "0.0.0.0", ""},
		{"::1", true, "", "[::1]"},
		{"::ffff:127.0.0.1", true, "", "[::ffff:127.0.0.1]"},
		{"127.0.0.1.", true, "", ""},
		{"8.8.8.8", false, "8.8.8.8", ""},
		{"example.com", false, "", ""},
		{"127.0.0.300", false, "", ""},
		{"1.2.3.4.5", false, "", ""},
		{"08", false, "", ""},
	}
	for _, tc := range cases {
		got := IsLoopbackHostLiteral(tc.host)
		if got != tc.loopback {
			t.Errorf("IsLoopbackHostLiteral(%q)=%v want %v", tc.host, got, tc.loopback)
		}
		// 校验层与判定层必须同口径：放行当且仅当不是回环。
		urlHost := tc.host
		if tc.urlHost != "" {
			urlHost = tc.urlHost
		}
		err := ValidateSubURL("http://" + urlHost + "/x")
		if (err == nil) == tc.loopback {
			t.Errorf("ValidateSubURL(http://%s/x)=%v，与回环判定 %v 不一致", urlHost, err, tc.loopback)
		}
		if tc.expand != "" {
			addr, ok := parseInetAton(tc.host)
			if !ok {
				t.Errorf("parseInetAton(%q) 应成功", tc.host)
			} else if addr.String() != tc.expand {
				t.Errorf("parseInetAton(%q)=%s want %s", tc.host, addr, tc.expand)
			}
		}
	}
}

// TestParseListenPort 严格端口解析：合法写法归一为纯端口，越界/非数字/坏 host:port 一律报错。
func TestParseListenPort(t *testing.T) {
	ok := []struct{ raw, want string }{
		{":8199", "8199"},
		{"8199", "8199"},
		{"0.0.0.0:9000", "9000"},
		{"127.0.0.1:9100", "9100"},
		{"[::1]:9200", "9200"},
		{"localhost:9300", "9300"},
	}
	for _, tc := range ok {
		if got, err := ParseListenPort(tc.raw); err != nil || got != tc.want {
			t.Errorf("ParseListenPort(%q) = %q, %v；期望 %q, nil", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"", ":0", ":65536", ":70000", ":abc", "abc", "host:", "host:abc", "host:70000", "::1"} {
		if got, err := ParseListenPort(raw); err == nil {
			t.Errorf("ParseListenPort(%q) 应报错，实际返回 %q", raw, got)
		}
	}
}

// TestValidateSubURLRejectsEmptyHost 回归：http:// 这类无主机地址必须拒绝，
// 不能只凭 scheme 前缀放行（IsLoopbackLiteralURL 对空 host 会拼出 http://http://）。
func TestValidateSubURLRejectsEmptyHost(t *testing.T) {
	for _, u := range []string{"http://", "https://", "http:///path", "https://?x=1", "http://:8199/x"} {
		if err := ValidateSubURL(u); err == nil {
			t.Errorf("ValidateSubURL(%q) 应报错", u)
		}
	}
	for _, u := range []string{"http://host/x", "https://example.com/sub?token=1"} {
		if err := ValidateSubURL(u); err != nil {
			t.Errorf("ValidateSubURL(%q) 不应报错: %v", u, err)
		}
	}
}

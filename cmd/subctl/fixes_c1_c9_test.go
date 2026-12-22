package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// C1 回归：set *string 空串建空指针（强制直连可表达），null/~ 才置 nil；
// bool/int 空串仍清空继承。
func TestSetPathPtrStringEmptyVsNull(t *testing.T) {
	mk := func() *config.Config {
		fp := "http://proxy:8080"
		sep := "-"
		ep := true
		return &config.Config{Groups: []config.GroupConfig{{
			Name: "g1", FetchProxy: &fp, Separator: &sep, Enabled: &ep,
		}}}
	}
	// fetch-proxy 空串 → 非 nil 空指针
	cfg := mk()
	if _, err := setPath(reflect.ValueOf(cfg), "groups.0.fetch-proxy", ""); err != nil {
		t.Fatalf("set fetch-proxy 空串失败: %v", err)
	}
	if cfg.Groups[0].FetchProxy == nil || *cfg.Groups[0].FetchProxy != "" {
		t.Errorf("空串应建空指针，实际 %v", cfg.Groups[0].FetchProxy)
	}
	// fetch-proxy null → nil
	cfg = mk()
	if _, err := setPath(reflect.ValueOf(cfg), "groups.0.fetch-proxy", "null"); err != nil {
		t.Fatalf("set fetch-proxy null 失败: %v", err)
	}
	if cfg.Groups[0].FetchProxy != nil {
		t.Errorf("null 应置 nil，实际 %q", *cfg.Groups[0].FetchProxy)
	}
	// separator 空串 → 非 nil 空指针
	cfg = mk()
	if _, err := setPath(reflect.ValueOf(cfg), "groups.0.separator", ""); err != nil {
		t.Fatalf("set separator 空串失败: %v", err)
	}
	if cfg.Groups[0].Separator == nil || *cfg.Groups[0].Separator != "" {
		t.Errorf("separator 空串应建空指针，实际 %v", cfg.Groups[0].Separator)
	}
	// bool 空串 → nil（清继承）
	cfg = mk()
	if _, err := setPath(reflect.ValueOf(cfg), "groups.0.enabled", ""); err != nil {
		t.Fatalf("set enabled 空串失败: %v", err)
	}
	if cfg.Groups[0].Enabled != nil {
		t.Errorf("bool 空串应置 nil，实际 %v", *cfg.Groups[0].Enabled)
	}
}

// C4 回归：set 改坏组名保存前全量校验拦截，文件不得落盘坏名。
func TestSetRejectsBadGroupName(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: good\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "groups.0.name", "../evil"}); got == 0 {
		t.Fatal("坏组名 set 应失败退出")
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "evil") {
		t.Errorf("坏组名不得落盘，文件已含 evil:\n%s", raw)
	}
}

// C4 另一面：合法改名仍可成功（不误拦）。
func TestSetAllowsGoodGroupName(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: good\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "groups.0.name", "better"}); got != 0 {
		t.Fatalf("合法改名应成功，退出码 %d", got)
	}
	cfg, err := loadConfig(p)
	if err != nil || len(cfg.Groups) != 1 || cfg.Groups[0].Name != "better" {
		t.Errorf("合法改名未生效: %+v err=%v", cfg.Groups, err)
	}
}

// C9 回归：未知 isp-mode / 未知块类型经 set 与 validate 均被拦。
func TestSetRejectsUnknownISPModeAndBlockType(t *testing.T) {
	cfg := &config.Config{Groups: []config.GroupConfig{{Name: "g1", URLs: []string{"https://example.com/a.yaml"}}}}
	// set 路径校验在 runCLI 层；纯校验函数 validateGroupsForSave 锁同口径。
	bad := "bogus"
	cfg.Groups[0].ISPMode = &bad
	if err := validateGroupsForSave(cfg); err == nil {
		t.Error("未知 isp-mode 应被 validateGroupsForSave 拦下")
	}
	cfg.Groups[0].ISPMode = nil
	cfg.Groups[0].NameBlocks = []config.NameBlock{{Type: "bogus"}}
	if err := validateGroupsForSave(cfg); err == nil {
		t.Error("未知块类型应被 validateGroupsForSave 拦下")
	}
	// runCLI set isp-mode 未知应非零退出且不落盘
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "groups.0.isp-mode", "bogus"}); got == 0 {
		t.Error("set 未知 isp-mode 应失败")
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "bogus") {
		t.Errorf("未知 isp-mode 不得落盘:\n%s", raw)
	}
}

// C6 回归：脱敏统一 Redacted，userinfo 不得明文；键名 s3-access-id 命中脱敏。
func TestRedactUserinfoAndS3IDKey(t *testing.T) {
	got := stripURLQueryForRedact("https://user:pass@host.example/sub?token=SECRET")
	// url.Redacted() 只掩密码、保留用户名（标准口径）：断言密码与 query 不在，
	// 用户名在属预期（与 stripQuery/Redacted 同口径）。
	if strings.Contains(got, "pass") || strings.Contains(got, "SECRET") {
		t.Errorf("userinfo 密码与 query 都须脱敏，实际 %q", got)
	}
	if !isSensitiveYAMLKey("s3-access-id") {
		t.Error("s3-access-id 应为敏感键")
	}
	if !isSensitiveKeyPath("s3-access-id") {
		t.Error("s3-access-id 路径应为敏感")
	}
	out := redactYAMLValue(map[string]any{"s3-access-id": "AKIDEXAMPLESECRET", "nested": map[string]any{"u": "https://u:p@h/x?token=T"}})
	m := out.(map[string]any)
	if fmt.Sprint(m["s3-access-id"]) == "AKIDEXAMPLESECRET" {
		t.Error("s3-access-id 值必须脱敏")
	}
	nested := m["nested"].(map[string]any)["u"].(string)
	if strings.Contains(nested, "u:p@") || strings.Contains(nested, "token=") {
		t.Errorf("嵌套 URL userinfo/query 须脱敏，实际 %q", nested)
	}
}

// C7 回归：validate 错误内嵌原始 URL 不得泄漏，明文输出扫描。
func TestRedactErrorTextStripsURLToken(t *testing.T) {
	in := "bad url https://user:pass@host.example/sub?token=TOPSECRET end"
	out := redactErrorText(in)
	if strings.Contains(out, "TOPSECRET") || strings.Contains(out, "pass") {
		t.Errorf("错误文本 URL 密码与 token 须脱敏，实际 %q", out)
	}
	if out2 := redactErrorText("no url here"); out2 != "no url here" {
		t.Errorf("无 URL 应原样，实际 %q", out2)
	}
}

// C8 回归：未知顶层键save中止；探针不符报错中止且原文件不变。
func TestSaveConfigRejectsUnknownTopLevelKey(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ncustom-unknown-key: keepme\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ListenPort = ":18299"
	if err := saveConfig(p, cfg); err == nil {
		t.Fatal("未知顶层键时保存应报错中止，禁止静默丢键")
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("中止后原文件应不变，实际:\n%s", raw)
	}
}

// 返工1 回归：无 scheme 的相对/裸串错误不得泄漏 token。
func TestRedactErrorTextStripsSchemelessToken(t *testing.T) {
	for _, in := range []string{
		"相对路径不合法: /foo?token=TOPSECRET",
		"bad ../x.yaml?key=TOPSECRET2 end",
		"组内引用只允许 /group/x/all.yaml: /other?token=TOPSECRET3",
	} {
		out := redactErrorText(in)
		for _, secret := range []string{"TOPSECRET", "TOPSECRET2", "TOPSECRET3"} {
			if strings.Contains(out, secret) {
				t.Errorf("错误文本 token 须脱敏，输入 %q 输出 %q", in, out)
			}
		}
	}
	// stripURLQueryForRedact 对相对串同样剥 query（get 脱敏路径）。
	got := stripURLQueryForRedact("/foo?token=TOPSECRET")
	if strings.Contains(got, "TOPSECRET") {
		t.Errorf("get 脱敏不得泄漏相对串 token，实际 %q", got)
	}
	// 经 ValidateSubURL 错误链：含原始相对串的报错经 redactErrorText 不含明文。
	err := config.ValidateSubURL("/foo?token=TOPSECRET")
	if err == nil {
		t.Fatal("相对坏路径应报错")
	}
	if out := redactErrorText(err.Error()); strings.Contains(out, "TOPSECRET") {
		t.Errorf("ValidateSubURL 错误脱敏后仍含明文 token: %q", out)
	}
	// runCLI validate 集成：坏相对 URL 配置的 validate 输出不含明文 token（走文件回读断言错误路径产出）。
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['/foo?token=TOPSECRET']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateGroupsForSave(cfg); err == nil || strings.Contains(redactErrorText(err.Error()), "TOPSECRET") {
		t.Errorf("set/validate 同口径校验错误不得含明文 token，err=%v", err)
	}
}

// 返工2 回归：set 全局 name-blocks 未知类型被拒且文件不变；全局 isp-mode 同口径。
func TestSetRejectsUnknownGlobalEnum(t *testing.T) {
	// 纯校验函数：全局未知块/未知 isp-mode 都拦截。
	cfg := &config.Config{ISPMode: "bogus", NameBlocks: []config.NameBlock{{Type: "country"}}}
	if err := validateGroupsForSave(cfg); err == nil {
		t.Error("全局未知 isp-mode 应拦截")
	}
	cfg.ISPMode = "auto"
	cfg.NameBlocks = []config.NameBlock{{Type: "bogus"}}
	if err := validateGroupsForSave(cfg); err == nil {
		t.Error("全局未知块类型应拦截")
	}
	// runCLI 集成：set name-blocks.0.type bogus 被拒，文件逐字不变。
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "name-blocks.0.type", "bogus"}); got == 0 {
		t.Fatal("set 全局未知块类型应非零退出")
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("被拒后文件应不变，实际:\n%s", raw)
	}
	if got := runCLI([]string{"subctl", "--config", p, "set", "isp-mode", "bogus"}); got == 0 {
		t.Fatal("set 全局未知 isp-mode 应非零退出")
	}
	raw, _ = os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("被拒后文件应不变，实际:\n%s", raw)
	}
}

// 补充回归：经 set 改重名组 / 未知 preset / 非法 URL 三形态均不落盘。
func TestSetRejectsDupNameUnknownPresetBadURL(t *testing.T) {
	mk := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		p := filepath.Join(dir, "config.yaml")
		body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n  - name: g2\n    urls: ['https://example.com/b.yaml']\n"
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p, body
	}
	cases := []struct {
		name      string
		path, val string
	}{
		{"重名", "groups.1.name", "g1"},
		{"未知preset", "groups.0.rule-preset", "nope-preset"},
		{"非法URL", "groups.0.urls", "file:///etc/passwd"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, body := mk(t)
			captureExit(t)
			if got := runCLI([]string{"subctl", "--config", p, "set", tc.path, tc.val}); got == 0 {
				t.Fatalf("set %s=%s 应非零退出", tc.path, tc.val)
			}
			raw, _ := os.ReadFile(p)
			if string(raw) != body {
				t.Errorf("被拒后文件应不变，path=%s val=%s 实际:\n%s", tc.path, tc.val, raw)
			}
		})
	}
}

// 返工3 回归：全局 separator="" 被拒并指路组级；组级显式空正常放行。
func TestSetGlobalSeparatorEmptyRejectedGroupLevelOK(t *testing.T) {
	// 纯判定
	if !isGlobalSeparatorPath("separator") || !isGlobalSeparatorPath("Separator") {
		t.Error("全局 separator 路径应识别")
	}
	if isGlobalSeparatorPath("groups.0.separator") {
		t.Error("组级 separator 不应判为全局")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	// 全局空串：拒绝且文件不变（不假成功打印已写入）
	if got := runCLI([]string{"subctl", "--config", p, "set", "separator", ""}); got == 0 {
		t.Fatal("全局 separator 置空应被拒绝")
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("被拒后文件应不变，实际:\n%s", raw)
	}
	// 组级空串：正常放行并落盘为空指针形态（文件含 separator 键）
	if got := runCLI([]string{"subctl", "--config", p, "set", "groups.0.separator", ""}); got != 0 {
		t.Fatalf("组级 separator 置空应放行，退出码 %d", got)
	}
	cfg, err := loadConfig(p)
	if err != nil || len(cfg.Groups) != 1 {
		t.Fatalf("重载失败: %v", err)
	}
	if cfg.Groups[0].Separator == nil || *cfg.Groups[0].Separator != "" {
		t.Errorf("组级显式空应落盘为空指针，实际 %v", cfg.Groups[0].Separator)
	}
}

// 残余返工回归：loadConfig 副本改 Platforms[0]/NameBlocks[0] 不得污染 OriginDefaultConfig 默认底数组。
func TestLoadConfigDeepCopyDoesNotPolluteDefaults(t *testing.T) {
	wantPlatforms := append([]string(nil), config.OriginDefaultConfig.Platforms...)
	wantBlocks := append([]config.NameBlock(nil), config.OriginDefaultConfig.NameBlocks...)
	if len(wantPlatforms) == 0 || len(wantBlocks) == 0 {
		t.Fatalf("默认 Platforms/NameBlocks 不应为空，platforms=%v blocks=%v", wantPlatforms, wantBlocks)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("listen-port: ':8199'\napi-key: 'k1234567890'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Platforms[0] = "polluted-platform"
	cfg.NameBlocks[0].Type = "polluted-block"
	if config.OriginDefaultConfig.Platforms[0] != wantPlatforms[0] {
		t.Errorf("Platforms 默认底数组被污染：want %q got %q", wantPlatforms[0], config.OriginDefaultConfig.Platforms[0])
	}
	if config.OriginDefaultConfig.NameBlocks[0].Type != wantBlocks[0].Type {
		t.Errorf("NameBlocks 默认底数组被污染：want %q got %q", wantBlocks[0].Type, config.OriginDefaultConfig.NameBlocks[0].Type)
	}
}

func TestDropNilGroupKeysProbeMismatchErrors(t *testing.T) {
	// Marshal 一个无 groups 的配置 → 探针无 groups 键，与组数不符必须报错。
	out := []byte("listen-port: ':8199'\n")
	groups := []config.GroupConfig{{Name: "g1" /* NameBlocks nil */}}
	if _, err := dropNilGroupKeys(out, groups); err == nil {
		t.Fatal("探针不符应报错中止，禁止原样返回假成功")
	}
}

// glue-8：set groups.N.name 改名会断订阅端点与默认分享，必须能识别出该路径。
func TestGroupNamePathIndex(t *testing.T) {
	cases := []struct {
		path string
		idx  int
		ok   bool
	}{
		{"groups.0.name", 0, true},
		{"Groups.2.Name", 2, true},
		{"groups.0.remark", 0, false},
		{"groups.name", 0, false},
		{"groups.x.name", 0, false},
		{"sub-urls.0", 0, false},
	}
	for _, tc := range cases {
		idx, ok := groupNamePathIndex(tc.path)
		if ok != tc.ok || (ok && idx != tc.idx) {
			t.Errorf("groupNamePathIndex(%q) = (%d,%v), want (%d,%v)", tc.path, idx, ok, tc.idx, tc.ok)
		}
	}
}

// glue-8：改名告警必须点名三条后果（旧默认分享、新默认分享延迟、订阅端点变名）
// 并指路 WebUI；同名改写不该打扰用户。
func TestGroupRenameWarning(t *testing.T) {
	if w := groupRenameWarning("free-a", " free-a "); w != "" {
		t.Errorf("同名（含空白）不应告警，got %q", w)
	}
	w := groupRenameWarning("free-a", "free-b")
	for _, want := range []string{"free-a", "free-b", "默认分享", "/group/free-b/", "WebUI"} {
		if !strings.Contains(w, want) {
			t.Errorf("改名告警缺少 %q: %q", want, w)
		}
	}
}

// glue-9：public-url 是订阅直链的基准，WebUI 保存会拒绝坏值；
// validate 与 set 共用 collectProblems，必须同口径拦截，空值仍放行。
func TestCollectProblemsValidatesPublicURL(t *testing.T) {
	newCfg := func(publicURL string) *config.Config {
		return &config.Config{
			ListenPort: ":8199",
			APIKey:     "test-key",
			PublicURL:  publicURL,
			Groups:     []config.GroupConfig{{Name: "g1", URLs: []string{"http://example.com/a"}}},
		}
	}

	if probs := collectProblems(newCfg("https://bad:99999")); !containsProblem(probs, "public-url") {
		t.Fatalf("坏 public-url 应被判问题，实际 problems=%v", probs)
	}
	if probs := collectProblems(newCfg("")); containsProblem(probs, "public-url") {
		t.Fatalf("空 public-url 应放行（按请求推导），实际 problems=%v", probs)
	}
}

// glue-9 的命令层证据：validate 是容器/CI 的配置闸门，
// public-url 坏值必须带出非零退出码，不能只打印问题却 exit 0。
func TestValidateReturnsNonZeroOnBadPublicURL(t *testing.T) {
	cfg := writeTempConfig(t, "listen-port: ':8199'\n"+
		"api-key: 'test-key'\n"+
		"public-url: 'https://bad:99999'\n"+
		"groups:\n"+
		"  - name: g1\n"+
		"    urls: ['http://example.com/a']\n")

	code := captureExit(t)
	if got := runCLI([]string{"subctl", "--config", cfg, "validate"}); got == 0 {
		t.Fatal("public-url 非法时 validate 退出码仍是 0，坏配置会被放行")
	}
	if c := code.Load(); c == 0 {
		t.Fatal("cli.OsExiter 收到 0，说明失败路径没有带出非零退出码")
	}
}

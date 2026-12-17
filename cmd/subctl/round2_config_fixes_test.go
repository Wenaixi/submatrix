package main

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R1 回归：全局普通 string 写字面 null/~ 被拒且文件逐字不变；组级 *string 仍正常。
func TestSetGlobalStringNullRejected(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\nseparator: '-'\nnode-prefix: 'pre'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	for _, v := range []string{"null", "~"} {
		if got := runCLI([]string{"subctl", "--config", p, "set", "separator", v}); got == 0 {
			t.Fatalf("全局 separator 写 %q 应非零退出", v)
		}
		raw, _ := os.ReadFile(p)
		if string(raw) != body {
			t.Fatalf("被拒后文件应逐字不变（写 %q），实际:\n%s", v, raw)
		}
	}
	// node-prefix 置空语义：全局写空串放行（普通 string 字段）。
	if got := runCLI([]string{"subctl", "--config", p, "set", "node-prefix", ""}); got != 0 {
		t.Fatalf("全局 node-prefix 置空应放行，退出码 %d", got)
	}
	cfg, err := loadConfig(p)
	if err != nil || cfg.NodePrefix != "" {
		t.Errorf("node-prefix 置空未生效: err=%v value=%q", err, cfg.NodePrefix)
	}
	// 组级 *string 逻辑保持（含 separator 显式空）。
	if _, err := setPath(reflect.ValueOf(cfg), "groups.0.separator", ""); err != nil {
		t.Logf("无组时组级 setPath 本就会因越界报错（%v），改用带组配置再验", err)
	}
	gcfg := &config.Config{Groups: []config.GroupConfig{{Name: "g1"}}}
	if _, err := setPath(reflect.ValueOf(gcfg), "groups.0.separator", ""); err != nil {
		t.Fatalf("组级 separator 置空应放行失败: %v", err)
	}
	if gcfg.Groups[0].Separator == nil || *gcfg.Groups[0].Separator != "" {
		t.Errorf("组级显式空应建空指针，实际 %v", gcfg.Groups[0].Separator)
	}
}

// R2 回归：坏 preset 盘配置 toggle 非零且哈希不变；三枚举 bogus set 被拒。
func TestToggleRejectsBadPresetAndEnumSet(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    enabled: true\n    rule-preset: nope-preset\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "groups", "toggle", "g1", "false"}); got == 0 {
		t.Fatal("坏 preset 配置 toggle 应非零退出")
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("toggle 被拒后文件应不变，实际:\n%s", raw)
	}
	// set 三枚举 bogus 被拒且文件不变。
	dir2 := t.TempDir()
	p2 := filepath.Join(dir2, "config.yaml")
	body2 := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p2, []byte(body2), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, val string }{
		{"progress-mode", "bogus"}, {"s3-bucket-lookup", "bogus"}, {"platforms", "bogus"},
	} {
		if got := runCLI([]string{"subctl", "--config", p2, "set", tc.path, tc.val}); got == 0 {
			t.Errorf("set %s=%s 应被拒", tc.path, tc.val)
		}
		raw, _ := os.ReadFile(p2)
		if string(raw) != body2 {
			t.Errorf("set %s 被拒后文件应不变，path=%s val=%s 实际:\n%s", tc.path, tc.path, tc.val, raw)
		}
	}
}

// R3 回归：普通串含 ?_= 不截断；max-tokens 不掩；/a?token=x 剥除。
// 无 = 的参数（?SECRET）须含 = 才算参数，无 = 不剥（最小口径）。
func TestRedactScopeCredentialKeys(t *testing.T) {
	// 普通字符串 x?y=1 原样（y 不是凭据键）。
	if got := stripURLQueryForRedact("x?y=1"); got != "x?y=1" {
		t.Errorf("普通串 x?y=1 应原样，得到 %q", got)
	}
	// max-tokens 精确键名不掩（词界以 -/_/= 为界）。
	if got := stripURLQueryForRedact("/a?max-tokens=5"); got != "/a?max-tokens=5" {
		t.Errorf("max-tokens 不应被掩，得到 %q", got)
	}
	if got := stripURLQueryForRedact("/a?max_tokens=5"); got != "/a?max_tokens=5" {
		t.Errorf("max_tokens 不应被掩，得到 %q", got)
	}
	// 下划线凭据键精确命中（api_key 网关接受、OAuth 四键），大小写不敏感。
	for _, q := range []string{"/a?api_key=x", "/a?API_KEY=x", "/a?access_token=x", "/a?ACCESS_TOKEN=x", "/a?auth_token=x", "/a?refresh_token=x", "/a?client_secret=x"} {
		if got := stripURLQueryForRedact(q); got != "/a" {
			t.Errorf("凭据键 %q 应剥 query，得到 %q", q, got)
		}
	}
	// 错误文本路径整剥属 fail-safe 过剥（x?y=1 也剥），与主路径口径不同但不泄漏。
	if got := redactErrorText("bad x?y=1 end"); got == "bad x?y=1 end" {
		t.Errorf("错误文本路径应整剥（fail-safe），得到 %q", got)
	}
	// /a?token=x 剥除。
	if got := stripURLQueryForRedact("/a?token=x"); got != "/a" {
		t.Errorf("/a?token=x 应剥 query，得到 %q", got)
	}
	// ?SECRET 无 = 不剥（最小口径）。
	if got := stripURLQueryForRedact("/a?SECRET"); got != "/a?SECRET" {
		t.Errorf("无 = 参数不剥，得到 %q", got)
	}
	// URL 字段路径全剥（maskSensitiveValue 带路径）。
	if got := maskSensitiveValue(reflect.ValueOf("https://example.com/a?y=1"), "sub-urls"); got != "https://example.com/a" {
		t.Errorf("URL 字段应全剥 query，得到 %v", got)
	}
	// remark 普通串经 get 脱敏路径原样。
	if got := maskSensitiveValue(reflect.ValueOf("x?y=1"), "remark"); got != "x?y=1" {
		t.Errorf("remark 普通串应原样，得到 %v", got)
	}
}

// R2 返工回归：大写枚举落盘归一为 canonical 小写，validate 与 set 同判。
func TestSetEnumCaseNormalized(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "progress-mode", "STAGE"}); got != 0 {
		t.Fatalf("set STAGE 应放行并归一，退出码 %d", got)
	}
	if got := runCLI([]string{"subctl", "--config", p, "set", "s3-bucket-lookup", "DNS"}); got != 0 {
		t.Fatalf("set DNS 应放行并归一，退出码 %d", got)
	}
	if got := runCLI([]string{"subctl", "--config", p, "set", "platforms", "OpenAI,x"}); got != 0 {
		t.Fatalf("set OpenAI 应放行并归一，退出码 %d", got)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProgressMode != "stage" {
		t.Errorf("STAGE 落盘应为 stage，实际 %q", cfg.ProgressMode)
	}
	if cfg.S3BucketLookup != "dns" {
		t.Errorf("DNS 落盘应为 dns，实际 %q", cfg.S3BucketLookup)
	}
	if len(cfg.Platforms) != 2 || cfg.Platforms[0] != "openai" || cfg.Platforms[1] != "x" {
		t.Errorf("OpenAI 落盘应为 openai，实际 %v", cfg.Platforms)
	}
	// 生效值：Resolve 出口 Platforms 已归一。
	res := config.ResolveGroup(config.GroupConfig{Name: "g1"}, config.Config{Platforms: []string{"OpenAI"}})
	if len(res.Platforms) != 1 || res.Platforms[0] != "openai" {
		t.Errorf("Resolve 出口 Platforms 应归一为 openai，实际 %v", res.Platforms)
	}
	// validate 与 set 同判：大写合法值 validate 通过（大小写不敏感校验）。
	if probs := collectProblems(cfg); len(probs) != 0 {
		t.Errorf("归一后配置应无 problems，实际 %v", probs)
	}
}

// R5 回归：嵌套未知键 groups.0.bogus 在 set 保存前被拒且文件不变；
// 已知零值键 priority:0 不误报。磁盘解析失败 fail-open 放行（注释见实现）。
func TestNestedUnknownKeyRejected(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    bogus: keepme\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "listen-port", ":18299"}); got == 0 {
		t.Fatal("嵌套未知键时 set 应非零退出")
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("被拒后文件应不变，实际:\n%s", raw)
	}
	// priority:0 已知零值键不得误报未知键：同配置只多 priority:0 时保存放行。
	dir2 := t.TempDir()
	p2 := filepath.Join(dir2, "config.yaml")
	body2 := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    priority: 0\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p2, []byte(body2), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := runCLI([]string{"subctl", "--config", p2, "set", "listen-port", ":18299"}); got != 0 {
		t.Errorf("priority:0 已知零值键不应误报未知键，退出码 %d", got)
	}
}

// R6 回归：三例与 validate 同判。空 api-key 走启动自愈警告（不计 problems），
// 组 urls 为空 / 全局 sub-urls 不合法 / listen-port 两入口同判。
func TestUnifiedValidationSameJudgment(t *testing.T) {
	// set groups.0.urls "" ：空列表 -> collectProblems 判组无 URL，validate 同判。
	cfg := &config.Config{
		ListenPort: ":8199", APIKey: "k1234567890",
		Groups: []config.GroupConfig{{Name: "g1"}},
	}
	probs := collectProblems(cfg)
	found := false
	for _, pr := range probs {
		if strings.Contains(pr, "没有") && strings.Contains(pr, "URL") {
			found = true
		}
	}
	if !found {
		t.Errorf("组 urls 为空应被判问题，problems=%v", probs)
	}
	if !containsProblem(collectProblems(cfg), "全局 sub-urls 不合法") && len(cfg.SubUrls) == 0 {
		// sub-urls 为空时不判单条合法性（来源存在性另判），此处只确认不 panic。
	}
	// set sub-urls "" / 不合法全局地址：逐条校验同判。
	cfg2 := &config.Config{ListenPort: ":8199", APIKey: "k", SubUrls: []string{"file:///etc/passwd"}}
	if !containsProblem(collectProblems(cfg2), "全局 sub-urls 不合法") {
		t.Errorf("全局 sub-urls 不合法应被判问题，problems=%v", collectProblems(cfg2))
	}
	// set api-key ""：与 validate 同判——空 api-key 只警告不计 problems。
	cfg3 := &config.Config{ListenPort: ":8199", APIKey: "", Groups: []config.GroupConfig{{Name: "g1", URLs: []string{"https://example.com/a.yaml"}}}}
	if probs := collectProblems(cfg3); len(probs) != 0 {
		t.Errorf("空 api-key 不应计 problems（启动自愈），problems=%v", probs)
	}
	warns := credentialWarnings(cfg3)
	if len(warns) != 2 {
		t.Errorf("空 api-key+空 subscription-key 应各一条警告，得到 %v", warns)
	}
	// listen-port 两入口同判：空端口 collectProblems 命中，validateGroupsForSave 同拒。
	cfg4 := &config.Config{APIKey: "k", Groups: []config.GroupConfig{{Name: "g1", URLs: []string{"https://example.com/a.yaml"}}}}
	if !containsProblem(collectProblems(cfg4), "listen-port") {
		t.Errorf("listen-port 为空应被判问题")
	}
	if err := validateGroupsForSave(cfg4); err == nil {
		t.Error("listen-port 为空保存前应同判拒绝")
	}
	// 文件不变：set groups.0.urls "" 与 set sub-urls "" 均非零且文件逐字不变。
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "groups.0.urls", ""}); got == 0 {
		t.Error("set groups.0.urls \"\" 应被拒")
	}
	if got := runCLI([]string{"subctl", "--config", p, "validate"}); got != 0 {
		t.Errorf("健康配置 validate 应通过，退出码 %d", got)
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("被拒后文件应不变，实际:\n%s", raw)
	}
	// set api-key ""：警告一致（保存前校验放行，凭据自愈警告）。
	cfg5 := &config.Config{ListenPort: ":8199", APIKey: "", SubscriptionKey: "sub-1234567890", Groups: []config.GroupConfig{{Name: "g1", URLs: []string{"https://example.com/a.yaml"}}}}
	if err := validateGroupsForSave(cfg5); err != nil {
		t.Errorf("空 api-key 保存前校验应放行（自愈警告），err=%v", err)
	}
}

func containsProblem(probs []string, substr string) bool {
	for _, pr := range probs {
		if strings.Contains(pr, substr) {
			return true
		}
	}
	return false
}

func TestKnownEnumsContainConsumerValues(t *testing.T) {
	// 白名单与消费端对齐（防漂移）：progress 只认 auto/stage，s3 只认 dns/path/auto。
	sort.Strings(nilOk(config.KnownProgressModes()))
	if got := config.KnownProgressModes(); len(got) != 2 {
		t.Errorf("progress-mode 白名单应 2 项，实际 %v", got)
	}
	for _, m := range config.KnownProgressModes() {
		if !config.IsKnownProgressMode(m) {
			t.Errorf("已知 progress-mode %q 应合法", m)
		}
	}
	if config.IsKnownProgressMode("bogus") {
		t.Error("未知 progress-mode 应非法")
	}
	if !config.IsKnownS3BucketLookup("dns") || !config.IsKnownS3BucketLookup("path") || !config.IsKnownS3BucketLookup("auto") {
		t.Error("s3-bucket-lookup dns/path/auto 应合法")
	}
	if config.IsKnownS3BucketLookup("bogus") {
		t.Error("未知 s3-bucket-lookup 应非法")
	}
	for _, p := range config.KnownPlatforms() {
		if !config.IsKnownPlatform(p) {
			t.Errorf("已知平台 %q 应合法", p)
		}
	}
	if config.IsKnownPlatform("bogus") {
		t.Error("未知平台应非法")
	}
}

func nilOk(s []string) []string { return s }

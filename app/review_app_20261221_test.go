package app

// 2026-12-21 审查回归：每条对应一处修复，断言都先能红再转绿。
//  1. redact-list：列表中间/顶格注释截断扫描、列表项与键同缩进漏脱敏；
//  2. app-auth-share-m3：User-Agent 无长度上限；
//  3. cmd-assets-m8 同根因：迁移落盘把 nil filter-protocols 压成显式 []；
//  4. app-web-m2：预检接口无来源条数上限。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Wenaixi/submatrix/config"
	yaml "github.com/goccy/go-yaml"
)

// TestRedactListSecretsSurvivesCommentsAndZeroIndent 列表里的注释行不能终止
// 扫描，列表项与键同缩进（顶格 `- item`）也必须被识别。
// 修复前：注释处 break、`<= baseIndent` 立即 break，两个凭据都明文下发，
// 还原时条目数错配还会让保存 400。
func TestRedactListSecretsSurvivesCommentsAndZeroIndent(t *testing.T) {
	onDisk := strings.Join([]string{
		"recipient-url:",
		"# 渠道列表（顶格注释）",
		"- 'ntfy://secret-topic-a'",
		"  # 第二条前的注释",
		"- 'tgram://bot-secret-b/-100'",
		"other-key: keep-me",
		"",
	}, "\n")

	redacted := redactConfigSecrets(onDisk)
	for _, secret := range []string{"secret-topic-a", "bot-secret-b"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("列表凭据 %q 未被脱敏（注释/缩进截断了扫描）。输出:\n%s", secret, redacted)
		}
	}
	if !strings.Contains(redacted, "other-key: keep-me") {
		t.Fatalf("非敏感键被误改:\n%s", redacted)
	}

	// 脱敏→原样提交→还原必须是恒等变换；条目数错配时这里会返回错误。
	restored := mustRestore(t, redacted, onDisk)
	if restored != onDisk {
		t.Fatalf("脱敏→还原不是恒等变换。\n原文:\n%s\n往返:\n%s", onDisk, restored)
	}
}

// TestRecordHitTruncatesUserAgent 超长 UA 必须被截断且不切断 UTF-8。
// 修复前：UA 原样进 IPHistory，单条可近 1MB，500 条即数百 MB。
func TestRecordHitTruncatesUserAgent(t *testing.T) {
	s := newMemStore(t)
	huge := strings.Repeat("中", 200) // 600 字节，截断点落在多字节字符中间
	s.RecordHit("share-1", "203.0.113.9", "all.yaml", huge)

	st, ok := s.GetStats("share-1")
	if !ok || len(st.IPHistory) != 1 {
		t.Fatalf("应记录 1 条 IP 历史，得到 %+v", st)
	}
	got := st.IPHistory[0].UA
	if len(got) > maxUALength {
		t.Fatalf("UA 未截断：%d 字节（上限 %d）", len(got), maxUALength)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("截断切断了 UTF-8 字符：%q", got)
	}
	if got == "" {
		t.Fatal("截断后不应为空")
	}
}

// TestMarshalGroupsBlockPreservesFilterProtocolsTristate 迁移侧落盘必须保住
// filter-protocols 三态：nil 省略键（重载后继承默认 [http]）、显式空仍为空
// （表示不过滤）、非空原样。
// 修复前：nil 被写成 []，重载后默认 http 过滤被静默关闭。
func TestMarshalGroupsBlockPreservesFilterProtocolsTristate(t *testing.T) {
	groups := []config.GroupConfig{
		{Name: "inherit"},
		{Name: "explicit-empty", FilterProtocols: []string{}},
		{Name: "explicit-set", FilterProtocols: []string{"http"}},
	}
	block, err := marshalGroupsBlock(groups)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var parsed struct {
		Groups []config.GroupConfig `yaml:"groups"`
	}
	if err := yaml.Unmarshal([]byte(block), &parsed); err != nil {
		t.Fatalf("重载失败: %v\n%s", err, block)
	}
	if len(parsed.Groups) != 3 {
		t.Fatalf("应重载 3 组，得到 %d:\n%s", len(parsed.Groups), block)
	}

	if parsed.Groups[0].FilterProtocols != nil {
		t.Fatalf("未配置组重载后应仍为 nil，得到 %#v", parsed.Groups[0].FilterProtocols)
	}
	if r := config.ResolveGroup(parsed.Groups[0], config.Config{}); !r.MatchesProtocol("http") {
		t.Fatal("未配置组应继承默认 [http] 过滤")
	}
	if parsed.Groups[1].FilterProtocols == nil || len(parsed.Groups[1].FilterProtocols) != 0 {
		t.Fatalf("显式空列表必须是「非 nil 的空」，得到 %#v", parsed.Groups[1].FilterProtocols)
	}
	if r := config.ResolveGroup(parsed.Groups[1], config.Config{}); r.MatchesProtocol("http") {
		t.Fatal("显式空列表应表示不过滤，不能回退默认 [http]")
	}
	if got := parsed.Groups[2].FilterProtocols; len(got) != 1 || got[0] != "http" {
		t.Fatalf("显式值被改动: %#v", got)
	}
}

// TestPreviewRejectsTooManySources 预检来源条数必须封顶，超限在任何拉取之前 400。
// 用回环 mock 地址：修复前会先走逐条 URL 校验并报「订阅 URL」，据此区分红绿。
func TestPreviewRejectsTooManySources(t *testing.T) {
	oldCfg := config.GlobalConfig
	config.GlobalConfig = &config.Config{}
	t.Cleanup(func() { config.GlobalConfig = oldCfg })

	srv := okSubServer(t)
	defer srv.Close()

	mkURLs := func(n int) []string {
		urls := make([]string, n)
		for i := range urls {
			urls[i] = srv.URL + "/sub.yaml"
		}
		return urls
	}
	post := func(urls []string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{"group": map[string]any{"name": "many", "urls": urls}})
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		previewTestRouter(&App{}).ServeHTTP(w, req)
		return w
	}

	w := post(mkURLs(maxPreviewSources + 1))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("超限应 400，得到 %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "来源条数过多") {
		t.Fatalf("应命中条数上限（而不是先报 URL 非法）: %s", w.Body.String())
	}

	// 边界：恰好上限时不触发条数错误（这些回环地址随后被 URL 校验拒绝）。
	w = post(mkURLs(maxPreviewSources))
	if strings.Contains(w.Body.String(), "来源条数过多") {
		t.Fatalf("恰好 %d 条不应触发上限: %s", maxPreviewSources, w.Body.String())
	}
}

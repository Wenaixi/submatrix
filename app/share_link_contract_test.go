package app

// 本文件锁定「分享链接」与「订阅直链」必须是两个东西这条契约。
//
// 背景：2026-12-06 用户报客户端报 `yaml: line 6: mapping values are not allowed
// in this context`。根因不是产物，而是 WebUI 只给出 /share/<id> 这个**网页入口**，
// 用户照字面填进客户端后拿到一份 HTML，第 6 行 `<meta ... content="width=..., ...">`
// 有多个冒号，一进 YAML 解析器就炸。
//
// 变异验证：把 buildShareSubscriptionLink 改回 buildShareLink 的形态
// （不拼 all.yaml、不带 ?code=），本测试必须变红。

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

func TestBuildShareSubscriptionLinkIsDirectFileURL(t *testing.T) {
	orig := config.Current().PublicURL
	defer func() { config.Mutate(func(c *config.Config) { c.PublicURL = orig }) }()
	config.Mutate(func(c *config.Config) { c.PublicURL = "https://sub.example.com/" })

	sh := &Share{ID: "abc123", GroupName: "g1"}
	got := buildShareSubscriptionLink(sh, "https://sub.example.com")

	// 必须指向具体文件，且把分享码带上——否则拿到的是网页入口或 403
	// 【2026-12-13】默认文件由 all.yaml 改为 mihomo.yaml：
	// 前者只有节点、没有分流规则，后者是规则+节点的完整配置。
	// 产物已不再内嵌 token（骨架无 proxy-providers + 落盘剥离），可安全分享。
	if !strings.Contains(got, "/mihomo.yaml") {
		t.Fatalf("订阅直链必须指向具体文件，实际 %q", got)
	}
	if !strings.HasSuffix(got, "?code=abc123") {
		t.Fatalf("订阅直链必须内嵌分享码，实际 %q", got)
	}
	// 公网地址末尾斜杠必须被收敛，不能出现 //share
	if strings.Contains(got, ".com//") {
		t.Fatalf("公网地址末尾斜杠未收敛，实际 %q", got)
	}
	want := "https://sub.example.com/share/abc123/mihomo.yaml?code=abc123"
	if got != want {
		t.Fatalf("订阅直链形态不符\n期望 %q\n实际 %q", want, got)
	}
}

func TestBuildShareLinkStaysPageEntry(t *testing.T) {
	orig := config.Current().PublicURL
	defer func() { config.Mutate(func(c *config.Config) { c.PublicURL = orig }) }()
	config.Mutate(func(c *config.Config) { c.PublicURL = "https://sub.example.com" })

	sh := &Share{ID: "abc123"}
	got := buildShareLink(sh, "https://sub.example.com")

	// 网页入口保持原样：不带文件名、不带 code。两件事不能混。
	if strings.Contains(got, "all.yaml") || strings.Contains(got, "code=") {
		t.Fatalf("网页入口不应指向文件或内嵌码，实际 %q", got)
	}
	if got != "https://sub.example.com/share/abc123" {
		t.Fatalf("网页入口形态不符，实际 %q", got)
	}
}

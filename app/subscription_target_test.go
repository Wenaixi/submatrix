package app

// 本文件锁定「通用订阅链接」的 UA 分发契约（2026-12-13）。
//
// 为什么必须测 UA 匹配顺序：分发规则是有序的，错一位就会把 A 客户端的
// 配置发给 B 客户端。后果不是报错，而是「导入成功但用不了」—— 用户
// 只会觉得订阅坏了，完全看不出是格式发错了。这是最难自查的一类故障。

import (
	"strings"
	"testing"
)

// 真实客户端 UA 样本（取自各客户端的实际请求头形态）。
var realUserAgents = []struct {
	name string
	ua   string
	want string // 期望命中的 target 文件
}{
	{"Clash Verge Rev", "Clash-Verge-Rev/2.0.0 (Windows 11) ClashMeta", "mihomo.yaml"},
	{"Clash for Windows", "clash-verge/v1.6.0", "mihomo.yaml"},
	{"FlClash", "FlClash/0.8.70 (Windows 10) Clash", "mihomo.yaml"},
	{"ClashX Meta", "ClashX Meta/1.4.0", "mihomo.yaml"},
	{"Mihomo 原生", "Mihomo/1.19.35", "mihomo.yaml"},
	{"Stash", "Stash/2.5.0 (iOS)", "stash.yaml"},
	{"Surge iOS", "Surge/5.20.0 (iPhone)", "surge.conf"},
	{"Surge Mac", "SurgeMac/5.20.0", "surge.conf"},
	{"Quantumult X", "Quantumult%20X/1.5.0 (iPhone)", "qx.conf"},
	{"Loon", "Loon/3.2.0 (iPhone)", "loon.conf"},
	{"Egern", "Egern/1.0.0", "egern.yaml"},
	{"sing-box", "sing-box/1.11.0", "singbox.json"},
	{"Hiddify", "Hiddify/2.0.0 SFA/1.0", "singbox.json"},
	{"Shadowrocket", "Shadowrocket/1.0.0 (iPhone)", "base64"},
	{"v2rayN", "v2rayN/6.0", "base64"},
	{"v2rayNG", "v2rayNG/1.8.0", "base64"},
	{"未知客户端", "curl/8.0", "mihomo.yaml"},
	{"空 UA", "", "mihomo.yaml"},
}

func TestResolveSubscriptionTargetByUA(t *testing.T) {
	for _, c := range realUserAgents {
		t.Run(c.name, func(t *testing.T) {
			_, target := resolveSubscriptionTarget("", c.ua)

			got := target.file
			if strings.HasSuffix(c.want, "base64") {
				// Base64 没有落盘文件，用 mediaType + 空 file 识别
				if target.file != "" {
					t.Fatalf("%s 应走 Base64 运行时生成，实际命中文件 %q", c.name, target.file)
				}
				return
			}
			if got != c.want {
				t.Fatalf("%s 的 UA %q 应分发 %q，实际 %q", c.name, c.ua, c.want, got)
			}
		})
	}
}

// TestShadowrocketIsNotMihomo 是上面那张表里最容易出错的一条，单独立一条：
// Shadowrocket 只接受 Base64 节点列表，若被归进 clash 系，用户导入后
// 会看到「配置格式无效」。
func TestShadowrocketIsNotMihomo(t *testing.T) {
	_, target := resolveSubscriptionTarget("", "Shadowrocket/1.0.0 (iPhone; iOS 17.0) CFNetwork")
	if target.file != "" {
		t.Fatalf("Shadowrocket 不得命中任何落盘文件，实际 %q", target.file)
	}
}

// TestExplicitTargetOverridesUA 锁定显式参数的优先级。
//
// 显式 target 是「UA 识别失败」的退路，也是旧链接迁移的入口，
// 它必须压过 UA 判断，否则用户填了 target=surge 却拿到 clash 配置。
func TestExplicitTargetOverridesUA(t *testing.T) {
	cases := []struct{ target, ua, wantFile string }{
		{"surge", "sing-box/1.11.0", "surge.conf"},
		{"qx", "Clash-Verge/2.0", "qx.conf"},
		{"sing-box", "Shadowrocket/1.0", "singbox.json"},
		{"clash", "Loon/3.2", "mihomo.yaml"},
		{"mihomo", "curl/8", "mihomo.yaml"},
		{"stash", "curl/8", "stash.yaml"},
	}
	for _, c := range cases {
		t.Run(c.target, func(t *testing.T) {
			_, target := resolveSubscriptionTarget(c.target, c.ua)
			if target.file != c.wantFile {
				t.Fatalf("target=%s 应分发 %q，实际 %q", c.target, c.wantFile, target.file)
			}
		})
	}
}

// TestExplicitTargetAcceptsSubStoreAliases 保证从 Sub-Store 迁移过来的
// 旧链接（?target=clash.meta、?target=QuantumultX 等）仍可用。
func TestExplicitTargetAcceptsSubStoreAliases(t *testing.T) {
	aliases := map[string]string{
		"clash":         "mihomo.yaml",
		"clashmeta":     "mihomo.yaml",
		"quantumultx":   "qx.conf",
		"singbox":       "singbox.json",
		"all":           "all.yaml",
		"all-raw":       "all-raw.yaml",
	}
	for target, wantFile := range aliases {
		t.Run(target, func(t *testing.T) {
			_, tg := resolveSubscriptionTarget(target, "curl/8")
			if tg.file != wantFile {
				t.Fatalf("target=%s 应分发 %q，实际 %q", target, wantFile, tg.file)
			}
		})
	}
}

// TestUnknownTargetFallsBackToUA 锁定「手抖写错 target 不该让链接失效」。
func TestUnknownTargetFallsBackToUA(t *testing.T) {
	_, target := resolveSubscriptionTarget("totally-bogus", "Surge/5.20.0")
	if target.file != "surge.conf" {
		t.Fatalf("未知 target 应落回 UA 判断(surge.conf)，实际 %q", target.file)
	}
}

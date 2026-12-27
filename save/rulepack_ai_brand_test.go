package save

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/assets"
	"github.com/goccy/go-yaml"
)

// parsePack 把规则包解析成 map，供下面几条断言共用。
// 解析失败直接 Fatal：规则包本身坏掉时，后续断言没有意义。
func parsePack(t *testing.T, preset string) map[string]any {
	t.Helper()
	pack, ok := assets.EmbeddedRulePack(preset)
	if !ok {
		t.Fatalf("预设 %s 无内置规则包", preset)
	}
	var m map[string]any
	if err := yaml.Unmarshal(pack, &m); err != nil {
		t.Fatalf("解析 %s 规则包失败: %v", preset, err)
	}
	return m
}

// ruleStrings 取出 rules 段的每条规则文本。
// goccy 解出来的可能是 []any 或 []string，两种形态都吃。
func ruleStrings(t *testing.T, m map[string]any) []string {
	t.Helper()
	raw, ok := m["rules"]
	if !ok {
		t.Fatalf("规则包缺 rules 段")
	}
	switch v := raw.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, e := range v {
			out = append(out, strings.TrimSpace(toStr(e)))
		}
		return out
	case []string:
		return v
	default:
		t.Fatalf("rules 段类型意外: %T", raw)
		return nil
	}
}

func toStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// indexOfRule 返回第一条包含 substr 的规则下标，找不到返回 -1。
func indexOfRule(rules []string, substr string) int {
	for i, r := range rules {
		if strings.Contains(r, substr) {
			return i
		}
	}
	return -1
}

// TestMRSAISpecialRulesPrecedeDirect 锁定本次修复的核心不变式：
// AI 专项（ai-providers / google-gemini）必须排在通用 google 与直连 cn 之前。
//
// 为什么这条是根因：acl4ssr 把 GoogleCN 直连排在 AI 之前，
// www.gstatic.com / fonts.gstatic.com / update.googleapis.com 被提前直连，
// 于是 AI Studio 页面框架出来了、静态资源全挂。
// 顺序一旦被改回去，这条测试必须先红。
func TestMRSAISpecialRulesPrecedeDirect(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "mrs"))

	aiProviders := indexOfRule(rules, "RULE-SET,ai-providers")
	googleGemini := indexOfRule(rules, "RULE-SET,google-gemini")
	generalGoogle := indexOfRule(rules, "RULE-SET,google,")
	direct := indexOfRule(rules, "RULE-SET,cn,DIRECT")

	if aiProviders < 0 {
		t.Fatal("mrs 规则包缺少 ai-providers 规则")
	}
	if googleGemini < 0 {
		t.Fatal("mrs 规则包缺少 google-gemini 规则")
	}
	if generalGoogle < 0 {
		t.Fatal("mrs 规则包缺少通用 google 规则")
	}
	if direct < 0 {
		t.Fatal("mrs 规则包缺少 RULE-SET,cn,DIRECT")
	}

	if aiProviders >= generalGoogle {
		t.Errorf("ai-providers 必须排在通用 google 之前：ai=%d google=%d", aiProviders, generalGoogle)
	}
	if googleGemini >= generalGoogle {
		t.Errorf("google-gemini 必须排在通用 google 之前：gemini=%d google=%d", googleGemini, generalGoogle)
	}
	if aiProviders >= direct || googleGemini >= direct {
		t.Errorf("AI 专项必须排在直连之前：ai=%d gemini=%d direct=%d", aiProviders, googleGemini, direct)
	}
}

// TestMRSNoDuplicateProviderURL 锁定重复 provider 缺陷：
// ads 与 privacy 曾经同指 category-ads-all.mrs，等于同一份数据下载两次、
// 匹配两次。privacy 已删除，这里断言该 URL 在整包里只出现一次。
func TestMRSNoDuplicateProviderURL(t *testing.T) {
	pack, ok := assets.EmbeddedRulePack("mrs")
	if !ok {
		t.Fatal("mrs 预设无内置规则包")
	}
	const adsURL = "geosite/category-ads-all.mrs"
	if got := strings.Count(string(pack), adsURL); got != 1 {
		t.Errorf("category-ads-all.mrs 应只出现 1 次（ads 独占），实际 %d 次", got)
	}
	if strings.Contains(string(pack), "privacy:") {
		t.Error("privacy provider 应已删除，不应再出现")
	}
}

// TestRulePacksBrandGroupsIndependent 锁定品牌独立：
// 三个自组装包都必须把 GitHub 与 Steam 指向独立品牌组，
// 而不是混进「代码托管」「游戏」「微软」「节点选择」。
func TestRulePacksBrandGroupsIndependent(t *testing.T) {
	for _, preset := range []string{"mrs", "sukka", "minimal"} {
		t.Run(preset, func(t *testing.T) {
			rules := ruleStrings(t, parsePack(t, preset))

			hasGithub := indexOfRule(rules, "GitHub") >= 0
			hasSteam := indexOfRule(rules, "Steam") >= 0

			if !hasGithub {
				t.Error("缺少指向 GitHub 组的规则")
			}
			if !hasSteam {
				t.Error("缺少指向 Steam 组的规则")
			}
			// 反向断言：不得再指向旧的中文合并组
			for _, old := range []string{"代码托管", "🐙"} {
				if indexOfRule(rules, old) >= 0 {
					t.Errorf("仍存在指向旧组 %q 的规则", old)
				}
			}
		})
	}
}

// TestSkeletonHasBrandGroups 锁定骨架里真的有这两个接收目标，
// 否则规则指向的组不存在，渲染期 validateRenderedTemplateMap 会拦下。
func TestSkeletonHasBrandGroups(t *testing.T) {
	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}
	groups := groupNames(base["proxy-groups"])
	if !groups["GitHub"] {
		t.Error("骨架缺少 GitHub 策略组")
	}
	if !groups["Steam"] {
		t.Error("骨架缺少 Steam 策略组")
	}
	if groups["代码托管"] {
		t.Error("骨架不应再有「代码托管」组（已改名 GitHub）")
	}
}

// TestMRSDisneyUsesGeositeNotProvider 锁定 2026-12-27 的决定：
// 迪士尼不再占独立 provider，改走 GEOSITE，归到 🎬 流媒体。
//
// 依据：骨架开了 geo-auto-update，geosite.dat 本来就要下载，
// 用 GEOSITE 的边际成本为零；独立 provider 要多下一次 disney.mrs、
// 多占一条 provider 定义。这条断言把决定固化，改回去必须先红。
func TestMRSDisneyUsesGeositeNotProvider(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "mrs"))

	geositeDisney := indexOfRule(rules, "GEOSITE,disney,🎬 流媒体")
	if geositeDisney < 0 {
		t.Fatal("mrs 规则包缺少 GEOSITE,disney,🎬 流媒体")
	}

	pack, ok := assets.EmbeddedRulePack("mrs")
	if !ok {
		t.Fatal("mrs 预设无内置规则包")
	}
	if strings.Contains(string(pack), "geosite/disney.mrs") {
		t.Error("迪士尼不应再有独立 provider（disney.mrs 已被决定删除）")
	}
	if indexOfRule(rules, "RULE-SET,disney") >= 0 {
		t.Error("迪士尼不应再走 RULE-SET，应改为 GEOSITE")
	}

	// 位置校验：迪士尼必须在直连之前，否则会被 cn 提前收走。
	if direct := indexOfRule(rules, "RULE-SET,cn,DIRECT"); direct >= 0 && geositeDisney >= direct {
		t.Errorf("GEOSITE,disney 必须排在直连之前：disney=%d cn=%d", geositeDisney, direct)
	}
}

// TestSukkaCarriesGoogleGeminiForAntigravity 锁定 2026-12-27 实测发现：
// sukkA_ai 只含 DOMAIN,antigravity.google，缺 +.antigravity.google.com、
// antigravity.googleapis.com、antigravity-pa.googleapis.com。
// Google 把它列为两个不同端点，缺后者会让反重力部分请求落到 MATCH。
// 因此 sukka 包必须额外引 google-gemini，且排在 sukkA_ai 之前。
func TestSukkaCarriesGoogleGeminiForAntigravity(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "sukka"))

	gemini := indexOfRule(rules, "RULE-SET,google-gemini")
	sukkaAI := indexOfRule(rules, "RULE-SET,sukkA_ai")

	if gemini < 0 {
		t.Fatal("sukka 规则包缺少 google-gemini（反重力端点靠它补齐）")
	}
	if sukkaAI < 0 {
		t.Fatal("sukka 规则包缺少 sukkA_ai")
	}
	if gemini >= sukkaAI {
		t.Errorf("google-gemini 必须排在 sukkA_ai 之前：gemini=%d sukkA_ai=%d", gemini, sukkaAI)
	}
}

// TestRulePackCategoryCoverage 锁定三套自组装包的类目覆盖矩阵。
//
// 为什么需要这张表：三套包对同一类目用不同表达——mrs 与 minimal 用
// RULE-SET/GEOSITE 直名，sukka 走自家命名（sukkA_ai 覆盖 AI 与通用 google）。
// 直接比 provider 名会误判，所以按「语义类目 → 该包可接受的任一表达」校验。
//
// 2026-12-27 实测补过一次：minimal 曾缺 ads/apple/microsoft/bilibili/spotify/tiktok，
// 这些流量全落 MATCH。这条断言防的就是同类回退。
func TestRulePackCategoryCoverage(t *testing.T) {
	type category struct {
		name     string
		patterns map[string][]string
	}

	cats := []category{
		{"GitHub 独立", map[string][]string{
			"mrs":     {"RULE-SET,github,"},
			"sukka":   {"RULE-SET,github,"},
			"minimal": {"GEOSITE,github,"},
		}},
		{"Steam 独立", map[string][]string{
			"mrs":     {"RULE-SET,steam,"},
			"sukka":   {"RULE-SET,steam,"},
			"minimal": {"GEOSITE,steam,"},
		}},
		{"Google AI（含反重力）", map[string][]string{
			"mrs":     {"RULE-SET,google-gemini,"},
			"sukka":   {"RULE-SET,google-gemini,"},
			"minimal": {"GEOSITE,google-gemini,"},
		}},
		{"OpenAI", map[string][]string{
			"mrs": {"RULE-SET,openai,"},
			// sukkA_ai 本身含 openai 域名，故算覆盖。
			"sukka":   {"RULE-SET,sukkA_ai,"},
			"minimal": {"GEOSITE,openai,"},
		}},
		{"通用 google", map[string][]string{
			"mrs": {"RULE-SET,google,"},
			// sukka 由 sukkA_ai 与 sukkA_apple_services 分担，不单列 google。
			"sukka":   {"RULE-SET,sukkA_ai,", "RULE-SET,sukkA_apple_services,"},
			"minimal": {"GEOSITE,google,"},
		}},
		{"中国直连", map[string][]string{
			"mrs":     {"RULE-SET,cn,DIRECT"},
			"sukka":   {"RULE-SET,sukkA_domestic,", "RULE-SET,sukkA_china_ip,"},
			"minimal": {"GEOSITE,cn,DIRECT", "DOMAIN-SUFFIX,local,DIRECT"},
		}},
		{"局域网直连", map[string][]string{
			"mrs":     {"RULE-SET,private_ip,DIRECT"},
			"sukka":   {"RULE-SET,sukkA_lan,"},
			"minimal": {"DOMAIN-SUFFIX,lan,DIRECT", "GEOSITE,private,DIRECT"},
		}},
		{"广告拦截", map[string][]string{
			"mrs":     {"RULE-SET,ads,"},
			"sukka":   {"RULE-SET,sukkA_reject,"},
			"minimal": {"GEOSITE,category-ads-all,"},
		}},
		{"兜底 MATCH", map[string][]string{
			"mrs":     {"MATCH,"},
			"sukka":   {"MATCH,"},
			"minimal": {"MATCH,"},
		}},
	}

	for _, preset := range []string{"mrs", "sukka", "minimal"} {
		rules := ruleStrings(t, parsePack(t, preset))
		t.Run(preset, func(t *testing.T) {
			for _, c := range cats {
				accepts := c.patterns[preset]
				if len(accepts) == 0 {
					continue
				}
				covered := false
				for _, prefix := range accepts {
					if indexOfRule(rules, prefix) >= 0 {
						covered = true
						break
					}
				}
				if !covered {
					t.Errorf("缺少类目 %q（可接受任一：%s）", c.name, strings.Join(accepts, " | "))
				}
			}
		})
	}
}

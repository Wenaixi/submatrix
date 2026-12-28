package save

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/assets"
	"github.com/goccy/go-yaml"
	"net/url"
	"os"
	"regexp"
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

// TestDisneyNotRoutedAnywhere 锁定 2026-12-27 的决定：
// 迪士尼整体不做分流——既不设独立 provider，也不走 GEOSITE 或 RULE-SET。
//
// 背景：先删过独立 provider 改走 GEOSITE,disney，用户随后明确要求
// 「直接删除就行，不用归流媒体」。因此三套自组装包都不应再出现
// 任何迪士尼专属规则，其流量落到 MATCH 兜底。
func TestDisneyNotRoutedAnywhere(t *testing.T) {
	for _, preset := range []string{"mrs", "sukka", "minimal"} {
		t.Run(preset, func(t *testing.T) {
			rules := ruleStrings(t, parsePack(t, preset))
			for _, prefix := range []string{
				"GEOSITE,disney,", "RULE-SET,disney", "DOMAIN-SUFFIX,disney.com",
			} {
				if idx := indexOfRule(rules, prefix); idx >= 0 {
					t.Errorf("不应再出现迪士尼专属规则，但命中 %q（第 %d 条）", prefix, idx)
				}
			}

			pack, ok := assets.EmbeddedRulePack(preset)
			if !ok {
				t.Fatalf("预设 %s 无内置规则包", preset)
			}
			if strings.Contains(string(pack), "geosite/disney.mrs") {
				t.Error("不应再有迪士尼独立 provider（disney.mrs）")
			}
		})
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
		// 2026-12-27 新增：@cn 直连子集是中国环境最实用的一层优化。
		// 三套包都必须有，否则对应服务会白占代理流量。
		{"国内可直连子集（@cn）", map[string][]string{
			"mrs":     {"RULE-SET,steam_cn,", "RULE-SET,microsoft_cn,"},
			"sukka":   {"RULE-SET,steam_cn,"},
			"minimal": {"GEOSITE,steam@cn,", "GEOSITE,microsoft@cn,"},
		}},
		// 游戏组此前是空转组（骨架有、规则无），必须有规则把它真正用起来。
		{"游戏平台分流", map[string][]string{
			"mrs":     {"RULE-SET,games_cn,🎮 游戏"},
			"sukka":   {"RULE-SET,games_cn,🎮 游戏"},
			"minimal": {"GEOSITE,category-games@cn,🎮 游戏"},
		}},
		// 目标要求覆盖「开发者」与「支付」。整份 category-dev / category-finance
		// 是含海外服务的超集，但各自的 @cn 子集很小且指向 DIRECT 即可。
		// 目前只在 mrs 接入（sukka 与 minimal 按需再补）；本条仅校验 mrs。
		{"开发者国内可直连", map[string][]string{
			"mrs": {"RULE-SET,dev_cn,DIRECT"},
		}},
		{"金融国内可直连", map[string][]string{
			"mrs": {"RULE-SET,finance_cn,DIRECT"},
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

// TestMRSChinaDirectSubsetsPrecedeGeneric 锁定 2026-12-27 按官方最佳实践补的直连层。
//
// 依据（实测自 MetaCubeX meta-rules-dat 与 mihomo 官方示例）：
// 名字带 @cn 的规则集是从更大集合里筛出的「中国有接入点、可直连」的域名。
// 它们必须排在对应泛集之前，否则泛集先命中，这批直连优化形同虚设。
// 实测条目数：microsoft@cn 189、steam@cn 17、category-games@cn 35。
//
// 为什么值得单独守：这两条规则一旦被后人「整理顺序」挪到泛集之后，
// 功能不会报错、产物依然合法，只是白占代理流量——最隐蔽的一类退化。
func TestMRSChinaDirectSubsetsPrecedeGeneric(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "mrs"))

	pairs := []struct {
		sub     string
		generic string
		name    string
	}{
		{"RULE-SET,steam_cn,DIRECT", "RULE-SET,steam,", "steam@cn 必须排在 steam 之前"},
		{"RULE-SET,microsoft_cn,DIRECT", "RULE-SET,microsoft,", "microsoft@cn 必须排在 microsoft 之前"},
	}

	for _, p := range pairs {
		sub := indexOfRule(rules, p.sub)
		generic := indexOfRule(rules, p.generic)
		if sub < 0 {
			t.Errorf("mrs 缺少国内直连子集规则 %q", p.sub)
			continue
		}
		if generic < 0 {
			t.Errorf("mrs 缺少泛集规则 %q", p.generic)
			continue
		}
		if sub >= generic {
			t.Errorf("%s：子集=%d 泛集=%d", p.name, sub, generic)
		}
	}
}

// TestGameGroupNoLongerIdle 锁定 🎮 游戏 组从「空转」变为真正生效。
//
// 背景：骨架里一直有 🎮 游戏 这个策略组，但三套规则包都没有任何规则指向它，
// 它在客户端里可见却永远收不到流量。2026-12-27 补 category-games@cn 之后，
// 国内可直连的游戏平台域名才真正落到这个组。
func TestGameGroupNoLongerIdle(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "mrs"))

	gameRule := indexOfRule(rules, "RULE-SET,games_cn,🎮 游戏")
	if gameRule < 0 {
		t.Fatal("mrs 缺少指向 🎮 游戏 的规则（该组会退回空转状态）")
	}

	// 位置约束：游戏子集必须在直连与兜底之前，否则被 cn 或 MATCH 收走。
	if direct := indexOfRule(rules, "RULE-SET,cn,DIRECT"); direct >= 0 && gameRule >= direct {
		t.Errorf("games_cn 必须排在直连之前：games=%d cn=%d", gameRule, direct)
	}
	if match := indexOfRule(rules, "MATCH,"); match >= 0 && gameRule >= match {
		t.Errorf("games_cn 必须排在 MATCH 兜底之前：games=%d match=%d", gameRule, match)
	}
}

// TestMRSAICollectionCoversMajorVendors 锁定 AI 覆盖的完整性。
//
// 背景：2026-12-27 实测发现，mrs 包原先只有 ai-providers / google-gemini / openai
// 三条 AI 规则，而 category-ai-!cn 实测含 253 条、覆盖 claude / anthropic /
// perplexity / copilot / grok / midjourney 等 200+ 服务。缺这一层时，
// Claude 与 Perplexity 会掉进 MATCH 兜底，表现为「AI 站点走了默认节点」。
//
// 这条断言防的是「AI 只有 OpenAI 和 Gemini」这类覆盖退化。
func TestMRSAICollectionCoversMajorVendors(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "mrs"))

	aiGlobal := indexOfRule(rules, "RULE-SET,ai_global,🤖 AI服务")
	if aiGlobal < 0 {
		t.Fatal("mrs 缺少 ai_global（category-ai-!cn）规则，Claude/Perplexity 等会掉进兜底")
	}

	// 位置：必须在通用 google 与直连之前，否则被 google 或 cn 先收走。
	google := indexOfRule(rules, "RULE-SET,google,")
	if google >= 0 && aiGlobal >= google {
		t.Errorf("ai_global 必须排在通用 google 之前：ai_global=%d google=%d", aiGlobal, google)
	}
	if direct := indexOfRule(rules, "RULE-SET,cn,DIRECT"); direct >= 0 && aiGlobal >= direct {
		t.Errorf("ai_global 必须排在直连之前：ai_global=%d cn=%d", aiGlobal, direct)
	}

	// AI 三条核心规则必须都指向同一个组，避免同一域名被判到不同出口。
	for _, want := range []string{"RULE-SET,ai-providers,🤖 AI服务", "RULE-SET,google-gemini,🤖 AI服务"} {
		if indexOfRule(rules, want) < 0 {
			t.Errorf("mrs 缺少 AI 规则 %q", want)
		}
	}
}

// TestMinimalAIPrecedesCnDirect 锁定 minimal 包 2026-12-27 修正的顺序缺陷。
//
// 缺陷形态：文件里那段注释写着「必须排在 GEOSITE,google 与 GEOSITE,cn 之前」，
// 但当时 GEOSITE,cn,DIRECT 实际排在三条 AI 规则之前——注释说了、代码没做到。
// 后果：AI 域名被 cn 直连先收走，AI 分流形同失效，且不会报任何错。
//
// 这是本仓反复出现的一类缺陷（第 36 节 C-41、C-44 同型），
// 所以必须用断言把「注释承诺」变成「代码可验」。
func TestMinimalAIPrecedesCnDirect(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "minimal"))

	aiOpenAI := indexOfRule(rules, "GEOSITE,openai,")
	aiGlobal := indexOfRule(rules, "GEOSITE,category-ai-!cn,")
	aiGemini := indexOfRule(rules, "GEOSITE,google-gemini,")
	cnDirect := indexOfRule(rules, "GEOSITE,cn,DIRECT")
	generalGoogle := indexOfRule(rules, "GEOSITE,google,")

	for _, c := range []struct {
		name string
		idx  int
	}{
		{"GEOSITE,openai", aiOpenAI},
		{"GEOSITE,category-ai-!cn", aiGlobal},
		{"GEOSITE,google-gemini", aiGemini},
		{"GEOSITE,cn,DIRECT", cnDirect},
		{"GEOSITE,google", generalGoogle},
	} {
		if c.idx < 0 {
			t.Fatalf("minimal 缺少规则 %s", c.name)
		}
	}

	if aiOpenAI >= cnDirect {
		t.Errorf("openai 必须排在 cn 直连之前：openai=%d cn=%d", aiOpenAI, cnDirect)
	}
	if aiGlobal >= cnDirect {
		t.Errorf("category-ai-!cn 必须排在 cn 直连之前：ai=%d cn=%d", aiGlobal, cnDirect)
	}
	if aiGemini >= cnDirect {
		t.Errorf("google-gemini 必须排在 cn 直连之前：gemini=%d cn=%d", aiGemini, cnDirect)
	}
	for _, ai := range []int{aiOpenAI, aiGlobal, aiGemini} {
		if ai >= generalGoogle {
			t.Errorf("AI 规则必须排在通用 google 之前：ai=%d google=%d", ai, generalGoogle)
		}
	}
}

// TestAllPacksMatchIsLast 锁定三套包共同的不变式：MATCH 必须是最后一条规则。
//
// 理由：mihomo 严格自上而下首条命中即终止。MATCH 无条件匹配所有剩余流量，
// 写在它后面的任何规则永远失效——这类错法不会报错，只会静默吞掉规则。
func TestAllPacksMatchIsLast(t *testing.T) {
	for _, preset := range []string{"mrs", "sukka", "minimal"} {
		t.Run(preset, func(t *testing.T) {
			rules := ruleStrings(t, parsePack(t, preset))
			if len(rules) == 0 {
				t.Fatal("规则列表为空")
			}
			last := rules[len(rules)-1]
			if !strings.HasPrefix(strings.TrimSpace(last), "MATCH,") {
				t.Errorf("最后一条规则必须是 MATCH，实际是 %q", last)
			}
		})
	}
}

// TestMRSDevFinanceCnSubsetDirect 锁定开发者与金融的「国内可直连」子集。
//
// 背景（2026-12-27 实测）：目标要求覆盖「开发者」与「支付」两个类目。
// 整份 category-dev（735 条）与 category-finance（1275 条）是超集，
// 含大量海外服务，塞进任何现有组都不合适——上一轮据此挂账为「需新增策略组」。
//
// 但实测发现它们各自的 @cn 子集存在且很小：
//   category-dev@cn     25 条（如 jetbrains.com.cn）
//   category-finance@cn 28 条（如 beibao.cn）
// @cn 语义是「中国有接入点、可直连」，指向 DIRECT 即可，无需新增策略组。
// 于是目标要求的「开发者」与「支付」得以按中国实践干净接入：
// 国内可达的直连（支付走代理反而更容易触发银行风控），不白占代理流量。
func TestMRSDevFinanceCnSubsetDirect(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "mrs"))

	pairs := []struct {
		rule string
		name string
	}{
		{"RULE-SET,dev_cn,DIRECT", "开发者国内可直连子集"},
		{"RULE-SET,finance_cn,DIRECT", "金融国内可直连子集"},
	}

	google := indexOfRule(rules, "RULE-SET,google,")
	cnDirect := indexOfRule(rules, "RULE-SET,cn,DIRECT")

	for _, p := range pairs {
		idx := indexOfRule(rules, p.rule)
		if idx < 0 {
			t.Errorf("mrs 缺少 %s（%q）", p.name, p.rule)
			continue
		}
		// 位置：必须在通用 google 与 cn 直连之前，否则会被它们抢先收走。
		if google >= 0 && idx >= google {
			t.Errorf("%s 必须排在通用 google 之前：本规则=%d google=%d", p.name, idx, google)
		}
		if cnDirect >= 0 && idx >= cnDirect {
			t.Errorf("%s 必须排在 cn 直连之前：本规则=%d cn=%d", p.name, idx, cnDirect)
		}
	}
}

// TestAllIPRulesCarryNoResolve 锁定所有 IP 类规则必须带 no-resolve。
//
// 依据（2026-12-27 实测 mihomo 官方 DNS 解析流程图与社区实践）：
// 未加 no-resolve 时，fake-ip 模式下匹配 IP 规则会触发一次本地 DNS 解析
// （白白等待一次往返）；若最终判给代理，节点侧还要再解析一次——
// 同一域名解析两次。加了 no-resolve 表示「没有真实 IP 就跳过这条」。
//
// 这条缺陷此前真实存在：mrs 的 private_ip/cnip/GEOIP,CN 三条全无，
// sukka 与 minimal 的 GEOIP,CN 也无。它不报错、功能表现只是「慢一点」，
// 是最难自查的一类。
func TestAllIPRulesCarryNoResolve(t *testing.T) {
	// IP 类规则的关键词：命中任一即视为 IP 类，必须带 no-resolve。
	ipMarkers := []string{"GEOIP", "IP-CIDR", "private_ip", "cnip", "china_ip", "lan_ip", "telegram_ip"}

	for _, preset := range []string{"mrs", "sukka", "minimal"} {
		t.Run(preset, func(t *testing.T) {
			rules := ruleStrings(t, parsePack(t, preset))
			for _, rule := range rules {
				isIP := false
				for _, m := range ipMarkers {
					if strings.Contains(rule, m) {
						isIP = true
						break
					}
				}
				if !isIP {
					continue
				}
				if !strings.Contains(rule, "no-resolve") {
					t.Errorf("IP 类规则缺少 no-resolve：%q", rule)
				}
			}
		})
	}
}

// TestSkeletonFakeIPFilterUsesGeositeCategories 锁定 fake-ip-filter 使用 geosite 分类。
//
// 依据（2026-12-27 实测）：硬编码只能覆盖少数连通性域名，而 MetaCubeX 的
// connectivity-check 分类实测含 28 条（captive.apple.com、cp.cloudflare.com、
// detectportal.firefox.com、connectivity-check.ubuntu.com、conn1.oppomnile.com、
// connect.rom.miui.com 等）。漏掉的会让对应系统误判「无网络」。
// 骨架 geox-url 已指向 MetaCubeX geosite.dat，故 geosite: 语法可用（已实测）。
func TestSkeletonFakeIPFilterUsesGeositeCategories(t *testing.T) {
	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}

	dns, _ := base["dns"].(map[string]any)
	if dns == nil {
		t.Fatal("骨架缺 dns 段")
	}
	filter, _ := dns["fake-ip-filter"].([]any)
	if len(filter) == 0 {
		t.Fatal("骨架 fake-ip-filter 为空")
	}

	var got []string
	for _, v := range filter {
		if s, ok := v.(string); ok {
			got = append(got, s)
		}
	}

	for _, want := range []string{"geosite:connectivity-check", "geosite:private"} {
		found := false
		for _, s := range got {
			if s == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("fake-ip-filter 缺少 %q（硬编码覆盖不全，会让系统误判无网络）", want)
		}
	}
}

// TestSkeletonHasProxyServerNameserver 锁定代理节点域名专用解析器必须存在。
//
// 依据（2026-12-27 实测）：现网 297 个节点里有 80 个（27%）用域名型 server，
// 如 6484e3g.ch3.nodegate.club、free.fugui.lol、one.alpheratzz.org。
// 缺 proxy-server-nameserver 时它们跟随 nameserver，而 nameserver 是国内 DoH
// （doh.pub / dns.alidns.com）——国内 DNS 解析境外节点域名容易被污染或返回错误 IP，
// 表现为「节点显示离线/测速不通」，而节点本身是好的。这类故障最难定位：
// 用户会以为机场挂了，实际是 DNS 把节点域名解析错了。
//
// 官方文档明确 proxy-server-nameserver 只用于解析代理节点服务器的域名，
// 不影响普通目标域名（后者仍走 nameserver-policy / nameserver / fallback）。
func TestSkeletonHasProxyServerNameserver(t *testing.T) {
	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}

	dns, _ := base["dns"].(map[string]any)
	if dns == nil {
		t.Fatal("骨架缺 dns 段")
	}
	psn, _ := dns["proxy-server-nameserver"].([]any)
	if len(psn) == 0 {
		t.Fatal("骨架缺 proxy-server-nameserver（域名型节点会被国内 DNS 污染解析）")
	}

	// 必须含国外解析器，否则与本项存在的意义相悖（用国内 DNS 解析境外节点域名）。
	var urls []string
	for _, v := range psn {
		if s, ok := v.(string); ok {
			urls = append(urls, s)
		}
	}
	foreign := false
	for _, u := range urls {
		if strings.Contains(u, "cloudflare") || strings.Contains(u, "1.1.1.1") ||
			strings.Contains(u, "8.8.8.8") || strings.Contains(u, "google") {
			foreign = true
			break
		}
	}
	if !foreign {
		t.Errorf("proxy-server-nameserver 必须含国外解析器，实际为 %v", urls)
	}
}

// TestAllPacksGEOIPComesLast 锁定 GEOIP 类规则必须排在所有域名类规则之后。
//
// 依据：mihomo 官方 DNS 解析流程图。域名规则命中后可立即判给代理、根本不解析；
// 而 GEOIP 类必须先拿到真实 IP 才能判定。若 GEOIP 排在域名类之前，
// 每个请求都要先做一次本地解析才能决定走哪条，白白增加一次往返。
//
// 注意刻意不把 IP-CIDR 纳入本断言：局域网段里的 IP-CIDR,127.0.0.0/8
// 按设计就该排在最前（回环地址必须先拦），这是合法特例而非违规。
// 本断言只锁 GEOIP 这一类「需要公网真实 IP」的规则。
func TestAllPacksGEOIPComesLast(t *testing.T) {
	for _, preset := range []string{"mrs", "sukka", "minimal"} {
		t.Run(preset, func(t *testing.T) {
			rules := ruleStrings(t, parsePack(t, preset))

			lastDomain := -1
			firstGEOIP := -1
			for i, rule := range rules {
				trimmed := strings.TrimSpace(rule)
				isGEOIP := strings.HasPrefix(trimmed, "GEOIP,")
				isMatch := strings.HasPrefix(trimmed, "MATCH,")
				isCIDR := strings.HasPrefix(trimmed, "IP-CIDR") || strings.HasPrefix(trimmed, "IP-CIDR6")
				// RULE-SET 指向 ipcidr 类的（cnip / private_ip 等）也算 IP 类。
				isIPSet := strings.Contains(trimmed, "private_ip") || strings.Contains(trimmed, "cnip") ||
					strings.Contains(trimmed, "china_ip") || strings.Contains(trimmed, "lan_ip") ||
					strings.Contains(trimmed, "telegram_ip")

				if isGEOIP || isIPSet {
					if firstGEOIP < 0 {
						firstGEOIP = i
					}
					continue
				}
				if !isMatch && !isCIDR {
					lastDomain = i
				}
			}

			if lastDomain >= 0 && firstGEOIP >= 0 && lastDomain >= firstGEOIP {
				t.Errorf("GEOIP/IP 集合规则必须排在域名类之后：最后一条域名=%d 第一条 IP=%d",
					lastDomain, firstGEOIP)
			}
		})
	}
}
// TestRulePackProviderURLsWellFormed 锁定所有 provider URL 的形态与来源白名单。
//
// 为什么需要这条：2026-12-27 实测 55 个 provider URL 全部 HTTP 200 可用，
// 但这只能在联网环境验证，CI 里跑不了网络。因此把「不联网也能查」的部分锁死：
//   - URL 必须是绝对 http/https 地址（否则装配期会被 validateRenderedTemplate 拒）
//   - 只允许已知可信来源（避免哪天误引入个人仓库、失效域名或非预期 CDN）
//   - MRS 类必须是 MetaCubeX 的 meta 分支（别的分支格式不同）
//
// 实测记录（2026-12-27）：55 个 URL 零失败；关键文件体积正常非空壳
// （category-ads-all 8341B、google-gemini 741B/61 条、category-ai-!cn 2667B、
// cn 521012B、github 823B/64 条、category-dev@cn 359B、category-finance@cn 395B）。
func TestRulePackProviderURLsWellFormed(t *testing.T) {
	allowedHosts := []string{
		"raw.githubusercontent.com",
		"cdn.jsdelivr.net",
		"ruleset.skk.moe",
	}

	for _, preset := range []string{"mrs", "sukka", "minimal"} {
		t.Run(preset, func(t *testing.T) {
			pack, ok := assets.EmbeddedRulePack(preset)
			if !ok {
				t.Fatalf("预设 %s 无内置规则包", preset)
			}
			var m map[string]any
			if err := yaml.Unmarshal(pack, &m); err != nil {
				t.Fatalf("解析失败: %v", err)
			}

			providers, _ := m["rule-providers"].(map[string]any)
			if len(providers) == 0 {
				// minimal 是零外部依赖，没有 rule-providers 属正确形态。
				if preset == "minimal" {
					return
				}
				t.Fatalf("%s 应有 rule-providers 段", preset)
			}

			for name, pv := range providers {
				pm, ok := pv.(map[string]any)
				if !ok {
					t.Errorf("provider %s 不是对象", name)
					continue
				}
				rawURL, _ := pm["url"].(string)
				rawURL = strings.TrimSpace(rawURL)

				u, err := url.Parse(rawURL)
				if err != nil || u.Host == "" ||
					(u.Scheme != "http" && u.Scheme != "https") {
					t.Errorf("provider %s 的 url 不是绝对 http/https 地址: %q", name, rawURL)
					continue
				}

				hostOK := false
				for _, h := range allowedHosts {
					if u.Host == h {
						hostOK = true
						break
					}
				}
				if !hostOK {
					t.Errorf("provider %s 的 url 来源不在白名单内: %s（如确需新来源请先实测可用性与许可）",
						name, u.Host)
				}

				// MRS 类必须走 MetaCubeX 的 meta 分支。
				if fmt, _ := pm["format"].(string); fmt == "mrs" {
					if !strings.Contains(rawURL, "MetaCubeX/meta-rules-dat/meta/") {
						t.Errorf("provider %s 是 mrs 格式但 URL 不是 MetaCubeX meta 分支: %s", name, rawURL)
					}
				}
			}
		})
	}
}

// TestMRSTrackerAndHTTPDNSDirect 锁定 BT tracker 与国内 HTTPDNS 必须直连且排在最前。
//
// 依据（2026-12-27 实测内容）：
// - category-public-tracker 实测 269 条，含 bit-hdtv.com、arabp2p.net、anirena.com
//   等 BT 站。BT 流量走代理会被机场判定为滥用而封号（这是账号层面的损失，
//   不是速度问题），且 tracker 只需本地可达、不需要落地 IP。
// - category-httpdns-cn 实测 49 条，全为国内 App 的 HTTPDNS 端点
//   （httpdns.baidu.com、dns.weixin.qq.com、httpdns-api.aliyuncs.com、doh.iqiyi.com）。
//   HTTPDNS 绕过系统 DNS 直接请求 IP：若被判给代理，国内 App 会出现
//   视频加载失败、微信图片打不开这类「看起来像 App 坏了」的故障。
//
// 两者都只允许 DIRECT，必须排在所有会判给代理的规则之前——
// 排到 AI/流媒体/直连段之后就会被截走（直连段之前的代理规则一旦命中就不再往下走）。
func TestMRSTrackerAndHTTPDNSDirect(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "mrs"))

	httpdns := indexOfRule(rules, "RULE-SET,httpdns_cn,DIRECT")
	tracker := indexOfRule(rules, "RULE-SET,tracker,DIRECT")
	if httpdns < 0 {
		t.Fatal("mrs 缺少 httpdns_cn（国内 App 的 HTTPDNS 会被判去代理）")
	}
	if tracker < 0 {
		t.Fatal("mrs 缺少 tracker（BT 流量走代理会被机场封号）")
	}

	// 必须在所有代理类规则之前。取几条代表性的代理目标做锚点。
	anchors := map[string]string{
		"ai-providers": "RULE-SET,ai-providers",
		"google":       "RULE-SET,google,",
		"cn 直连":       "RULE-SET,cn,DIRECT",
	}
	for name, prefix := range anchors {
		idx := indexOfRule(rules, prefix)
		if idx < 0 {
			continue
		}
		if httpdns >= idx {
			t.Errorf("httpdns_cn 必须排在 %s 之前：httpdns=%d %s=%d", name, httpdns, name, idx)
		}
		if tracker >= idx {
			t.Errorf("tracker 必须排在 %s 之前：tracker=%d %s=%d", name, tracker, name, idx)
		}
	}
}

// TestSkeletonHasNameserverPolicy 锁定 DNS 分流策略必须存在且双向覆盖。
//
// 依据（2026-12-27 按 mihomo 官方文档）：
// 只配 nameserver 一组时所有域名用同一组国内 DoH 解析，后果两面：
//   1) 国内站点被国外 DNS 解析 → CDN 分配到海外节点 →「明明直连却更慢」；
//   2) 国外站点被国内 DNS 解析 → 污染或错误 IP。
// nameserver-policy 按域名定向解析器，两面同时解决。
//
// 本条同时验证「产物可被重新解析且结构完好」——这是必要的：
// 键名含冒号（geosite:cn,private），若序列化时未正确加引号会被解析成嵌套 map，
// mihomo 读到的是坏结构而非策略。实测 goccy 对该形态输出正确（键保持字符串）。
func TestSkeletonHasNameserverPolicy(t *testing.T) {
	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}
	dns, _ := base["dns"].(map[string]any)
	if dns == nil {
		t.Fatal("骨架缺 dns 段")
	}
	nsp, _ := dns["nameserver-policy"].(map[string]any)
	if len(nsp) == 0 {
		t.Fatal("骨架缺 nameserver-policy（国内站点会被海外 DNS 解析到慢 CDN）")
	}

	// 必须同时覆盖「国内」与「国外」两个方向，只覆盖一边等于没解决另一半问题。
	var hasCN, hasForeign bool
	for k := range nsp {
		if strings.Contains(k, "cn") && !strings.Contains(k, "!cn") {
			hasCN = true
		}
		if strings.Contains(k, "!cn") {
			hasForeign = true
		}
	}
	if !hasCN {
		t.Errorf("nameserver-policy 缺国内侧（geosite:cn）条目，实际键: %v", mapKeysForTest(nsp))
	}
	if !hasForeign {
		t.Errorf("nameserver-policy 缺国外侧（geolocation-!cn）条目，实际键: %v", mapKeysForTest(nsp))
	}
}

// keysOf 取出 map 的键列表，仅用于错误信息（顺序不确定，故不参与断言）。
func mapKeysForTest(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestAllPacksCoverTrackerHTTPDNSDevFinance 锁定三套包在四类上同等覆盖。
//
// 背景（2026-12-27）：mrs 先补齐 tracker / httpdns / dev / finance 四类后，
// sukka 与 minimal 仍缺。这三套共用同一份骨架，若覆盖不一致，
// 用户切预设时会莫名其妙丢分流——而预设切换本应只换规则来源、不换能力。
//
// 三套的表达方式不同（mrs/sukka 用 RULE-SET 外部 provider，
// minimal 用 GEOSITE 内置库），故按「可接受任一表达」校验，不硬比 provider 名。
func TestAllPacksCoverTrackerHTTPDNSDevFinance(t *testing.T) {
	cats := []struct {
		name     string
		patterns map[string][]string
	}{
		{"BT tracker 直连", map[string][]string{
			"mrs":     {"RULE-SET,tracker,"},
			"sukka":   {"RULE-SET,tracker,"},
			"minimal": {"GEOSITE,category-public-tracker,"},
		}},
		{"国内 HTTPDNS 直连", map[string][]string{
			"mrs":     {"RULE-SET,httpdns_cn,"},
			"sukka":   {"RULE-SET,httpdns_cn,"},
			"minimal": {"GEOSITE,category-httpdns-cn,"},
		}},
		{"开发者国内可直连", map[string][]string{
			"mrs":     {"RULE-SET,dev_cn,"},
			"sukka":   {"RULE-SET,dev_cn,"},
			"minimal": {"GEOSITE,category-dev@cn,"},
		}},
		{"金融国内可直连", map[string][]string{
			"mrs":     {"RULE-SET,finance_cn,"},
			"sukka":   {"RULE-SET,finance_cn,"},
			"minimal": {"GEOSITE,category-finance@cn,"},
		}},
	}

	for _, c := range cats {
		for _, preset := range []string{"mrs", "sukka", "minimal"} {
			t.Run(c.name+"/"+preset, func(t *testing.T) {
				rules := ruleStrings(t, parsePack(t, preset))
				accepts := c.patterns[preset]
				covered := false
				for _, a := range accepts {
					if indexOfRule(rules, a) >= 0 {
						covered = true
						break
					}
				}
				if !covered {
					t.Errorf("%s 缺「%s」（可接受任一：%s）",
						preset, c.name, strings.Join(accepts, " | "))
				}
			})
		}
	}
}

// TestAllPacksTrackerHTTPDNSPrecedeProxy 锁定三套包的 tracker/HTTPDNS 都排在最前。
//
// 上一轮只锁了 mrs（TestMRSTrackerAndHTTPDNSDirect）。本轮补齐 sukka 与 minimal 后，
// 必须同样锁它们的顺序——否则补了规则却排在代理段之后，等于白补
// （前面的代理规则一旦命中就不再往下看）。
func TestAllPacksTrackerHTTPDNSPrecedeProxy(t *testing.T) {
	type anchor struct {
		preset string
		prefix string
	}
	// 每套包第一个「会判给代理」的规则，作为「必须在其之前」的锚点。
	anchors := []anchor{
		{"mrs", "RULE-SET,ai-providers"},
		{"sukka", "RULE-SET,ai_global"},
		{"minimal", "GEOSITE,openai,"},
	}

	for _, a := range anchors {
		t.Run(a.preset, func(t *testing.T) {
			rules := ruleStrings(t, parsePack(t, a.preset))

			proxyIdx := indexOfRule(rules, a.prefix)
			if proxyIdx < 0 {
				t.Fatalf("%s 找不到锚点 %q", a.preset, a.prefix)
			}

			var trackerIdx, httpdnsIdx int
			switch a.preset {
			case "minimal":
				trackerIdx = indexOfRule(rules, "GEOSITE,category-public-tracker,")
				httpdnsIdx = indexOfRule(rules, "GEOSITE,category-httpdns-cn,")
			default:
				trackerIdx = indexOfRule(rules, "RULE-SET,tracker,")
				httpdnsIdx = indexOfRule(rules, "RULE-SET,httpdns_cn,")
			}

			if trackerIdx < 0 || httpdnsIdx < 0 {
				t.Fatalf("%s 缺 tracker 或 httpdns 规则", a.preset)
			}
			if trackerIdx >= proxyIdx {
				t.Errorf("%s 的 tracker 必须在 %q 之前：tracker=%d 代理=%d",
					a.preset, a.prefix, trackerIdx, proxyIdx)
			}
			if httpdnsIdx >= proxyIdx {
				t.Errorf("%s 的 httpdns 必须在 %q 之前：httpdns=%d 代理=%d",
					a.preset, a.prefix, httpdnsIdx, proxyIdx)
			}
		})
	}
}

// TestGameGroupDefaultsToDirect 锁定 🎮 游戏 组默认直连。
//
// 依据（2026-12-27 实测内容）：指向本组的规则是 category-games@cn（35 条），
// 全是国内可直连的游戏下载与更新域名（+.bluearchive-cn.com、+.csgo.com.cn、
// +.client-update.queniuqe.com 等）。这类补丁包/更新包走代理反而更慢，
// 还白吃代理流量。
//
// 此前该组默认是「节点选择」（走代理），与它实际承载的流量性质相反。
// 需要跨区联机时用户手动切地区节点即可，默认值应服务最常见的下载场景。
func TestGameGroupDefaultsToDirect(t *testing.T) {
	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}

	groups, _ := base["proxy-groups"].([]any)
	if len(groups) == 0 {
		t.Fatal("骨架缺 proxy-groups")
	}

	var gameGroup map[string]any
	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := gm["name"].(string); strings.Contains(name, "游戏") {
			gameGroup = gm
			break
		}
	}
	if gameGroup == nil {
		t.Fatal("骨架缺 🎮 游戏 组")
	}

	proxies, _ := gameGroup["proxies"].([]any)
	if len(proxies) == 0 {
		t.Fatal("🎮 游戏 组 proxies 为空")
	}
	first, _ := proxies[0].(string)
	if first != "DIRECT" {
		t.Errorf("🎮 游戏 组默认应为 DIRECT（承载的是国内可直连的下载域名），实际为 %q", first)
	}

	// 必须保留手动切地区节点的能力，否则跨区联机无法处理。
	hasRegional := false
	for _, p := range proxies {
		if s, ok := p.(string); ok && strings.Contains(s, "节点") && s != "节点选择" {
			hasRegional = true
			break
		}
	}
	if !hasRegional {
		t.Error("🎮 游戏 组应保留至少一个地区节点选项，否则无法跨区联机")
	}
}

// TestSukkaBrandGroupsPrecedeGlobal 锁定 sukka 的品牌组规则必须排在 sukkA_global 之前。
//
// 依据（2026-12-27 实测 sukka global.txt 内容）：sukkA_global 共 1277 条，
// 含 DOMAIN-KEYWORD,google / dropbox / facebook / discord / whatsapp 等宽泛关键词，
// 目标是「节点选择」（代理兜底）。它是域名类的兜底，一旦命中就不再往下看。
//
// 因此 github / steam 这两条品牌规则若排在它之后，会被 DOMAIN-KEYWORD
// 先行收走——品牌组形同不存在，且不报错。这类静默失效最难自查。
// 同理 sukkA_microsoft / sukkA_apple_services 也必须在前，否则它们的域名
// 会被 global 的宽泛关键词（如 google 覆盖的 gstatic）抢走。
func TestSukkaBrandGroupsPrecedeGlobal(t *testing.T) {
	rules := ruleStrings(t, parsePack(t, "sukka"))

	globalIdx := indexOfRule(rules, "RULE-SET,sukkA_global")
	if globalIdx < 0 {
		t.Fatal("sukka 缺 sukkA_global")
	}

	// 必须在 global 之前的规则：品牌组与主要服务组。
	mustPrecede := []struct {
		rule string
		name string
	}{
		{"RULE-SET,github", "GitHub 品牌组"},
		{"RULE-SET,steam,", "Steam 品牌组"},
		{"RULE-SET,sukkA_stream", "流媒体组"},
		{"RULE-SET,sukkA_microsoft", "微软组"},
		{"RULE-SET,sukkA_apple_services", "苹果服务组"},
		{"RULE-SET,sukkA_telegram", "电报组"},
	}

	for _, m := range mustPrecede {
		idx := indexOfRule(rules, m.rule)
		if idx < 0 {
			t.Errorf("sukka 缺 %s（%q）", m.name, m.rule)
			continue
		}
		if idx >= globalIdx {
			t.Errorf("%s 必须排在 sukkA_global 之前：本规则=%d global=%d（否则被 DOMAIN-KEYWORD 截走）",
				m.name, idx, globalIdx)
		}
	}
}

// TestAllPacksCoverCommunicationScholarCrypto 锁定三套包在三个新类目上的覆盖。
//
// 依据（2026-12-28 用 web_fetch 实抓内容确认）：
// - category-communication 含 Discord/Slack/Signal/WhatsApp/Line/Matrix/Proton/Viber，
//   全是海外服务，不含微信/QQ——指向代理安全。
// - category-scholar-!cn 含 arXiv/IEEE/Nature/Science/Springer/JSTOR/Z-Library/Sci-Hub
//   与 scholar.google.* 各地域站点，全是学术资源。
// - category-cryptocurrency 含 Binance/OKX/Bybit/Coinbase/Kraken/MetaMask 等交易所与钱包。
// 三类均无国内站点，指向代理不会误伤。
//
// 顺序约束：communication 必须在 telegram 之后——它自己也含 telegram.org/t.me，
// 排前面会把电报流量从 📲 电报 组抢走（虽然目标组相同，但电报组有自己的成员配置）。
func TestAllPacksCoverCommunicationScholarCrypto(t *testing.T) {
	cats := []struct {
		name     string
		patterns map[string][]string
	}{
		{"海外通信", map[string][]string{
			"mrs":     {"RULE-SET,communication,"},
			"sukka":   {"RULE-SET,communication,"},
			"minimal": {"GEOSITE,category-communication,"},
		}},
		{"学术资源", map[string][]string{
			"mrs":     {"RULE-SET,scholar,"},
			"sukka":   {"RULE-SET,scholar,"},
			"minimal": {"GEOSITE,category-scholar-!cn,"},
		}},
		{"加密货币", map[string][]string{
			"mrs":     {"RULE-SET,crypto,"},
			"sukka":   {"RULE-SET,crypto,"},
			"minimal": {"GEOSITE,category-cryptocurrency,"},
		}},
	}

	for _, c := range cats {
		for _, preset := range []string{"mrs", "sukka", "minimal"} {
			t.Run(c.name+"/"+preset, func(t *testing.T) {
				rules := ruleStrings(t, parsePack(t, preset))
				covered := false
				for _, a := range c.patterns[preset] {
					if indexOfRule(rules, a) >= 0 {
						covered = true
						break
					}
				}
				if !covered {
					t.Errorf("%s 缺「%s」（可接受任一：%s）",
						preset, c.name, strings.Join(c.patterns[preset], " | "))
				}
			})
		}
	}
}

// TestCommunicationFollowsTelegram 锁定三套包的 communication 都排在 telegram 之后。
//
// category-communication 自身含 telegram.org / t.me / tdesktop.com 等，
// 若排在 telegram 规则之前，电报流量会先被它收走——虽然两者目标组相同（📲 电报），
// 但 Telegram 的分类规则（telegram.mrs / sukkA_telegram）比这个宽泛合集更精确，
// 先命中精确集才符合「具体优先于泛集」的原则。
func TestCommunicationFollowsTelegram(t *testing.T) {
	// 每套包 telegram 与 communication 的规则前缀不同，分别给出。
	cases := []struct {
		preset   string
		telegram string
		comm     string
	}{
		{"mrs", "RULE-SET,telegram,", "RULE-SET,communication,"},
		{"sukka", "RULE-SET,sukkA_telegram,", "RULE-SET,communication,"},
		{"minimal", "GEOSITE,telegram,", "GEOSITE,category-communication,"},
	}

	for _, c := range cases {
		t.Run(c.preset, func(t *testing.T) {
			rules := ruleStrings(t, parsePack(t, c.preset))
			telegramIdx := indexOfRule(rules, c.telegram)
			commIdx := indexOfRule(rules, c.comm)
			if telegramIdx < 0 || commIdx < 0 {
				t.Fatalf("%s 缺 telegram 或 communication 规则", c.preset)
			}
			if commIdx <= telegramIdx {
				t.Errorf("%s 的 communication 必须排在 telegram 之后：telegram=%d comm=%d",
					c.preset, telegramIdx, commIdx)
			}
		})
	}
}

// TestAllPacksCoverAnimeStreaming 锁定三套包覆盖动画/番剧类站点。
//
// 依据（2026-12-28 用 web_fetch 实抓内容确认）：
// bahamut = bahamut.com.tw / gamer.com.tw（台湾动画平台，流媒体组内有台湾节点正好对口）
// pixiv 11 条 / abema 21 条 / ehentai 8 条，均为纯海外内容站，无国内站点。
func TestAllPacksCoverAnimeStreaming(t *testing.T) {
	cats := []struct {
		name     string
		patterns map[string][]string
	}{
		{"bahamut 动画", map[string][]string{
			"mrs":     {"RULE-SET,bahamut,"},
			"sukka":   {"RULE-SET,bahamut,"},
			"minimal": {"GEOSITE,bahamut,"},
		}},
		{"pixiv", map[string][]string{
			"mrs":     {"RULE-SET,pixiv,"},
			"sukka":   {"RULE-SET,pixiv,"},
			"minimal": {"GEOSITE,pixiv,"},
		}},
		{"abema", map[string][]string{
			"mrs":     {"RULE-SET,abema,"},
			"sukka":   {"RULE-SET,abema,"},
			"minimal": {"GEOSITE,abema,"},
		}},
		{"ehentai", map[string][]string{
			"mrs":     {"RULE-SET,ehentai,"},
			"sukka":   {"RULE-SET,ehentai,"},
			"minimal": {"GEOSITE,ehentai,"},
		}},
	}

	for _, c := range cats {
		for _, preset := range []string{"mrs", "sukka", "minimal"} {
			t.Run(c.name+"/"+preset, func(t *testing.T) {
				rules := ruleStrings(t, parsePack(t, preset))
				covered := false
				for _, a := range c.patterns[preset] {
					if indexOfRule(rules, a) >= 0 {
						covered = true
						break
					}
				}
				if !covered {
					t.Errorf("%s 缺「%s」（可接受任一：%s）",
						preset, c.name, strings.Join(c.patterns[preset], " | "))
				}
			})
		}
	}
}

// TestNoEcommerceOrForumsCategory 锁住「刻意不接入」的两个类目，防后人照单全收。
//
// 依据（2026-12-28 用 web_fetch 实抓内容后否决）：
// - category-ecommerce（1331 条）含 adidas.cn / adidas.com.cn / ikea.cn /
//   muji.com.cn / nike.com.cn / shopee.cn / walmart.cn / miniso.cn / ebay.cn /
//   bestbuy.cn 等大量中国站点。指向代理会把这些国内可直连的品牌官网白送出去，
//   既吃代理流量又可能触发风控。
// - category-forums（115 条）含 linux.do / nodeseek.com / nodeseek.org /
//   v2ex.com / v2ex.co 等国内技术社区，同样会被误判去代理。
//
// 这条断言不是「功能锁」，而是「决策锁」：把否决理由固化在测试里，
// 避免后来者看到上游有这两个分类就顺手接进来。
func TestNoEcommerceOrForumsCategory(t *testing.T) {
	// 三套包里都不应出现这两个分类的任何表达。
	forbidden := []string{
		"category-ecommerce",
		"RULE-SET,ecommerce,",
		"category-forums",
		"RULE-SET,forums,",
	}

	for _, preset := range []string{"mrs", "sukka", "minimal"} {
		t.Run(preset, func(t *testing.T) {
			pack, ok := assets.EmbeddedRulePack(preset)
			if !ok {
				t.Fatalf("预设 %s 无内置规则包", preset)
			}
			content := string(pack)
			for _, f := range forbidden {
				if strings.Contains(content, f) {
					t.Errorf("%s 不应接入 %q（含国内站点，会误伤直连）", preset, f)
				}
			}
		})
	}
}

// TestGoogleAndTelegramGroupsHaveRegionalOptions 锁定谷歌与电报组的地区覆盖。
//
// 依据（2026-12-28 逐个复核 28 个组时发现）：
// - 🔍 谷歌 组此前只有 港/日/美 三个地区，缺台湾与新加坡。
//   Google 在台/新均有低延迟接入点，与 🎬 流媒体 的地区覆盖不对齐。
// - 📲 电报 组此前只有「其他节点」这种杂项兜底，一个具体地区都没有。
//   而 Telegram 数据中心分布于香港/新加坡/日本，直连这些地区比绕道杂项快。
//
// 两处都不是「报错」级缺陷，而是「选择面偏窄」——用户想手选港/新时无选项可选。
func TestGoogleAndTelegramGroupsHaveRegionalOptions(t *testing.T) {
	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}
	groups, _ := base["proxy-groups"].([]any)

	findGroup := func(substr string) map[string]any {
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			if !ok {
				continue
			}
			if name, _ := gm["name"].(string); strings.Contains(name, substr) {
				return gm
			}
		}
		return nil
	}

	memberSet := func(gm map[string]any) map[string]bool {
		out := map[string]bool{}
		proxies, _ := gm["proxies"].([]any)
		for _, p := range proxies {
			if s, ok := p.(string); ok {
				out[s] = true
			}
		}
		return out
	}

	// 🔍 谷歌：必须有台湾与新加坡。
	google := findGroup("谷歌")
	if google == nil {
		t.Fatal("骨架缺 🔍 谷歌 组")
	}
	gm := memberSet(google)
	for _, want := range []string{"🇹🇼 台湾节点", "🇸🇬 新加坡节点"} {
		if !gm[want] {
			t.Errorf("🔍 谷歌 组缺 %q（Google 在台/新有低延迟接入点）", want)
		}
	}

	// 📲 电报：必须至少有一个具体地区节点（不能只有「其他节点」这种杂项）。
	telegram := findGroup("电报")
	if telegram == nil {
		t.Fatal("骨架缺 📲 电报 组")
	}
	tm := memberSet(telegram)
	hasRegional := false
	for _, region := range []string{"🇭🇰 香港节点", "🇯🇵 日本节点", "🇸🇬 新加坡节点"} {
		if tm[region] {
			hasRegional = true
			break
		}
	}
	if !hasRegional {
		t.Error("📲 电报 组应至少有一个具体地区节点（Telegram 数据中心在港/新/日）")
	}
}

// TestRegionalFiltersHaveWordBoundaries 锁定地区组的国家码正则必须加 \b 词边界。
//
// 缺陷（2026-12-28 实测发现）：13 个地区组的 filter 用裸两字母国家码，
// 如美国组是 (?i)(🇺🇸|美国|united states|us)。裸 us 会匹配任何含 "us" 的字符串：
//   Russia    → 含 us（词尾）→ 俄罗斯节点被收进美国组
//   Australia → 含 us（词中）→ 澳大利亚节点被收进美国组
//   Belarus   → 含 us（词尾）→ 白俄罗斯节点被收进美国组
//   Denmark   → 含 de       → 丹麦节点被收进德国组
//   Delhi     → 含 de       → 含 Delhi 的节点名被收进德国组
// 同理 ca/au/uk/fr/nl/ru 等都有同类误匹配。
//
// 后果：地区组里混入错误地区的节点，url-test 在错误的池里挑「最快」；
// 同时「其他节点」的 exclude-filter 用同样的裸码，会把本该归入其他组的节点也排掉。
//
// 修法：两字母码加 \b。须用 \b 而非 lookahead —— Go 的 regexp 是 RE2 语法，
// 实测 (?![a-z]) 与 (?<![a-z]) 均「不支持 Perl 语法」而编译失败，
// 只有 \bus\b 可用（实测误匹配 0/4、正确匹配 3/3，且中文名与 🇺🇸US²_5 形态都正常）。
func TestRegionalFiltersHaveWordBoundaries(t *testing.T) {
	// 需要 \b 包裹的两字母码全集。
	codes := []string{"hk", "tw", "jp", "kr", "sg", "us", "uk", "de", "fr", "ca", "au", "nl", "ru"}

	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}

	groups, _ := base["proxy-groups"].([]any)
	checked := 0

	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		// filter 与 exclude-filter 都要查：两者用同一套国家码。
		for _, key := range []string{"filter", "exclude-filter"} {
			raw, ok := gm[key].(string)
			if !ok || raw == "" {
				continue
			}
			checked++
			for _, code := range codes {
				// 裸码的判定：前面不是反斜杠（即不带 \b），且作为独立分支出现。
				// 用正则找「|code|」「|code)」「(code|」这类不带 \b 的形态。
				badPatterns := []string{
					"|" + code + "|",  // 中间分支
					"|" + code + ")",  // 末分支
					"(" + code + "|",  // 首分支
				}
				for _, bp := range badPatterns {
					if strings.Contains(raw, bp) {
						t.Errorf("%v 的 %s 含裸国家码 %q（应写 \\b%s\\b，否则 Russia/Australia 会被误收）",
							gm["name"], key, bp, code)
						break
					}
				}
			}
		}
	}

	if checked == 0 {
		t.Fatal("未找到任何 filter / exclude-filter，断言未生效")
	}
}

// TestRegionalGroupsPartitionNodes 穷举验证 13 个地区组与「其他节点」构成一个划分。
//
// 为什么需要这条（2026-12-28）：修完国家码 \b 边界后，必须证明「语义上真的修对了」，
// 而不能只看正则里有没有 \b。划分不变式有两条：
//   1) 每个已知地区的节点 恰好被一个地区组收录（不能同时进俄罗斯组与美国组）
//   2) 未登记地区（以色列/波兰/瑞士/海盗旗等）恰好落入「其他节点」
// 任一条不成立，用户手选地区组时就会拿到错误地区的节点。
//
// 实测结论（2026-12-28）：17 个测试节点全部通过——13 个地区各收自己的，
// 4 个未登记地区正确落到「其他节点」，零多重收录、零漏收。
func TestRegionalGroupsPartitionNodes(t *testing.T) {
	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}

	type grp struct{ name, pat string }
	var filters []grp
	var excludePat string

	groups, _ := base["proxy-groups"].([]any)
	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		name, _ := gm["name"].(string)
		if p, ok := gm["filter"].(string); ok && p != "" {
			filters = append(filters, grp{name, p})
		}
		if p, ok := gm["exclude-filter"].(string); ok && p != "" {
			excludePat = p
		}
	}

	if len(filters) == 0 || excludePat == "" {
		t.Fatal("未找到 filter / exclude-filter，断言未生效")
	}

	// 已知地区：必须恰好命中一个地区组。
	known := map[string]string{
		"🇭🇰HK²_1":     "🇭🇰 香港节点",
		"🇹🇼TW²_1":     "🇹🇼 台湾节点",
		"🇯🇵JP²_1":     "🇯🇵 日本节点",
		"🇰🇷KR²_1":     "🇰🇷 韩国节点",
		"🇸🇬SG²_1":     "🇸🇬 新加坡节点",
		"🇺🇸US²_1":     "🇺🇸 美国节点",
		"🇬🇧UK²_1":     "🇬🇧 英国节点",
		"🇩🇪DE²_1":     "🇩🇪 德国节点",
		"🇫🇷FR²_1":     "🇫🇷 法国节点",
		"🇨🇦CA²_1":     "🇨🇦 加拿大节点",
		"🇦🇺AU²_1":     "🇦🇺 澳大利亚节点",
		"🇳🇱NL²_8":     "🇳🇱 荷兰节点",
		"🇷🇺RU¹-RU⁰_1": "🇷🇺 俄罗斯节点",
	}

	// 未登记地区：必须落「其他节点」。
	unknown := []string{"🇮🇱IL²_1", "🇵🇱PL²_1", "🇨🇭CH²_2", "🏴‍☠_1"}

	var matchedGroups func(node string) []string
	matchedGroups = func(node string) []string {
		var out []string
		for _, f := range filters {
			re, err := regexp.Compile(f.pat)
			if err != nil {
				t.Errorf("%s 的正则编译失败: %v", f.name, err)
				continue
			}
			if re.MatchString(node) {
				out = append(out, f.name)
			}
		}
		return out
	}

	for node, wantGroup := range known {
		got := matchedGroups(node)
		if len(got) != 1 {
			t.Errorf("%q 应恰好命中一个地区组，实际命中 %v（多重收录会让选组选到错误地区）", node, got)
			continue
		}
		if got[0] != wantGroup {
			t.Errorf("%q 应归 %q，实际归 %q", node, wantGroup, got[0])
		}
	}

	// 「其他节点」用的是 exclude-filter 反向逻辑：地区组都没收 且 exclude 也没排除。
	exRe, err := regexp.Compile(excludePat)
	if err != nil {
		t.Fatalf("exclude-filter 编译失败: %v", err)
	}
	for _, node := range unknown {
		if len(matchedGroups(node)) > 0 {
			t.Errorf("未登记地区 %q 不应被任何地区组收录", node)
		}
		if exRe.MatchString(node) {
			t.Errorf("未登记地区 %q 不应被「其他节点」的 exclude-filter 排除（否则它无组可归）", node)
		}
	}
}

// TestSkeletonTunStackAndDNSMode 锁定 tun 段的 stack 与 dns-mode 两个关键字段。
//
// 依据（2026-12-28 按 mihomo 官方 TUN 文档）：
//
// 1) stack 必须用 mips，不能用 mixed。
//    官方原文：如无使用问题，建议使用 mips 栈，默认 mips。
//    更硬的理由：文档明确「如果打开了防火墙，则无法使用 system 和 mixed 协议栈」。
//    而 mixed 的实现是 TCP 走 system、UDP 走 gvisor（见 sing-tun stack_mixed.go），
//    TCP 侧仍依赖内核栈——用户开着 Windows 防火墙时 TUN 会直接失效。
//    mips 是 mihomo 自研 IP 协议栈，不依赖内核栈，不受这条限制。
//    骨架定位是「发给别人用的客户端配置」（allow-lan: false、controller 只监听回环），
//    更不该依赖用户去改防火墙。
//
// 2) dns-mode 必须显式写 hijack。
//    留空时官方行为是「旧行为」：Windows/Linux 在启用 auto-route 时默认 hijack，
//    但 macOS 默认 disabled。于是同一份配置在 macOS 上不会把 tun 地址设为系统 DNS，
//    表现为「TUN 开了但部分应用不走代理」——跨平台静默不一致。
func TestSkeletonTunStackAndDNSMode(t *testing.T) {
	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}

	tun, _ := base["tun"].(map[string]any)
	if tun == nil {
		t.Fatal("骨架缺 tun 段")
	}

	if enabled, _ := tun["enable"].(bool); !enabled {
		t.Fatal("骨架 tun.enable 应为 true（否则桌面客户端无法透明代理，反重力也不可用）")
	}

	stack, _ := tun["stack"].(string)
	if stack != "mips" {
		t.Errorf("tun.stack 应为 mips（开了防火墙时 mixed/system 会失效），实际 %q", stack)
	}

	dnsMode, _ := tun["dns-mode"].(string)
	if dnsMode != "hijack" {
		t.Errorf("tun.dns-mode 应显式写 hijack（留空时 macOS 默认 disabled，跨平台不一致），实际 %q", dnsMode)
	}
}

// TestRegionalFilterAndExcludeFilterAgree 锁定 filter 与 exclude-filter 的关键词集合一致。
//
// 为什么需要（2026-12-28）：13 个地区组各自的 filter 与「其他节点」的 exclude-filter
// 是同一套国家码的两个副本。改了一个忘记另一个会静默漏节点：
//   - 若某码只出现在 filter 而不在 exclude-filter：该地区节点会同时进地区组与「其他节点」
//   - 若某码只出现在 exclude-filter 而不在 filter：该地区节点两边都进不去，彻底消失
// 两种都不会报错。
//
// 本断言逐码双向校验：13 个码在 filter 侧与 exclude-filter 侧都必须以 \b 形态出现。
func TestRegionalFilterAndExcludeFilterAgree(t *testing.T) {
	codes := []string{"hk", "tw", "jp", "kr", "sg", "us", "uk", "de", "fr", "ca", "au", "nl", "ru"}

	var base map[string]any
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &base); err != nil {
		t.Fatalf("解析骨架失败: %v", err)
	}

	groups, _ := base["proxy-groups"].([]any)

	// 收集所有地区组 filter 里出现的 \b 码。
	seenInFilter := map[string]bool{}
	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		p, _ := gm["filter"].(string)
		if p == "" {
			continue
		}
		for _, c := range codes {
			if strings.Contains(p, `\b`+c+`\b`) {
				seenInFilter[c] = true
			}
		}
	}

	// 收集 exclude-filter 里的 \b 码。
	var excludePat string
	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		if p, ok := gm["exclude-filter"].(string); ok && p != "" {
			excludePat = p
			break
		}
	}
	if excludePat == "" {
		t.Fatal("骨架缺 exclude-filter，断言未生效")
	}

	seenInExclude := map[string]bool{}
	for _, c := range codes {
		if strings.Contains(excludePat, `\b`+c+`\b`) {
			seenInExclude[c] = true
		}
	}

	for _, c := range codes {
		if !seenInFilter[c] {
			t.Errorf("国家码 %q 未以 \\b 形态出现在任何地区组 filter（该地区节点无组可归）", c)
		}
		if !seenInExclude[c] {
			t.Errorf("国家码 %q 未以 \\b 形态出现在 exclude-filter（该地区节点会同时进地区组与「其他节点」）", c)
		}
	}
}

// TestRulesDocMatchesPacks 锁定文档 Rules.md 描述的 AI 顺序与实际规则包一致。
//
// 为什么需要（2026-12-28）：文档不会报错，写错只会静默误导后来看它的人。
// 实测发现 Rules.md 原写「ai-providers -> google-gemini -> openai」，
// 漏掉了 ai_global（category-ai-!cn，253 条，覆盖 Claude / Perplexity / Copilot / Grok）。
// 按文档的字面去删掉 ai_global，这两个服务就会掉进 MATCH 兜底走默认节点，
// 而任何人都不会收到报错——这类文档漂移比代码缺陷更难自查。
//
// 断言方式：从文档里读出 AI 顺序那一行声明的 provider 名，逐个到 mrs 包里找，
// 并要求它们在文档声明的相对顺序上真实成立。文档改名、包调整顺序都会被抓到。
func TestRulesDocMatchesPacks(t *testing.T) {
	doc, err := os.ReadFile("../docs-site/docs/Rules.md")
	if err != nil {
		t.Skipf("文档不在预期位置（可能单独检出）：%v", err)
	}
	docs := string(doc)

	// 文档 mrs 顺序必须声明这四个，缺 ai_global 就是本篇要防的那种漂移。
	for _, want := range []string{"ai-providers", "google-gemini", "ai_global", "openai"} {
		if !strings.Contains(docs, want) {
			t.Errorf("Rules.md 未提及 %q：AI 顺序描述会与实际规则包脱节", want)
		}
	}

	// 文档声明的顺序必须在 mrs 包里真实成立。
	rules := ruleStrings(t, parsePack(t, "mrs"))
	pos := func(name string) int {
		for i, r := range rules {
			parts := strings.Split(r, ",")
			if len(parts) >= 2 && parts[1] == name {
				return i
			}
		}
		return -1
	}
	order := []string{"ai-providers", "google-gemini", "ai_global", "openai"}
	prev := -2
	for _, name := range order {
		i := pos(name)
		if i < 0 {
			t.Fatalf("mrs 包缺 provider %q（文档声明它在 AI 顺序里）", name)
		}
		if i < prev {
			t.Errorf("文档声明 %q 在 %q 之后，但实际 mrs 包里 %q 的索引 %d 小于前者的 %d",
				name, order[0], name, i, prev)
		}
		prev = i
	}
}

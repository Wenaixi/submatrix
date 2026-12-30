package check

import (
	"testing"
)

// 块模式下 CF 四类角标统计必须仍然有效。
//
// 历史形态（§63.2 三路证伪复核已确认）：classifyByTag 只从「两位大写 ASCII
// + 上标标记」里认角标，而命名块模式产出的名字是 `🇭🇰 香港²`（国旗 + 空格 +
// 中文名 + 上标），国家码已经变成国旗码点、名字里没有任何 ASCII 字母。
// 于是四类角标（block/incon/con/noncf）全部丢失，所有节点并进 Countries。
//
// 这个缺陷长期没被发现，是因为 check/analysis_stats_test.go 的夹具全是旧形态
// （`🇹🇼TW²_1`），从未构造过块模式名。
//
// 修法不是去改 classifyByTag（那会把「从名字解析」这个纯函数契约弄脏），
// 而是让统计层接受结构化标签：检测结果的 Result.Country / Result.CountryCodeTag
// 本来就知道角标是什么，名里解析不出时就回退用它。
//
// 先能红验证：把 applyNodeToStats 里那段 tag 回退删掉，第一条子用例立刻失败
// （NonCF 为空、节点被计成 Countries 但四类角标一个都不加）。
func TestBlockModeCFTagStillClassified(t *testing.T) {
	// 块模式的典型形态：国家段是「国旗 + 空格 + 中文名」，角标只剩上标尾缀。
	// 结构与 check/check.go 的 buildNameFromBlocks + CountryDisplay 一致。
	const blockName = "🇭🇰 香港²_1|免费A"

	// 零值 tag：完全按老规矩从名字解析 —— 这正是块模式下改造前的行为。
	// 四类角标都应为空，这就是被修掉的缺陷形态（作为前提校验，证明缺陷存在）。
	legacy := newAnalysisStats()
	applyNodeToStats(legacy, blockName, "vless", 0, false, NodeTag{})
	if len(legacy.CFCon) != 0 || len(legacy.NonCF) != 0 ||
		len(legacy.CFIncon) != 0 || len(legacy.CFBlock) != 0 {
		t.Fatalf("前提校验失败：零值 tag 下不该认出角标，实际 CFCon=%v NonCF=%v CFIncon=%v CFBlock=%v",
			legacy.CFCon, legacy.NonCF, legacy.CFIncon, legacy.CFBlock)
	}

	// 带结构化 tag：检测结果知道角标是 HK²。
	// 注意 ²(U+00B2) 的语义是「独立 VPS / 非 CF」，归 NonCF 而不是 CFCon——
	// 这条映射的权威定义是 analysis_stats.go 里 classifyByTag 上方的注释。
	// CountryCodeTag 的真实形态见 check.go 的赋值，是「两位码 + 上标」。
	s := newAnalysisStats()
	applyNodeToStats(s, blockName, "vless", 0, false, NodeTag{Country: "HK", Tag: "HK²"})
	if s.NonCF["HK"] != 1 {
		t.Fatalf("块模式 + 结构化角标 HK² 应计入 NonCF[HK]=1，实际 NonCF=%v", s.NonCF)
	}
	if s.Countries["HK"] != 1 {
		t.Fatalf("同一节点必须同时计入 Countries[HK]=1，实际 Countries=%v", s.Countries)
	}
	if s.Total != 1 {
		t.Fatalf("Total 应为 1，实际 %d", s.Total)
	}

	// 不变式：sum(Countries) == Total 不得被回退逻辑破坏。
	sum := 0
	for _, v := range s.Countries {
		sum += v
	}
	if sum != s.Total {
		t.Fatalf("地区之和 %d != Total %d（回退逻辑破坏了既有不变式）", sum, s.Total)
	}
}

// 四类角标都要能通过结构化标签识别，不只是 noncf 一类。
func TestBlockModeAllFourCFCategories(t *testing.T) {
	cases := []struct {
		tag     string
		country string
		want    string
	}{
		// 标记符语义见 classifyByTag：⁻¹ block、⁰ incon、¹ con、² noncf。
		{"HK⁻¹", "HK", "block"},
		{"HK⁰", "HK", "incon"},
		{"SG¹", "SG", "con"},
		{"TW²", "TW", "noncf"},
	}
	for _, c := range cases {
		s := newAnalysisStats()
		// 用块模式形态的名字（无 ASCII 角标），确保走的是 tag 回退而非名字解析。
		applyNodeToStats(s, "某地 节点_1|X", "vless", 0, false,
			NodeTag{Country: c.country, Tag: c.tag})
		var got int
		switch c.want {
		case "block":
			got = s.CFBlock[c.country]
		case "incon":
			got = s.CFIncon[c.country]
		case "con":
			got = s.CFCon[c.country]
		case "noncf":
			got = s.NonCF[c.country]
		}
		if got != 1 {
			t.Fatalf("角标 %q 应计入 %s[%s]=1，实际 %d（CFBlock=%v CFIncon=%v CFCon=%v NonCF=%v）",
				c.tag, c.want, c.country, got, s.CFBlock, s.CFIncon, s.CFCon, s.NonCF)
		}
		if s.Countries[c.country] != 1 {
			t.Fatalf("角标 %q 必须同时计入 Countries[%s]=1，实际 %v", c.tag, c.country, s.Countries)
		}
		// 每个用例只应命中一类：四类互斥是既有契约，回退不得破坏它。
		if n := len(s.CFBlock) + len(s.CFIncon) + len(s.CFCon) + len(s.NonCF); n != 1 {
			t.Fatalf("角标 %q 命中 %d 类，四类互斥契约被破坏", c.tag, n)
		}
	}
}

// 名字里已有角标时，结构化 tag 不得盖掉它——复合角标只有名字能完整表达。
func TestNameTagWinsOverStructuredTag(t *testing.T) {
	// 复合角标：US¹-US⁰ 表示「CF 一致 + IP 不一致」，按优先级应取 incon(⁰)。
	// 若 tag 回退在这里抢先，会得到主状态 con，丢掉更该报的 ⁰。
	legacy := newAnalysisStats()
	applyNodeToStats(legacy, "🇺🇸US¹-US⁰_1|X", "vless", 0, false, NodeTag{})
	if legacy.CFIncon["US"] != 1 {
		t.Fatalf("前提校验失败：复合角标应从名字里认出 incon，实际 CFIncon=%v", legacy.CFIncon)
	}

	// 同时给出一个「主状态」的结构化 tag，名字里的结论必须优先。
	s := newAnalysisStats()
	applyNodeToStats(s, "🇺🇸US¹-US⁰_1|X", "vless", 0, false, NodeTag{Country: "US", Tag: "US¹"})
	if s.CFIncon["US"] != 1 {
		t.Fatalf("名字里的复合角标必须优先，实际 CFIncon=%v CFCon=%v", s.CFIncon, s.CFCon)
	}
	if s.CFCon["US"] != 0 {
		t.Fatalf("不得因 tag 回退而把 con 也加上，实际 CFCon=%v", s.CFCon)
	}
}

// 纯国家码（无上标）不得被强行归入四类角标，只用于补齐 Countries。
func TestPlainCountryTagOnlyFillsCountry(t *testing.T) {
	s := newAnalysisStats()
	applyNodeToStats(s, "某地 节点_1|X", "vless", 0, false, NodeTag{Country: "JP"})
	if s.Countries["JP"] != 1 {
		t.Fatalf("纯国家码应计入 Countries[JP]=1，实际 Countries=%v", s.Countries)
	}
	if n := len(s.CFBlock) + len(s.CFIncon) + len(s.CFCon) + len(s.NonCF); n != 0 {
		t.Fatalf("纯国家码没有角标，不得归入任何一类，实际命中 %d 类", n)
	}
}

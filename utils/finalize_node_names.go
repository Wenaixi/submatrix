package utils

import (
	"strconv"
	"strings"

	"github.com/Wenaixi/submatrix/config"
)

// ResolveIndexPlaceholders 把节点名里的 index 占位符换成真实序号。
//
// 【为什么序号要在这里填】
// check 层拼名字时不知道一个节点最终排第几（那取决于整组有多少个同形态节点，
// 且编号要在落盘前统一做）。所以 check 层只在 index 块所在位置留占位符，
// 由本函数按「占位符左侧基名」分组，组内从 1 递增填回去。
//
// 这修正了旧实现的核心 bug：序号原先被 RenameDuplicateNodes 追加到整串名字末尾，
// 于是 mtf 组 + 后缀「免费A」会产出 mtf|免费A-1，而用户把 index 块排在组名后面
// 时期望的是 mtf-1|免费A。
//
// 首个节点保留裸名、后续补 -1/-2 —— 与 RenameDuplicateNodes 的既有规则一致
// （utils/dedup.go 首次出现记 1，第二次从 1 起搜）。这样即使不走 index 块，
// 两种编号口径也一致。
func ResolveIndexPlaceholders(nodes []map[string]any, separator string) {
	// 调用方传入 grp.EffectiveSeparator()，默认与显式空串的区分已在那层完成；
	// 此处不得再把显式空串回落成默认 "|"，否则与 config 口径不一致。
	// 分组键必须取「占位符之前的基名」，而不是含占位符的原始串。
	//
	// 原实现拿含占位符的串做键，于是 `mtf\x00index\x00|机房` 与
	// `mtf\x00index\x00|住宅` 成了两个不同的键，各自从 1 重新计数 ——
	// 同一组里出现两个 `mtf-1`（一个带机房、一个带住宅）。
	//
	// 序号语义是「整组第几个节点」，与后面跟什么可变标签无关，
	// 所以键只保留占位符左侧的基名（此处为 mtf），右侧一律忽略。
	// 【S6 边界】键=占位符左侧；默认序 speed 在 index 右侧已连续（双路确认）。
	// 仅用户把可变块放 index 前时左侧含可变文本会重号——任务要求不破默认行为，
	// 故不改键逻辑，仅注释+测试断言该边界（见 TestIndexVariableBeforeIndexBoundary）。
	seen := make(map[string]int)
	for _, n := range nodes {
		name, _ := n["name"].(string)
		if !strings.Contains(name, config.NameIndexPlaceholder) {
			continue
		}
		left, _, _ := strings.Cut(name, config.NameIndexPlaceholder)
		key := left
		// 第一个节点：占位符换成空，并把两侧分隔符合并掉
		if seen[key] == 0 {
			seen[key] = 1
			n["name"] = stripIndexPlaceholder(name, "", separator)
			continue
		}
		// 后续节点：填入组内递增序号
		next := seen[key]
		seen[key] = next + 1
		n["name"] = stripIndexPlaceholder(name, strconv.Itoa(next), separator)
	}
}

// FinalizeNodeNames 先回填 index 占位符，再统一最终重名。
// 两步合成一次调用，产物落盘前的名字最终化只有这一个入口。
func FinalizeNodeNames(nodes []map[string]any, separator string) {
	ResolveIndexPlaceholders(nodes, separator)
	RenameDuplicateNodes(nodes)
}

// stripIndexPlaceholder 用 seq 替换名字里的全部占位符，并清理掉因此产生的脏分隔符。
//
// 占位符两侧通常会各有一个分隔符（`mtf|<idx>|免费A`）。替换成空时左右会粘成
// `mtf||免费A`，替换成序号时是 `mtf|1|免费A`——前者必须把两侧分隔符并成一个。
func stripIndexPlaceholder(name, seq, separator string) string {
	if seq == "" {
		// 裸名：占位符整段删掉，只清理「因删除而暴露」的拼接分隔符。
		//
		// 不能无条件 TrimPrefix/TrimSuffix：index 块是贴在上一段尾部的，
		// rawName 自带的首尾分隔符（如 "|HK"）属于节点名本身，
		// 不是拼接产物，裁掉就是改用户的节点名。
		return dropIndexPlaceholder(name, separator)
	}
	// 序号紧贴上一段，用短横线连接，与 RenameDuplicateNodes 的 -N 形态一致
	return strings.ReplaceAll(name, config.NameIndexPlaceholder, "-"+seq)
}

// dropIndexPlaceholder 删除全部 index 占位符，并按占位符的实际位置处理相邻分隔符：
//   - 占位符在开头：右侧多出的那一个分隔符是块间拼接符，裁掉一个；
//   - 占位符居中且左右各有一个分隔符：合并成一个。
//
// 占位符在结尾时左侧分隔符一律保留：check 层把占位符直接贴在上一段尾部
// （check.go 的 index 块，占位符前不插分隔符），该分隔符属于节点名本身
// （如 rawName 自带的 "HK|"），裁掉就是改用户的节点名。
// 其余位置的分隔符同样不动。
func dropIndexPlaceholder(name, separator string) string {
	ph := config.NameIndexPlaceholder
	for {
		i := strings.Index(name, ph)
		if i < 0 {
			return name
		}
		before, after := name[:i], name[i+len(ph):]
		atStart := i == 0
		atEnd := i+len(ph) == len(name)
		leftSep := separator != "" && strings.HasSuffix(before, separator)
		rightSep := separator != "" && strings.HasPrefix(after, separator)
		switch {
		case atStart && rightSep:
			after = strings.TrimPrefix(after, separator)
		case !atStart && !atEnd && leftSep && rightSep:
			after = strings.TrimPrefix(after, separator)
		}
		name = before + after
	}
}

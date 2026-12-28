package app

// 本文件处理「列表形态」的敏感配置项（当前只有 recipient-url）。
// 标量键的脱敏还原仍在 server.go 的 redactConfigSecrets / restoreRedactedSecrets。
//
// 为什么单独成文件：列表项的定位需要按缩进扫描，逻辑与行级正则完全不同，
// 混在 server.go 里会让两个函数都变难读。

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

// listSensitiveKeys 是「列表形态」的敏感键。
//
// 与 sensitiveConfigKeys 的区别：那些是标量键（`key: value` 一行搞定），
// 这些是 YAML 列表：
//
//	recipient-url:
//	  - 'ntfy://mytopic'
//	  - 'tgram://xxxxx/-1002149239223'
//
// 行级正则 `^(\s*key\s*:\s*)(.+)$` 只能匹配到 `recipient-url:` 那一行，
// 而它通常为空 —— 列表项因此**从未被脱敏**。
//
// 【修复 2026-12-04】这些 URL 本身就是凭据（ntfy topic、telegram bot token、
// bark key 都能直接发消息），与 api-key 同级，此前却以明文经 /api/config 下发。
var listSensitiveKeys = []string{
	"recipient-url",
}

// listItems 遍历某个列表键下方的所有项，对每一项调用 fn。
//
// 判定「哪些行属于该列表」只靠两条：缩进比键行更深，且以 "- " 开头。
// 缩进回到键级别（即遇到下一个同级键或更浅的行）即结束。
//
// 返回处理后的完整文本。fn 收到 (行下标, 缩进前缀, 去引号去注释后的值)，
// 返回替换后的整行文本（返回原行即不动）。
func mapListItems(content, key string, fn func(indent, value string) string) string {
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), key+":") {
			continue
		}
		baseIndent := leadingSpaces(lines[i])
		for j := i + 1; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j])
			if trimmed == "" {
				continue // 空行不终止列表（YAML 允许项之间有空行）
			}
			// 注释行不携带结构，必须跳过而不是当成列表结束：
			// 列表中间一行注释曾让后续项全部漏脱敏（凭据明文下发）。
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			// 不是列表项，或缩进比键行更浅 → 列表结束。
			// 判据是「更浅」而非「不更深」：YAML 允许列表项与键同缩进
			// （`key:` 下一行顶格的 `- item`），用 <= 会把整段漏掉。
			if !strings.HasPrefix(trimmed, "- ") || leadingSpaces(lines[j]) < baseIndent {
				break
			}
			indent := lines[j][:len(lines[j])-len(strings.TrimLeft(lines[j], " \t"))]
			raw := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			// 行尾 \r 不属于 YAML 内容，但整行重建时必须原样带回：
			// 否则 CRLF 配置里的列表项会被改写成裸 LF。
			cr := ""
			if strings.HasSuffix(lines[j], "\r") {
				cr = "\r"
			}
			out := fn(indent, unquoteYAMLItem(raw))
			if cr != "" && out != "" && !strings.HasSuffix(out, "\r") {
				out += cr
			}
			lines[j] = out
		}
	}
	return strings.Join(lines, "\n")
}

// unquoteYAMLItem 去掉列表项值的引号与行尾注释，并按 YAML 规则反转义。
//
// 只剥外层引号是不够的：单引号里的 '' 表示一个 '，双引号里的 \" / \\ 是转义序列。
// 不反转义会让「脱敏 → 还原」把凭据值静默改掉（反斜杠被当成字面量），
// 写回时也无法与 quoteYAMLItem 成对。
func unquoteYAMLItem(raw string) string {
	if raw == "" {
		return raw
	}
	switch raw[0] {
	case '\'':
		// 单引号标量：'' 是转义，其余第一个 ' 才是收尾引号（其后是注释或空白）。
		var b strings.Builder
		for i := 1; i < len(raw); i++ {
			if raw[i] != '\'' {
				b.WriteByte(raw[i])
				continue
			}
			if i+1 < len(raw) && raw[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			return b.String()
		}
		// 没有收尾引号：尽量返回已解析内容，不整段丢弃。
		return b.String()
	case '"':
		// 双引号标量交给 YAML 解析器：它认识 \" \\ \n \uXXXX 等全部转义，
		// 也认识引号之后的行尾注释。
		var v string
		if err := yaml.Unmarshal([]byte(raw), &v); err == nil {
			return v
		}
		return strings.Trim(raw, `"`)
	}
	if p := strings.Index(raw, " #"); p >= 0 {
		return strings.TrimSpace(raw[:p])
	}
	return raw
}

// quoteYAMLItem 把值编码成单行 YAML 单引号标量。
//
// 单引号内的 ' 必须双写为 ''，否则 `- 'a'b'` 不是合法 YAML：
// updateConfig 的 YAML 预检会拒绝整份配置，用户即使只改监听端口也保存不了。
func quoteYAMLItem(value string) string {
	if strings.ContainsAny(value, "\r\n") {
		// 换行放不进单行单引号标量：改用 YAML 双引号转义形态
		// （strconv.Quote 的 \n \r \t \" \\ \xXX \uXXXX 都在 YAML 转义集内）。
		return strconv.Quote(value)
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// leadingSpaces 返回行首空白长度（tab 按 1 计，仅用于缩进比较）。
func leadingSpaces(line string) int {
	n := 0
	for _, r := range line {
		if r == ' ' || r == '\t' {
			n++
			continue
		}
		break
	}
	return n
}

// redactListSecrets 把列表形态敏感键的每一项替换为占位符。
//
// 保留原缩进与引号风格：配置文本要能被 yaml.Unmarshal 解析，
// `- ***REDACTED***` 这类未加引号的值在 YAML 里合法，但为保持与用户
// 原始写法一致（且占位符含 * 前缀，YAML 里 * 是别名标记），一律加单引号。
func redactListSecrets(content string) string {
	for _, k := range listSensitiveKeys {
		content = mapListItems(content, k, func(indent, value string) string {
			if value == "" {
				return indent + "- ''" // 空值保持原样，不制造假密钥
			}
			return indent + "- '" + redactedPlaceholder + "'"
		})
	}
	return content
}

// restoreListSecrets 把提交内容里列表形态敏感键的占位符
// 按**出现顺序**逐一还原成磁盘上的真实值。
//
// 顺序对齐是这里的关键：同一列表里每一项都是不同的渠道凭据，
// 若像标量键那样「取第一处磁盘值套到所有占位符」，第 2 项起的
// 凭据会被静默替换成第 1 项的值 —— 通知会发到错误的地方，
// 而 UI 显示保存成功。
//
// 条目数不一致（增删了列表项）且提交里仍有占位符时返回错误：
// 占位符彼此完全一样，无法判断哪个对应哪个磁盘值。此前的做法是按位置
// 硬配：多出来的占位符越界后被**原样写回**，而 `- '***REDACTED***'`
// 是合法 YAML，预检不会拒绝，结果是磁盘上留下字面占位符、真实渠道
// 永久丢失；少一项时则把剩下的占位符配到错误的磁盘值。
// 宁可让保存失败并点名该键，也不能静默错配。
func restoreListSecrets(submitted, onDisk string) (string, error) {
	for _, k := range listSensitiveKeys {
		diskItems := collectListValues(onDisk, k)
		if len(diskItems) == 0 {
			continue
		}
		submittedItems := collectListValues(submitted, k)
		if len(submittedItems) != len(diskItems) {
			// 没有占位符 = 用户把所有项都改成了新值，不存在待还原的凭据。
			if containsRedactedPlaceholder(submittedItems) {
				return submitted, fmt.Errorf(
					"敏感列表 %q 的条目数与磁盘不一致（提交 %d 项，磁盘 %d 项），无法安全还原脱敏值；请保持条目数不变，或逐项填入真实值后再保存",
					k, len(submittedItems), len(diskItems))
			}
			continue
		}
		idx := 0
		submitted = mapListItems(submitted, k, func(indent, value string) string {
			// 无论用户是否编辑了这一项，都要推进 idx —— 位置对齐是按
			// **条目顺序**而非「占位符出现次序」。用户改了第 1 项，
			// 第 2 项对应的仍是磁盘第 2 项，idx 必须已经走过第 1 位。
			diskVal := diskItems[idx]
			idx++
			if value != redactedPlaceholder {
				return indent + "- " + quoteYAMLItem(value) // 用户填了新值，按用户的来
			}
			return indent + "- " + quoteYAMLItem(diskVal)
		})
	}
	return submitted, nil
}

// containsRedactedPlaceholder 判断列表项里是否有待还原的占位符。
func containsRedactedPlaceholder(values []string) bool {
	for _, v := range values {
		if v == redactedPlaceholder {
			return true
		}
	}
	return false
}

// collectListValues 按顺序取出某个列表键下所有项的真实值。
func collectListValues(content, key string) []string {
	var vals []string
	mapListItems(content, key, func(indent, value string) string {
		vals = append(vals, value)
		return ""
	})
	return vals
}

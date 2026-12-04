package app

// 本文件处理「列表形态」的敏感配置项（当前只有 recipient-url）。
// 标量键的脱敏还原仍在 server.go 的 redactConfigSecrets / restoreRedactedSecrets。
//
// 为什么单独成文件：列表项的定位需要按缩进扫描，逻辑与行级正则完全不同，
// 混在 server.go 里会让两个函数都变难读。

import "strings"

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
			// 不是列表项，或缩进不深于键行 → 列表结束
			if !strings.HasPrefix(trimmed, "- ") || leadingSpaces(lines[j]) <= baseIndent {
				break
			}
			indent := lines[j][:len(lines[j])-len(strings.TrimLeft(lines[j], " \t"))]
			raw := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			lines[j] = fn(indent, unquoteYAMLItem(raw))
		}
	}
	return strings.Join(lines, "\n")
}

// unquoteYAMLItem 去掉列表项值的引号与行尾注释。
func unquoteYAMLItem(raw string) string {
	if raw == "" {
		return raw
	}
	if q := raw[0]; q == '\'' || q == '"' {
		// 找配对引号：'...' 内不存在转义，\" 形态按最后一个配对引号截断
		if end := strings.LastIndex(raw[1:], string(q)); end >= 0 {
			return raw[1 : end+1]
		}
		return strings.Trim(raw, `"'`)
	}
	if p := strings.Index(raw, " #"); p >= 0 {
		return strings.TrimSpace(raw[:p])
	}
	return raw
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
func restoreListSecrets(submitted, onDisk string) string {
	for _, k := range listSensitiveKeys {
		diskItems := collectListValues(onDisk, k)
		if len(diskItems) == 0 {
			continue
		}
		idx := 0
		submitted = mapListItems(submitted, k, func(indent, value string) string {
			// 无论用户是否编辑了这一项，都要推进 idx —— 位置对齐是按
			// **条目顺序**而非「占位符出现次序」。用户改了第 1 项，
			// 第 2 项对应的仍是磁盘第 2 项，idx 必须已经走过第 1 位。
			if idx >= len(diskItems) {
				// 提交的项比磁盘多：没有对应磁盘值，原样保留
				return indent + "- '" + value + "'"
			}
			diskVal := diskItems[idx]
			idx++
			if value != redactedPlaceholder {
				return indent + "- '" + value + "'" // 用户填了新值，按用户的来
			}
			return indent + "- '" + diskVal + "'"
		})
	}
	return submitted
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


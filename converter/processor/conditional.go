package processor

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// evalCondition 评估单条条件表达式。
//
// 支持两种结构：
//
//	单条：{left: "name", op: "contains", right: "HK"}
//	组合：{logic: "and"|"or", children: [条件, 条件]}
//
// left 可以是节点字段名（name / type / server / port），也支持嵌套路径写法。
func evalCondition(p model.Proxy, args map[string]any) bool {
	if args == nil {
		return true
	}

	// 组合条件
	if logic, ok := args["logic"].(string); ok {
		children, _ := args["children"].([]any)
		if len(children) == 0 {
			return true
		}
		if strings.EqualFold(logic, "or") {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok && evalCondition(p, m) {
					return true
				}
			}
			return false
		}
		// 默认 and
		for _, child := range children {
			if m, ok := child.(map[string]any); ok && !evalCondition(p, m) {
				return false
			}
		}
		return true
	}

	left := fieldValue(p, argString(args, "left", "field", "key"))
	op := argString(args, "op", "operator")
	right := argString(args, "right", "value", "pattern")

	switch strings.ToLower(op) {
	case "contains":
		return strings.Contains(left, right)
	case "not-contains", "not_contains":
		return !strings.Contains(left, right)
	case "starts-with", "startswith":
		return strings.HasPrefix(left, right)
	case "ends-with", "endswith":
		return strings.HasSuffix(left, right)
	case "matches", "regex":
		re, err := regexp.Compile(right)
		if err != nil {
			return false
		}
		return re.MatchString(left)
	case "=", "==", "equal", "equals":
		return left == right
	case "!=", "not-equal", "not_equal":
		return left != right
	case ">", "gt":
		return numCompare(left, right) > 0
	case "<", "lt":
		return numCompare(left, right) < 0
	case ">=", "gte":
		return numCompare(left, right) >= 0
	case "<=", "lte":
		return numCompare(left, right) <= 0
	default:
		// 没有算子时按"非空即真"处理
		return left != ""
	}
}

// fieldValue 读取节点字段的字符串值。
func fieldValue(p model.Proxy, field string) string {
	switch strings.ToLower(field) {
	case "name":
		return p.Name()
	case "type":
		return p.Type()
	case "server", "host":
		return p.Server()
	case "port":
		return strconv.Itoa(p.Port())
	case "":
		// 没指定字段时默认看节点名
		return p.Name()
	default:
		if v := p.Get(field); v != nil {
			return toString(v)
		}
		return ""
	}
}

func numCompare(a, b string) int {
	if fa, err := strconv.ParseFloat(a, 64); err == nil {
		if fb, err := strconv.ParseFloat(b, 64); err == nil {
			switch {
			case fa > fb:
				return 1
			case fa < fb:
				return -1
			default:
				return 0
			}
		}
	}
	return strings.Compare(a, b)
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

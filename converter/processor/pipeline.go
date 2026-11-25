// Package processor 实现 Sub-Store 的节点处理算子管线。
//
// 官方把处理动作分成筛选类与操作类，按订阅配置的 process 数组顺序依次执行，
// 顺序会直接影响结果（比如先重命名再排序）。本包保持同样的语义。
//
// 关键兼容点：遇到未实现的算子，必须原样透传而不是报错。官方前端允许用户
// 配置任意算子，下游引擎不认识时若直接失败会让整条订阅链路中断。
package processor

import (
	"log/slog"

	"github.com/Wenaixi/submatrix/converter/model"
)

// Operator 是订阅配置里的一项处理动作。
type Operator struct {
	// Type 是算子类型名，与官方前端的写法完全一致，如 "Regex Filter"。
	Type string `json:"type"`
	// Args 是算子的参数对象，不同算子结构不同。
	Args map[string]any `json:"args"`
	// CustomName 是自定义标记，官方前端仅用于展示，但 subs-check 依赖它
	// 精确匹敌自己注入的覆写算子，因此必须完整保留。
	CustomName string `json:"customName"`
}

// RawOperator 是宽松形态的算子，用于从 JSON 里读取时保留全部原始字段。
// 因为官方算子对象里除 type/args/customName 外，还会带 disabled 等其它字段，
// 用结构化体读取会丢字段，反过来会让前端下次保存时覆盖掉这些设置。
type RawOperator map[string]any

// ParseOperators 把原始算子数组转成 Operator 列表，同时保留未知字段。
func ParseOperators(raw []any) []Operator {
	out := make([]Operator, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		op := Operator{}
		if s, ok := m["type"].(string); ok {
			op.Type = s
		}
		if a, ok := m["args"].(map[string]any); ok {
			op.Args = a
		}
		if s, ok := m["customName"].(string); ok {
			op.CustomName = s
		}
		out = append(out, op)
	}
	return out
}

// Run 依次执行算子序列，返回处理后的节点。
// 输入切片不会被改写：每个算子返回新切片，避免上游数据被意外污染。
func Run(ps []model.Proxy, ops []Operator) ([]model.Proxy, error) {
	out := ps
	for _, op := range ops {
		fn, ok := registry[op.Type]
		if !ok {
			// 未实现的算子透传，只记一条日志方便排查
			if op.Type != "" {
				slog.Debug("跳过未实现的算子", "type", op.Type)
			}
			continue
		}
		next, err := fn(out, op.Args)
		if err != nil {
			return nil, err
		}
		out = next
	}
	return out, nil
}

// registry 是算子类型名到实现函数的映射。
// 键名与官方 processors/index.js 的 name 字段保持一致，含大小写差异别名。
var registry map[string]func([]model.Proxy, map[string]any) ([]model.Proxy, error)

func init() {
	registry = map[string]func([]model.Proxy, map[string]any) ([]model.Proxy, error){
		"Regex Filter":                           regexFilter,
		"Regex Discard":                          regexDiscard,
		"Discard Regex":                          regexDiscard,
		"Type Filter":                            typeFilter,
		"Useless Filter":                         uselessFilter,
		"Region Filter":                          regionFilter,
		"Conditional Filter":                     conditionalFilter,
		"Regex Rename Operator":                  regexRename,
		"Regex Delete Operator":                  regexDelete,
		"Sort Operator":                          sortOperator,
		"Regex Sort Operator":                    regexSort,
		"Handle Duplicate Operator":              handleDuplicate,
		"Quick Setting Operator":                 quickSetting,
		"Flag Operator":                          flagOperator,
		"Resolve Domain Operator":                resolveDomainDefault,
		"Script Operator":                        scriptOperatorStub,
		"Add Proxies From Subscription Operator": addProxiesStub,
		"Script Filter":                          scriptFilterStub,
	}
}

// ScriptHandler 是脚本算子的外部实现。
// 用函数变量注入而不是直接 import script 包，避免 processor 与 script
// 之间形成循环依赖（script 包需要 model，processor 也需要 model）。
// 未注入时脚本算子按透传处理。
var ScriptHandler func(ps []model.Proxy, args map[string]any) ([]model.Proxy, error)

// 以下 stub 属于待实现能力。按"未实现即透传"策略实现，
// 保证 subs-check 注入的 Script Operator（mode: link）不会让链路报错。
func scriptOperatorStub(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	if ScriptHandler != nil {
		return ScriptHandler(ps, args)
	}
	slog.Debug("Script Operator 未挂载处理器，当前按透传处理")
	return ps, nil
}

func scriptFilterStub(ps []model.Proxy, _ map[string]any) ([]model.Proxy, error) {
	slog.Debug("Script Filter 属 P2 能力，当前按透传处理")
	return ps, nil
}

func addProxiesStub(ps []model.Proxy, _ map[string]any) ([]model.Proxy, error) {
	slog.Debug("Add Proxies 属 P1 能力，当前按透传处理")
	return ps, nil
}

// argString 读取字符串参数，兼容多个候选键名。
func argString(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// argBool 读取布尔参数，兼容字符串写法。
func argBool(args map[string]any, key string) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		return v == "1" || v == "true" || v == "TRUE" || v == "yes"
	case float64:
		return v != 0
	case int:
		return v != 0
	}
	return false
}

// argStrings 读取字符串数组参数，兼容逗号分隔的单字符串写法。
func argStrings(args map[string]any, keys ...string) []string {
	for _, k := range keys {
		switch v := args[k].(type) {
		case []any:
			out := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok {
					out = append(out, s)
				}
			}
			return out
		case []string:
			return v
		case string:
			if v == "" {
				return nil
			}
			return splitComma(v)
		}
	}
	return nil
}

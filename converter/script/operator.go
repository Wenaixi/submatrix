package script

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/dop251/goja"

	"github.com/Wenaixi/submatrix/converter/model"
)

// runWithBudget 在单脚本时间预算内执行代码。
// goja 没有内建超时：没有 Interrupt 时 while(true){} 会永久占住 goroutine，
// 所以两条脚本路径都必须走这里，而不是裸 RunString。
func (e *Engine) runWithBudget(code string) (goja.Value, error) {
	ctx, cancel := context.WithTimeout(context.Background(), scriptTimeout)
	defer cancel()
	return e.RunStringContext(ctx, code)
}

// Operator 把 Script Operator 的脚本作用到节点列表上。
//
// 还原官方 processors/index.js 的两种脚本形态：
//  1. 快捷脚本：脚本体直接操作 $server（每个节点执行一次）
//  2. 函数式脚本：脚本里定义了 operator(proxies, targetPlatform, context)，
//     整个数组一次性传入，返回值即结果数组
//
// 判定方式与官方一致：脚本里出现 function operator 定义就走函数式，
// 否则按快捷脚本逐节点执行。
//
// mode 参数说明：
//   - "link"：内容是覆写 YAML 的 URL，由 filegen 的 mihomo 分支处理，
//     不会进到节点处理管线，因此这里直接透传。
//   - 其它：内容是脚本代码本身。
func Operator(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	if args == nil {
		return ps, nil
	}

	// mode=link 是覆写链接形态，由 filegen 处理，这里不做二次处理
	if mode, _ := args["mode"].(string); mode == "link" {
		return ps, nil
	}

	code, _ := args["content"].(string)
	if code == "" {
		return ps, nil
	}

	// $arguments 来自算子的 args 里除 content/mode 外的自定义参数
	arguments := map[string]any{}
	for k, v := range args {
		if k == "content" || k == "mode" {
			continue
		}
		arguments[k] = v
	}

	if isFunctionForm(code) {
		return runFunctionForm(ps, code, arguments)
	}
	return runQuickForm(ps, code, arguments)
}

// isFunctionForm 判断脚本是否定义了函数式 operator。
func isFunctionForm(code string) bool {
	// 简单特征匹配即可：官方也依赖脚本里是否声明了 operator 函数
	for _, marker := range []string{
		"function operator", "operator=", "operator =", "async function operator",
	} {
		if contains(code, marker) {
			return true
		}
	}
	return false
}

func contains(s, sub string) bool {
	if len(sub) > len(s) {
		return false
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// runQuickForm 逐节点执行快捷脚本，脚本里用 $server 操作当前节点。
func runQuickForm(ps []model.Proxy, code string, arguments map[string]any) ([]model.Proxy, error) {
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		e := New()
		node := p.ToMap()
		if err := e.SetGlobal("$server", node); err != nil {
			return nil, fmt.Errorf("注入 $server 失败: %w", err)
		}
		// $options 在两种脚本形态都必须注入：官方给的是请求上下文对象，
		// 这里没有请求上下文可传，但至少要给空对象而不是 nil。
		// nil 在 goja 里是 JS null，脚本一读 $options._req 就抛 TypeError，
		// 被下面吞掉后节点原样保留，用户只看到「脚本没生效」。
		e.injectScriptGlobals(arguments, map[string]any{})

		if _, err := e.runWithBudget(code); err != nil {
			// 单个节点脚本出错不该让整条链路失败
			slog.Warn("快捷脚本执行失败，该节点按原样保留", "name", p.Name(), "err", err)
			out = append(out, p)
			continue
		}
		// 脚本可能整体替换了 $server，取回最新值
		if exported, err := e.GetGlobal("$server"); err == nil {
			if m, ok := exported.(map[string]any); ok {
				node = m
			}
		}
		out = append(out, model.Normalize(node))
	}
	return out, nil
}

// runFunctionForm 整个数组一次性传给 operator 函数。
func runFunctionForm(ps []model.Proxy, code string, arguments map[string]any) ([]model.Proxy, error) {
	e := New()

	nodes := make([]any, 0, len(ps))
	for _, p := range ps {
		nodes = append(nodes, p.ToMap())
	}
	if err := e.SetGlobal("proxies", nodes); err != nil {
		return nil, fmt.Errorf("注入 proxies 失败: %w", err)
	}
	e.injectScriptGlobals(arguments, map[string]any{})

	// 包装成统一调用：支持 operator 未声明时的容错。
	// 结果赋给全局 __result，再用 GetGlobal 走 JSON 往返导出，
	// 否则嵌套数组的修改在只读视图上取不回来。
	// 注意整个 IIFE 必须用括号包住才能作为赋值右值。
	wrapped := code + `
;__result = (function __substore_run(proxies, targetPlatform, context) {
    if (typeof operator === "function") {
        return operator(proxies, targetPlatform, context);
    }
    return proxies;
})(proxies, "mihomo", {});
`
	_ = e.SetGlobalRaw("__result", goja.Undefined())
	if _, err := e.runWithBudget(wrapped); err != nil {
		// 函数式脚本出错：整批按原样返回，不丢节点
		slog.Warn("函数式脚本执行失败，节点按原样保留", "err", err)
		return ps, nil
	}

	exported, err := e.GetGlobal("__result")
	if err != nil {
		slog.Warn("脚本返回值导出失败，节点按原样保留", "err", err)
		return ps, nil
	}
	arr, ok := exported.([]any)
	if !ok {
		slog.Warn("脚本返回值不是数组，节点按原样保留")
		return ps, nil
	}

	out := make([]model.Proxy, 0, len(arr))
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			out = append(out, model.Normalize(m))
		}
	}
	return out, nil
}

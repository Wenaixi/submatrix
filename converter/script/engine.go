// Package script 是 Sub-Store 脚本算子的 goja 实现。
//
// 【当前状态：未接入生产链路】
//
// 本包目前只被自身的 _test.go 引用（全仓 grep 确认），生产代码里
// save/multiformat.go 只 import converter/producer，没有调用这里的任何符号。
// 保留它是为了 2026-11-25 从 Sub-Store 移植时记录「官方脚本算子契约」的实现形态。
//
// 若要接入，必须注意：
//  1. Operator 的两条脚本路径已走 runWithBudget（context + Interrupt，默认 5s）；
//     裸 RunString 仍无默认超时，仅供测试直接调用，不要在新入口里用它跑用户脚本。
//  2. ProxyUtils.download 已加拨号期私网守卫；其余下载入口（downloadFile 等）
//     尚未实现，接线时一并补。
package script

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/dop251/goja"
)

// Engine 是 Sub-Store 脚本的执行引擎。
//
// 官方 Sub-Store 用 Node.js 跑脚本，这里用纯 Go 的 goja 还原。
// 与 Node 的差异（async / Buffer / 部分 Web API）是已知边界，
// 常见写法（同步脚本、$server 快捷脚本、operator 函数式脚本）都能覆盖。
type Engine struct {
	rt *goja.Runtime
}

// New 创建一个脚本引擎实例。
// 每次执行都新建实例，避免脚本间的状态互相污染。
func New() *Engine {
	e := &Engine{rt: goja.New()}
	// 官方脚本的调试输出与容错分支都依赖 console。
	// goja 默认没有这个全局对象，缺了它脚本会抛 ReferenceError 并中断，
	// 连「YAML 解析失败仍继续」的容错分支都会变成硬失败。
	_ = e.rt.Set("console", consoleObject())
	return e
}

// consoleObject 提供一个最小的 console 实现，输出走 slog。
//
// 只实现脚本里真实会用的几个方法。官方在 Node 下还有 warn/error 等，
// 这里都映射到 slog 对应级别，行为上够用。
func consoleObject() map[string]any {
	logFn := func(level slog.Level) func(...any) {
		return func(args ...any) {
			slog.Log(nil, level, formatConsoleArgs(args))
		}
	}
	return map[string]any{
		"log":   logFn(slog.LevelInfo),
		"info":  logFn(slog.LevelInfo),
		"warn":  logFn(slog.LevelWarn),
		"error": logFn(slog.LevelError),
		"debug": logFn(slog.LevelDebug),
	}
}

// formatConsoleArgs 按 JS 的 console.log 习惯拼接参数：空格分隔。
//
// 不用 fmt.Sprintln，因为它会在末尾加换行；且 JS 的 null/undefined
// 展示成 "null"/"undefined"，与 Go 的 "<nil>" 不同。
func formatConsoleArgs(args []any) string {
	out := ""
	for i, a := range args {
		if i > 0 {
			out += " "
		}
		if a == nil {
			out += "null"
			continue
		}
		out += fmt.Sprint(a)
	}
	return out
}

// SetGlobal 设置一个全局变量，供脚本访问。
//
// 必须走 JSON 往返把 Go 结构转成真正的 JS 对象，不能直接 Set。
// 实测证据：直接 Set 时 goja 暴露的是只读视图，
// 脚本里 push / unshift / splice 会静默失败（不报错、也不生效），
// 用户脚本看着执行成功，改动全丢了。ToValue 同样无效。
// JSON.parse 构造出来的是原生 JS 对象，数组操作才真正生效。
func (e *Engine) SetGlobal(name string, value any) error {
	rv, err := e.toJSValue(value)
	if err != nil {
		return err
	}
	return e.rt.Set(name, rv)
}

// toJSValue 把 Go 值转换成 goja 的原生 JS 值。
//
// 标量直接走 Set；map / slice 走 JSON 往返，保证可变。
// JSON 无法表达的 Go 类型（函数、channel 等）退回直接 Set，
// 这类值本来也不是脚本要改的数据。
func (e *Engine) toJSValue(value any) (any, error) {
	switch value.(type) {
	case map[string]any, []any, []string, []map[string]any:
		b, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("序列化注入值失败: %w", err)
		}
		rv, err := e.rt.RunString("JSON.parse(" + strconv.Quote(string(b)) + ")")
		if err != nil {
			return nil, fmt.Errorf("构造 JS 对象失败: %w", err)
		}
		return rv, nil
	default:
		return value, nil
	}
}

// SetGlobalRaw 直接设置全局变量，不走 JSON 往返。
// 用于注入函数（Go 函数无法 JSON 序列化）。
func (e *Engine) SetGlobalRaw(name string, value any) error {
	return e.rt.Set(name, value)
}

// GetGlobal 读取脚本执行后的全局变量，并把 JS 值转回 Go 结构。
//
// 脚本可能整体替换了这个变量，所以必须重新读；
// 导出时同样走 JSON 往返，保证嵌套数组的修改完整带回。
func (e *Engine) GetGlobal(name string) (any, error) {
	v := e.rt.Get(name)
	if v == nil || goja.IsUndefined(v) {
		return nil, nil
	}
	return e.exportValue(v)
}

// exportValue 把 goja 值导出成 Go 结构。
// 对象与数组走 JSON 往返，标量直接 Export。
func (e *Engine) exportValue(v goja.Value) (any, error) {
	switch v.ExportType() {
	case nil:
		return nil, nil
	}
	if _, ok := v.Export().(map[string]any); ok {
		s, err := e.jsonStringify(v)
		if err != nil {
			return v.Export(), nil
		}
		var out any
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			return v.Export(), nil
		}
		return out, nil
	}
	if _, ok := v.Export().([]any); ok {
		s, err := e.jsonStringify(v)
		if err != nil {
			return v.Export(), nil
		}
		var out any
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			return v.Export(), nil
		}
		return out, nil
	}
	return v.Export(), nil
}

// jsonStringify 在 goja 里调用 JSON.stringify，得到 JS 视角的准确快照。
func (e *Engine) jsonStringify(v goja.Value) (string, error) {
	rt := e.rt
	fn, ok := goja.AssertFunction(rt.Get("JSON").ToObject(rt).Get("stringify"))
	if !ok {
		return "", fmt.Errorf("JSON.stringify 不可用")
	}
	out, err := fn(goja.Undefined(), v)
	if err != nil {
		return "", err
	}
	return out.String(), nil
}

// RunString 执行一段脚本代码。
func (e *Engine) RunString(code string) (goja.Value, error) {
	// ponytail: 兼容旧签名默认无超时（仅测试在用）；接线前必须改走
	// RunStringContext 并配轮次预算，见包注释第 1 条。
	return e.RunStringContext(context.Background(), code)
}

// RunStringContext 带 context 的变体：ctx 取消时 Interrupt 中断执行。
// 预埋入口（saveconv-4，潜伏 fix-later 到接线时），生产未接线，不得据此声称已防护。
func (e *Engine) RunStringContext(ctx context.Context, code string) (goja.Value, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 默认单脚本 5s 上限仍须在接线时按轮次预算收紧；此处 Break 仅ctx路径。
	stop := context.AfterFunc(ctx, func() { e.rt.Interrupt("脚本超时或取消") })
	defer stop()
	v, err := e.rt.RunString(code)
	e.rt.ClearInterrupt()
	if err != nil {
		return nil, fmt.Errorf("脚本执行失败: %w", err)
	}
	return v, nil
}

// Runtime 暴露底层运行时，供需要精细控制的场景使用。
func (e *Engine) Runtime() *goja.Runtime {
	return e.rt
}

// defaultScriptTimeout 是单脚本执行的时间上限（5 秒）。
// 只在 Operator 走脚本时生效：goja 没有内建超时，没有 Interrupt 时
// while(true){} 会永久占住 goroutine。
const defaultScriptTimeout = 5 * time.Second

// scriptTimeout 可在测试里缩短，生产恒为 defaultScriptTimeout。
var scriptTimeout = defaultScriptTimeout

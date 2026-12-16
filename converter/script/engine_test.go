package script_test

import (
	"context"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/converter/script"
)

func TestRunSimpleScript(t *testing.T) {
	e := script.New()
	v, err := e.RunString(`1 + 2`)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if v.ToInteger() != 3 {
		t.Fatalf("结果 = %v, want 3", v)
	}
}

// 官方脚本最常见的形态：快捷脚本，直接操作 $server 这个节点对象。
//
// 注意取值方式：注入给 goja 的是 JSON 往返生成的副本，
// 脚本改完必须用 GetGlobal 取回，Go 侧的原 map 不会被原地修改。
// 这是刻意的——共享引用会让并发场景互相踩踏（见 store 包的深拷贝测试）。
func TestQuickScriptModifiesServer(t *testing.T) {
	e := script.New()

	// 注入一个节点对象，模拟官方快捷脚本的 $server
	node := map[string]any{"name": "HK-01", "type": "ss", "udp": false}
	if err := e.SetGlobal("$server", node); err != nil {
		t.Fatalf("注入失败: %v", err)
	}

	// 典型写法：改字段
	if _, err := e.RunString(`$server.udp = true; $server.name = $server.name + "-改"`); err != nil {
		t.Fatalf("执行失败: %v", err)
	}

	// 取回脚本改过的值
	got, err := e.GetGlobal("$server")
	if err != nil {
		t.Fatalf("取回 $server 失败: %v", err)
	}
	m, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("$server 类型 = %T, want map[string]any", got)
	}
	if m["udp"] != true {
		t.Fatalf("$server.udp = %v, want true", m["udp"])
	}
	if m["name"] != "HK-01-改" {
		t.Fatalf("$server.name = %v", m["name"])
	}

	// 原 map 必须保持原状（不共享引用）
	if node["udp"] != false || node["name"] != "HK-01" {
		t.Fatalf("原 map 被意外修改: %v（注入值必须是副本）", node)
	}
}

// 函数式脚本：operator(proxies, targetPlatform, context) 返回新数组。
func TestOperatorFunctionForm(t *testing.T) {
	e := script.New()

	proxies := []any{
		map[string]any{"name": "HK-01", "type": "ss"},
		map[string]any{"name": "US-01", "type": "ss"},
	}
	if err := e.SetGlobal("proxies", proxies); err != nil {
		t.Fatalf("注入失败: %v", err)
	}

	code := `
function operator(proxies, targetPlatform, context) {
    return proxies.filter(p => p.name.indexOf("HK") === 0)
}
var result = operator(proxies, "mihomo", {});
`
	if _, err := e.RunString(code); err != nil {
		t.Fatalf("执行失败: %v", err)
	}

	result, err := e.GetGlobal("result")
	if err != nil {
		t.Fatalf("取回 result 失败: %v", err)
	}
	arr, ok := result.([]any)
	if !ok {
		t.Fatalf("返回值不是数组: %T", result)
	}
	if len(arr) != 1 {
		t.Fatalf("过滤后数量 = %d, want 1", len(arr))
	}
}

// 脚本有异常时必须返回错误而不是 panic。
func TestScriptErrorReturnsError(t *testing.T) {
	e := script.New()
	_, err := e.RunString(`throw new Error("故意抛错")`)
	if err == nil {
		t.Fatal("脚本抛错时应返回 error")
	}
}

// 语法错误也要能被捕获。
func TestSyntaxErrorReturnsError(t *testing.T) {
	e := script.New()
	_, err := e.RunString(`function ( { `)
	if err == nil {
		t.Fatal("语法错误时应返回 error")
	}
}

// TestRunStringContextTimeout 锁定 saveconv-4 预埋：带 ctx 变体能中断死循环。
// 注：RunString 旧签名兼容无超时（仅测试在用），接线时必须改走此入口。
func TestRunStringContextTimeout(t *testing.T) {
	e := script.New()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.RunStringContext(ctx, `while(true){}`)
	if err == nil {
		t.Fatal("死循环应被 ctx 中断并返回错误")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("中断耗时过长: %v", elapsed)
	}
}

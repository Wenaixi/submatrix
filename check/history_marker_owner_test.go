package check

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

// TestHistoryMarkerProtocolSingleOwner 锁定来源标记只由 history_load.go 的 helper 处理。
// 为什么只能扫源码：搬运前后行为等价，行为断言区分不出标记读写是否仍散在 check.go；
// 只有 AST 归属能挡住 sanitize/scoreAndRecycle 再次直接接触协议键。
func TestHistoryMarkerProtocolSingleOwner(t *testing.T) {
	fset := token.NewFileSet()
	checkFile, err := parser.ParseFile(fset, "check.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 check.go 失败: %v", err)
	}

	wantFuncs := map[string]bool{
		"sanitizeInboundStateToken": false,
		"scoreAndRecycle":           false,
	}
	forbiddenIdents := map[string]bool{
		"trustedHistoryKey":     true,
		"historySourceKey":      true,
		"takeHistoryProvenance": true,
	}
	forbiddenStrings := map[string]bool{
		"_trusted_history": true,
		"_history_source":  true,
	}

	for _, decl := range checkFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if _, wanted := wantFuncs[fn.Name.Name]; !wanted {
			continue
		}
		wantFuncs[fn.Name.Name] = true
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.Ident:
				if forbiddenIdents[node.Name] {
					t.Errorf("%s 直接出现来源标记标识符 %s，应委托 history_load.go 的 helper", fn.Name.Name, node.Name)
				}
			case *ast.BasicLit:
				if node.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(node.Value)
				if err == nil && forbiddenStrings[s] {
					t.Errorf("%s 直接出现来源标记字面量 %q，应委托 history_load.go 的 helper", fn.Name.Name, s)
				}
			}
			return true
		})
	}
	for name, found := range wantFuncs {
		if !found {
			t.Errorf("check.go 未找到 %s，来源归属守卫无法生效", name)
		}
	}

	historyFile, err := parser.ParseFile(fset, "history_load.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 history_load.go 失败: %v", err)
	}
	defined := make(map[string]bool)
	for _, decl := range historyFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Body != nil {
			defined[fn.Name.Name] = true
		}
	}
	for _, name := range []string{"claimInboundHistory", "recordHistoryOutcome"} {
		if !defined[name] {
			t.Errorf("history_load.go 必须定义 %s", name)
		}
	}
}

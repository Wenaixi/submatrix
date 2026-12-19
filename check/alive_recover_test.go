package check

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// TestCheckAliveRecoversPanic 固化 checkAlive 的 panic 隔离（2026-12-01 加的）。
//
// 背景：checkAlive 内部调 platform.CheckAliveWithFallback → 底层 mihomo 的
// 协议实现，节点字段来自外部订阅源、不可信，解析超预期结构就会 panic。
// defer 是函数级的：隔离若写在 worker goroutine 顶层，panic 后该 goroutine
// 直接退出，后续 job 没人处理；收在 checkAlive 这一层，panic 只让这一个节点判死。
//
// 断言的是生产函数体本身，而不是在测试里复刻一份 recover：
// 删掉 defer、把 recover 分支里的 alive 赋值改成 := 遮蔽、或整个 defer 被移走，
// 本测试都会红。
func TestCheckAliveRecoversPanic(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "check.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 check.go: %v", err)
	}

	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if fd, ok := decl.(*ast.FuncDecl); ok && fd.Name.Name == "checkAlive" {
			fn = fd
			break
		}
	}
	if fn == nil {
		t.Fatal("check.go 中找不到 checkAlive")
	}

	// 必须是命名返回值 alive：defer 里改的正是调用方拿到的那个值。
	namedAlive := false
	if fn.Type.Results != nil {
		for _, res := range fn.Type.Results.List {
			for _, name := range res.Names {
				if name.Name == "alive" {
					namedAlive = true
				}
			}
		}
	}
	if !namedAlive {
		t.Error("checkAlive 必须保留命名返回值 alive（否则 defer 改不到返回值）")
	}

	hasRecover := false
	assignsFalse := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		deferStmt, ok := n.(*ast.DeferStmt)
		if !ok {
			return true
		}
		fnLit, ok := deferStmt.Call.Fun.(*ast.FuncLit)
		if !ok {
			return true
		}
		ast.Inspect(fnLit.Body, func(m ast.Node) bool {
			switch x := m.(type) {
			case *ast.CallExpr:
				if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "recover" {
					hasRecover = true
				}
			case *ast.AssignStmt:
				if len(x.Lhs) != 1 || len(x.Rhs) != 1 {
					return true
				}
				lhs, lok := x.Lhs[0].(*ast.Ident)
				rhs, rok := x.Rhs[0].(*ast.Ident)
				if lok && rok && lhs.Name == "alive" && rhs.Name == "false" {
					assignsFalse = true
				}
			}
			return true
		})
		return true
	})

	if !hasRecover {
		t.Error("checkAlive 的 defer 闭包内必须有 recover()")
	}
	if !assignsFalse {
		t.Error("checkAlive 的 recover 分支必须给命名返回值 alive 赋 false（:= 会遮蔽）")
	}
}

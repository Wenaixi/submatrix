package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"
)

// shareHTMLFields 是分享页三处允许内联 HTML 的字段。
// 它们都经 dangerouslySetInnerHTML 直达前端，任何拼接 / 变量中转 / 配置输入
// 都是 XSS 风险，必须锁死为常量来源。
var shareHTMLFields = map[string]bool{
	"HeaderIcon":  true,
	"Description": true,
	"ExtraHint":   true,
}

// 收集 share_handler.go / share_utils.go 中所有 SharePageData 字面量赋值，
// 校验 HeaderIcon/Description/ExtraHint 的来源：
//   - templateHTML("字面量") 调用
//   - templateHTML(svgXxx) 调用 / template.HTML(svgXxx) 调用，其中 svgXxx 是已声明的 const 字符串
//   - template.HTML / templateHTML 直接接收字符串字面量或已声明 svg 常量
//
// 其余形态（字符串拼接、fmt.Sprintf、变量、配置读取、函数返回值等）一律判红。
func TestSharePageHTMLFieldsAreConstantOnly(t *testing.T) {
	files := []string{"share_handler.go", "share_utils.go"}

	// 先收集已声明的 svg 字符串常量名（const 块中值是字符串字面量的标识符）。
	svgConsts := map[string]bool{}
	for _, name := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", name, err)
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, id := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if _, isStr := vs.Values[i].(*ast.BasicLit); isStr {
						svgConsts[id.Name] = true
					}
				}
			}
		}
	}

	// 字段名要真实存在于被检文件中，避免改名后测试静默假绿。
	seenFields := map[string]bool{}
	for _, name := range files {
		fset := token.NewFileSet()
		path := filepath.Join(".", name)
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			// 只关心 SharePageData 字面量（类型名匹配）
			sel, _ := lit.Type.(*ast.Ident)
			if sel == nil || sel.Name != "SharePageData" {
				// 也可能是 &SharePageData{...} 外层，内层仍是 CompositeLit
				return true
			}
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || !shareHTMLFields[key.Name] {
					continue
				}
				seenFields[key.Name] = true
				if !isAllowedConstantSource(kv.Value, svgConsts) {
					t.Errorf("%s:%s 字段 %s 来源不允许：%s（只允许 templateHTML/template.HTML 接收字面量或已声明 svg 常量）",
						name, fset.Position(kv.Pos()), key.Name, describeExpr(kv.Value))
				}
			}
			return true
		})
	}
	for field := range shareHTMLFields {
		if !seenFields[field] {
			t.Errorf("字段 %s 未在 share_handler.go/share_utils.go 中出现，门禁可能已失效", field)
		}
	}
}

// TestSharePageConstSourceClassifier 合成表达式夹具：白名单形态必绿，
// 拼接 / 配置读取 / 变量中转必红。用真实解析出的表达式喂分类器，
// 而不是在生产文件里植入字符串，夹具本身即门禁的红绿基线。
func TestSharePageConstSourceClassifier(t *testing.T) {
	const src = `package app
const svgShieldCheck = "<svg/>"
func f() {
	_ = SharePageData{HeaderIcon: templateHTML(svgShieldCheck)}
	_ = SharePageData{Description: templateHTML("字面量")}
	_ = SharePageData{ExtraHint: template.HTML(svgShieldCheck)}
	_ = SharePageData{HeaderIcon: templateHTML("a" + "b")}
	_ = SharePageData{Description: templateHTML(config.Foo)}
	_ = SharePageData{ExtraHint: templateHTML(someVar)}
	_ = SharePageData{HeaderIcon: template.HTML(unknownSVG)}
	_ = SharePageData{Description: fmt.Sprintf("x%s", y)}
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fixture.go", src, 0)
	if err != nil {
		t.Fatalf("解析夹具失败: %v", err)
	}
	svgConsts := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		gd, ok := n.(*ast.GenDecl)
		if ok && gd.Tok == token.CONST {
			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					for _, id := range vs.Names {
						svgConsts[id.Name] = true
					}
				}
			}
		}
		return true
	})
	var got []bool
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if id, ok := lit.Type.(*ast.Ident); !ok || id.Name != "SharePageData" {
			return true
		}
		for _, elt := range lit.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				got = append(got, isAllowedConstantSource(kv.Value, svgConsts))
			}
		}
		return true
	})
	want := []bool{true, true, true, false, false, false, false, false}
	if len(got) != len(want) {
		t.Fatalf("夹具解析数 %d != 期望 %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("夹具 #%d: got=%v want=%v（全部 %v）", i, got[i], want[i], got)
		}
	}
}

// isAllowedConstantSource 判断表达式是否为允许的常量来源。
func isAllowedConstantSource(expr ast.Expr, svgConsts map[string]bool) bool {
	switch e := expr.(type) {
	case *ast.CallExpr:
		// templateHTML(x) / template.HTML(x)：入参必须是字面量或已声明 svg 常量
		if !isTemplateHTMLCall(e) {
			return false
		}
		if len(e.Args) != 1 {
			return false
		}
		return isStringLitOrSVGConst(e.Args[0], svgConsts)
	case *ast.BasicLit:
		return e.Kind == token.STRING
	case *ast.Ident:
		return svgConsts[e.Name]
	default:
		return false
	}
}

func isTemplateHTMLCall(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name == "templateHTML"
	case *ast.SelectorExpr:
		if id, ok := fn.X.(*ast.Ident); ok && id.Name == "template" {
			return fn.Sel.Name == "HTML"
		}
	}
	return false
}

func isStringLitOrSVGConst(expr ast.Expr, svgConsts map[string]bool) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return e.Kind == token.STRING
	case *ast.Ident:
		return svgConsts[e.Name]
	default:
		return false
	}
}

func describeExpr(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.BinaryExpr:
		return "字符串拼接(" + e.Op.String() + ")"
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok {
			return "函数调用 " + id.Name + "()"
		}
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
			return "调用 " + sel.Sel.Name + "()"
		}
		return "函数调用"
	case *ast.Ident:
		return "标识符 " + e.Name
	case *ast.SelectorExpr:
		return "选择器 ." + e.Sel.Name
	case *ast.IndexExpr:
		return "下标表达式"
	default:
		return "表达式"
	}
}

package app

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// shareHTMLFields 登记 SharePageData 里允许内联 HTML 的字段。
// 它们都经 dangerouslySetInnerHTML 直达前端，任何拼接 / 变量中转 / 配置输入
// 都是 XSS 风险，必须锁死为常量来源。
//
// 登记不是可选的：测试会解析 SharePageData 声明的全部 template.HTML 字段，
// 新增字段却忘了登记时直接判红（见 unregisteredShareHTMLFields）。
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
	files := discoverSharePageFiles(t)

	// 每个文件只解析一次：const 的作用域判定按 *ast.Object 身份比对，
	// 两次解析会产生不同的对象指针，必然误判为遮蔽。
	type parsedFile struct {
		name string
		fset *token.FileSet
		f    *ast.File
	}
	var parsed []parsedFile
	var fileASTs []*ast.File
	consts := newConstSet()
	typeCtx := newPageTypeContext()
	for _, name := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", name, err)
		}
		parsed = append(parsed, parsedFile{name: name, fset: fset, f: f})
		fileASTs = append(fileASTs, f)
		collectStringConsts(f, consts)
		typeCtx.collectFile(f)
	}
	// range 变量的元素类型可能依赖另一个文件里的声明，必须等全部文件收集完再解析。
	typeCtx.resolveRanges()

	// SharePageData 声明的每个 template.HTML 字段都必须登记：字段清单从结构体
	// 解析而不是只看手工白名单，新增字段不登记（也就不会被上面逐字面量校验）即红。
	if len(shareHTMLFieldNames(fileASTs)) == 0 {
		t.Fatal("未解析到 SharePageData 的 template.HTML 字段，门禁可能已失效")
	}
	for _, field := range unregisteredShareHTMLFields(fileASTs, shareHTMLFields) {
		t.Errorf("SharePageData 的 template.HTML 字段 %s 未登记：确认它只接收常量 HTML 后加入 shareHTMLFields", field)
	}

	// 字段名要真实存在于被检文件中，避免改名后测试静默假绿。
	seenFields := map[string]bool{}
	for _, pf := range parsed {
		for _, diag := range inspectSharePageHTMLFields(pf.fset, pf.f, consts, seenFields, typeCtx) {
			t.Error(diag)
		}
	}
	for field := range shareHTMLFields {
		if !seenFields[field] {
			t.Errorf("字段 %s 未在 SharePageData 相关文件中出现，门禁可能已失效", field)
		}
	}
}

// discoverSharePageFiles 列出 app 包内所有非测试 Go 文件。
// 不按「是否含 SharePageData 子串」筛选：一个文件可能只经类型推断间接触达
// SharePageData（例如 pages[i].HeaderIcon = ...），按子串筛会静默漏掉。
func discoverSharePageFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读取 app 目录失败: %v", err)
	}
	required := map[string]bool{
		"share_handler.go": false,
		"share_utils.go":   false,
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, name)
		if _, ok := required[name]; ok {
			required[name] = true
		}
	}
	for name, found := range required {
		if !found {
			t.Fatalf("必需文件 %s 不存在，门禁可能已失效", name)
		}
	}
	sort.Strings(files)
	return files
}

// shareHTMLFieldNames 列出 SharePageData 中类型为 template.HTML 的全部字段。
// 从结构体声明解析而不是维护第二份手工清单：结构体加字段时这里自动跟上。
func shareHTMLFieldNames(files []*ast.File) []string {
	var names []string
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok || ts.Name.Name != "SharePageData" {
				return true
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok || st.Fields == nil {
				return false
			}
			for _, field := range st.Fields.List {
				if !isTemplateHTMLType(field.Type) {
					continue
				}
				for _, name := range field.Names {
					names = append(names, name.Name)
				}
			}
			return false
		})
	}
	return names
}

// isTemplateHTMLType 判断类型表达式是否为 template.HTML。
func isTemplateHTMLType(expr ast.Expr) bool {
	sel, ok := unwrapParenExpr(expr).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == "template" && sel.Sel.Name == "HTML"
}

// unregisteredShareHTMLFields 返回「是 template.HTML 但未登记进 registered」的字段。
func unregisteredShareHTMLFields(files []*ast.File, registered map[string]bool) []string {
	var out []string
	for _, name := range shareHTMLFieldNames(files) {
		if !registered[name] {
			out = append(out, name)
		}
	}
	return out
}

// constSet 按声明对象记录包级字符串常量，而不是只按名字：
// 局部同名变量/常量会遮蔽包级常量，按名字判定会把被遮蔽的值误认为白名单来源。
type constSet struct {
	byName map[string]bool
	objs   map[*ast.Object]bool
}

func newConstSet() *constSet {
	return &constSet{byName: map[string]bool{}, objs: map[*ast.Object]bool{}}
}

// contains 判断标识符是否指向已登记的包级常量。
// go/parser 只做单文件作用域解析，跨文件引用的 Obj 为 nil，此时按名字回退；
// 同文件内声明的标识符 Obj 非 nil，必须对象本身命中，遮蔽即判红。
func (s *constSet) contains(id *ast.Ident) bool {
	if id == nil {
		return false
	}
	if id.Obj != nil {
		return s.objs[id.Obj]
	}
	return s.byName[id.Name]
}

func (s *constSet) add(id *ast.Ident) {
	if id == nil {
		return
	}
	s.byName[id.Name] = true
	if id.Obj != nil {
		s.objs[id.Obj] = true
	}
}

// collectStringConsts 收集文件内所有值为字符串字面量的包级常量。
// 函数内局部常量不进白名单：它的值与包级同名常量无关。
func collectStringConsts(f *ast.File, out *constSet) {
	ast.Inspect(f, func(n ast.Node) bool {
		gd, ok := n.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			return true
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
				if id.Obj != nil && f.Scope.Objects[id.Name] != id.Obj {
					continue // 局部常量
				}
				if bl, ok := vs.Values[i].(*ast.BasicLit); ok && bl.Kind == token.STRING {
					out.add(id)
				}
			}
		}
		return true
	})
}

type typeInfo struct {
	name string
	ptr  bool
	// elem/key 是容器类型的元素/键类型（切片、数组、map）；非容器为 nil。
	elem *typeInfo
	key  *typeInfo
}

type pageTypeContext struct {
	structs map[string]map[string]typeInfo
	// structAST 保留结构体声明本身：省略类型的字段字面量（holder{data: {...}}）
	// 需要按键名取到字段的 AST 类型表达式才能继续递归。
	structAST map[string]*ast.StructType
	embedded  map[string][]typeInfo
	named     map[string]typeInfo
	funcs     map[string][]typeInfo
	methods   map[string]map[string][]typeInfo
	vars      map[string]typeInfo
	// ranges 记录 range 变量对象对应的元素类型；pendingRanges 延迟到全部文件
	// 收集完成后再解析（range 表达式可能是另一个文件里的函数返回值）。
	ranges        map[*ast.Object]typeInfo
	pendingRanges []*ast.RangeStmt
}

func newPageTypeContext() *pageTypeContext {
	return &pageTypeContext{
		structs:   map[string]map[string]typeInfo{},
		structAST: map[string]*ast.StructType{},
		embedded:  map[string][]typeInfo{},
		named:     map[string]typeInfo{},
		funcs:     map[string][]typeInfo{},
		methods:   map[string]map[string][]typeInfo{},
		vars:      map[string]typeInfo{},
		ranges:    map[*ast.Object]typeInfo{},
	}
}

// collectFile 收集同包结构体字段、单返回值函数与包级变量类型，供接收者类型推断使用。
func (c *pageTypeContext) collectFile(f *ast.File) {
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		if st, ok := ts.Type.(*ast.StructType); ok {
			c.structAST[ts.Name.Name] = st
			fields := map[string]typeInfo{}
			if st.Fields != nil {
				for _, field := range st.Fields.List {
					info := typeInfoFromTypeExpr(field.Type)
					if len(field.Names) == 0 {
						// 嵌入字段：字段名即类型名，选择器可提升访问其成员。
						c.embedded[ts.Name.Name] = append(c.embedded[ts.Name.Name], info)
						continue
					}
					for _, name := range field.Names {
						fields[name.Name] = info
					}
				}
			}
			c.structs[ts.Name.Name] = fields
			return true
		}
		// 命名类型 / 类型别名（含 `type Alias = SharePageData`）记录底层类型，
		// 判定时统一展开，否则别名写法会静默绕过门禁。
		c.named[ts.Name.Name] = typeInfoFromTypeExpr(ts.Type)
		return true
	})
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				info := typeInfo{}
				if vs.Type != nil {
					info = typeInfoFromTypeExpr(vs.Type)
				} else if len(vs.Names) == 1 && len(vs.Values) == 1 {
					info = inferExprType(vs.Values[0], c, map[*ast.Object]bool{})
				}
				for _, name := range vs.Names {
					c.vars[name.Name] = info
				}
			}
		case *ast.FuncDecl:
			results := funcResultTypes(d.Type.Results)
			if d.Recv == nil {
				if len(results) > 0 {
					c.funcs[d.Name.Name] = results
				}
				continue
			}
			recv := receiverTypeName(d.Recv)
			if recv == "" {
				continue
			}
			if c.methods[recv] == nil {
				c.methods[recv] = map[string][]typeInfo{}
			}
			c.methods[recv][d.Name.Name] = results
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if rs, ok := n.(*ast.RangeStmt); ok {
			c.pendingRanges = append(c.pendingRanges, rs)
		}
		return true
	})
}

// resolveRanges 在全部文件的声明收集完成后解析 range 变量：
// 值变量取容器元素类型，键盘量取 map 的键类型（切片/数组的键是 int，不追踪）。
func (c *pageTypeContext) resolveRanges() {
	for _, rs := range c.pendingRanges {
		if rs.Tok != token.DEFINE {
			continue
		}
		rangeType := inferExprType(rs.X, c, map[*ast.Object]bool{})
		pairs := []struct {
			expr ast.Expr
			info *typeInfo
		}{
			{rs.Key, rangeType.key},
			{rs.Value, rangeType.elem},
		}
		for _, pair := range pairs {
			if pair.info == nil {
				continue
			}
			id, ok := unwrapParenExpr(pair.expr).(*ast.Ident)
			if !ok || id.Obj == nil {
				continue
			}
			c.ranges[id.Obj] = *pair.info
		}
	}
	c.pendingRanges = nil
}

func unwrapParenExpr(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

func typeInfoFromTypeExpr(expr ast.Expr) typeInfo {
	expr = unwrapParenExpr(expr)
	switch e := expr.(type) {
	case *ast.StarExpr:
		t := typeInfoFromTypeExpr(e.X)
		if t.name != "" {
			t.ptr = true
		}
		return t
	case *ast.Ident:
		return typeInfo{name: e.Name}
	case *ast.SelectorExpr:
		return typeInfo{name: e.Sel.Name}
	case *ast.ArrayType:
		elem := typeInfoFromTypeExpr(e.Elt)
		return typeInfo{elem: &elem}
	case *ast.MapType:
		key := typeInfoFromTypeExpr(e.Key)
		elem := typeInfoFromTypeExpr(e.Value)
		return typeInfo{key: &key, elem: &elem}
	default:
		return typeInfo{}
	}
}

func (c *pageTypeContext) isSharePageType(expr ast.Expr) bool {
	expr = unwrapParenExpr(expr)
	switch e := expr.(type) {
	case *ast.StarExpr:
		return c.isSharePageType(e.X)
	case *ast.Ident:
		return c.resolve(typeInfo{name: e.Name}).name == "SharePageData"
	case *ast.SelectorExpr:
		return e.Sel.Name == "SharePageData"
	default:
		return false
	}
}

// resolve 沿 TypeSpec 链展开命名类型与别名：
// type Page SharePageData 与 type Alias = SharePageData 都归一到 SharePageData。
func (c *pageTypeContext) resolve(info typeInfo) typeInfo {
	seen := map[string]bool{}
	for info.name != "" && !seen[info.name] {
		next, ok := c.named[info.name]
		if !ok {
			break
		}
		seen[info.name] = true
		ptr := info.ptr || next.ptr
		info = next
		info.ptr = ptr
	}
	return info
}

// lookupField 按 Go 的字段提升语义查找：先看自身字段，再递归嵌入字段。
func (c *pageTypeContext) lookupField(typeName, field string, seen map[string]bool) (typeInfo, bool) {
	typeName = c.resolve(typeInfo{name: typeName}).name
	if typeName == "" || seen[typeName] {
		return typeInfo{}, false
	}
	seen[typeName] = true
	if fields, ok := c.structs[typeName]; ok {
		if ft, ok := fields[field]; ok {
			return ft, true
		}
	}
	for _, emb := range c.embedded[typeName] {
		if ft, ok := c.lookupField(emb.name, field, seen); ok {
			return ft, true
		}
	}
	return typeInfo{}, false
}

// fieldBelongsToSharePage 判定 selector 命中的字段最终是否来自 SharePageData：
// 接收者本身、命名类型/别名展开、嵌入字段提升三种路径都算命中。
func (c *pageTypeContext) fieldBelongsToSharePage(recv typeInfo, field string) bool {
	return c.ownerIsSharePage(c.resolve(recv).name, field, map[string]bool{})
}

func (c *pageTypeContext) ownerIsSharePage(typeName, field string, seen map[string]bool) bool {
	typeName = c.resolve(typeInfo{name: typeName}).name
	if typeName == "" || seen[typeName] {
		return false
	}
	if typeName == "SharePageData" {
		return true
	}
	seen[typeName] = true
	if fields, ok := c.structs[typeName]; ok {
		if _, ok := fields[field]; ok {
			return false // 直接字段属于其它结构体，不误报
		}
	}
	for _, emb := range c.embedded[typeName] {
		if c.ownerIsSharePage(emb.name, field, seen) {
			return true
		}
	}
	return false
}

func inferIdentType(id *ast.Ident, ctx *pageTypeContext, visiting map[*ast.Object]bool) typeInfo {
	if id == nil {
		return typeInfo{}
	}
	obj := id.Obj
	if obj == nil {
		if t, ok := ctx.vars[id.Name]; ok {
			return t
		}
		return typeInfo{}
	}
	if visiting[obj] {
		return typeInfo{}
	}
	visiting[obj] = true
	defer delete(visiting, obj)
	if t, ok := ctx.ranges[obj]; ok {
		return t
	}
	switch d := obj.Decl.(type) {
	case *ast.Field:
		return typeInfoFromTypeExpr(d.Type)
	case *ast.ValueSpec:
		if d.Type != nil {
			return typeInfoFromTypeExpr(d.Type)
		}
		for i, n := range d.Names {
			if n.Name != id.Name {
				continue
			}
			if len(d.Values) == len(d.Names) && i < len(d.Values) {
				return inferExprType(d.Values[i], ctx, visiting)
			}
			if len(d.Values) == 1 {
				return inferTupleElement(d.Values[0], i, ctx, visiting)
			}
		}
	case *ast.AssignStmt:
		for i, lhs := range d.Lhs {
			n, ok := unwrapParenExpr(lhs).(*ast.Ident)
			if !ok || n.Name != id.Name {
				continue
			}
			if len(d.Rhs) == len(d.Lhs) && i < len(d.Rhs) {
				return inferExprType(d.Rhs[i], ctx, visiting)
			}
			if len(d.Rhs) == 1 {
				return inferTupleElement(d.Rhs[0], i, ctx, visiting)
			}
		}
	}
	return typeInfo{}
}

func inferExprType(expr ast.Expr, ctx *pageTypeContext, visiting map[*ast.Object]bool) typeInfo {
	if expr == nil {
		return typeInfo{}
	}
	expr = unwrapParenExpr(expr)
	switch e := expr.(type) {
	case *ast.Ident:
		return inferIdentType(e, ctx, visiting)
	case *ast.StarExpr:
		t := inferExprType(e.X, ctx, visiting)
		t.ptr = false
		return t
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			t := inferExprType(e.X, ctx, visiting)
			if t.name != "" {
				t.ptr = true
			}
			return t
		}
	case *ast.CompositeLit:
		return typeInfoFromTypeExpr(e.Type)
	case *ast.IndexExpr:
		// pages[i] / m[k]：取容器的元素类型，让下标取出的 SharePageData 继续被追踪。
		if base := inferExprType(e.X, ctx, visiting); base.elem != nil {
			return *base.elem
		}
	case *ast.CallExpr:
		if ts := callResultTypes(e, ctx, visiting); len(ts) == 1 {
			return ts[0]
		}
	case *ast.SelectorExpr:
		base := ctx.resolve(inferExprType(e.X, ctx, visiting))
		if base.name != "" {
			if ft, ok := ctx.lookupField(base.name, e.Sel.Name, map[string]bool{}); ok {
				return ft
			}
		}
	}
	return typeInfo{}
}

// callResultTypes 返回调用的全部结果类型：普通函数按名登记，方法按接收者类型登记，
// new(T) 视为 *T。多返回值由 inferTupleElement 按下标取用。
func callResultTypes(call *ast.CallExpr, ctx *pageTypeContext, visiting map[*ast.Object]bool) []typeInfo {
	switch fn := unwrapParenExpr(call.Fun).(type) {
	case *ast.Ident:
		if fn.Name == "new" && len(call.Args) == 1 {
			t := typeInfoFromTypeExpr(call.Args[0])
			if t.name != "" {
				t.ptr = true
			}
			return []typeInfo{t}
		}
		return ctx.funcs[fn.Name]
	case *ast.SelectorExpr:
		recv := ctx.resolve(inferExprType(fn.X, ctx, visiting))
		if recv.name == "" {
			return nil
		}
		return ctx.methods[recv.name][fn.Sel.Name]
	}
	return nil
}

// inferTupleElement 取多返回值表达式的第 idx 个结果；非多值表达式只有 idx 0 有效。
func inferTupleElement(expr ast.Expr, idx int, ctx *pageTypeContext, visiting map[*ast.Object]bool) typeInfo {
	if call, ok := unwrapParenExpr(expr).(*ast.CallExpr); ok {
		if ts := callResultTypes(call, ctx, visiting); ts != nil {
			if idx < len(ts) {
				return ts[idx]
			}
			return typeInfo{}
		}
	}
	if idx != 0 {
		return typeInfo{}
	}
	return inferExprType(expr, ctx, visiting)
}

func funcResultTypes(results *ast.FieldList) []typeInfo {
	if results == nil {
		return nil
	}
	var out []typeInfo
	for _, field := range results.List {
		count := len(field.Names)
		if count == 0 {
			count = 1
		}
		for i := 0; i < count; i++ {
			out = append(out, typeInfoFromTypeExpr(field.Type))
		}
	}
	return out
}

func receiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	return typeInfoFromTypeExpr(recv.List[0].Type).name
}

// assignElidedCompositeTypes 传播容器元素/键值与结构体字段的期望类型，覆盖
// []SharePageData{{...}}、map[string]SharePageData{...}、[][]SharePageData{{{...}}}、
// holder{data: {...}} 等省略类型的嵌套复合字面量。
func assignElidedCompositeTypes(lit *ast.CompositeLit, fallback ast.Expr, out map[*ast.CompositeLit]ast.Expr, ctx *pageTypeContext) {
	if lit == nil {
		return
	}
	typ := lit.Type
	if typ == nil {
		if fallback == nil {
			return
		}
		out[lit] = fallback
		typ = fallback
	}
	typ = unwrapParenExpr(typ)
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = unwrapParenExpr(star.X)
	}
	// 命名结构体（holder）先展开到声明，字段类型才能按键名取到；
	// 命名/别名链（type Page SharePageData）同样经 resolve 归一。
	if id, ok := typ.(*ast.Ident); ok {
		if st, ok := ctx.structAST[ctx.resolve(typeInfo{name: id.Name}).name]; ok {
			typ = st
		}
	}
	switch t := typ.(type) {
	case *ast.ArrayType:
		for _, elt := range lit.Elts {
			expr := elt
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				expr = kv.Value
			}
			if child, ok := expr.(*ast.CompositeLit); ok {
				assignElidedCompositeTypes(child, t.Elt, out, ctx)
			}
		}
	case *ast.MapType:
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if child, ok := kv.Key.(*ast.CompositeLit); ok {
				assignElidedCompositeTypes(child, t.Key, out, ctx)
			}
			if child, ok := kv.Value.(*ast.CompositeLit); ok {
				assignElidedCompositeTypes(child, t.Value, out, ctx)
			}
		}
	case *ast.StructType:
		fields := map[string]ast.Expr{}
		if t.Fields != nil {
			for _, field := range t.Fields.List {
				for _, name := range field.Names {
					fields[name.Name] = field.Type
				}
			}
		}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			child, ok := kv.Value.(*ast.CompositeLit)
			if !ok {
				continue
			}
			if fieldType := fields[key.Name]; fieldType != nil {
				assignElidedCompositeTypes(child, fieldType, out, ctx)
			}
		}
	}
}

// inspectSharePageHTMLFields 校验 SharePageData 字段的全部写入形态：
// 带字段名的复合字面量（含省略类型的嵌套字面量）、后赋值 AssignStmt（仅接收者为
// SharePageData/指针，含 (*p)/(&d)）以及未命名字段字面量。
func inspectSharePageHTMLFields(fset *token.FileSet, f *ast.File, consts *constSet, seen map[string]bool, ctx *pageTypeContext) []string {
	var diags []string
	expectedLits := map[*ast.CompositeLit]ast.Expr{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CompositeLit:
			var expected ast.Expr
			if node.Type != nil {
				assignElidedCompositeTypes(node, nil, expectedLits, ctx)
				expected = node.Type
			} else {
				expected = expectedLits[node]
			}
			if !ctx.isSharePageType(expected) {
				return true
			}
			for _, elt := range node.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					diags = append(diags, fmt.Sprintf("%s SharePageData 必须使用带字段名的字面量",
						fset.Position(elt.Pos())))
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || !shareHTMLFields[key.Name] {
					continue
				}
				seen[key.Name] = true
				if !isAllowedConstantSource(kv.Value, consts) {
					diags = append(diags, fmt.Sprintf("%s 字段 %s 来源不允许：%s（只允许 templateHTML/template.HTML 接收字面量或已声明常量）",
						fset.Position(kv.Pos()), key.Name, describeExpr(kv.Value)))
				}
			}
		case *ast.AssignStmt:
			for i, lhs := range node.Lhs {
				sel, ok := lhs.(*ast.SelectorExpr)
				if !ok || !shareHTMLFields[sel.Sel.Name] {
					continue
				}
				// 接收者必须是 SharePageData（值/指针，含括号与解引用），
				// 避免误伤其它结构体的同名字段。
				recv := inferExprType(sel.X, ctx, map[*ast.Object]bool{})
				if !ctx.fieldBelongsToSharePage(recv, sel.Sel.Name) {
					continue
				}
				field := sel.Sel.Name
				seen[field] = true
				if node.Tok != token.ASSIGN {
					diags = append(diags, fmt.Sprintf("%s 字段 %s 不允许使用 %s 赋值",
						fset.Position(node.Pos()), field, node.Tok))
					continue
				}
				if len(node.Rhs) != len(node.Lhs) {
					diags = append(diags, fmt.Sprintf("%s 字段 %s 的赋值形式无法校验",
						fset.Position(node.Pos()), field))
					continue
				}
				if !isAllowedConstantSource(node.Rhs[i], consts) {
					diags = append(diags, fmt.Sprintf("%s 后赋值字段 %s 来源不允许：%s",
						fset.Position(node.Pos()), field, describeExpr(node.Rhs[i])))
				}
			}
		}
		return true
	})
	return diags
}

// TestSharePageReceiverTypeAndNestedLiteralClassifier 夹具覆盖：
//   - 其它结构体同名字段不误报（负例）；
//   - 省略类型的嵌套复合字面量必须检查（[]/map/二维切片，负例）；
//   - (*p)/(&d) 与 selector 接收者按类型识别（负例与正例）。
func TestSharePageReceiverTypeAndNestedLiteralClassifier(t *testing.T) {
	const otherOnly = `package app
type other struct {
	HeaderIcon  template.HTML
	Description template.HTML
	ExtraHint   template.HTML
}
func otherFields(o other) {
	o.HeaderIcon = templateHTML(config.Foo)
	o.Description = templateHTML(fmt.Sprintf("x%s", y))
	o.ExtraHint = templateHTML(someVar)
	var v other
	v.HeaderIcon = templateHTML("x" + "y")
}
`
	if diags, _ := analyzeFixtureSource(otherOnly); len(diags) != 0 {
		t.Fatalf("其它结构体同名字段不应报错，实际: %v", diags)
	}

	const safeSrc = `package app
type holder struct {
	data SharePageData
}
func safeNested(h holder) {
	_ = []SharePageData{{HeaderIcon: templateHTML("ok")}}
	_ = map[string]SharePageData{"k": {Description: templateHTML("ok")}}
	_ = [][]SharePageData{{{ExtraHint: templateHTML("ok")}}}
	p := &SharePageData{}
	(*p).HeaderIcon = templateHTML("ok")
	(&SharePageData{}).Description = templateHTML("ok")
	p.ExtraHint = templateHTML("ok")
	h.data.HeaderIcon = templateHTML("ok")
	_ = holder{data: {HeaderIcon: templateHTML("ok")}}
}
`
	if diags, _ := analyzeFixtureSource(safeSrc); len(diags) != 0 {
		t.Fatalf("安全嵌套/指针/接收者写法不应报错，实际: %v", diags)
	}

	const unsafeSrc = `package app
type holder struct {
	data SharePageData
}
func nested() {
	_ = []SharePageData{{HeaderIcon: templateHTML(config.Foo)}}
	_ = map[string]SharePageData{"k": {Description: templateHTML(config.Foo)}}
	_ = [][]SharePageData{{{ExtraHint: templateHTML(config.Foo)}}}
	_ = holder{data: {HeaderIcon: templateHTML(config.Foo)}}
}
func pointer() {
	p := &SharePageData{}
	(*p).HeaderIcon = templateHTML(config.Foo)
	(&SharePageData{}).Description = templateHTML(config.Foo)
	p.ExtraHint = templateHTML(config.Foo)
}
func selector(h holder) {
	h.data.HeaderIcon = templateHTML(config.Foo)
}
`
	diags, _ := analyzeFixtureSource(unsafeSrc)
	if len(diags) != 8 {
		t.Fatalf("嵌套/结构体字段/指针/selector 夹具应产生 8 条诊断，实际 %d 条: %v", len(diags), diags)
	}
	joined := strings.Join(diags, "\n")
	for _, want := range []string{
		"字段 HeaderIcon 来源不允许",
		"字段 Description 来源不允许",
		"字段 ExtraHint 来源不允许",
		"后赋值字段 HeaderIcon 来源不允许：函数调用 templateHTML()",
		"后赋值字段 Description 来源不允许：函数调用 templateHTML()",
		"后赋值字段 ExtraHint 来源不允许：函数调用 templateHTML()",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("诊断应包含 %q，实际:\n%s", want, joined)
		}
	}
}

// TestSharePageAssignmentAndIndirectionClassifier 夹具覆盖后赋值/变量中转/未命名字段，
// 证明非复合字面量构造与后赋值都会经过来源校验。
func TestSharePageAssignmentAndIndirectionClassifier(t *testing.T) {
	const safeSrc = `package app
const svgShieldCheck = "<svg/>"
func safe() {
	_ = SharePageData{HeaderIcon: templateHTML(svgShieldCheck), Description: template.HTML("ok"), ExtraHint: templateHTML("x")}
	var d SharePageData
	d.HeaderIcon = templateHTML("ok")
}
`
	if diags, _ := analyzeFixtureSource(safeSrc); len(diags) != 0 {
		t.Fatalf("安全来源不应报错，实际: %v", diags)
	}

	const unsafeSrc = `package app
import "fmt"
const svgShieldCheck = "<svg/>"
func a() {
	var d SharePageData
	d.HeaderIcon = templateHTML(config.Foo)
	d.Description = templateHTML("literal")
	d.ExtraHint = template.HTML(svgShieldCheck)
}
func b() {
	v := templateHTML(config.Foo)
	var d SharePageData
	d.HeaderIcon = v
}
func c() {
	v := templateHTML("literal")
	_ = SharePageData{Description: v}
}
func d() {
	_ = SharePageData{HeaderIcon: templateHTML("a" + "b")}
	_ = SharePageData{templateHTML("x")}
	_ = SharePageData{ExtraHint: template.HTML(unknownSVG)}
	_ = SharePageData{HeaderIcon: fmt.Sprintf("x%s", "y")}
}
`
	diags, _ := analyzeFixtureSource(unsafeSrc)
	if len(diags) != 7 {
		t.Fatalf("夹具应产生 7 条诊断，实际 %d 条: %v", len(diags), diags)
	}
	joined := strings.Join(diags, "\n")
	for _, want := range []string{
		"后赋值字段 HeaderIcon 来源不允许",
		"字段 Description 来源不允许：标识符 v",
		"字段 HeaderIcon 来源不允许：函数调用 templateHTML()",
		"SharePageData 必须使用带字段名的字面量",
		"字段 ExtraHint 来源不允许：调用 HTML()",
		"字段 HeaderIcon 来源不允许：调用 Sprintf()",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("诊断应包含 %q，实际:\n%s", want, joined)
		}
	}
}

// TestSharePageContainerAndScopeClassifier 覆盖三类曾绕过门禁的形态：
// 切片下标取值、range 变量、局部同名常量遮蔽。三者都必须判红。
func TestSharePageContainerAndScopeClassifier(t *testing.T) {
	const src = `package app
const svgShieldCheck = "<svg/>"
type holder struct {
	pages []SharePageData
}
func index(h holder, i int) {
	h.pages[i].HeaderIcon = templateHTML(config.Foo)
}
func rangeVar(h holder) {
	for _, p := range h.pages {
		p.Description = templateHTML(config.Foo)
	}
}
func shadow() {
	const svgShieldCheck = "<script>"
	_ = SharePageData{ExtraHint: templateHTML(svgShieldCheck)}
}
`
	diags, _ := analyzeFixtureSource(src)
	if len(diags) != 3 {
		t.Fatalf("下标/range/遮蔽三类应各产生 1 条诊断，实际 %d 条: %v", len(diags), diags)
	}
	joined := strings.Join(diags, "\n")
	for _, want := range []string{
		"后赋值字段 HeaderIcon 来源不允许",
		"后赋值字段 Description 来源不允许",
		"字段 ExtraHint 来源不允许",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("诊断应包含 %q，实际:\n%s", want, joined)
		}
	}
}

// TestSharePageNamedTypeMethodEmbedClassifier 覆盖五类曾绕过门禁的来源推断缺口：
// 命名类型、类型别名、带接收者的方法返回、多返回值、嵌入字段提升。
// 五种形态必须各判红一条；同一夹具里的常量来源对照必须保持绿。
func TestSharePageNamedTypeMethodEmbedClassifier(t *testing.T) {
	const src = `package app
type Page SharePageData
type Alias = SharePageData
type holder struct{}
func (h holder) page() SharePageData { return SharePageData{} }
func two() (SharePageData, int) { return SharePageData{}, 0 }
type wrapper struct {
	SharePageData
}
func named(p Page) {
	p.HeaderIcon = templateHTML(config.Foo)
}
func aliasLit() {
	_ = Alias{Description: templateHTML(config.Foo)}
}
func method(h holder) {
	h.page().HeaderIcon = templateHTML(config.Foo)
}
func multi() {
	p, _ := two()
	p.ExtraHint = templateHTML(config.Foo)
}
func embedded(w wrapper) {
	w.HeaderIcon = templateHTML(config.Foo)
}
func safe(p Alias, w wrapper) {
	p.HeaderIcon = templateHTML("ok")
	w.Description = templateHTML("ok")
}
`
	diags, _ := analyzeFixtureSource(src)
	if len(diags) != 5 {
		t.Fatalf("五类缺口应各产生 1 条诊断，实际 %d 条: %v", len(diags), diags)
	}
	joined := strings.Join(diags, "\n")
	for _, want := range []string{
		"后赋值字段 HeaderIcon 来源不允许",
		"字段 Description 来源不允许",
		"后赋值字段 ExtraHint 来源不允许",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("诊断应包含 %q，实际:\n%s", want, joined)
		}
	}
}

// TestSharePageHTMLFieldRegistryRejectsNewField 证明「新增 template.HTML 字段
// 未登记即红」真的在解析结构体，而不是只看手工白名单。
func TestSharePageHTMLFieldRegistryRejectsNewField(t *testing.T) {
	const src = `package app
import "html/template"
type SharePageData struct {
	HeaderIcon  template.HTML
	Description template.HTML
	ExtraHint   template.HTML
	Injected    template.HTML
	Plain       string
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fixture.go", src, 0)
	if err != nil {
		t.Fatalf("解析夹具失败: %v", err)
	}
	got := unregisteredShareHTMLFields([]*ast.File{f}, shareHTMLFields)
	if len(got) != 1 || got[0] != "Injected" {
		t.Fatalf("未登记的新 template.HTML 字段应恰好报 Injected，实际 %v", got)
	}
}

func analyzeFixtureSource(src string) ([]string, map[string]bool) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fixture.go", src, 0)
	if err != nil {
		return []string{"解析夹具失败: " + err.Error()}, map[string]bool{}
	}
	consts := newConstSet()
	collectStringConsts(f, consts)
	seen := map[string]bool{}
	ctx := newPageTypeContext()
	ctx.collectFile(f)
	ctx.resolveRanges()
	return inspectSharePageHTMLFields(fset, f, consts, seen, ctx), seen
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
	consts := newConstSet()
	ast.Inspect(f, func(n ast.Node) bool {
		gd, ok := n.(*ast.GenDecl)
		if ok && gd.Tok == token.CONST {
			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					for _, id := range vs.Names {
						consts.add(id)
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
				got = append(got, isAllowedConstantSource(kv.Value, consts))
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
func isAllowedConstantSource(expr ast.Expr, consts *constSet) bool {
	switch e := expr.(type) {
	case *ast.CallExpr:
		// templateHTML(x) / template.HTML(x)：入参必须是字面量或已声明 svg 常量
		if !isTemplateHTMLCall(e) {
			return false
		}
		if len(e.Args) != 1 {
			return false
		}
		return isStringLitOrSVGConst(e.Args[0], consts)
	case *ast.BasicLit:
		return e.Kind == token.STRING
	case *ast.Ident:
		return consts.contains(e)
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

func isStringLitOrSVGConst(expr ast.Expr, consts *constSet) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return e.Kind == token.STRING
	case *ast.Ident:
		return consts.contains(e)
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

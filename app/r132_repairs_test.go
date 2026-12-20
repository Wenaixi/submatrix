package app

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// r132FuncDecl 解析 Go 源文件并返回指定顶层函数/方法声明。
func r132FuncDecl(t *testing.T, filename, name string) *ast.FuncDecl {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s: %v", filename, err)
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return fd
		}
	}
	t.Fatalf("%s 中找不到函数 %s", filename, name)
	return nil
}

// r132HasCall 判断函数体内是否存在对 want 的真实调用（注释与字符串不算）。
func r132HasCall(fn *ast.FuncDecl, want string) bool {
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if ce, ok := n.(*ast.CallExpr); ok && r9ExprString(ce.Fun) == want {
			found = true
		}
		return true
	})
	return found
}

// R1-5：键缺失时 updatePortsInYAMLContent 必须追加端口键而非原样写回。
func TestUpdatePortsAppendsMissingKeys(t *testing.T) {
	content := "groups: []\n"
	out := updatePortsInYAMLContent(content, "18080", "18299")
	if got := readTopLevelPortValue(out, "listen-port"); got != "18080" {
		t.Fatalf("listen-port 缺失时应追加为 18080，实际 %q", got)
	}
	if got := readTopLevelPortValue(out, "sub-store-port"); got != "18299" {
		t.Fatalf("sub-store-port 缺失时应追加为 18299，实际 %q", got)
	}
}

// R1-5：已有键（含引号、IP 前缀、注释）时重读一致；空值键也应被填入。
func TestUpdatePortsReplacesAndReadsBack(t *testing.T) {
	cases := []string{
		"listen-port: ':8199' # 注释\nsub-store-port: ':8299'\n",
		"listen-port: 8199\nsub-store-port: 8299\n",
		"listen-port: 127.0.0.1:8199\nsub-store-port: 127.0.0.1:8299\n",
		"listen-port:\nsub-store-port:\n",
		"listen-port: \"8199\"\nsub-store-port: \"8299\"\n",
	}
	for _, c := range cases {
		out := updatePortsInYAMLContent(c, "18080", "18299")
		if got := readTopLevelPortValue(out, "listen-port"); got != "18080" {
			t.Fatalf("输入 %q 替换后 listen-port 应为 18080，实际 %q", c, got)
		}
		if got := readTopLevelPortValue(out, "sub-store-port"); got != "18299" {
			t.Fatalf("输入 %q 替换后 sub-store-port 应为 18299，实际 %q", c, got)
		}
	}
}

// R1-5：SetPorts 缺键配置落盘后端口生效（经重读断言）；写盘失败回滚内存。
func TestSetPortsMissingKeysWritesThrough(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("groups: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	origListen, origSub := config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort
	t.Cleanup(func() { config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = origListen, origSub })
	config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = ":8199", ":8299"

	app := New("", "", cfgPath)
	if err := app.SetPorts("18080", "18299"); err != nil {
		t.Fatalf("SetPorts 不应失败: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := readTopLevelPortValue(string(raw), "listen-port"); got != "18080" {
		t.Fatalf("落盘后 listen-port 应为 18080，实际 %q", got)
	}
	if config.GlobalConfig.ListenPort != "18080" {
		t.Fatalf("内存 ListenPort 应为 18080，实际 %q", config.GlobalConfig.ListenPort)
	}
}

// R1-5 CRLF：缺键追加必须跟随文件既有行尾——追加行带 \r、旧行 \r 不被剥、
// typed 重读端口正确（第 9 节 CRLF 陷阱：行尾混入单个 LF 会整行读不出值）。
func TestSetPortsMissingKeysCRLF(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	// CRLF 样本：首行带注释与 \r，端口键全部缺失（追加路径）。
	if err := os.WriteFile(cfgPath, []byte("# 配置\r\ngroups: []\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	origListen, origSub := config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort
	t.Cleanup(func() { config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = origListen, origSub })
	config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = ":8199", ":8299"

	app := New("", "", cfgPath)
	if err := app.SetPorts("18080", "18299"); err != nil {
		t.Fatalf("SetPorts(CRLF) 不应失败: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	// 追加行带 \r：两条新端口行都以 \r 结尾（文件跟随 CRLF，无单 LF 混入）。
	for _, key := range []string{"listen-port:", "sub-store-port:"} {
		found := false
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(strings.TrimSpace(strings.TrimSuffix(line, "\r")), key) {
				found = true
				if !strings.HasSuffix(line, "\r") {
					t.Fatalf("追加行 %q 缺行尾 \\r（CRLF 文件混入 LF）: %q", key, line)
				}
			}
		}
		if !found {
			t.Fatalf("追加后缺端口行 %q，实际内容 %q", key, text)
		}
	}
	// 旧行不被剥：原两行仍带 \r 原样在文件里。
	if !strings.Contains(text, "# 配置\r\n") || !strings.Contains(text, "groups: []\r\n") {
		t.Fatalf("旧行 \\r 被剥或内容丢失，实际 %q", text)
	}
	// typed 重读端口正确：解到 config.Config 副本断言两端口（与写前预检同口径）。
	typed := *config.OriginDefaultConfig
	if err := yaml.Unmarshal(raw, &typed); err != nil {
		t.Fatalf("CRLF 落盘内容 typed 解析失败: %v", err)
	}
	if typed.ListenPort != ":18080" || typed.SubStorePort != ":18299" {
		t.Fatalf("typed 重读端口错误：listen=%q sub=%q（期望 :18080/:18299）", typed.ListenPort, typed.SubStorePort)
	}
	if got := readTopLevelPortValue(text, "listen-port"); got != "18080" {
		t.Fatalf("readTopLevelPortValue listen-port 应为 18080，实际 %q", got)
	}
}

// R1-5 下划线键名：listen_port/sub_store_port 替换成功后回读必须一致、不回滚。
// 旧回读只认连字符键会误拒（安全但误报未写入）——此用例先红后绿钉住双形态。
func TestUpdatePortsUnderscoreKeysReadBack(t *testing.T) {
	cases := []string{
		"listen_port: ':8199'\nsub_store_port: ':8299'\n",
		"listen_port: 8199\nsub_store_port: 8299\n",
		"listen_port: 127.0.0.1:8199\nsub_store_port: 127.0.0.1:8299\n",
		"listen_port:\nsub_store_port:\n",
	}
	for _, c := range cases {
		out := updatePortsInYAMLContent(c, "18080", "18299")
		// 回读用规范连字符键查询，须命中下划线行（别名兼容）。
		if got := readTopLevelPortValue(out, "listen-port"); got != "18080" {
			t.Fatalf("下划线样本 %q：listen-port 回读应为 18080，实际 %q（输出 %q）", c, got, out)
		}
		if got := readTopLevelPortValue(out, "sub-store-port"); got != "18299" {
			t.Fatalf("下划线样本 %q：sub-store-port 回读应为 18299，实际 %q（输出 %q）", c, got, out)
		}
		// 反向用什么键名查都应一致（下划线查询命中连字符亦可，这里查下划线键名）。
		if got := readTopLevelPortValue(out, "listen_port"); got != "18080" {
			t.Fatalf("下划线样本 %q：listen_port 回读应为 18080，实际 %q", c, got)
		}
	}
}

// R1-5 下划线端到端：SetPorts 对下划线键配置不得误拒回滚（内存保持新值、磁盘为新值）。
func TestSetPortsUnderscoreKeysNotRolledBack(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("groups: []\nlisten_port: ':8199'\nsub_store_port: ':8299'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	origListen, origSub := config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort
	t.Cleanup(func() { config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = origListen, origSub })
	config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = ":8199", ":8299"

	app := New("", "", cfgPath)
	if err := app.SetPorts("18080", "18299"); err != nil {
		t.Fatalf("下划线键 SetPorts 不应误拒: %v", err)
	}
	if config.GlobalConfig.ListenPort != "18080" || config.GlobalConfig.SubStorePort != "18299" {
		t.Fatalf("SetPorts 后内存端口应为新值，实际 listen=%q sub=%q（被回读误拒回滚）", config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := readTopLevelPortValue(string(raw), "listen-port"); got != "18080" {
		t.Fatalf("落盘后回读 listen-port 应为 18080，实际 %q", got)
	}
}

// R1-5 CRLF（已有键替换）：CRLF 文件里替换已有端口行后行尾 \r 保留、重读一致。
func TestUpdatePortsCRLFKeepsCR(t *testing.T) {
	content := "listen-port: ':8199' # 注释\r\nsub-store-port: ':8299'\r\n"
	out := updatePortsInYAMLContent(content, "18080", "18299")
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		if !strings.HasSuffix(line, "\r") {
			t.Fatalf("替换后行尾 \\r 丢失: %q", line)
		}
	}
	if got := readTopLevelPortValue(out, "listen-port"); got != "18080" {
		t.Fatalf("CRLF 替换后 listen-port 应为 18080，实际 %q", got)
	}
	if got := readTopLevelPortValue(out, "sub-store-port"); got != "18299" {
		t.Fatalf("CRLF 替换后 sub-store-port 应为 18299，实际 %q", got)
	}
}

// R1-3：迁移写盘前留备份（backupConfigFile）且用 typed 副本校验。
func TestMigrateConfigBacksUpAndTypedProbes(t *testing.T) {
	src, err := os.ReadFile("config_migrate.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	// 必须是在 migrateConfig 链内的真实调用，
	// 挪到别的函数或只写在注释里都要红。
	inChain := r132HasCall(r132FuncDecl(t, "config_migrate.go", "migrateConfigLocked"), "backupConfigFile") ||
		r132HasCall(r132FuncDecl(t, "config_migrate.go", "migrateConfig"), "backupConfigFile")
	if !inChain {
		t.Fatal("迁移写前必须 backupConfigFile（须在 migrateConfig 链内真实调用）")
	}
	if !strings.Contains(body, "typed := *config.OriginDefaultConfig") {
		t.Fatal("迁移探针必须解到 config.Config 副本（typed）")
	}
	if strings.Contains(body, "var probe map[string]any") {
		t.Fatal("迁移探针不得再用 map[string]any")
	}
}

// R1-1 生产路径同构回归（子进程）：直走真实 triggerGroupCheck 入口
// （defer 闭包与生产同形）。触发点：子进程内先把 config.GlobalConfig
// 置 nil 再调入口——checkProxies 入口第一行读 GlobalConfig.PrintProgress必 panic（空指针解引用）。旧嵌套 defer 下 panic 穿透崩子进程、
// 标记永不出现；修复后入口闭包内 recover 兜住，checking 释放、
// 父进程见标记即证恢复生效。强闭包同构证据另由
// TestProbeRecoversPanicInClosureDefer（同形闭包+真 panic）承担。
func TestTriggerGroupCheckRecoversPanicSub(t *testing.T) {
	if os.Getenv("R132_PANIC_PROBE") != "1" {
		t.Skip("仅子进程模式触发")
	}
	saved := config.GlobalConfig
	config.GlobalConfig = nil
	defer func() { config.GlobalConfig = saved }()

	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.ctx = context.Background()
	_, _ = app.triggerGroupCheck("g")
	if app.checking.Load() {
		t.Fatal("panic 后 checking 必须释放")
	}
	// 存活证明（在恢复之后）：标记文件写出即证明进程未被 panic 穿透。
	if p := os.Getenv("R132_MARKER"); p != "" {
		if err := os.WriteFile(p, []byte("recovered"), 0o600); err != nil {
			t.Fatalf("写存活标记失败: %v", err)
		}
	}
}

// R1-1 生产路径同构回归（父进程）：起子进程跑真实入口，断言子进程
// 正常退出且存活标记存在。旧嵌套 defer 下子进程被 panic 穿透而死，必红。
func TestTriggerGroupCheckRecoversPanicProductionPath(t *testing.T) {
	if os.Getenv("R132_PANIC_PROBE") == "1" {
		t.Skip("子进程模式由 Sub 用例驱动")
	}
	check.CurrentStepName.Store("初始化")
	marker := filepath.Join(t.TempDir(), "marker.txt")
	cmd := exec.Command(os.Args[0], "-test.run=^TestTriggerGroupCheckRecoversPanicSub$", "-test.v")
	cmd.Env = append(os.Environ(), "R132_PANIC_PROBE=1", "R132_MARKER="+marker)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("子进程非正常退出（panic 穿透）：%v\n%s", err, out)
	}
	if _, serr := os.Stat(marker); serr != nil {
		t.Fatalf("存活标记缺失（恢复未生效）：%v\n%s", serr, out)
	}
}

// U2：Shutdown 完成时取消兜底——app 侧注册 CancelExitTimer 半边。
// 必须在 Run 的 defer 段真实调用：普通语句、挪到别处或注释提及都要红。
func TestShutdownCancelsExitTimer(t *testing.T) {
	run := r132FuncDecl(t, "app.go", "Run")
	found := false
	ast.Inspect(run.Body, func(n ast.Node) bool {
		ds, ok := n.(*ast.DeferStmt)
		if !ok {
			return true
		}
		ast.Inspect(ds.Call, func(m ast.Node) bool {
			if ce, ok := m.(*ast.CallExpr); ok && r9ExprString(ce.Fun) == "utils.CancelExitTimer" {
				found = true
			}
			return true
		})
		return true
	})
	if !found {
		t.Fatal("Run 的 defer 段必须取消兜底定时器")
	}
}

// TestReplaceLinePortNumKeepsInlineComment 固化 app-core-3：
// 回退分支（冒号后是空格、空值、带引号的值等）也必须保留行内注释，
// 与主正则分支同口径。修复前注释被 stripInlineComment 剥掉后不再接回。
func TestReplaceLinePortNumKeepsInlineComment(t *testing.T) {
	cases := []struct{ in, want string }{
		{"listen-port: 8199 # 备注", "listen-port: 18080 # 备注"},
		{"listen-port: \"8199\" # 备注", "listen-port: \"18080\" # 备注"},
		{"listen-port: # 备注", "listen-port: ':18080' # 备注"},
	}
	for _, c := range cases {
		if got := replaceLinePortNum(c.in, "18080"); got != c.want {
			t.Errorf("replaceLinePortNum(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// 反例保护：非端口值不得被改写，原行（含注释）原样返回。
	if got := replaceLinePortNum("listen-port: abc # 备注", "18080"); got != "listen-port: abc # 备注" {
		t.Errorf("非端口值被改写: %q", got)
	}
}

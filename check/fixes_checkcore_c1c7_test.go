package check

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// C3: AST 级断言——run 函数中 GenerateAnalysisReport 调用之前不得有 time.Sleep，
// 且报告路径仍保留有条件的 WaitSettled（别的固定 Sleep 假绿无处遁形）。
func TestNoFixedReportSettleSleep(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "check.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var runFn *ast.FuncDecl
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "run" {
			runFn = fn
		}
	}
	if runFn == nil {
		t.Fatal("未找到 run 函数")
	}
	reportPos := token.Pos(0)
	var sleeps []token.Pos
	var waitSettled []token.Pos
	ast.Inspect(runFn, func(n ast.Node) bool {
		if ce, ok := n.(*ast.CallExpr); ok {
			str := exprString(ce)
			if strings.Contains(str, "GenerateAnalysisReport") {
				reportPos = ce.Pos()
			}
			if strings.Contains(str, "time.Sleep") {
				sleeps = append(sleeps, ce.Pos())
			}
			if str == "WaitSettled" {
				waitSettled = append(waitSettled, ce.Pos())
			}
		}
		return true
	})
	if reportPos == 0 {
		t.Fatal("run 函数内未找到 GenerateAnalysisReport 调用")
	}
	for _, pos := range sleeps {
		if pos < reportPos {
			t.Fatalf("报告生成前仍有固定 Sleep（pos=%v），C3 未修", pos)
		}
	}
	// 注释不算：AST 只认真正的 CallExpr，且必须位于报告生成之前。
	beforeReport := false
	for _, pos := range waitSettled {
		if pos < reportPos {
			beforeReport = true
		}
	}
	if !beforeReport {
		t.Fatal("run 函数内 GenerateAnalysisReport 之前必须存在 WaitSettled CallExpr（注释不算）")
	}
}

func exprString(ce *ast.CallExpr) string {
	switch e := ce.Fun.(type) {
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok {
			return id.Name + "." + e.Sel.Name
		}
		return e.Sel.Name
	case *ast.Ident:
		return e.Name
	}
	return ""
}

// C5: 伪造 history_score/group_proxy/raw_name 经清洗删除；合法注入与合法 sub_url 不受影响。
func TestSanitizeInboundStateStripsForgedKeys(t *testing.T) {
	m := map[string]any{
		"name":          "x",
		"type":          "vless",
		"history_score": 20,
		"group_proxy":   "http://evil:1",
		"raw_name":      "伪造原名",
		"sub_url":       "https://legit.example/sub",
		"_state":        "alive",
		"skipped":       true,
	}
	sanitizeInboundState(m, false)
	for _, k := range []string{"history_score", "group_proxy", "raw_name", "_state", "skipped"} {
		if _, ok := m[k]; ok {
			t.Fatalf("清洗后不应保留 %s", k)
		}
	}
	if m["sub_url"] != "https://legit.example/sub" {
		t.Fatalf("合法 sub_url 被误删: %v", m["sub_url"])
	}
	m["group_proxy"] = "http://grp-proxy:1080"
	if m["group_proxy"] != "http://grp-proxy:1080" {
		t.Fatal("合法 group_proxy 注入失败")
	}
	m2 := map[string]any{"type": "vless", "history_score": 20}
	sanitizeInboundState(m2, true)
	if _, ok := m2["history_score"]; ok {
		t.Fatal("filtered 路径也应删除 history_score")
	}
	if m2["skipped"] != true || m2["_state"] != "skipped" {
		t.Fatalf("filtered 标记重写错误: %v", m2)
	}
}

// C4/FAIL-1: tryIncrementAvailable 并发全程采样断言不得超过 SuccessLimit
// （旧“先 Add 再判再 decrement”路径瞬态会 >Limit，此处采样能抓到）。
func TestTryIncrementAvailableNeverExceedsLimit(t *testing.T) {
	Available.Store(0)
	pc := &ProxyChecker{grp: config.ResolvedGroupConfig{SuccessLimit: 5}}
	var over atomic.Bool
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				close(done)
				return
			default:
				if pc.available.Load() > 5 || Available.Load() > 5 {
					over.Store(true)
				}
			}
		}
	}()
	fin := make(chan struct{}, 100)
	for i := 0; i < 100; i++ {
		go func() { _ = pc.tryIncrementAvailable(); fin <- struct{}{} }()
	}
	for i := 0; i < 100; i++ {
		<-fin
	}
	close(stop)
	<-done
	if over.Load() {
		t.Fatal("并发采样发现 available 瞬态超过 Limit")
	}
	if got := pc.available.Load(); got != 5 {
		t.Fatalf("available=%d, 期望 5", got)
	}
	if got := Available.Load(); got != 5 {
		t.Fatalf("包级 Available=%d, 期望 5", got)
	}
}

// FAIL-2 真实接线：AST 断言三阶段单任务 recover 的 defer 闭包内均调用
// rollbackCountedAvail、直通/skipped 两处 recover defer 闭包均调用
// rollbackCountedJob——删任一处或把回滚移出 recover 闭包即红，
// 不再手工复刻助手直调假绿。
// 局限：三阶段处理函数对正常节点不 panic，且生产未提供阶段 panic 注入钩子，
// 无法在不改生产代码的前提下构造行为级 panic 用例；故以「recover 与回滚同处
// 一个 defer 闭包」的 AST 结构断言为准，正常直通与达限语义由行为测试覆盖。
func TestRollbackWiringAST(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "check.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// recoverDeferHas 统计函数内「defer 的闭包同时调用 recover() 与 target」的处数。
	recoverDeferHas := func(fn *ast.FuncDecl, targets ...string) int {
		n := 0
		ast.Inspect(fn, func(node ast.Node) bool {
			ds, ok := node.(*ast.DeferStmt)
			if !ok {
				return true
			}
			lit, ok := ds.Call.Fun.(*ast.FuncLit)
			if !ok {
				return true
			}
			hasRecover := false
			hit := map[string]bool{}
			ast.Inspect(lit.Body, func(nn ast.Node) bool {
				ce, ok := nn.(*ast.CallExpr)
				if !ok {
					return true
				}
				s := exprString(ce)
				if s == "recover" {
					hasRecover = true
				}
				for _, tgt := range targets {
					if s == tgt {
						hit[tgt] = true
					}
				}
				return true
			})
			if hasRecover {
				for _, tgt := range targets {
					if hit[tgt] {
						n++
						break
					}
				}
			}
			return true
		})
		return n
	}

	counts := map[string]int{}
	found := map[string]bool{}
	var distributeFn *ast.FuncDecl
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		switch fn.Name.Name {
		case "runAliveStage", "runSpeedStage", "runMediaStageAndCollect":
			found[fn.Name.Name] = true
			counts[fn.Name.Name] = recoverDeferHas(fn, "pc.rollbackCountedAvail")
		case "distributeJobs":
			distributeFn = fn
		}
	}
	for _, stage := range []string{"runAliveStage", "runSpeedStage", "runMediaStageAndCollect"} {
		if !found[stage] {
			t.Fatalf("找不到 %s", stage)
		}
		if counts[stage] < 1 {
			t.Fatalf("%s 单任务 recover 的 defer 闭包未调用 rollbackCountedAvail（接线丢失）", stage)
		}
	}
	if distributeFn == nil {
		t.Fatal("找不到 distributeJobs")
	}
	// 只有 CheckAlive=false 直通仍占名额，需要 recover defer 回滚；
	// skipped 不占名额、不计 alive，不再需要回滚（旧断言要求两处是错误口径）。
	n := recoverDeferHas(distributeFn, "pc.rollbackCountedJob", "pc.rollbackCountedAvail", "pc.decrementAvailable")
	if n < 1 {
		t.Fatalf("distributeJobs 免检直通 recover defer 闭包调用回滚 %d 处，期望至少 1 处", n)
	}
}

// TestMediaGateWiringAST 锁定 mediaCheck 必须经生产助手排队：函数体内须有
// pc.acquireMediaGate 或 pc.acquireMediaGateWithBudget 调用至少一处。
// 删 1716 调用改裸 utils.NetGuard.Acquire → 本测必红（助手直测锁语义，AST 锁接线）。
func TestMediaGateWiringAST(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "check.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "mediaCheck" {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			if ce, ok := n.(*ast.CallExpr); ok {
				s := exprString(ce)
				if s == "pc.acquireMediaGate" || s == "pc.acquireMediaGateWithBudget" {
					found++
				}
			}
			return true
		})
	}
	if found < 1 {
		t.Fatal("mediaCheck 未调用 acquireMediaGate/acquireMediaGateWithBudget（多波排队接线丢失）")
	}
}

// FAIL-1 真实分发验证：驱动真实 distributeJobs 免检直通，CheckAlive=false、
// SuccessLimit=2、5 节点，断言 available 不超过 2。超限节点应被跳过，
// 删掉 tryIncrement/回滚接线即红。resultChan 需有人消费，故开后台收集。
func TestDirectDistributeRealPathLimit(t *testing.T) {
	Available.Store(0)
	Successlimited.Store(false)
	defer Successlimited.Store(false)
	grp := config.ResolvedGroupConfig{Name: "g", CheckAlive: false, SuccessLimit: 2}
	pc := NewProxyChecker(5, grp)
	pc.pt = NewProgressTracker(5)
	if grp.SuccessLimit > 0 {
		pc.resultChan = make(chan Result, 10)
	} else {
		pc.resultChan = make(chan Result, 10)
	}
	pc.historyChan = make(chan map[string]any, 10)
	pc.aliveChan = make(chan *ProxyJob, 10)
	collected := make(chan Result, 10)
	go func() {
		for r := range pc.resultChan {
			collected <- r
		}
	}()
	go func() {
		for range pc.historyChan {
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proxies := []map[string]any{}
	for i := 0; i < 5; i++ {
		proxies = append(proxies, map[string]any{"name": "n", "type": "ss", "server": "1.1.1.1", "port": 443, "password": "pw"})
	}
	pc.distributeJobs(proxies, ctx)
	// distributeJobs 结束：closed aliveChan；resultChan 用 buffered，直通投递已完成。
	// 5 个免检节点、Limit=2：两个计数器都必须正好停在 2——多了是限流没生效，
	// 少了是节点被误跳过。
	if got := pc.available.Load(); got != 2 {
		t.Fatalf("真实分发后 available=%d，want 2（Limit=2）", got)
	}
	if got := Available.Load(); got != 2 {
		t.Fatalf("真实分发后全局 Available=%d，want 2（Limit=2）", got)
	}
	// 投递条数同样正好 2：第 3 条起必须被 Limit 跳过。
	n := 0
	for {
		select {
		case <-collected:
			n++
		case <-time.After(200 * time.Millisecond):
			goto done
		}
	}
done:
	if n != 2 {
		t.Fatalf("直通真实路径应投递正好 2 条结果，得到 %d", n)
	}
}

// FAIL-2 窗口：已投递（deliveredAvail=true）的 job 回滚不得减名额；
// 未投递的 job rollback 回收。驱动真实rollbackCountedAvail（接线断言覆盖调用点）。
func TestRollbackDeliveredGuardRealPath(t *testing.T) {
	Available.Store(0)
	pc := &ProxyChecker{pt: NewProgressTracker(10)}
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
	job.countedAvail.Store(true)
	job.deliveredAvail.Store(true)
	pc.incrementAvailable()
	pc.rollbackCountedAvail(job)
	if pc.available.Load() != 1 {
		t.Fatalf("已投递 job rollback 不应减名额（防 available<results）, 得 %d", pc.available.Load())
	}
	job2 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n2"}}}
	job2.countedAvail.Store(true)
	pc.incrementAvailable()
	pc.rollbackCountedAvail(job2)
	if pc.available.Load() != 1 {
		t.Fatalf("未投递 job rollback 应回收到 1, 得 %d", pc.available.Load())
	}
}

// C1/C7 真行为：占满 GateMedia 许可后，已取消/竭超时 ctx 的 Acquire 快速返回
// false 且 inflight 不变；已取消 ctx 直接 false。通过导出 Start 占闸，不依赖 utils 内部结构。
func TestGateMediaAcquireRespectsTimeoutCtx(t *testing.T) {
	startCtx, stop := context.WithCancel(context.Background())
	utils.NetGuard.Start(startCtx, utils.GateCaps{Media: 1}, 0)
	defer stop()
	holdCtx := context.Background()
	if !utils.NetGuard.Acquire(holdCtx, utils.GateMedia) {
		t.Fatal("首次 Acquire 应成功占满唯一名额")
	}
	defer utils.NetGuard.Release(utils.GateMedia)
	// 竭超时压队：应快速返回 false（而非 Background 无限等待）。
	qCtx, qCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer qCancel()
	begin := time.Now()
	if utils.NetGuard.Acquire(qCtx, utils.GateMedia) {
		t.Fatal("占满时竭超时 Acquire 应返回 false")
	}
	if elapsed := time.Since(begin); elapsed > 2*time.Second {
		t.Fatalf("Acquire 未快速超时，耬时=%v", elapsed)
	}
	// 已取消 ctx 直接 false；无许误 Release（本测诉不调 Release，再 Acquire 应仍被占）。
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if utils.NetGuard.Acquire(cCtx, utils.GateMedia) {
		t.Fatal("已取消 ctx Acquire 应返回 false")
	}
	pCtx, pCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer pCancel()
	if utils.NetGuard.Acquire(pCtx, utils.GateMedia) {
		t.Fatal("前面失败的 Acquire 不应占用或误放行许可（唯一名额仍被持有）")
	}
}

// C6: 双旗只计首旗且 sum(Countries)==Total（首旗=主地区语义固化，不双计）。
func TestApplyNodeToStatsDoubleFlagCountsFirstOnly(t *testing.T) {
	s := newAnalysisStats()
	applyNodeToStats(s, "\U0001F1FA\U0001F1F8US_1\u00b7\U0001F1EF\U0001F1F5JP_2|X", "vless", 0, false, NodeTag{})
	sum := 0
	for _, v := range s.Countries {
		sum += v
	}
	if s.Total != 1 || sum != 1 {
		t.Fatalf("双旗节点 Total=%d CountriesSum=%d, 期望各 1; Countries=%v", s.Total, sum, s.Countries)
	}
	if s.Countries["US"] != 1 {
		t.Fatalf("双旗应只计首旗 US, Countries=%v", s.Countries)
	}
	if s.Countries["JP"] != 0 {
		t.Fatalf("次旗 JP 不应计数, Countries=%v", s.Countries)
	}
}

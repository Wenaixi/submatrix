package check

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// slowSpeedServer 本地延迟下载源：1 秒后吐 1KiB，实测远低于门槛 → 真实 CheckSpeed 判慢。
func slowSpeedServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(make([]byte, 1024))
	}))
}

// speedStagePC 构造可真跑 runSpeedStage 的 checker：speedON 打开、通道齐备、
// 名额已占并计活（与 alive 阶段成功后的生产状态一致）。
func speedStagePC(t *testing.T, srvURL string) (*ProxyChecker, *ProxyJob) {
	t.Helper()
	Available.Store(0)
	prev := speedON
	speedON = true
	t.Cleanup(func() { speedON = prev })

	grp := config.ResolvedGroupConfig{
		Name: "g", CheckSpeed: true, MinSpeed: 100000, // 100MB/s 门槛，本地源必慢
		SpeedTestURL: srvURL, DownloadTimeout: 2, DownloadMB: 0,
	}
	pc := &ProxyChecker{
		grp:             grp,
		pt:              NewProgressTracker(10),
		speedChan:       make(chan *ProxyJob, 10),
		mediaChan:       make(chan *ProxyJob, 10),
		resultChan:      make(chan Result, 10),
		historyChan:     make(chan map[string]any, 10),
		speedConcurrent: 1,
	}
	client := &ProxyClient{Client: &http.Client{Transport: &http.Transport{}}}
	job := &ProxyJob{Client: client, Result: Result{Proxy: map[string]any{"name": "n", "type": "ss"}}}
	job.countedAvail.Store(true)
	pc.incrementAvailable()
	pc.tryCountAliveTrue(job)
	return pc, job
}

func assertCountsZero(t *testing.T, pc *ProxyChecker, label string) {
	t.Helper()
	if pc.available.Load() != 0 || Available.Load() != 0 {
		t.Fatalf("%s: available 未回滚 实例=%d 包级=%d", label, pc.available.Load(), Available.Load())
	}
	if pc.pt.aliveDone.Load() != 0 || pc.pt.aliveSuccess.Load() != 0 {
		t.Fatalf("%s: aliveDone/aliveSuccess 未回滚 done=%d succ=%d", label, pc.pt.aliveDone.Load(), pc.pt.aliveSuccess.Load())
	}
}

// TestSpeedStageCtxCancelRealPath 真驱动 runSpeedStage：已取消 ctx 投递 job，
// 阶段入口早退必须经 rollbackCountedJob 回滚名额与活计数（删生产回滚即红）。
func TestSpeedStageCtxCancelRealPath(t *testing.T) {
	pc, job := speedStagePC(t, "http://127.0.0.1:1/speed")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pc.speedChan <- job
	close(pc.speedChan)
	// resultChan 无人消费需求：早退不投递，只需 historyChan 有消费防 scoreAndRecycle 阻塞。
	go func() {
		for range pc.historyChan {
		}
	}()
	pc.runSpeedStage(ctx, func() {})
	assertCountsZero(t, pc, "speed ctx取消真驱动")
}

// TestSpeedStageSlowRealPath 真驱动 runSpeedStage + 真实 platform.CheckSpeed：
// 本地延迟源判慢后走 !success 分支，断言名额/活计数回滚且 slow 仍入 results。
func TestSpeedStageSlowRealPath(t *testing.T) {
	srv := slowSpeedServer(t)
	defer srv.Close()

	pc, job := speedStagePC(t, srv.URL+"/speed")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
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

	pc.speedChan <- job
	close(pc.speedChan)
	pc.runSpeedStage(ctx, func() {})

	assertCountsZero(t, pc, "slow真驱动")
	// slow 仍投递 collector（一行），但不占成功名额：results 有条、available 为 0，
	// 三者分母口径：available==alive型results计数(0)，names 供明细。
	// 必须带超时等待：worker 投递到带缓冲的 resultChan 是同步的，但搬运到
	// collected 的 collector goroutine 是异步的，零等待的 default 在慢 runner 上会假失败。
	select {
	case r := <-collected:
		if st, _ := r.Proxy["_state"].(string); st != "slow" {
			t.Fatalf("应投递 _state=slow，实际 %q（%v）", st, r.Proxy)
		}
		if !strings.Contains(r.Proxy["_state_reason"].(string), "速度") {
			t.Fatalf("slow 原因应可读，实际 %v", r.Proxy["_state_reason"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slow 应入 results 供明细展示，实际无投递")
	}
}

// TestDirectSkippedPanicASTOnly 锁定直通两路的收尾接线。
//
// direct（CheckAlive=false）仍占 SuccessLimit 名额，panic 时必须回滚，且回滚
// 必须位于 defer 闭包内。skipped 不占名额、不计 alive，因此不应再有回滚接线：
// 旧断言要求 skipped/direct 各一处回滚，固化的是错误口径——skipped 一旦不计数，
// 回滚就成了对未占名额的重复递减。skipped 分支只保留独立计数与无条件投递。
func TestDirectSkippedPanicASTOnly(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "check.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var fn *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "distributeJobs" {
			fn = fd
		}
	}
	if fn == nil {
		t.Fatal("找不到 distributeJobs")
	}

	type site struct {
		inDefer bool
		lit     *ast.FuncLit
	}
	var sites []site
	var stack []ast.Node
	ast.Inspect(fn, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		ce, ok := n.(*ast.CallExpr)
		if !ok || exprString(ce) != "pc.rollbackCountedJob" {
			return true
		}
		s := site{}
		for i := len(stack) - 1; i >= 0; i-- {
			switch x := stack[i].(type) {
			case *ast.DeferStmt:
				s.inDefer = true
			case *ast.FuncLit:
				if s.lit == nil {
					s.lit = x
				}
			}
		}
		sites = append(sites, s)
		return true
	})
	if len(sites) != 1 {
		t.Fatalf("skipped 不再占名额后，distributeJobs 应只剩 direct 直通一处 rollbackCountedJob，实际 %d", len(sites))
	}
	for _, s := range sites {
		if !s.inDefer {
			t.Fatal("rollbackCountedJob 必须位于 defer 内（否则正常路径会重复回滚）")
		}
		if s.lit == nil {
			t.Fatal("rollbackCountedJob 必须位于闭包内")
		}
	}

	var skippedIf, directIf *ast.IfStmt
	ast.Inspect(fn, func(n ast.Node) bool {
		iff, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		if skippedIf == nil {
			hit := false
			ast.Inspect(iff, func(nn ast.Node) bool {
				ie, ok := nn.(*ast.IndexExpr)
				if !ok || r3ExprString(ie.X) != "mapping" {
					return true
				}
				if bl, ok := ie.Index.(*ast.BasicLit); ok && bl.Kind == token.STRING &&
					strings.Trim(bl.Value, `"`) == "skipped" {
					hit = true
				}
				return true
			})
			if hit {
				skippedIf = iff
				return true
			}
		}
		if directIf == nil && iff.Cond != nil {
			if ue, ok := iff.Cond.(*ast.UnaryExpr); ok && ue.Op == token.NOT &&
				r3ExprString(ue.X) == "pc.grp.CheckAlive" {
				directIf = iff
			}
		}
		return true
	})
	if skippedIf == nil || directIf == nil {
		t.Fatalf("找不到直通分支 skipped=%v direct=%v", skippedIf != nil, directIf != nil)
	}
	inBranch := func(s site, iff *ast.IfStmt) bool {
		return s.lit.Pos() >= iff.Body.Pos() && s.lit.End() <= iff.Body.End()
	}
	if !inBranch(sites[0], directIf) {
		t.Fatal("rollbackCountedJob 必须落在 direct 分支的闭包内")
	}
	// skipped 分支：不占名额就不该有计数或回滚，但必须有独立进度计数。
	if hasCallIn(skippedIf, "pc.tryIncrementAvailable") || hasCallIn(skippedIf, "pc.tryCountAliveTrue") ||
		hasCallIn(skippedIf, "pc.rollbackCountedJob") {
		t.Fatal("skipped 分支不得再占用成功名额或计 alive（不计数就无需回滚）")
	}
	if !hasCallIn(skippedIf, "CountSkipped") {
		t.Fatal("skipped 分支必须有独立进度计数 CountSkipped")
	}
}

// hasCallIn 判断节点子树内是否出现指定调用（exprString 口径）。
func hasCallIn(n ast.Node, want string) bool {
	hit := false
	ast.Inspect(n, func(nn ast.Node) bool {
		if ce, ok := nn.(*ast.CallExpr); ok && exprString(ce) == want {
			hit = true
		}
		return true
	})
	return hit
}

// r3ExprString 是通用表达式转字符串（包内 exprString 只接受 CallExpr）。
func r3ExprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return r3ExprString(x.X) + "." + x.Sel.Name
	case *ast.ParenExpr:
		return r3ExprString(x.X)
	}
	return ""
}

package check

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// 1) 历史池合并时按当前组协议过滤重打 skipped。
func TestMergeHistoryPoolMarksSkippedByCurrentGroup(t *testing.T) {
	grp := config.ResolvedGroupConfig{Name: "g", FilterProtocols: []string{"vless"}}
	current := []map[string]any{{"name": "cur", "type": "ss", "server": "9.9.9.9", "port": 443, "password": "pw"}}
	history := []map[string]any{
		{"name": "hist-vless", "type": "vless", "server": "1.1.1.1", "port": 443, "uuid": "u1"},
		{"name": "hist-ss", "type": "ss", "server": "2.2.2.2", "port": 443, "password": "pw2"},
	}
	got := mergeHistoryPoolWithGroup(current, history, grp)
	if len(got) != 3 {
		t.Fatalf("应合并 3 条，实得 %d: %v", len(got), got)
	}
	for _, p := range got {
		if p["name"] == "hist-vless" {
			if sk, _ := p["skipped"].(bool); !sk {
				t.Fatal("历史上轮未过滤、本轮过滤的 vless 必须重打 skipped，否则会进 all.yaml")
			}
			if st, _ := p["_state"].(string); st != "skipped" {
				t.Fatalf("_state 应为 skipped，实得 %q", st)
			}
			// 再验产物级：isAliveResult 必须判不可用，不能进 all.yaml 口径。
			if isAliveResult(Result{Proxy: p}) {
				t.Fatal("被本轮过滤的历史节点不得判为 alive")
			}
		}
		if p["name"] == "hist-ss" {
			if sk, _ := p["skipped"].(bool); sk {
				t.Fatal("未被本轮过滤的历史节点不得误标 skipped")
			}
		}
	}
}

// 2) ResetGlobalAliveNodes 同步清零全局阈值。
func TestResetGlobalAliveNodesClearsThresholds(t *testing.T) {
	recordGlobalGroupThreshold("g-reset", 777, 888)
	recordGlobalGroupSpeedEnabled(true)
	if effectiveMinSpeedForGlobal() != 777 || effectiveSuccessLimitForGlobal() != 888 || !anyGroupSpeedEnabled() {
		t.Fatalf("前置汇总应为 777/888/true，实得 %d/%d/%v", effectiveMinSpeedForGlobal(), effectiveSuccessLimitForGlobal(), anyGroupSpeedEnabled())
	}
	ResetGlobalAliveNodes()
	if got := effectiveMinSpeedForGlobal(); got != 0 {
		t.Fatalf("Reset 后 MinSpeed 应为 0，实得 %d", got)
	}
	if got := effectiveSuccessLimitForGlobal(); got != 0 {
		t.Fatalf("Reset 后 SuccessLimit 应为 0，实得 %d", got)
	}
	if anyGroupSpeedEnabled() {
		t.Fatal("Reset 后 anySpeed 应为 false")
	}
}

// 3) Collect 已存在时 Speed 取 max、Name 空时补齐、不覆写已有非空。
func TestCollectGroupAliveNodesBackfillsSpeedAndName(t *testing.T) {
	ResetGlobalAliveNodes()
	defer ResetGlobalAliveNodes()
	base := map[string]any{"name": "", "type": "ss", "server": "1.2.3.4", "port": 443, "password": "pw"}
	CollectGroupAliveNodes([]Result{{Proxy: base, Speed: 100}}, "g1")
	second := map[string]any{"name": "filled-name", "type": "ss", "server": "1.2.3.4", "port": 443, "password": "pw"}
	CollectGroupAliveNodes([]Result{{Proxy: second, Speed: 300}}, "g2")
	node := globalAliveNodes[utils.GenerateProxyKey(base)]
	if node.Speed != 300 {
		t.Fatalf("Speed 应取 max=300，实得 %d", node.Speed)
	}
	if node.Name != "filled-name" {
		t.Fatalf("Name 空时应补齐，实得 %q", node.Name)
	}
	// 已有非空不覆写、较小速度不回退。
	third := map[string]any{"name": "other-name", "type": "vmess", "server": "1.2.3.4", "port": 443, "password": "pw"}
	CollectGroupAliveNodes([]Result{{Proxy: third, Speed: 50}}, "g1")
	node = globalAliveNodes[utils.GenerateProxyKey(base)]
	if node.Name != "filled-name" || node.Speed != 300 || node.Type != "ss" {
		t.Fatalf("已有非空不得覆写，实得 %+v", node)
	}
}

// 4) abandonJob 按待补阶段配对计数。
func TestAbandonJobCountsByStage(t *testing.T) {
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	pc := &ProxyChecker{pt: NewProgressTracker(10)}
	pc.historyChan = make(chan map[string]any, 4)
	Available.Store(0)
	// 待补测速：CountSpeed(false) 一次，媒体计数不动。
	j1 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "s1"}}}
	pc.abandonJob(j1, "test", abandonStageSpeed)
	if got := pc.pt.speedDone.Load(); got != 1 {
		t.Fatalf("stageSpeed 应 CountSpeed 一次，实得 %d", got)
	}
	if got := pc.pt.mediaDone.Load(); got != 0 {
		t.Fatalf("stageSpeed 不应 CountMedia，实得 %d", got)
	}
	// 待补媒体：CountMedia 一次，测速计数不动。
	j2 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "m1"}}}
	pc.abandonJob(j2, "test", abandonStageMedia)
	if got := pc.pt.mediaDone.Load(); got != 1 {
		t.Fatalf("stageMedia 应 CountMedia 一次，实得 %d", got)
	}
	if got := pc.pt.speedDone.Load(); got != 1 {
		t.Fatalf("stageMedia 不应再 CountSpeed，实得 %d", got)
	}
	// 同一 job 二次 abandon 不重复计数。
	pc.abandonJob(j2, "test", abandonStageMedia)
	if got := pc.pt.mediaDone.Load(); got != 1 {
		t.Fatalf("二次 abandon 不应重复 CountMedia，实得 %d", got)
	}
}

// 5) decrementAvailable 非负保护（实例级与包级）。
func TestDecrementAvailableNonNegative(t *testing.T) {
	Available.Store(0)
	pc := &ProxyChecker{}
	pc.decrementAvailable()
	if pc.available.Load() != 0 || Available.Load() != 0 {
		t.Fatalf("计数为 0 时递减不得变负，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
	pc.incrementAvailable()
	pc.decrementAvailable()
	pc.decrementAvailable()
	if pc.available.Load() != 0 || Available.Load() != 0 {
		t.Fatalf("重复递减不得变负，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
}

// 6) Processed 只由计数器单写，refreshDynamic 只写 Progress。
func TestProcessedSingleWriter(t *testing.T) {
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	oldMode := config.Current().ProgressMode
	config.Mutate(func(c *config.Config) { c.ProgressMode = "dynamic" })
	defer func() { config.Mutate(func(c *config.Config) { c.ProgressMode = oldMode }) }()
	Processed.Store(5)
	pt := NewProgressTracker(100)
	pt.aliveDone.Store(40)
	pt.aliveSuccess.Store(40)
	pt.refreshDynamic()
	if got := Processed.Load(); got != 5 {
		t.Fatalf("refreshDynamic 不应覆盖 Processed，实得 %d（应保持计数器值 5）", got)
	}
	if got := Progress.Load(); got == 0 {
		t.Fatal("refreshDynamic 应写 Progress")
	}
	// 计数器路径仍是唯一写入者。
	pt.CountAlive(true)
	if got := Processed.Load(); got != 6 {
		t.Fatalf("CountAlive 应让 Processed +1 到 6，实得 %d", got)
	}
}

// 8) saveDetailedAnalysis 改收任一组开启测速入参，不再读包级 speedON。
func TestSaveDetailedAnalysisUsesParamNotGlobalSpeed(t *testing.T) {
	prev := speedON
	speedON = false // 包级关，但入参开
	defer func() { speedON = prev }()
	global := newAnalysisStats()
	applyNodeToStats(global, "🇭🇰HK_1", "ss", 2048, true, NodeTag{})
	var captured []byte
	orig := saveStats
	defer func() { saveStats = orig }()
	saveStats = func(b []byte, _ string, _ string) error { captured = append([]byte(nil), b...); return nil }
	saveDetailedAnalysis(global, nil, nil, 0, nil, 42, 99, true, nil)
	body := string(captured)
	if !strings.Contains(body, "check_min_speed: 42") {
		t.Fatalf("入参开启测速时应写 check_min_speed: 42，片段: %.400s", body)
	}
	// 反向：包级开、入参关 → 应写 0。
	speedON = true
	captured = nil
	global2 := newAnalysisStats()
	applyNodeToStats(global2, "🇭🇰HK_1", "ss", 2048, true, NodeTag{})
	saveDetailedAnalysis(global2, nil, nil, 0, nil, 42, 99, false, nil)
	if !strings.Contains(string(captured), "check_min_speed: 0") {
		t.Fatalf("入参关闭时应写 check_min_speed: 0，片段: %.400s", string(captured))
	}
}

// 9) ETA 读组级生效限额与恒定 totalJobs，stage 分母与恒定总数分开。
func TestETAUsesConstantTotalAndGroupLimit(t *testing.T) {
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	oldLimit := config.Current().SuccessLimit
	oldMode := config.Current().ProgressMode
	defer func() {
		config.Mutate(func(c *config.Config) { c.SuccessLimit = oldLimit })
		config.Mutate(func(c *config.Config) { c.ProgressMode = oldMode })
		ResetETA()
	}()
	config.Mutate(func(c *config.Config) { c.SuccessLimit = 999999 }) // 全局大值不应干扰组级限额
	SetETATotalJobs(100, 2)
	ProxyCount.Store(3) // stage 动态分母（测速阶段规模）
	Progress.Store(1)
	Available.Store(2) // 已达组级限额 2 → ETA 应为 0
	CheckStartTime = time.Now().Add(-10 * time.Second)
	UpdateETA()
	if got := ETASeconds.Load(); got != 0 {
		t.Fatalf("已达组级限额时 ETA 应为 0，实得 %d", got)
	}
	// 未达限：恒定总数 100、done=1 → remaining=99。用历史速率给确定速率。
	Available.Store(1)
	SetHistoricalRate(10) // 10 节点/秒，99/10≈10 秒
	UpdateETA()
	if got := ETASeconds.Load(); got <= 0 || got > 30 {
		t.Fatalf("ETA 应为约 10 秒（恒定总数 100 口径），实得 %d", got)
	}
	// stage 显示分母与恒定总数分开维护。
	config.Mutate(func(c *config.Config) { c.ProgressMode = "stage" })
	pt := NewProgressTracker(100)
	pt.currentStage.Store(1)
	pt.aliveSuccess.Store(3)
	pt.speedDone.Store(1)
	pt.refreshStage()
	if pt.TotalJobs() != 100 {
		t.Fatalf("恒定总数应保持 100，实得 %d", pt.TotalJobs())
	}
	if pt.DisplayTotal() != 3 {
		t.Fatalf("stage 显示分母应为 3，实得 %d", pt.DisplayTotal())
	}
}

// 10) reconcile 并列最大值确定性次序（验证排序辅助口径）。
func TestTopKeysDeterministicTieBreak(t *testing.T) {
	m := map[string]int{"US": 5, "JP": 5, "KR": 5, "HK": 9}
	if got := getTopKeys(m, 4); got != "HK|JP|KR|US" {
		t.Fatalf("并列次序应值大优先、键小优先，实得 %q", got)
	}
	if got := formatMapToInline(m); got != "HK: 9, JP: 5, KR: 5, US: 5" {
		t.Fatalf("inline 并列次序错误，实得 %q", got)
	}
	if got := getTopFiltered(map[string]int{"Netflix": 3, "YouTube": 3}, []string{"Netflix", "YouTube"}, 2); got != "Netflix:3, YouTube:3" {
		t.Fatalf("filtered 并列应键小优先，实得 %q", got)
	}
	// reconcile 超额削减同样确定性：超额全扣在键序靠后的并列项上。
	st := &AnalysisStats{Total: 2, Countries: map[string]int{"JP": 3, "US": 3}}
	reconcileCountries(st)
	sum := 0
	for _, v := range st.Countries {
		sum += v
	}
	if sum != 2 {
		t.Fatalf("reconcile 后 sum 应为 2，实得 %d %v", sum, st.Countries)
	}
	if st.Countries["JP"] != 2 {
		t.Fatalf("并列削减应优先小键保留，实得 %v", st.Countries)
	}
}

// r8checkplat-8：OpenAI 子检测 err 时仍按已有布尔写标签，不整项丢弃。
func TestApplyOpenAIResultKeepsPartialOnErr(t *testing.T) {
	err := context.DeadlineExceeded
	// cookies=true、client err：记 OpenaiWeb，不丢弃。
	j1 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
	applyOpenAIResult(j1, true, false, err)
	if j1.Result.Openai || !j1.Result.OpenaiWeb {
		t.Fatalf("cookies=true+err 应记 OpenaiWeb，实际 Openai=%v Web=%v", j1.Result.Openai, j1.Result.OpenaiWeb)
	}
	// client=true、cookies err：记 OpenaiWeb。
	j2 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
	applyOpenAIResult(j2, false, true, err)
	if j2.Result.Openai || !j2.Result.OpenaiWeb {
		t.Fatalf("client=true+err 应记 OpenaiWeb，实际 Openai=%v Web=%v", j2.Result.Openai, j2.Result.OpenaiWeb)
	}
	// 两侧 false + err：无结论，不写标签。
	j3 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
	applyOpenAIResult(j3, false, false, err)
	if j3.Result.Openai || j3.Result.OpenaiWeb {
		t.Fatalf("两侧 false+err 应无结论，实际 Openai=%v Web=%v", j3.Result.Openai, j3.Result.OpenaiWeb)
	}
	// 两侧 true + err：仍记全通（已有布尔优先于 err）。
	j4 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
	applyOpenAIResult(j4, true, true, err)
	if !j4.Result.Openai || j4.Result.OpenaiWeb {
		t.Fatalf("两侧 true+err 应记 Openai，实际 Openai=%v Web=%v", j4.Result.Openai, j4.Result.OpenaiWeb)
	}
}

// 12a) 驱动真实 runAliveStage：喂 job + 取消 ctx，断言计数与回收。
func TestRunAliveStageCountsOnCancel(t *testing.T) {
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	oldMode := config.Current().ProgressMode
	config.Mutate(func(c *config.Config) { c.ProgressMode = "stage" })
	defer func() { config.Mutate(func(c *config.Config) { c.ProgressMode = oldMode }) }()
	prevSpeed := speedON
	speedON = false
	defer func() { speedON = prevSpeed }()
	Processed.Store(0)
	AliveCount.Store(0)
	pc := NewProxyChecker(1, config.ResolvedGroupConfig{Name: "g"})
	pc.pt = NewProgressTracker(1)
	pc.historyChan = make(chan map[string]any, 4)
	pc.resultChan = make(chan Result, 4)
	go func() {
		for range pc.historyChan {
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 取消态：runAliveStage 应走 CountAlive(false) 回收路径
	pc.aliveChan <- &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}, Client: &ProxyClient{Client: &http.Client{}}}
	close(pc.aliveChan)
	pc.runAliveStage(ctx, nil)
	if got := AliveCount.Load(); got != 1 {
		t.Fatalf("取消时真实 runAliveStage 应计 AliveCount=1，实得 %d", got)
	}
	if got := pc.pt.aliveDone.Load(); got != 1 {
		t.Fatalf("aliveDone 应为 1，实得 %d", got)
	}
}

// 12b) 驱动真实 distributeJobs：skipped 直通 + 取消半边都要断言。
func TestDistributeJobsSkippedAndCancel(t *testing.T) {
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	oldMode := config.Current().ProgressMode
	config.Mutate(func(c *config.Config) { c.ProgressMode = "stage" })
	defer func() { config.Mutate(func(c *config.Config) { c.ProgressMode = oldMode }) }()
	Processed.Store(0)
	AliveCount.Store(0)
	grp := config.ResolvedGroupConfig{Name: "g", CheckAlive: true, FilterProtocols: []string{"vless"}}
	pc := NewProxyChecker(2, grp)
	pc.pt = NewProgressTracker(2)
	pc.resultChan = make(chan Result, 4)
	pc.historyChan = make(chan map[string]any, 4)
	pc.aliveChan = make(chan *ProxyJob) // 无消费者：第二条必然卡在交棒发送
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// CHECK-01a 后：入站 skipped 一律被剥离，直通只认本程序按协议过滤写入的标记。
	// 本条构造合法过滤形态（grp.FilterProtocols 命中 vless），由清洗重写入 skipped。
	proxies := []map[string]any{
		{"name": "skip-me", "type": "vless", "server": "1.1.1.1", "port": 443, "uuid": "u"},
		{"name": "will-cancel", "type": "ss", "server": "2.2.2.2", "port": 443, "cipher": "aes-128-gcm", "password": "pw"},
	}
	// 取消发生在第二条卡在 aliveChan 发送时：distributeJobs 必须经 ctx.Done 收尾返回，
	// 不能永久阻塞。旧测试只断言 skipped 那一半，取消半边零覆盖（CC-16）。
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	done := make(chan struct{})
	go func() { pc.distributeJobs(proxies, ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("取消后 distributeJobs 应返回，交棒发送不得永久阻塞")
	}
	// 取消半边：第二条不得计成 alive（CreateClient 失败会 CountAlive(false)=1）。
	if got := AliveCount.Load(); got != 0 {
		t.Fatalf("取消的节点不应计 AliveCount，实得 %d", got)
	}
	// skipped 半边：恰好一条，且是 skip-me。
	if got := len(pc.resultChan); got != 1 {
		t.Fatalf("应只有 skipped 节点进入 resultChan，实得 %d 条", got)
	}
	if r := <-pc.resultChan; r.Proxy["name"] != "skip-me" {
		t.Fatalf("resultChan 里应是 skip-me，实得 %v", r.Proxy["name"])
	}
}

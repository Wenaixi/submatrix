package app

import (
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
)

// TestGroupStatsSnapshotIsOneConsistentCopy 锁定快照是调用方独享的深拷贝：
// 发布新完成后旧快照不变；调用方改快照的来源切片/协议映射不会回写 App。
func TestGroupStatsSnapshotIsOneConsistentCopy(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	config.Store(&config.Config{
		OutputDir:  dir,
		ListenPort: ":18199",
		Groups:     []config.GroupConfig{{Name: "g1", URLs: []string{"https://one.example.com/sub?token=snapSecret"}}},
	})
	app := New("", "", filepath.Join(dir, "config.yaml"))

	firstRound := app.nextGroupRound()
	app.beginGroupAttempt(firstRound, "g1")
	firstSummary := groupStat{
		Total: 1, Alive: 1, HasData: true, SourcesKnown: true,
		Sources: []sourceStat{{
			Source: "https://one.example.com/sub", Total: 1, Alive: 1,
			Protocols: map[string]int{"ss": 1}, Error: "第一轮错误",
		}},
	}
	app.finishGroupAttempt(firstRound, "g1", "completed", "", 11,
		[]proxies.SourceOutcome{{Source: "https://one.example.com/sub", Error: "第一轮错误"}}, &firstSummary)

	oldSnap := app.snapshotGroupRuns()
	oldRec, ok := oldSnap["g1"]
	if !ok || oldRec.Completed == nil || oldRec.Attempt == nil {
		t.Fatalf("首轮完成记录应在快照中，实际 %+v", oldRec)
	}

	secondSummary := groupStat{
		Total: 22, Alive: 20, Skipped: 2, HasData: true, SourcesKnown: true,
		Sources: []sourceStat{{
			Source: "https://two.example.com/sub", Total: 22, Alive: 20, Skipped: 2,
			Protocols: map[string]int{"vless": 22}, Error: "第二轮错误",
		}},
	}
	stop := make(chan struct{})
	published := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		first := true
		for {
			select {
			case <-stop:
				return
			default:
			}
			r := app.nextGroupRound()
			app.beginGroupAttempt(r, "g1")
			app.finishGroupAttempt(r, "g1", "completed", "", 22,
				[]proxies.SourceOutcome{{Source: "https://two.example.com/sub", Error: "第二轮错误"}}, &secondSummary)
			if first {
				close(published)
				first = false
			}
		}
	}()
	<-published
	for i := 0; i < 200; i++ {
		rec := oldSnap["g1"]
		if rec.Completed == nil || rec.Completed.Stat.Total != 1 || rec.Completed.Stat.Alive != 1 ||
			len(rec.Completed.Stat.Sources) != 1 || rec.Completed.Stat.Sources[0].Source != "https://one.example.com/sub" ||
			rec.Completed.Stat.Sources[0].Protocols["ss"] != 1 || rec.Completed.Stat.Sources[0].Error != "第一轮错误" ||
			rec.Attempt == nil || rec.Attempt.Round != firstRound || rec.Attempt.State != "completed" ||
			rec.Attempt.Candidates != 11 || len(rec.Attempt.Sources) != 1 ||
			rec.Attempt.Sources[0].Error != "第一轮错误" {
			t.Fatalf("旧快照被并发发布的新完成记录改变: %+v", rec)
		}
	}
	close(stop)
	wg.Wait()

	// 调用方修改旧快照与“当前记录”的快照都不得回写 App 内部值。
	rec := oldSnap["g1"]
	rec.Attempt.Sources[0].Error = "调用方篡改"
	rec.Attempt.Sources[0].Source = "https://tampered.example.com/sub"
	rec.Completed.Stat.Sources[0].Protocols["ss"] = 999
	rec.Completed.Stat.Sources[0].Error = "调用方篡改"
	rec.Completed.Stat.Total = 777

	current := app.snapshotGroupRuns()
	currentRec := current["g1"]
	currentRec.Attempt.Sources[0].Error = "调用方篡改当前"
	currentRec.Attempt.Sources[0].Source = "https://tampered-current.example.com/sub"
	currentRec.Completed.Stat.Sources[0].Protocols["vless"] = 888
	currentRec.Completed.Stat.Sources[0].Protocols["ss"] = 888
	currentRec.Completed.Stat.Sources[0].Error = "调用方篡改当前"
	currentRec.Completed.Stat.Total = 888

	fresh := app.snapshotGroupRuns()
	freshRec := fresh["g1"]
	if freshRec.Completed == nil || freshRec.Completed.Stat.Total != 22 || freshRec.Completed.Stat.Alive != 20 ||
		freshRec.Completed.Stat.Run != nil || freshRec.Completed.Stat.Completed != nil {
		t.Fatalf("App 最新完成记录不应被旧快照的修改污染，实际 %+v", freshRec.Completed)
	}
	if len(freshRec.Completed.Stat.Sources) != 1 || freshRec.Completed.Stat.Sources[0].Source != "https://two.example.com/sub" ||
		freshRec.Completed.Stat.Sources[0].Protocols["vless"] != 22 || freshRec.Completed.Stat.Sources[0].Protocols["ss"] != 0 ||
		freshRec.Completed.Stat.Sources[0].Error != "第二轮错误" {
		t.Fatalf("App 最新来源摘要被旧快照修改污染: %+v", freshRec.Completed.Stat.Sources)
	}
	if freshRec.Attempt == nil || freshRec.Completed == nil || freshRec.Attempt.Round != freshRec.Completed.Round ||
		freshRec.Attempt.State != "completed" || freshRec.Attempt.Candidates != 22 {
		t.Fatalf("App 最新 run 应保持新完成态，实际 attempt=%+v completed=%+v", freshRec.Attempt, freshRec.Completed)
	}

	body, resp := callGroupStats(t, app)
	g := resp.Groups["g1"]
	if g.Completed == nil || g.Completed.Round != freshRec.Completed.Round || g.Total != 22 || g.Alive != 20 || g.Skipped != 2 {
		t.Fatalf("handler 顶层应来自最新完成摘要，实际 %+v body=%s", g, body)
	}
	if len(g.Sources) != 1 || g.Sources[0].Source != "https://two.example.com/sub" ||
		g.Sources[0].Protocols["vless"] != 22 || g.Sources[0].Error != "第二轮错误" {
		t.Fatalf("handler 顶层来源应来自最新完成摘要，实际 %+v", g.Sources)
	}
	if g.Run == nil || g.Run.Round != freshRec.Completed.Round || g.Run.State != "completed" {
		t.Fatalf("handler run 应是新完成态，实际 %+v", g.Run)
	}
}

// TestGroupStatsConcurrentPublishNeverMixesCompleted 锁定一次请求只取一份快照：
// 交替发布奇偶两种完整完成记录时，completed.round 与顶层计数/来源必须来自同一条。
func TestGroupStatsConcurrentPublishNeverMixesCompleted(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	config.Store(&config.Config{
		OutputDir:  dir,
		ListenPort: ":18199",
		Groups:     []config.GroupConfig{{Name: "g1"}},
	})
	app := New("", "", filepath.Join(dir, "config.yaml"))
	oddSummary := groupStat{
		Total: 1001, Alive: 1000, Skipped: 1, HasData: true, SourcesKnown: true,
		Sources: []sourceStat{{
			Source: "https://odd.example.com/sub", Total: 1001, Alive: 1000, Skipped: 1,
			Protocols: map[string]int{"ss": 1001}, Error: "奇数轮错误",
		}},
	}
	evenSummary := groupStat{
		Total: 2002, Alive: 2000, Skipped: 2, HasData: true, SourcesKnown: true,
		Sources: []sourceStat{{
			Source: "https://even.example.com/sub", Total: 2002, Alive: 2000, Skipped: 2,
			Protocols: map[string]int{"vless": 2002}, Error: "偶数轮错误",
		}},
	}
	publish := func(round uint64) {
		app.beginGroupAttempt(round, "g1")
		if round%2 == 1 {
			app.finishGroupAttempt(round, "g1", "completed", "", oddSummary.Total,
				[]proxies.SourceOutcome{{Source: "https://odd.example.com/sub", Error: "奇数轮错误"}}, &oddSummary)
		} else {
			app.finishGroupAttempt(round, "g1", "completed", "", evenSummary.Total,
				[]proxies.SourceOutcome{{Source: "https://even.example.com/sub", Error: "偶数轮错误"}}, &evenSummary)
		}
	}
	// 先发布一次奇数次记录，保证并发读取始终有 completed 可看。
	publish(app.nextGroupRound())

	stop := make(chan struct{})
	ready := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		first := true
		for {
			select {
			case <-stop:
				return
			default:
			}
			publish(app.nextGroupRound())
			if first {
				close(ready)
				first = false
			}
		}
	}()
	defer wg.Wait()
	defer close(stop)
	<-ready

	for reads := 0; reads < 300; reads++ {
		body, resp := callGroupStats(t, app)
		g := resp.Groups["g1"]
		if g.Completed == nil {
			t.Fatalf("第 %d 次读取缺少 completed: %s", reads, body)
		}
		wantTotal, wantAlive, wantSkipped, wantSource, wantError := 1001, 1000, 1, "https://odd.example.com/sub", "奇数轮错误"
		if g.Completed.Round%2 == 0 {
			wantTotal, wantAlive, wantSkipped, wantSource, wantError = 2002, 2000, 2, "https://even.example.com/sub", "偶数轮错误"
		}
		if g.Total != wantTotal || g.Alive != wantAlive || g.Skipped != wantSkipped {
			t.Fatalf("第 %d 次读取混合了两个完成记录: completed.round=%d total=%d alive=%d skipped=%d，期望 total=%d alive=%d skipped=%d body=%s",
				reads, g.Completed.Round, g.Total, g.Alive, g.Skipped, wantTotal, wantAlive, wantSkipped, body)
		}
		if len(g.Sources) != 1 || g.Sources[0].Source != wantSource || g.Sources[0].Total != wantTotal ||
			g.Sources[0].Alive != wantAlive || g.Sources[0].Error != wantError {
			t.Fatalf("第 %d 次读取的顶层来源与 completed.round=%d 不来自同一条记录: %+v body=%s",
				reads, g.Completed.Round, g.Sources, body)
		}
	}
}

// TestGroupRunsFinishOpenGroupAttemptsClosesOnlySameRoundRunning 锁定 defer 收尾只关同轮 running：
// 已完成组不受影响、新轮 attempt 不被旧轮收尾、错误文本脱敏。
func TestGroupRunsFinishOpenGroupAttemptsClosesOnlySameRoundRunning(t *testing.T) {
	app := &App{}
	r1 := app.nextGroupRound()
	app.beginGroupAttempt(r1, "finished")
	app.beginGroupAttempt(r1, "open")
	app.beginGroupAttempt(r1, "next-round")
	summary := groupStat{Total: 1, Alive: 1, HasData: true}
	app.finishGroupAttempt(r1, "finished", "completed", "", 1, nil, &summary)

	r2 := app.nextGroupRound()
	app.beginGroupAttempt(r2, "next-round")
	app.finishOpenGroupAttempts(r1, "aborted", "收尾失败: https://x.example/sub?token=deferSecret")

	recs := app.snapshotGroupRuns()
	finished := recs["finished"]
	if finished.Completed == nil || finished.Completed.Round != r1 || finished.Attempt == nil || finished.Attempt.State != "completed" {
		t.Fatalf("已完成组不应被 running 收尾改写，实际 attempt=%+v completed=%+v", finished.Attempt, finished.Completed)
	}
	open := recs["open"]
	if open.Attempt == nil || open.Attempt.State != "aborted" || open.Attempt.Round != r1 || open.Attempt.FinishedAt == "" {
		t.Fatalf("同轮 running 应被标记为 aborted 并写 finishedAt，实际 %+v", open.Attempt)
	}
	if open.Attempt.Error != "收尾失败: https://x.example/sub" {
		t.Fatalf("收尾错误应脱敏查询串，实际 %q", open.Attempt.Error)
	}
	if open.Completed != nil {
		t.Fatalf("中止不应产生 completed，实际 %+v", open.Completed)
	}
	next := recs["next-round"]
	if next.Attempt == nil || next.Attempt.Round != r2 || next.Attempt.State != "running" || next.Attempt.FinishedAt != "" {
		t.Fatalf("新轮 attempt 不应被旧轮收尾改动，实际 %+v", next.Attempt)
	}
}

// TestGroupRunsAbortedAttemptKeepsPreviousCompletion 锁定 checkProxies 的中止分支：
// 新一轮 aborted 只改 run，保留上一轮完成摘要与错误，且不落盘本轮。
func TestGroupRunsAbortedAttemptKeepsPreviousCompletion(t *testing.T) {
	raw := "https://abort.example.com/sub?token=abortSecret"
	key := proxies.CanonicalSourceKey(raw)
	app := newGroupRunsTestApp(t, []config.GroupConfig{{Name: "g", URLs: []string{raw}}}, nil)
	forceAbort := false
	stubCheckGroupForApp(t, func(grp config.ResolvedGroupConfig) ([]check.Result, []map[string]any, check.GroupOutcome, error) {
		if forceAbort {
			check.ForceClose.Store(true)
			return []check.Result{testNodeResult("n2", raw)}, nil, check.GroupOutcome{
				Candidates: 6,
				Sources:    []proxies.SourceOutcome{{Source: key, Error: "中止轮来源错误"}},
			}, nil
		}
		return []check.Result{testNodeResult("n1", raw)}, nil, check.GroupOutcome{
			Candidates: 4,
			Sources:    []proxies.SourceOutcome{{Source: key, Error: "完成轮来源错误"}},
		}, nil
	})

	if err := app.checkProxies("g"); err != nil {
		t.Fatalf("第一轮检查不应返回错误: %v", err)
	}
	forceAbort = true
	if err := app.checkProxies("g"); err != nil {
		t.Fatalf("中止轮不应返回错误: %v", err)
	}

	body, resp := callGroupStats(t, app)
	g := resp.Groups["g"]
	if g.Run == nil || g.Run.State != "aborted" || g.Run.Round != 2 || g.Run.Candidates != 6 {
		t.Fatalf("第二轮应记录 aborted attempt（round=2 candidates=6），实际 %+v body=%s", g.Run, body)
	}
	if len(g.Run.Sources) != 1 || g.Run.Sources[0].Source != key || !strings.Contains(g.Run.Sources[0].Error, "中止轮来源错误") {
		t.Fatalf("aborted run 应带本轮来源结果，实际 %+v", g.Run.Sources)
	}
	if g.Completed == nil || g.Completed.Round != 1 {
		t.Fatalf("中止不得替换上一轮完成记录 round=1，实际 %+v", g.Completed)
	}
	if g.Total != 1 || g.Alive != 1 {
		t.Fatalf("中止轮顶层计数应保持第一轮 1/1，实际 %+v", g)
	}
	if msg, ok := sourceError(g, key); !ok || !strings.Contains(msg, "完成轮来源错误") {
		t.Fatalf("中止轮顶层来源错误应保持上一轮完成，实际 ok=%v msg=%q", ok, msg)
	}
	if msg, ok := sourceError(g, key); ok && strings.Contains(msg, "中止轮来源错误") {
		t.Fatalf("中止轮的新错误不应写进顶层完成摘要，实际 %q", msg)
	}
}

// TestCloneGroupStatDropsRunMetadata 是深拷贝辅助的直接契约检查。
func TestCloneGroupStatDropsRunMetadata(t *testing.T) {
	original := groupStat{
		Total: 2, Alive: 1, Skipped: 1,
		Run:       &groupAttemptView{Round: 9, State: "running"},
		Completed: &groupCompletedView{Round: 8},
		Sources: []sourceStat{{
			Source: "https://clone.example.com/sub", Total: 2, Alive: 1, Skipped: 1,
			Protocols: map[string]int{"ss": 2},
		}},
	}
	cloned := cloneGroupStat(original)
	if cloned.Run != nil || cloned.Completed != nil {
		t.Fatalf("cloneGroupStat 的摘要必须清空 Run/Completed，实际 run=%+v completed=%+v", cloned.Run, cloned.Completed)
	}
	if cloned.Total != original.Total || !reflect.DeepEqual(cloned.Sources, original.Sources) {
		t.Fatalf("cloneGroupStat 应保留摘要内容，实际 %+v", cloned)
	}
	cloned.Sources[0].Protocols["ss"] = 99
	if original.Sources[0].Protocols["ss"] != 2 {
		t.Fatalf("cloneGroupStat 未深拷贝协议 map，原值被改成 %d", original.Sources[0].Protocols["ss"])
	}
}

package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
	"github.com/gin-gonic/gin"
)

// groupStatsRunSource 是 stats 响应里 run.sources 的测试视图。
type groupStatsRunSource struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

// groupStatsRunView 是 stats 响应里 run 的测试视图。
type groupStatsRunView struct {
	Round      uint64                `json:"round"`
	State      string                `json:"state"`
	StartedAt  string                `json:"startedAt"`
	FinishedAt string                `json:"finishedAt"`
	Error      string                `json:"error"`
	Candidates int                   `json:"candidates"`
	Sources    []groupStatsRunSource `json:"sources"`
}

// groupStatsCompletedView 是 stats 响应里 completed 的测试视图。
type groupStatsCompletedView struct {
	Round      uint64 `json:"round"`
	FinishedAt string `json:"finishedAt"`
}

// groupStatsSourceView 是 stats 响应里顶层 sources 的测试视图。
type groupStatsSourceView struct {
	Source    string         `json:"source"`
	Total     int            `json:"total"`
	Alive     int            `json:"alive"`
	Skipped   int            `json:"skipped"`
	Slow      int            `json:"slow"`
	Protocols map[string]int `json:"protocols"`
	Error     string         `json:"error"`
}

// groupStatsGroupView 是 stats 响应里单个组的测试视图。
type groupStatsGroupView struct {
	Total        int                      `json:"total"`
	Alive        int                      `json:"alive"`
	Skipped      int                      `json:"skipped"`
	Slow         int                      `json:"slow"`
	HasData      bool                     `json:"hasData"`
	SourcesKnown bool                     `json:"sourcesKnown"`
	UpdatedAt    string                   `json:"updatedAt"`
	Sources      []groupStatsSourceView   `json:"sources"`
	Run          *groupStatsRunView       `json:"run"`
	Completed    *groupStatsCompletedView `json:"completed"`
}

type groupStatsResponse struct {
	Groups map[string]groupStatsGroupView `json:"groups"`
}

// callGroupStats 直接调用真实 stats handler 并解码响应。
func callGroupStats(t *testing.T, app *App) (string, groupStatsResponse) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/groups/stats", nil)
	app.getGroupStats(c)
	if w.Code != http.StatusOK {
		t.Fatalf("stats status = %d, body=%s", w.Code, w.Body.String())
	}
	var resp groupStatsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("stats 响应不是合法 JSON: %v, body=%s", err, w.Body.String())
	}
	return w.Body.String(), resp
}

// sourceError 取顶层来源的错误文本。
func sourceError(g groupStatsGroupView, source string) (string, bool) {
	for _, s := range g.Sources {
		if s.Source == source {
			return s.Error, true
		}
	}
	return "", false
}

// newGroupRunsTestApp 构造使用临时输出目录与可控检测入口的 App，并隔离全局 SubStats。
func newGroupRunsTestApp(t *testing.T, groups []config.GroupConfig, mutate func(*config.Config)) *App {
	t.Helper()
	restoreConfigForTest(t)
	dir := t.TempDir()
	cfg := &config.Config{
		OutputDir:    dir,
		ListenPort:   ":18199",
		MihomoAPIURL: "",
		Groups:       groups,
	}
	if mutate != nil {
		mutate(cfg)
	}
	config.Store(cfg)
	proxies.SubStatsMutex.Lock()
	oldStats := proxies.SubStats
	proxies.SubStats = map[string]proxies.SubStat{}
	proxies.SubStatsMutex.Unlock()
	t.Cleanup(func() {
		proxies.SubStatsMutex.Lock()
		proxies.SubStats = oldStats
		proxies.SubStatsMutex.Unlock()
	})
	t.Cleanup(func() { check.ForceClose.Store(false) })
	return New("", "", filepath.Join(dir, "config.yaml"))
}

// stubCheckGroupForApp 替换检测入口，并在用例结束时还原。
func stubCheckGroupForApp(t *testing.T, fn func(config.ResolvedGroupConfig) ([]check.Result, []map[string]any, check.GroupOutcome, error)) {
	t.Helper()
	old := checkGroupForApp
	checkGroupForApp = fn
	t.Cleanup(func() { checkGroupForApp = old })
}

// testNodeResult 构造最小可用节点：SaveGroup 会真实落盘并生成 nodes-view。
func testNodeResult(name, subURL string) check.Result {
	return check.Result{Proxy: map[string]any{
		"name": name, "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
		"sub_url": subURL, "_state": "alive",
	}}
}

// TestGroupStatsUsesCompletedAndAttemptSnapshots 锁定组级完成摘要与本次尝试彼此独立：
// 同净键的 A、B 两组错误互不串组；A 新一轮失败只改 run，顶层仍是 A 的旧完成。
func TestGroupStatsUsesCompletedAndAttemptSnapshots(t *testing.T) {
	sharedRaw := "https://shared.example.com/sub?token=sharedSecret"
	sharedKey := proxies.CanonicalSourceKey(sharedRaw)
	fetchProxy := "http://proxy-user:proxy-pass@proxy.example.com:8080"
	app := newGroupRunsTestApp(t, []config.GroupConfig{
		{Name: "group-a", URLs: []string{sharedRaw}, FetchProxy: &fetchProxy},
		{Name: "group-b", URLs: []string{sharedRaw}, FetchProxy: &fetchProxy},
	}, nil)

	failA := false
	stubCheckGroupForApp(t, func(grp config.ResolvedGroupConfig) ([]check.Result, []map[string]any, check.GroupOutcome, error) {
		switch grp.Name {
		case "group-a":
			if failA {
				return nil, nil, check.GroupOutcome{
					Candidates: 7,
					Sources: []proxies.SourceOutcome{{
						Source: sharedKey,
						Error:  "A本轮失败: https://shared.example.com/sub?token=attemptSecret",
					}},
				}, errors.New("拉取失败: https://shared.example.com/sub?token=errSecret")
			}
			return []check.Result{testNodeResult("a1", sharedRaw)}, nil, check.GroupOutcome{
				Candidates: 11,
				Sources: []proxies.SourceOutcome{{
					Source: sharedKey,
					Error:  "A完成失败: https://shared.example.com/sub?token=completedSecretA",
				}},
			}, nil
		case "group-b":
			return []check.Result{testNodeResult("b1", sharedRaw), testNodeResult("b2", sharedRaw)}, nil, check.GroupOutcome{
				Candidates: 22,
				Sources: []proxies.SourceOutcome{{
					Source: sharedKey,
					Error:  "B完成失败: https://shared.example.com/sub?token=completedSecretB",
				}},
			}, nil
		default:
			return nil, nil, check.GroupOutcome{}, errors.New("unexpected group: " + grp.Name)
		}
	})

	if err := app.checkProxies(""); err != nil {
		t.Fatalf("首轮全量检查不应返回错误: %v", err)
	}
	failA = true
	if err := app.checkProxies("group-a"); err != nil {
		t.Fatalf("A 单组失败轮不应让 checkProxies 返回错误: %v", err)
	}

	body, resp := callGroupStats(t, app)
	a, ok := resp.Groups["group-a"]
	if !ok {
		t.Fatalf("响应缺少 group-a: %s", body)
	}
	if a.Completed == nil || a.Completed.Round != 1 {
		t.Fatalf("A 旧完成轮次应保留为 1，实际 completed=%+v", a.Completed)
	}
	if a.Completed.FinishedAt == "" {
		t.Fatal("A 的 completed.finishedAt 不得为空")
	}
	if a.Total != 1 || a.Alive != 1 || !a.HasData {
		t.Fatalf("A 顶层计数应来自旧完成（total=1 alive=1 hasData=true），实际 %+v", a)
	}
	if msg, ok := sourceError(a, sharedKey); !ok || !strings.Contains(msg, "A完成失败") {
		t.Fatalf("A 顶层来源错误应只来自 A 的完成，实际 ok=%v msg=%q", ok, msg)
	} else if strings.Contains(msg, "本轮失败") {
		t.Fatalf("A 顶层来源错误不应混入本轮失败: %q", msg)
	}
	if a.Run == nil || a.Run.State != "failed" || a.Run.Round != 2 || a.Run.Candidates != 7 {
		t.Fatalf("A 的 run 应显示本轮失败（round=2 state=failed candidates=7），实际 %+v", a.Run)
	}
	if !strings.Contains(a.Run.Error, "拉取失败") {
		t.Fatalf("A 的 run.error 应包含脱敏后的错误原因，实际 %q", a.Run.Error)
	}
	if len(a.Run.Sources) != 1 || a.Run.Sources[0].Source != sharedKey || !strings.Contains(a.Run.Sources[0].Error, "A本轮失败") {
		t.Fatalf("A 的 run.sources 应带本轮失败来源，实际 %+v", a.Run.Sources)
	}
	if _, err := time.Parse(LogTimeFormat, a.Run.StartedAt); err != nil {
		t.Fatalf("run.startedAt 应为 LogTimeFormat: %q err=%v", a.Run.StartedAt, err)
	}
	if _, err := time.Parse(LogTimeFormat, a.Run.FinishedAt); err != nil {
		t.Fatalf("run.finishedAt 应为 LogTimeFormat: %q err=%v", a.Run.FinishedAt, err)
	}

	b, ok := resp.Groups["group-b"]
	if !ok {
		t.Fatalf("响应缺少 group-b: %s", body)
	}
	if b.Completed == nil || b.Completed.Round != 1 || b.Total != 2 || b.Alive != 2 {
		t.Fatalf("B 顶层应来自 B 自己的完成（round=1 total=2 alive=2），实际 %+v", b)
	}
	if msg, ok := sourceError(b, sharedKey); !ok || !strings.Contains(msg, "B完成失败") {
		t.Fatalf("B 顶层来源错误应来自 B 自己的完成，实际 ok=%v msg=%q", ok, msg)
	}
	if b.Run == nil || b.Run.State != "completed" || b.Run.Candidates != 22 {
		t.Fatalf("B 的 run 应仍为完成态（candidates=22），实际 %+v", b.Run)
	}
	for _, leak := range []string{"sharedSecret", "completedSecretA", "completedSecretB", "attemptSecret", "errSecret", "proxy-user", "proxy-pass", "?token="} {
		if strings.Contains(body, leak) {
			t.Errorf("响应体泄漏了敏感片段 %q: %s", leak, body)
		}
	}
}

// TestGroupStatsKeepsCompletedErrorsAfterSubStatsReset 锁定完成快照不依赖活的 SubStats：
// 即使 resetSubStats 清空全局表，本轮已完成来源的错误仍在顶层可见。
func TestGroupStatsKeepsCompletedErrorsAfterSubStatsReset(t *testing.T) {
	raw := "https://broken.example.com/sub?token=resetSecret"
	key := proxies.CanonicalSourceKey(raw)
	app := newGroupRunsTestApp(t, []config.GroupConfig{{Name: "g1", URLs: []string{raw}}}, nil)
	stubCheckGroupForApp(t, func(grp config.ResolvedGroupConfig) ([]check.Result, []map[string]any, check.GroupOutcome, error) {
		return []check.Result{testNodeResult("n1", raw)}, nil, check.GroupOutcome{
			Candidates: 5,
			Sources: []proxies.SourceOutcome{{
				Source: key,
				Error:  "网络超时: dial tcp 10.0.0.1:443: i/o timeout",
			}},
		}, nil
	})

	if err := app.checkProxies("g1"); err != nil {
		t.Fatalf("单组检查不应返回错误: %v", err)
	}
	resetSubStats()
	proxies.SubStatsMutex.Lock()
	remaining := len(proxies.SubStats)
	proxies.SubStatsMutex.Unlock()
	if remaining != 0 {
		t.Fatalf("测试前提失败：resetSubStats 后应无全局条目，实际 %d", remaining)
	}

	body, resp := callGroupStats(t, app)
	g := resp.Groups["g1"]
	if g.Completed == nil || g.Run == nil || g.Run.State != "completed" || g.Completed.Round != g.Run.Round {
		t.Fatalf("完成记录应带同轮 run/completed，实际 run=%+v completed=%+v body=%s", g.Run, g.Completed, body)
	}
	if msg, ok := sourceError(g, key); !ok || !strings.Contains(msg, "i/o timeout") {
		t.Fatalf("resetSubStats 后顶层来源错误仍应来自完成快照，实际 ok=%v msg=%q body=%s", ok, msg, body)
	}
	if strings.Contains(body, "resetSecret") {
		t.Fatalf("响应体泄漏了来源 token: %s", body)
	}
}

// TestSingleGroupCompletionDoesNotOverwriteOtherGroups 锁定单组重跑只替换目标组：
// B 的完成轮次与摘要更新，A 的完成轮次、摘要与错误完全不变。
func TestSingleGroupCompletionDoesNotOverwriteOtherGroups(t *testing.T) {
	rawA := "https://a.example.com/sub?token=secretA"
	rawB := "https://b.example.com/sub?token=secretB"
	keyA := proxies.CanonicalSourceKey(rawA)
	keyB := proxies.CanonicalSourceKey(rawB)
	app := newGroupRunsTestApp(t, []config.GroupConfig{
		{Name: "A", URLs: []string{rawA}},
		{Name: "B", URLs: []string{rawB}},
	}, nil)
	rerunB := false
	stubCheckGroupForApp(t, func(grp config.ResolvedGroupConfig) ([]check.Result, []map[string]any, check.GroupOutcome, error) {
		switch grp.Name {
		case "A":
			return []check.Result{testNodeResult("a1", rawA)}, nil, check.GroupOutcome{
				Candidates: 3,
				Sources:    []proxies.SourceOutcome{{Source: keyA, Error: "A 失败原因"}},
			}, nil
		case "B":
			if rerunB {
				return []check.Result{testNodeResult("b1", rawB), testNodeResult("b2", rawB)}, nil, check.GroupOutcome{
					Candidates: 9,
					Sources:    []proxies.SourceOutcome{{Source: keyB, Error: "B 新失败原因"}},
				}, nil
			}
			return []check.Result{testNodeResult("b1", rawB)}, nil, check.GroupOutcome{
				Candidates: 4,
				Sources:    []proxies.SourceOutcome{{Source: keyB, Error: "B 旧失败原因"}},
			}, nil
		default:
			return nil, nil, check.GroupOutcome{}, errors.New("unexpected group: " + grp.Name)
		}
	})

	if err := app.checkProxies(""); err != nil {
		t.Fatalf("首轮全量检查不应返回错误: %v", err)
	}
	_, before := callGroupStats(t, app)
	aBefore, ok := before.Groups["A"]
	if !ok || aBefore.Completed == nil || aBefore.Run == nil || aBefore.Run.State != "completed" {
		t.Fatalf("A 首轮应有完成记录，实际 %+v", aBefore)
	}
	bBefore, ok := before.Groups["B"]
	if !ok || bBefore.Completed == nil || bBefore.Total != 1 || bBefore.Alive != 1 {
		t.Fatalf("B 首轮应有完成记录且 total=1 alive=1，实际 %+v", bBefore)
	}

	rerunB = true
	if err := app.checkProxies("B"); err != nil {
		t.Fatalf("B 单组重跑不应返回错误: %v", err)
	}
	_, after := callGroupStats(t, app)
	aAfter := after.Groups["A"]
	if !reflect.DeepEqual(aBefore, aAfter) {
		t.Fatalf("单组 B 重跑改变了 A 的统计\n前: %+v\n后: %+v", aBefore, aAfter)
	}
	bAfter := after.Groups["B"]
	if bAfter.Completed == nil || bAfter.Completed.Round <= bBefore.Completed.Round {
		t.Fatalf("B 的完成轮次应前进：前 %+v 后 %+v", bBefore.Completed, bAfter.Completed)
	}
	if bAfter.Total != 2 || bAfter.Alive != 2 || bAfter.Run == nil || bAfter.Run.Round != bAfter.Completed.Round || bAfter.Run.Candidates != 9 {
		t.Fatalf("B 的摘要与 run 应替换为本轮结果，实际 %+v", bAfter)
	}
	if msg, ok := sourceError(bAfter, keyB); !ok || !strings.Contains(msg, "B 新失败原因") {
		t.Fatalf("B 顶层来源错误应更新，实际 ok=%v msg=%q", ok, msg)
	}
	if msg, ok := sourceError(aAfter, keyA); !ok || !strings.Contains(msg, "A 失败原因") {
		t.Fatalf("A 的来源错误应保持，实际 ok=%v msg=%q", ok, msg)
	}
}

// TestGroupStatsRestartHasNoRunOrCompleted 锁定重启后只有磁盘视图可读：
// 没有 run/completed 时不得把旧文件解释成本轮完成。
func TestGroupStatsRestartHasNoRunOrCompleted(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	raw := "https://restart.example.com/sub?token=restartSecret"
	key := proxies.CanonicalSourceKey(raw)
	config.Store(&config.Config{
		OutputDir:  dir,
		ListenPort: ":18199",
		Groups:     []config.GroupConfig{{Name: "g1", URLs: []string{raw}}},
	})
	writeStatsFixture(t, dir, "g1", `{"group":"g1","total":2,"alive":1,"skipped":1,"slow":0,"nodes":[{"name":"n1","type":"ss","state":"alive","source":"https://restart.example.com/sub"},{"name":"n2","type":"ss","state":"skipped","source":"https://restart.example.com/sub"}]}`)

	body, resp := callGroupStats(t, &App{})
	g := resp.Groups["g1"]
	if !g.HasData || g.Total != 2 || g.Alive != 1 || g.Skipped != 1 {
		t.Fatalf("磁盘视图应仍可读（total=2 alive=1 skipped=1），实际 %+v body=%s", g, body)
	}
	if g.Run != nil || g.Completed != nil {
		t.Fatalf("重启后不应有 run/completed，实际 run=%+v completed=%+v", g.Run, g.Completed)
	}
	if strings.Contains(body, `"run"`) || strings.Contains(body, `"completed"`) {
		t.Fatalf("响应体不应含 run/completed 字段: %s", body)
	}
	if msg, ok := sourceError(g, key); !ok || msg != "" {
		t.Fatalf("重启后来源应存在且无完成错误，实际 ok=%v msg=%q", ok, msg)
	}
}

// TestGroupStatsViewWriteFailureDoesNotOverwriteCompleted 锁定视图发布失败只改 run：
// 第一轮真实 SaveGroup 产生的完成摘要保留，第二轮失败候选与错误只在 run 中。
func TestGroupStatsViewWriteFailureDoesNotOverwriteCompleted(t *testing.T) {
	raw1 := "https://first.example.com/sub?token=firstSecret"
	raw2 := "https://second.example.com/sub?token=secondSecret"
	key1 := proxies.CanonicalSourceKey(raw1)
	key2 := proxies.CanonicalSourceKey(raw2)
	app := newGroupRunsTestApp(t, []config.GroupConfig{{Name: "g", URLs: []string{raw1}}}, nil)
	calls := 0
	stubCheckGroupForApp(t, func(grp config.ResolvedGroupConfig) ([]check.Result, []map[string]any, check.GroupOutcome, error) {
		calls++
		if calls == 1 {
			return []check.Result{testNodeResult("n1", raw1)}, nil, check.GroupOutcome{
				Candidates: 3,
				Sources:    []proxies.SourceOutcome{{Source: key1, Error: "第一轮来源错误"}},
			}, nil
		}
		return []check.Result{testNodeResult("n1", raw2), testNodeResult("n2", raw2)}, nil, check.GroupOutcome{
			Candidates: 9,
			Sources:    []proxies.SourceOutcome{{Source: key2, Error: "第二轮来源错误"}},
		}, nil
	})

	if err := app.checkProxies("g"); err != nil {
		t.Fatalf("第一轮检查不应返回错误: %v", err)
	}
	_, first := callGroupStats(t, app)
	g1 := first.Groups["g"]
	if g1.Completed == nil || g1.Run == nil || g1.Run.State != "completed" ||
		g1.Total != 1 || g1.Alive != 1 || g1.Run.Candidates != 3 {
		t.Fatalf("第一轮应完成并发布摘要（total=1 alive=1 candidates=3），实际 %+v", g1)
	}
	firstRound := g1.Completed.Round

	viewPath := filepath.Join(config.Current().OutputDir, "groups", "g", "nodes-view.json")
	if err := os.Remove(viewPath); err != nil {
		t.Fatalf("移除第一轮 nodes-view 失败: %v", err)
	}
	if err := os.MkdirAll(viewPath, 0o755); err != nil {
		t.Fatalf("创建占位目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(viewPath, "keep"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("写入目录占位内容失败: %v", err)
	}

	if err := app.checkProxies("g"); err != nil {
		t.Fatalf("第二轮检查不应返回错误: %v", err)
	}
	_, second := callGroupStats(t, app)
	g2 := second.Groups["g"]
	if g2.Run == nil || g2.Run.State != "failed" {
		t.Fatalf("视图写入失败应把第二轮 run 标为 failed，实际 %+v", g2.Run)
	}
	if !strings.Contains(g2.Run.Error, "节点视图写入失败") {
		t.Fatalf("run.error 应指向节点视图写入失败，实际 %q", g2.Run.Error)
	}
	if g2.Run.Round <= firstRound || g2.Run.Candidates != 9 {
		t.Fatalf("run 应为本轮失败（round>%d candidates=9），实际 %+v", firstRound, g2.Run)
	}
	if g2.Completed == nil || g2.Completed.Round != firstRound {
		t.Fatalf("completed.round 应保持第一轮 %d，实际 %+v", firstRound, g2.Completed)
	}
	if g2.Total != 1 || g2.Alive != 1 {
		t.Fatalf("顶层计数应仍为第一轮（total=1 alive=1），实际 total=%d alive=%d", g2.Total, g2.Alive)
	}
	if msg, ok := sourceError(g2, key1); !ok || !strings.Contains(msg, "第一轮来源错误") {
		t.Fatalf("顶层来源应仍带第一轮错误，实际 ok=%v msg=%q", ok, msg)
	}
	if msg, ok := sourceError(g2, key2); ok && strings.Contains(msg, "第二轮来源错误") {
		t.Fatalf("顶层来源不应改成第二轮失败错误，实际 %q", msg)
	}
	if len(g2.Run.Sources) != 1 || g2.Run.Sources[0].Source != key2 || !strings.Contains(g2.Run.Sources[0].Error, "第二轮来源错误") {
		t.Fatalf("run.sources 应带本轮来源错误，实际 %+v", g2.Run.Sources)
	}
}

// TestFullRoundKeepsCompletedSourceErrorsAfterReset 锁定真实全量轮次的收尾：
// 末尾 resetSubStats 清空全局表后，完成摘要里的来源错误仍在；下一次单组入口清表也不抹它。
func TestFullRoundKeepsCompletedSourceErrorsAfterReset(t *testing.T) {
	raw := "https://partial.example.com/feed?token=hidden"
	key := proxies.CanonicalSourceKey(raw)
	disabled := false
	app := newGroupRunsTestApp(t, []config.GroupConfig{
		{Name: "g1", URLs: []string{raw}},
		{Name: "other", Enabled: &disabled, URLs: []string{"https://other.example.com/feed"}},
	}, nil)
	stubCheckGroupForApp(t, func(grp config.ResolvedGroupConfig) ([]check.Result, []map[string]any, check.GroupOutcome, error) {
		if grp.Name != "g1" {
			return nil, nil, check.GroupOutcome{}, errors.New("禁用组不应进入检测: " + grp.Name)
		}
		return []check.Result{testNodeResult("alive-1", raw)}, nil, check.GroupOutcome{
			Candidates: 4,
			Sources: []proxies.SourceOutcome{{
				Source: key,
				Error:  "部分来源失败: https://partial.example.com/feed?token=hidden",
			}},
		}, nil
	})

	if err := app.checkProxies(""); err != nil {
		t.Fatalf("全量检查不应返回错误: %v", err)
	}
	proxies.SubStatsMutex.Lock()
	afterFull := len(proxies.SubStats)
	proxies.SubStatsMutex.Unlock()
	if afterFull != 0 {
		t.Fatalf("全量轮末尾应清空全局 SubStats，实际还剩 %d 条", afterFull)
	}

	body, first := callGroupStats(t, app)
	g1 := first.Groups["g1"]
	if g1.Run == nil || g1.Run.State != "completed" || g1.Completed == nil ||
		g1.Completed.Round != g1.Run.Round || g1.Run.Round != 1 {
		t.Fatalf("全量轮后应完成且 run/completed 同轮（round=1），实际 run=%+v completed=%+v body=%s", g1.Run, g1.Completed, body)
	}
	if g1.Run.Candidates != 4 {
		t.Fatalf("candidates 应为本轮值 4，实际 %d", g1.Run.Candidates)
	}
	if g1.Total != 1 || g1.Alive != 1 || !g1.HasData {
		t.Fatalf("顶层计数应来自真实 SaveGroup 产物（total=1 alive=1），实际 %+v", g1)
	}
	if msg, ok := sourceError(g1, key); !ok || !strings.Contains(msg, "部分来源失败") {
		t.Fatalf("全量轮 resetSubStats 后顶层来源错误应仍在，实际 ok=%v msg=%q body=%s", ok, msg, body)
	}
	if strings.Contains(body, "hidden") || strings.Contains(body, "?token=") {
		t.Fatalf("响应体泄漏了来源 token: %s", body)
	}

	// 下一次单组入口（这里目标是禁用组）同样会在入口清空 SubStats，但不得抹掉 g1 的完成记录。
	if err := app.checkProxies("other"); err != nil {
		t.Fatalf("禁用组单组入口不应返回错误: %v", err)
	}
	proxies.SubStatsMutex.Lock()
	afterSingleEntry := len(proxies.SubStats)
	proxies.SubStatsMutex.Unlock()
	if afterSingleEntry != 0 {
		t.Fatalf("单组入口应清空全局 SubStats，实际还剩 %d 条", afterSingleEntry)
	}
	_, second := callGroupStats(t, app)
	g1After := second.Groups["g1"]
	if !reflect.DeepEqual(g1, g1After) {
		t.Fatalf("下一次单组入口不得改变 g1 的完成统计\n前: %+v\n后: %+v", g1, g1After)
	}
}

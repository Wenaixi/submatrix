package app

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/gin-gonic/gin"
)

// sourceStat 是单条订阅链接在当前组最近一轮检测里的节点对照。
type sourceStat struct {
	Source    string         `json:"source"`
	Total     int            `json:"total"`
	Alive     int            `json:"alive"`
	Skipped   int            `json:"skipped"`
	Slow      int            `json:"slow"`
	Protocols map[string]int `json:"protocols,omitempty"`
	// Error 是本轮拉取这条来源失败的原因，取自 SubStat.ErrMsg（已在写入侧脱敏）。
	//
	// 没有它时，界面只能显示「0 节点」，用户无从判断是链接失效、代理不通还是
	// 被墙——三种情况的修法完全不同。这份数据本来就存在（group_fetch 的 8 个
	// 失败分支都会写 ErrMsg），只是没往这个接口传。
	Error string `json:"error,omitempty"`
}

// groupStat 是一组节点统计与按订阅来源拆分的明细。
type groupStat struct {
	Total   int `json:"total"`
	Alive   int `json:"alive"`
	Skipped int `json:"skipped"`
	Slow    int `json:"slow"`
	// SkipReasons 按固定四个原因码汇总 skipped 与未知状态，缺省值全为 0。
	SkipReasons map[string]int `json:"skipReasons"`
	HasData     bool           `json:"hasData"`
	// SourcesKnown 标记 nodes-view 里的节点是否带 source 字段：
	// 旧版产物整组都有总量但没有任何来源归属，前端据此提示「重新检测后可见」。
	SourcesKnown bool         `json:"sourcesKnown"`
	UpdatedAt    string       `json:"updatedAt,omitempty"`
	Sources      []sourceStat `json:"sources"`
	// Run 是最近一次检测尝试；Completed 是最近一次成功完成的轮次元数据。
	// 两者只来自 App 的组级快照，读接口不会触发拉取或读活 SubStats。
	Run       *groupAttemptView   `json:"run,omitempty"`
	Completed *groupCompletedView `json:"completed,omitempty"`
}

// nodesViewFile 只解出统计接口需要的字段；nodeViewPayload 在 save 包未导出。
type nodesViewFile struct {
	Total   int `json:"total"`
	Alive   int `json:"alive"`
	Skipped int `json:"skipped"`
	Slow    int `json:"slow"`
	Nodes   []struct {
		State      string `json:"state"`
		Source     string `json:"source"`
		Type       string `json:"type"`
		ReasonCode string `json:"reason_code"`
	} `json:"nodes"`
}

// nodesViewCacheEntry 是一个组 nodes-view.json 的解析结果快照。
type nodesViewCacheEntry struct {
	modTime time.Time
	size    int64
	view    nodesViewFile
}

// nodesViewCache 缓存各组 nodes-view.json 的解析结果。
// 失效条件是「路径 + mtime + size」变化（与 sub_info.go 的 reportFallbackCache
// 同型）：产物一更新就重新解析，不引入固定 TTL。前端每 5 秒轮询统计接口，
// 而每组产物在两次检测之间完全不变，逐次整份 Unmarshal 是纯浪费。
// 条目数等于组数；组改名会留下旧条目，量级可忽略。
var nodesViewCache struct {
	mu      sync.Mutex
	entries map[string]nodesViewCacheEntry
}

// loadNodesView 读取并解析一个组的 nodes-view.json，命中缓存时直接复用。
// modTime 供 UpdatedAt 展示；ok=false 表示文件缺失或内容损坏。
func loadNodesView(path string) (view nodesViewFile, modTime time.Time, ok bool) {
	st, err := os.Stat(path)
	if err != nil {
		return nodesViewFile{}, time.Time{}, false
	}
	nodesViewCache.mu.Lock()
	if e, hit := nodesViewCache.entries[path]; hit && e.size == st.Size() && e.modTime.Equal(st.ModTime()) {
		nodesViewCache.mu.Unlock()
		return e.view, e.modTime, true
	}
	nodesViewCache.mu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return nodesViewFile{}, st.ModTime(), false
	}
	var v nodesViewFile
	if err := json.Unmarshal(data, &v); err != nil {
		return nodesViewFile{}, st.ModTime(), false
	}
	nodesViewCache.mu.Lock()
	if nodesViewCache.entries == nil {
		nodesViewCache.entries = make(map[string]nodesViewCacheEntry)
	}
	nodesViewCache.entries[path] = nodesViewCacheEntry{modTime: st.ModTime(), size: st.Size(), view: v}
	nodesViewCache.mu.Unlock()
	return v, st.ModTime(), true
}

// groupSourceKeys 把组配置里的来源按实际拉取口径归一成有序、去重的净键：
// 远程 URL 用 proxy.CanonicalSourceKey（相对引用先展开为站内入口再脱敏），
// 本地内容固定为 local://<组名>，与 FetchGroupProxies 写入节点的 sub_url 一致。
func groupSourceKeys(grp config.ResolvedGroupConfig) []string {
	keys := make([]string, 0, len(grp.URLs)+1)
	seen := make(map[string]bool, len(grp.URLs)+1)
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		keys = append(keys, k)
	}
	for _, raw := range grp.URLs {
		u := strings.TrimSpace(raw)
		if u == "" || strings.HasPrefix(u, "#") {
			continue
		}
		add(proxies.CanonicalSourceKey(u))
	}
	if strings.TrimSpace(grp.LocalContent) != "" {
		add("local://" + grp.Name)
	}
	return keys
}

// aggregateGroupStat 读取一个组的 nodes-view.json 并汇总来源对照（纯磁盘）。
// 文件缺失或损坏只降级成 HasData=false，不让整个统计接口 500。
// 来源错误只属于组级完成/失败快照，本函数不读取活的 SubStats。
func aggregateGroupStat(outputPath string, grp config.ResolvedGroupConfig) groupStat {
	keys := groupSourceKeys(grp)
	stat := groupStat{
		Sources:     make([]sourceStat, 0, len(keys)),
		SkipReasons: utils.NewSkipReasons(),
	}

	path, within := resolveGroupFile(outputPath, grp.Name, "nodes-view.json")
	var view nodesViewFile
	var modTime time.Time
	loaded := false
	if within {
		view, modTime, loaded = loadNodesView(path)
	}
	if loaded {
		stat.HasData = true
		stat.Total = view.Total
		stat.Alive = view.Alive
		stat.Skipped = view.Skipped
		stat.Slow = view.Slow
		stat.UpdatedAt = modTime.Format(LogTimeFormat)
		agg := make(map[string]*sourceStat)
		seen := make(map[string]bool, len(keys))
		for _, k := range keys {
			seen[k] = true
		}
		for _, n := range view.Nodes {
			src := strings.TrimSpace(n.Source)
			if src == "" {
				continue
			}
			// 读取磁盘旧文件时再脱敏一次：兼容旧版写入的带 token/userinfo 来源。
			src = proxies.CanonicalSourceKey(src)
			stat.SourcesKnown = true
			st := agg[src]
			if st == nil {
				st = &sourceStat{Source: src, Protocols: make(map[string]int)}
				agg[src] = st
			}
			if !seen[src] {
				seen[src] = true
				keys = append(keys, src)
			}
			st.Total++
			switch n.State {
			case "alive":
				st.Alive++
			case "slow":
				st.Slow++
			default:
				// 未知状态与 save.buildNodeViewPayload 同口径归入 skipped，保住 total 不变式。
				st.Skipped++
				stat.SkipReasons[utils.NormalizeNodeSkipReason(n.ReasonCode)]++
			}
			if t := strings.TrimSpace(n.Type); t != "" {
				st.Protocols[t]++
			}
		}
		for _, k := range keys {
			if a := agg[k]; a != nil {
				stat.Sources = append(stat.Sources, *a)
			} else {
				stat.Sources = append(stat.Sources, sourceStat{Source: k})
			}
		}
		return stat
	}

	// 没有可用产物（未检测 / 文件缺失 / 损坏）：配置过的来源仍逐条列零统计，
	// 前端每条订阅链接都能显示独立的「尚未检测 / 0 节点」块。
	for _, k := range keys {
		stat.Sources = append(stat.Sources, sourceStat{Source: k})
	}
	return stat
}

// getGroupStats 返回各组「总节点 / 可用 / 跳过 / 慢速」与每条订阅链接的对照统计。
//
// 一次请求只取一份组运行快照：有完成记录的组用冻结摘要，没有完成记录才读盘。
// 不读历史池、不返回节点明细，供分组表格与抽屉/节点面板轻量轮询。
func (app *App) getGroupStats(c *gin.Context) {
	runs := app.snapshotGroupRuns()
	out := make(map[string]groupStat)
	groups := config.EffectiveGroups(*config.Current())
	if len(groups) == 0 {
		c.JSON(http.StatusOK, gin.H{"groups": out})
		return
	}
	saver, err := method.NewLocalSaver()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取输出目录失败"})
		return
	}
	for _, grp := range groups {
		// 组名来自配置，仍校验字符集：拼路径前挡住手工改配置写出的 ../ 之类路径。
		if !groupNamePattern.MatchString(grp.Name) {
			continue
		}
		rec, ok := runs[grp.Name]
		var stat groupStat
		if ok && rec.Completed != nil {
			// 有完成记录的组只读冻结摘要，不再读盘或活 SubStats。
			stat = cloneGroupStat(rec.Completed.Stat)
			stat.Completed = &groupCompletedView{
				Round:      rec.Completed.Round,
				FinishedAt: rec.Completed.FinishedAt,
			}
		} else {
			// 没有完成记录（含重启后）才允许读盘；Completed 保持 nil，前端显示未知。
			stat = aggregateGroupStat(saver.OutputPath, grp)
		}
		if ok {
			stat.Run = cloneGroupAttempt(rec.Attempt)
		}
		out[grp.Name] = stat
	}
	c.JSON(http.StatusOK, gin.H{"groups": out})
}

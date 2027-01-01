package app

import (
	"strings"
	"time"

	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
	"github.com/Wenaixi/submatrix/utils"
)

// groupSourceOutcome 是组级运行快照里的单条来源结果：净键与已脱敏错误。
type groupSourceOutcome struct {
	Source string `json:"source"`
	Error  string `json:"error,omitempty"`
}

// groupAttemptView 是最近一次组检测尝试的对外视图。
type groupAttemptView struct {
	Round      uint64               `json:"round"`
	State      string               `json:"state"` // running|completed|failed|aborted
	StartedAt  string               `json:"startedAt"`
	FinishedAt string               `json:"finishedAt,omitempty"`
	Error      string               `json:"error,omitempty"`
	Candidates int                  `json:"candidates"`
	Sources    []groupSourceOutcome `json:"sources,omitempty"`
}

// groupCompletedView 是最近一次成功完成的轮次元数据。
type groupCompletedView struct {
	Round      uint64 `json:"round"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

// groupCompleted 是内部完成记录：Stat 是紧凑摘要，Run/Completed 永远为 nil。
type groupCompleted struct {
	Round      uint64
	FinishedAt string
	Stat       groupStat
}

// groupRunRecord 是一个组的最近尝试与最近成功完成。
type groupRunRecord struct {
	Attempt   *groupAttemptView
	Completed *groupCompleted
}

// nextGroupRound 递增并返回进程内组轮次号；每个 checkProxies 入口只调一次。
func (app *App) nextGroupRound() uint64 {
	app.groupRunsMu.Lock()
	defer app.groupRunsMu.Unlock()
	app.groupRound++
	return app.groupRound
}

// beginGroupAttempt 标记某组在本轮实际开始检测，只替换 attempt 并保留旧 completed。
func (app *App) beginGroupAttempt(round uint64, name string) {
	if name == "" {
		return
	}
	now := time.Now().Format(LogTimeFormat)
	app.groupRunsMu.Lock()
	defer app.groupRunsMu.Unlock()
	if app.groupRuns == nil {
		app.groupRuns = make(map[string]groupRunRecord)
	}
	rec := app.groupRuns[name]
	rec.Attempt = &groupAttemptView{Round: round, State: "running", StartedAt: now}
	app.groupRuns[name] = rec
}

// finishGroupAttempt 写入一次尝试的终态；仅 completed 且有摘要时同时替换完成记录。
func (app *App) finishGroupAttempt(round uint64, name, state, message string, candidates int, sources []proxies.SourceOutcome, completed *groupStat) {
	if name == "" {
		return
	}
	now := time.Now().Format(LogTimeFormat)
	redacted := redactPreviewErrText(strings.TrimSpace(message))
	outcome := groupSourceOutcomes(sources)
	var summary *groupCompleted
	if state == "completed" && completed != nil {
		cloned := cloneGroupStat(*completed)
		cloned.Run = nil
		cloned.Completed = nil
		summary = &groupCompleted{Round: round, FinishedAt: now, Stat: cloned}
	}

	app.groupRunsMu.Lock()
	defer app.groupRunsMu.Unlock()
	if app.groupRuns == nil {
		app.groupRuns = make(map[string]groupRunRecord)
	}
	rec := app.groupRuns[name]
	started := now
	if rec.Attempt != nil && rec.Attempt.Round == round {
		started = rec.Attempt.StartedAt
	}
	rec.Attempt = &groupAttemptView{
		Round:      round,
		State:      state,
		StartedAt:  started,
		FinishedAt: now,
		Error:      redacted,
		Candidates: candidates,
		Sources:    outcome,
	}
	if summary != nil {
		rec.Completed = summary
	}
	app.groupRuns[name] = rec
}

// finishOpenGroupAttempts 只收尾同 round 仍为 running 的尝试；不改动 completed 或新轮尝试。
func (app *App) finishOpenGroupAttempts(round uint64, state, message string) {
	now := time.Now().Format(LogTimeFormat)
	redacted := redactPreviewErrText(strings.TrimSpace(message))
	app.groupRunsMu.Lock()
	defer app.groupRunsMu.Unlock()
	for name, rec := range app.groupRuns {
		if rec.Attempt == nil || rec.Attempt.Round != round || rec.Attempt.State != "running" {
			continue
		}
		updated := *rec.Attempt
		updated.State = state
		updated.FinishedAt = now
		updated.Error = redacted
		rec.Attempt = &updated
		app.groupRuns[name] = rec
	}
}

// snapshotGroupRuns 在锁内深拷贝所有组的尝试与完成记录，返回调用方独享的副本。
func (app *App) snapshotGroupRuns() map[string]groupRunRecord {
	app.groupRunsMu.Lock()
	defer app.groupRunsMu.Unlock()
	out := make(map[string]groupRunRecord, len(app.groupRuns))
	for name, rec := range app.groupRuns {
		out[name] = groupRunRecord{
			Attempt:   cloneGroupAttempt(rec.Attempt),
			Completed: cloneGroupCompleted(rec.Completed),
		}
	}
	return out
}

// cloneGroupAttempt 深拷贝尝试视图及其来源切片。
func cloneGroupAttempt(attempt *groupAttemptView) *groupAttemptView {
	if attempt == nil {
		return nil
	}
	out := *attempt
	if attempt.Sources != nil {
		out.Sources = make([]groupSourceOutcome, len(attempt.Sources))
		copy(out.Sources, attempt.Sources)
	}
	return &out
}

// cloneGroupCompleted 深拷贝完成记录及摘要。
func cloneGroupCompleted(completed *groupCompleted) *groupCompleted {
	if completed == nil {
		return nil
	}
	return &groupCompleted{
		Round:      completed.Round,
		FinishedAt: completed.FinishedAt,
		Stat:       cloneGroupStat(completed.Stat),
	}
}

// cloneGroupStat 深拷贝统计摘要的来源切片、协议映射与跳过原因计数，并清掉 Run/Completed 元数据。
func cloneGroupStat(stat groupStat) groupStat {
	out := stat
	out.Run = nil
	out.Completed = nil
	out.SkipReasons = utils.NewSkipReasons()
	for reason, count := range stat.SkipReasons {
		if _, ok := out.SkipReasons[reason]; ok {
			out.SkipReasons[reason] = count
		}
	}
	if stat.Sources != nil {
		out.Sources = make([]sourceStat, len(stat.Sources))
		for i, src := range stat.Sources {
			out.Sources[i] = src
			if src.Protocols != nil {
				protocols := make(map[string]int, len(src.Protocols))
				for name, n := range src.Protocols {
					protocols[name] = n
				}
				out.Sources[i].Protocols = protocols
			}
		}
	}
	return out
}

// groupSourceOutcomes 把本次组检测的来源结果转成脱敏、净键化的快照值。
func groupSourceOutcomes(sources []proxies.SourceOutcome) []groupSourceOutcome {
	if len(sources) == 0 {
		return nil
	}
	out := make([]groupSourceOutcome, 0, len(sources))
	for _, s := range sources {
		key := proxies.CanonicalSourceKey(strings.TrimSpace(s.Source))
		if key == "" {
			continue
		}
		out = append(out, groupSourceOutcome{
			Source: key,
			Error:  redactPreviewErrText(strings.TrimSpace(s.Error)),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// aggregateCompletedGroupStat 读取刚发布的 nodes-view，构造无 run 元数据的摘要，
// 再把本次 outcome 的错误只按同组净键挂到 Sources[].Error。
func aggregateCompletedGroupStat(outputPath string, grp config.ResolvedGroupConfig, sources []proxies.SourceOutcome) (groupStat, bool) {
	stat := aggregateGroupStat(outputPath, grp)
	if !stat.HasData {
		return groupStat{}, false
	}
	errorsBySource := make(map[string]string, len(sources))
	for _, s := range sources {
		key := proxies.CanonicalSourceKey(strings.TrimSpace(s.Source))
		msg := redactPreviewErrText(strings.TrimSpace(s.Error))
		if key == "" || msg == "" {
			continue
		}
		errorsBySource[key] = msg
	}
	for i := range stat.Sources {
		if msg, ok := errorsBySource[stat.Sources[i].Source]; ok {
			stat.Sources[i].Error = msg
		}
	}
	return stat, true
}

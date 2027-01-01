package save

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// The output targets offered per group.
//
// Each entry pairs a client platform with the producer target name it resolves to
// and the file name written into the group directory.
//
// Keeping the list here, next to the writer, means adding a platform is a one-line
// change rather than a new branch somewhere else.
var multiFormatTargets = []struct {
	file   string
	target string
	desc   string
}{
	{"surge.conf", "surge", "Surge"},
	{"loon.conf", "loon", "Loon"},
	{"qx.conf", "qx", "Quantumult X"},
	{"singbox.json", "sing-box", "sing-box"},
	{"stash.yaml", "stash", "Stash"},
	{"egern.yaml", "egern", "Egern"},
}

// produceForTarget 是 producer.Produce 的测试注入点：生产路径直接调用真实实现，
// 测试用它构造「某一格式转换失败」的样本，断言其余五个新文件不被连带删除。
var produceForTarget = producer.Produce

// writeGroupMultiFormat writes one config file per supported client platform
// into dir (the group's output directory).
//
// Why this exists: without it the group products are mihomo YAML only, so Surge /
// Loon / QX / sing-box / Stash / Egern users have nothing to import. Sub-Store
// used to cover that; this replaces it with a local, offline conversion pass.
//
// Returns false when there is nothing to write, every target failed, or any target's
// stale file could not be removed. The bool only reports whether every target is
// known to be from the new generation or confirmed absent; callers must never use it
// to sweep the other formats.
func writeGroupMultiFormat(dir string, grp config.ResolvedGroupConfig, proxies []map[string]any) bool {
	if len(proxies) == 0 {
		removeMultiFormatTargets(dir, grp.Name)
		return false
	}

	ps := make([]model.Proxy, 0, len(proxies))
	skippedBadPort := 0
	for _, raw := range proxies {
		if raw == nil {
			continue
		}
		p := model.Normalize(raw)
		if !p.ValidPort() {
			skippedBadPort++
			continue
		}
		ps = append(ps, p)
	}
	if skippedBadPort > 0 {
		slog.Warn("端口非法节点已跳过，未写入多格式产物", "组", grp.Name, "数量", skippedBadPort)
	}
	if len(ps) == 0 {
		// S9：全坏 port（或入参非空但全被 ValidPort 滤掉）时删六旧文件，与零产出删旧口径一致；
		// 主产物 all.yaml 不在此加新闸（S1 零 alive 同代补建语义由 save.go 守）。
		removeMultiFormatTargets(dir, grp.Name)
		slog.Warn("多格式节点全被端口闸过滤，已移除六旧文件", "组", grp.Name)
		return false
	}

	opts := producer.Options{
		// The group products are handed to client apps, so internal bookkeeping
		// fields (_state, _subName, ...) must not leak into the config.
		DeleteUnderscoreFields: true,
	}

	wrote := false
	anyFail := false
	for _, t := range multiFormatTargets {
		targetPath := filepath.Join(dir, t.file)
		data, err := produceForTarget(ps, t.target, opts)
		if err != nil {
			// 转换失败时旧产物继续分发已死节点，必须删掉。
			// 但只有「旧文件可能仍在」才算跨代：删除成功（或本来就没有）时
			// 该格式只是缺文件，其余五个新文件必须保留；
			// 删除失败才置 anyFail，让整体返回 false，不触发其它目标的动作。
			switch rerr := os.Remove(targetPath); {
			case rerr == nil:
				slog.Error("生成客户端配置失败，已移除旧产物", "组", grp.Name, "格式", t.desc, "文件", t.file, "err", err)
			case os.IsNotExist(rerr):
				slog.Error("生成客户端配置失败，且无旧产物", "组", grp.Name, "格式", t.desc, "文件", t.file, "err", err)
			default:
				slog.Warn("生成失败且旧产物删除失败，旧文件仍会继续分发", "组", grp.Name, "格式", t.desc, "文件", t.file, "err", rerr)
				anyFail = true
			}
			continue
		}
		if len(data) == 0 {
			// 【修复 2026-12-12】本轮 alive 非空、但该平台白名单全空（整组 tuic 对 Surge）。
			// 原实现只 continue：上一轮的 surge.conf 继续把已淘汰节点分发给客户端，
			// 而 all.yaml 已是新内容，同一组目录里两套互相矛盾的节点列表。
			// 删除是更诚实的信号（客户端拿到 404，能看出「该平台本轮没有可用节点」）。
			//
			// 删除失败时旧产物仍在分发，必须按不同代处理（anyFail），
			// 不能因为其它格式写成功就让调用方误判六格式全部为新代。
			if rerr := os.Remove(targetPath); rerr != nil && !os.IsNotExist(rerr) {
				slog.Warn("本轮无该平台可用的节点，且旧产物删除失败", "组", grp.Name, "格式", t.desc, "文件", t.file, "err", rerr)
				anyFail = true
			} else {
				slog.Warn("本轮无该平台可用的节点，已移除旧产物", "组", grp.Name, "格式", t.desc, "文件", t.file)
			}
			continue
		}
		// 【修复 2026-12-04】改走原子写（DO-03）。
		// 主产物早就是「临时文件 + rename」，多格式产物却直接 os.WriteFile：
		// 进程在写 surge.conf 中途被杀时留下半截文件，客户端导入直接解析失败。
		// 用 WriteFileAtomic（失败只记 Warn，因为多格式是增强而非必需）。
		if !writeGroupFileAtomic(targetPath, data) {
			// 写失败的目标不能继续分发旧产物：旧文件与主产物不同代。
			// 与转换失败同一判据：只有删除失败（旧文件可能仍在）才置 anyFail，
			// 删除成功时该格式只是缺文件，其余五个新文件必须保留。
			if rerr := os.Remove(targetPath); rerr != nil && !os.IsNotExist(rerr) {
				slog.Warn("写入失败且旧产物无法删除", "组", grp.Name, "格式", t.desc, "文件", t.file, "err", rerr)
				anyFail = true
			}
			continue
		}
		wrote = true
	}
	// 各目标独立决定写/删/告警：单个目标失败不得连带删除其它新格式。
	// 返回 false 只表示未能确认全部目标为新代或已确认缺失，不是跨目标扫荡信号。
	return wrote && !anyFail
}

// removeMultiFormatTargets 逐目标删除六个旧格式产物；删除失败只告警点名文件，
// 不影响其它目标，也不触发额外的跨目标清理。
func removeMultiFormatTargets(dir, groupName string) {
	for _, t := range multiFormatTargets {
		if rerr := os.Remove(filepath.Join(dir, t.file)); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("旧多格式产物删除失败，仍会继续分发", "组", groupName, "文件", t.file, "err", rerr)
		}
	}
}

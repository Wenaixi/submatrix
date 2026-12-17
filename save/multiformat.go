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

// writeGroupMultiFormat writes one config file per supported client platform
// into dir (the group's output directory).
//
// Why this exists: without it the group products are mihomo YAML only, so Surge /
// Loon / QX / sing-box / Stash / Egern users have nothing to import. Sub-Store
// used to cover that; this replaces it with a local, offline conversion pass.
//
// Returns false when there is nothing to write or every target failed, so callers
// can tell "no output" apart from "wrote something".
func writeGroupMultiFormat(dir string, grp config.ResolvedGroupConfig, proxies []map[string]any) bool {
	if len(proxies) == 0 {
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
		for _, t := range multiFormatTargets {
			_ = os.Remove(filepath.Join(dir, t.file))
		}
		slog.Warn("多格式节点全被端口闸过滤，已移除六旧文件", "组", grp.Name)
		return false
	}

	opts := producer.Options{
		// The group products are handed to client apps, so internal bookkeeping
		// fields (_state, _subName, ...) must not leak into the config.
		DeleteUnderscoreFields: true,
	}

	wrote := false
	for _, t := range multiFormatTargets {
		data, err := producer.Produce(ps, t.target, opts)
		if err != nil {
			// 【修复 saveconv-11】与 len(data)==0 分支同口径：转换失败时删除旧文件并 Error 指明格式。
			// 此前只 Warn 后 continue：旧产物继续分发已死节点，而调用方仍按成功路径处理，
			// 与零节点分支「删旧文件防陈旧分发」的语义分叉。
			_ = os.Remove(filepath.Join(dir, t.file))
			slog.Error("生成客户端配置失败，已移除旧产物", "组", grp.Name, "格式", t.desc, "文件", t.file, "err", err)
			continue
		}
		if len(data) == 0 {
			// 【修复 2026-12-12】本轮 alive 非空、但该平台白名单全空（整组 tuic 对 Surge）。
			// 原实现只 continue：上一轮的 surge.conf 继续把已淘汰节点分发给客户端，
			// 而 all.yaml 已是新内容，同一组目录里两套互相矛盾的节点列表。
			// 删除是更诚实的信号（客户端拿到 404，能看出「该平台本轮没有可用节点」）。
			_ = os.Remove(filepath.Join(dir, t.file))
			slog.Warn("本轮无该平台可用的节点，已移除旧产物", "组", grp.Name, "格式", t.desc, "文件", t.file)
			continue
		}
		// 【修复 2026-12-04】改走原子写（DO-03）。
		// 主产物早就是「临时文件 + rename」，多格式产物却直接 os.WriteFile：
		// 进程在写 surge.conf 中途被杀时留下半截文件，客户端导入直接解析失败。
		// 用 WriteFileAtomic（失败只记 Warn，因为多格式是增强而非必需）。
		if !writeGroupFileAtomic(filepath.Join(dir, t.file), data) {
			continue
		}
		wrote = true
	}
	return wrote
}

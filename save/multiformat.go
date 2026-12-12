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
	for _, raw := range proxies {
		if raw == nil {
			continue
		}
		ps = append(ps, model.Normalize(raw))
	}
	if len(ps) == 0 {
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
			// 转换失败（外部故障/模板问题）时保留旧文件：删掉一份可能仍可用的配置
			// 比留一份旧配置更糟。真正需要清理的是下面「本轮该平台没有节点」的分支。
			slog.Warn("生成客户端配置失败", "组", grp.Name, "格式", t.desc, "err", err)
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

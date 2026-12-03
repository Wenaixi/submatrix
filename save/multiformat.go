package save

import (
	"log/slog"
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
			slog.Warn("生成客户端配置失败", "组", grp.Name, "格式", t.desc, "err", err)
			continue
		}
		if len(data) == 0 {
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

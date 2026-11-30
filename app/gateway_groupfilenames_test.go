package app

import "testing"

// TestGroupFileAllowedBoundary 固化 /group 端点的文件白名单边界。
//
// 这个白名单的边界曾经被我修错过一次（2026-11-30 的 C-26）：
// 当时照搬了 shareAllowedFiles（只放 all/all-raw），把 mihomo.yaml 也拒了。
// 但 /group 与「分享」的权限模型不同 —— 它多一层**订阅 token 鉴权**，
// 是给订阅客户端用的正式入口，CLAUDE.md §27.3 明写八个导出格式全部经由这里。
// 收紧后前端「复制订阅链接」对默认选中的 mihomo.yaml 返回 403，
// 而同一面板的「下载文件」走 /api/export 仍 200 —— 两个按钮行为不一致。
//
// 真正必须拒绝的是 history.yaml：它保留 sub_url，即上游机场的完整订阅地址，
// 会泄漏**比订阅 token 更值钱**的凭据。
func TestGroupFileAllowedBoundary(t *testing.T) {
	allowed := []string{
		"all.yaml", "all-raw.yaml", "mihomo.yaml",
		"surge.conf", "loon.conf", "qx.conf",
		"singbox.json", "stash.yaml", "egern.yaml",
	}
	for _, f := range allowed {
		if !groupFileAllowed(f) {
			t.Errorf("%s 是客户端正常产物，不该被拒绝（会导致复制订阅链接 403）", f)
		}
	}

	denied := []string{
		"history.yaml",          // 含上游 sub_url（完整订阅地址 + token）
		"nodes-view.json",       // 内部视图载荷，含 _state
		"../secret.yaml",        // 路径穿越
		"../../etc/passwd",      // 路径穿越
		"sub/all.yaml",          // 子路径
		"all.yaml/../../x.yaml", // 混合
		"",                      // 空
		"config.yaml",           // 非组产物
	}
	for _, f := range denied {
		if groupFileAllowed(f) {
			t.Errorf("%s 必须被拒绝", f)
		}
	}
}

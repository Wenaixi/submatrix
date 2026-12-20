package app

import "testing"

// TestLegacySubFileAllowedOnlyTokenFree 固化旧加密分享目录（output/sub）的窄白名单。
//
// 该目录是旧架构遗留产物，新 save 流程不会重写其中的文件，
// 因此不能套用现行 shareAllowedFiles（它放行 mihomo.yaml 的前提是落盘已剥 token）。
// 旧 mihomo.yaml 可能内嵌旧 api-key，history.yaml 保留上游订阅 URL，
// 两者都不得经分享密码下发。
func TestLegacySubFileAllowedOnlyTokenFree(t *testing.T) {
	allowed := []string{"all.yaml", "all-raw.yaml"}
	denied := []string{
		"mihomo.yaml", // 旧架构产物可能内嵌旧 api-key
		"history.yaml", // 保留上游订阅 URL（含 token）
		"nodes-view.json",
		"config.yaml",
		"secret.txt",
		"../config.yaml",
		"sub/yaml",
	}

	for _, f := range allowed {
		if !legacySubFileAllowed(f) {
			t.Errorf("%s 应在旧目录白名单", f)
		}
	}
	for _, f := range denied {
		if legacySubFileAllowed(f) {
			t.Errorf("%s 不应在旧目录白名单（可能泄漏凭据）", f)
		}
	}
}

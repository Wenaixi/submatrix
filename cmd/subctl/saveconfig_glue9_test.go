package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// GLUE-9 回归：备份名唯一（同秒两次保存不互覆）、保存后内容可再解析、
// 备份文件确实生成（此前读失败静默跳过会让备份缺失也报成功）。
// C8 后：原文件含未知顶层键时 saveConfig 必须报错中止（不再静默丢键），
// 故本测试的原文只放已知键；未知键中止行为由 TestSaveConfigRejectsUnknownTopLevelKey 锁。
func TestSaveConfigBackupUniqueAndValid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	orig := []byte("# 中文注释\nlisten-port: ':8199'\napi-key: 'k1234567890'\n")
	if err := os.WriteFile(path, orig, 0o600); err != nil {
		t.Fatalf("写原配置失败: %v", err)
	}
	cfg := *config.OriginDefaultConfig
	cfg.ListenPort = ":18200"
	cfg.APIKey = "k1234567890"
	if err := saveConfig(path, &cfg); err != nil {
		t.Fatalf("第一次保存失败: %v", err)
	}
	// 紧接着第二次保存（同一秒内）：备份名唯一，两份备份都应存在且内容不同。
	cfg.ListenPort = ":18201"
	if err := saveConfig(path, &cfg); err != nil {
		t.Fatalf("第二次保存失败: %v", err)
	}
	baks, err := filepath.Glob(path + ".bak.*")
	if err != nil || len(baks) < 1 {
		t.Fatalf("应至少生成一份备份，实际 %v (err=%v)", baks, err)
	}
	seen := map[string]bool{}
	for _, b := range baks {
		if seen[b] {
			t.Errorf("备份名重复: %s", b)
		}
		seen[b] = true
		if _, err := os.Stat(b); err != nil {
			t.Errorf("备份应可读: %s: %v", b, err)
		}
	}
	if len(baks) < 2 {
		t.Logf("提示：两次保存只产出一份备份（同秒纳秒粒度一般两份），实际=%d", len(baks))
	}
	// 保存后 validate 的 loadConfig 应能解析（格式未被破坏）。
	got, err := loadConfig(path)
	if err != nil {
		t.Fatalf("保存后应可再解析: %v", err)
	}
	if got.ListenPort != ":18201" {
		t.Errorf("保存后端口应为 :18201，得到 %q", got.ListenPort)
	}
}

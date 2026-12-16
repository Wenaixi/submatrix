package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R10 回归：subctl 保存路径与 WebUI（marshalGroupsBlock dropNil）同口径保住
// NameBlocks 三态。未配组（nil）经任意 set/toggle 落盘后重载仍为 nil，
// ResolveGroup 继承全局默认七块；显式空仍非 nil；自定义原样。
func TestSaveConfigPreservesNameBlocksTriState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	orig := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n  - name: nilg\n    urls: [https://a.example/x.yaml]\n  - name: emptyg\n    urls: [https://a.example/x.yaml]\n    name-blocks: []\n  - name: cust\n    urls: [https://a.example/x.yaml]\n    name-blocks:\n      - type: country\n"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatalf("写原配置失败: %v", err)
	}
	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatalf("加载原配置失败: %v", err)
	}
	if len(cfg.Groups) != 3 {
		t.Fatalf("原配置组数=%d want 3", len(cfg.Groups))
	}
	// 模拟一次与命名无关的 set（toggle 同样走 saveConfig）。
	cfg.ListenPort = ":18200"
	if err := saveConfig(path, cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读回文件失败: %v", err)
	}
	// 顶层全局默认块 1 处 + 显式空组 1 处 + 自定义组 1 处 = 3 处；
	// 未配组不得出现该键（出现即被洗成显式空，继承默认七块丢失）。
	if n := strings.Count(string(raw), "name-blocks:"); n != 3 {
		t.Errorf("应只有全局/显式空/自定义三处 name-blocks 键，实际 %d 处:\n%s", n, raw)
	}
	got, err := loadConfig(path)
	if err != nil {
		t.Fatalf("重载失败: %v", err)
	}
	if got.Groups[0].NameBlocks != nil {
		t.Errorf("未配组重载后应为 nil，实际 %#v", got.Groups[0].NameBlocks)
	}
	if eff := config.ResolveGroup(got.Groups[0], *got).EffectiveNameBlocks(); len(eff) != 7 {
		t.Errorf("未配组应继承默认七块，实际 len=%d %+v", len(eff), eff)
	}
	if got.Groups[1].NameBlocks == nil || len(got.Groups[1].NameBlocks) != 0 {
		t.Errorf("显式空组重载后应为非 nil 空切片，实际 %#v", got.Groups[1].NameBlocks)
	}
	if eff := config.ResolveGroup(got.Groups[1], *got).EffectiveNameBlocks(); eff != nil {
		t.Errorf("显式空组 EffectiveNameBlocks 应为 nil，实际 %+v", eff)
	}
	if len(got.Groups[2].NameBlocks) != 1 || got.Groups[2].NameBlocks[0].Type != config.NameBlockCountry {
		t.Errorf("自定义组往返不符: %+v", got.Groups[2].NameBlocks)
	}
}

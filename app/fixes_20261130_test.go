package app

import (
	"testing"

	"github.com/goccy/go-yaml"
)

// TestMigrationDoesNotCorruptGroupConfig 固化 2026-11-30 修的迁移缺陷。
//
// 原始缺陷（一个函数两个叠加 bug，都会静默破坏用户配置）：
//  1. rewriteRenameNode 只在 rename-node **之后**找同缩进的 enhanced-tag，
//     配置写 `enhanced-tag: false` 在 `rename-node: true` 之上时，
//     迁移会写出两个同缩进 enhanced-tag → goccy 报
//     `mapping key "enhanced-tag" already defined` → 服务再也起不来。
//  2. 扫描循环一直跑到文件末尾、没有块边界判断，会删掉**后续所有组**
//     同缩进的 enhanced-tag，让第二组及之后静默回退到全局默认。
func TestMigrationDoesNotCorruptGroupConfig(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		oldValue bool
	}{
		{
			name: "enhanced-tag 在前（原 P0 场景）",
			in: `groups:
  - name: free-a
    enabled: true
    enhanced-tag: false
    rename-node: true
  - name: free-b
    enabled: true
    enhanced-tag: false
`,
			oldValue: true,
		},
		{
			name: "多组各自独立，后续组不能被误删",
			in: `groups:
  - name: a
    rename-node: true
  - name: b
    enhanced-tag: false
    rename-node: true
`,
			oldValue: true,
		},
		{
			name: "rename-node: false 只删除旧键",
			in: `groups:
  - name: a
    enhanced-tag: true
    rename-node: false
`,
			oldValue: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := rewriteRenameNode(tc.in, tc.oldValue)

			// 断言一：产出必须能被 YAML 解析（重复键会让这一步失败）
			var m map[string]any
			if err := yaml.Unmarshal([]byte(out), &m); err != nil {
				t.Fatalf("迁移后 YAML 解析失败（很可能写出了重复键）: %v\n输出:\n%s", err, out)
			}

			gs, _ := m["groups"].([]any)
			if len(gs) == 0 {
				t.Fatalf("解析后没有 groups 段，输出:\n%s", out)
			}

			for i, g := range gs {
				gm, ok := g.(map[string]any)
				if !ok {
					t.Fatalf("组 %d 不是 map", i)
				}
				// 断言二：rename-node 必须被删除
				if _, exists := gm["rename-node"]; exists {
					t.Errorf("组 %d 仍残留 rename-node 键", i)
				}
			}

			// 断言三：第二组原有的 enhanced-tag 不能被跨块误删
			if len(gs) >= 2 {
				second, _ := gs[1].(map[string]any)
				if _, exists := second["enhanced-tag"]; !exists {
					t.Errorf("第二组的 enhanced-tag 被跨块误删了\n输出:\n%s", out)
				}
			}
		})
	}
}

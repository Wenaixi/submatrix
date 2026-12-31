package utils

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWithinDir 锁定词法判界的边界：子路径通过，兄弟目录/上级/自身拒绝。
func TestWithinDir(t *testing.T) {
	base := filepath.Join("output", "groups", "g1")
	cases := []struct {
		name   string
		dir    string
		target string
		want   bool
	}{
		{"直接子文件", base, filepath.Join(base, "all.yaml"), true},
		{"嵌套子路径", base, filepath.Join(base, "sub", "x.yaml"), true},
		{"兄弟目录同名前缀", base, filepath.Join("output", "groups", "g10", "x.yaml"), false},
		{"上级目录", base, filepath.Join("output", "groups", "all.yaml"), false},
		{"dir 自身", base, base, false},
		{"带点的子目录名", base, filepath.Join(base, "a..b", "x.yaml"), true},
		{"上级前缀但非边界", base, filepath.Join(base, "..x", "y.yaml"), true},
	}
	for _, tc := range cases {
		if got := WithinDir(tc.dir, tc.target); got != tc.want {
			t.Errorf("%s: WithinDir(%q,%q)=%v，期望 %v", tc.name, tc.dir, tc.target, got, tc.want)
		}
	}
}

// TestPathBoundaryHasSingleSource 锁定「词法判界内核只有一份」。
//
// 判据只能扫源码：行为上三处实现当前等价（app 的 validateUnderDir 与
// save 的 readFileWithinDir 已经委托 utils.WithinDir），但只有源码位置能区分
// 「已收成一处」和「又有人手抄一遍刚好抄对」。任何一处重新出现 filepath.Rel(
// 的手写判界，本测试立刻报红。
func TestPathBoundaryHasSingleSource(t *testing.T) {
	files := []string{
		"../app/share_handler.go",
		"../save/save.go",
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", f, err)
		}
		src := string(raw)
		if strings.Contains(src, "filepath.Rel(") {
			t.Errorf("%s 仍手写 filepath.Rel 判界：词法判界内核必须唯一，应调用 utils.WithinDir", f)
		}
		if !strings.Contains(src, "utils.WithinDir(") {
			t.Errorf("%s 未调用 utils.WithinDir：路径判界必须走共享内核", f)
		}
	}
}
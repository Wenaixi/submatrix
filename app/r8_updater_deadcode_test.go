package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R8 app NEW-3/NEW-4 源码锚点：等价死函数不得复活（名实不符防回归），
// 交接三处旧注释措辞不得回来（诱导死锁顺序）。
func TestR8UpdaterDeadcodeAndHandoffComments(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		file      string
		forbidden []string
	}{
		{"updater.go", []string{"func newDirectGitHubClient", "func directTransport()"}},
		{filepath.Join("monitor", "memory.go"), []string{
			"新进程在监听真正开始后调用",
			"必须等它写就绪文件（监听已就绪）后才退",
			"旧进程等该文件出现才退；新进程在监听成功后自写",
		}},
	} {
		data, err := os.ReadFile(filepath.Join(wd, tc.file))
		if err != nil {
			t.Fatal(err)
		}
		src := string(data)
		for _, bad := range tc.forbidden {
			if strings.Contains(src, bad) {
				t.Fatalf("%s 不得出现旧口径 %q（NEW-3 死代码/NEW-4 过期注释）", tc.file, bad)
			}
		}
	}
}

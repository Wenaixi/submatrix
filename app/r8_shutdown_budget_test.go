package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R8 app NEW-2：关闭预算共用同一 shutdownDeadline，且 setTimer 解析失败分支
// 不再裸 c.Stop()。行为侧由 TestR4WaitCheckingIdle 钉住有界等待；本条用
// 源码锚点钉住「两段独立 5s」回归（改回 WithTimeout 独立预算即红）。
func TestR8ShutdownSharesSingleDeadline(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(wd, "app.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	if !strings.Contains(src, "context.WithDeadline(context.Background(), shutdownDeadline)") {
		t.Fatal("HTTP 关闭必须复用同一 shutdownDeadline（两段独立 5s 即回归）")
	}
	if strings.Contains(src, "context.WithTimeout(context.Background(), 5*time.Second)") {
		t.Fatal("不得再起独立的 HTTP 关闭 5s 预算")
	}
	if strings.Contains(src, "\tc.Stop()") {
		t.Fatal("setTimer 解析失败分支不得再裸 c.Stop()（未 Start 实例直接弃用）")
	}
}

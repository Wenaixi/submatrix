package monitor

// 交接协议的生产端：内存超限重启时，子进程必须收到
// SUB_CHECK_MEM_RESTARTED=1 与 SUB_CHECK_MEM_READY_FILE。
// 消费端在 app 包的端口预探（resolvePortConflict）与就绪文件等待，
// 两边靠同一组变量名对齐：改名或删除注入会让交接重新死锁，
// 而单看任一包都发现不了。

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGetSelfCommandInjectsHandoverEnv(t *testing.T) {
	oldReady := readyPathFunc
	defer func() { readyPathFunc = oldReady }()
	ready := filepath.Join(t.TempDir(), "ready")
	readyPathFunc = func(pid int) string { return ready }

	cmd := getSelfCommand()
	if cmd == nil {
		t.Fatal("测试二进制路径可获取，getSelfCommand 不应返回 nil")
	}
	env := strings.Join(cmd.Env, "\n")
	if !strings.Contains(env, "SUB_CHECK_MEM_RESTARTED=1") {
		t.Error("重启子进程必须收到 SUB_CHECK_MEM_RESTARTED=1")
	}
	if !strings.Contains(env, "SUB_CHECK_MEM_READY_FILE="+ready) {
		t.Errorf("重启子进程必须收到就绪文件路径 %q", ready)
	}
}

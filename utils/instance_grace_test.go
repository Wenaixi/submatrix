package utils

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// r8glue-10 回归：优雅停机参数存在且为短超时；探活能区分死 pid（枚举清单为准）。
func TestPurgeGraceTimeoutShort(t *testing.T) {
	if purgeGraceTimeout <= 0 || purgeGraceTimeout > 10*time.Second {
		t.Fatalf("优雅停机超时应为短超时 (0,10s]，得到 %v", purgeGraceTimeout)
	}
}

func TestProcessAliveTodayDeadPID(t *testing.T) {
	// 用当前进程的 pid 必活；用一个枚举清单里几乎不存在的 pid 应判死。
	// 枚举失败时函数保守判活，此测试只在枚举成功时断言死 pid。
	if _, err := listProcessInstances(); err != nil {
		t.Skipf("枚举不可用，跳过死 pid 断言: %v", err)
	}
	if !processAliveToday(os.Getpid()) {
		t.Error("当前进程应判活")
	}
	if processAliveToday(0x7fffff) {
		t.Error("不存在的 pid 应判死")
	}
}

// GLUE-5 回归：枚举后 PID 身份变化（被回收）时，动手前重验必须拦住终止，
// 且相对 -f 路径视为不可验证。接缝注入假清单，不真正发信号。
func TestIdentityStillStaleRejectsRecycledPID(t *testing.T) {
	// 必须是当前平台的绝对路径：sameInstanceIdentity 用 filepath.IsAbs 判定，
	// 硬编码 Windows 盘符路径在 Linux 上会被当成相对路径而误判「不可验证」。
	dir := t.TempDir()
	selfExe := filepath.Join(dir, "submatrix.exe")
	selfCfg := filepath.Join(dir, "config", "config.yaml")
	orig := listInstancesForPurge
	t.Cleanup(func() { listInstancesForPurge = orig })

	// 身份已变：同 PID 但 exe 不同 —— 不应放行。
	listInstancesForPurge = func() ([]processInstance, error) {
		return []processInstance{{PID: 4242, ExePath: filepath.Join(dir, "evil.exe"), Cmdline: "evil.exe -f " + selfCfg}}, nil
	}
	if alive, matched := identityStillStale(4242, selfExe, selfCfg); !alive || matched {
		t.Fatalf("身份已变应拦截，得到 alive=%v matched=%v", alive, matched)
	}
	// 相对 -f 路径不可验证 —— 不应放行。
	listInstancesForPurge = func() ([]processInstance, error) {
		return []processInstance{{PID: 4242, ExePath: selfExe, Cmdline: "submatrix.exe -f " + filepath.Join("config", "config.yaml")}}, nil
	}
	if alive, matched := identityStillStale(4242, selfExe, selfCfg); !alive || matched {
		t.Fatalf("相对路径应判不可验证，得到 alive=%v matched=%v", alive, matched)
	}
	// 身份一致——放行（正向，正向用例不断）。
	listInstancesForPurge = func() ([]processInstance, error) {
		return []processInstance{{PID: 4242, ExePath: selfExe, Cmdline: "submatrix.exe -f " + selfCfg}}, nil
	}
	if alive, matched := identityStillStale(4242, selfExe, selfCfg); !alive || !matched {
		t.Fatalf("同 exe 同配置应放行，得到 alive=%v matched=%v", alive, matched)
	}
	// PID 已消失——判死，放行终止无意义但不应命中。
	listInstancesForPurge = func() ([]processInstance, error) { return nil, nil }
	if alive, _ := identityStillStale(4242, selfExe, selfCfg); alive {
		t.Fatal("PID 不在清单应判已退出")
	}
}

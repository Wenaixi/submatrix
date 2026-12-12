package utils

import (
	"path/filepath"
	"strconv"
	"testing"
)

// 对应 glue-18：只终结「同一可执行文件 + 同一配置文件」且非自身的进程。
// 判据为什么是这两项：
//   - 只按进程名匹配（历史实现）会杀掉同名的其他程序；
//   - 只按可执行路径匹配会杀掉带 -f 指定另一份配置的第二个实例，那是受支持的多实例用法。
//
// 拿不到对端配置路径时一律跳过，宁可留一个冲突也不误杀。
func TestSelectStaleInstancesRequiresSameExeAndConfig(t *testing.T) {
	selfExe := filepath.Join("C:", "apps", "submatrix.exe")
	selfCfg := filepath.Join("C:", "apps", "config", "config.yaml")

	cands := []processInstance{
		{PID: 100, ExePath: selfExe, Cmdline: "submatrix.exe -f " + selfCfg},
		{PID: 101, ExePath: selfExe, Cmdline: "submatrix.exe -f " + filepath.Join("C:", "apps", "other.yaml")},
		{PID: 102, ExePath: filepath.Join("C:", "other", "submatrix.exe"), Cmdline: "submatrix.exe -f " + selfCfg},
		{PID: 103, ExePath: selfExe, Cmdline: "submatrix.exe"},
		{PID: 104, ExePath: selfExe, Cmdline: "submatrix.exe -f " + strconv.Quote(selfCfg)},
	}

	got := selectStaleInstances(cands, 999, selfExe, selfCfg)
	want := []int{100, 104}
	if len(got) != len(want) {
		t.Fatalf("命中数量应为 %d，实际 %v", len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("命中 PID 应为 %v，实际 %v", want, got)
		}
	}
}

func TestSelectStaleInstancesSkipsSelf(t *testing.T) {
	selfExe := filepath.Join("C:", "apps", "submatrix.exe")
	selfCfg := filepath.Join("C:", "apps", "config", "config.yaml")
	cands := []processInstance{
		{PID: 42, ExePath: selfExe, Cmdline: "submatrix.exe -f " + selfCfg},
	}
	if got := selectStaleInstances(cands, 42, selfExe, selfCfg); len(got) != 0 {
		t.Fatalf("不应终结自身进程，实际命中 %v", got)
	}
}

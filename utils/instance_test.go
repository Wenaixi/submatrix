package utils

import (
	"os"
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
	// 必须用真正绝对的路径：filepath.Join("C:", "apps") 在 Windows 上是
	// 盘符相对路径（C:apps），对端进程按哪个目录解释无从得知。
	base := t.TempDir()
	selfExe := filepath.Join(base, "submatrix.exe")
	selfCfg := filepath.Join(base, "config", "config.yaml")

	cands := []processInstance{
		{PID: 100, ExePath: selfExe, Cmdline: "submatrix.exe -f " + selfCfg},
		{PID: 101, ExePath: selfExe, Cmdline: "submatrix.exe -f " + filepath.Join(base, "other.yaml")},
		{PID: 102, ExePath: filepath.Join(base, "other", "submatrix.exe"), Cmdline: "submatrix.exe -f " + selfCfg},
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

// 相对 -f 路径不可验证（对端 cwd 未知）：select 与 identity 复验必须同一口径，
// 不能按本进程 cwd 归一后选中一个永远无法复验的目标。
func TestSelectStaleInstancesRejectsRelativePeerConfig(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	selfExe := filepath.Join(cwd, "submatrix.exe")
	selfCfg := filepath.Join(cwd, "config", "config.yaml")
	cands := []processInstance{
		{PID: 200, ExePath: selfExe, Cmdline: "submatrix.exe -f " + filepath.Join("config", "config.yaml")},
		{PID: 201, ExePath: selfExe, Cmdline: "submatrix.exe -f " + selfCfg},
	}
	got := selectStaleInstances(cands, 999, selfExe, selfCfg)
	if len(got) != 1 || got[0] != 201 {
		t.Fatalf("相对 -f 不得入选、绝对同配置应入选，实际 %v", got)
	}
}

// 默认配置路径必须跟随程序目录，而不是进程启动目录。
func TestResolveInstanceConfigPathDefaultsToExeDir(t *testing.T) {
	if got := resolveInstanceConfigPath("x.yaml"); got != "x.yaml" {
		t.Fatalf("显式路径应原样返回，实际 %q", got)
	}
	def := resolveInstanceConfigPath("")
	if !filepath.IsAbs(def) {
		t.Fatalf("默认配置路径应为绝对路径，实际 %q", def)
	}
	want := filepath.Join(GetPrivateStorageDir(), "config", "config.yaml")
	if def != want {
		t.Fatalf("默认配置路径 = %q, want %q", def, want)
	}
}

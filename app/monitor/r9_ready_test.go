package monitor

// r8appcore-2：新进程未就绪时旧进程不退，就绪文件出现后才退。
// 替身仅替换「就绪文件是否存在」这一外部信号（readyPathFunc），
// 真实 waitNewProcessReady / checkMemory 本体不替换。

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestR9ReadyFileGate(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	oldReady := readyPathFunc
	oldTO, oldPoll := newProcessReadyTimeout, newProcessReadyPoll
	defer func() {
		readyPathFunc = oldReady
		newProcessReadyTimeout, newProcessReadyPoll = oldTO, oldPoll
	}()
	readyPathFunc = func(pid int) string { return ready }
	newProcessReadyTimeout = 300 * time.Millisecond
	newProcessReadyPoll = 10 * time.Millisecond

	alive := true
	oldAlive := processAlive
	defer func() { processAlive = oldAlive }()
	processAlive = func(pid int) bool { return alive }

	// 未写 ready：必须判定未就绪（返回 false），不得恒真。
	if waitNewProcessReady(4242) {
		t.Fatal("就绪文件不存在时 waitNewProcessReady 必须返回 false（旧进程不退）")
	}
	// 写本 pid 的新鲜 ready 后才就绪（原子写由 WriteReadyFile 保证临时+rename）。
	if err := os.WriteFile(ready, []byte("4242 "+time.Now().UTC().Format(time.RFC3339Nano)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !waitNewProcessReady(4242) {
		t.Fatal("就绪文件存在且子进程活着时应返回 true")
	}
	// 子进程死后即便 ready 存在也不得判就绪。
	alive = false
	if waitNewProcessReady(4242) {
		t.Fatal("子进程已死时不得判就绪")
	}
}

// APPCORE-03：陈旧就绪文件（旧 pid/旧时间戳）不得判就绪——固定路径上次
// 交接残留必命中此条（修复前仅 Stat 存在即 true，此断言必红）。
func TestR9StaleReadyFileRejected(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	oldReady := readyPathFunc
	oldTO, oldPoll := newProcessReadyTimeout, newProcessReadyPoll
	oldAlive := processAlive
	defer func() {
		readyPathFunc = oldReady
		newProcessReadyTimeout, newProcessReadyPoll = oldTO, oldPoll
		processAlive = oldAlive
	}()
	readyPathFunc = func(pid int) string { return ready }
	newProcessReadyTimeout = 150 * time.Millisecond
	newProcessReadyPoll = 10 * time.Millisecond
	processAlive = func(pid int) bool { return pid == 9999 }

	// 旧 pid 的陈旧内容：pid 不符 → 不就绪。
	stale := "4242 " + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano) + "\n"
	if err := os.WriteFile(ready, []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if waitNewProcessReadyFrom(9999, time.Now().Add(-time.Minute)) {
		t.Fatal("陈旧就绪文件（旧 pid）必须返回 false")
	}
	// 本 pid 但时间戳早于 Start：过期 → 不就绪。
	fresh := "9999 " + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano) + "\n"
	if err := os.WriteFile(ready, []byte(fresh), 0o600); err != nil {
		t.Fatal(err)
	}
	if waitNewProcessReadyFrom(9999, time.Now().Add(-time.Minute)) {
		t.Fatal("时间戳早于 Start 的就绪文件必须返回 false")
	}
	// 本 pid 且新鲜：就绪。
	ok := "9999 " + time.Now().UTC().Format(time.RFC3339Nano) + "\n"
	if err := os.WriteFile(ready, []byte(ok), 0o600); err != nil {
		t.Fatal(err)
	}
	if !waitNewProcessReadyFrom(9999, time.Now().Add(-time.Minute)) {
		t.Fatal("本 pid 新鲜就绪文件应返回 true")
	}
}

// APPCORE-02/03：checkMemory 必须删除运行前注入的就绪路径文件（等待端与
// 注入端同源）。删掉 memory.go 的 os.Remove(readyPathFunc(0)) 即红。
func TestR9CheckMemoryRemovesReadyPathFile(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	if err := os.WriteFile(ready, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldReady := readyPathFunc
	oldSelf := selfCommandFn
	defer func() {
		readyPathFunc = oldReady
		selfCommandFn = oldSelf
	}()
	readyPathFunc = func(pid int) string { return ready }
	// 不存在的可执行文件：Start 必失败，checkMemory 返回 true 且不会 os.Exit。
	selfCommandFn = func() *exec.Cmd {
		return exec.Command(filepath.Join(dir, "no-such-submatrix.exe"))
	}
	if !checkMemory(1) {
		t.Fatal("重启命令启动失败时应返回 true（本轮已处理，停止轮询）")
	}
	if _, err := os.Stat(ready); !os.IsNotExist(err) {
		t.Fatalf("陈旧就绪文件应被删除，实际 err=%v", err)
	}
}

func TestR9WriteReadyFileAtomicNoPartial(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	if err := WriteReadyFile(ready); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatalf("ready 应存在: %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*.tmp-*"))
	if len(left) > 0 {
		t.Errorf("原子写不得残留临时文件: %v", left)
	}
}

//go:build windows

package utils

import (
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

// Windows 上「杀掉整棵进程树」只能靠 Job Object。
//
// exec.CommandContext 到点只杀直接子进程（cmd.exe / powershell.exe），
// 真正的脚本孙进程会变成孤儿并继续持有继承来的 stdout/stderr 管道，
// 于是 CombinedOutput / Wait 仍然等管道关闭 —— 这正是「换了 CommandContext 还是卡住」的根因。
// Job Object 打开 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE 后，关闭句柄即终结整棵树，
// 且不依赖 PID 仍然有效（taskkill /PID 在父进程已死时拿不到子进程）。
var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x2000

	// AssignProcessToJobObject 要求进程句柄同时具备这两个权限
	processSetQuota  = 0x0100
	processTerminate = 0x0001
)

// 以下两个结构体与 Windows SDK 定义逐字段对应，字段顺序不可调整：
// 内核按 C 布局读这段内存，Go 的自然对齐在 amd64/386 上与 C 一致。
type jobBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobExtendedLimitInformation struct {
	BasicLimitInformation jobBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// createKillOnCloseJob 建一个「句柄关闭即杀光成员」的作业对象。
func createKillOnCloseJob() (syscall.Handle, error) {
	h, _, callErr := procCreateJobObjectW.Call(0, 0)
	if h == 0 {
		return 0, fmt.Errorf("CreateJobObject 失败: %v", callErr)
	}
	info := jobExtendedLimitInformation{}
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	if r, _, err := procSetInformationJobObject.Call(
		h,
		uintptr(jobObjectExtendedLimitInformation),
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	); r == 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return 0, fmt.Errorf("SetInformationJobObject 失败: %v", err)
	}
	return syscall.Handle(h), nil
}

// assignToJob 把进程挂进作业对象。
//
// 注意：AssignProcessToJobObject 的第二个参数是**进程句柄**而不是 PID，
// 传 PID 会拿回 ERROR_INVALID_HANDLE，表现为「Job 建好了但一棵树都没杀掉」。
func assignToJob(job syscall.Handle, pid int) error {
	hProc, _, openErr := procOpenProcess.Call(
		uintptr(processSetQuota|processTerminate),
		0,
		uintptr(pid),
	)
	if hProc == 0 {
		return fmt.Errorf("OpenProcess 失败: %v", openErr)
	}
	defer syscall.CloseHandle(syscall.Handle(hProc))

	if r, _, err := procAssignProcessToJobObject.Call(uintptr(job), hProc); r == 0 {
		return fmt.Errorf("AssignProcessToJobObject 失败: %v", err)
	}
	return nil
}

// runWithProcessTree 启动 cmd 并等待结束；ctx 到期时立刻终结整棵进程树。
func runWithProcessTree(ctx context.Context, cmd *exec.Cmd) error {
	job, jobErr := createKillOnCloseJob()

	if err := cmd.Start(); err != nil {
		if job != 0 {
			_ = syscall.CloseHandle(job)
		}
		return err
	}

	if jobErr != nil || job == 0 {
		// 拿不到 Job Object 时退化为「只杀直接子进程 + WaitDelay 兜住管道」
		if jobErr != nil {
			slog.Warn("创建 Job Object 失败，回调脚本只能终止直接子进程", "err", jobErr)
		}
		return cmd.Wait()
	}

	// 挂载发生在 Start 之后，脚本孙进程若在这几个微秒内抢先创建则不在作业内；
	// 那种残留由 WaitDelay 关闭管道后自然结束，不影响返回。
	if err := assignToJob(job, cmd.Process.Pid); err != nil {
		slog.Warn("回调脚本未能挂到 Job Object，仅能终止直接子进程", "err", err)
		_ = syscall.CloseHandle(job)
		return cmd.Wait()
	}

	var once sync.Once
	closeJob := func() { once.Do(func() { _ = syscall.CloseHandle(job) }) }

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			// 超时立即关 job：不必等 WaitDelay 的管道宽限，整棵树当场结束
			closeJob()
		case <-done:
		}
	}()

	err := cmd.Wait()
	close(done)
	closeJob()
	return err
}

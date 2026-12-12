//go:build !windows

package utils

import (
	"context"
	"os/exec"
	"syscall"
)

// runWithProcessTree 启动 cmd 并等待结束；ctx 到期时杀掉整个进程组。
//
// 独立进程组（Setpgid）是必要的：只杀直接子进程时，sh 下面起的脚本、
// sleep、curl 会变成孤儿并继续持有 stdout/stderr 管道，
// 调用方的 Wait 依然要等管道关闭。
func runWithProcessTree(ctx context.Context, cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return err
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			// 负数 PID = 整个进程组
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		case <-done:
		}
	}()

	err := cmd.Wait()
	close(done)
	return err
}

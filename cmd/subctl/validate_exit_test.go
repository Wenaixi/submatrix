package main

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/urfave/cli/v2"
)

// captureExit 接管 cli 的进程退出，避免测试进程真的 os.Exit。
func captureExit(t *testing.T) *atomic.Int32 {
	t.Helper()
	orig := cli.OsExiter
	code := new(atomic.Int32)
	code.Store(-1)
	cli.OsExiter = func(c int) { code.Store(int32(c)) }
	t.Cleanup(func() { cli.OsExiter = orig })
	return code
}

func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("写入临时配置失败: %v", err)
	}
	return p
}

// 对应 glue-16：validate 是唯一的配置闸门，发现问题必须非零退出，
// 否则 subctl validate && docker restart 恒放行坏配置。
func TestValidateReturnsNonZeroOnProblems(t *testing.T) {
	cfg := writeTempConfig(t, "listen-port: ':8199'\n"+
		"api-key: 'test-key'\n"+
		"groups:\n"+
		"  - name: dup\n"+
		"    urls: ['http://example.com/a']\n"+
		"  - name: dup\n"+
		"    urls: ['http://example.com/b']\n")

	code := captureExit(t)
	if got := runCLI([]string{"subctl", "--config", cfg, "validate"}); got == 0 {
		t.Fatalf("配置有问题时 validate 退出码仍是 0，坏配置会被放行")
	}
	if c := code.Load(); c == 0 {
		t.Fatal("cli.OsExiter 收到 0，说明失败路径没有带出非零退出码")
	}
}

// 健康配置必须仍然通过，避免把闸门做成「永远红」。
func TestValidateReturnsZeroWhenClean(t *testing.T) {
	cfg := writeTempConfig(t, "listen-port: ':8199'\n"+
		"api-key: 'test-key'\n"+
		"groups:\n"+
		"  - name: g1\n"+
		"    urls: ['http://example.com/a']\n")

	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", cfg, "validate"}); got != 0 {
		t.Fatalf("健康配置应退出码 0，实际 %d", got)
	}
}

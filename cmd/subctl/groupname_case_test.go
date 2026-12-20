package main

import "testing"

// 仅大小写不同的组名在 Windows/macOS 上映射到同一产物目录，validate 必须报出来。
func TestValidateRejectsCaseInsensitiveDuplicateGroupNames(t *testing.T) {
	p := writeTempConfig(t, "listen-port: ':8199'\n"+
		"api-key: 'k1234567890'\n"+
		"groups:\n"+
		"  - name: A\n"+
		"    urls: ['https://example.com/a.yaml']\n"+
		"  - name: a\n"+
		"    urls: ['https://example.com/b.yaml']\n")
	captureExit(t) // validate 失败时 cli 会直接调 OsExiter，测试里必须接管
	if got := runCLI([]string{"subctl", "--config", p, "validate"}); got == 0 {
		t.Fatal("仅大小写不同的重复组名应让 validate 非零退出")
	}
}

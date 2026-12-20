package app

// NEW-3：auth.json 同时含 password_hash 与 session_secret，
// 权限过宽等于把「伪造管理员会话」的签名密钥交给同机其他用户。
// Save 每次写盘都钉 0600，但载入路径此前只读内容、从不自愈。

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 纯判据：只有 group/other 位全零才算安全（0600 及其更严）。
// 这条在 Windows 上同样可跑，是权限策略的唯一真值来源。
func TestAuthFilePermTooOpen(t *testing.T) {
	cases := []struct {
		mode os.FileMode
		want bool
	}{
		{0o600, false},
		{0o400, false},
		{0o644, true},
		{0o640, true},
		{0o604, true},
		{0o666, true},
	}
	for _, tc := range cases {
		if got := authFilePermTooOpen(tc.mode); got != tc.want {
			t.Errorf("authFilePermTooOpen(%o) = %v, want %v", tc.mode, got, tc.want)
		}
	}
}

// LoadAuth 读到 0644 的 auth.json 时必须原地收紧成 0600。
// Windows 的 ACL 语义与 POSIX mode 不对应，Chmod 只切只读位，
// 该用例只在 POSIX 上断言。
func TestLoadAuthTightensPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 POSIX 权限位语义")
	}
	dir := t.TempDir()
	want := &AuthConfig{Username: "u", PasswordHash: "h", SessionSecret: "s"}
	if err := want.Save(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, AuthFileName)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadAuth(dir); err != nil {
		t.Fatalf("LoadAuth 不应因权限过宽而失败（best-effort 收紧）: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("载入后权限应被收紧为 0600，实际 %o", got)
	}
}

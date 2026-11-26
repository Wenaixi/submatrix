package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNewRandomAuthGeneratesDistinctCredentials(t *testing.T) {
	a1, pwd1, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	a2, pwd2, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	if a1.Username == a2.Username {
		t.Errorf("两次生成的用户名相同: %s", a1.Username)
	}
	if pwd1 == pwd2 {
		t.Errorf("两次生成的密码相同: %s", pwd1)
	}
	if len(pwd1) != 16 {
		t.Errorf("密码长度应为 16，实际 %d", len(pwd1))
	}
	if a1.Initialized {
		t.Errorf("新生成的凭据 initialized 应为 false")
	}
	if a1.SessionSecret == "" {
		t.Errorf("SessionSecret 不应为空")
	}
	if !a1.VerifyPassword(pwd1) {
		t.Errorf("生成时返回的明文密码应能通过校验")
	}
	if a1.VerifyPassword(pwd1 + "x") {
		t.Errorf("错误密码不应通过校验")
	}
}

func TestAuthSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	a, pwd, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	if err := a.Save(dir); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}

	loaded, err := LoadAuth(dir)
	if err != nil {
		t.Fatalf("LoadAuth 失败: %v", err)
	}
	if loaded.Username != a.Username {
		t.Errorf("用户名不一致: %q vs %q", loaded.Username, a.Username)
	}
	if loaded.SessionSecret != a.SessionSecret {
		t.Errorf("SessionSecret 不一致")
	}
	if !loaded.VerifyPassword(pwd) {
		t.Errorf("重新加载后密码应仍能校验通过")
	}

	info, err := os.Stat(filepath.Join(dir, AuthFileName))
	if err != nil {
		t.Fatalf("auth.json 未生成: %v", err)
	}
	// Windows 不实现 POSIX 权限位，os.Chmod 在 NTFS 上无效，
	// 实测恒得 0666，故只在类 Unix 系统上校验。
	// 真实部署是 Linux，这条断言在那里才有意义。
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("auth.json 权限应为 0600，实际 %v", info.Mode().Perm())
	}
}

func TestLoadAuthMissingFile(t *testing.T) {
	dir := t.TempDir()
	_, err := LoadAuth(dir)
	if !os.IsNotExist(err) {
		t.Errorf("文件不存在时应返回 os.ErrNotExist，实际 %v", err)
	}
}

func TestAuthPasswordNotStoredInPlaintext(t *testing.T) {
	a, pwd, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	if a.PasswordHash == pwd {
		t.Errorf("PasswordHash 不能等于明文密码")
	}
	if len(a.PasswordHash) < 50 {
		t.Errorf("bcrypt 哈希长度异常: %d", len(a.PasswordHash))
	}
}

package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadFileWithinDirRejectsOutsideTarget 守住 readFileWithinDir 经 utils.WithinDir
// 的新接线：根外文件必须被拒且错误文案仍含「逃逸」，根内文件仍可读。
// 不复用符号链接（Windows 非特权环境无法创建），保证跨平台都能执行。
func TestReadFileWithinDirRejectsOutsideTarget(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.yaml")
	if err := os.WriteFile(secret, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readFileWithinDir(root, secret); err == nil || !strings.Contains(err.Error(), "逃逸") {
		t.Fatalf("根外文件应被拒（逃逸），err=%v", err)
	}

	inside := filepath.Join(root, "in.yaml")
	if err := os.WriteFile(inside, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if data, err := readFileWithinDir(root, inside); err != nil || string(data) != "ok" {
		t.Fatalf("根内文件应可读，data=%q err=%v", data, err)
	}
}
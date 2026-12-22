package save

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteGroupFileSyncFailureKeepsOldArtifact 回归 save-converter-5：
// rename 之前必须先把数据刷盘，且 Sync 失败时不得发布新产物。
// 磁盘满/断电无法在单测里真实构造，故通过 syncGroupArtifact 注入失败。
func TestWriteGroupFileSyncFailureKeepsOldArtifact(t *testing.T) {
	old := []byte("proxies:\n  - name: old\n")
	newData := []byte("proxies:\n  - name: new\n")
	cases := []struct {
		name  string
		write func(string, []byte) bool
	}{
		{"writeGroupFile", writeGroupFile},
		{"writeGroupFileAtomic", writeGroupFileAtomic},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "artifact.yaml")
			if err := os.WriteFile(path, old, 0o644); err != nil {
				t.Fatal(err)
			}
			orig := syncGroupArtifact
			t.Cleanup(func() { syncGroupArtifact = orig })
			syncGroupArtifact = func(*os.File) error { return errors.New("注入的 Sync 失败") }

			if tc.write(path, newData) {
				t.Fatal("Sync 失败时不应报告落盘成功")
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, old) {
				t.Fatalf("Sync 失败时旧产物必须原样保留，得到 %q", got)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.Contains(e.Name(), ".tmp.") {
					t.Fatalf("Sync 失败后临时文件必须清理，残留 %s", e.Name())
				}
			}
		})
	}
}

// TestWriteGroupFileSyncBeforePublish 断言正常路径：rename 前恰好刷盘一次，
// 且最终产物内容完整。
func TestWriteGroupFileSyncBeforePublish(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.yaml")
	data := []byte("proxies:\n  - name: full\n")
	calls := 0
	orig := syncGroupArtifact
	t.Cleanup(func() { syncGroupArtifact = orig })
	syncGroupArtifact = func(f *os.File) error {
		calls++
		return f.Sync()
	}

	if !writeGroupFile(path, data) {
		t.Fatal("正常写入应成功")
	}
	if calls != 1 {
		t.Fatalf("rename 之前应恰好刷盘一次，实际 %d 次", calls)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("产物内容不完整，得到 %q", got)
	}
}

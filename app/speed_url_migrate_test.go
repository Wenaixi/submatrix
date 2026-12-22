package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEnsureSpeedTestURL 覆盖补测速地址的四种输入，并确保不改动用户的显式选择。
func TestEnsureSpeedTestURL(t *testing.T) {
	t.Run("缺少该键时追加", func(t *testing.T) {
		in := "api-key: k\r\ncron-expression: 0 2 * * *\r\n"
		out, changed := ensureSpeedTestURL(in)
		if !changed {
			t.Fatal("缺少 speed-test-url 时应补")
		}
		if !strings.Contains(out, `speed-test-url: "random"`) {
			t.Errorf("应写入 random，实际:\n%s", out)
		}
		if !strings.HasSuffix(strings.TrimSuffix(out, "\n"), "\r") {
			t.Errorf("CRLF 文件追加行应带 \\r，实际末尾: %q", out[len(out)-3:])
		}
	})

	t.Run("键存在但值为空时补", func(t *testing.T) {
		in := "speed-test-url:\r\napi-key: k\r\n"
		out, changed := ensureSpeedTestURL(in)
		if !changed {
			t.Fatal("空值应补")
		}
		if !strings.Contains(out, `speed-test-url: "random"`) {
			t.Errorf("实际:\n%s", out)
		}
	})

	t.Run("已有具体地址不动", func(t *testing.T) {
		in := "speed-test-url: https://example.com/test.bin\n"
		out, changed := ensureSpeedTestURL(in)
		if changed {
			t.Errorf("不应改动用户填的地址，实际:\n%s", out)
		}
	})

	t.Run("显式空字符串视为有意关闭", func(t *testing.T) {
		in := "speed-test-url: ''\n"
		out, changed := ensureSpeedTestURL(in)
		if changed {
			t.Errorf("显式空串不应被覆盖，实际:\n%s", out)
		}
	})

	t.Run("已有 random 不动", func(t *testing.T) {
		in := "speed-test-url: random\n"
		if _, changed := ensureSpeedTestURL(in); changed {
			t.Error("已有 random 不应改动")
		}
	})
}

// TestNoSubStorePathAfterMigration 固化 app-core-6：
// Sub-Store 已整体移除（CLAUDE.md 第 26 节），迁移不得再写 sub-store-path。
// 旧实现在 sub-store-port 非空时会补一条随机路径，等于给已不存在的功能
// 留下一条永远无人消费、又会误导人的配置。
func TestNoSubStorePathAfterMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	src := "api-key: k\nsub-store-port: \":8299\"\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.migrateConfig(); err != nil {
		t.Fatalf("migrateConfig: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sub-store-path") {
		t.Fatalf("迁移不得再写入 sub-store-path，实际:\n%s", raw)
	}
}

// TestDefaultConfigHasNoSubStorePath 固化 app-core-6 的另一半：
// 首次启动生成默认配置时也不得写 sub-store-path。
func TestDefaultConfigHasNoSubStorePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	app := New("", "", path)
	if err := app.createDefaultConfig(); !errors.Is(err, ErrFirstRun) {
		t.Fatalf("createDefaultConfig 应返回 ErrFirstRun，实际 %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sub-store-path") {
		t.Fatalf("默认配置不得包含 sub-store-path，实际:\n%s", raw)
	}
}

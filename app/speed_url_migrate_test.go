package app

import (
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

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

// TestEnsureSubStorePath 覆盖固定 Sub-Store 路径的行为：
// 未启用不动、已指定不动、留空时写入可复用的固定值。
func TestEnsureSubStorePath(t *testing.T) {
	t.Run("Sub-Store 未启用时不写", func(t *testing.T) {
		out, changed := ensureSubStorePath("api-key: k\n", "")
		if changed {
			t.Errorf("未启用不应写路径，实际:\n%s", out)
		}
	})

	t.Run("缺少该键时写入", func(t *testing.T) {
		before := "api-key: k\r\n"
		out, changed := ensureSubStorePath(before, ":8299")
		if !changed {
			t.Fatal("启用但缺路径时应写入")
		}
		if !strings.Contains(out, "sub-store-path:") {
			t.Errorf("应写入 sub-store-path，实际:\n%s", out)
		}
		if !strings.HasSuffix(strings.TrimSuffix(out, "\n"), "\r") {
			t.Errorf("CRLF 文件追加行应带 \\r")
		}
		// 再次执行必须不再变化，保证路径跨重启稳定
		again, changedAgain := ensureSubStorePath(out, ":8299")
		if changedAgain || again != out {
			t.Errorf("已写入固定路径后不应再次生成，changed=%v", changedAgain)
		}
	})

	t.Run("键存在但值为空时写入", func(t *testing.T) {
		out, changed := ensureSubStorePath("sub-store-path: \"\"\napi-key: k\n", ":8299")
		if !changed {
			t.Fatal("空值应写入固定路径")
		}
		if !strings.Contains(out, "sub-store-path: \"/") {
			t.Errorf("应写入带斜杠的路径，实际:\n%s", out)
		}
	})

	t.Run("已指定路径不动", func(t *testing.T) {
		in := "sub-store-path: /myfixedpath\n"
		if out, changed := ensureSubStorePath(in, ":8299"); changed || out != in {
			t.Errorf("用户指定路径不应改动，实际:\n%s", out)
		}
	})
}

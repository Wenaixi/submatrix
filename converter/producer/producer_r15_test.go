package producer

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

func r15LoonLine(t *testing.T, raw map[string]any) string {
	t.Helper()
	line, ok := loonLine(model.Normalize(raw))
	if !ok {
		t.Fatalf("Loon 应支持该节点，实际拒绝：%v", raw)
	}
	return line
}

// r15LoonFields 按逗号切 Loon 行并去空白；用于按字段等值断言，避免把 xudp
// 或名字里的子串误当成开关。
func r15LoonFields(line string) []string {
	parts := strings.Split(line, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func r15CountExactField(fields []string, want string) int {
	n := 0
	for _, f := range fields {
		if f == want {
			n++
		}
	}
	return n
}

func r15HasFieldPrefix(fields []string, prefix string) bool {
	for _, f := range fields {
		if strings.HasPrefix(f, prefix) {
			return true
		}
	}
	return false
}

func r15HTTPRaw(extra map[string]any) map[string]any {
	raw := map[string]any{
		"name": "n", "type": "http", "server": "1.2.3.4", "port": 8080,
		"username": "u", "password": "pw",
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func r15Socks5Raw(extra map[string]any) map[string]any {
	raw := map[string]any{
		"name": "n", "type": "socks5", "server": "1.2.3.4", "port": 1080,
		"username": "u", "password": "pw",
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

// TestLoonHTTPAndSocks5TransportFlags 锁定 http/socks5 的 Loon 传输开关：
// http 用 tfo=（不依赖 tls，官方 present 语义），不写 fast-open，也没有 udp；
// socks5 用 tfo= 且 truthy 的 udp 写 udp=true，不写 fast-open。
// 先能红：旧实现 http 完全不输出 tfo；socks5 只写 tfo，不写 udp。
func TestLoonHTTPAndSocks5TransportFlags(t *testing.T) {
	t.Run("http 明文带 tfo 输出 tfo=true", func(t *testing.T) {
		fields := r15LoonFields(r15LoonLine(t, r15HTTPRaw(map[string]any{"tfo": true})))
		if r15CountExactField(fields, "tfo=true") != 1 {
			t.Fatalf("http 应恰好输出一次 tfo=true，实际字段 %v", fields)
		}
		if r15HasFieldPrefix(fields, "fast-open=") {
			t.Errorf("http 不应输出 fast-open 键，实际字段 %v", fields)
		}
		if r15HasFieldPrefix(fields, "udp=") {
			t.Errorf("http 不应输出 udp 键，实际字段 %v", fields)
		}
	})

	t.Run("http TLS 带 tfo 仍输出 tfo=true", func(t *testing.T) {
		fields := r15LoonFields(r15LoonLine(t, r15HTTPRaw(map[string]any{
			"tls": true, "sni": "h.example.com", "tfo": true,
		})))
		if r15CountExactField(fields, "tfo=true") != 1 {
			t.Fatalf("https 应恰好输出一次 tfo=true，实际字段 %v", fields)
		}
		if !r15HasFieldPrefix(fields, "sni=") {
			t.Errorf("http TLS 应保留 sni，实际字段 %v", fields)
		}
	})

	t.Run("http 显式 tfo=false 也输出 tfo=false（官方 present 语义）", func(t *testing.T) {
		fields := r15LoonFields(r15LoonLine(t, r15HTTPRaw(map[string]any{"tfo": false})))
		if r15CountExactField(fields, "tfo=false") != 1 {
			t.Fatalf("http 显式 tfo=false 应输出一次 tfo=false，实际字段 %v", fields)
		}
	})

	t.Run("socks5 同时输出 tfo 与 udp 且无 fast-open", func(t *testing.T) {
		fields := r15LoonFields(r15LoonLine(t, r15Socks5Raw(map[string]any{"tfo": true, "udp": true})))
		if r15CountExactField(fields, "tfo=true") != 1 {
			t.Errorf("socks5 应恰好输出一次 tfo=true，实际字段 %v", fields)
		}
		if r15CountExactField(fields, "udp=true") != 1 {
			t.Errorf("socks5 udp=true 应恰好输出一次，实际字段 %v", fields)
		}
		if r15HasFieldPrefix(fields, "fast-open=") {
			t.Errorf("socks5 不应输出 fast-open 键，实际字段 %v", fields)
		}
	})

	t.Run("socks5 udp=false 不写 udp", func(t *testing.T) {
		fields := r15LoonFields(r15LoonLine(t, r15Socks5Raw(map[string]any{"tfo": true, "udp": false})))
		if r15HasFieldPrefix(fields, "udp=") {
			t.Errorf("socks5 udp=false 不应输出 udp 键（官方仅 truthy 才写），实际字段 %v", fields)
		}
	})

	t.Run("socks5 tfo=false 保持现有 tfo=false 输出", func(t *testing.T) {
		fields := r15LoonFields(r15LoonLine(t, r15Socks5Raw(map[string]any{"tfo": false})))
		if r15CountExactField(fields, "tfo=false") != 1 {
			t.Fatalf("socks5 显式 tfo=false 应输出一次 tfo=false，实际字段 %v", fields)
		}
	})
}

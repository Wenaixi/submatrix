package producer

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

// TestLineFormatsSanitizeUntrustedFields 固化 2026-11-30 修的行式格式注入防护。
//
// 节点名与密码都来自上游订阅源，是外部可控数据。行式格式（surge/loon/qx/egern）
// 用逗号分隔参数、用换行分隔记录，因此这两类字符必须被清理，否则：
//   - 名称含换行 → 凭空多出一整条伪造代理行（实测
//     "good\nss://pwned@evil:1#x" 的第二行被当成独立节点）
//   - 名称含 = → 自家 parser 在第一个 = 处切断（机场真实命名 "HK05=Premium" 触发）
//   - 值含逗号 → 被解析成额外参数键
func TestLineFormatsSanitizeUntrustedFields(t *testing.T) {
	const evilName = "good\nss://pwned@evil:1#x"
	const evilPass = "pw, sni=attacker.com"

	// 行式格式：逗号/换行都是结构字符，必须防护
	lineFormats := []string{"surge", "loon", "qx", "egern"}

	p := model.Normalize(map[string]any{
		"type": "trojan", "server": "1.2.3.4", "port": 443,
		"password": evilPass, "name": evilName,
	})

	for _, target := range lineFormats {
		out, err := Produce([]model.Proxy{p}, target, Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		body := string(out)

		// 断言一：不能凭空多出代理行
		// 病态输入会把 "ss://pwned@evil:1#x" 顶到行首成为一条新记录
		for _, line := range strings.Split(body, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "ss://pwned") {
				t.Errorf("[%s] 节点名里的换行注入了伪造代理行: %q", target, line)
			}
		}

		// 断言二：密码里的逗号不能制造出额外的 sni= 参数
		if strings.Contains(body, ", sni=attacker.com") {
			t.Errorf("[%s] 密码里的逗号注入了额外参数: %s", target, body)
		}
	}
}

// TestLineFormatsKeepNormalValues 确认清理没有误伤正常值。
// 正常的 UUID / 密码 / 名称必须原样保留，否则会打断真实订阅。
func TestLineFormatsKeepNormalValues(t *testing.T) {
	p := model.Normalize(map[string]any{
		"type": "trojan", "server": "1.2.3.4", "port": 443,
		"password": "MyP@ssw0rd-2026", "name": "🇭🇰HK-01",
	})

	for _, target := range []string{"surge", "loon", "qx", "egern"} {
		out, err := Produce([]model.Proxy{p}, target, Options{})
		if err != nil {
			t.Fatalf("[%s] %v", target, err)
		}
		body := string(out)
		if !strings.Contains(body, "MyP@ssw0rd-2026") {
			t.Errorf("[%s] 正常密码被误改: %s", target, body)
		}
	}
}

// TestSanitizeLineValueIsInjective 固化 2026-12-01 修的 %2C 二次转义碰撞。
//
// 原实现只把 `,` 换成 `%2C`，没先转义 `%` 本身，于是：
//   password = "abc,def"    → "abc%2Cdef"
//   password = "abc%2Cdef"  → "abc%2Cdef"   ← 完全相同！
// 客户端解码两条都得到 "abc,def"，也就是说**原本密码含字面 %2C 的节点
// 密码被改成了另一个值，直接连不上**。
//
// 修复：先 % → %25，再 , → %2C，保证映射是单射、可逆。
func TestSanitizeLineValueIsInjective(t *testing.T) {
	cases := []struct{ in string }{
		{"abc,def"},
		{"abc%2Cdef"},
		{"abc%def"},
		{"a%b,c%d"},
		{"normal-password"},
		{"%"},
		{"%%"},
	}
	seen := make(map[string]string)
	for _, c := range cases {
		out := sanitizeLineValue(c.in)
		if prev, dup := seen[out]; dup {
			t.Errorf("碰撞：%q 与 %q 都输出 %q（解密后无法区分）", prev, c.in, out)
		}
		seen[out] = c.in
	}

	// 具体断言：含字面 %2C 的输入必须被转义成 %252C
	if got := sanitizeLineValue("abc%2Cdef"); got != "abc%252Cdef" {
		t.Errorf("含字面 %%2C 的密码应编码为 abc%%252Cdef，得到 %q", got)
	}
	// 真逗号仍然编成 %2C
	if got := sanitizeLineValue("abc,def"); got != "abc%2Cdef" {
		t.Errorf("真逗号应编码为 %%2C，得到 %q", got)
	}
	// 普通密码原样保留
	if got := sanitizeLineValue("MyP@ssw0rd-2026"); got != "MyP@ssw0rd-2026" {
		t.Errorf("普通密码被误改: %q", got)
	}
}

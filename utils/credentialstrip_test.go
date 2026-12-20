package utils

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

func TestCredentialStripEncodedKey(t *testing.T) {
	cases := []struct{ in, want string }{
		{`url: "https://x/a.yaml?%74oken=secret"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?%41PI_KEY=secret"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?foo=1&%74oken=s"`, `url: "https://x/a.yaml?foo=1"`},
		{`url: "https://x/a.yaml?Token=OLD&token=NEW"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?foo=bar"`, `url: "https://x/a.yaml?foo=bar"`},
		// 六键扩展：apikey/key/secret/password（仅 query 语境）
		{`url: "https://x/a.yaml?apikey=s1"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?key=s2"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?secret=s3"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?password=s4"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?foo=1&SECRET=s5&bar=2"`, `url: "https://x/a.yaml?foo=1&bar=2"`},
		{`url: "https://x/a.yaml?%73ecret=s6"`, `url: "https://x/a.yaml"`},
		// fragment 剥离（W1）：# 后同 query 口径扫描，六键凭据一律剥，非凭据片段保留
		{`url: "https://x/a.yaml#token=x"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?token=Y#token=X"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?a=1#token=x"`, `url: "https://x/a.yaml?a=1"`},
		{`url: "https://x/a.yaml?token=Y#mtf"`, `url: "https://x/a.yaml#mtf"`},
		{`url: "https://x/a.yaml#mtf"`, `url: "https://x/a.yaml#mtf"`},
		{`url: "https://x/a.yaml#foo=1&token=x"`, `url: "https://x/a.yaml#foo=1"`},
		{`url: "https://x/a.yaml?token=Y#foo=1&token=x&bar=2"`, `url: "https://x/a.yaml#foo=1&bar=2"`},
		{`url: "https://x/a.yaml#secret=s&api_key=k"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml#TOKEN=x"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml#%74oken=x"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml#password=pw"`, `url: "https://x/a.yaml"`},
		// A1：片段路径形态 #/token= 的键带前导 '/'，剥前导 '/' 后仍须识别
		{`url: "https://x/a.yaml#/token=SECRET"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml#/a=1&/token=SECRET"`, `url: "https://x/a.yaml#/a=1"`},
		{`url: "https://x/a.yaml?/token=SECRET"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml#/foo=1"`, `url: "https://x/a.yaml#/foo=1"`},
		// A2：分号作为 query/fragment 分隔符，其后凭据键同样剥除
		{`url: "https://x/a.yaml?a=1;token=SECRET"`, `url: "https://x/a.yaml?a=1"`},
		{`url: "https://x/a.yaml#a=1;token=SECRET"`, `url: "https://x/a.yaml#a=1"`},
		{`url: "https://x/a.yaml?a=1;token=SECRET&b=2"`, `url: "https://x/a.yaml?a=1&b=2"`},
		// 分号可能是凭据值的一部分：剥离值不在此截断，宁可连带过剥后续参数，
		// 也不把凭据尾巴（a=1 / mtf）当普通参数留在输出里。
		{`url: "https://x/a.yaml?token=SECRET;a=1"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml#token=SECRET;mtf"`, `url: "https://x/a.yaml"`},
		{`url: "https://x/a.yaml?token=abc;def&b=2"`, `url: "https://x/a.yaml?b=2"`},
		// # 仍是片段入口：片段本身不是凭据，保留。
		{`url: "https://x/a.yaml?token=abc#frag"`, `url: "https://x/a.yaml#frag"`},
		{`url: "https://x/a.yaml?token=SECRET&mtf"`, `url: "https://x/a.yaml?mtf"`},
		// 非 query/fragment 语境的文本分号不是分隔符，逐字保留
		{"  - name: n\n    note: a=1;token=keep", "  - name: n\n    note: a=1;token=keep"},
		// 编码键名不变（解码后非凭据键透传，%XX 原样）
		{`url: "https://x/a.yaml#%66oo=1"`, `url: "https://x/a.yaml#%66oo=1"`},
		// 节点字段本身不得误伤（无 ?/& 前缀语境）
		{"  - name: n\n    password: keepme\n    secret: keepme2", "  - name: n\n    password: keepme\n    secret: keepme2"},
		// R4-1：引号段内的反斜杠转义引号属于值本身，不得在 \" 处截断。
		// 截断会同时留下凭据值与半个引号段（输出不再是合法 YAML）。
		{`u: "https://x/a?token=\"abc\""`, `u: "https://x/a"`},
		{`u: "https://x/a?foo=1&token=\"a\"&bar=2"`, `u: "https://x/a?foo=1&bar=2"`},
		// R4-2：&/# 上下文守卫。行内既无 :// 也不在 query/fragment 时，
		// 它们只是普通 YAML 值字符，不得把后面的内容当参数剥掉。
		{`password: ab&token=cd`, `password: ab&token=cd`},
		{`name: foo#token=bar`, `name: foo#token=bar`},
		// R5：'?' 同样要上下文守卫。password 值里的 ? 不是 query 入口，
		// 否则 password: ab?token=cd 会被截成 ab，与「节点字段本身不受影响」矛盾。
		{`password: ab?token=cd`, `password: ab?token=cd`},
		{`password: ab?x&token=cd`, `password: ab?x&token=cd`},
		// 相对 URL 无 scheme，靠片段里的 '/' 识别 ? 为 query 入口，仍须剥凭据。
		{`url: /group/a/all.yaml?token=x`, `url: /group/a/all.yaml`},
		{`url: "/group/a/all.yaml?token=x"`, `url: "/group/a/all.yaml"`},
		{`url: /group/a/all.yaml?foo=1&token=x`, `url: /group/a/all.yaml?foo=1`},
		// R6：'?' 只在已见 scheme 或当前词以 '/' 开头时才是参数入口。
		// 节点密码里的 '/' 不构成 URL 语境，不得从 '?' 处截断。
		{`password: p/a?token=x`, `password: p/a?token=x`},
		{`password: p/a?x=1&token=y`, `password: p/a?x=1&token=y`},
		// R6：flow 内的 , } ] 是结构分隔符，值扫描必须在此终止并原样回填；
		// 块级标量的逗号是值本身，整段凭据必须剥完。
		{`{url: /group/a/all.yaml?token=x, name: y}`, `{url: /group/a/all.yaml, name: y}`},
		{`[https://x/a?token=x, y]`, `[https://x/a, y]`},
		{`u: https://x/a?foo=1&token=abc,def`, `u: https://x/a?foo=1`},
		// SC-2：键上下文优先于「词首斜杠」。password / ws-opts.path 的值不是 URL，
		// 其中的 '?'、'#' 属于值本身，即使值以 '/' 开头也必须原样保留。
		{`password: /abc?token=x`, `password: /abc?token=x`},
		{`ws-opts.path: /ws?token=abc`, `ws-opts.path: /ws?token=abc`},
		{`password: /abc#token=x`, `password: /abc#token=x`},
		// SC-2 反面：无 scheme 的 host 与相对地址片段同样是 URL 语境，必须剥除。
		{`host?token=x`, `host`},
		{`example.com?token=x`, `example.com`},
		{`url: /group/a/all.yaml#token=x`, `url: /group/a/all.yaml`},
		// 真 URL 语境仍照常剥。
		{`u: https://x/a?b=1&token=cd`, `u: https://x/a?b=1`},
		{`u: https://x/a#token=cd`, `u: https://x/a`},
		{`u: https://x/a?token=cd#frag`, `u: https://x/a#frag`},
	}
	for _, c := range cases {
		got, changed := StripCredentialQueryParams(c.in)
		if got != c.want {
			t.Errorf("Strip(%q)=%q want %q (changed=%v)", c.in, got, c.want, changed)
		}
		if (c.in != c.want) != changed {
			t.Errorf("changed 应为 %v: %q", c.in != c.want, c.in)
		}
	}
	// 引号截断的修复结果必须同时满足两条：无凭据残留、仍是合法 YAML。
	stripped, _ := StripCredentialQueryParams(`u: "https://x/a?token=\"abc\""`)
	if strings.Contains(stripped, "abc") {
		t.Fatalf("凭据值残留: %q", stripped)
	}
	var parsed map[string]string
	if err := yaml.Unmarshal([]byte(stripped), &parsed); err != nil {
		t.Fatalf("剥离结果不是合法 YAML: %v (%q)", err, stripped)
	}
	if !IsCredentialQueryKey("%74oken") || !IsCredentialQueryKey("TOKEN") || IsCredentialQueryKey("foo") {
		t.Fatal("IsCredentialQueryKey 判定错误")
	}
	if !IsCredentialQueryKey("/token") || !IsCredentialQueryKey("/%74oken") || IsCredentialQueryKey("a/token") {
		t.Fatal("IsCredentialQueryKey 前导斜杠处理错误")
	}
	for _, k := range []string{"apikey", "APIKEY", "key", "Key", "secret", "SECRET", "password", "Password", "%73ecret"} {
		if !IsCredentialQueryKey(k) {
			t.Errorf("IsCredentialQueryKey(%q) 应为 true", k)
		}
	}
}

// TestCredentialStripURLKeyWithoutSlash 只覆盖 isURLKey 分支：
// URL 类键（server）的值既不带 scheme、也不以 '/' 开头。
// 现有用例覆盖不到它：host?token=x 无键上下文（走「非空词」分支），
// url: /group/a/all.yaml?token=x 的值以 '/' 开头（走词首斜杠兜底），
// 删掉 isURLKey 后两者仍然通过。
func TestCredentialStripURLKeyWithoutSlash(t *testing.T) {
	const in = `server: example.com?token=x`
	got, changed := StripCredentialQueryParams(in)
	if got != `server: example.com` {
		t.Fatalf("Strip(%q)=%q，期望剥除 token 参数", in, got)
	}
	if !changed {
		t.Fatalf("Strip(%q) 未报告改动", in)
	}
}

// 无 ?/#&/; 时不存在参数边界，剥离必然是恒等变换：必须原样、零分配返回。
// 分享下载每份订阅都会走这里，整份文本再复制一遍是纯浪费。
func TestCredentialStripNoSeparatorNoAlloc(t *testing.T) {
	in := strings.Repeat("proxies:\n  - name: node\n    password: keepme\n", 1000)
	allocs := testing.AllocsPerRun(10, func() {
		got, changed := StripCredentialQueryParams(in)
		if got != in || changed {
			t.Fatalf("无分隔符时应原样返回且不报告改动")
		}
	})
	if allocs != 0 {
		t.Fatalf("无分隔符时不应分配，实际 %.1f allocs/op", allocs)
	}
}

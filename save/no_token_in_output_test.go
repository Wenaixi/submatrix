package save

// 本文件锁定「产物不内嵌凭据」这条契约（2026-12-13）。
//
// 背景：mihomo.yaml 此前通过 provider 直链写死订阅凭据
// （`url: .../group/<组>/all.yaml?token=<订阅钥>`），而该文件可经
// /share 分发，于是「分享码 = 订阅钥」。新规则预设的骨架不含
// proxy-providers，落盘前还会再剥一次 token，两道保障共同成立。
//
// 这里断言的是**落盘字节里没有 token 参数**，而不是「某个模板看起来干净」：
// 模板可以被换掉、custom 预设可以指向外部 URL、用户可以把自建模板放进
// output/，只有落盘这一处的断言才覆盖全部路径。

import (
	"strings"
	"testing"
)

func TestStripProviderTokens(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		changed bool
	}{
		{
			name:    "单个 token 参数被删除",
			in:      `url: "https://sub.example.com/group/g1/all.yaml?token=secret"`,
			want:    `url: "https://sub.example.com/group/g1/all.yaml"`,
			changed: true,
		},
		{
			name:    "token 在 & 之后时保留前面的参数",
			in:      `url: "https://sub.example.com/group/g1/all.yaml?foo=1&token=secret"`,
			want:    `url: "https://sub.example.com/group/g1/all.yaml?foo=1"`,
			changed: true,
		},
		{
			name:    "带 # 片段时一并剥离",
			in:      `url: "https://sub.example.com/group/g1/all.yaml?token=secret#g1"`,
			want:    `url: "https://sub.example.com/group/g1/all.yaml#g1"`,
			changed: true,
		},
		{
			name:    "多行里每一处都剥离",
			in:      "a: \"x/all.yaml?token=k1\"\nb: \"y/all.yaml?token=k2\"\n",
			want:    "a: \"x/all.yaml\"\nb: \"y/all.yaml\"\n",
			changed: true,
		},
		{
			name:    "不含 token 的文本原样返回",
			in:      "proxies:\n  - name: n1\n",
			want:    "proxies:\n  - name: n1\n",
			changed: false,
		},
		{
			name:    "token 出现在名字里不算参数，不误伤",
			in:      "proxies:\n  - name: token=abc\n",
			want:    "proxies:\n  - name: token=abc\n",
			changed: false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, changed := stripProviderTokens(c.in)
			if changed != c.changed {
				t.Errorf("changed=%v, want %v（输入 %q）", changed, c.changed, c.in)
			}
			if got != c.want {
				t.Errorf("内容不符:\n  期望 %q\n  实际 %q", c.want, got)
			}
			// 核心不变式：无论输入形态，输出都不含 token 参数
			if c.changed && strings.Contains(got, "token=") {
				t.Errorf("剥离后仍残留 token 参数: %q", got)
			}
		})
	}
}

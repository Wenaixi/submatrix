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
			// 真实订阅地址是 https 绝对地址或 /group/... 相对地址，两种都能识别。
			name:    "多行里每一处都剥离",
			in:      "a: \"https://h/x/all.yaml?token=k1\"\nb: \"/group/g/all.yaml?token=k2\"\n",
			want:    "a: \"https://h/x/all.yaml\"\nb: \"/group/g/all.yaml\"\n",
			changed: true,
		},
		{
			// 已知降级：既无 scheme 又不以 / 开头的裸相对路径（x/all.yaml?token=）
			// 与 password 之类的普通值无法区分，utils.StripCredentialQueryParams
			// 刻意不剥。这里锁定「不剥」这一事实，而不是期待它被剥。
			name:    "裸相对路径不剥（已知降级）",
			in:      "password: p/a?token=x\n",
			want:    "password: p/a?token=x\n",
			changed: false,
		},
		{
			name:    "不含 token 的文本原样返回",
			in:      "proxies:\n  - name: n1\n",
			want:    "proxies:\n  - name: n1\n",
			changed: false,
		},
		{
			name:    "api_key 参数被剥离（SAVE-01）",
			in:      `url: "https://x/group/g1/all.yaml?api_key=secret"`,
			want:    `url: "https://x/group/g1/all.yaml"`,
			changed: true,
		},
		{
			name:    "大写 Token 参数被剥离（SAVE-01，快速排除不短路）",
			in:      `url: "https://x/group/g1/all.yaml?Token=secret"`,
			want:    `url: "https://x/group/g1/all.yaml"`,
			changed: true,
		},
		{
			name:    "引号形态与 fragment 保留（SAVE-01）",
			in:      `url: 'https://x/group/g1/all.yaml?foo=1&token=secret#g'`,
			want:    `url: 'https://x/group/g1/all.yaml?foo=1#g'`,
			changed: true,
		},
		{
			name:    "不含凭据参数逐字节不变（SAVE-01）",
			in:      `url: "https://x/group/g1/all.yaml?foo=bar"`,
			want:    `url: "https://x/group/g1/all.yaml?foo=bar"`,
			changed: false,
		},
		{
			name:    "百分号编码键名被剥离（R10-④ ?%74oken=secret）",
			in:      `url: "https://x/group/g1/all.yaml?%74oken=secret"`,
			want:    `url: "https://x/group/g1/all.yaml"`,
			changed: true,
		},
		{
			name:    "编码 api_key 键名被剥离（R10-④）",
			in:      `url: "https://x/group/g1/all.yaml?x=1&%61pi_key=secret#g"`,
			want:    `url: "https://x/group/g1/all.yaml?x=1#g"`,
			changed: true,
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
			// 核心不变式：无论输入形态，输出都不含凭据参数（大小写不敏感扫 token=/api_key=/Token=/API_KEY=）。
			// 冒烟子例（节点名 token=abc、changed=false）靠精确 want 兜底，不在此列，故只对 changed=true 子例扫。
			if c.changed {
				lower := strings.ToLower(got)
				for _, bad := range []string{"token=", "api_key="} {
					if strings.Contains(lower, bad) {
						t.Errorf("剥离后仍残留 %s 参数: %q", bad, got)
					}
				}
			}
		})
	}
}

package config

// 本文件锁定组级超时的三态继承语义（2026-12-13）。
//
// 为什么要专门测：`download-timeout` 与 `media-check-timeout` 此前只有全局
// 一份，用户想给某个慢机场单独放宽测速超时只能改全局、连带影响所有组。
// 新增组级覆盖后，三态语义必须和同函数的 min-speed / download-mb 一致：
// nil 继承全局、显式值（含 0）生效。若写成 `> 0` 判断，组级填 0
// 会被静默丢弃，回落全局值 —— 这正是 DownloadMB 曾经踩过的坑。

import "testing"

func TestGroupTimeoutInheritance(t *testing.T) {
	global := Config{
		DownloadTimeout:   10,
		MediaCheckTimeout: 15,
	}

	cases := []struct {
		name       string
		group      GroupConfig
		wantDown   int
		wantMedia  int
	}{
		{
			name:      "组级留空则继承全局",
			group:     GroupConfig{Name: "g"},
			wantDown:  10,
			wantMedia: 15,
		},
		{
			name:      "组级显式值覆盖全局",
			group:     GroupConfig{Name: "g", DownloadTimeout: intPtr(30), MediaCheckTimeout: intPtr(45)},
			wantDown:  30,
			wantMedia: 45,
		},
		{
			name:      "组级显式 0 生效，不回退全局",
			group:     GroupConfig{Name: "g", DownloadTimeout: intPtr(0), MediaCheckTimeout: intPtr(0)},
			wantDown:  0,
			wantMedia: 0,
		},
		{
			name:      "只覆盖其中一个，另一个仍继承",
			group:     GroupConfig{Name: "g", DownloadTimeout: intPtr(60)},
			wantDown:  60,
			wantMedia: 15,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := ResolveGroup(c.group, global)
			if res.DownloadTimeout != c.wantDown {
				t.Errorf("DownloadTimeout = %d, want %d", res.DownloadTimeout, c.wantDown)
			}
			if res.MediaCheckTimeout != c.wantMedia {
				t.Errorf("MediaCheckTimeout = %d, want %d", res.MediaCheckTimeout, c.wantMedia)
			}
		})
	}
}

// TestDefaultGroupTimeoutInheritance 覆盖「没有任何分组」时的兜底组：
// 它也应当继承全局超时，否则默认组永远用 0。
func TestDefaultGroupTimeoutInheritance(t *testing.T) {
	global := Config{
		DownloadTimeout:   20,
		MediaCheckTimeout: 25,
	}
	groups := ResolveAllGroups(global)
	if len(groups) != 1 {
		t.Fatalf("无分组时应返回 1 个兜底组，实际 %d", len(groups))
	}
	if groups[0].DownloadTimeout != 20 {
		t.Errorf("兜底组 DownloadTimeout = %d, want 20", groups[0].DownloadTimeout)
	}
	if groups[0].MediaCheckTimeout != 25 {
		t.Errorf("兜底组 MediaCheckTimeout = %d, want 25", groups[0].MediaCheckTimeout)
	}
}

func intPtr(v int) *int { return &v }

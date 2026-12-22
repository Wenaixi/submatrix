package config

// 本文件锁定三个探测参数的生效口径（2026-12-14 改版）。
//
// 此前它们是「组级留空 → 回落到全局 Config」，而全局那份在组抽屉里不可见，
// 用户无法判断自己填的值会不会被覆盖；两层判空还各写过一套口径
// （config 层按「显式 0 生效」解析，check 层又按 `<= 0` 回退），
// 同一字段两套语义，出了问题没有任何日志可查。
//
// 现在只有两层：组级值、内置默认值。本文件固化这条口径。

import (
	"testing"

	"github.com/goccy/go-yaml"
)

func TestGroupTimeoutDefaults(t *testing.T) {
	cases := []struct {
		name      string
		group     GroupConfig
		wantDown  int
		wantMedia int
		wantMB    int
	}{
		{
			name:      "组级全空取内置默认值",
			group:     GroupConfig{Name: "g"},
			wantDown:  GroupDefaultDownloadTimeout,
			wantMedia: GroupDefaultMediaCheckTimeout,
			wantMB:    GroupDefaultDownloadMB,
		},
		{
			name:      "组级显式值生效",
			group:     GroupConfig{Name: "g", DownloadTimeout: intPtr(30), MediaCheckTimeout: intPtr(45), DownloadMB: intPtr(20)},
			wantDown:  30,
			wantMedia: 45,
			wantMB:    20,
		},
		{
			name:      "超时填 0 或负数落回默认值",
			group:     GroupConfig{Name: "g", DownloadTimeout: intPtr(0), MediaCheckTimeout: intPtr(-5)},
			wantDown:  GroupDefaultDownloadTimeout,
			wantMedia: GroupDefaultMediaCheckTimeout,
			wantMB:    GroupDefaultDownloadMB,
		},
		{
			// 流量上限的 0 是有效语义（不限制），不能像超时那样被默认值顶掉
			name:      "流量上限显式 0 表示不限制",
			group:     GroupConfig{Name: "g", DownloadMB: intPtr(0)},
			wantDown:  GroupDefaultDownloadTimeout,
			wantMedia: GroupDefaultMediaCheckTimeout,
			wantMB:    0,
		},
		{
			name:      "只覆盖其中一个，其余仍取默认值",
			group:     GroupConfig{Name: "g", DownloadTimeout: intPtr(60)},
			wantDown:  60,
			wantMedia: GroupDefaultMediaCheckTimeout,
			wantMB:    GroupDefaultDownloadMB,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := ResolveGroup(c.group, Config{})
			if res.DownloadTimeout != c.wantDown {
				t.Errorf("DownloadTimeout = %d, want %d", res.DownloadTimeout, c.wantDown)
			}
			if res.MediaCheckTimeout != c.wantMedia {
				t.Errorf("MediaCheckTimeout = %d, want %d", res.MediaCheckTimeout, c.wantMedia)
			}
			if res.DownloadMB != c.wantMB {
				t.Errorf("DownloadMB = %d, want %d", res.DownloadMB, c.wantMB)
			}
		})
	}
}

// TestGroupTimeoutUsesBuiltinDefaults 锁定「不从全局配置派生」。
// 全局 DownloadTimeout/MediaCheckTimeout/DownloadMB 字段已删除，
// 组级未配置时只能取内置默认值。
func TestGroupTimeoutUsesBuiltinDefaults(t *testing.T) {
	res := ResolveGroup(GroupConfig{Name: "g"}, Config{})

	if res.DownloadTimeout != GroupDefaultDownloadTimeout {
		t.Errorf("组级未配置时应取默认值 %d，实得 %d", GroupDefaultDownloadTimeout, res.DownloadTimeout)
	}
	if res.MediaCheckTimeout != GroupDefaultMediaCheckTimeout {
		t.Errorf("组级未配置时应取默认值 %d，实得 %d", GroupDefaultMediaCheckTimeout, res.MediaCheckTimeout)
	}
	if res.DownloadMB != GroupDefaultDownloadMB {
		t.Errorf("组级未配置时应取默认值 %d，实得 %d", GroupDefaultDownloadMB, res.DownloadMB)
	}
}

// 旧配置文件里仍可能写着已删除的顶层 download-timeout/download-mb/media-check-timeout。
// YAML 未知键必须被忽略：整份配置照常加载，其它键不丢，组级默认值生效。
func TestLegacyGlobalDownloadKeysStillLoad(t *testing.T) {
	const legacy = "download-timeout: 99\ndownload-mb: 99\nmedia-check-timeout: 99\nmin-speed: 128\n"
	var cfg Config
	if err := yaml.Unmarshal([]byte(legacy), &cfg); err != nil {
		t.Fatalf("含已删除全局键的旧配置必须仍能加载: %v", err)
	}
	if cfg.MinSpeed != 128 {
		t.Errorf("同文件其它键不应受影响: MinSpeed = %d, want 128", cfg.MinSpeed)
	}
	res := ResolveGroup(GroupConfig{Name: "g"}, cfg)
	if res.DownloadTimeout != GroupDefaultDownloadTimeout ||
		res.MediaCheckTimeout != GroupDefaultMediaCheckTimeout ||
		res.DownloadMB != GroupDefaultDownloadMB {
		t.Errorf("旧全局键不得再影响组级生效值: timeout=%d media=%d mb=%d",
			res.DownloadTimeout, res.MediaCheckTimeout, res.DownloadMB)
	}
}

// TestDefaultGroupTimeoutDefaults 覆盖「没有任何分组」时的兜底组。
func TestDefaultGroupTimeoutDefaults(t *testing.T) {
	groups := ResolveAllGroups(Config{})
	if len(groups) != 1 {
		t.Fatalf("无分组时应返回 1 个兜底组，实际 %d", len(groups))
	}
	g := groups[0]
	if g.DownloadTimeout != GroupDefaultDownloadTimeout {
		t.Errorf("兜底组 DownloadTimeout = %d, want %d", g.DownloadTimeout, GroupDefaultDownloadTimeout)
	}
	if g.MediaCheckTimeout != GroupDefaultMediaCheckTimeout {
		t.Errorf("兜底组 MediaCheckTimeout = %d, want %d", g.MediaCheckTimeout, GroupDefaultMediaCheckTimeout)
	}
	// 历史节点默认开启
	if !g.UseHistoryResult {
		t.Error("兜底组默认应并入历史节点池")
	}
}

// TestUseHistoryResultDefaultOn 锁定「继承历史节点」默认开启、可显式关闭。
func TestUseHistoryResultDefaultOn(t *testing.T) {
	if res := ResolveGroup(GroupConfig{Name: "g"}, Config{}); !res.UseHistoryResult {
		t.Error("未配置时默认应为开启")
	}
	off := false
	if res := ResolveGroup(GroupConfig{Name: "g", UseHistoryResult: &off}, Config{}); res.UseHistoryResult {
		t.Error("显式 false 时应关闭")
	}
	on := true
	if res := ResolveGroup(GroupConfig{Name: "g", UseHistoryResult: &on}, Config{}); !res.UseHistoryResult {
		t.Error("显式 true 时应开启")
	}
}

func intPtr(v int) *int { return &v }

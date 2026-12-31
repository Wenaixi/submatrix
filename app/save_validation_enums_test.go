package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func validGroupForEnumTest() config.GroupConfig {
	return config.GroupConfig{
		Name: "g1",
		URLs: []string{"https://example.com/sub.yaml"},
	}
}

// TestValidateGroupEntriesRejectsUnknownEnums 锁定 WebUI 两处保存共用的组校验：
// config 包注释明确要求入口先用 IsKnownNameBlockType 拦截未知块类型，否则保存
// 返回成功但运行期 EffectiveNameBlocks 静默丢弃、命名退回旧规则；
// 组级 isp-mode 同口径，未知值会被运行期静默当作 auto。
// 先能红：旧实现 validateGroupEntries 只查组名/来源/URL/本地内容/预设，两格均返回空串。
func TestValidateGroupEntriesRejectsUnknownEnums(t *testing.T) {
	knownMode := "LOCAL"
	badMode := "bogus"
	cases := []struct {
		name    string
		mutate  func(*config.GroupConfig)
		wantSub string
	}{
		{
			name: "未知 name-blocks 类型",
			mutate: func(g *config.GroupConfig) {
				g.NameBlocks = []config.NameBlock{{Type: "bogus"}}
			},
			wantSub: "name-blocks",
		},
		{
			name: "未知组级 isp-mode",
			mutate: func(g *config.GroupConfig) {
				g.ISPMode = &badMode
			},
			wantSub: "isp-mode",
		},
		{
			name: "已知块与合法 isp-mode 通过",
			mutate: func(g *config.GroupConfig) {
				g.NameBlocks = []config.NameBlock{
					{Type: config.NameBlockCountry},
					{Type: config.PlatformNameBlockType("openai")},
				}
				g.ISPMode = &knownMode
			},
		},
		{
			name: "兼容的旧 countryTag 块通过",
			mutate: func(g *config.GroupConfig) {
				g.NameBlocks = []config.NameBlock{{Type: config.NameBlockCountryTag}}
			},
		},
		{
			name: "显式空 isp-mode 按未配置放行",
			mutate: func(g *config.GroupConfig) {
				empty := ""
				g.ISPMode = &empty
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := validGroupForEnumTest()
			tc.mutate(&g)
			got := validateGroupEntries([]config.GroupConfig{g})
			if tc.wantSub == "" {
				if got != "" {
					t.Fatalf("应通过校验，实际报错: %s", got)
				}
				return
			}
			if got == "" {
				t.Fatalf("应拒绝并报 %s 相关错误，实际通过校验", tc.wantSub)
			}
			if !strings.Contains(got, tc.wantSub) || !strings.Contains(got, "bogus") {
				t.Fatalf("错误文案应点名 %s 与非法值 bogus，实际 %q", tc.wantSub, got)
			}
		})
	}
}

// TestUpdateConfigRejectsUnknownGroupEnums 从整份 YAML 保存入口锁同一道闸：
// 未知块类型或未知 isp-mode 必须 400，且被拒绝的配置不得写入磁盘。
// 先能红：旧实现 updateConfig 经 validateGroupEntries 放行，返回 200 并落盘。
func TestUpdateConfigRejectsUnknownGroupEnums(t *testing.T) {
	const base = "api-key: 'k'\nshare-password: 'pw-123456789'\n"
	cases := []struct {
		name       string
		groupExtra string
		wantSub    string
	}{
		{"未知 name-blocks 类型", "    name-blocks:\n      - type: bogus\n", "name-blocks"},
		{"未知 isp-mode", "    isp-mode: bogus\n", "isp-mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := updateConfigTestApp(t)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			content := base + "groups:\n  - name: g1\n    enabled: true\n    urls:\n      - 'https://example.com/sub.yaml'\n" + tc.groupExtra
			w := postConfig(t, app, content)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("未知枚举应 400，实际 %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.wantSub) || !strings.Contains(w.Body.String(), "bogus") {
				t.Fatalf("错误文案应点名 %s 与非法值 bogus，实际 body=%s", tc.wantSub, w.Body.String())
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatal("被拒绝的配置仍写入了磁盘")
			}
		})
	}
}

// TestSaveGroupsRejectsUnknownEnums 从组列表保存入口锁同一道闸：
// POST /api/groups 提交未知 name_blocks 类型或 isp_mode 必须 400 且不写盘。
// 先能红：旧实现校验放行，返回 200 并把坏枚举写进配置文件。
func TestSaveGroupsRejectsUnknownEnums(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreConfigForTest(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen-port: \":8299\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	config.Store(&config.Config{})
	useTestStore(t, newMemStore(t))

	app := &App{ctx: context.Background(), configPath: cfgPath}
	r := gin.New()
	r.POST("/api/groups", app.saveGroupsHandler)

	cases := []struct {
		name    string
		body    string
		wantSub string
	}{
		{
			name:    "未知 name_blocks 类型",
			body:    `{"groups":[{"name":"g1","urls":["https://example.com/sub"],"name_blocks":[{"type":"bogus"}]}]}`,
			wantSub: "name-blocks",
		},
		{
			name:    "未知 isp_mode",
			body:    `{"groups":[{"name":"g1","urls":["https://example.com/sub"],"isp_mode":"bogus"}]}`,
			wantSub: "isp-mode",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/groups", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("未知枚举应 400，实际 %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.wantSub) || !strings.Contains(w.Body.String(), "bogus") {
				t.Fatalf("错误文案应点名 %s 与非法值 bogus，实际 body=%s", tc.wantSub, w.Body.String())
			}
			after, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatal("被拒绝的组配置仍写入了磁盘")
			}
		})
	}
}

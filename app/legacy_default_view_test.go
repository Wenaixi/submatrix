package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// TestGroupsHandlerLegacyDefault 锁定 GET /api/groups 的 legacyDefault 三态：
// 零配置为 false、仅旧全局 sub-urls 为 true（name=default/source=sub-urls）、
// 任何显式组（包括显式名为 default）为 false；groups 始终是原始配置不合成。
func TestGroupsHandlerLegacyDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreConfigForTest(t)

	type legacyDefaultView struct {
		Present bool   `json:"present"`
		Name    string `json:"name"`
		Source  string `json:"source"`
	}
	type groupsResponse struct {
		Groups        []map[string]any   `json:"groups"`
		ListenPort    string             `json:"listenPort"`
		LegacyDefault *legacyDefaultView `json:"legacyDefault"`
	}
	requestGroups := func(t *testing.T, cfg *config.Config) groupsResponse {
		t.Helper()
		config.Store(cfg)
		app := &App{}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		app.getGroupsHandler(c)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/groups 应返回 200，实际 %d: %s", w.Code, w.Body.String())
		}
		var resp groupsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("响应不是合法 JSON: %v: %s", err, w.Body.String())
		}
		if resp.LegacyDefault == nil {
			t.Fatalf("响应必须始终包含 legacyDefault: %s", w.Body.String())
		}
		return resp
	}

	t.Run("零配置", func(t *testing.T) {
		resp := requestGroups(t, &config.Config{})
		if len(resp.Groups) != 0 {
			t.Fatalf("零配置的 groups 应为空，实际 %v", resp.Groups)
		}
		if resp.LegacyDefault.Present {
			t.Fatalf("零配置 legacyDefault.present 应为 false，实际 true")
		}
		if resp.LegacyDefault.Name != "" || resp.LegacyDefault.Source != "" {
			t.Fatalf("零配置 legacyDefault 的 name/source 应为空，实际 name=%q source=%q", resp.LegacyDefault.Name, resp.LegacyDefault.Source)
		}
	})

	t.Run("仅旧全局_sub-urls", func(t *testing.T) {
		resp := requestGroups(t, &config.Config{SubUrls: []string{"https://legacy.example.com/sub", "  "}})
		if len(resp.Groups) != 0 {
			t.Fatalf("只在旧 sub-urls 配来源时 groups 不应合成进数组，实际 %v", resp.Groups)
		}
		if !resp.LegacyDefault.Present || resp.LegacyDefault.Name != "default" || resp.LegacyDefault.Source != "sub-urls" {
			t.Fatalf("旧配置 legacyDefault 应为 present=true name=default source=sub-urls，实际 %+v", *resp.LegacyDefault)
		}
	})

	t.Run("显式_default_组", func(t *testing.T) {
		resp := requestGroups(t, &config.Config{
			Groups:  []config.GroupConfig{{Name: "default"}},
			SubUrls: []string{"https://legacy.example.com/sub"},
		})
		if len(resp.Groups) != 1 || resp.Groups[0]["name"] != "default" {
			t.Fatalf("显式 default 组应保留在 groups 中，实际 %v", resp.Groups)
		}
		if resp.LegacyDefault.Present {
			t.Fatalf("显式分组（含显式 default）不应被当成旧默认组，实际 %+v", *resp.LegacyDefault)
		}
		if resp.LegacyDefault.Name != "" || resp.LegacyDefault.Source != "" {
			t.Fatalf("显式组场景 legacyDefault 的 name/source 应为空，实际 %+v", *resp.LegacyDefault)
		}
	})
}

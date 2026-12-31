package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

type exportLink struct {
	Base  string `json:"base"`
	Token string `json:"token"`
}

func getExportLinks(t *testing.T) map[string]exportLink {
	t.Helper()
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	router := exportRouter(app, dir)
	req := httptest.NewRequest(http.MethodGet, "/api/export/links", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("导出链接应返回 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	var got map[string]exportLink
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("导出链接响应不是 JSON 对象: %v body=%s", err, w.Body.String())
	}
	return got
}

// TestExportLinksZeroConfigOmitsPhantomDefault 锁定零配置导出不输出 UI 不可见的
// default 死链：无 groups 且无有效 sub-urls 时返回 200 空对象 {}，与
// EffectiveGroups 及其它读取接口同口径。
// 先能红：旧实现走 ResolveAllGroups，零配置也合成 default 并返回一条链接。
func TestExportLinksZeroConfigOmitsPhantomDefault(t *testing.T) {
	cases := []struct {
		name string
		urls []string
	}{
		{"无组无来源", nil},
		{"显式空来源数组", []string{}},
		{"全空白来源", []string{"", "   "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restoreConfigForTest(t)
			config.Store(&config.Config{SubscriptionKey: "sub-key", SubUrls: tc.urls})
			got := getExportLinks(t)
			if len(got) != 0 {
				t.Fatalf("零配置不应导出任何链接，实际 %v", got)
			}
			if _, ok := got["default"]; ok {
				t.Fatal("零配置不应出现 default 组")
			}
		})
	}
}

// TestExportLinksKeepsLegacyAndExplicitDefault 对照组：有效旧配置仍导出 default；
// 显式命名为 default 的组不被按名字过滤；禁用组仍被过滤。
func TestExportLinksKeepsLegacyAndExplicitDefault(t *testing.T) {
	t.Run("有效旧配置的 default 保留", func(t *testing.T) {
		restoreConfigForTest(t)
		config.Store(&config.Config{
			SubscriptionKey: "sub-key",
			SubUrls:         []string{"https://legacy.example.com/sub"},
		})
		got := getExportLinks(t)
		link, ok := got["default"]
		if !ok || len(got) != 1 {
			t.Fatalf("有效旧配置应只含 default，实际 %v", got)
		}
		if link.Token != "sub-key" {
			t.Errorf("应下发订阅凭据 sub-key，实际 %q", link.Token)
		}
		if link.Base == "" || link.Base[len(link.Base)-len("/group/default"):] != "/group/default" {
			t.Errorf("default 链接基址不对：%q", link.Base)
		}
	})

	t.Run("显式 default 保留且忽略全局旧来源", func(t *testing.T) {
		restoreConfigForTest(t)
		config.Store(&config.Config{
			SubscriptionKey: "sub-key",
			SubUrls:         []string{"https://ignored.example.com/sub"},
			Groups: []config.GroupConfig{
				{Name: "default"},
				{Name: "off", Enabled: boolPtr(false)},
			},
		})
		got := getExportLinks(t)
		if _, ok := got["default"]; !ok || len(got) != 1 {
			t.Fatalf("显式 default 应保留且只导出启用组，实际 %v", got)
		}
		if _, ok := got["off"]; ok {
			t.Fatalf("禁用组不应导出，实际 %v", got)
		}
	})
}

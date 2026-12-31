package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// 旧配置（只写全局 sub-urls、没有 groups 列表）由 ResolveAllGroups 合成名为
// default 的组参与检测。下面几条锁定「检测能跑到的组，读取类接口必须同样看得见」：
// 这些断言在旧实现上会红（读取侧只遍历原始 Config.Groups）。

func TestLegacyDefaultGroupAppearsInGroupNames(t *testing.T) {
	old := config.Current()
	t.Cleanup(func() { config.Store(old) })

	config.Store(&config.Config{SubUrls: []string{"https://legacy.example.com/sub"}})
	names := groupNames()
	if len(names) != 1 || names[0] != "default" {
		t.Fatalf("旧配置的隐式 default 组应出现在 groupNames（启动默认分享补齐依赖它），实际 %v", names)
	}

	// 零配置（无 groups 且无 sub-urls）不得凭空多出一个 default 分享对象。
	config.Store(&config.Config{})
	if got := groupNames(); len(got) != 0 {
		t.Fatalf("零配置不应暴露 default 组，实际 %v", got)
	}
}

func TestCreateShareAcceptsLegacyDefaultGroup(t *testing.T) {
	old := config.Current()
	t.Cleanup(func() { config.Store(old) })
	config.Store(&config.Config{SubUrls: []string{"https://legacy.example.com/sub"}})
	useTestStore(t, newMemStore(t))
	gin.SetMode(gin.TestMode)

	app := &App{}
	r := gin.New()
	r.POST("/api/shares", app.createShareHandler)
	req := httptest.NewRequest(http.MethodPost, "/api/shares", strings.NewReader(`{"group":"default"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("旧配置 default 组应可创建分享，实际 %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Share Share `json:"share"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v body=%s", err, w.Body.String())
	}
	if resp.Share.GroupName != "default" {
		t.Fatalf("新建分享应挂在 default 组，实际 group=%q", resp.Share.GroupName)
	}
}

// 零配置时 ResolveAllGroups 仍会合成兜底组，但 API 层不能把它当成可分享的真实组：
// 保持既有「尚未配置任何分组」的 400 语义。
func TestCreateShareRejectsZeroConfigDefaultGroup(t *testing.T) {
	old := config.Current()
	t.Cleanup(func() { config.Store(old) })
	config.Store(&config.Config{})
	useTestStore(t, newMemStore(t))
	gin.SetMode(gin.TestMode)

	app := &App{}
	r := gin.New()
	r.POST("/api/shares", app.createShareHandler)
	req := httptest.NewRequest(http.MethodPost, "/api/shares", strings.NewReader(`{"group":"default"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("零配置不应允许为 default 建分享，实际 %d body=%s", w.Code, w.Body.String())
	}
}

func TestGroupStatsIncludesLegacyDefaultGroup(t *testing.T) {
	old := config.Current()
	t.Cleanup(func() { config.Store(old) })
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	config.Store(&config.Config{
		OutputDir:  dir,
		ListenPort: ":18199",
		SubUrls:    []string{"https://legacy.example.com/feed"},
	})
	writeStatsFixture(t, dir, "default", `{"group":"default","total":2,"alive":1,"skipped":1,"slow":0,"nodes":[
		{"name":"n1","type":"ss","state":"alive","source":"https://legacy.example.com/feed"},
		{"name":"n2","type":"ss","state":"skipped","source":"https://legacy.example.com/feed"}]}`)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/groups/stats", nil)
	(&App{}).getGroupStats(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	var resp statsResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v body=%s", err, w.Body.String())
	}
	g, ok := resp.Groups["default"]
	if !ok {
		t.Fatalf("旧配置的 default 组统计应出现在 /api/groups/stats，实际 %v", resp.Groups)
	}
	if g.Total != 2 || g.Alive != 1 || g.Skipped != 1 || !g.HasData {
		t.Fatalf("default 组统计不符: %+v", g)
	}
}

func TestNodesViewMergesLegacyDefaultGroup(t *testing.T) {
	old := config.Current()
	t.Cleanup(func() { config.Store(old) })
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	config.Store(&config.Config{
		OutputDir: dir,
		SubUrls:   []string{"https://legacy.example.com/feed"},
	})
	gd := filepath.Join(dir, "groups", "default")
	if err := os.MkdirAll(gd, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := `{"group":"default","total":1,"alive":1,"skipped":0,"slow":0,"nodes":[{"name":"旧配置节点"}]}`
	if err := os.WriteFile(filepath.Join(gd, "nodes-view.json"), []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/nodes-view", nil)
	app.getNodesView(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "旧配置节点") {
		t.Fatalf("全组合并应包含旧配置 default 组的节点，实际 %s", w.Body.String())
	}
}

func TestTriggerGroupCheckAcceptsLegacyDefaultGroup(t *testing.T) {
	old := config.Current()
	t.Cleanup(func() { config.Store(old) })
	config.Store(&config.Config{SubUrls: []string{"https://legacy.example.com/feed"}})

	oldHook := groupCheckRunForTest
	groupCheckRunForTest = func(a *App, name string) error { return nil }
	app := &App{}
	app.checkChan = make(chan struct{}, 1)
	t.Cleanup(func() {
		groupCheckRunForTest = oldHook
		app.checking.Store(false)
	})

	r := groupCheckRouter(app)
	req := httptest.NewRequest(http.MethodPost, "/api/groups/default/check", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("旧配置 default 组应可触发单组检测，实际 %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "default") {
		t.Fatalf("响应应回显 default 组名，实际 %s", w.Body.String())
	}
}
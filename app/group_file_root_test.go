package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// makeDirLinkForTest 创建目录链接：POSIX 用 os.Symlink；Windows 无权限时退回
// 不需要管理员权限的目录 junction（mklink /J）。两者 EvalSymlinks 都会解析。
func makeDirLinkForTest(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		t.Cleanup(func() { _ = os.Remove(link) })
		return
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		if err != nil {
			t.Skipf("当前平台无法创建目录链接: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		t.Cleanup(func() { _ = os.Remove(link) })
		return
	}
	t.Skip("当前平台/权限不允许创建目录链接")
}

// groupFileRootFixture 构造临时 output 根：
//
//	good  -> 正常组，所有产物都在组目录内；
//	leak  -> 目录链接到 output 外的临时目录（含外部文件）；
//	alias -> 目录链接到同 output 根下的 good（跨组读取）。
func groupFileRootFixture(t *testing.T) string {
	t.Helper()
	outRoot := t.TempDir()
	outside := t.TempDir()
	groupsDir := filepath.Join(outRoot, "groups")
	goodDir := filepath.Join(groupsDir, "good")
	if err := os.MkdirAll(goodDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goodView := `{"group":"good","total":2,"alive":1,"skipped":1,"slow":0,` +
		`"nodes":[{"name":"INSIDE-GOOD","state":"alive","source":"https://good.example/sub"},` +
		`{"name":"INSIDE-SKIP","state":"skipped","source":"https://good.example/sub"}]}`
	outsideView := `{"group":"leak","total":5,"alive":5,"skipped":0,"slow":0,` +
		`"nodes":[{"name":"OUTSIDE-SECRET","state":"alive","source":"https://outside.example/sub"}]}`
	if err := os.WriteFile(filepath.Join(goodDir, "nodes-view.json"), []byte(goodView), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goodDir, "surge.conf"), []byte("SURGE-GOOD\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goodDir, "all.yaml"), []byte("proxies:\n  - name: GOOD-NODE\n    type: ss\n    server: 1.1.1.1\n    port: 8388\n    cipher: aes-128-gcm\n    password: pw\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "nodes-view.json"), []byte(outsideView), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "surge.conf"), []byte("SURGE-OUTSIDE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "all.yaml"), []byte("proxies:\n  - name: OUTSIDE-NODE\n    type: ss\n    server: 9.9.9.9\n    port: 8388\n    cipher: aes-128-gcm\n    password: pw\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeDirLinkForTest(t, outside, filepath.Join(groupsDir, "leak"))
	makeDirLinkForTest(t, goodDir, filepath.Join(groupsDir, "alias"))
	return outRoot
}

func TestNodesViewRejectsGroupDirLink(t *testing.T) {
	restoreConfigForTest(t)
	outRoot := groupFileRootFixture(t)
	config.Store(&config.Config{
		OutputDir: outRoot,
		Groups:    []config.GroupConfig{{Name: "good"}, {Name: "leak"}, {Name: "alias"}},
	})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := &App{}
	r.GET("/api/nodes-view", app.getNodesView)

	get := func(query string) (map[string]any, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/nodes-view"+query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("nodes-view%s 应 200，实际 %d body=%s", query, w.Code, w.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatalf("nodes-view%s 不是 JSON: %v body=%s", query, err, w.Body.String())
		}
		return payload, w.Body.String()
	}

	leak, body := get("?group=leak")
	if body == "" || strings.Contains(body, "OUTSIDE-SECRET") {
		t.Fatalf("组目录软链不得读出外部节点: %s", body)
	}
	if intField(leak["total"]) != 0 {
		t.Fatalf("外部组目录应返回空视图 total=0，实际 %v", leak["total"])
	}
	alias, body := get("?group=alias")
	if strings.Contains(body, "INSIDE-GOOD") || intField(alias["total"]) != 0 {
		t.Fatalf("跨组目录软链不得读出 good 组节点: %s", body)
	}
	good, _ := get("?group=good")
	if intField(good["total"]) != 2 {
		t.Fatalf("正常组应保留节点视图 total=2，实际 %v", good["total"])
	}
	all, body := get("")
	if strings.Contains(body, "OUTSIDE-SECRET") || strings.Count(body, "INSIDE-GOOD") != 1 {
		t.Fatalf("全组合并应只含正常组一次：%s", body)
	}
	if intField(all["total"]) != 2 || intField(all["skipped"]) != 1 {
		t.Fatalf("全组合并应只统计正常组 total=2，实际 %v", all["total"])
	}
}

func TestGroupStatsRejectsGroupDirLink(t *testing.T) {
	restoreConfigForTest(t)
	outRoot := groupFileRootFixture(t)
	config.Store(&config.Config{
		OutputDir: outRoot,
		Groups:    []config.GroupConfig{{Name: "good"}, {Name: "leak"}, {Name: "alias"}},
	})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := &App{}
	r.GET("/api/groups/stats", app.getGroupStats)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/groups/stats", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("stats 应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Groups map[string]groupStat `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("stats 不是 JSON: %v body=%s", err, w.Body.String())
	}
	if st := resp.Groups["leak"]; st.HasData || st.Total != 0 {
		t.Fatalf("外部组目录统计应为 hasData=false total=0，实际 %+v", st)
	}
	if st := resp.Groups["alias"]; st.HasData || st.Total != 0 {
		t.Fatalf("跨组目录统计应为 hasData=false total=0，实际 %+v", st)
	}
	if st := resp.Groups["good"]; !st.HasData || st.Total != 2 {
		t.Fatalf("正常组统计应保留 hasData=true total=2，实际 %+v", st)
	}
}

func TestGroupAndExportRejectGroupDirLink(t *testing.T) {
	restoreConfigForTest(t)
	outRoot := groupFileRootFixture(t)

	gin.SetMode(gin.TestMode)
	groupRouter := gin.New()
	RegisterGroupRoutes(groupRouter, outRoot, nil)
	w := httptest.NewRecorder()
	groupRouter.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/group/leak/surge.conf", nil))
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "SURGE-OUTSIDE") {
		t.Fatalf("外部组目录不得经 /group 读取：code=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	groupRouter.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/group/good/surge.conf", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SURGE-GOOD") {
		t.Fatalf("正常组 /group 应可读：code=%d body=%s", w.Code, w.Body.String())
	}

	export := exportRouter(&App{}, outRoot)
	w = httptest.NewRecorder()
	export.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/export/leak/surge.conf", nil))
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "SURGE-OUTSIDE") {
		t.Fatalf("外部组目录不得经 /api/export 读取：code=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	export.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/export/good/surge.conf", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SURGE-GOOD") {
		t.Fatalf("正常组 /api/export 应可读：code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestShareFileAndBase64RejectGroupDirLink(t *testing.T) {
	restoreConfigForTest(t)
	outRoot := groupFileRootFixture(t)
	config.Store(&config.Config{OutputDir: outRoot, SubscriptionKey: "sub-key"})

	s := newMemStore(t)
	useTestStore(t, s)
	leakShare, err := s.Create("leak", "", time.Time{}, []string{"surge.conf"})
	if err != nil {
		t.Fatalf("创建 leak 分享失败: %v", err)
	}
	goodShare, err := s.Create("good", "", time.Time{}, []string{"surge.conf"})
	if err != nil {
		t.Fatalf("创建 good 分享失败: %v", err)
	}
	aliasShare, err := s.Create("alias", "", time.Time{}, []string{"all.yaml"})
	if err != nil {
		t.Fatalf("创建 alias 分享失败: %v", err)
	}
	goodBase64Share, err := s.Create("good", "", time.Time{}, []string{"all.yaml"})
	if err != nil {
		t.Fatalf("创建 good base64 分享失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	(&App{}).registerGroupShareRoutes(r)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/share/"+leakShare.ID+"/surge.conf?code="+leakShare.ID, nil))
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "SURGE-OUTSIDE") {
		t.Fatalf("外部组目录不得经 /share 文件读取：code=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/share/"+goodShare.ID+"/surge.conf?code="+goodShare.ID, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SURGE-GOOD") {
		t.Fatalf("正常组 /share 文件应可读：code=%d body=%s", w.Code, w.Body.String())
	}

	// alias 是指向 good 的目录链接（仍位于 output 根内）：基准只判 output 根时
	// 会放行跨组读取；必须按“仍在本组预期目录”拒绝。
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/share/"+aliasShare.ID+"/auto?code="+aliasShare.ID+"&target=base64", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("跨组目录链接不得经 Base64 分享读取，期望 403，实际 %d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/share/"+goodBase64Share.ID+"/auto?code="+goodBase64Share.ID+"&target=base64", nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) == "" {
		t.Fatalf("正常组 Base64 分享应可读：code=%d body=%s", w.Code, w.Body.String())
	}
}

// TestGroupFileAccessUsesTrustedRootResolver 锁定组文件读取的唯一判界入口：
// 不能再用从请求/配置拼出的 groupDir 作 resolveUnderDir 的 base（组目录自身是
// 软链时 realDir 也随之到外部）；必须走 resolveGroupFile(outputRoot, group, file)。
// 先能红：旧实现这四个源码文件均不含 resolveGroupFile，且把 groupDir 传给
// resolveUnderDir；Windows junction 下旧 resolveUnderDir 只是因 Eval 失败偶然拒绝。
func TestGroupFileAccessUsesTrustedRootResolver(t *testing.T) {
	for _, name := range []string{
		"gateway.go", "export_api.go", "share_handler.go", "group_stats_api.go", "server.go",
	} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		src := string(data)
		if !strings.Contains(src, "resolveGroupFile(") {
			t.Errorf("%s 未接入 resolveGroupFile：组文件判界必须以受信任的 output 根为基座", name)
		}
		if strings.Contains(src, "resolveUnderDir(groupDir") {
			t.Errorf("%s 仍把 groupDir 作为 resolveUnderDir 的 base：组目录自身软链会绕过", name)
		}
	}
}

func TestResolveGroupFileContract(t *testing.T) {
	outRoot := groupFileRootFixture(t)
	if _, ok := resolveGroupFile(outRoot, "good", "surge.conf"); !ok {
		t.Fatal("正常组内文件应通过解析")
	}
	if _, ok := resolveGroupFile(outRoot, "good", "../leak/surge.conf"); ok {
		t.Fatal("相对路径穿越应拒绝")
	}
	if _, ok := resolveGroupFile(outRoot, "..", "surge.conf"); ok {
		t.Fatal("非法组名应拒绝")
	}
	if _, ok := resolveGroupFile(outRoot, "leak", "surge.conf"); ok {
		t.Fatal("指向 output 外的组目录链接应拒绝")
	}
	if _, ok := resolveGroupFile(outRoot, "alias", "surge.conf"); ok {
		t.Fatal("指向同 output 根其它组的目录链接应拒绝")
	}
	if _, ok := resolveGroupFile(outRoot, "good", "missing.conf"); ok {
		t.Fatal("不存在的文件应拒绝")
	}
}

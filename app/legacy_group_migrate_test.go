package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
)

// 这组测试锁定 Task 12 的窄迁移契约：旧配置只写全局 sub-urls 时，
// 由用户显式确认的 POST /api/groups/migrate-legacy 只把 name/remark/urls
// 三个键写进 groups 顶层，保留 sub-urls、其它键、注释与行尾；不碰分享，
// 不固化继承字段，失败时显式恢复原字节并再次尝试重载。

const legacyTestAPIKey = "test-admin-key"

type legacyMigrationResp struct {
	OK      bool   `json:"ok"`
	Pending bool   `json:"pending"`
	Message string `json:"message"`
	Error   string `json:"error"`
}

func decodeLegacyMigrationResp(t *testing.T, w *httptest.ResponseRecorder) legacyMigrationResp {
	t.Helper()
	var resp legacyMigrationResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v: %s", err, w.Body.String())
	}
	return resp
}

func mustReadLegacyFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	return data
}

// legacyConfigLines 生成一份只含旧全局 sub-urls 的配置文本行（不含 groups）。
// 凭据键写齐，避免加载补齐逻辑把测试变成配置迁移之外的写盘。
func legacyConfigLines(subURLs ...string) []string {
	lines := []string{
		"# 顶层注释保留",
		"listen-port: ':18199'",
		"api-key: '" + legacyTestAPIKey + "'",
		"subscription-key: 'test-sub-key'",
		"sub-urls:",
	}
	for _, u := range subURLs {
		lines = append(lines, "  - '"+u+"'")
	}
	lines = append(lines, "other-key: 'keep-me'")
	return lines
}

func legacyCRLF(lines []string) string {
	return strings.Join(lines, "\r\n") + "\r\n"
}

func newLegacyMigrationTestApp(t *testing.T, content string) (*App, string) {
	t.Helper()
	restoreConfigForTest(t)
	gin.SetMode(gin.TestMode)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写测试配置失败: %v", err)
	}
	// fixed 一份带 APIKey 的当前配置供 authMiddleware 比对；不落盘。
	config.Store(&config.Config{APIKey: legacyTestAPIKey})
	return &App{configPath: path}, path
}

func postLegacyMigration(t *testing.T, app *App, apiKey string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	app.registerAPIRoutes(router)
	req := httptest.NewRequest(http.MethodPost, "/api/groups/migrate-legacy", nil)
	if apiKey != "" {
		req.Header.Set(APIAuthHeader, apiKey)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

// legacyLoadConfig 按运行期口径（OriginDefaultConfig 打底并深拷贝切片）解析配置。
func legacyLoadConfig(t *testing.T, data []byte) config.Config {
	t.Helper()
	loaded := *config.OriginDefaultConfig
	loaded.Platforms = append([]string(nil), loaded.Platforms...)
	loaded.NameBlocks = append([]config.NameBlock(nil), loaded.NameBlocks...)
	if err := yaml.Unmarshal(data, &loaded); err != nil {
		t.Fatalf("解析迁移后的配置失败: %v\n%s", err, data)
	}
	return loaded
}

func legacyGroupsFromRaw(t *testing.T, data []byte) []map[string]any {
	t.Helper()
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("解析迁移后的原始 map 失败: %v\n%s", err, data)
	}
	v, ok := raw["groups"]
	if !ok {
		t.Fatalf("迁移后缺少 groups 段:\n%s", data)
	}
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("groups 不是列表: %T", v)
	}
	out := make([]map[string]any, 0, len(list))
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("groups[%d] 不是映射: %T", i, item)
		}
		out = append(out, m)
	}
	return out
}

func legacyAnyStrings(t *testing.T, v any) []string {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("期望字符串列表，实际 %T: %v", v, v)
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("列表元素不是字符串: %T", item)
		}
		out = append(out, s)
	}
	return out
}

func legacyAssertAllCRLF(t *testing.T, data []byte) {
	t.Helper()
	lf := bytes.Count(data, []byte("\n"))
	crlf := bytes.Count(data, []byte("\r\n"))
	if lf != crlf {
		t.Fatalf("迁移后出现裸 LF：LF=%d CRLF=%d\n%s", lf, crlf, data)
	}
}

// legacyAssertLinesPreserved 断言原配置的每一行都按原顺序保留在新内容中
// （允许在任意位置插入新的 groups 段，但不允许改写原有行）。
func legacyAssertLinesPreserved(t *testing.T, origContent string, out []byte) {
	t.Helper()
	origLines := strings.Split(strings.TrimSuffix(origContent, "\r\n"), "\r\n")
	outLines := strings.Split(string(out), "\r\n")
	pos := 0
	for _, want := range origLines {
		found := false
		for pos < len(outLines) {
			if outLines[pos] == want {
				found = true
				pos++
				break
			}
			pos++
		}
		if !found {
			t.Fatalf("原始行丢失或被改写: %q", want)
		}
	}
}

type legacyShareSnapshot struct {
	ID        string
	GroupName string
	Enabled   bool
	Note      string
	CreatedAt time.Time
	ExpiresAt time.Time
	Files     []string
	Default   bool
}

func legacyShareSnapshots(s *ShareStore) map[string]legacyShareSnapshot {
	out := make(map[string]legacyShareSnapshot)
	for _, sh := range s.List() {
		out[sh.ID] = legacyShareSnapshot{
			ID:        sh.ID,
			GroupName: sh.GroupName,
			Enabled:   sh.Enabled,
			Note:      sh.Note,
			CreatedAt: sh.CreatedAt,
			ExpiresAt: sh.ExpiresAt,
			Files:     append([]string(nil), sh.Files...),
			Default:   sh.Default,
		}
	}
	return out
}

// TestLegacyMigrationRouteRequiresAuthAndNoStore 是路由级首格：
// 无凭据 401 且不动盘；带 X-API-Key 对旧配置 200、响应 no-store、文案与字段符合契约。
func TestLegacyMigrationRouteRequiresAuthAndNoStore(t *testing.T) {
	content := legacyCRLF(legacyConfigLines("https://one.example.com/sub", "https://two.example.com/sub"))
	app, path := newLegacyMigrationTestApp(t, content)
	orig := mustReadLegacyFile(t, path)

	w := postLegacyMigration(t, app, "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("无凭据 POST 应返回 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := mustReadLegacyFile(t, path); !bytes.Equal(got, orig) {
		t.Fatalf("无凭据请求不得改动配置文件")
	}

	w = postLegacyMigration(t, app, legacyTestAPIKey)
	if w.Code != http.StatusOK {
		t.Fatalf("带 X-API-Key 调用迁移应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("迁移响应 Cache-Control 应含 no-store，实际 %q", cc)
	}
	resp := decodeLegacyMigrationResp(t, w)
	if !resp.OK || resp.Pending {
		t.Fatalf("成功响应应为 ok=true pending=false，实际 %+v", resp)
	}
	if resp.Message != "已创建显式 default 分组" {
		t.Fatalf("非 pending 成功文案不符: %q", resp.Message)
	}
}

// TestLegacyMigrationRouteStaysInAuthenticatedGroupsSaveGroup 是源码守卫：
// 迁移路由只能注册一次，且位于挂了 authMiddleware/10MB/noStoreMiddleware 的
// groupsSave 组内，不得挪到匿名路由。
func TestLegacyMigrationRouteStaysInAuthenticatedGroupsSaveGroup(t *testing.T) {
	raw, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatalf("读 server.go: %v", err)
	}
	src := string(raw)
	const routeCall = `groupsSave.POST("/migrate-legacy", app.migrateLegacyDefaultHandler)`
	if got := strings.Count(src, `"/migrate-legacy"`); got != 1 {
		t.Fatalf("migrate-legacy 路由必须在 server.go 中恰好注册一次，实际 %d 次", got)
	}
	if got := strings.Count(src, routeCall); got != 1 {
		t.Fatalf("migrate-legacy 必须注册在 groupsSave 组内: %s", routeCall)
	}

	fnStart := strings.Index(src, "func (app *App) registerAPIRoutes(router *gin.Engine) {")
	if fnStart < 0 {
		t.Fatal("找不到 registerAPIRoutes")
	}
	fnRest := src[fnStart:]
	fnEnd := strings.Index(fnRest[len("func "):], "\nfunc ")
	if fnEnd < 0 {
		t.Fatal("找不到 registerAPIRoutes 结束位置")
	}
	fn := fnRest[:len("func ")+fnEnd]
	routePos := strings.Index(fn, routeCall)
	if routePos < 0 {
		t.Fatalf("registerAPIRoutes 内找不到迁移路由注册")
	}
	groupPos := strings.Index(fn, `groupsSave := router.Group("/api/groups")`)
	if groupPos < 0 || groupPos > routePos {
		t.Fatalf("迁移路由必须在 groupsSave 组声明之后注册")
	}
	before := fn[groupPos:routePos]
	for _, use := range []string{
		"groupsSave.Use(app.authMiddleware())",
		"groupsSave.Use(bodyLimitMiddleware(groupsBodyBytes))",
		"groupsSave.Use(noStoreMiddleware())",
	} {
		if !strings.Contains(before, use) {
			t.Fatalf("groupsSave 组在注册迁移路由前缺少中间件: %s", use)
		}
	}
	if strings.Contains(src, `api.POST("/groups/migrate-legacy"`) ||
		strings.Contains(src, `router.POST("/api/groups/migrate-legacy"`) {
		t.Fatalf("迁移路由不得挂到匿名路由")
	}
}

func TestMigrateLegacyDefaultWritesOnlyIdentityAndPreservesShape(t *testing.T) {
	rawURLs := []string{"https://one.example.com/sub", "  https://two.example.com/sub  "}
	content := legacyCRLF(legacyConfigLines(rawURLs...))
	app, path := newLegacyMigrationTestApp(t, content)
	orig := mustReadLegacyFile(t, path)

	w := postLegacyMigration(t, app, legacyTestAPIKey)
	if w.Code != http.StatusOK {
		t.Fatalf("旧配置迁移应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	resp := decodeLegacyMigrationResp(t, w)
	if !resp.OK || resp.Pending || resp.Message != "已创建显式 default 分组" {
		t.Fatalf("成功响应不符: %+v", resp)
	}

	data := mustReadLegacyFile(t, path)
	if bytes.Equal(data, orig) {
		t.Fatalf("迁移成功后磁盘应已写入 groups")
	}
	legacyAssertAllCRLF(t, data)
	legacyAssertLinesPreserved(t, content, data)
	if !strings.Contains(string(data), "# 顶层注释保留") {
		t.Fatalf("顶层注释丢失:\n%s", data)
	}

	groups := legacyGroupsFromRaw(t, data)
	if len(groups) != 1 {
		t.Fatalf("groups 应恰 1 项，实际 %d: %v", len(groups), groups)
	}
	g := groups[0]
	if len(g) != 3 {
		t.Fatalf("迁移组项键集合应恰为 name/remark/urls 三键，实际 %v", g)
	}
	for _, k := range []string{"name", "remark", "urls"} {
		if _, ok := g[k]; !ok {
			t.Fatalf("迁移组项缺少键 %q: %v", k, g)
		}
	}
	if g["name"] != "default" {
		t.Fatalf("迁移组名应为 default，实际 %v", g["name"])
	}
	if g["remark"] != "默认组" {
		t.Fatalf("迁移组 remark 应为解析后的「默认组」，实际 %v", g["remark"])
	}
	wantURLs := []string{"https://one.example.com/sub", "https://two.example.com/sub"}
	if got := legacyAnyStrings(t, g["urls"]); !reflect.DeepEqual(got, wantURLs) {
		t.Fatalf("迁移组 urls 应为旧来源清洗结果 %v，实际 %v", wantURLs, got)
	}

	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("解析迁移后的原始 map 失败: %v", err)
	}
	if got := legacyAnyStrings(t, raw["sub-urls"]); !reflect.DeepEqual(got, rawURLs) {
		t.Fatalf("旧 sub-urls 必须原值保留 %v，实际 %v", rawURLs, got)
	}
	for k, want := range map[string]string{
		"listen-port":      ":18199",
		"api-key":          legacyTestAPIKey,
		"subscription-key": "test-sub-key",
		"other-key":        "keep-me",
	} {
		if raw[k] != want {
			t.Fatalf("顶层键 %s 应保持 %q，实际 %v", k, want, raw[k])
		}
	}

	loaded := legacyLoadConfig(t, data)
	if !reflect.DeepEqual(loaded.SubUrls, rawURLs) {
		t.Fatalf("配置解析层 sub-urls 应原值保留 %v，实际 %v", rawURLs, loaded.SubUrls)
	}
	if len(loaded.Groups) != 1 {
		t.Fatalf("配置解析层 groups 应恰 1 项，实际 %+v", loaded.Groups)
	}
	wantGroup := config.GroupConfig{
		Name:   "default",
		Remark: "默认组",
		URLs:   wantURLs,
	}
	if !reflect.DeepEqual(loaded.Groups[0], wantGroup) {
		t.Fatalf("迁移只应写 name/remark/urls，其余继承字段必须保持 nil/零值。\n实际: %+v\n期望: %+v", loaded.Groups[0], wantGroup)
	}
	// DeepEqual 已覆盖；显式列出关键字段让失败更易读。
	if loaded.Groups[0].NameBlocks != nil || loaded.Groups[0].FilterProtocols != nil || loaded.Groups[0].Enabled != nil {
		t.Fatalf("继承字段不得被显式固化: %+v", loaded.Groups[0])
	}
}

func TestMigrateLegacyDefaultInheritsGlobalValues(t *testing.T) {
	content := legacyCRLF(legacyConfigLines("https://one.example.com/sub"))
	app, path := newLegacyMigrationTestApp(t, content)
	if w := postLegacyMigration(t, app, legacyTestAPIKey); w.Code != http.StatusOK {
		t.Fatalf("旧配置迁移应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	loaded := legacyLoadConfig(t, mustReadLegacyFile(t, path))
	if len(loaded.Groups) != 1 || loaded.Groups[0].Name != "default" {
		t.Fatalf("迁移后应恰有一组 default，实际 %+v", loaded.Groups)
	}

	// 先在迁移时的全局值上确认默认组跟随全局。
	base := config.ResolveGroup(loaded.Groups[0], loaded)
	if base.Name != "default" || base.Remark != "默认组" {
		t.Fatalf("解析后的 default 组身份不符: name=%q remark=%q", base.Name, base.Remark)
	}
	if base.MinSpeed != loaded.MinSpeed || base.EnhancedTag != loaded.EnhancedTag ||
		base.ISPCheck != loaded.ISPCheck || base.SpeedTestURL != loaded.SpeedTestURL ||
		!reflect.DeepEqual(base.NameBlocks, loaded.NameBlocks) {
		t.Fatalf("迁移组在原始全局下未继承生效值: %+v", base)
	}

	// 修改全局生效项后重新解析：default 组必须跟随新全局值，而不是迁移时写死。
	changed := loaded
	changed.MinSpeed = 321
	changed.EnhancedTag = true
	changed.ISPCheck = true
	changed.SpeedTestURL = "https://speed.example.com/100m"
	changed.MediaCheck = true
	changed.NodePrefix = "pre-"
	changed.Suffix = "-suf"
	changed.UnifyName = true
	changed.Separator = "::"
	changed.SuccessLimit = 77
	changed.NameBlocks = []config.NameBlock{{Type: config.NameBlockCountry}, {Type: config.NameBlockIndex}}
	changed.Platforms = []string{"openai"}

	res := config.ResolveGroup(loaded.Groups[0], changed)
	if res.Name != "default" || res.Remark != "默认组" {
		t.Fatalf("组名/备注不应随全局变化: name=%q remark=%q", res.Name, res.Remark)
	}
	if res.MinSpeed != changed.MinSpeed {
		t.Fatalf("MinSpeed 应跟随全局 %d，实际 %d", changed.MinSpeed, res.MinSpeed)
	}
	if res.EnhancedTag != changed.EnhancedTag {
		t.Fatalf("EnhancedTag 应跟随全局 %v", changed.EnhancedTag)
	}
	if res.ISPCheck != changed.ISPCheck {
		t.Fatalf("ISPCheck 应跟随全局 %v", changed.ISPCheck)
	}
	if res.SpeedTestURL != changed.SpeedTestURL {
		t.Fatalf("SpeedTestURL 应跟随全局 %q，实际 %q", changed.SpeedTestURL, res.SpeedTestURL)
	}
	if res.MediaCheck != changed.MediaCheck {
		t.Fatalf("MediaCheck 应跟随全局 %v", changed.MediaCheck)
	}
	if res.NodePrefix != changed.NodePrefix || res.Suffix != changed.Suffix || res.UnifyName != changed.UnifyName {
		t.Fatalf("命名全局项未跟随: prefix=%q suffix=%q unify=%v", res.NodePrefix, res.Suffix, res.UnifyName)
	}
	if res.Separator != changed.Separator {
		t.Fatalf("Separator 应跟随全局 %q，实际 %q", changed.Separator, res.Separator)
	}
	if res.SuccessLimit != changed.SuccessLimit {
		t.Fatalf("SuccessLimit 应跟随全局 %d，实际 %d", changed.SuccessLimit, res.SuccessLimit)
	}
	if !reflect.DeepEqual(res.NameBlocks, changed.NameBlocks) {
		t.Fatalf("NameBlocks 应跟随全局 %+v，实际 %+v", changed.NameBlocks, res.NameBlocks)
	}
	if !res.CheckSpeed {
		t.Fatalf("全局 SpeedTestURL 非空时 CheckSpeed 应随之生效")
	}
}

func TestMigrateLegacyDefaultPreservesDefaultShare(t *testing.T) {
	s := newMemStore(t)
	useTestStore(t, s)
	// 除 default 外再放一条属于已不存在组 ghost 的默认分享：
	// 若迁移代码将来调用 SyncSharesWithGroups/PruneDefaults，ghost 会被清掉而报红。
	if _, err := s.EnsureDefaultShares([]string{"default", "ghost"}); err != nil {
		t.Fatalf("准备默认分享失败: %v", err)
	}
	before := legacyShareSnapshots(s)
	if len(before) != 2 {
		t.Fatalf("准备阶段应有 2 条默认分享，实际 %d", len(before))
	}
	sharesBefore, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatalf("读取 shares.json 失败: %v", err)
	}

	content := legacyCRLF(legacyConfigLines("https://one.example.com/sub"))
	app, _ := newLegacyMigrationTestApp(t, content)
	w := postLegacyMigration(t, app, legacyTestAPIKey)
	if w.Code != http.StatusOK {
		t.Fatalf("旧配置迁移应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}

	after := legacyShareSnapshots(s)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("迁移不得新建/删除/修改任何分享（含默认分享）:\nbefore=%+v\nafter=%+v", before, after)
	}
	defCount := 0
	for _, sh := range s.List() {
		if sh.Default && sh.GroupName == "default" {
			defCount++
			if sh.ID != before[sh.ID].ID || sh.GroupName != "default" || sh.Default != before[sh.ID].Default ||
				sh.Enabled != before[sh.ID].Enabled || !reflect.DeepEqual(sh.Files, before[sh.ID].Files) {
				t.Fatalf("default 默认分享字段被改动: %+v", sh)
			}
		}
	}
	if defCount != 1 {
		t.Fatalf("default 组应恰有 1 条默认分享，实际 %d", defCount)
	}
	sharesAfter, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatalf("读取迁移后的 shares.json 失败: %v", err)
	}
	if !bytes.Equal(sharesBefore, sharesAfter) {
		t.Fatalf("迁移不得改写 shares.json")
	}
}

func TestMigrateLegacyDefaultSecondRequestConflicts(t *testing.T) {
	content := legacyCRLF(legacyConfigLines("https://one.example.com/sub"))
	app, path := newLegacyMigrationTestApp(t, content)
	if w := postLegacyMigration(t, app, legacyTestAPIKey); w.Code != http.StatusOK {
		t.Fatalf("首次迁移应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	afterFirst := mustReadLegacyFile(t, path)

	w := postLegacyMigration(t, app, legacyTestAPIKey)
	if w.Code != http.StatusConflict {
		t.Fatalf("第二次迁移应返回 409，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := mustReadLegacyFile(t, path); !bytes.Equal(got, afterFirst) {
		t.Fatalf("409 时磁盘字节不得变化")
	}
	loaded := legacyLoadConfig(t, afterFirst)
	if len(loaded.Groups) != 1 || loaded.Groups[0].Name != "default" {
		t.Fatalf("仍应只有一组 default，实际 %+v", loaded.Groups)
	}
	if resp := decodeLegacyMigrationResp(t, w); resp.OK {
		t.Fatalf("冲突响应不应 ok=true: %+v", resp)
	}
}

func TestMigrateLegacyDefaultReportsReadFailure(t *testing.T) {
	restoreConfigForTest(t)
	gin.SetMode(gin.TestMode)
	config.Store(&config.Config{APIKey: legacyTestAPIKey})
	path := filepath.Join(t.TempDir(), "missing.yaml")
	app := &App{configPath: path}

	w := postLegacyMigration(t, app, legacyTestAPIKey)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("读取配置失败应返回 500，实际 %d: %s", w.Code, w.Body.String())
	}
	resp := decodeLegacyMigrationResp(t, w)
	if resp.OK || !strings.Contains(resp.Error, "读取配置文件失败") {
		t.Fatalf("500 响应应说明读取配置文件失败: %+v", resp)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("读取失败时不得创建配置文件，stat err=%v", err)
	}
}

func TestMigrateLegacyDefaultRejectsExplicitAndZeroConfig(t *testing.T) {
	cases := []struct {
		name       string
		content    string
		wantStatus int
	}{
		{
			name: "已有显式普通组",
			content: legacyCRLF([]string{
				"api-key: '" + legacyTestAPIKey + "'",
				"subscription-key: 'test-sub-key'",
				"sub-urls:",
				"  - 'https://legacy.example.com/sub'",
				"groups:",
				"  - name: g1",
				"    urls:",
				"      - 'https://g1.example.com/sub'",
			}),
			wantStatus: http.StatusConflict,
		},
		{
			name: "已有显式default组且旧来源非空",
			content: legacyCRLF([]string{
				"api-key: '" + legacyTestAPIKey + "'",
				"subscription-key: 'test-sub-key'",
				"sub-urls:",
				"  - 'https://legacy.example.com/sub'",
				"groups:",
				"  - name: default",
				"    urls:",
				"      - 'https://explicit.example.com/sub'",
			}),
			wantStatus: http.StatusConflict,
		},
		{
			name: "零配置",
			content: legacyCRLF([]string{
				"api-key: '" + legacyTestAPIKey + "'",
				"subscription-key: 'test-sub-key'",
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "全空白sub-urls",
			content: legacyCRLF([]string{
				"api-key: '" + legacyTestAPIKey + "'",
				"subscription-key: 'test-sub-key'",
				"sub-urls:",
				"  - '   '",
				"  - ''",
			}),
			wantStatus: http.StatusBadRequest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := newLegacyMigrationTestApp(t, tc.content)
			orig := mustReadLegacyFile(t, path)
			w := postLegacyMigration(t, app, legacyTestAPIKey)
			if w.Code != tc.wantStatus {
				t.Fatalf("期望 %d，实际 %d: %s", tc.wantStatus, w.Code, w.Body.String())
			}
			if got := mustReadLegacyFile(t, path); !bytes.Equal(got, orig) {
				t.Fatalf("拒绝时磁盘字节不得变化")
			}
		})
	}
}

func TestMigrateLegacyDefaultRejectsInvalidSourceWithoutLeaking(t *testing.T) {
	cases := []struct {
		name string
		url  string
	}{
		{"非http方案带凭据与token", "ftp://user:pass@example.com/sub?token=SECRET"},
		{"回环地址带凭据与token", "https://user:pass@127.0.0.1:8199/sub?token=SECRET"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			prevLogger := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prevLogger) })

			content := legacyCRLF(legacyConfigLines(tc.url))
			app, path := newLegacyMigrationTestApp(t, content)
			orig := mustReadLegacyFile(t, path)

			w := postLegacyMigration(t, app, legacyTestAPIKey)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("非法来源应返回 400，实际 %d: %s", w.Code, w.Body.String())
			}
			if got := mustReadLegacyFile(t, path); !bytes.Equal(got, orig) {
				t.Fatalf("非法来源拒绝时磁盘字节不得变化")
			}
			resp := decodeLegacyMigrationResp(t, w)
			if resp.Error == "" {
				t.Fatalf("拒绝响应应包含 error: %s", w.Body.String())
			}
			body := w.Body.String()
			logs := logBuf.String()
			for _, secret := range []string{"SECRET", "user", "pass", "token="} {
				if strings.Contains(body, secret) {
					t.Fatalf("响应泄露来源凭据片段 %q: %s", secret, body)
				}
				if strings.Contains(logs, secret) {
					t.Fatalf("新增日志泄露来源凭据片段 %q: %s", secret, logs)
				}
			}
		})
	}
}

func TestMigrateLegacyDefaultPendingDuringCheck(t *testing.T) {
	content := legacyCRLF(legacyConfigLines("https://one.example.com/sub"))
	app, path := newLegacyMigrationTestApp(t, content)
	// 真实 ApplyConfigAfterSave 在检测进行中返回 pending=true 且不换内存配置。
	app.ctx = context.Background()
	app.checking.Store(true)

	w := postLegacyMigration(t, app, legacyTestAPIKey)
	if w.Code != http.StatusOK {
		t.Fatalf("检测中迁移应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	resp := decodeLegacyMigrationResp(t, w)
	if !resp.OK || !resp.Pending {
		t.Fatalf("检测中迁移应 ok=true pending=true，实际 %+v", resp)
	}
	if resp.Message != "迁移已写入，本轮检测结束后生效" {
		t.Fatalf("pending 成功文案不符: %q", resp.Message)
	}
	loaded := legacyLoadConfig(t, mustReadLegacyFile(t, path))
	if len(loaded.Groups) != 1 || loaded.Groups[0].Name != "default" {
		t.Fatalf("pending 时磁盘应已迁移出一组 default，实际 %+v", loaded.Groups)
	}
	if groups := config.Current().Groups; len(groups) != 0 {
		t.Fatalf("pending 时内存配置应保持旧的空 groups，实际 %+v", groups)
	}
}

func TestMigrateLegacyDefaultRestoresBytesOnReloadFailure(t *testing.T) {
	t.Run("重载失败后恢复原字节并再次重载", func(t *testing.T) {
		s := newMemStore(t)
		useTestStore(t, s)
		if _, err := s.EnsureDefaultShares([]string{"default"}); err != nil {
			t.Fatalf("准备默认分享失败: %v", err)
		}
		beforeShares := legacyShareSnapshots(s)

		content := legacyCRLF(legacyConfigLines("https://one.example.com/sub"))
		app, path := newLegacyMigrationTestApp(t, content)
		orig := mustReadLegacyFile(t, path)

		origHook := legacyApplyConfigAfterSave
		t.Cleanup(func() { legacyApplyConfigAfterSave = origHook })
		calls := 0
		legacyApplyConfigAfterSave = func(a *App) (bool, error) {
			calls++
			if calls == 1 {
				return false, errors.New("注入的重载失败")
			}
			return false, nil
		}

		w := postLegacyMigration(t, app, legacyTestAPIKey)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("重载失败应返回 500，实际 %d: %s", w.Code, w.Body.String())
		}
		if calls != 2 {
			t.Fatalf("恢复原字节后应再次尝试重载，实际调用 %d 次", calls)
		}
		resp := decodeLegacyMigrationResp(t, w)
		if resp.OK {
			t.Fatalf("失败响应不得 ok=true: %+v", resp)
		}
		if !strings.Contains(resp.Error, "已恢复原配置") {
			t.Fatalf("500 文案应说明已恢复原配置: %q", resp.Error)
		}
		got := mustReadLegacyFile(t, path)
		if !bytes.Equal(got, orig) {
			t.Fatalf("磁盘字节应完全回到迁移前:\n got=%q\nwant=%q", got, orig)
		}
		loaded := legacyLoadConfig(t, got)
		if len(loaded.Groups) != 0 {
			t.Fatalf("恢复后 groups 段应不存在，实际 %+v", loaded.Groups)
		}
		if !reflect.DeepEqual(loaded.SubUrls, []string{"https://one.example.com/sub"}) {
			t.Fatalf("旧 sub-urls 应恢复，实际 %v", loaded.SubUrls)
		}
		if afterShares := legacyShareSnapshots(s); !reflect.DeepEqual(beforeShares, afterShares) {
			t.Fatalf("迁移失败恢复不得改动分享:\nbefore=%+v\nafter=%+v", beforeShares, afterShares)
		}
	})

	t.Run("恢复后再次重载失败仍返回500并说明已恢复", func(t *testing.T) {
		content := legacyCRLF(legacyConfigLines("https://one.example.com/sub"))
		app, path := newLegacyMigrationTestApp(t, content)
		orig := mustReadLegacyFile(t, path)

		origHook := legacyApplyConfigAfterSave
		t.Cleanup(func() { legacyApplyConfigAfterSave = origHook })
		calls := 0
		legacyApplyConfigAfterSave = func(a *App) (bool, error) {
			calls++
			return false, errors.New("注入的重载失败")
		}

		w := postLegacyMigration(t, app, legacyTestAPIKey)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("重载失败应返回 500，实际 %d: %s", w.Code, w.Body.String())
		}
		if calls != 2 {
			t.Fatalf("恢复后无论成功与否都应再次尝试重载，实际调用 %d 次", calls)
		}
		resp := decodeLegacyMigrationResp(t, w)
		if resp.OK || !strings.Contains(resp.Error, "已恢复原配置") {
			t.Fatalf("第二次重载仍失败也必须返回 500 并说明已恢复原配置: %+v", resp)
		}
		if got := mustReadLegacyFile(t, path); !bytes.Equal(got, orig) {
			t.Fatalf("磁盘字节应完全回到迁移前")
		}
	})

	t.Run("磁盘被并发改写时restore返回false且不覆盖新内容", func(t *testing.T) {
		content := legacyCRLF(legacyConfigLines("https://one.example.com/sub"))
		app, path := newLegacyMigrationTestApp(t, content)
		orig := mustReadLegacyFile(t, path)
		concurrent := []byte("# 并发写入者内容\r\napi-key: 'concurrent-key'\r\n")

		origHook := legacyApplyConfigAfterSave
		t.Cleanup(func() { legacyApplyConfigAfterSave = origHook })
		calls := 0
		var writtenByMigration []byte
		legacyApplyConfigAfterSave = func(a *App) (bool, error) {
			calls++
			if calls == 1 {
				data, err := os.ReadFile(a.configPath)
				if err != nil {
					t.Errorf("读取迁移写出的内容失败: %v", err)
					return false, err
				}
				writtenByMigration = append([]byte(nil), data...)
				if err := os.WriteFile(a.configPath, concurrent, 0o600); err != nil {
					t.Errorf("模拟并发写入失败: %v", err)
					return false, err
				}
				return false, errors.New("注入的重载失败")
			}
			return false, nil
		}

		w := postLegacyMigration(t, app, legacyTestAPIKey)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("重载失败应返回 500，实际 %d: %s", w.Code, w.Body.String())
		}
		if calls != 1 {
			t.Fatalf("配置已被并发改动时不应再次重载，实际调用 %d 次", calls)
		}
		resp := decodeLegacyMigrationResp(t, w)
		if resp.OK {
			t.Fatalf("失败响应不得 ok=true: %+v", resp)
		}
		if strings.Contains(resp.Error, "已恢复原配置") {
			t.Fatalf("并发改写分支不得声称已恢复原配置: %q", resp.Error)
		}
		if !strings.Contains(resp.Error, "恢复失败") || !strings.Contains(resp.Error, "并发修改") {
			t.Fatalf("并发改写分支的 500 文案应提示恢复失败/配置已被并发修改: %q", resp.Error)
		}
		if got := mustReadLegacyFile(t, path); !bytes.Equal(got, concurrent) {
			t.Fatalf("恢复失败分支不得覆盖并发新内容，实际 %q", got)
		}

		restored, rerr := app.restoreLegacyDefaultBytes(orig, writtenByMigration)
		if restored {
			t.Fatalf("磁盘已被并发修改时 restoreLegacyDefaultBytes 必须返回 false")
		}
		if rerr == nil {
			t.Fatalf("磁盘已被并发修改时 restoreLegacyDefaultBytes 应返回非 nil error 说明未恢复")
		}
		if got := mustReadLegacyFile(t, path); !bytes.Equal(got, concurrent) {
			t.Fatalf("restoreLegacyDefaultBytes 不得覆盖并发新内容，实际 %q", got)
		}
	})
}

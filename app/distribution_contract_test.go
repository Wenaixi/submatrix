package app

// Task 19：三出口分发契约的 characterization 测试。
//
// 公开/拒绝文件表、marker、分享顺序与 Note 全部在测试内手写，不从
// exportableFiles / shareAllowedFiles / shareFileOrder 等实现常量生成。
// 三出口都走真实路由与既有授权逻辑；受控变异验证见任务报告。

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

const distSubKey = "dist19-subscription-key"

type distArtifact struct {
	Name   string
	Marker string
}

// 公开九项：手写期望表，顺序与内容都不从实现推导。
var distPublicArtifacts = []distArtifact{
	{"all.yaml", "DIST19-ALL-MARKER"},
	{"all-raw.yaml", "DIST19-ALLRAW-MARKER"},
	{"mihomo.yaml", "DIST19-MIHOMO-MARKER"},
	{"surge.conf", "DIST19-SURGE-MARKER"},
	{"loon.conf", "DIST19-LOON-MARKER"},
	{"qx.conf", "DIST19-QX-MARKER"},
	{"singbox.json", "DIST19-SINGBOX-MARKER"},
	{"stash.yaml", "DIST19-STASH-MARKER"},
	{"egern.yaml", "DIST19-EGERN-MARKER"},
}

// 拒绝表中的纯文件名，每项各自带独立敏感 marker。
var distRejectedArtifacts = []distArtifact{
	{"history.yaml", "DIST19-SENSITIVE-HISTORY"},
	{"nodes-view.json", "DIST19-SENSITIVE-NODESVIEW"},
	{"config.yaml", "DIST19-SENSITIVE-CONFIG"},
	{"future.conf", "DIST19-SENSITIVE-FUTURE"},
	{"base64", "DIST19-SENSITIVE-BASE64"},
	{"mihomo.yaml.prev", "DIST19-SENSITIVE-PREV"},
}

const (
	distSubPathMarker       = "DIST19-SENSITIVE-SUBPATH"
	distTraversalMarker     = "DIST19-SENSITIVE-TRAVERSAL"
	distRootTraversalMarker = "DIST19-SENSITIVE-ROOT-TRAVERSAL"
)

type distEnv struct {
	dir          string
	store        *ShareStore
	groupRouter  *gin.Engine
	exportRouter *gin.Engine
	shareRouter  *gin.Engine
}

func distPublicBody(name, marker string) string {
	switch name {
	case "all.yaml":
		return "proxies:\n" +
			"  - name: " + marker + "\n" +
			"    type: ss\n" +
			"    server: 203.0.113.10\n" +
			"    port: 8388\n" +
			"    cipher: aes-128-gcm\n" +
			"    password: dist19-password\n"
	case "mihomo.yaml":
		return "# " + marker + "\n" +
			"proxies:\n" +
			"  - name: DIST19-MIHOMO-NODE\n" +
			"    type: ss\n" +
			"    server: 203.0.113.11\n" +
			"    port: 8388\n" +
			"    cipher: aes-128-gcm\n" +
			"    password: dist19-password\n"
	case "singbox.json":
		return "{\"marker\":\"" + marker + "\"}\n"
	default:
		return "# " + marker + "\n"
	}
}

// distNewEnv 建立临时 groups/g1 产物目录与三出口真实路由：
// /group 走真实订阅鉴权中间件；/api/export 用现有 exportRouter helper；
// /share 用真实 share 路由；store 用既有隔离内存 helper。
func distNewEnv(t *testing.T) *distEnv {
	t.Helper()
	restoreConfigForTest(t)

	dir := t.TempDir()
	config.Store(&config.Config{
		OutputDir:       dir,
		PublicURL:       "https://sub.example.com",
		SubscriptionKey: distSubKey,
	})

	groupDir := filepath.Join(dir, "groups", "g1")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatalf("建组目录失败: %v", err)
	}
	for _, a := range distPublicArtifacts {
		if err := os.WriteFile(filepath.Join(groupDir, a.Name), []byte(distPublicBody(a.Name, a.Marker)), 0o644); err != nil {
			t.Fatalf("写公开文件 %s 失败: %v", a.Name, err)
		}
	}
	for _, a := range distRejectedArtifacts {
		if err := os.WriteFile(filepath.Join(groupDir, a.Name), []byte("# "+a.Marker+"\n"), 0o644); err != nil {
			t.Fatalf("写拒绝文件 %s 失败: %v", a.Name, err)
		}
	}
	subDir := filepath.Join(groupDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("建子目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "all.yaml"), []byte("# "+distSubPathMarker+"\n"), 0o644); err != nil {
		t.Fatalf("写 sub/all.yaml 失败: %v", err)
	}
	// 路径穿越的目标文件：分别位于 groups/ 与 output 根，含各自 marker。
	if err := os.WriteFile(filepath.Join(dir, "groups", "secret.yaml"), []byte("# "+distTraversalMarker+"\n"), 0o644); err != nil {
		t.Fatalf("写穿越目标 groups/secret.yaml 失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.yaml"), []byte("# "+distRootTraversalMarker+"\n"), 0o644); err != nil {
		t.Fatalf("写穿越目标 secret.yaml 失败: %v", err)
	}

	store := newMemStore(t)
	useTestStore(t, store)

	gin.SetMode(gin.TestMode)
	groupRouter := gin.New()
	RegisterGroupRoutes(groupRouter, dir, UnifiedAuthMiddleware())
	exportEngine := exportRouter(&App{}, dir)
	shareRouter := gin.New()
	(&App{}).registerGroupShareRoutes(shareRouter)

	return &distEnv{
		dir:          dir,
		store:        store,
		groupRouter:  groupRouter,
		exportRouter: exportEngine,
		shareRouter:  shareRouter,
	}
}

var distRequestSeq uint32

// distGet 发一次真实路由请求。每个请求使用独立来源 IP：限流桶是进程级
// 共享状态，避免多个用例累计触发 429 干扰白名单/范围断言（限流不是本契约对象）。
func distGet(t *testing.T, router *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	n := atomic.AddUint32(&distRequestSeq, 1)
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = fmt.Sprintf("198.51.100.%d:%d", int(n%250)+1, 20000+int(n))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func distMarkerOf(t *testing.T, name string) string {
	t.Helper()
	for _, a := range distPublicArtifacts {
		if a.Name == name {
			return a.Marker
		}
	}
	t.Fatalf("测试公开表缺少 %s", name)
	return ""
}

// distOtherMarker 返回正文中出现的、除 own 之外的任一已知 marker，未出现返回空串。
// 用来同时防串读、防拒绝文件被下发、防路径穿越读到目标文件。
func distOtherMarker(body, own string) string {
	for _, a := range distPublicArtifacts {
		if a.Marker != own && strings.Contains(body, a.Marker) {
			return a.Name + "(" + a.Marker + ")"
		}
	}
	for _, a := range distRejectedArtifacts {
		if a.Marker != own && strings.Contains(body, a.Marker) {
			return a.Name + "(" + a.Marker + ")"
		}
	}
	for _, a := range []distArtifact{
		{"sub/all.yaml", distSubPathMarker},
		{"../secret.yaml", distTraversalMarker},
		{"../../secret.yaml", distRootTraversalMarker},
	} {
		if a.Marker != own && strings.Contains(body, a.Marker) {
			return a.Name + "(" + a.Marker + ")"
		}
	}
	return ""
}

func TestPublicArtifactMatrixThreeExits(t *testing.T) {
	env := distNewEnv(t)
	share, err := env.store.Create("g1", "", time.Time{}, nil)
	if err != nil {
		t.Fatalf("创建全文件分享失败: %v", err)
	}

	type exitCase struct {
		name        string
		rejectCode  int
		missingCode int
		get         func(file string) *httptest.ResponseRecorder
	}
	exits := []exitCase{
		{
			name:        "group",
			rejectCode:  http.StatusForbidden,
			missingCode: http.StatusNotFound,
			get: func(file string) *httptest.ResponseRecorder {
				return distGet(t, env.groupRouter, "/group/g1/"+file+"?token="+distSubKey)
			},
		},
		{
			name:        "export",
			rejectCode:  http.StatusBadRequest,
			missingCode: http.StatusNotFound,
			get: func(file string) *httptest.ResponseRecorder {
				return distGet(t, env.exportRouter, "/api/export/g1/"+file)
			},
		},
		{
			name:        "share",
			rejectCode:  http.StatusForbidden,
			missingCode: http.StatusForbidden,
			get: func(file string) *httptest.ResponseRecorder {
				return distGet(t, env.shareRouter, "/share/"+share.ID+"/"+file+"?code="+share.ID)
			},
		},
	}

	for _, exit := range exits {
		// 九项公开文件：200、含本文件 marker、不含其它任何文件/拒绝 marker。
		for _, want := range distPublicArtifacts {
			w := exit.get(want.Name)
			if w.Code != http.StatusOK {
				t.Fatalf("%s 出口请求公开文件 %s 应 200，实际 %d body=%s", exit.name, want.Name, w.Code, w.Body.String())
			}
			body := w.Body.String()
			if !strings.Contains(body, want.Marker) {
				t.Fatalf("%s 出口 %s 响应缺本文件 marker %q，body=%s", exit.name, want.Name, want.Marker, body)
			}
			if other := distOtherMarker(body, want.Marker); other != "" {
				t.Fatalf("%s 出口 %s 响应串读了其它文件 marker %s，body=%s", exit.name, want.Name, other, body)
			}
		}

		// 拒绝表纯文件名：三出口按各自既有拒绝状态返回，且不泄露敏感 marker。
		for _, reject := range distRejectedArtifacts {
			w := exit.get(reject.Name)
			if w.Code != exit.rejectCode {
				t.Fatalf("%s 出口请求拒绝文件 %s 应 %d，实际 %d body=%s", exit.name, reject.Name, exit.rejectCode, w.Code, w.Body.String())
			}
			if other := distOtherMarker(w.Body.String(), ""); other != "" {
				t.Fatalf("%s 出口拒绝 %s 却返回敏感 marker %s，body=%s", exit.name, reject.Name, other, w.Body.String())
			}
		}

		// sub/all.yaml 不是纯文件名：三出口都必须 4xx 且不返回其中 marker。
		w := exit.get("sub/all.yaml")
		if w.Code < 400 || w.Code >= 500 {
			t.Fatalf("%s 出口请求 sub/all.yaml 应 4xx，实际 %d body=%s", exit.name, w.Code, w.Body.String())
		}
		if other := distOtherMarker(w.Body.String(), ""); other != "" {
			t.Fatalf("%s 出口拒绝 sub/all.yaml 却返回敏感 marker %s，body=%s", exit.name, other, w.Body.String())
		}
	}

	// 缺公开文件：group/export 既有 404，share 既有 403（不暴露存在性）。
	const missing = "loon.conf"
	if err := os.Remove(filepath.Join(env.dir, "groups", "g1", missing)); err != nil {
		t.Fatalf("删除公开文件 %s 失败: %v", missing, err)
	}
	for _, exit := range exits {
		w := exit.get(missing)
		if w.Code != exit.missingCode {
			t.Fatalf("%s 出口请求已缺失的公开文件 %s 应 %d，实际 %d body=%s", exit.name, missing, exit.missingCode, w.Code, w.Body.String())
		}
		if other := distOtherMarker(w.Body.String(), ""); other != "" {
			t.Fatalf("%s 出口缺失文件响应却返回敏感 marker %s，body=%s", exit.name, other, w.Body.String())
		}
	}

	// 路径穿越单独覆盖：handler 判界返回 403/400，且不读出目标 marker。
	traversals := []struct {
		name     string
		marker   string
		wantCode int
		get      func() *httptest.ResponseRecorder
	}{
		{
			name:     "group ../secret.yaml",
			marker:   distTraversalMarker,
			wantCode: http.StatusForbidden,
			get: func() *httptest.ResponseRecorder {
				return distGet(t, env.groupRouter, "/group/g1/..%2fsecret.yaml?token="+distSubKey)
			},
		},
		{
			name:     "group ../../secret.yaml",
			marker:   distRootTraversalMarker,
			wantCode: http.StatusForbidden,
			get: func() *httptest.ResponseRecorder {
				return distGet(t, env.groupRouter, "/group/g1/..%2f..%2fsecret.yaml?token="+distSubKey)
			},
		},
		{
			name:     "share ../secret.yaml",
			marker:   distTraversalMarker,
			wantCode: http.StatusForbidden,
			get: func() *httptest.ResponseRecorder {
				return distGet(t, env.shareRouter, "/share/"+share.ID+"/..%2fsecret.yaml?code="+share.ID)
			},
		},
		{
			name:     "export 双重编码 ../secret.yaml",
			marker:   distTraversalMarker,
			wantCode: http.StatusBadRequest,
			get: func() *httptest.ResponseRecorder {
				return distGet(t, env.exportRouter, "/api/export/g1/%252e%252e%252fsecret.yaml")
			},
		},
	}
	for _, tc := range traversals {
		w := tc.get()
		if w.Code != tc.wantCode {
			t.Fatalf("路径穿越样本 %s 应 %d，实际 %d body=%s", tc.name, tc.wantCode, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), tc.marker) {
			t.Fatalf("路径穿越样本 %s 读出了目标 marker %q，body=%s", tc.name, tc.marker, w.Body.String())
		}
	}
}

func TestSingleFileShareScopeMatrix(t *testing.T) {
	env := distNewEnv(t)
	allMarker := distMarkerOf(t, "all.yaml")

	allShare, err := env.store.Create("g1", "", time.Time{}, []string{"all.yaml"})
	if err != nil {
		t.Fatalf("创建单文件分享失败: %v", err)
	}

	// 九文件直链：仅 all.yaml 200，其余八项全部 403。
	for _, art := range distPublicArtifacts {
		w := distGet(t, env.shareRouter, "/share/"+allShare.ID+"/"+art.Name+"?code="+allShare.ID)
		if art.Name == "all.yaml" {
			if w.Code != http.StatusOK {
				t.Fatalf("Files=[all.yaml] 直链 all.yaml 应 200，实际 %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), allMarker) {
				t.Fatalf("Files=[all.yaml] 直链 all.yaml 缺可识别节点 marker %q，body=%s", allMarker, w.Body.String())
			}
			if other := distOtherMarker(w.Body.String(), allMarker); other != "" {
				t.Fatalf("Files=[all.yaml] 直链串读了其它 marker %s，body=%s", other, w.Body.String())
			}
			continue
		}
		if w.Code != http.StatusForbidden {
			t.Fatalf("Files=[all.yaml] 直链 %s 应 403，实际 %d body=%s", art.Name, w.Code, w.Body.String())
		}
		if other := distOtherMarker(w.Body.String(), ""); other != "" {
			t.Fatalf("Files=[all.yaml] 拒绝 %s 却返回 marker %s，body=%s", art.Name, other, w.Body.String())
		}
	}

	// 通用链接不带 target：UA 目标不在范围时回退范围内首选 all.yaml。
	w := distGet(t, env.shareRouter, "/share/"+allShare.ID+"/auto?code="+allShare.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("Files=[all.yaml] /auto 应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), allMarker) {
		t.Fatalf("Files=[all.yaml] /auto 应返回 all.yaml 节点 marker %q，body=%s", allMarker, w.Body.String())
	}
	if other := distOtherMarker(w.Body.String(), allMarker); other != "" {
		t.Fatalf("Files=[all.yaml] /auto 串读了其它 marker %s，body=%s", other, w.Body.String())
	}

	// target=base64：仍只从 all.yaml 生成，解码后含 all 节点 marker、不含其它 marker。
	w = distGet(t, env.shareRouter, "/share/"+allShare.ID+"/auto?code="+allShare.ID+"&target=base64")
	if w.Code != http.StatusOK {
		t.Fatalf("Files=[all.yaml] target=base64 应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(w.Body.String()))
	if err != nil {
		t.Fatalf("target=base64 返回不是合法 Base64: %v body=%q", err, w.Body.String())
	}
	decodedBody := string(decoded)
	if !strings.Contains(decodedBody, allMarker) {
		t.Fatalf("Base64 解码正文缺 all 节点 marker %q，body=%q", allMarker, decodedBody)
	}
	if other := distOtherMarker(decodedBody, allMarker); other != "" {
		t.Fatalf("Base64 解码正文串读了其它 marker %s，body=%q", other, decodedBody)
	}

	// Files 范围是 history.yaml 或 future.conf 时，九文件直链全部 403。
	for _, files := range [][]string{{"history.yaml"}, {"future.conf"}} {
		sh, err := env.store.Create("g1", "", time.Time{}, files)
		if err != nil {
			t.Fatalf("创建范围 %v 的分享失败: %v", files, err)
		}
		for _, art := range distPublicArtifacts {
			w := distGet(t, env.shareRouter, "/share/"+sh.ID+"/"+art.Name+"?code="+sh.ID)
			if w.Code != http.StatusForbidden {
				t.Fatalf("Files=%v 直链 %s 应 403，实际 %d body=%s", files, art.Name, w.Code, w.Body.String())
			}
			if other := distOtherMarker(w.Body.String(), ""); other != "" {
				t.Fatalf("Files=%v 拒绝 %s 却返回 marker %s，body=%s", files, art.Name, other, w.Body.String())
			}
		}
	}

	// shareAllows：公开九项在无范围限制时放行；未知/内部文件必须拒绝。
	unrestricted := &Share{ID: "dist19-unrestricted", GroupName: "g1", Enabled: true}
	for _, art := range distPublicArtifacts {
		if !shareAllows(unrestricted, art.Name) {
			t.Errorf("shareAllows 应放行公开文件 %s", art.Name)
		}
	}
	for _, name := range []string{
		"history.yaml", "nodes-view.json", "config.yaml",
		"future.conf", "base64", "mihomo.yaml.prev",
		"sub/all.yaml", "unknown.yaml", "",
	} {
		if shareAllows(unrestricted, name) {
			t.Errorf("shareAllows 应拒绝未知/内部文件 %q", name)
		}
	}
	if shareAllows(nil, "all.yaml") {
		t.Error("shareAllows 对 nil 分享应拒绝")
	}
}

func TestShareFileOrderAndPreferredFile(t *testing.T) {
	// 顺序与 Note 手写；all-raw 的 Note 按 Lead PF-2 裁决采用磁盘现状（保留“的”）。
	expected := []struct{ File, Note string }{
		{"mihomo.yaml", "规则 + 节点（Clash / Mihomo，推荐）"},
		{"stash.yaml", "Stash 客户端"},
		{"all.yaml", "仅节点，不含规则"},
		{"all-raw.yaml", "全量节点（含被过滤的协议）"},
		{"surge.conf", "Surge 客户端"},
		{"loon.conf", "Loon 客户端"},
		{"qx.conf", "Quantumult X 客户端"},
		{"singbox.json", "sing-box 客户端"},
		{"egern.yaml", "Egern 客户端"},
	}

	if len(shareFileOrder) != len(expected) {
		t.Fatalf("shareFileOrder 条目数应为 %d，实际 %d", len(expected), len(shareFileOrder))
	}
	seen := make(map[string]bool, len(shareFileOrder))
	for i, want := range expected {
		got := shareFileOrder[i]
		if got.File != want.File || got.Note != want.Note {
			t.Errorf("shareFileOrder[%d] 应为 %q / %q，实际 %q / %q", i, want.File, want.Note, got.File, got.Note)
		}
		if strings.TrimSpace(got.Note) == "" {
			t.Errorf("shareFileOrder 的 %s Note 不得为空", got.File)
		}
		if seen[got.File] {
			t.Errorf("shareFileOrder 出现重复文件 %s", got.File)
		}
		seen[got.File] = true
	}

	restoreConfigForTest(t)
	dir := t.TempDir()
	config.Store(&config.Config{OutputDir: dir})
	groupDir := filepath.Join(dir, "groups", "g1")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatalf("建组目录失败: %v", err)
	}
	for _, name := range []string{"stash.yaml", "all.yaml"} {
		if err := os.WriteFile(filepath.Join(groupDir, name), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatalf("写 %s 失败: %v", name, err)
		}
	}

	// 范围 [stash.yaml, all.yaml]：两者都在时按目录顺序首选 stash。
	sh := &Share{ID: "dist19-order", GroupName: "g1", Enabled: true, Files: []string{"stash.yaml", "all.yaml"}}
	if got := sharePreferredFile(sh); got != "stash.yaml" {
		t.Fatalf("stash 与 all 都存在时应首选 stash.yaml，实际 %q", got)
	}
	// 只有 all 存在时首选 all。
	if err := os.Remove(filepath.Join(groupDir, "stash.yaml")); err != nil {
		t.Fatalf("删除 stash.yaml 失败: %v", err)
	}
	if got := sharePreferredFile(sh); got != "all.yaml" {
		t.Fatalf("只有 all 存在时应首选 all.yaml，实际 %q", got)
	}

	// 范围内文件都未生成时，回退到范围内按顺序的首选（stash 在 all 之前）。
	missing := &Share{ID: "dist19-missing", GroupName: "g2", Enabled: true, Files: []string{"all.yaml", "stash.yaml"}}
	if got := sharePreferredFile(missing); got != "stash.yaml" {
		t.Fatalf("范围内文件都未生成时应回退范围内首选 stash.yaml，实际 %q", got)
	}
	single := &Share{ID: "dist19-single", GroupName: "g2", Enabled: true, Files: []string{"surge.conf"}}
	if got := sharePreferredFile(single); got != "surge.conf" {
		t.Fatalf("范围只有未生成的 surge.conf 时应回退 surge.conf，实际 %q", got)
	}

	// 范围与公开白名单交集为空（history.yaml/future.conf）：返回空串。
	for _, files := range [][]string{{"history.yaml"}, {"future.conf"}} {
		empty := &Share{ID: "dist19-empty", GroupName: "g1", Enabled: true, Files: files}
		if got := sharePreferredFile(empty); got != "" {
			t.Fatalf("范围 %v 与公开白名单交集为空时应返回空串，实际 %q", files, got)
		}
	}
}

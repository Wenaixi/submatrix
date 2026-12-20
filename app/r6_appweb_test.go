package app

// R6 appweb 回归（2026-12-19）：同一敏感键多处时按位还原、单引号包裹的
// provider 直链注入、/api/config 与分享接口的 no-store 缓存头。
// 每条都构造能红的输入（中间条目被改写 / 带与不带 query 的引号形态），
// 不是只跑正常路径。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// TestR6RestoreRedactedSecretsByPosition 锁定同一敏感键多处时的按位还原：
// 磁盘 aa/bb/cc + 提交 占位/NEW/占位，末处必须是 cc。
// 修复前 idx 只在占位符分支推进，NEW 不占位，末处错拿 bb。
func TestR6RestoreRedactedSecretsByPosition(t *testing.T) {
	onDisk := "share-password: 'aa'\nshare-password: 'bb'\nshare-password: 'cc'\n"
	submitted := "share-password: '" + redactedPlaceholder + "'\n" +
		"share-password: 'NEW'\n" +
		"share-password: '" + redactedPlaceholder + "'\n"

	got := mustRestore(t, submitted, onDisk)
	want := "share-password: 'aa'\nshare-password: 'NEW'\nshare-password: 'cc'\n"
	if got != want {
		t.Fatalf("同一敏感键多处时必须按位还原（末处应为 cc）:\n got=%q\nwant=%q", got, want)
	}
}

// TestR6RestoreRedactedSecretsRejectsCountMismatch 锁定条目数不一致时的拒绝：
// 无法判断占位符对应哪个磁盘值，宁可保留占位符让 YAML 预检拒绝，也不静默错配。
// 列表键更进一步：占位符带引号是合法 YAML，预检兜不住，必须返回显式错误（NEW-1）。
func TestR6RestoreRedactedSecretsRejectsCountMismatch(t *testing.T) {
	onDisk := "share-password: 'aa'\nshare-password: 'bb'\n"
	submitted := "share-password: '" + redactedPlaceholder + "'\n"

	got, err := restoreRedactedSecrets(submitted, onDisk)
	if err != nil {
		t.Fatalf("标量键数量不一致保持既有语义（保留占位符），不应报错: %v", err)
	}
	if got != submitted {
		t.Fatalf("条目数不一致时不得猜测配对，应原样保留占位符: got=%q", got)
	}
}

// TestR6RewriteOwnProviderTokensSingleQuoted 锁定单引号包裹的直链：
// 收尾引号不得被吞进 URL（有 query 时）或 Path（无 query 时导致不注入）。
func TestR6RewriteOwnProviderTokensSingleQuoted(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{
			name: "有 query",
			in:   "    url: 'https://ex.example/group/mtf/all.yaml?token=OLD'\n",
			want: "    url: 'https://ex.example/group/mtf/all.yaml?token=NEWKEY'\n",
		},
		{
			name: "无 query",
			in:   "    url: 'https://ex.example/group/mtf/all.yaml'\n",
			want: "    url: 'https://ex.example/group/mtf/all.yaml?token=NEWKEY'\n",
		},
	}
	for _, tc := range cases {
		got := rewriteOwnProviderTokens(tc.in, "https://ex.example/group/", "NEWKEY")
		if got != tc.want {
			t.Errorf("%s: 单引号形态改写错误:\n got=%q\nwant=%q", tc.name, got, tc.want)
		}
	}
}

// TestR6NoStoreOnConfigAndShareRoutes 锁定三条含凭据/分享信息的 GET 路由
// 必须 no-store，并用 /api/status 反证没有一刀切扩散到整个 /api 组。
func TestR6NoStoreOnConfigAndShareRoutes(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key-r6", SubscriptionKey: "sub-r6-1234567890abcd"}
	useTestStore(t, newMemStore(t))

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("api-key: admin-key-r6\nlisten-port: \":8199\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := &App{configPath: cfgPath}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app.registerAPIRoutes(r)

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-API-Key", "admin-key-r6")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	for _, path := range []string{"/api/config", "/api/shares", "/api/shares/stats?code=none"} {
		if got := get(path).Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("GET %s 应带 Cache-Control: no-store，实际=%q", path, got)
		}
	}
	// 反证：no-store 不应一刀切扩散到整个 /api 组。
	if got := get("/api/status").Header().Get("Cache-Control"); got == "no-store" {
		t.Errorf("no-store 不应扩散到 /api/status，实际=%q", got)
	}
}

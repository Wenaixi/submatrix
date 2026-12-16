package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// appweb-9 / r8appweb-3,4：/group/* 与 auth 响应须带 Cache-Control: no-store；
// export 全部导出文件统一 no-store（all.yaml 含节点凭据），不再分档。
func TestAppWeb9NoStoreHeaders(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{
		APIKey:          "admin-key",
		SubscriptionKey: "sub-key",
		ListenPort:      ":8199",
	}
	tmpDir := t.TempDir()
	groupDir := filepath.Join(tmpDir, "groups", "g1")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"all.yaml", "mihomo.yaml"} {
		if err := os.WriteFile(filepath.Join(groupDir, name), []byte("proxies: []\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gin.SetMode(gin.TestMode)

	// /group/*：订阅端点（带正确凭据与无凭据两种）都须 no-store。
	{
		r := gin.New()
		RegisterGroupRoutes(r, tmpDir, UnifiedAuthMiddleware())
		for _, tc := range []struct{ name, url string }{
			{"订阅正确凭据", "/group/g1/all.yaml?token=sub-key"},
			{"订阅无凭据拒绝", "/group/g1/all.yaml"},
			{"订阅mihomo直链", "/group/g1/mihomo.yaml?token=sub-key"},
		} {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s: /group 响应 Cache-Control=%q, want no-store", tc.name, cc)
			}
		}
	}

	// auth 组：login/status/setup 响应须 no-store（含未登录拒绝）。
	{
		app, _ := middlewareTestApp(t)
		r := gin.New()
		app.registerAuthRoutes(r, tmpDir)
		for _, tc := range []struct{ name, method, url string }{
			{"auth-status", http.MethodGet, "/api/auth/status"},
			{"auth-login未带凭据体", http.MethodPost, "/api/auth/login"},
			{"auth-setup无会话拒绝", http.MethodPost, "/api/auth/setup"},
		} {
			req := httptest.NewRequest(tc.method, tc.url, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s: auth 响应 Cache-Control=%q, want no-store", tc.name, cc)
			}
		}
	}

	// export：全部文件统一 no-store（r8appweb-4：all.yaml 含节点凭据）。
	{
		app := &App{}
		r := exportRouter(app, tmpDir)
		req := httptest.NewRequest(http.MethodGet, "/api/export/g1/mihomo.yaml", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("export mihomo 应 200, 实际 %d", w.Code)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("export mihomo.yaml Cache-Control=%q, want no-store", cc)
		}
		req = httptest.NewRequest(http.MethodGet, "/api/export/g1/all.yaml", nil)
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("export all 应 200, 实际 %d", w.Code)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("export all.yaml 必须带 no-store（含节点凭据，r8appweb-4）, 实际 %q", cc)
		}
	}
}

// appweb-6：用错端点的凭据与普通无效凭据回文案必须一致（状态码同为 401），
// 不能靠文案区分凭据类型（oracle）。
func TestAppWeb6CredentialOracleUnified(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{
		APIKey:          "admin-key",
		SubscriptionKey: "sub-key",
		ListenPort:      ":8199",
	}
	gin.SetMode(gin.TestMode)

	// 订阅端：错误钥 / 无钥 / 管理钥三种回文案须一致，且不点名凭据类型。
	{
		r := gin.New()
		r.Use(UnifiedAuthMiddleware())
		r.GET("/group/x/all.yaml", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
		bodies := map[string]string{}
		for name, tok := range map[string]string{"无钥": "", "错误钥": "wrong", "管理钥": "admin-key"} {
			url := "/group/x/all.yaml"
			if tok != "" {
				url += "?token=" + tok
			}
			req := httptest.NewRequest(http.MethodGet, url, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("订阅端 %s 应 401, 实际 %d", name, w.Code)
			}
			bodies[name] = w.Body.String()
		}
		if bodies["错误钥"] != bodies["管理钥"] {
			t.Errorf("订阅端错误钥与管理钥文案不一致（oracle）:\n错误钥=%s\n管理钥=%s", bodies["错误钥"], bodies["管理钥"])
		}
		if bodies["无钥"] != bodies["错误钥"] {
			t.Errorf("订阅端无钥与错误钥文案不一致:\n无钥=%s\n错误钥=%s", bodies["无钥"], bodies["错误钥"])
		}
		for name, b := range bodies {
			if strings.Contains(b, "api-key（管理凭据）") || strings.Contains(b, "subscription-key") {
				t.Errorf("订阅端 %s 文案点名了凭据类型: %s", name, b)
			}
		}
	}

	// 管理端：订阅钥 / 错误钥两种回文案须一致，且不点名订阅凭据。
	{
		app, _ := middlewareTestApp(t)
		r := gin.New()
		r.Use(app.authMiddleware())
		r.GET("/api/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
		bodies := map[string]string{}
		for name, key := range map[string]string{"订阅钥": "sub-key", "错误钥": "wrong", "无钥": ""} {
			req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
			if key != "" {
				req.Header.Set(APIAuthHeader, key)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("管理端 %s 应 401, 实际 %d", name, w.Code)
			}
			bodies[name] = w.Body.String()
		}
		if bodies["订阅钥"] != bodies["错误钥"] || bodies["错误钥"] != bodies["无钥"] {
			t.Errorf("管理端三类失败文案不一致（oracle）: 订阅钥=%s 错误钥=%s 无钥=%s",
				bodies["订阅钥"], bodies["错误钥"], bodies["无钥"])
		}
		for name, b := range bodies {
			if strings.Contains(b, "订阅凭据不能用于管理接口") {
				t.Errorf("管理端 %s 文案点名了订阅凭据: %s", name, b)
			}
		}
		// 正确放行不能被统一文案误伤。
		req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
		req.Header.Set(APIAuthHeader, "admin-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("管理端正确 api-key 应放行 200, 实际 %d", w.Code)
		}
	}
}

// appweb-14：config.yaml 备份与 shares.json 写入权限须为 0600。
// Windows 权限语义不同，跳过断言（CI Linux 上执行）。
func TestAppWeb14BackupPerm0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 平台文件权限语义与 POSIX 不同，跳过 0600 断言（CI Linux 上执行）")
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("api-key: 'k'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bak, err := backupConfigFile(cfg)
	if err != nil || bak == "" {
		t.Fatalf("backupConfigFile bak=%q err=%v", bak, err)
	}
	assertPerm0600(t, bak)
}

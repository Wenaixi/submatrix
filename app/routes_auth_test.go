package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestAuthRoutesRegistered(t *testing.T) {
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app.ensureAuth(); err != nil {
		t.Fatalf("ensureAuth 失败: %v", err)
	}
	router := app.buildRouterForTest(dir)

	cases := []struct{ method, path string }{
		{http.MethodPost, "/api/auth/login"},
		{http.MethodPost, "/api/auth/logout"},
		{http.MethodGet, "/api/auth/status"},
		{http.MethodPost, "/api/auth/setup"},
		{http.MethodGet, "/api/export/links"},
		{http.MethodGet, "/api/export/free-a/all.yaml"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		// 未注册的路由在 gin 里会 404；只要不是 404 就说明路由存在。
		// 这里只验证「存在」，不验证鉴权结果（那是 T11 的事）。
		if w.Code == http.StatusNotFound {
			t.Errorf("路由未注册: %s %s", tc.method, tc.path)
		}
	}
}

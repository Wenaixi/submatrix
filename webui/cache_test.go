package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GLUE-11 回归：入口与 html 必须 no-cache（防旧前端被启发式缓存），
// 哈希 chunks 必须长缓存 immutable。
func TestStaticCacheHeader(t *testing.T) {
	cases := map[string]string{
		"/static/dist/app.js":                       "no-cache, must-revalidate",
		"/static/dist/login.js":                     "no-cache, must-revalidate",
		"/static/dist/setup.js":                     "no-cache, must-revalidate",
		"/static/dist/share.js":                     "no-cache, must-revalidate",
		"/static/dist/index.html":                   "no-cache, must-revalidate",
		"/static/dist/auth/login.html":              "no-cache, must-revalidate",
		"/static/dist/chunks/AuthShell.BUgEDeCg.js": "public, max-age=31536000, immutable",
		"/static/dist/chunks/auth.BInNKEwg.js":      "public, max-age=31536000, immutable",
		// 固定名 CSS 与入口 JS 同理：不哈希、可被原地覆盖，必须每次回源确认。
		"/static/dist/app.css":  "no-cache, must-revalidate",
		"/static/dist/auth.css": "no-cache, must-revalidate",
		"/api/status":           "",
	}
	for p, want := range cases {
		if got := StaticCacheHeader(p); got != want {
			t.Errorf("%s: 期望 %q，实际 %q", p, want, got)
		}
	}
}

func TestCacheControlMiddlewareSetsHeader(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := CacheControlMiddleware(next)
	for _, tc := range []struct{ path, want string }{
		{"/static/dist/app.js", "no-cache, must-revalidate"},
		{"/static/dist/chunks/x.AbC123.js", "public, max-age=31536000, immutable"},
		{"/static/dist/app.css", "no-cache, must-revalidate"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		got := rec.Header().Get("Cache-Control")
		if got != tc.want {
			t.Errorf("%s: 中间件期望 Cache-Control %q，实际 %q", tc.path, tc.want, got)
		}
		if !strings.HasPrefix(tc.path, "/static/") && got != "" {
			t.Errorf("非静态路径不应设置缓存头: %s", tc.path)
		}
	}
}

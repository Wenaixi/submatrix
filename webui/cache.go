package webui

import (
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
)

// StaticCacheHeader 按文件名分档返回 Cache-Control 值（GLUE-11）。
//
// 入口文件 app.js/login.js/setup.js/share.js、所有 html 与固定名 css
// （app.css/auth.css）都未哈希，下发 no-cache 让浏览器每次回源确认，
// 避免旧前端/旧样式被启发式缓存继续使用；带哈希的 chunks（路径含
// /chunks/）内容寻址，下发长缓存 immutable，优先级高于按扩展名的策略。
// 其余静态资源（png 等）沿用默认（空串，不覆盖）。
func StaticCacheHeader(requestPath string) string {
	name := path.Base(requestPath)
	lower := strings.ToLower(name)
	switch lower {
	case "app.js", "login.js", "setup.js", "share.js":
		return "no-cache, must-revalidate"
	}
	if strings.HasSuffix(lower, ".html") {
		return "no-cache, must-revalidate"
	}
	// 哈希 chunks 先判：将来出现带哈希的 css chunk 时也不该被下面的
	// 「css 一律 no-cache」误伤。
	if strings.Contains(requestPath, "/chunks/") {
		return "public, max-age=31536000, immutable"
	}
	if strings.HasSuffix(lower, ".css") {
		return "no-cache, must-revalidate"
	}
	return ""
}

// CacheControlMiddleware 是挂在静态文件服务前的轻量中间件（GLUE-11）。
// 只给 StaticPrefix 下的请求补 Cache-Control，其余请求原样透传；
// 不设置时（空串）不覆盖任何既有响应头。
func CacheControlMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := StaticCacheHeader(r.URL.Path); v != "" {
			w.Header().Set("Cache-Control", v)
		}
		next.ServeHTTP(w, r)
	})
}

// CacheControlGinMiddleware 是 gin 版入口（GLUE-11 生产接线）：
// 按 c.Request.URL.Path 补 Cache-Control 后放行。gin 的 StaticFS 只收
// FileSystem，Handler 型中间件无法套在上面，只能以 Use 挂组。
func CacheControlGinMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if v := StaticCacheHeader(c.Request.URL.Path); v != "" {
			c.Header("Cache-Control", v)
		}
		c.Next()
	}
}

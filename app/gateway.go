package app

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/substore"
	"github.com/gin-gonic/gin"
)

// UnifiedAuthMiddleware 提供全站统一鉴权中间件
// 优先级支持：
// 1. URL Query 参数: ?token=xxx 或 ?api_key=xxx
// 2. HTTP Header: X-API-Key: xxx
// 3. HTTP Header: Authorization: Bearer xxx
//
// 【安全修复 2026-11-10】该函数改为运行时每次请求动态读取 config.GlobalConfig.APIKey，
// 杜绝「中间件闭包捕获初始 key、配置热重载后旧 key 永久有效」的凭据轮换失效问题（CRITICAL）。
func UnifiedAuthMiddleware(expectedKey string) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 动态取当前有效 key：优先入参 expectedKey（兼容既有调用），否则实时读全局配置
		currentKey := expectedKey
		if config.GlobalConfig != nil && config.GlobalConfig.APIKey != "" {
			currentKey = config.GlobalConfig.APIKey
		}
		if currentKey == "" {
			c.Next()
			return
		}

		token := c.Query("token")
		if token == "" {
			token = c.Query("api_key")
		}
		if token == "" {
			token = c.GetHeader("X-API-Key")
		}
		if token == "" {
			authHeader := c.GetHeader("Authorization")
			if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
				token = strings.TrimSpace(authHeader[7:])
			}
		}

		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(currentKey)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "API密钥无效或未提供，请通过 ?token=xxx、X-API-Key 或 Bearer Token 进行鉴权",
			})
			return
		}

		c.Next()
	}
}

// subStoreCookieName 是面板专用的鉴权 Cookie 名。
// 与主 API 的 ?token 鉴权隔离，只在本服务内生效。
const subStoreCookieName = "scp_panel"

// subStoreCookieValue 由 API key 派生，不直接下发明文凭据。
// 配置文件里换 key 后旧 Cookie 自动失效，避免静态 Cookie 成为长期后门。
func subStoreCookieValue(apiKey string) string {
	sum := sha256.Sum256([]byte("sub-store-panel|" + apiKey))
	return hex.EncodeToString(sum[:16])
}

// issueSubStorePanelCookie 校验 URL 上的 token，通过则种下面板专用 Cookie。
// 返回 true 表示已放行（可能顺带种了 Cookie）。
// APIKey 未设置时直接放行，与主程序「无 key 即不鉴权」的行为保持一致。
func issueSubStorePanelCookie(c *gin.Context) bool {
	if config.GlobalConfig == nil || config.GlobalConfig.APIKey == "" {
		return true
	}
	currentKey := config.GlobalConfig.APIKey
	token := c.Query("token")
	if token == "" {
		token = c.Query("api_key")
	}
	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(currentKey)) != 1 {
		return false
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(subStoreCookieName, subStoreCookieValue(currentKey), 12*60*60, "/sub-store", "", false, true)
	return true
}

// SubStoreAuthMiddleware 仅供 /sub-store 反向代理使用。
//
// Sub-Store 面板自身发出的 XHR 是裸请求，不带任何鉴权头，
// 若沿用主 API 的 UnifiedAuthMiddleware，面板每个接口都会被拦成 401。
// 这里的做法是：首次通过带 ?token= 的链接进入时种下一个
// Path=/sub-store 的 HttpOnly Cookie，此后面板的请求靠 Cookie 过闸。
func SubStoreAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if config.GlobalConfig == nil || config.GlobalConfig.APIKey == "" {
			c.Next()
			return
		}
		// 已持有有效 Cookie：直接放行
		if got, err := c.Cookie(subStoreCookieName); err == nil && got != "" {
			if subtle.ConstantTimeCompare([]byte(got), []byte(subStoreCookieValue(config.GlobalConfig.APIKey))) == 1 {
				c.Next()
				return
			}
		}
		// 首次进入：URL 带正确 token 则种 Cookie 并放行
		if issueSubStorePanelCookie(c) {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"code":    401,
			"message": "Sub-Store 面板需要鉴权，请通过带 ?token=xxx 的链接进入",
		})
	}
}

// RegisterSubStorePanelRoutes 把 Sub-Store 面板挂到主程序根路径上。
//
// 为什么不能挂在 /sub-store/ 子路径下：面板用的是 Vue Router 的 web history
// 且不设 base（history 无参数、routes 从 "/" 开始），内部跳转全是 push("/subs")
// 这类根绝对路径，index.html 也写死 src="/index.js"，chunk 里写死 "/images/*.png"。
// 挂在子路径下时地址栏变成 /sub-store/subs，路由匹配不到任何页面，直接 404。
//
// 这里用 gin 的 NoRoute 兜底：只在所有已注册路由都未匹配时触发，
// 因此 /admin、/api、/group、/more 等主程序路径天然优先、不受影响。
func RegisterSubStorePanelRoutes(router *gin.Engine) {
	registerPanelNoRoute(router, substore.FrontendDir)
}

// registerPanelNoRoute 是 RegisterSubStorePanelRoutes 的实现，
// 目录来源由参数注入，便于测试用临时目录覆盖全部分支。
func registerPanelNoRoute(router *gin.Engine, dirFn func() string) {
	router.NoRoute(func(c *gin.Context) {
		dir := dirFn()
		if dir == "" {
			c.String(http.StatusNotFound, "404 page not found")
			return
		}

		// 从面板链接首次进入时种下 Cookie，后续接口请求才能过 /sub-store 的鉴权
		_ = issueSubStorePanelCookie(c)

		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.String(http.StatusNotFound, "404 page not found")
			return
		}

		// path.Clean 会把 "//"、"./../" 之类的构造归一化，再剥掉前导斜杠，
		// 这样无法用 ../ 逃逸出前端目录
		rel := strings.TrimPrefix(path.Clean("/"+c.Request.URL.Path), "/")

		// 面板的 service worker 作用域写死为 "/"，会接管整个 origin（含 /admin、/api），
		// 把主控台的请求也纳入它自己的缓存策略，因此必须阻止注册。
		//
		// 但不能返回 404：浏览器会因 MIME 类型不符报错并中断后续脚本加载，
		// 面板 #app 会一直空白。给一个内容为空的合法 JS，注册静默失败、页面照常渲染。
		base := path.Base(rel)
		if base == "registerSW.js" || base == "sw.js" || strings.HasPrefix(base, "workbox-") {
			c.Header("Content-Security-Policy",
				"default-src 'self'; script-src 'self' 'unsafe-eval'; frame-ancestors 'none'")
			c.Header("Content-Type", "application/javascript; charset=utf-8")
			c.Header("Cache-Control", "no-store")
			c.String(http.StatusOK, "// service worker disabled: scope would take over the whole origin\n")
			return
		}

		full := filepath.Join(dir, filepath.FromSlash(rel))
		if rel == "" {
			full = filepath.Join(dir, "index.html")
		}

		// 二次校验：Join 之后仍必须落在前端目录内
		absFull, err := filepath.Abs(full)
		if err != nil || !strings.HasPrefix(absFull, dir) {
			c.String(http.StatusNotFound, "404 page not found")
			return
		}

		st, err := os.Stat(absFull)
		if err == nil && !st.IsDir() {
			servePanelFile(c, absFull)
			return
		}
		// 目录或不存在：带扩展名说明是具体资源，直接 404；
		// 不带扩展名的视为面板前端路由（/subs、/settings/api 等），交 index.html 接管
		if ext := path.Ext(rel); ext != "" {
			c.String(http.StatusNotFound, "404 page not found")
			return
		}
		servePanelFile(c, filepath.Join(dir, "index.html"))
	})
}

// servePanelFile 输出面板静态文件，并修正 gin 默认的嗅探类型。
//
// CSP 必须单独放宽：主程序全站中间件下发的是 `script-src 'self'`，
// 而面板的 Vue 运行时用 `new Function` 编译模板，会被严格 CSP 静默阻止，
// 表现为 #app 一直空白且控制台只报 EvalError。面板实际还用到
// `data:` 图片与 `blob:`（createObjectURL），一并放行；
// 主控台（/admin、/api）仍走全站严格 CSP，不受影响。
func servePanelFile(c *gin.Context, full string) {
	c.Header("Content-Security-Policy",
		"default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; "+
			"worker-src 'self'; frame-ancestors 'none'")

	switch filepath.Ext(full) {
	case ".js":
		c.Header("Content-Type", "application/javascript; charset=utf-8")
	case ".css":
		c.Header("Content-Type", "text/css; charset=utf-8")
	case ".json", ".webmanifest":
		c.Header("Content-Type", "application/json; charset=utf-8")
	}
	// 面板前端会随 Sub-Store 升级而变，静态资源用 no-cache 让改动立刻可见
	c.Header("Cache-Control", "no-cache")
	c.File(full)
}

// stripSubStorePrefix 把面板接口路径剥掉 /sub-store 前缀。
//
// 这是反代能否命中 Sub-Store 后端的关键：后端按 backendPath
// （/<随机串>/api/...）匹配，原样转发 /sub-store/<随机串>/api/...
// 会被当成 SPA 路由返回 index.html，面板能打开但所有接口拿不到数据。
func stripSubStorePrefix(p string) string {
	p = strings.TrimPrefix(p, "/sub-store")
	if p == "" {
		return "/"
	}
	return p
}

// RegisterSubStoreProxy 将 /sub-store/* 内部反向代理至 Sub-Store 实际监听端口。
//
// 目标地址在每次请求时现算，不能用启动时的快照：
// Sub-Store 端口可以靠配置热重载改变，若把启动时的值固化进 ReverseProxy，
// 热重载后转发仍指向旧端口（端口为空时甚至会拼出 http://127.0.0.1: 而拨到 80）。
func RegisterSubStoreProxy(router *gin.Engine, authMiddleware gin.HandlerFunc) error {
	handler := func(c *gin.Context) {
		raw := strings.TrimSpace(config.GlobalConfig.SubStorePort)
		if raw == "" {
			// 未启用 Sub-Store：给出明确提示，而不是转发到拼错的 http://127.0.0.1:
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error": "Sub-Store 未启用，请在配置中设置 sub-store-port（例如 :8299）后重启",
			})
			return
		}
		target, err := url.Parse("http://127.0.0.1:" + config.ListenPortNumber(raw))
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Sub-Store 端口配置非法: " + err.Error()})
			return
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		origDirector := proxy.Director
		proxy.Director = func(r *http.Request) {
			origDirector(r)
			r.URL.Path = stripSubStorePrefix(r.URL.Path)
			if r.URL.RawPath != "" {
				r.URL.RawPath = stripSubStorePrefix(r.URL.RawPath)
			}
		}
		proxy.ServeHTTP(c.Writer, c.Request)
	}

	subStoreGroup := router.Group("/sub-store")
	if authMiddleware != nil {
		subStoreGroup.Use(authMiddleware)
	}
	subStoreGroup.Any("/*path", handler)
	return nil
}

// RegisterGroupRoutes 注册按组分发的订阅端点 /group/:name/*
func RegisterGroupRoutes(router *gin.Engine, outputPath string, authMiddleware gin.HandlerFunc) {
	groupRoute := router.Group("/group")
	if authMiddleware != nil {
		groupRoute.Use(authMiddleware)
	}

	groupRoute.GET("/:name/*filepath", func(c *gin.Context) {
		groupName := c.Param("name")
		// 组名参与文件路径（output/groups/<name>/），必须限制字符集防路径穿越
		if !groupNamePattern.MatchString(groupName) {
			c.String(http.StatusBadRequest, "组名非法")
			return
		}
		relPath := strings.TrimPrefix(c.Param("filepath"), "/")
		if relPath == "" {
			relPath = "all.yaml"
		}
		// 防路径穿越：gin 的 *filepath 参数已做过 URL 解码，%2e%2e%2f 会变成 ../，
		// filepath.Join 会把它折叠到上级目录，从而读到 output 之外的文件。
		//
		// 判据用 filepath.Rel 而不是「前缀比较 + os.PathSeparator 字面量」：
		// 后者依赖分隔符写法，未来若混入正反斜杠或平台差异就可能漏判；
		// Rel 直接回答「目标相对组目录往哪走」，返回值以 .. 开头或为绝对路径即拒绝。
		groupDir := filepath.Join(outputPath, "groups", groupName)
		rel, relErr := filepath.Rel(groupDir, filepath.Join(groupDir, relPath))
		if relErr != nil || rel == "." || filepath.IsAbs(rel) ||
			rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			c.String(http.StatusBadRequest, "文件路径非法")
			return
		}

		targetFile := filepath.Join(groupDir, relPath)
		if _, err := os.Stat(targetFile); os.IsNotExist(err) {
			c.String(http.StatusNotFound, "组订阅文件不存在")
			return
		}

		// 智能自适应网关：若请求的是 mihomo.yaml 完整规则配置，动态将模板中的直链 BaseURL 与 Token 替换为官方公网域名或客户端真实访问源
		if relPath == "mihomo.yaml" {
			data, err := os.ReadFile(targetFile)
			if err == nil {
				baseURL := GetCanonicalBaseURL(c)
				token := c.Query("token")
				if token == "" {
					token = c.Query("api_key")
				}

				content := string(data)
				// 动态替换 Provider 直链的基准网络地址与鉴权 Token。
				// 本机兜底端口必须按实际 listen-port 拼，硬编码 8199 在改端口后会整体失配。
				localBase := "http://127.0.0.1:" + config.ListenPortNumber(config.GlobalConfig.ListenPort)
				content = strings.ReplaceAll(content, localBase, baseURL)
				content = strings.ReplaceAll(content, strings.Replace(localBase, "http://", "https://", 1), baseURL)
				if token != "" && token != defaultAPIKeyLiteral {
					content = strings.ReplaceAll(content, "token="+defaultAPIKeyLiteral, "token="+token)
				}

				c.Header("Content-Type", "text/plain; charset=utf-8")
				c.String(http.StatusOK, content)
				return
			}
		}

		c.File(targetFile)
	})
}

// GetCanonicalBaseURL 计算当前请求的权威基准 URL（优先 public-url，次之 X-Forwarded 反代头，兜底 Host）
func GetCanonicalBaseURL(c *gin.Context) string {
	if config.GlobalConfig != nil && strings.TrimSpace(config.GlobalConfig.PublicURL) != "" {
		return strings.TrimRight(strings.TrimSpace(config.GlobalConfig.PublicURL), "/")
	}
	proto := "http"
	if c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https" {
		proto = "https"
	}
	host := c.GetHeader("X-Forwarded-Host")
	if host == "" {
		host = c.Request.Host
	}
	if host == "" {
		host = "127.0.0.1:" + config.ListenPortNumber(config.GlobalConfig.ListenPort)
	}
	return proto + "://" + host
}

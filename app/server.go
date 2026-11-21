// Package app: server.go，内核库
package app

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/substore"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/Wenaixi/submatrix/webui"
	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
)

const (
	DefaultPort     = ":8199"
	LogTimeFormat   = "2006-01-02 15:04:05"
	MaxLogLines     = 100
	ShareDirName    = "more"
	TemplatePattern = "templates/*.html"
	StaticPrefix    = "/static"
	AdminPath       = "/admin"
	SubPath         = "/sub"
	SharePath       = "/share"
	PublicPath      = "/more"
	AnalysisPath    = "/analysis"
	SubInfoPath     = substore.SubInfoPath
	APIAuthHeader   = "X-API-Key"
	HeaderFromCheck = "X-From-Subs-Check-pro"
	QueryFromCheck  = "from_subs_check_pro"

	// defaultAPIKeyLiteral 是模板内置 Provider 直链中的 token 占位值。
	// gateway 判断当前访问 token 是否等于它：等于则不做替换（本就是默认 key）。
	// 若运行配置的 api-key 仍是这个字面值，替换逻辑自然跳过。
	defaultAPIKeyLiteral = "wenxi-admin"
)

// publicStaticFileList 公共规则文件入口，无需鉴权
var publicStaticFileList = []struct {
	Route string // HTTP 路由路径
	File  string // 对应文件名
}{
	{"/Shadowrocket-Rules-CDN.conf", "Shadowrocket-Rules-CDN.conf"},
	{"/ACL4SSR_Online_Full.yaml", "ACL4SSR_Online_Full.yaml"},
	{"/Mihomo-Rules-CDN.yaml", "Mihomo-Rules-CDN.yaml"},
	{"/Mihomo-Rules-Lite-CDN.yaml", "Mihomo-Rules-Lite-CDN.yaml"},
	{"/bdg.yaml", "bdg.yaml"},
}

var (
	initAPIKey string
	geneAPIKey string

	subStoreSyncing  atomic.Bool // 标记 SubStore 是否正在后台同步
	subStoreUpdating atomic.Bool // 标记 SubStore 是否正在后台更新

	subStoreUpdateMsg string
	subStoreUpdateMu  sync.RWMutex
)

func init() {
	// 全局注册扩展名的 MIME 类型并强制指定 utf-8 编码，解决浏览器直接打开时的乱码问题
	// 使用 text/plain 可以让浏览器直接展示 yaml 而不是触发下载
	mime.AddExtensionType(".yaml", "text/plain; charset=utf-8")
	mime.AddExtensionType(".yml", "text/plain; charset=utf-8")
	mime.AddExtensionType(".txt", "text/plain; charset=utf-8")
	mime.AddExtensionType(".md", "text/plain; charset=utf-8")
	mime.AddExtensionType(".js", "application/javascript; charset=utf-8")
	mime.AddExtensionType(".json", "application/json; charset=utf-8")
}

// initHTTPServer 初始化并启动HTTP服务器
func (app *App) initHTTPServer() error {
	gin.SetMode(gin.ReleaseMode)

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(app.silentLoggerMiddleware())
	// 【安全修复 2026-11-10】全站安全响应头：CSP + X-Frame-Options + nosniff + Referrer-Policy。
	// 缓解存储型 XSS 落地执行、点击劫持（管理页/login 被 iframe 覆盖）等风险。
	router.Use(func(c *gin.Context) {
		c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		c.Header("X-Frame-Options", "DENY")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "no-referrer")
		c.Next()
	})

	// 始终加载模板（share 页面不依赖 EnableWebUI）
	router.SetHTMLTemplate(template.Must(template.New("").ParseFS(webui.TemplatesFS, TemplatePattern)))

	// 始终注册静态资源，share/files/analysis 页面依赖它们
	staticSub, _ := fs.Sub(webui.StaticFS, "static")
	router.StaticFS(StaticPrefix, http.FS(staticSub))

	saver, err := method.NewLocalSaver()
	if err != nil {
		return fmt.Errorf("获取http监听目录失败: %w", err)
	}

	app.ensureAPIKey()
	app.registerStaticRoutes(router, saver.OutputPath)
	// 注册订阅流量信息路由
	app.registerSubscriptionInfoRoute(router)

	if err := app.registerShareRoutes(router, saver.OutputPath); err != nil {
		slog.Error("注册分享路由失败", "error", err)
	}

	// 注册按组分发分享路由（/share/:code，独立于旧 /sub 加密分享）
	app.registerGroupShareRoutes(router)

	// 注册WebUI 路由
	if !config.GlobalConfig.EnableWebUI {
		if config.GlobalConfig.APIKey == "" {
			// WebUI 禁用 + APIKey 未设置
			slog.Info("Web控制面板已禁用, 且未设置 api-key")
			router.GET(AdminPath, func(c *gin.Context) {
				c.String(http.StatusForbidden,
					"Web 控制面板已禁用，请在配置中启用 EnableWebUI，并设置 api-key")
			})
		} else {
			// WebUI 禁用 + APIKey 已设置
			slog.Info("Web控制面板已禁用, 仍可通过 api-key 访问订阅文件",
				"api-key", config.GlobalConfig.APIKey)
			router.GET(AdminPath, func(c *gin.Context) {
				c.String(http.StatusForbidden,
					"Web 控制面板已禁用，请在配置中启用 EnableWebUI")
			})
		}
	} else {
		// WebUI 启用
		app.registerWebUIRoutes(router)
	}

	// 注册 API 和 主题、版本号、分析报告等路由
	app.registerPublicRoutes(router)
	app.registerAPIRoutes(router)

	router.GET("/", func(c *gin.Context) {
		c.Redirect(http.StatusFound, AdminPath)
	})

	// 注册按组分发订阅端点
	RegisterGroupRoutes(router, saver.OutputPath, UnifiedAuthMiddleware(config.GlobalConfig.APIKey))

	// 注册内部 Sub-Store 单端口反向代理（面板接口走这里，8299 不对外暴露）。
	// 目标端口在 handler 内每次请求现算，不传启动时的快照，
	// 这样配置热重载改端口后立刻生效（详见 RegisterSubStoreProxy 的注释）。
	// 鉴权用面板专用中间件：面板 XHR 不带任何鉴权头，靠首次 ?token= 种下的 Cookie 过闸。
	_ = RegisterSubStoreProxy(router, SubStoreAuthMiddleware())

	// 面板页面与静态资源挂在根路径，用 NoRoute 兜底（主程序路由优先）。
	RegisterSubStorePanelRoutes(router)

	listenAddr := normalizeListenAddr(config.GlobalConfig.ListenPort)
	srv := &http.Server{
		Addr:    listenAddr,
		Handler: router,
	}
	app.httpServer = srv

	app.router = router

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("HTTP服务器启动失败", "error", err)
		}
	}()

	webUIURL := "http://localhost:" + strings.TrimPrefix(listenAddr, ":") + AdminPath

	if config.GlobalConfig.EnableWebUI {
		slog.Info("启用Web管理界面", "path", webUIURL, "api-key", maskSecret(config.GlobalConfig.APIKey))
		slog.Info("远程Web管理就绪", "info", "公网域名访问建议使用Cloudflare隧道映射")
	} else {
		slog.Info("HTTP 服务器启动", "port", strings.TrimPrefix(listenAddr, ":"))
	}
	return nil
}

// ensureAPIKey 如未设置，生成一个随机值
func (app *App) ensureAPIKey() {
	initAPIKey = config.GlobalConfig.APIKey
	if config.GlobalConfig.APIKey == "" {
		if apiKey := os.Getenv("API_KEY"); apiKey != "" {
			config.GlobalConfig.APIKey = apiKey
		} else {
			config.GlobalConfig.APIKey = utils.GenerateRandomString(10)
			geneAPIKey = config.GlobalConfig.APIKey
			os.Setenv("GUI_KEY_IS_RANDOM", "1") // 告知 GUI 主页显示提示
			slog.Warn("未设置api-key，已随机生成", "api-key", config.GlobalConfig.APIKey)
		}
	}
}

// silentLoggerMiddleware 通过软件自身发出的部分请求，不显示日志
func (app *App) silentLoggerMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.URL.Query().Get(QueryFromCheck) == "true" ||
			strings.EqualFold(c.GetHeader(HeaderFromCheck), "true") {
			c.Next()
		} else {
			gin.Logger()(c)
		}
	}
}

// registerStaticRoutes 注册静态路由
//
// - 公共文件：无需鉴权，直接暴露
//
// - 组产物：按组经 /group/<name>/* 网关分发（见 gateway.go RegisterGroupRoutes）
func (app *App) registerStaticRoutes(router *gin.Engine, outputPath string) {
	rulesDir := outputPath

	// 公共静态文件映射（无需鉴权），从包级变量读取
	for _, f := range publicStaticFileList {
		router.StaticFile(f.Route, filepath.Join(rulesDir, f.File))
		router.StaticFile(SubPath+f.Route, filepath.Join(rulesDir, f.File))
	}
}

// registerShareRoutes 注册分享路由
func (app *App) registerShareRoutes(router *gin.Engine, outputPath string) error {
	publicShareDir := outputPath
	encryptedShareDir := filepath.Join(outputPath, "sub") // 加密分享

	// 1. 加密分享路由 (/sub/...)
	// 匹配 /sub/分享码/文件名
	router.GET(SubPath+"/:code/*filepath", app.handleEncryptedShare(encryptedShareDir))
	// 匹配 /sub 和 /sub/（处理未输入分享码的情况）
	router.GET(SubPath, app.handleEncryptedShare(encryptedShareDir))
	router.GET(SubPath+"/", app.handleEncryptedShare(encryptedShareDir))
	router.GET(SharePath, app.handleEncryptedShare(encryptedShareDir))
	router.GET(SharePath+"/", app.handleEncryptedShare(encryptedShareDir))

	// 2. 公开分享路由 (/more/...)
	moreDirPath := filepath.Join(publicShareDir, ShareDirName)
	if _, err := os.Stat(moreDirPath); os.IsNotExist(err) {
		if err := os.MkdirAll(moreDirPath, 0o755); err != nil {
			return err
		}
	}
	router.GET(PublicPath+"/*filepath", app.handleFileShare(moreDirPath, false))


	return nil
}

func corsWails(c *gin.Context) {
	origin := c.GetHeader("Origin")
	// 允许 Wails WebView (wails.localhost) 和本机直接访问
	if strings.Contains(origin, "wails.localhost") || origin == "" {
		c.Header("Access-Control-Allow-Origin", origin)
	}
	c.Header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	c.Header("Access-Control-Allow-Headers", "Content-Type")
}

// registerWebUIRoutes 注册WebUI路由
func (app *App) registerWebUIRoutes(router *gin.Engine) {
	// 1. 独立的登录页面路由 (公开访问)
	router.GET("/login", func(c *gin.Context) {
		c.HTML(http.StatusOK, "login.html", gin.H{
			"configPath": app.configPath,
		})
	})

	// 2. 受保护的管理面板路由组 (必须鉴权)
	protectedPages := router.Group("/")
	protectedPages.Use(app.pageAuthMiddleware())
	{
		// 只有合法用户才能请求到 admin.html 的网页源码
		protectedPages.GET(AdminPath, func(c *gin.Context) {
			c.HTML(http.StatusOK, "admin.html", gin.H{
				"configPath": app.configPath,
			})
		})
	}
}

// pageAuthMiddleware 专门给 HTML 页面使用的鉴权中间件
// 作用：防止未登录用户强行访问 /admin 偷窥网页 UI 结构
func (app *App) pageAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 优先尝试从 Cookie 读取凭证
		cookie, err := c.Cookie("scp_api_key")
		apiKey := ""
		if err == nil {
			apiKey = cookie
		} else {
			// 从 Query 参数读取凭证 (兼容 api_key 与 token)
			apiKey = c.Query("api_key")
			if apiKey == "" {
				apiKey = c.Query("token")
			}
		}

		// 对比密钥
		if subtle.ConstantTimeCompare([]byte(apiKey), []byte(config.GlobalConfig.APIKey)) != 1 {
			// 记录用户本来想要访问的路径
			target := c.Request.URL.Path
			if c.Request.URL.RawQuery != "" {
				target += "?" + c.Request.URL.RawQuery
			}

			// 组装带 redirect 的登录地址
			redirectURL := "/login"
			// 防止死循环重定向到 login 自身
			if target != "" && target != "/" && target != "/login" {
				redirectURL += "?redirect=" + url.QueryEscape(target)
			}

			// 凭证无效，带上 redirect 标识重定向到登录页
			c.Redirect(http.StatusFound, redirectURL)
			c.Abort()
			return
		}

		// 如果是通过 Query 带参访问的，顺手帮浏览器种下 Cookie
		// httpOnly=true 防 XSS 窃取；SameSite=Lax 防跨站请求
		if err != nil && apiKey != "" {
			// 通过原生 http.Cookie 设置 SameSite=Lax（gin SetCookie 无该参数）
			// 【安全修复 2026-11-10】SameSite=Lax 防 CSRF 跨站提交。
			http.SetCookie(c.Writer, &http.Cookie{
				Name:     "scp_api_key",
				Value:    apiKey,
				Path:     "/",
				MaxAge:   2592000,
				HttpOnly: true,
				Secure:   true,
				SameSite: http.SameSiteLaxMode,
			})
		}

		c.Next()
	}
}

// registerPublicRoutes 注册 主题/分析报告/版本号等 公共路由
func (app *App) registerPublicRoutes(router *gin.Engine) {
	router.GET(AdminPath+"/version", app.getOriginVersion)

	// 主题 API：无需鉴权，仅本机可访问
	router.OPTIONS(AdminPath+"/theme", func(c *gin.Context) {
		corsWails(c)
		c.Status(http.StatusNoContent)
	})
	router.GET(AdminPath+"/theme", func(c *gin.Context) {
		corsWails(c)
		app.getTheme(c)
	})
	router.POST(AdminPath+"/theme", func(c *gin.Context) {
		corsWails(c)
		app.setTheme(c)
	})

	// 将分析页面放入受保护的路由中
	protectedPages := router.Group("/")
	protectedPages.Use(app.pageAuthMiddleware())
	{
		protectedPages.GET(AnalysisPath, app.handleAnalysis)
	}
}

// registerAPIRoutes 注册api状态路由
func (app *App) registerAPIRoutes(router *gin.Engine) {
	api := router.Group("/api")
	api.Use(app.authMiddleware())
	{
		api.GET("/config", app.getConfig)
		api.POST("/config", app.updateConfig)
		api.GET("/status", app.getStatus)
		api.POST("/trigger-check", app.triggerCheckHandler)
		api.POST("/force-close", app.forceCloseHandler)
		api.GET("/version", app.getVersion)
		api.GET("/singbox-versions", app.getSingboxVersions)
		api.GET("/logs", app.getLogs)
		api.POST("/logs/clear", app.clearLogsHandler)
		api.GET("/analysis-report", app.getAnalysisReport)
		api.GET("/nodes-view", app.getNodesView)
		api.POST("/proxy/check", app.proxyCheckHandler)
		api.POST("/proxy/check-github", app.checkGhProxyHandler)
		api.GET("/groups", app.getGroupsHandler)
		api.POST("/groups", app.saveGroupsHandler)
		api.POST("/groups/toggle", app.toggleGroupHandler)
		api.POST("/notify/test", app.notifyTestHandler)
		api.POST("/substore/update", app.updateSubStoreHandler)

		// 分享管理
		api.GET("/shares", app.listSharesHandler)
		api.POST("/shares", app.createShareHandler)
		api.POST("/shares/toggle", app.toggleShareHandler)
		api.POST("/shares/delete", app.deleteShareHandler)
		api.GET("/shares/stats", app.shareStatsHandler)

	}
}

// authMiddleware 认证中间件
func (app *App) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 1. 优先从 Header 获取 (App端/跨域请求常用)
		apiKey := c.GetHeader(APIAuthHeader)

		// 2. 如果 Header 中没有，尝试从 Cookie 兜底读取 (Web端 Ajax 常用)
		if apiKey == "" {
			apiKey, _ = c.Cookie("scp_api_key")
		}

		// 3. 如果还是没有，尝试从 URL Query 参数读取 (客户端订阅直链常用 ?token=xxx 或 ?api_key=xxx)
		if apiKey == "" {
			apiKey = c.Query("api_key")
			if apiKey == "" {
				apiKey = c.Query("token")
			}
		}

		if subtle.ConstantTimeCompare([]byte(apiKey), []byte(config.GlobalConfig.APIKey)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "无效的API密钥"})
			return
		}
		c.Next()
	}
}

// checkPortFree 在启动服务前检测端口是否可用。
// 返回 true 表示端口空闲，可以绑定；返回 false 表示已被其他进程占用。
func checkPortFree(listenAddr string) bool {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// normalizeListenAddr 处理监听端口
func normalizeListenAddr(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultPort
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 65535 {
		return ":" + s
	}
	if host, port, err := net.SplitHostPort(s); err == nil {
		if n, err := strconv.Atoi(port); err == nil && n > 0 && n <= 65535 {
			return net.JoinHostPort(host, port)
		}
		return DefaultPort
	}
	return DefaultPort
}

// API 处理方法

// getConfig 获取配置
func (app *App) getConfig(c *gin.Context) {
	configData, err := os.ReadFile(app.configPath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取配置文件失败" + err.Error()})
		return
	}
	// 【安全修复 2026-11-10】响应脱敏：配置内 secrets（api-key/github-token/各类密码）不再明文下发。
	// 前端管理页仍可读配置结构，但敏感值替换为占位符，避免「持 key 即读全站秘密」。
	c.JSON(http.StatusOK, gin.H{
		"content":        redactConfigSecrets(string(configData)),
		"sub_store_path": config.GlobalConfig.SubStorePath,
	})
}

// maskSecret 对密钥做掩码：保留前后各 2 位，中间用 *** 代替（短密钥全掩码）。
func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "***"
	}
	return s[:2] + "***" + s[len(s)-2:]
}

// sensitiveConfigKeys 是需要脱敏（保存时需还原）的 YAML 键。
// 读取与写回共用这一份清单，避免两处各自维护而漂移。
var sensitiveConfigKeys = []string{
	"api-key", "github-token", "github-gist-id", "webdav-password",
	"share-password", "s3-secret-key", "s3-access-key", "apprise-api-server",
	"callback-script", "mihomo-overwrite-url",
}

// redactedPlaceholder 是脱敏时写入的占位符。
const redactedPlaceholder = "***REDACTED***"

// redactConfigSecrets 对 YAML 配置文本中的敏感字段做占位替换（不破坏结构，仅掩码值）。
func redactConfigSecrets(content string) string {
	out := content
	for _, k := range sensitiveConfigKeys {
		re := regexp.MustCompile(`(?m)^(\s*` + regexp.QuoteMeta(k) + `\s*:\s*)(.+)$`)
		out = re.ReplaceAllStringFunc(out, func(line string) string {
			m := re.FindStringSubmatch(line)
			if len(m) != 3 {
				return line
			}
			// 空值/引号空值保持原样（不制造假密钥）
			if strings.Trim(strings.TrimSpace(m[2]), `"'`) == "" {
				return line
			}
			return m[1] + redactedPlaceholder
		})
	}
	return out
}

// restoreRedactedSecrets 把提交内容里的占位符换回磁盘上的真实值。
//
// getConfig 会把敏感值脱敏成占位符，前端保存时原样带回整份文本，
// 若不还原，占位符会被当成真实密钥写进磁盘（api-key 变成 ***REDACTED***，
// 且 YAML 解析直接失败）。这里逐键与磁盘现值对齐：内容未变的键沿用旧值，
// 用户改了明文的键则采用用户输入。
func restoreRedactedSecrets(submitted, onDisk string) string {
	out := submitted
	for _, k := range sensitiveConfigKeys {
		// 取出磁盘上该键的真实值（行级，只看顶层与缩进键）
		re := regexp.MustCompile(`(?m)^(\s*` + regexp.QuoteMeta(k) + `\s*:\s*)(.+)$`)
		diskMatch := re.FindStringSubmatch(onDisk)
		if len(diskMatch) != 3 {
			continue
		}
		realVal := strings.TrimSpace(diskMatch[2])

		// 只在提交内容里出现占位符的位置做替换
		out = re.ReplaceAllStringFunc(out, func(line string) string {
			m := re.FindStringSubmatch(line)
			if len(m) != 3 {
				return line
			}
			if strings.TrimSpace(m[2]) != redactedPlaceholder {
				return line // 用户填了新明文，按用户的来
			}
			return m[1] + realVal
		})
	}
	return out
}

// updateConfig 更新配置
func (app *App) updateConfig(c *gin.Context) {
	var req struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的请求格式"})
		slog.Error("配置更新失败，请求格式错误", "error", err)
		return
	}

	// 0. 还原脱敏占位符：前端读到的是掩码文本，保存时会原样带回整份内容，
	//    直接用掩码解析会因 ***REDACTED*** 不是合法标量而失败，也会把假密钥写进磁盘。
	onDisk, readErr := os.ReadFile(app.configPath)
	if readErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取现有配置失败: " + readErr.Error()})
		return
	}
	content := restoreRedactedSecrets(req.Content, string(onDisk))

	// 1. 解析并对比
	var newConfig config.Config
	if err := yaml.Unmarshal([]byte(content), &newConfig); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "YAML格式或解析错误: " + err.Error()})
		slog.Error("配置更新失败，YAML格式或解析错误", "error", err)
		return
	}

	// 使用 reflect.DeepEqual 替代高开销和产生内存分配的 yaml.Marshal 对比方式
	doSub := !reflect.DeepEqual(newConfig.SubProcess, config.GlobalConfig.SubProcess)
	doMihomo := newConfig.MihomoOverwriteURL != config.GlobalConfig.MihomoOverwriteURL
	doLatest := !reflect.DeepEqual(newConfig.SingboxLatest, config.GlobalConfig.SingboxLatest)
	doOld := !reflect.DeepEqual(newConfig.SingboxExtra, config.GlobalConfig.SingboxExtra)

	if err := os.WriteFile(app.configPath, []byte(content), 0o644); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存配置文件失败" + err.Error()})
		return
	}

	isAllLocal := func(urls ...string) bool {
		for _, u := range urls {
			if !utils.IsLocalURL(u) {
				return false
			}
		}
		return true
	}

	hasSubStoreSync := doSub || doMihomo || doLatest || doOld
	needGetGhProxy := (doMihomo && !isAllLocal(newConfig.MihomoOverwriteURL)) ||
		(doLatest && !isAllLocal(newConfig.SingboxLatest.JS, newConfig.SingboxLatest.JSON)) ||
		(doOld && !isAllLocal(newConfig.SingboxExtra.JS, newConfig.SingboxExtra.JSON))

	// 在保存接口内直接启动异步无阻塞 goroutine，彻底剔除前端发起的更新 api 和轮询开销
	if hasSubStoreSync {
		subStoreSyncing.Store(true) // 开启后台更新标记
		go func() {
			// 无论执行成功或失败，结束时重置后台更新标记
			defer subStoreSyncing.Store(false)

			if config.GlobalConfig.SubStorePort != "" && substore.IsSubStoreRunning.Load() {
				// 等待500ms确保后端的 filewatcher（如 fsnotify）已将最新文件重载进 config.GlobalConfig 中
				time.Sleep(500 * time.Millisecond)

				// 收集所有触发了更新的项目名称
				var targets []string
				if doSub {
					targets = append(targets, substore.SubName)
				}
				if doMihomo {
					targets = append(targets, substore.MihomoName)
				}
				if doLatest {
					targets = append(targets, substore.SingboxName+newConfig.SingboxLatest.Version)
				}
				if doOld {
					targets = append(targets, substore.SingboxName+newConfig.SingboxExtra.Version)
				}

				// 打印日志，格式如: msg="已触发 Sub-Store 后台同步" name="sub丨mihomo"
				slog.Info("已触发 Sub-Store 后台同步", "name", strings.Join(targets, "丨"))
				substore.SyncSubStorePartial(nil, doSub, doMihomo, doLatest, doOld)
			}
		}()
	}

	// 响应结果给前端让它出 UI 提示
	c.JSON(http.StatusOK, gin.H{
		"message":               "配置已保存",
		"substore_syncing":      hasSubStoreSync,
		"substore_need_ghproxy": needGetGhProxy,
	})
}

// getStatus 获取检测状态
func (app *App) getStatus(c *gin.Context) {
	lastCheckTime := ""
	if t, ok := app.lastCheck.time.Load().(time.Time); ok && !t.IsZero() {
		lastCheckTime = t.Format(LogTimeFormat)
	}

	lastCheck := gin.H{}
	if lastCheckTime != "" || app.lastCheck.duration.Load() != 0 || app.lastCheck.Total.Load() != 0 {
		lastCheck = gin.H{
			"time":      lastCheckTime,
			"duration":  app.lastCheck.duration.Load(),
			"total":     app.lastCheck.Total.Load(),
			"available": app.lastCheck.available.Load(),
			"traffic":   app.lastCheck.traffic.Load(),
		}
	}

	subStoreUpdateMu.RLock()
	updateMsg := subStoreUpdateMsg
	subStoreUpdateMu.RUnlock()

	c.JSON(http.StatusOK, gin.H{
		"checking":          app.checking.Load(),
		"fetching":          check.Fetching.Load(),
		"stepName":          check.CurrentStepName.Load(),
		"proxyCount":        check.ProxyCount.Load(),
		"processed":         check.Processed.Load(),
		"available":         check.Available.Load(),
		"progress":          check.Progress.Load(),
		"forceClose":        check.ForceClose.Load(),
		"successlimited":    check.Successlimited.Load(),
		"processResults":    check.ProcessResults.Load(),
		"lastCheck":         lastCheck,
		"isSubStoreRunning": substore.IsSubStoreRunning.Load(),
		"subStoreSyncing":   subStoreSyncing.Load(),  // 配置文件同步状态
		"subStoreUpdating":  subStoreUpdating.Load(), // 程序资源更新状态
		"subStoreUpdateMsg": updateMsg,
		"eta":               check.ETASeconds.Load(), // -1=计算中, 0=完成, >0=剩余秒

		"subStorePort":  config.GlobalConfig.SubStorePort,
		"subStorePath":  config.GlobalConfig.SubStorePath,
		"singboxExtra":  substore.ExtraSingboxVersion,
		"singboxLatest": substore.LatestSingboxVersion,
	})
}

func (app *App) triggerCheckHandler(c *gin.Context) {
	app.TriggerCheck()
	c.JSON(http.StatusOK, gin.H{"message": "已触发检测"})
}

func (app *App) forceCloseHandler(c *gin.Context) {
	check.ForceClose.Store(true)
	c.JSON(http.StatusOK, gin.H{"message": "已强制关闭"})
}

func (app *App) updateSubStoreHandler(c *gin.Context) {
	// 使用 CompareAndSwap 防止重复并发触发
	if !subStoreUpdating.CompareAndSwap(false, true) {
		c.JSON(http.StatusConflict, gin.H{"error": "Sub-Store 正在更新资源，请稍后再试"})
		return
	}

	// 触发前先清空上一次的结果
	subStoreUpdateMu.Lock()
	subStoreUpdateMsg = ""
	subStoreUpdateMu.Unlock()

	// 异步执行更新逻辑，防止阻塞前端 HTTP 响应
	go func() {
		// 完成后重置更新状态
		defer subStoreUpdating.Store(false)

		// 加上互斥锁，避免与后台的定时更新任务产生冲突
		app.updateMu.Lock()
		defer app.updateMu.Unlock()

		slog.Info("Sub-Store 触发手动更新检查...")
		result, err := substore.UpdateSubStoreAssets()

		var finalMsg string
		if result != nil && (result.UpdatedBackend || result.UpdatedFrontend) {
			// 有更新成功的部分
			var parts []string
			args := []any{}

			if result.UpdatedFrontend {
				parts = append(parts, "前端 "+result.NewFrontendVer)
				args = append(args, "前端", result.NewFrontendVer)
			}
			if result.UpdatedBackend {
				parts = append(parts, "后端 "+result.NewBackendVer)
				args = append(args, "后端", result.NewBackendVer)
			}

			// 如果部分更新成功，但另一半失败了
			if err != nil {
				finalMsg = "Sub-Store 部分更新成功: " + strings.Join(parts, ", ") + "，但伴随错误: " + err.Error()
				slog.Error("Sub-Store 部分更新成功，但有报错", "error", err)
			} else {
				finalMsg = "Sub-Store 更新成功: " + strings.Join(parts, ", ")
				slog.Info("Sub-Store 更新成功", args...)
			}
		} else if err != nil {
			// 没有任何更新成功，且存在报错
			slog.Error("更新 Sub-Store 失败", "error", err)
			finalMsg = "更新 Sub-Store 失败: " + err.Error()
		} else {
			finalMsg = "Sub-Store 已是最新版本，无需更新"
			slog.Info("Sub-Store 已是最新版本，无需更新")
		}

		// 写入最终结果供前端轮询获取
		subStoreUpdateMu.Lock()
		subStoreUpdateMsg = finalMsg
		subStoreUpdateMu.Unlock()

		// 触发已聚合在 APP 层的通知系统 (增加判空防止 nil panic)
		if result != nil {
			utils.SendNotifySubStoreAssets(
				result.UpdatedFrontend, result.NewFrontendVer,
				result.UpdatedBackend, result.NewBackendVer,
			)
		}
	}()

	// 立即响应 200，前端轮询 /api/status 看到 subStoreUpdating = true 即可显示对应特效
	c.JSON(http.StatusOK, gin.H{"message": "启动 Sub-Store 资源更新任务"})
}

// getLogs 获取日志
func (app *App) getLogs(c *gin.Context) {
	logPath, err := GetLogPath()
	if err != nil {
		slog.Error("无法获取日志存储路径", "error", err)
	}

	if _, err := os.Stat(logPath); os.IsNotExist(err) {
		c.JSON(http.StatusOK, gin.H{"logs": []string{"[暂无日志文件]"}})
		return
	}

	lines, err := ReadLastNLines(logPath, MaxLogLines)

	if err != nil {
		// 自动清理损坏日志
		slog.Warn("日志文件损坏，自动清理", "path", logPath, "error", err)

		// 删除损坏日志
		_ = os.Remove(logPath)

		// 自动重建空日志文件（避免前端报错）
		_ = os.WriteFile(logPath, []byte{}, 0644)

		// 有部分内容 → 提示放在最后
		if len(lines) > 0 {
			lines = append(lines,
				fmt.Sprintf("[日志部分损坏，已自动清理: %v]", err),
			)
			c.JSON(http.StatusOK, gin.H{"logs": lines})
			return
		}

		// 完全不可读
		c.JSON(http.StatusOK, gin.H{"logs": []string{
			fmt.Sprintf("[日志文件损坏，已自动清理: %v]", err),
		}})
		return
	}

	if len(lines) == 0 {
		c.JSON(http.StatusOK, gin.H{"logs": []string{"[日志为空]"}})
		return
	}

	c.JSON(http.StatusOK, gin.H{"logs": lines})
}

// AnalysisReportPath 返回分析报告路径
func AnalysisReportPath() (string, error) {
	saver, err := method.NewLocalSaver()
	if err != nil {
		return "", fmt.Errorf("获取http监听目录失败: %w", err)
	}
	return filepath.Join(saver.OutputPath, "stats", "subs-analysis.yaml"), nil
}

// getAnalysisReport 获取分析报告
func (app *App) getAnalysisReport(c *gin.Context) {
	reportPath, err := AnalysisReportPath()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"report_data": nil})
		return
	}

	if _, err := os.Stat(reportPath); os.IsNotExist(err) {
		c.JSON(http.StatusOK, gin.H{"report_data": nil})
		return
	}

	data, err := os.ReadFile(reportPath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取失败"})
		return
	}

	// 直接在 Go 端把 YAML 解析为 map，框架会自动将其序列化为超高效率的 JSON 返回
	var parsedData any
	if err := yaml.Unmarshal(data, &parsedData); err == nil {
		// 返回 parsedData 给前端，同时保留一个 raw_report 兼容老逻辑
		c.JSON(http.StatusOK, gin.H{
			"report_data": parsedData,
			"report":      string(data),
		})
		return
	}

	// 解析失败的兜底
	c.JSON(http.StatusOK, gin.H{"report": string(data)})
}

// getNodesView 返回某组的节点明细（含 alive / skipped / slow 三种状态）。
//
// 数据源是检测时落盘的 groups/<name>/nodes-view.json（save 层生成，
// 只含展示字段、不含任何凭据）。前端「节点明细」区块用它渲染表格。
//
// 无 group 参数时返回「全部组」的合并视图：读所有组的 nodes-view.json 拼起来。
func (app *App) getNodesView(c *gin.Context) {
	group := strings.TrimSpace(c.Query("group"))

	saver, err := method.NewLocalSaver()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取输出目录失败"})
		return
	}

	// 组名参与路径拼接，必须校验字符集（防路径穿越）
	if group != "" && !groupNamePattern.MatchString(group) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "组名非法"})
		return
	}

	readOne := func(name string) (map[string]any, bool) {
		p := filepath.Join(saver.OutputPath, "groups", name, "nodes-view.json")
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, false
		}
		var payload map[string]any
		if err := json.Unmarshal(data, &payload); err != nil {
			slog.Warn("节点视图解析失败", "组", name, "err", err)
			return nil, false
		}
		return payload, true
	}

	if group != "" {
		payload, ok := readOne(group)
		if !ok {
			c.JSON(http.StatusOK, gin.H{
				"group": group, "total": 0, "alive": 0, "skipped": 0, "slow": 0,
				"nodes": []any{}, "note": "该组暂无节点视图（可能本轮未检测成功）",
			})
			return
		}
		c.JSON(http.StatusOK, payload)
		return
	}

	// 全部组：把每个组的 nodes 拼起来，并汇总计数
	merged := gin.H{
		"group": "", "total": 0, "alive": 0, "skipped": 0, "slow": 0, "nodes": []any{},
	}
	var allNodes []any
	total, alive, skipped, slow := 0, 0, 0, 0
	for _, g := range config.GlobalConfig.Groups {
		payload, ok := readOne(g.Name)
		if !ok {
			continue
		}
		if nodes, ok := payload["nodes"].([]any); ok {
			allNodes = append(allNodes, nodes...)
		}
		total += intField(payload["total"])
		alive += intField(payload["alive"])
		skipped += intField(payload["skipped"])
		slow += intField(payload["slow"])
	}
	merged["nodes"] = allNodes
	merged["total"] = total
	merged["alive"] = alive
	merged["skipped"] = skipped
	merged["slow"] = slow
	c.JSON(http.StatusOK, merged)
}

// intField 从 any 里安全取整数（JSON 解出来可能是 float64）。
func intField(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

// handleAnalysis 渲染检测分析报告页面
// 数据通过客户端 JS 从 /api/analysis-report 拉取（已有鉴权）
func (app *App) handleAnalysis(c *gin.Context) {
	c.HTML(http.StatusOK, "analysis.html", gin.H{})
}

// getVersion 获取版本
func (app *App) getVersion(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"version": app.version, "latest_version": app.latestVersion})
}

func (app *App) getOriginVersion(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"version": app.originVersion, "latest_version": app.latestVersion})
}

func (app *App) getSingboxVersions(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"latest": substore.LatestSingboxVersion, "extra": substore.ExtraSingboxVersion})
}

// ReadLastNLines 读取最新日志
func ReadLastNLines(filePath string, n int) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	reader := bufio.NewReader(file)

	const maxLineSize = 64 * 1024 // 64KB
	ring := make([]string, n)
	count := 0
	var scanErr error

	for {
		line, err := reader.ReadString('\n')

		if len(line) > maxLineSize {
			// 超长行：跳过，不加入 ring
			scanErr = fmt.Errorf("bufio.Scanner: token too long")
			// 丢弃这一行剩余部分（如果没有换行）
			for err == nil && !strings.HasSuffix(line, "\n") {
				line, err = reader.ReadString('\n')
			}
			continue
		}

		if len(line) > 0 {
			ring[count%n] = strings.TrimRight(line, "\n")
			count++
		}

		if err != nil {
			if err != io.EOF {
				scanErr = err
			}
			break
		}
	}

	// 整理结果
	var result []string
	if count <= n {
		result = ring[:count]
	} else {
		result = make([]string, n)
		start := count % n
		copy(result, ring[start:])
		copy(result[n-start:], ring[:start])
	}

	return result, scanErr
}

func loadHistoricalCheckRate() {
	reportPath, err := AnalysisReportPath()
	if err != nil {
		return
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		return
	}

	var report struct {
		CheckInfo struct {
			CheckCountRaw     string `yaml:"check_count_raw"`
			CheckDurationRaw  int64  `yaml:"check_duration_raw"`
			CheckSuccessLimit int64  `yaml:"check_success_limit"`
		} `yaml:"check_info"`
	}
	if err := yaml.Unmarshal(data, &report); err != nil {
		return
	}

	count := parseHistNodeCount(report.CheckInfo.CheckCountRaw)
	durSec := float64(report.CheckInfo.CheckDurationRaw)
	if count > 0 && durSec > 0 {
		rate := count / durSec
		if report.CheckInfo.CheckSuccessLimit > 0 && config.GlobalConfig.SuccessLimit == 0 {
			rate *= 0.85
		}
		check.SetHistoricalRate(rate)
		slog.Debug("历史检测速率加载", "rate", fmt.Sprintf("%.1f 节点/秒", rate))
	}
}

func parseHistNodeCount(s string) float64 {
	s = strings.NewReplacer(",", "", "，", "").Replace(strings.TrimSpace(s))
	if strings.Contains(s, "万") {
		if n, err := strconv.ParseFloat(strings.ReplaceAll(s, "万", ""), 64); err == nil {
			return n * 10000
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	if err == nil {
		return n
	}
	return 0
}

// proxyCheckHandler 检测指定代理是否可用
// POST /api/proxy/check
// body: {"proxy": "http://127.0.0.1:10808"}  （空 / "direct" = 直连）
func (app *App) proxyCheckHandler(c *gin.Context) {
	var req struct {
		Proxy string `json:"proxy"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体解析失败: " + err.Error()})
		return
	}

	result := utils.CheckProxy(strings.TrimSpace(req.Proxy))
	c.JSON(http.StatusOK, result)
}

// notifyTestHandler 测试通知发送
// POST /api/notify/test
func (app *App) notifyTestHandler(c *gin.Context) {
	var req struct {
		Recipients []string `json:"recipients"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Recipients) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未传入通知渠道"})
		return
	}
	if config.GlobalConfig.AppriseAPIServer == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未配置 Apprise API 地址"})
		return
	}

	results := utils.SendNotifyTestTo(req.Recipients)
	allOK := true
	for _, r := range results {
		if !r.OK {
			allOK = false
			break
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": allOK, "results": results})
}

func (app *App) clearLogsHandler(c *gin.Context) {
	logPath, err := GetLogPath()
	if err != nil {
		slog.Error("无法获取日志存储路径", "error", err)
	}

	// 清空日志内容
	if err := os.Truncate(logPath, 0); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "清理失败：" + err.Error(),
		})
		return
	}

	// 截断文件后，立刻写入一条新的警告日志
	// 这样不仅在控制台有提示，前端也能立刻拉取到这一句作为“空状态”的占位
	slog.Warn("日志内容已清空")

	c.JSON(http.StatusOK, gin.H{
		"message": "日志文件已清空",
	})
}

// checkGhProxyHandler 检测 GitHub 代理是否可用，并返回最佳代理
// POST /api/proxy/check-github
func (app *App) checkGhProxyHandler(c *gin.Context) {
	var req struct {
		Proxy string `json:"proxy"`
	}
	_ = c.ShouldBindJSON(&req)

	// 第二个参数传 true，代表这是来自前端 WebUI 的手动触发检测
	result := utils.FindBestGhProxy(strings.TrimSpace(req.Proxy), true)
	c.JSON(http.StatusOK, result)
}

// getGroupsHandler 获取当前所有分组配置与端口信息
func (app *App) getGroupsHandler(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"groups":     config.GlobalConfig.Groups,
		"listenPort": config.GlobalConfig.ListenPort,
	})
}

// 组名参与文件路径（output/groups/<name>/），限制字符集防路径穿越。
// 包级变量供 gateway.go 的 /group/:name 路由共用。
var groupNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// saveGroupsHandler 全量更新分组列表并保存到配置文件
func (app *App) saveGroupsHandler(c *gin.Context) {
	var req struct {
		Groups []config.GroupConfig `json:"groups"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误: " + err.Error()})
		return
	}

	// 校验组名唯一性且非空
	seen := make(map[string]bool)
	for _, g := range req.Groups {
		trimmed := strings.TrimSpace(g.Name)
		if trimmed == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "组名不能为空"})
			return
		}
		// 组名参与文件路径（output/groups/<name>/），必须限制字符集防路径穿越
		if !groupNamePattern.MatchString(trimmed) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "组名只允许字母、数字、下划线和连字符: " + trimmed})
			return
		}
		if seen[trimmed] {
			c.JSON(http.StatusBadRequest, gin.H{"error": "组名不能重复: " + trimmed})
			return
		}
		seen[trimmed] = true

		// 完整性守卫：组必须至少一个订阅 URL。
		// 防「只发部分字段的 payload」把整个 groups 列表覆盖成空壳（渗透确认的高危）。
		if len(g.URLs) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "组必须包含至少一个订阅 URL: " + trimmed})
			return
		}
	}

	// 读取现有 yaml
	data, err := os.ReadFile(app.configPath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取配置文件失败: " + err.Error()})
		return
	}

	config.GlobalConfig.Groups = req.Groups

	// 解析与序列化失败必须显式报错。
	// 原实现把 err 吃掉后继续返回 200，用户会看到「已保存」而配置未变。
	var cfgMap map[string]interface{}
	if err := yaml.Unmarshal(data, &cfgMap); err != nil {
		_ = app.loadConfig() // 失败分支：重读磁盘，把内存状态回退到已落盘值
		// loadConfig 回滚成功会打一条「配置文件读取成功」，紧接本处 500 返回；
		// 这条日志明确说明是回滚，避免运维误读为「读取正常却莫名失败」。
		slog.Error("分组保存失败，已回退内存到磁盘状态", "stage", "unmarshal", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "解析配置文件失败: " + err.Error()})
		return
	}
	cfgMap["groups"] = req.Groups
	out, err := yaml.Marshal(cfgMap)
	if err != nil {
		_ = app.loadConfig() // 失败分支：重读磁盘，把内存状态回退到已落盘值
		slog.Error("分组保存失败，已回退内存到磁盘状态", "stage", "marshal", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "序列化配置失败: " + err.Error()})
		return
	}
	if err := os.WriteFile(app.configPath, out, 0o644); err != nil {
		_ = app.loadConfig() // 失败分支：重读磁盘，把内存状态回退到已落盘值
		slog.Error("分组保存失败，已回退内存到磁盘状态", "stage", "write", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "写回配置文件失败: " + err.Error()})
		return
	}

	_ = app.loadConfig()

	c.JSON(http.StatusOK, gin.H{
		"message": "分组矩阵已成功保存并即时生效",
		"groups":  config.GlobalConfig.Groups,
	})
}

// toggleGroupHandler 切换单个分组的启用/禁用状态
func (app *App) toggleGroupHandler(c *gin.Context) {
	var req struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}

	found := false
	for i := range config.GlobalConfig.Groups {
		if config.GlobalConfig.Groups[i].Name == req.Name {
			config.GlobalConfig.Groups[i].Enabled = &req.Enabled
			found = true
			break
		}
	}

	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "未找到指定分组: " + req.Name})
		return
	}

	// 同样的静默缺陷：读、解析、序列化、写盘任一失败都必须上报，
	// 否则前端回滚逻辑永远收不到失败信号。
	data, err := os.ReadFile(app.configPath)
	if err != nil {
		_ = app.loadConfig() // 失败分支：重读磁盘，把内存状态回退到已落盘值
		// loadConfig 回滚成功会打一条「配置文件读取成功」，紧接本处 500 返回；
		// 这条日志明确说明是回滚，避免运维误读为「读取正常却莫名失败」。
		slog.Error("分组启停失败，已回退内存到磁盘状态", "stage", "read", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取配置文件失败: " + err.Error()})
		return
	}
	var cfgMap map[string]interface{}
	if err := yaml.Unmarshal(data, &cfgMap); err != nil {
		_ = app.loadConfig() // 失败分支：重读磁盘，把内存状态回退到已落盘值
		slog.Error("分组启停失败，已回退内存到磁盘状态", "stage", "unmarshal", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "解析配置文件失败: " + err.Error()})
		return
	}
	cfgMap["groups"] = config.GlobalConfig.Groups
	out, err := yaml.Marshal(cfgMap)
	if err != nil {
		_ = app.loadConfig() // 失败分支：重读磁盘，把内存状态回退到已落盘值
		slog.Error("分组启停失败，已回退内存到磁盘状态", "stage", "marshal", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "序列化配置失败: " + err.Error()})
		return
	}
	if err := os.WriteFile(app.configPath, out, 0o644); err != nil {
		_ = app.loadConfig() // 失败分支：重读磁盘，把内存状态回退到已落盘值
		slog.Error("分组启停失败，已回退内存到磁盘状态", "stage", "write", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "写回配置文件失败: " + err.Error()})
		return
	}
	_ = app.loadConfig()

	c.JSON(http.StatusOK, gin.H{
		"message": "分组状态已切换",
		"name":    req.Name,
		"enabled": req.Enabled,
	})
}

// Package app: server.go，内核库
package app

import (
	"bufio"
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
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
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Wenaixi/submatrix/app/monitor"
	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/save/method"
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
	SubInfoPath     = subInfoPath
	APIAuthHeader   = "X-API-Key"
	HeaderFromCheck = "X-From-Subs-Check-pro"
	QueryFromCheck  = "from_subs_check_pro"

	// maxConfigBodyBytes 是 POST /api/config 请求体的上限。
	// 正常配置文本在 20KB 量级，1MB 已非常宽松；设上限是为了挡住
	// 「一条请求写入 10MB 垃圾、重启后服务再也起不来」这条瘫痪路径。
	maxConfigBodyBytes = 1 << 20

	// defaultAPIBodyBytes 是 /api 下其余 JSON 端点的统一请求体上限。
	//
	// 【修复 2026-12-04】此前只有 updateConfig 自己有 MaxBytesReader，
	// saveGroupsHandler / toggleGroupHandler / createShareHandler 等全部裸奔 ——
	// 攻击者持有效凭据后可以 POST 一个几百 MB 的 JSON 把进程内存打爆。
	// 挂在 api 路由组上统一拦截，比在每个 handler 里各加一行更不容易漏。
	//
	// 取 4MB 而不是 1MB：组配置在多组多订阅源的部署下可以很大
	// （几十个组 × 几十条 URL），1MB 会误伤正常保存。config 那条仍保留
	// 自己更严格的 1MB —— 两层的 MaxBytesReader 取更严者，互不冲突。
	defaultAPIBodyBytes = 4 << 20

	// groupsBodyBytes 是 /api/groups 与 preview 专用上限（R5）。
	// validateLocalContent 上限 8MB，4MB 会让 4-8MB 本地内容永不可达；
	// 10MB = 8MB 内容 + JSON 转义余量（\n→\\n 等膨胀）。
	groupsBodyBytes = 10 << 20
)

// bodyLimitMiddleware 给带请求体的方法套上体积上限。
//
// 为什么不限制 GET/HEAD：它们没有 body，套上只会让 gin 多包一层读取器，
// 没有防护收益。只有可能携带大体积 body 的方法才需要拦。
//
// 超限时由 MaxBytesReader 在读取阶段返回 *http.MaxBytesError，
// 各 handler 的 ShouldBindJSON 会拿到它；此处不预读 body，
// 以保留 gin 对各 handler 原有错误分支的语义。
// noStoreMiddleware 统一给响应头挂 Cache-Control: no-store。
// auth 组已在 registerAuthRoutes 内联同写法（noStoreAuth）；此处抽成共用
// 函数供 export 组与 preview 路由复用，避免三份字面量各改各的（r8appweb-3）。
func noStoreMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

func bodyLimitMiddleware(limit int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
			if c.Request.Body != nil {
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
			}
		}
		c.Next()
	}
}

// respondMaxBytesError 把请求体超限统一成 413 + 中文提示。
//
// 返回 true 表示已写出响应，调用方直接 return。10MB 组（保存、预览）共用同一
// 上限 groupsBodyBytes，超限文案也必须一致：此前保存入口只回 400 并拼接
// err.Error() 的英文内部错误（http: request body too large），预览入口回 413
// 中文，同一原因两种表现。helper 放在 server.go，预览侧同在 app 包内可直接复用。
func respondMaxBytesError(c *gin.Context, err error, limit int64) bool {
	var maxErr *http.MaxBytesError
	if !errors.As(err, &maxErr) {
		return false
	}
	c.JSON(http.StatusRequestEntityTooLarge, gin.H{
		"error": fmt.Sprintf("请求体过大，上限 %d 字节", limit),
	})
	return true
}

// publicStaticFileList 公共规则文件入口，无需鉴权。
//
// 每一项都从 output 目录读取同名文件（见 registerStaticRoutes），
// 因此只登记「用户确实能拿到并在 output 放置」的文件。/bdg.yaml 曾在列
// 但全仓（含 assets 与 git 历史）从无该文件，路由恒 404，已删除。
var publicStaticFileList = []struct {
	Route string // HTTP 路由路径
	File  string // 对应文件名
}{
	{"/Shadowrocket-Rules-CDN.conf", "Shadowrocket-Rules-CDN.conf"},
	{"/ACL4SSR_Online_Full.yaml", "ACL4SSR_Online_Full.yaml"},
	{"/Mihomo-Rules-CDN.yaml", "Mihomo-Rules-CDN.yaml"},
	{"/Mihomo-Rules-Lite-CDN.yaml", "Mihomo-Rules-Lite-CDN.yaml"},
}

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
	// GLUE-11：入口/html 下发 no-cache、哈希 chunks 下发长缓存，防旧前端被启发式缓存。
	// gin 的 StaticFS 只收 FileSystem，Handler 型中间件只能以 Use 形式挂在组上。
	staticSub, _ := fs.Sub(webui.StaticFS, "static")
	staticRouter := router.Group(StaticPrefix)
	staticRouter.Use(webui.CacheControlGinMiddleware())
	staticRouter.StaticFS("/", http.FS(staticSub))

	saver, err := method.NewLocalSaver()
	if err != nil {
		return fmt.Errorf("获取http监听目录失败: %w", err)
	}

	app.ensureCredentials()

	// APPWEB-3：启动路径仅 Warn（已有弱密码不阻断启动，给运维迁移窗口）。
	if pw := strings.TrimSpace(config.Current().SharePassword); pw != "" && len([]rune(pw)) < 12 {
		slog.Warn("share-password 强度不足：至少需要 12 位，请尽快修改", "当前长度", len([]rune(pw)))
	}

	app.registerStaticRoutes(router, saver.OutputPath)
	// 注册订阅流量信息路由
	app.registerSubscriptionInfoRoute(router)

	if err := app.registerShareRoutes(router, saver.OutputPath); err != nil {
		slog.Error("注册分享路由失败", "error", err)
	}

	// 注册按组分发分享路由（/share/:code，独立于旧 /sub 加密分享）
	app.registerGroupShareRoutes(router)

	// 注册WebUI 路由
	if !config.Current().EnableWebUI {
		if config.Current().APIKey == "" {
			// WebUI 禁用 + APIKey 未设置
			slog.Info("Web控制面板已禁用, 且未设置 api-key")
			router.GET(AdminPath, func(c *gin.Context) {
				c.String(http.StatusForbidden,
					"Web 控制面板已禁用，请在配置中启用 EnableWebUI，并设置 api-key")
			})
		} else {
			// WebUI 禁用 + APIKey 已设置
			slog.Info("Web控制面板已禁用, 仍可通过已配置的 api-key 访问订阅文件")
			router.GET(AdminPath, func(c *gin.Context) {
				c.String(http.StatusForbidden,
					"Web 控制面板已禁用，请在配置中启用 EnableWebUI")
			})
		}
	} else {
		// WebUI 启用
		app.registerWebUIRoutes(router)
	}

	// 注册鉴权与导出路由（独立于 /api 鉴权组，鉴权强度见 registerAuthRoutes 注释）
	app.registerAuthRoutes(router, saver.OutputPath)

	// 注册 API 和 主题、版本号、分析报告等路由
	app.registerPublicRoutes(router)
	app.registerAPIRoutes(router)

	router.GET("/", func(c *gin.Context) {
		c.Redirect(http.StatusFound, AdminPath)
	})

	// 注册按组分发订阅端点
	RegisterGroupRoutes(router, saver.OutputPath, UnifiedAuthMiddleware())

	// 注册内部 Sub-Store 单端口反向代理（面板接口走这里，8299 不对外暴露）。
	// 目标端口在 handler 内每次请求现算，不传启动时的快照，
	// 这样配置热重载改端口后立刻生效（详见 RegisterSubStoreProxy 的注释）。
	// 鉴权用面板专用中间件：面板 XHR 不带任何鉴权头，靠首次 ?token= 种下的 Cookie 过闸。

	// 面板页面与静态资源挂在根路径，用 NoRoute 兜底（主程序路由优先）。

	listenAddr := normalizeListenAddr(config.Current().ListenPort)
	srv := &http.Server{
		Addr:    listenAddr,
		Handler: router,
		// 【安全修复 2026-11-30】补上基础超时，防慢速攻击。
		//
		// 此前这里只有 Addr 与 Handler，Go 的零值语义是「不限时」：
		// 公网暴露（CF 隧道或直连）下，攻击者可用 Slowloris 并发建立大量连接、
		// 每次只发极慢的请求头字节，连接长期驻留，goroutine 与 fd 被占满，
		// 正常订阅拉取与管理操作全部不可用。
		//
		// 刻意**不设 WriteTimeout**：订阅产物/配置下载是长响应，
		// WriteTimeout 会在传输中途掐断大文件。ReadTimeout 同理放宽到 60 秒，
		// 只把最容易被滥用的「请求头阶段」钉死在 10 秒。
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB，与 Go 默认一致但显式写明
	}
	app.httpServer = srv

	app.router = router

	go func() {
		// APPCORE-02：就绪信号与绑端口解耦。子进程与旧进程同端口、无
		// SO_REUSEPORT 时，旧进程不退子进程必绑不上 —— 等绑成功才写就绪
		// 是死锁。改为先写就绪文件（「子进程已初始化并将重试绑端口」），
		// 旧进程据此退出释放端口，子进程重试循环随后自然绑上。
		// 残余窗口：端口就绪前若已触发首轮检测，仍可能与旧进程短暂并发
		// （见 memory.go 注）；本批不改该顺序，仅在此写明。
		monitor.MarkReady()
		var ln net.Listener
		var lerr error
		bindDeadline := time.Now().Add(40 * time.Second)
		for {
			ln, lerr = net.Listen("tcp", listenAddr)
			if lerr == nil {
				break
			}
			if time.Now().After(bindDeadline) {
				slog.Error("HTTP服务器启动失败（端口重试超时）", "error", lerr)
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			slog.Error("HTTP服务器启动失败", "error", err)
		}
	}()

	displayHost, displayPort := displayHostPort(listenAddr)
	webUIURL := "http://" + net.JoinHostPort(displayHost, displayPort) + AdminPath

	if config.Current().EnableWebUI {
		slog.Info("启用Web管理界面", "path", webUIURL, "api-key", maskSecret(config.Current().APIKey))
		slog.Info("远程Web管理就绪", "info", "公网域名访问建议使用Cloudflare隧道映射")
	} else {
		slog.Info("HTTP 服务器启动", "port", displayPort)
	}
	return nil
}

// ensureCredentials 保证管理凭据与订阅凭据都已就绪，缺哪个就生成哪个。
//
// 【安全修复 2026-12-13】此前 subscription-key 留空时订阅凭据「回退」为
// api-key，而 save 层会把这个值写进每一份 mihomo.yaml 的 provider 直链：
// 拿到任意一条订阅链接的人即可调用 /api 修改整份服务器配置。
// 现在订阅凭据不再回退，空缺时自动生成一个与管理凭据不同的随机值并写回配置，
// 部署者无需任何手工操作即可获得「订阅链接 != 管理凭据」的默认态。
//
// api-key 的修复历史见下方 persistGenerated 的相关注释（2026-12-04）：
// 随机值只存内存会导致每次重启所有订阅链接集体失效，因此必须落盘。
//
// 环境变量 API_KEY 是部署者显式提供的稳定来源，走该分支时不落盘。
// 订阅凭据没有对应的环境变量，一律落盘。
func (app *App) ensureCredentials() {
	app.ensureAPIKey()
	app.ensureSubscriptionKey()
}

// ensureAPIKey 如未设置，生成一个随机值。
//
// 【修复 2026-12-04】随机生成后必须写回配置文件。
//
// config.yaml.example 默认 `api-key: ”`，于是首次部署走的就是随机生成分支。
// 原实现只写内存：重启后磁盘上还是空的，再生成一个新 key，
// 结果是所有依赖该凭据的客户端访问集体失效；日志又用 maskSecret 打码，
// 用户拿不到新值，只能手动翻配置文件。
//
// 落盘是「内存态随机值必须持久化才稳定」的处理，
// 同样走 YAML 预检 + 原子写，避免把配置写坏。
// 环境变量 API_KEY 是部署者显式提供的稳定来源，走该分支时不落盘。
func (app *App) ensureAPIKey() {
	if config.Current().APIKey != "" {
		return
	}
	if apiKey := os.Getenv("API_KEY"); apiKey != "" {
		config.Mutate(func(c *config.Config) { c.APIKey = apiKey })
		return
	}
	generated := utils.GenerateRandomString(10)
	config.Mutate(func(c *config.Config) { c.APIKey = generated })
	// GUI_KEY_IS_RANDOM 是给 Wails 桌面版的约定信号（主页据此提示
	// 「key 是随机生成的，请去看终端」）。Go 侧不消费它，但删掉会改变
	// 桌面版行为，因此保留。
	os.Setenv("GUI_KEY_IS_RANDOM", "1")
	// 打码输出：日志会落盘、被轮转备份与导出，而 /api/logs 恰恰由该 key 保护，
	// 明文写进日志属自我循环的凭据暴露。与同文件启动日志的 maskSecret 口径一致。
	slog.Warn("未设置api-key，已随机生成", "api-key", maskSecret(generated))
	app.persistGeneratedSecret(generated, ensureAPIKeyPersisted)
}

// ensureSubscriptionKey 保证订阅凭据存在且不等于管理凭据。
//
// 两种需要生成的情形：
//   - 留空：回退形态已被删除，必须给出一个真实值，否则订阅端点 503
//   - 与 api-key 相同：那是用户显式配成等值的旧习惯，等价于没有隔离。
//     既然本函数的存在意义就是「订阅链接不等于管理凭据」，这里一并拆开，
//     避免部署者以为自己已经安全而实际没有。
func (app *App) ensureSubscriptionKey() {
	sub := strings.TrimSpace(config.Current().SubscriptionKey)
	api := strings.TrimSpace(config.Current().APIKey)
	// 判据与写回端共用 needReplaceSubscriptionKey（config_migrate.go），
	// 避免「生成判等值、写回只判空」两套口径再次分叉。
	if !needReplaceSubscriptionKey(sub, api) {
		return
	}
	// 生成 16 字符：它是长期有效的订阅链接内嵌值，比 10 位的 api-key 更长，
	// 且与管理凭据不同字符集随机源，不会撞值。
	generated := utils.GenerateRandomString(16)
	config.Mutate(func(c *config.Config) { c.SubscriptionKey = generated })
	// 只声明「已生成」：写盘是否成功由 persistGeneratedSecret 的返回值决定，
	// 失败时它自己会 Warn，不能在生成时就把「已写回配置」说出去。
	slog.Warn("subscription-key 缺失或与 api-key 相同，已自动生成独立订阅凭据",
		"subscription-key", maskSecret(generated),
		"影响", "现有订阅链接需重新分发（旧 token 已失效）")
	if app.persistGeneratedSecret(generated, ensureSubscriptionKeyPersisted) {
		slog.Info("订阅凭据已写回配置", "path", app.configPath)
	}
}

// persistGeneratedSecret 把随机生成的凭据写回配置文件，返回是否真的写盘。
//
// 写不写由 persist 决定（见 ensureAPIKeyPersisted / ensureSubscriptionKeyPersisted）：
// 只填空值、或订阅凭据与 api-key 等值的行，不改用户已写的独立值。
// 失败不致命：内存里的值仍然可用，只是下次重启会再换一个
// （与修复前的行为一致），因此记 Warn 而不是让启动失败。
//
// persist 是 ensureAPIKeyPersisted / ensureSubscriptionKeyPersisted 之一，
// 两者共用同一套行级文本改写实现（见 config_migrate.go）。
func (app *App) persistGeneratedSecret(key string, persist func(string, string) (string, bool)) bool {
	if app.configPath == "" {
		return false
	}
	wrote := false
	// 整段「读-改-写」进 withConfigWrite：与并发的 WebUI 保存串行，
	// 否则两边各读一份原文、后写者会静默覆盖先写者的改动（丢更新）。
	_ = app.withConfigWrite(func() error {
		data, err := os.ReadFile(app.configPath)
		if err != nil {
			slog.Warn("凭据已生成但读取配置失败，未能持久化（重启后会换新值）", "err", err)
			return nil
		}
		newContent, changed := persist(string(data), key)
		if !changed {
			return nil
		}
		// 与 migrateConfig 同样的保护：行级文本操作易写出重复键，先验证再落盘。
		var probe map[string]any
		if perr := yaml.Unmarshal([]byte(newContent), &probe); perr != nil {
			slog.Warn("凭据持久化后的配置无法解析，已放弃写回", "err", perr)
			return nil
		}
		// 写前备份（与 config_migrate 同类）：备份失败仅 Warn，预检+原子写保留。
		if bakPath, berr := backupConfigFile(app.configPath); berr != nil {
			slog.Warn("凭据持久化前备份失败，继续写入", "err", berr)
		} else if bakPath != "" {
			slog.Info("配置已备份", "path", bakPath)
		}
		if werr := writeFileAtomic(app.configPath, []byte(newContent), 0o600); werr != nil {
			slog.Warn("凭据持久化失败，重启后会换新值", "err", werr)
			return nil
		}
		wrote = true
		return nil
	})
	return wrote
}

// silentLoggerMiddleware 让程序自身发出的内部请求不写访问日志。
//
// 【安全修复 2026-12-01】判据从「来源是回环」改为「凭据有效」。
//
// 原实现要求 marked && isInternalSource(RemoteAddr)。在直连部署下这成立，
// 但本项目生产形态是 Cloudflare Tunnel：cloudflared 在宿主机 127.0.0.1 回源，
// 所有外部访客的 RemoteAddr 也都是回环地址，于是 isInternalSource 恒为真——
// 任何匿名者只要带上标记参数，自己的扫描/爆破/探测流量就完全不进访问日志。
//
// 现改为要求请求携带有效的订阅凭据：内部自拉一定会注入 X-API-Key
// （见 proxy/fetch.go 的 isLocalRequest 分支），外部伪造者没有凭据即无法静默。
// 这样判据不再依赖部署形态，直连与隧道下都成立。
//
// 【安全收窄 2026-12-16 APPWEB-1】静默仅限 /group/ 端点，且凭据仅认头：
// 订阅凭据按设计发给每个订阅使用者，若再配上静默标记，他们就能对 /api/*
// 无限猜测管理凭据且不留痕。内部自拉的实际端点始终是 /group/*，收窄不伤自拉。
func (app *App) silentLoggerMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		marked := c.Request.URL.Query().Get(QueryFromCheck) == "true" ||
			strings.EqualFold(c.GetHeader(HeaderFromCheck), "true")
		if marked && strings.HasPrefix(c.Request.URL.Path, "/group/") && hasValidInternalCredential(c) {
			c.Next()
			return
		}
		start := time.Now()
		c.Next()
		// 【修复 2026-12-12】不用 gin.Logger()：它把 Request.URL.RawQuery 原样
		// 拼进日志行，而本项目的订阅/分享链接全靠 query 传凭据（?token= / ?code=）。
		// 于是订阅 token 与分享码以明文落进日志文件与容器 stdout；叠加
		// 「subscription-key 留空 → SubscriptionToken() 回退 api-key」时，
		// 落进日志的就是管理凭据，而 /api/logs 恰恰由该凭据保护（自我循环暴露）。
		fmt.Fprint(gin.DefaultWriter, formatAccessLog(c, start))
	}
}

// accessLogSensitiveQueries 是访问日志里必须打码的 query 参数。
// 键比对走 EqualFold（大小写不敏感）：?TOKEN=、?Token=、?API_KEY= 均须打码，
// 此前用 q.Has(k) 精确匹配只能命中小写原样，大小写变体明文进日志。
var accessLogSensitiveQueries = []string{"token", "api_key", "apikey", "key", "secret", "password", "code"}

// sanitizeLogValue 把任意字符串净化成可安全进日志的一行：
// 全部控制符（C0/0x7f/C1 含 U+0080-009F）、U+2028/U+2029 与双向控制符
// （U+061C、U+200E/U+200F、U+202A-202E、U+2066-2069）统一替换为 '_'，
// 防换行伪造日志行、ESC 序列与双向控制符在终端里伪造视觉行。
// accessLog 与 auth_api 的 username 共用此辅助。
func sanitizeLogValue(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || isBidiControl(r) {
			return '_'
		}
		return r
	}, s)
}

// isBidiControl 判断码点是否为双向文本控制符（可伪造终端/浏览器显示顺序）。
func isBidiControl(r rune) bool {
	switch r {
	case '\u061c', '\u200e', '\u200f',
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e',
		'\u2066', '\u2067', '\u2068', '\u2069':
		return true
	}
	return false
}

// formatAccessLog 生成一行访问日志（与 gin 默认格式同形），凭据类参数已打码。
func formatAccessLog(c *gin.Context, start time.Time) string {
	path := redactAccessLogPath(c.Request.URL.Path)
	if q := c.Request.URL.Query(); len(q) > 0 {
		for k := range q {
			for _, sensitive := range accessLogSensitiveQueries {
				if strings.EqualFold(k, sensitive) {
					q.Set(k, "***")
					break
				}
			}
		}
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
	}
	path = sanitizeLogValue(path)
	return fmt.Sprintf("[GIN] %v | %3d | %13v | %15s | %-7s %s\n",
		start.Format(LogTimeFormat), c.Writer.Status(), time.Since(start),
		sanitizeLogValue(getClientIP(c)), sanitizeLogValue(c.Request.Method), path)
}

// redactAccessLogPath 打码路径段形式的凭据。
//
// query 里的 token 已由 formatAccessLog 打码，但两类分享链接把凭据本身
// 放在路径段里，query 打码覆盖不到：
//   - /share/<分享码>/...（share_handler 有先查 store 的逻辑）
//   - /sub/<密码>/...（加密分享，路径段即密码）
//
// 落盘后 /api/logs 以会话或 api-key 可读，等于把这两类凭据明文留在日志里。
// 打码规则：先 path.Clean 归一点段，再把 /share/、/sub/ 后的每一段按白名单处理
// ——首段恒为凭据（分享码/密码）必掩；其余段只保留对外可分享的产物名
// （shareAllowedFiles，如 all.yaml），其它一律掩成 ***。排查时仍能看出
// 访问的是哪个组的哪个产物，但拿不到任何可用的凭据或内部子路径。
// 注意 gin 会把 /share/... 请求的 URL.Path 保持为原路径，此处是纯文本处理，
// 不走路由解析。
func redactAccessLogPath(path string) string {
	// 剥控制符防 %0a/%0d 注入伪造日志行；URL.Path 是已解码形态，
	// 字面 %0a 到这里已是 \n，必须在此剥离。净化口径与 sanitizeLogValue 共用。
	path = sanitizeLogValue(path)
	// 先归一：/sub/./PASS 与 /sub/PASS/../PASS 在 Clean 后都是 /sub/PASS。
	// 只在原串上找前缀、掩「第一个非空段」的实现会被点段绕开，
	// 让真实凭据落在后面未被掩的段里。
	cleaned := pathpkg.Clean(path)
	// 前缀比对用 EqualFold：路由本身大小写不敏感，/SHARE/<码>/ 同样会把
	// 分享码带进日志，不能用区分大小写的 HasPrefix 放行。
	for _, prefix := range []string{"/share/", "/sub/"} {
		if len(cleaned) < len(prefix) || !strings.EqualFold(cleaned[:len(prefix)], prefix) {
			continue
		}
		segs := strings.Split(cleaned[len(prefix):], "/")
		for i, seg := range segs {
			// 首段是凭据位置：即便恰好等于白名单文件名也掩掉。
			if i == 0 || !shareAllowedFiles[strings.ToLower(seg)] {
				segs[i] = "***"
			}
		}
		return prefix + strings.Join(segs, "/")
	}
	return cleaned
}

// hasValidInternalCredential 判断请求是否携带了本程序的有效凭据。
//
// 仅认头凭据：X-API-Key 优先，其次 Authorization: Bearer。
// 【安全收窄 2026-12-16 APPWEB-1】删除 ?token= query 候选——query token 是
// 每个订阅使用者都有的东西，拿它当静默判据等于订阅者可静默爆破 /api/*。
// 内部自拉走头注入（proxy/fetch.go），不受影响。常量时间比对防时序侧信道。
func hasValidInternalCredential(c *gin.Context) bool {
	expected := config.SubscriptionToken()
	if expected == "" {
		return false
	}
	candidates := []string{
		c.GetHeader("X-API-Key"),
		extractBearerToken(c.GetHeader("Authorization")),
	}
	for _, got := range candidates {
		if got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1 {
			return true
		}
	}
	return false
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
	// 分享码可通过 POST 提交到 /sub/verify，校验后种 Cookie 并 302 到不带码的页面，
	// 避免分享码出现在 URL 路径里（浏览器历史、截图、上游代理日志都会留存）。
	router.POST(SubPath+"/verify", app.handleSubVerify)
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
	// 允许 Wails WebView (wails.localhost) 和本机直接访问。
	// 必须用 url.Parse 取 Host 精确比对，此前是子串判定：任何带
	// wails.localhost 子串的 Origin（例如
	// https://wails.localhost.evil.example/ 或
	// https://good.example/?wails.localhost）都会拿到
	// Access-Control-Allow-Origin 回显，等于对任意站点开放凭据跨域。
	// 比 hostname 而不是 Host：真 Wails dev 源是 http://wails.localhost:34115
	// （带端口），按 Host 全串比对会误拒；hostname 去掉端口后精确比对，
	// evil 子域与 query trick 的 hostname 都不是 wails.localhost，仍被拒。
	allowed := origin == ""
	if !allowed {
		if u, err := url.Parse(origin); err == nil && u != nil {
			allowed = u.Hostname() == "wails.localhost"
		}
	}
	if allowed {
		c.Header("Access-Control-Allow-Origin", origin)
	}
	c.Header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	c.Header("Access-Control-Allow-Headers", "Content-Type")
}

// 前端入口在 dist 里的构建 HTML。Vite 会把入口脚本的静态依赖以
// <link rel="modulepreload"> 写进这些文件，Go 模板渲染时据此补回标签，
// 否则浏览器要下完入口 JS 才发现依赖，首屏多一个串行往返。
const (
	distAppHTML   = "static/dist/index.html"
	distLoginHTML = "static/dist/auth/login.html"
	distSetupHTML = "static/dist/auth/setup.html"
)

var (
	modulePreloadTagRe  = regexp.MustCompile(`<link[^>]*rel="modulepreload"[^>]*>`)
	modulePreloadHrefRe = regexp.MustCompile(`href="([^"]*)"`)
)

// pagePreloads 返回某个前端入口的 modulepreload 链接，统一挂在 /static/dist 下。
// 读不到构建 HTML 时返回 nil，模板 range 自然不输出任何内容，不影响页面渲染。
func pagePreloads(entryHTML string) []string {
	return modulePreloads(webui.StaticFS, entryHTML)
}

// modulePreloads 从 Vite 构建产出的入口 HTML 中提取 modulepreload 路径。
//
// 为什么读 HTML 而不是 .vite/manifest.json：清单位于点号目录下，
// //go:embed static/* 不嵌入点号开头的目录，而运行时静态资源全部来自内嵌
// 文件系统，生产环境根本读不到清单。入口 HTML 本来就在嵌入范围内，
// 且是当前构建的真实产物，与清单携带同一组依赖信息。
// fsys 作为参数传入是为了让测试能构造任意清单形态，生产固定传 webui.StaticFS。
func modulePreloads(fsys fs.FS, entryHTML string) []string {
	data, err := fs.ReadFile(fsys, entryHTML)
	if err != nil {
		return nil
	}
	var preloads []string
	seen := make(map[string]struct{})
	for _, tag := range modulePreloadTagRe.FindAll(data, -1) {
		m := modulePreloadHrefRe.FindSubmatch(tag)
		if m == nil {
			continue
		}
		href := normalizePreloadHref(string(m[1]))
		if href == "" {
			continue
		}
		if _, ok := seen[href]; ok {
			continue
		}
		seen[href] = struct{}{}
		preloads = append(preloads, href)
	}
	return preloads
}

// normalizePreloadHref 只接受站内根路径，并补上静态资源的挂载前缀。
// Vite 产物里的 href 以站点根为 base（如 /chunks/x.js），
// 而 Go 服务把整个 dist 挂在 /static/dist 下。
// 拒绝协议相对地址、路径穿越、反斜杠以及查询/片段：
// 它们都不是构建产物的合法形态，放行只会扩大注入面（CSP 为 script-src 'self'）。
func normalizePreloadHref(href string) string {
	if !strings.HasPrefix(href, "/") || strings.HasPrefix(href, "//") {
		return ""
	}
	if strings.Contains(href, "..") || strings.ContainsAny(href, `\?#`) {
		return ""
	}
	return "/static/dist" + href
}

// registerWebUIRoutes 注册WebUI路由
func (app *App) registerWebUIRoutes(router *gin.Engine) {
	// 1. 独立的登录页面路由 (公开访问)
	router.GET("/login", func(c *gin.Context) {
		c.HTML(http.StatusOK, "login.html", gin.H{
			"configPath": app.configPath,
			"Preloads":   pagePreloads(distLoginHTML),
		})
	})

	// 初始化页要求已登录会话：未登录者重定向到登录页，
	// 避免匿名用户看到初始化表单。提交动作另有 POST /api/auth/setup 守门。
	router.GET("/setup", app.setupPageHandler())

	// 2. 受保护的管理面板路由组 (必须鉴权)
	protectedPages := router.Group("/")
	protectedPages.Use(app.pageAuthMiddleware())
	{
		// 只有合法用户才能请求到 admin.html 的网页源码
		protectedPages.GET(AdminPath, func(c *gin.Context) {
			c.HTML(http.StatusOK, "admin.html", gin.H{
				"configPath": app.configPath,
				"Preloads":   pagePreloads(distAppHTML),
			})
		})
	}
}

// setupPageHandler 渲染初始化页，要求已登录会话。
// 抽成独立方法是为了能被单测直接挂到测试路由上。
// 这里没有复用 pageAuthMiddleware：它一律 302，而本页需要区分
// 「凭据未加载」与「未登录」两种情况，前者给出可操作的提示。
func (app *App) setupPageHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		a := app.currentAuth()
		if a == nil {
			c.String(http.StatusServiceUnavailable,
				"凭据未加载：请检查 auth.json，或删除它后重启以重新生成初始账号")
			return
		}
		cookie, err := c.Cookie(SessionCookieName)
		if err != nil {
			c.Redirect(http.StatusFound, "/login")
			return
		}
		if _, ok := a.VerifySession(cookie); !ok {
			c.Redirect(http.StatusFound, "/login")
			return
		}
		c.HTML(http.StatusOK, "setup.html", gin.H{
			"configPath": app.configPath,
			"Preloads":   pagePreloads(distSetupHTML),
		})
	}
}

// pageAuthMiddleware 给 HTML 页面用的鉴权：只认会话 Cookie。
//
// api-key 不再是网页凭据——它是机器凭据，会写进订阅产物、出现在客户端 URL 里。
// 允许它登录面板等于让任何拿到订阅文件的人接管管理后台。
func (app *App) pageAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		a := app.currentAuth()
		if a == nil {
			c.String(http.StatusServiceUnavailable,
				"凭据未加载：请检查 auth.json，或删除它后重启以重新生成初始账号")
			c.Abort()
			return
		}

		cookie, err := c.Cookie(SessionCookieName)
		if err == nil {
			if _, ok := a.VerifySession(cookie); ok {
				c.Next()
				return
			}
		}

		target := c.Request.URL.Path
		if c.Request.URL.RawQuery != "" {
			target += "?" + c.Request.URL.RawQuery
		}
		redirectURL := "/login"
		if target != "" && target != "/" && target != "/login" {
			redirectURL += "?redirect=" + url.QueryEscape(target)
		}
		c.Redirect(http.StatusFound, redirectURL)
		c.Abort()
	}
}

// registerPublicRoutes 注册 主题/分析报告/版本号等 公共路由
func (app *App) registerPublicRoutes(router *gin.Engine) {
	router.GET(AdminPath+"/version", app.getOriginVersion)

	// 主题 API：读接口无需鉴权（前端首次渲染就要用）；
	// 写接口需要会话或 api-key —— 此前 POST /admin/theme 完全裸奔，
	// 任何能访问服务的人都能改所有访问者看到的主题。
	router.OPTIONS(AdminPath+"/theme", func(c *gin.Context) {
		corsWails(c)
		c.Status(http.StatusNoContent)
	})
	router.GET(AdminPath+"/theme", func(c *gin.Context) {
		corsWails(c)
		app.getTheme(c)
	})
	router.POST(AdminPath+"/theme", app.authMiddleware(), func(c *gin.Context) {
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
	api.Use(bodyLimitMiddleware(defaultAPIBodyBytes))
	{
		// 配置含脱敏后的密钥结构，响应不得被中间缓存留存。
		api.GET("/config", noStoreMiddleware(), app.getConfig)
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
		// 组列表含订阅源与本地内容摘要，响应不得被中间缓存留存。
		// 只给本路由挂 no-store，不改变 /api 其余路由的缓存语义。
		api.GET("/groups", noStoreMiddleware(), app.getGroupsHandler)
		// 每组节点统计与每条订阅链接对照：只读各组 nodes-view.json 的轻量汇总。
		api.GET("/groups/stats", noStoreMiddleware(), app.getGroupStats)
		// R5：POST /api/groups 已移出本 4MB 组，见下方独立 10MB 组。
		// 组内叠加 bodyLimitMiddleware 是双层 Reader 取小者（实际仍 4MB），嵌套假绿。
		api.POST("/groups/:name/check", app.triggerGroupCheckHandler)
		api.POST("/groups/toggle", app.toggleGroupHandler)
		api.POST("/notify/test", app.notifyTestHandler)

		// 分享管理：列表与统计含分享码与访客统计，同样 no-store。
		api.GET("/shares", noStoreMiddleware(), app.listSharesHandler)
		api.POST("/shares", app.createShareHandler)
		api.POST("/shares/toggle", app.toggleShareHandler)
		api.POST("/shares/delete", app.deleteShareHandler)
		api.GET("/shares/stats", noStoreMiddleware(), app.shareStatsHandler)

	}
	// R5：POST /api/groups 独立组（10MB = 8MB 本地内容 + JSON 转义余量）。
	// 必须移出 4MB api 组：组内叠加第二层 MaxBytesReader 取小者，嵌套假绿（复验）。
	// 中间件与 api 组逐项对齐：authMiddleware（会话/api-key）+ bodyLimit(10MB)，无其它。
	groupsSave := router.Group("/api/groups")
	groupsSave.Use(app.authMiddleware())
	groupsSave.Use(bodyLimitMiddleware(groupsBodyBytes))
	groupsSave.Use(noStoreMiddleware())
	groupsSave.POST("", app.saveGroupsHandler)
	// 旧默认组（仅全局 sub-urls）的确认式窄迁移：静态路径，注册在 POST "" 之后，
	// 与 :name/check、toggle 共存；继承本组鉴权、10MB body limit 与 no-store。
	groupsSave.POST("/migrate-legacy", app.migrateLegacyDefaultHandler)
	// r8appweb-3：预览响应含注入凭据后的渲染字节，单独小分组挂 no-store，
	// 不给整/api 组一刀切。鉴权仍走 api 组的 authMiddleware + bodyLimit
	// 由独立分组不自动继承（Group.Use 只挂本组），这里补上同等两件套。
	preview := router.Group("/api/groups/preview")
	preview.Use(app.authMiddleware())
	preview.Use(bodyLimitMiddleware(groupsBodyBytes))
	preview.Use(noStoreMiddleware())
	preview.POST("", app.previewGroupHandler)
}

// authMiddleware 保护 /api 下的业务接口。
//
// 接受两种凭据：
//   - 会话 Cookie：网页 Ajax 用
//   - X-API-Key：脚本与外部工具用
//
// 不再接受 scp_api_key 形式的 api-key Cookie，也不接受查询参数——
// 那会让"用订阅凭据访问管理接口"成为可能。
// sameOriginRequest 校验「浏览器发起的写请求」是否来自本站页面。
//
// 会话 Cookie 是 SameSite=Lax：跨站 POST 本就不带 Cookie，这层是纵深防御。
// 它补的是 Lax 不隔离的场景：同一站点的子域（evil.example.com 对
// panel.example.com 属 same-site）可以发 text/plain 的简单 POST，
// 而 ShouldBindJSON 并不检查 Content-Type。
//
// 判据：Origin 优先，缺失时看 Referer；两者都没有时放行 —— 那是 curl /
// 脚本等非浏览器客户端，不是 CSRF 载体。host 精确比较且大小写不敏感，
// scheme 不参与比较。X-Forwarded-Host 也作为可接受目标：反代未改写 Host
// 时浏览器看到的仍是外部域名，而该头由反代写入，浏览器端无法伪造。
func sameOriginRequest(c *gin.Context) bool {
	switch c.Request.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return true
	}
	origin := c.GetHeader("Origin")
	if origin == "" {
		origin = c.GetHeader("Referer")
	}
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		// "null" Origin（沙箱 iframe / data: 页面）没有 host，一律拒绝。
		return false
	}
	candidates := []string{c.Request.Host}
	if xfh := strings.TrimSpace(c.GetHeader("X-Forwarded-Host")); xfh != "" {
		candidates = append(candidates, xfh)
	}
	for _, h := range candidates {
		if h != "" && strings.EqualFold(u.Host, h) {
			return true
		}
	}
	return false
}

// rejectAPIKeyThrottled 是 api-key/Bearer 猜测退避的统一 429 响应。
func rejectAPIKeyThrottled(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
		"error": "凭据尝试次数过多，请稍后再试",
	})
}

func (app *App) authMiddleware() gin.HandlerFunc {
	// APPWEB-16：错误的 api-key/Bearer 此前可无限在线猜测（无计数、无退避）。
	// 每个中间件实例一份记录表：随路由注册创建，测试各自建路由器时天然隔离，
	// 不会像包级变量那样在用例之间累积失败计数。语义复用 loginThrottle
	// （阈值、窗口、冷却、表满失败关闭）。
	throttle := &loginThrottle{entries: make(map[string]*loginThrottleEntry)}
	return func(c *gin.Context) {
		if a := app.currentAuth(); a != nil {
			if cookie, err := c.Cookie(SessionCookieName); err == nil {
				if _, ok := a.VerifySession(cookie); ok {
					// APPWEB-6：Cookie 鉴权的写请求额外做同源校验。
					if !sameOriginRequest(c) {
						c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "跨站请求被拒绝"})
						return
					}
					c.Next()
					return
				}
			}
		}

		// 快照访问器保证永远有配置：尚未加载时是零值配置，api-key 为空。
		apiKey := config.Current().APIKey
		// 凭据来源与 /group 保持同一口径：X-API-Key 或 Authorization: Bearer。
		// 改造前只认 X-API-Key，而 /group 认 Bearer，同一把 key 在两种入口
		// 表现不一致，脚本作者反复踩坑。解析走 extractBearerToken 后两处共用。
		key := c.GetHeader(APIAuthHeader)
		if key == "" {
			key = extractBearerToken(c.GetHeader("Authorization"))
		}
		source := getClientIP(c)
		// 没带凭据不是「猜测」：匿名探测不进入退避，否则任何人换着花样发空请求
		// 就能把某个来源打进封禁（借刀封人）。只有真的提交了凭据才计数。
		if key != "" && !throttle.allow(source, time.Now()) {
			rejectAPIKeyThrottled(c)
			return
		}
		if key != "" && apiKey != "" &&
			subtle.ConstantTimeCompare([]byte(key), []byte(apiKey)) == 1 {
			throttle.success(source)
			c.Next()
			return
		}
		if key != "" && !throttle.fail(source, time.Now()) {
			// 记录表已满且清不出空间：失败关闭，与登录同一策略。
			rejectAPIKeyThrottled(c)
			return
		}

		// 明确拒绝订阅凭据：订阅 token 会写进每一份发出去的订阅产物，
		// 若它也能通过本中间件，「拿到订阅链接 = 拿到配置写权限」就又成立了。
		// 只有用户显式把 api-key 与 subscription-key 设成同一个值时才不触发，
		// 因为这属于用户自己的选择，不再强行拆分。
		//
		// appweb-6：拒绝分支的文案与通用 401 统一（见下方 Abort），
		// 不再单列一句点名「订阅凭据」。细分的提示等于凭据类型 oracle：
		// 攻击者拿疑似订阅钥打 /api，看回文案是「订阅凭据不能用」
		// 还是通用无效，即可区分「这是把真的订阅钥」与「随便编的串」；
		// 订阅端 gateway.go 同理已统一。状态码两边本就同为 401，
		// 这里只收文案，拒绝逻辑（IsSubscriptionOnlyKey 拦截）不变。
		if config.IsSubscriptionOnlyKey(key) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "未登录或凭据无效"})
			return
		}

		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "未登录或凭据无效"})
	}
}

// extractBearerToken 从 Authorization 头中取出 Bearer 令牌。
// 前缀大小写不敏感（RFC 7235 规定 scheme 不区分大小写），
// 没有 Bearer 前缀时返回空串。
func extractBearerToken(authHeader string) string {
	const prefix = "bearer "
	if len(authHeader) <= len(prefix) {
		return ""
	}
	if !strings.EqualFold(authHeader[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(authHeader[len(prefix):])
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

// normalizeListenAddr 归一化监听地址：裸端口补前导冒号，host:port 保留主机；
// 端口缺失或越界时只回落端口（DefaultPort 的端口号），绝不丢弃主机。
func normalizeListenAddr(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultPort
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 65535 {
		return ":" + s
	}
	if host, port, err := net.SplitHostPort(s); err == nil {
		if n, perr := strconv.Atoi(port); perr == nil && n > 0 && n <= 65535 {
			return net.JoinHostPort(host, port)
		}
		// 端口非法（缺失/越界/非数字）但主机可解析：只回落端口，保留主机。
		// 整体丢弃 host 会退化成 0.0.0.0:8199，把「只监听回环」的意图
		// 变成内网可达；host 为空时 JoinHostPort 自然给出 ":8199"。
		return net.JoinHostPort(host, strings.TrimPrefix(DefaultPort, ":"))
	}
	// 裸主机（无端口）：SplitHostPort 对 127.0.0.1、localhost、::1、[::1]
	// 一律报错。直接回落 DefaultPort 会把「只监听回环」变成 0.0.0.0，
	// 与本函数「绝不丢弃主机」的约定矛盾。先剥方括号按 IP 识别，
	// 再按「无冒号即裸主机名」处理；只有真正无法识别的串才回落默认值。
	bareHost := strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	portNum := strings.TrimPrefix(DefaultPort, ":")
	if ip := net.ParseIP(bareHost); ip != nil {
		return net.JoinHostPort(ip.String(), portNum)
	}
	if !strings.Contains(s, ":") {
		return net.JoinHostPort(s, portNum)
	}
	// 多冒号等无法识别的形态，维持原有默认监听地址。
	return DefaultPort
}

// displayHostPort 把监听地址拆成适合展示的「主机、端口」两段。
//
// listenAddr 可能带主机（127.0.0.1:8199、0.0.0.0:8199、[::]:8199）。
// 直接 strings.TrimPrefix(addr, ":") 再拼 "http://localhost:" 会得到
// http://localhost:127.0.0.1:8199 这种非法地址。这里统一拆分：
// 绑定通配地址（空主机 / 0.0.0.0 / ::）时展示 localhost（本机访问的真实入口），
// 其余保留真实主机 —— 只监听回环时把它改写成 localhost 反而掩盖了绑定范围。
func displayHostPort(addr string) (host, port string) {
	host, port, err := net.SplitHostPort(normalizeListenAddr(addr))
	if err != nil {
		return "localhost", config.ListenPortNumber(addr)
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "localhost"
	}
	return host, port
}

// API 处理方法

// currentConfig 返回当前全局配置；尚未加载时返回零值配置。
//
// APPWEB-13：请求路径上多处直接解引用全局配置，配置未加载时
// 会 panic（gin Recovery 只把它变成 500，且丢掉具体位置）。生产装配先加载
// 配置再监听，正常请求不会走到零值分支；但测试与早期装配可能遇到 nil。
// 零值语义就是「没有配置」：空分享密码 → 分享关闭，空组列表 → 空结果，
// 空监听端口 → 默认端口，全部是安全且可解释的降级。
// 只读调用点用它；需要区分配置未加载并返回 503 的地方仍显式判 nil。
func currentConfig() *config.Config {
	if config.Current() != nil {
		return config.Current()
	}
	return &config.Config{}
}

// getConfig 获取配置
func (app *App) getConfig(c *gin.Context) {
	configData, err := os.ReadFile(app.configPath)
	if err != nil {
		// APPWEB-10：对外只回固定文案；路径与系统错误细节只进日志。
		slog.Error("读取配置文件失败", "path", app.configPath, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取配置文件失败"})
		return
	}
	// 【安全修复 2026-11-10】响应脱敏：配置内 secrets（api-key/github-token/各类密码）不再明文下发。
	// 前端管理页仍可读配置结构，但敏感值替换为占位符，避免「持 key 即读全站秘密」。
	//
	// sub_store_path 曾在此一并下发，但 Sub-Store 已于 2026-11-25 整体移除，
	// 前端只声明了该字段类型、无任何消费，故一并删除（避免下发无意义的状态）。
	c.JSON(http.StatusOK, gin.H{
		"content": redactConfigSecrets(string(configData)),
	})
}

// maskSecret 对密钥做掩码：保留前后各 2 位，中间用 *** 代替（短密钥全掩码）。
func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	// 短密钥全掩码：10 字符的自动生成 key 若按「首尾各留 2」处理，
	// 会暴露 4/10 字符（ab***89），对暴力破解的削减小得可以忽略。
	// 12 是「留 2+2 后仍隐藏大半」的经验下限。
	if len(s) <= 12 {
		return "***"
	}
	return s[:2] + "***" + s[len(s)-2:]
}

// sensitiveConfigKeys 是需要脱敏（保存时需还原）的 YAML 键。
// 读取与写回共用这一份清单，避免两处各自维护而漂移。
//
// 维护要求：这里的每一项都必须与 config/config.go 的 `yaml:"..."` 标签逐字一致。
// 此前 s3 的访问凭据被写成 "s3-access-key"，而真实字段标签是 "s3-access-id"，
// 正则永远不命中，导致 S3 Access ID 以明文经 /api/config 下发；
// worker-token 与 mihomo-api-secret 两枚凭据则完全漏登记，同样明文暴露。
// 新增任何凭据类配置项时必须同步加进这份清单，并补 app/redact_test.go 的断言。
var sensitiveConfigKeys = []string{
	"api-key", "subscription-key", "github-token", "github-gist-id", "webdav-password",
	"webdav-username", "share-password", "s3-secret-key", "s3-access-id",
	"apprise-api-server", "callback-script", "mihomo-overwrite-url",
	"worker-token", "mihomo-api-secret",
	// 【修复 2026-11-30】补上 4 个 ISP 检测服务的第三方 API key。
	// config.yaml.example:378-390 明确要求填这些值，它们是真实付费凭据，
	// 但此前没登记在本清单 → getConfig 时原样明文下发给前端。
	// 这与 §30 修掉 s3-access-id 的动机完全同型，是同一条漏洞的未覆盖残留。
	"isp-check-api-key-ipapi", "isp-check-api-key-proxycheck",
	"isp-check-api-key-iplocate", "isp-check-api-key-ipdata",
}

// sensitiveConfigPatterns 是 sensitiveConfigKeys 的预编译形态：键清单只在
// 包初始化时编译一次。getConfig / updateConfig 每次调用都要遍历全部键，
// 且每个键要对整份配置扫描 2-3 遍，原先每轮现编译 18 条正则纯属重复劳动。
// 键名仍以 sensitiveConfigKeys 为唯一事实来源（config_keys_drift_test 守着它）。
var sensitiveConfigPatterns = func() []*regexp.Regexp {
	patterns := make([]*regexp.Regexp, 0, len(sensitiveConfigKeys))
	for _, k := range sensitiveConfigKeys {
		patterns = append(patterns, regexp.MustCompile(`(?m)^(\s*`+regexp.QuoteMeta(k)+`\s*:\s*)(.+)$`))
	}
	return patterns
}()

// redactedPlaceholder 是脱敏时写入的占位符。
const redactedPlaceholder = "***REDACTED***"

// redactConfigSecrets 对 YAML 配置文本中的敏感字段做占位替换（不破坏结构，仅掩码值）。
//
// 分两路：标量键走行级正则（sensitiveConfigKeys），
// 列表键走缩进扫描（listSensitiveKeys，见 config_redact_list.go）。
func redactConfigSecrets(content string) string {
	out := content
	for _, re := range sensitiveConfigPatterns {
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
	return redactListSecrets(out)
}

// restoreRedactedSecrets 把提交内容里的占位符换回磁盘上的真实值。
//
// getConfig 会把敏感值脱敏成占位符，前端保存时原样带回整份文本，
// 若不还原，占位符会被当成真实密钥写进磁盘（api-key 变成 ***REDACTED***，
// 且 YAML 解析直接失败）。这里逐键与磁盘现值对齐：内容未变的键沿用旧值，
// 用户改了明文的键则采用用户输入。
//
// 【修复 2026-12-04】原实现用 FindStringSubmatch 只取**第一处**磁盘值，
// 再由 ReplaceAllStringFunc 套到所有占位符上。同一标量键出现多次且值不同
// （最典型是多个组各自的 share-password）时，后几处会被静默改成第一处的值，
// UI 仍显示保存成功 —— 数据正确性缺陷。
//
// 现改为**按出现顺序成对还原**：磁盘值与提交值各自按顺序列出，逐个对齐；
// 无论该条是不是占位符都推进位置（用户改写的条目同样占用它的位置）。
// 若提交值与磁盘值数量不一致（用户增删了条目），无法判断哪个占位符对应
// 哪个磁盘值，整键放弃还原：占位符留给后续 YAML 预检拒绝，绝不静默错配。
//
// 列表键例外：它返回错误（见 restoreListSecrets）而不是静默保留占位符，
// 因为列表占位符带引号、是合法 YAML，预检兜不住。
func restoreRedactedSecrets(submitted, onDisk string) (string, error) {
	out := submitted
	for _, re := range sensitiveConfigPatterns {
		diskVals := collectScalarValues(onDisk, re)
		if len(diskVals) == 0 {
			continue
		}
		// 按位置配对的前提是两边条目数一致：少一条（删组）或多一条（新增组）
		// 都无法知道占位符该对应哪个磁盘值，错配会把 A 组的凭据写到 B 组。
		if len(re.FindAllStringIndex(out, -1)) != len(diskVals) {
			continue
		}

		idx := 0
		out = re.ReplaceAllStringFunc(out, func(line string) string {
			m := re.FindStringSubmatch(line)
			if len(m) != 3 {
				return line
			}
			// 先取磁盘值再推进，越界不推：非占位符也必须消耗一个位置，
			// 否则「磁盘 aa/bb/cc + 提交 占位/NEW/占位」的末处会错拿 bb。
			var v string
			paired := false
			if idx < len(diskVals) {
				v = diskVals[idx]
				idx++
				paired = true
			}
			// 比较时去掉引号：配置里常写 'value' 或 "value"，
			// 而占位符是裸文本。不脱引号会让带引号的占位符永远匹配不上，
			// 表现为「保存后占位符原样写进磁盘」。
			if strings.Trim(strings.TrimSpace(m[2]), `"'`) != redactedPlaceholder {
				return line // 用户填了新明文，按用户的来（位置已被占用）
			}
			if !paired {
				return line // 磁盘值不够，保留占位符（预检会拒，不会静默写坏）
			}
			return m[1] + v
		})
	}
	return restoreListSecrets(out, onDisk)
}

// collectScalarValues 按出现顺序取出某个标量键的所有真实值（去行尾注释）。
func collectScalarValues(content string, re *regexp.Regexp) []string {
	var vals []string
	for _, m := range re.FindAllStringSubmatch(content, -1) {
		if len(m) != 3 {
			continue
		}
		v := strings.TrimSpace(m[2])
		// 去掉行尾注释（`key: value # 说明`）。但引号内的 # 属值本身。
		if len(v) > 0 && v[0] != '\'' && v[0] != '"' {
			if p := strings.Index(v, " #"); p >= 0 {
				v = strings.TrimSpace(v[:p])
			}
		}
		if strings.Trim(v, `"'`) == redactedPlaceholder {
			continue // 磁盘上本来就是占位符（不该发生，防御）
		}
		vals = append(vals, v)
	}
	return vals
}

// updateConfig 更新配置
//
// 写盘前的五道闸（2026-11-26 加固，对应测试报告 H-1b / H-1c）：
//
//	① 请求体大小上限：避免超大体把内存撑爆
//	② content 不得为空 / 缺失：空文档是合法 YAML，会静默清空整份配置
//	③ 解析必须成功：非法 YAML 写进去后，下次启动 yaml.Unmarshal 失败、进程退出，
//	   且没有自动回滚，服务再也起不来
//	④ 保留写入前备份：给人工恢复留一条路
//	⑤ 原子替换 + 显式重载：要么旧内容要么新内容，且写入即生效
func (app *App) updateConfig(c *gin.Context) {
	// ① 限制请求体上限。配置文本正常在 20KB 量级，1MB 已经非常宽松。
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxConfigBodyBytes)

	var req struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		// MaxBytesReader 超限时返回的是 *http.MaxBytesError，单独给出可读提示
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{
				"error": fmt.Sprintf("配置内容过大，上限 %d 字节", maxConfigBodyBytes),
			})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的请求格式"})
		slog.Error("配置更新失败，请求格式错误", "error", err)
		return
	}

	// ② 空内容是合法 YAML，解析不会报错，但会把整份配置写成 0 字节。
	//    必须在这里拦，不能指望后面的解析。
	if strings.TrimSpace(req.Content) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "配置内容为空，已拒绝写入"})
		slog.Warn("配置更新被拒绝：内容为空")
		return
	}

	// ③ 还原脱敏占位符：前端读到的是掩码文本，保存时会原样带回整份内容，
	//    直接用掩码解析会因 ***REDACTED*** 不是合法标量而失败，也会把假密钥写进磁盘。
	// ③-⑤ 整段「读-还原-校验-备份-写盘」在 configWriteMu 内串行：
	// 读回磁盘做脱敏还原，写盘又是整份替换，两步之间若有另一个写者
	// 插进来，两边都拿各自读到的原文当底稿，后写者静默覆盖先写者。
	// 锁只包这段读改写，重载（走 reloading CAS）在释放锁之后执行，
	// 与回滚用的 loadConfig 也不嵌套持锁，避免两把锁顺序不一致死锁。
	var writeErr error
	var writeIsYAML, writeIsReject bool
	_ = app.withConfigWrite(func() error {
		onDisk, readErr := os.ReadFile(app.configPath)
		if readErr != nil {
			writeErr = fmt.Errorf("读取现有配置失败: %w", readErr)
			return writeErr
		}
		content, restoreErr := restoreRedactedSecrets(req.Content, string(onDisk))
		if restoreErr != nil {
			// 列表敏感键条目数不一致：占位符带引号是合法 YAML，预检兜不住，
			// 必须在这里显式拒绝，绝不把字面占位符写进磁盘。
			writeErr = restoreErr
			writeIsReject = true
			return restoreErr
		}

		// ④ 解析校验。与 loadConfig 用同一套默认值打底，保证「先校验后落盘」，
		//    不会出现写进去能过、启动时读不出来的情况。
		probe := *config.OriginDefaultConfig
		if err := yaml.Unmarshal([]byte(content), &probe); err != nil {
			writeErr = err
			writeIsYAML = true
			return err
		}

		// ④-空文档闸：注释、空白、`{}`、`null` 都是合法 YAML，但顶层键为空。
		// 放行会把整份配置覆盖成空文档：重载后组列表清空、凭据重新生成，
		// 响应却是 200。必须在写盘前拦住；解析进 map 失败同样是 400（不是 500）。
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
			writeErr = err
			writeIsYAML = true
			return err
		}
		if len(doc) == 0 {
			writeErr = errors.New("配置内容为空（只有注释、空白或空文档），已拒绝写入")
			writeIsReject = true
			return writeErr
		}

		// ④a share-password 强度校验（APPWEB-3）：非空具体值须 ≥12 位，存量弱密码经保存拦截。
		// probe.SharePassword 已由 restoreRedactedSecrets 还原：占位符原样带回时还原成磁盘值，
		// 故磁盘本就是弱密码时同样会被拦——这是有意收紧，文案须点明至少 12 位。
		if pw := strings.TrimSpace(probe.SharePassword); pw != "" && len([]rune(pw)) < 12 {
			writeErr = fmt.Errorf("share-password 长度不足：至少需要 12 位（当前仅 %d 位），请修改后重新保存", len([]rune(pw)))
			writeIsReject = true
			return writeErr
		}

		// ④b 组配置校验：与 saveGroupsHandler 共用 validateGroupEntries
		// （组名、大小写不敏感判重、Windows 保留名、订阅来源、URL scheme、
		// 本地内容、规则预设）。此前这里只查 URL/本地内容/预设，组名完全
		// 没校验：经整份配置保存可写入 "../x" 或大小写重复的组名，
		// 落盘后 output/groups/<name>/ 与分享联动都会指向错误目录。
		if msg := validateGroupEntries(probe.Groups); msg != "" {
			writeErr = errors.New(msg)
			writeIsReject = true
			return writeErr
		}

		// ④c public-url 只允许根路径（save-converter-07 裁决）：
		// provider 直链、分享与导出链接都锚定 /group/，带路径前缀时若反代
		// 不剥前缀必 401；剥不剥取决于部署形态，显式拒绝比运行期静默失效清晰。
		// 空值合法（表示未配置、按请求推导），由 ValidatePublicBaseURL 自身放行。
		if err := config.ValidatePublicBaseURL(probe.PublicURL); err != nil {
			writeErr = err
			writeIsReject = true
			return err
		}

		// ④d 全局枚举校验：与 subctl validate/set 共用 config.ValidateGlobalEnums。
		// 未知值若放行，运行期会被静默过滤或回落默认（全局 name-blocks/isp-mode/
		// progress-mode/platforms 均有消费点）；在写盘前 400。
		if problems := config.ValidateGlobalEnums(probe); len(problems) > 0 {
			writeErr = errors.New(problems[0])
			writeIsReject = true
			return writeErr
		}

		// ④e 监听端口与无分组时全局订阅来源：与 subctl collectProblems 同口径。
		// 省略 listen-port 时 probe 保留默认 :8199；显式空/非法值在运行期会静默回落
		// 或跳过 HTTP（subctl 与 GUI 已拒绝），保存前拦下。
		if _, err := config.ParseListenPort(probe.ListenPort); err != nil {
			writeErr = err
			writeIsReject = true
			return writeErr
		}
		// 仅当没有 groups 时全局 sub-urls / sub-urls-remote 才会被 default 组使用；
		// 有 groups 时与 subctl 一致不校验已忽略字段。不搬「至少一个来源」总量闸：
		// WebUI 允许保存空 groups 的未完成配置。URL 文案经 app 现有脱敏，避免回显 token。
		if len(probe.Groups) == 0 {
			validateSources := func(field string, urls []string) error {
				for _, u := range urls {
					if err := config.ValidateSubURL(strings.TrimSpace(u)); err != nil {
						return fmt.Errorf("全局 %s 不合法 %s: %s", field, redactPreviewURL(u), redactPreviewErrText(err.Error()))
					}
				}
				return nil
			}
			if err := validateSources("sub-urls", probe.SubUrls); err != nil {
				writeErr = err
				writeIsReject = true
				return writeErr
			}
			if err := validateSources("sub-urls-remote", probe.SubUrlsRemote); err != nil {
				writeErr = err
				writeIsReject = true
				return writeErr
			}
		}

		// ⑤ 备份 → 原子替换。备份失败不阻断（可能是只读目录），但要留日志。
		if bakPath, err := backupConfigFile(app.configPath); err != nil {
			slog.Warn("配置写入前备份失败，继续写入", "err", err)
		} else if bakPath != "" {
			slog.Info("配置已备份", "path", bakPath)
		}
		if err := writeFileAtomic(app.configPath, []byte(content), 0o600); err != nil {
			writeErr = err
			return err
		}
		writeErr = nil
		return nil
	})
	if writeErr != nil {
		msg := writeErr.Error()
		switch {
		case writeIsYAML:
			// APPWEB-10：解析器原文只进日志，响应给固定文案。
			c.JSON(http.StatusBadRequest, gin.H{"error": "YAML 格式或解析错误"})
			slog.Error("配置更新失败，YAML格式或解析错误", "error", writeErr)
		case writeIsReject:
			// 校验类错误（密码强度、URL、规则预设、脱敏条目数）是给用户看的，
			// 保留具体文案。
			c.JSON(http.StatusBadRequest, gin.H{"error": msg})
			slog.Warn("配置更新被拒绝", "error", msg)
		case strings.HasPrefix(msg, "读取现有配置失败"):
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取现有配置失败"})
			slog.Error("配置更新失败，读取现有配置失败", "err", writeErr)
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存配置文件失败"})
			slog.Error("配置写入失败", "err", writeErr)
		}
		return
	}

	// 锁外显式重载（走 reloading CAS）。此前这里不调用 loadConfig，
	// 改动只能靠 3 秒轮询生效；若此时正在检测，还会被记成 pendingReload
	// 推迟到本轮结束，表现就是「保存成功但没生效」。
	//
	// appcore-6：必须用双返回值版。旧 reloadConfigAfterSave 只返 error，
	// pending（检测中/重载中延后）时上层会渲染成「已保存并生效」（假成功）。
	pending, rerr := app.ApplyConfigAfterSave()
	if rerr != nil {
		slog.Error("配置已写入但重载失败", "err", rerr)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "配置已写入磁盘，但重新加载失败，请重启服务: " + rerr.Error(),
		})
		return
	}

	message := "配置已保存"
	if pending {
		message = "配置已保存，本轮检测结束后生效"
	}
	c.JSON(http.StatusOK, gin.H{"message": message, "pending": pending})
}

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
// getNodesView 返回某组的节点明细（含 alive / skipped / slow 三种状态）。
//
// 数据源是检测时落盘的 groups/<name>/nodes-view.json（save 层生成，
// 只含展示字段、不含任何凭据）。前端「节点明细」区块用它渲染表格。
//
// 无 group 参数时返回「全部组」的合并视图：读所有组的 nodes-view.json 拼起来。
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

	c.JSON(http.StatusOK, gin.H{
		"checking":       app.checking.Load(),
		"fetching":       check.Fetching.Load(),
		"stepName":       check.CurrentStepName.Load(),
		"proxyCount":     check.ProxyCount.Load(),
		"processed":      check.Processed.Load(),
		"available":      check.Available.Load(),
		"progress":       check.Progress.Load(),
		"forceClose":     check.ForceClose.Load(),
		"successlimited": check.Successlimited.Load(),
		"processResults": check.ProcessResults.Load(),
		"lastCheck":      lastCheck,
		"eta":            check.ETASeconds.Load(), // -1=计算中, 0=完成, >0=剩余秒

		"singboxExtra":  singboxExtraVersion(),
		"singboxLatest": singboxLatestVersion(),
	})
}

func (app *App) triggerCheckHandler(c *gin.Context) {
	if err := app.TriggerCheck(); err != nil {
		if errors.Is(err, errAppShuttingDown) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusConflict, gin.H{"error": "已有检测正在进行，未重复触发"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已触发检测"})
}

func (app *App) forceCloseHandler(c *gin.Context) {
	check.ForceClose.Store(true)
	c.JSON(http.StatusOK, gin.H{"message": "已强制关闭"})
}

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
		// 【修复 2026-12-12】读失败只上报，绝不删除。
		//
		// 读失败的种类里既有「文件真损坏」，也有「日志被轮转占用」「单行超长」
		// 这类瞬时可恢复情况；而前端（MonitorView）每 2000ms 轮询一次本接口，
		// 一旦触发就是每 2 秒删一次日志。更糟的是 Unix 上 slog 仍持有被删除
		// inode 的 fd，后续日志全写进已 unlink 的文件 —— 界面永远显示空。
		slog.Warn("读取日志失败，保留原文件以供排查", "path", logPath, "error", err)
		msg := fmt.Sprintf("[日志读取失败，原文件已保留: %v]", err)
		if len(lines) > 0 {
			c.JSON(http.StatusOK, gin.H{"logs": append(lines, msg)})
			return
		}
		c.JSON(http.StatusOK, gin.H{"logs": []string{msg}})
		return
	}

	if len(lines) == 0 {
		c.JSON(http.StatusOK, gin.H{"logs": []string{"[日志为空]"}})
		return
	}

	c.JSON(http.StatusOK, gin.H{"logs": lines})
}

// AnalysisReportPath 返回分析报告路径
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
		realPath, ok := resolveGroupFile(saver.OutputPath, name, "nodes-view.json")
		if !ok {
			return nil, false
		}
		data, err := os.ReadFile(realPath)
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
	for _, g := range config.EffectiveGroups(*currentConfig()) {
		// 组名直接参与路径拼接：非法名（如 ../escape）会让 filepath.Join
		// 清理到组目录之外，读到任意位置的 nodes-view.json。
		// 单组模式上面已有同一道闸，全部组模式必须同口径。
		if !groupNamePattern.MatchString(g.Name) {
			slog.Warn("跳过非法组名的节点视图", "组", g.Name)
			continue
		}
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
	c.HTML(http.StatusOK, "analysis.html", gin.H{
		"Preloads": pagePreloads(distAppHTML),
	})
}

// latestVersionString 原子读取 latestVersion，未设置时返回空串。
func (app *App) latestVersionString() string {
	if v, ok := app.latestVersion.Load().(string); ok {
		return v
	}
	return ""
}

// getVersion 获取版本
func (app *App) getVersion(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"version": app.version, "latest_version": app.latestVersionString()})
}

func (app *App) getOriginVersion(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"version": app.originVersion, "latest_version": app.latestVersionString()})
}

func (app *App) getSingboxVersions(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"latest": singboxLatestVersion(), "extra": singboxExtraVersion()})
}

// maxLogLineSize 是单行日志的长度上限（64KB）。超过即视为超长行：
// 读取时跳过该行但仍算成功（历史修复：曾把它当文件损坏，上层据此每 2 秒删一次日志）。
const maxLogLineSize = 64 * 1024

// ReadLastNLines 读取文件末尾最新的 n 行。
//
// 主路径从文件末尾按 64KB 块倒读，凑够 n 行立即停止。调用方 getLogs
// 每 2 秒轮询一次，日志单文件上限 10MB（lumberjack MaxSize），
// 原先从头逐行读完整份文件、每行分配一个 string，耗时只跟文件大小有关、
// 与 n 无关。
//
// 尾部含超长行（>64KB）时回退到全量顺序读：顺序路径「跳过超长行后再往前
// 补一行」的规则，只有在整份文件视角下才与旧行为逐字一致。
func ReadLastNLines(filePath string, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	lines, ok, err := readLastNLinesFromEnd(filePath, n)
	if err != nil {
		return nil, err
	}
	if ok {
		return lines, nil
	}
	return readAllLinesRing(filePath, n)
}

// readLastNLinesFromEnd 从文件末尾按 64KB 块倒读，凑够 n 行即停止。
// ok=false 表示尾部不足以判定（含超长行），需要调用方回退顺序读。
func readLastNLinesFromEnd(filePath string, n int) ([]string, bool, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()

	st, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	size := st.Size()
	if size == 0 {
		return []string{}, true, nil
	}

	// 最多需要读回 (n+1) 个行长度的尾部：n 行之外再多一个换行边界，
	// 用来证明取到的首行是完整行；超长行最坏占满一行，故按上限估算。
	maxTail := int64(n+1) * maxLogLineSize
	if maxTail > size {
		maxTail = size
	}
	chunk := int64(64 * 1024)
	if chunk > size {
		chunk = size
	}

	buf := make([]byte, chunk)
	if _, err := file.ReadAt(buf, size-chunk); err != nil && err != io.EOF {
		return nil, false, err
	}
	pos := size - chunk
	for {
		if lines, ok := tailCompleteLines(buf, n, pos == 0); ok {
			return lines, true, nil
		}
		if pos == 0 || int64(len(buf)) >= maxTail {
			return nil, false, nil
		}
		// 向前扩一块：容量翻倍（不超过 maxTail），旧内容挪到新缓冲尾部，
		// 摊还下来总共只复制两倍数据量。
		readSize := int64(len(buf))
		if readSize > pos {
			readSize = pos
		}
		if int64(len(buf))+readSize > maxTail {
			readSize = maxTail - int64(len(buf))
		}
		grown := make([]byte, int64(len(buf))+readSize)
		copy(grown[readSize:], buf)
		if _, err := file.ReadAt(grown[:readSize], pos-readSize); err != nil && err != io.EOF {
			return nil, false, err
		}
		pos -= readSize
		buf = grown
	}
}

// tailCompleteLines 从尾部字节里取最后 n 行。
// ok=false 表示行数还不够（需要继续往前读），或取到的行里有超长行
// （交给顺序读按既有规则跳过）。
func tailCompleteLines(data []byte, n int, atStart bool) ([]string, bool) {
	s := data
	// 末尾换行只是最后一行的终止符，先剥掉再按行切。
	if len(s) > 0 && s[len(s)-1] == '\n' {
		s = s[:len(s)-1]
	}
	parts := bytes.Split(s, []byte{'\n'})
	// segments 恰好 n 段且尚未到文件头时，首段可能只是某行的后半截，
	// 必须再往前读到下一个换行边界。
	if len(parts) < n || (len(parts) == n && !atStart) {
		return nil, false
	}
	out := make([]string, n)
	for i := range out {
		part := parts[len(parts)-n+i]
		// 顺序路径按「含换行的整行长度 > 64KB」判定超长，这里差一个换行字节，
		// 故用 >= 保守回退：边界情形一律交给顺序读，保证与旧行为逐字一致。
		if len(part) >= maxLogLineSize {
			return nil, false
		}
		out[i] = string(part)
	}
	return out, true
}

// readAllLinesRing 是全量顺序读实现（ReadLastNLines 的回退路径）：
// 逐行读完整个文件，用环形缓冲只保留最后 n 行。
func readAllLinesRing(filePath string, n int) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	reader := bufio.NewReader(file)

	ring := make([]string, n)
	count := 0
	var scanErr error

	for {
		line, err := reader.ReadString('\n')

		if len(line) > maxLogLineSize {
			// 【修复 2026-12-12】超长行是可恢复情况，**不置 scanErr**。
			//
			// 一条日志带了整段响应体/配置片段就会超过 64KB，而调用方（getLogs）
			// 把任何 error 都当成「文件损坏」并删除整份日志 —— 前端每 2 秒轮询，
			// 于是每 2 秒删一次。这里只跳过该行并记一条 Debug，读取本身仍然成功。
			slog.Debug("日志中有超长行，已跳过", "path", filePath, "bytes", len(line))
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
		if report.CheckInfo.CheckSuccessLimit > 0 && currentConfig().SuccessLimit == 0 {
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
// proxyCheckHandler 测试代理连通性。
//
// 安全约束：不接受指向内网/回环的地址。
// 该端点只凭 api-key 即可调用，而 api-key 明文写在订阅产物里，
// 任何订阅使用者都持有它。若不拦截内网地址，这个端点就成了
// 「拿订阅 = 拿内网端口扫描器」的原语。
func (app *App) proxyCheckHandler(c *gin.Context) {
	var req struct {
		Proxy string `json:"proxy"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		// APPWEB-10：不回显解析器内部错误原文。
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体解析失败"})
		return
	}

	proxyAddr := strings.TrimSpace(req.Proxy)
	if msg := rejectLocalTarget(proxyAddr); msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}

	result := utils.CheckProxy(proxyAddr)
	c.JSON(http.StatusOK, result)
}

// rejectLocalTarget 判断目标地址是否指向本机/内网，返回非空字符串表示应拒绝。
// 用于所有「由请求参数决定拨号目标」的接口。
func rejectLocalTarget(raw string) string {
	if raw == "" {
		return "地址不能为空"
	}
	host, _, err := net.SplitHostPort(raw)
	if err != nil {
		// 没有端口时按主机名处理
		host = raw
	}
	host = strings.Trim(host, "[]")

	// 逐项复用 utils.IsLocalURL 的判定口径（含 DNS 解析校验）
	if utils.IsLocalURL(host) {
		return "不允许对内网或本机地址发起探测: " + raw
	}
	return ""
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
	if currentConfig().AppriseAPIServer == "" {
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
		// APPWEB-10：固定文案，细节进日志。
		slog.Error("清理日志失败", "path", logPath, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "清理日志失败"})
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
//
// 安全约束与 proxyCheckHandler 一致：不接受指向内网/回环的地址。
// 该端点只凭 api-key 即可调用，而 api-key 明文写在订阅产物里，
// 任何订阅使用者都持有它。此前这个端点没有做本地目标校验，
// 于是它成了与 proxyCheckHandler 平行的一条内网探测原语——
// 同一份文件里一处防了、一处漏了，等于防护形同虚设。
func (app *App) checkGhProxyHandler(c *gin.Context) {
	var req struct {
		Proxy string `json:"proxy"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		// 不能吞掉解析错误：否则非法请求会带着空 Proxy 走到探测逻辑，
		// 表现为「探测失败」而不是「请求体不合法」，排查时误导方向。
		// APPWEB-10：对外固定文案，不回显解析器内部错误原文。
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体解析失败"})
		return
	}

	proxyAddr := strings.TrimSpace(req.Proxy)
	if msg := rejectLocalTarget(proxyAddr); msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}

	// 第二个参数传 true，代表这是来自前端 WebUI 的手动触发检测
	result := utils.FindBestGhProxy(proxyAddr, true)
	c.JSON(http.StatusOK, result)
}

// legacyDefaultInfo 是旧配置只写全局 sub-urls 时合成只读 default 组的只读事实。
// 它不进入 groups 数组，避免把隐式组当成可编辑的显式组保存或写盘。
type legacyDefaultInfo struct {
	Present bool   `json:"present"`
	Name    string `json:"name,omitempty"`
	Source  string `json:"source,omitempty"`
}

// getGroupsHandler 获取当前所有分组配置与端口信息
func (app *App) getGroupsHandler(c *gin.Context) {
	cfg := currentConfig()
	legacyDefault := legacyDefaultInfo{}
	if len(cfg.Groups) == 0 {
		if groups := config.EffectiveGroups(*cfg); len(groups) > 0 {
			legacyDefault = legacyDefaultInfo{Present: true, Name: groups[0].Name, Source: "sub-urls"}
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"groups":        cfg.Groups,
		"listenPort":    cfg.ListenPort,
		"legacyDefault": legacyDefault,
	})
}

// 组名参与文件路径（output/groups/<name>/），限制字符集防路径穿越。
// 包级变量供 gateway.go 的 /group/:name 路由共用。
var groupNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// windowsReservedNames 是 Windows 上的保留设备名（不区分大小写）。
//
// 这些名字即使字符合法，在 Windows 上也无法作为目录名创建：
// 建 output/groups/CON/ 会失败，且失败后很难用常规手段清理。
// 本项目发布 Windows 二进制（.goreleaser.yaml），因此必须显式排除。
var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// maxLocalContentBytes 与 proxy/parse 整体解析上限对齐：本地内容整段喂给
// 解析编排，超过上限后只能靠分块/行级兜底，保存时先拦给出明确原因。
const maxLocalContentBytes = 8 << 20

// validateLocalContent 校验组本地导入文本。空串合法（无本地来源）。
func validateLocalContent(content string) string {
	if len(content) > maxLocalContentBytes {
		return "本地内容超过 8MB 上限（请拆分多个组或改用远程订阅链接）"
	}
	return ""
}

// isValidSubURL 判断订阅源地址是否合法，直接复用 config.ValidateSubURL。
//
// 全仓只能有一套判据：保存、预检、迁移、运行期拉取、CLI 若各自实现，
// 会出现「保存拒绝 #tag / 运行期接受」「保存放行回环地址 / 运行期拒绝」
// 这类两端口径分裂。config.ValidateSubURL 是唯一出口，这里只保留
// 函数名与调用点（server.go 两处 + 预检）。
//
// 它放行：http/https 绝对地址（回环字面量除外）、
// /group/<组名>/<产物>.yaml 站内引用（可带 ?query/#fragment）。
// 其余一律拒绝，重点是 file:// 与回环地址。
func isValidSubURL(raw string) bool {
	return config.ValidateSubURL(raw) == nil
}

// validateGroupName 校验组名：字符集 + Windows 保留名。
// 返回空字符串表示通过，否则返回给用户看的错误原因。
func validateGroupName(name string) string {
	if name == "" {
		return "组名不能为空"
	}
	if !groupNamePattern.MatchString(name) {
		return "组名只能包含字母、数字、下划线、连字符: " + name
	}
	if windowsReservedNames[strings.ToUpper(name)] {
		return "组名不能使用 Windows 保留设备名: " + name
	}
	return ""
}

// validateGroupEntries 校验一份组列表的全部字段约束，两个保存入口共用。
//
// 覆盖：组名（字符集、Windows 保留名、大小写不敏感判重）、至少一个订阅
// 来源（URL 或本地内容）、订阅 URL 协议、本地内容大小、规则预设、
// name-blocks 块类型与组级 isp-mode 枚举。
// 组名必须由调用方先修剪：saveGroupsHandler 会落盘修剪值，所以它先修剪；
// updateConfig 原样写回用户文本，因此带首尾空白的组名应当被拒绝。
//
// 返回空字符串表示通过，否则是给用户看的错误原因。
func validateGroupEntries(groups []config.GroupConfig) string {
	seen := make(map[string]bool, len(groups))
	for i := range groups {
		g := groups[i]
		if msg := validateGroupName(g.Name); msg != "" {
			return msg
		}
		nameKey := strings.ToLower(g.Name)
		if seen[nameKey] {
			return "组名不能重复（大小写不敏感）: " + g.Name
		}
		seen[nameKey] = true

		if len(g.URLs) == 0 && strings.TrimSpace(g.LocalContent) == "" {
			return "组必须包含至少一个订阅来源（URL 或本地内容）: " + g.Name
		}
		for _, u := range g.URLs {
			if !isValidSubURL(u) {
				return "订阅 URL 必须以 http:// 或 https:// 开头，或以 /group/<组>/<产物>.yaml 系统内引用: " + u
			}
		}
		if msg := validateLocalContent(g.LocalContent); msg != "" {
			return msg
		}
		if !config.IsKnownRulePreset(g.RulePreset) {
			return "规则预设不合法: " + g.RulePreset + "（合法取值：" + strings.Join(config.KnownRulePresets(), "/") + "）"
		}
		// 未知块类型在运行期会被 NormalizeNameBlocks / EffectiveNameBlocks 静默丢弃，
		// 保存成功却少了块甚至退回旧命名；入口必须在这里拦住（与 subctl 同口径）。
		for _, b := range g.NameBlocks {
			if !config.IsKnownNameBlockType(b.Type) {
				return "组 " + g.Name + " name-blocks 未知类型: " + b.Type + "（合法值：" + strings.Join(config.KnownNameBlockTypes(), "/") + "）"
			}
		}
		if g.ISPMode != nil && !config.IsKnownISPMode(*g.ISPMode) {
			return "组 " + g.Name + " isp-mode 不合法: " + *g.ISPMode + "（合法值：" + strings.Join(config.KnownISPModes(), "/") + "）"
		}
	}
	return ""
}

// saveGroupsHandler 全量更新分组列表并保存到配置文件
func (app *App) saveGroupsHandler(c *gin.Context) {
	var req struct {
		Groups []config.GroupConfig `json:"groups"`
		// Renames 是前端显式声明的组名变更清单。
		// 后端不自行推断「谁改成了谁」：删 A 加 B 与 A 改名为 B 在数据上同形，
		// 猜错会把 A 的默认分享链接改挂到无关的 B 上。
		Renames []GroupRename `json:"renames"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		if respondMaxBytesError(c, err, groupsBodyBytes) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误: " + err.Error()})
		return
	}

	// 【修复 2026-12-12】空列表一律拒绝。
	// 前端已拦截，但后端必须兜住：请求体不合法时 groups 会是 nil，后续
	// replaceTopLevelSection 会把整个 groups 段覆盖成空 —— 所有组与全部默认
	// 分享链接一起消失（前端兜底不能替服务端守数据）。
	if len(req.Groups) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "至少需要保留一个分组，空的分组列表会清空全部分组配置"})
		return
	}

	// 组配置统一校验（与 updateConfig 共用同一实现）：
	// 组名（字符集、Windows 保留名、大小写不敏感判重）、
	// 至少一个订阅来源、订阅 URL 协议、本地内容、规则预设。
	//
	// 【APPWEB-14】先修剪组名再校验并写回：此前副本 range 从不写回，
	// 落盘原值、分享联动用修剪值、toggle 精确匹配三处错位。
	for i := range req.Groups {
		req.Groups[i].Name = strings.TrimSpace(req.Groups[i].Name)
	}
	if msg := validateGroupEntries(req.Groups); msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}

	// 读取现有 yaml
	// 整段「读-改-写」在 configWriteMu 内串行，与 updateConfig /
	// toggleGroupHandler 共用同一把锁：两边底稿都是整份原文，
	// 无锁时后写者静默覆盖先写者的分组改动。
	// loadConfig 回滚与 ApplyConfigAfterSave 都在释放锁之后执行，
	// 不与 configWriteMu 嵌套，避免两把锁顺序不一致死锁。
	var saveErr error
	var saveStage string
	var saveErrMsg string
	_ = app.withConfigWrite(func() error {
		data, err := os.ReadFile(app.configPath)
		if err != nil {
			saveStage = "read"
			saveErr = err
			return err
		}
		var origProbe map[string]interface{}
		if err := yaml.Unmarshal(data, &origProbe); err != nil {
			saveStage = "precheck"
			saveErr = err
			return err
		}
		block, merr := marshalGroupsBlock(req.Groups)
		if merr != nil {
			saveStage = "marshal"
			saveErr = merr
			return merr
		}
		out := []byte(replaceTopLevelSection(string(data), "groups", block))
		var probe map[string]interface{}
		if perr := yaml.Unmarshal(out, &probe); perr != nil {
			saveStage = "verify"
			saveErr = perr
			return perr
		}
		if bakPath, berr := backupConfigFile(app.configPath); berr != nil {
			slog.Warn("分组保存前备份失败，继续写入", "err", berr)
		} else if bakPath != "" {
			slog.Info("配置已备份", "path", bakPath)
		}
		if err := writeFileAtomic(app.configPath, out, 0o600); err != nil {
			saveStage = "write"
			saveErr = err
			return err
		}
		return nil
	})
	if saveErr != nil {
		// 回滚走带守卫入口：裸 loadConfig 绕 reloading CAS/checking 等待；
		// 抢不到 CAS 时 ApplyConfigAfterSave 内部置 pendingReload。
		if _, rerr := app.ApplyConfigAfterSave(); rerr != nil {
			slog.Error("分组保存失败回滚重载失败", "err", rerr)
		}
		// APPWEB-10：对外固定文案，saveErr 的细节只进上面的日志行。
		switch saveStage {
		case "read":
			slog.Error("分组保存失败，已回退内存到磁盘状态", "stage", saveStage, "error", saveErr)
			saveErrMsg = "读取配置文件失败"
		case "precheck":
			slog.Error("分组保存失败：磁盘配置已损坏，拒绝覆盖", "stage", saveStage, "error", saveErr)
			saveErrMsg = "配置文件当前无法解析，已拒绝覆盖以免丢失原始内容"
		case "marshal":
			slog.Error("分组保存失败，已回退内存到磁盘状态", "stage", saveStage, "error", saveErr)
			saveErrMsg = "序列化分组失败"
		case "verify":
			slog.Error("分组保存失败：生成的配置无法解析，已回退", "stage", saveStage, "error", saveErr)
			saveErrMsg = "生成的配置无法解析，已取消保存"
		default:
			slog.Error("分组保存失败，已回退内存到磁盘状态", "stage", saveStage, "error", saveErr)
			saveErrMsg = "写回配置文件失败"
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": saveErrMsg})
		return
	}

	pending, rerr := app.ApplyConfigAfterSave()
	if rerr != nil {
		slog.Error("分组配置已写入但重载失败", "err", rerr)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "配置已写入磁盘，但重新加载失败，请重启服务: " + rerr.Error(),
		})
		return
	}

	// 分享联动：改名迁移 → 剔除已删组的默认分享 → 为新组补齐默认分享。
	// 三步顺序不可换（注释见 ShareStore.SyncSharesWithGroups）。
	//
	// 组名取自本次提交而不是 groupNames()：pending 路径下内存配置还没换，
	// 读 groupNames() 拿到的是旧列表，新增组的默认分享就补不上。
	names := make([]string, 0, len(req.Groups))
	for _, g := range req.Groups {
		if n := strings.TrimSpace(g.Name); n != "" {
			names = append(names, n)
		}
	}
	if err := GetShareStore().SyncSharesWithGroups(names, req.Renames); err != nil {
		slog.Error("分享联动失败", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "分组配置已保存，但分享联动失败: " + err.Error()})
		return
	}

	message := "分组配置已保存并生效"
	if pending {
		message = "分组配置已保存，本轮检测结束后生效"
	}
	c.JSON(http.StatusOK, gin.H{
		"message": message,
		"groups":  req.Groups,
		"pending": pending,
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
	// APPWEB-14：入参名先 TrimSpace 再匹配，与 saveGroupsHandler 写回修剪值同口径。
	req.Name = strings.TrimSpace(req.Name)

	// 【修复 2026-12-12】绝不原地改全局配置：那是进程级共享结构，
	// loadConfig 整份替换且无锁，原地写就是 data race；内存态写盘后由
	// ApplyConfigAfterSave → loadConfig 从磁盘整体替换。
	// 【第 9 轮 r8frontviews-01】快照+翻转必须在锁内对已读盘 data 解析后做：
	// 锁外从内存拍整份 groups 再进锁整段 marshal，锁外快照与锁内读盘原文之间
	// 若另一写者先落盘，后写者会把先写者的改动整份盖掉（丢更新）。
	var togErr error
	var togStage, togMsg string
	found := false
	_ = app.withConfigWrite(func() error {
		// APPWEB-10：对外固定文案，togErr 的细节只进下方日志。
		data, err := os.ReadFile(app.configPath)
		if err != nil {
			togStage, togErr, togMsg = "read", err, "读取配置文件失败"
			return err
		}
		var origProbe map[string]interface{}
		if perr := yaml.Unmarshal(data, &origProbe); perr != nil {
			togStage, togErr, togMsg = "precheck", perr, "配置文件当前无法解析，已拒绝覆盖以免丢失原始内容"
			return perr
		}
		var diskCfg struct {
			Groups []config.GroupConfig `yaml:"groups"`
		}
		if perr := yaml.Unmarshal(data, &diskCfg); perr != nil {
			togStage, togErr, togMsg = "precheck", perr, "配置文件当前无法解析，已拒绝覆盖以免丢失原始内容"
			return perr
		}
		for i := range diskCfg.Groups {
			if diskCfg.Groups[i].Name == req.Name {
				v := req.Enabled
				diskCfg.Groups[i].Enabled = &v
				found = true
				break
			}
		}
		if !found {
			togStage, togMsg = "notfound", "未找到指定分组: "+req.Name
			return fmt.Errorf("group not found: %s", req.Name)
		}
		block, merr := marshalGroupsBlock(diskCfg.Groups)
		if merr != nil {
			togStage, togErr, togMsg = "marshal", merr, "序列化分组失败"
			return merr
		}
		out := []byte(replaceTopLevelSection(string(data), "groups", block))
		var probe map[string]interface{}
		if perr := yaml.Unmarshal(out, &probe); perr != nil {
			togStage, togErr, togMsg = "verify", perr, "生成的配置无法解析，已取消保存"
			return perr
		}
		if bakPath, berr := backupConfigFile(app.configPath); berr != nil {
			slog.Warn("分组启停前备份失败，继续写入", "err", berr)
		} else if bakPath != "" {
			slog.Info("配置已备份", "path", bakPath)
		}
		if err := writeFileAtomic(app.configPath, out, 0o600); err != nil {
			togStage, togErr, togMsg = "write", err, "写回配置文件失败"
			return err
		}
		return nil
	})
	// togErr 优先：磁盘损坏时组还没扫到就失败，必须回 500 而非误报 404。
	if togErr != nil {
		// 回滚走带守卫入口（同 saveGroupsHandler）；抢不到置 pendingReload。
		if _, rerr := app.ApplyConfigAfterSave(); rerr != nil {
			slog.Error("分组启停失败回滚重载失败", "err", rerr)
		}
		slog.Error("分组启停失败，已回退内存到磁盘状态", "stage", togStage, "error", togErr)
		c.JSON(http.StatusInternalServerError, gin.H{"error": togMsg})
		return
	}
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": togMsg})
		return
	}
	pending, rerr := app.ApplyConfigAfterSave()
	if rerr != nil {
		slog.Error("分组启停已写入但重载失败", "err", rerr)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "配置已写入磁盘，但重新加载失败，请重启服务: " + rerr.Error(),
		})
		return
	}

	// appcore-6-1：toggle 同样可能 pending（检测中延后生效），文案必须点明，
	// 否则前端按「已切换」渲染即时生效，与 updateConfig 的 pending 文案口径一致。
	message := "分组状态已切换"
	if pending {
		message = "分组状态已切换，本轮检测结束后生效"
	}
	c.JSON(http.StatusOK, gin.H{
		"message": message,
		"name":    req.Name,
		"enabled": req.Enabled,
		"pending": pending,
	})
}

// registerAuthRoutes 注册鉴权与导出相关路由。
//
// 路由分三组，鉴权强度不同：
//   - 匿名组（login/logout/status）：登录接口本身必须无鉴权，否则鸡生蛋；
//     status 供前端判断是否需要跳登录页，也必须匿名可读。
//   - 会话组（setup）：改管理员账号密码，必须有有效会话。
//     虽然 handleSetup 内部也验一次会话，这里再用中间件守一道，
//     避免将来误删内部校验后变成匿名可改密码。
//   - 导出组（export）：链接与文件下载，接受会话或 X-API-Key（与 /api 下其余接口同口径）。
func (app *App) registerAuthRoutes(router *gin.Engine, outputDir string) {
	// appweb-9（收窄）：auth 响应不得被中间缓存存下（Set-Cookie 与凭据状态）。
	// 只挂 /api/auth 两组，不做全站一刀切；/api 其余业务响应与静态资源缓存策略不变。
	noStoreAuth := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
	anon := router.Group("/api/auth")
	anon.Use(noStoreAuth)
	// 登录已在 handleLogin 内自带 1KB MaxBytesReader + 限流前置；
	// 登出不读 body、status 是 GET。此处不统一挂上限，避免与 login
	// 的早限流语义重复。sess 组的 setup/change-password 是持会话后的
	// JSON 写入口，与 login 同档挂 1KB（见下）。
	{
		anon.POST("/login", app.handleLogin)
		anon.POST("/logout", app.handleLogout)
		anon.GET("/status", app.handleAuthStatus)
	}

	sess := router.Group("/api/auth")
	sess.Use(noStoreAuth)
	sess.Use(app.requireSessionMiddleware())
	// 与 login 同档（1KB）：setup/change-password 的请求体只有
	// username/password 两个字段，且都在 requireSessionMiddleware
	// 之后执行。此前完全不限额，持被盗会话可 POST 超大 JSON 撑内存。
	sess.Use(bodyLimitMiddleware(1 << 10))
	{
		sess.POST("/setup", app.handleSetup)
		// 已初始化后的改密入口，要求提供当前密码，与会话被盗的损害边界对齐。
		sess.POST("/change-password", app.handleChangePassword)
	}

	export := router.Group("/api/export")
	// r8appweb-3：导出文件含节点凭据，复用 auth 组 no-store 写法挂在组级，
	// 覆盖 links 与整组文件下载（含校验失败前已下发的头）。handler 内的
	// 逐文件头改由「全部统一 no-store」管辖（见 handleExportFile）。
	export.Use(noStoreMiddleware())
	// 导出既服务于网页（会话 Cookie），也服务于脚本（X-API-Key），
	// 与 /api 下其余业务接口用同一个中间件，避免出现两套鉴权口径。
	export.Use(app.authMiddleware())
	// 输出目录用中间件注入，避免把目录塞进 App 结构体
	// 造成「同一 App 不能服务两个输出目录」的限制。
	export.Use(func(c *gin.Context) {
		c.Set("outputDir", outputDir)
		c.Next()
	})
	{
		export.GET("/links", app.handleExportLinks)
		export.GET("/:name/:file", app.handleExportFile)
	}
}

// requireSessionMiddleware 校验会话 Cookie，未登录直接 401。
// 这是 T11 切换页面鉴权时会复用的同一套校验逻辑。
func (app *App) requireSessionMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		a := app.currentAuth()
		if a == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "凭据未加载"})
			c.Abort()
			return
		}
		cookie, err := c.Cookie(SessionCookieName)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
			c.Abort()
			return
		}
		if _, ok := a.VerifySession(cookie); !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "会话已失效，请重新登录"})
			c.Abort()
			return
		}
		// APPWEB-6：本组全部是 Cookie 鉴权的写接口，同源校验一并生效。
		if !sameOriginRequest(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "跨站请求被拒绝"})
			return
		}
		c.Next()
	}
}

// buildRouterForTest 是测试专用装配：注册鉴权路由与导出路由，
// 不启动监听、不加载完整业务路由，让路由存在性可被快速验证。
func (app *App) buildRouterForTest(outputDir string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app.registerAuthRoutes(r, outputDir)
	return r
}

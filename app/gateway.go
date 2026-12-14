package app

import (
	"crypto/subtle"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// groupFileAllowed 判断某个组内的文件名是否允许经由 /group 订阅端点对外分发。
//
// 【2026-12-01 修正边界】这个白名单最初照搬了 shareAllowedFiles（只放 all/all-raw），
// 那是错的 —— /group 比「分享」多一层**订阅 token 鉴权**，它本来就是给订阅客户端
// 用的入口，mihomo.yaml 在那里是正常产物而非泄漏。CLAUDE.md §27.3 明写
// 「链接形态 .../group/<name>/<file>?token=...#组名」，八个导出格式全部经由这里；
// 收紧后会导致前端「复制订阅链接」对默认选中的 mihomo.yaml 返回 403
// （而「下载文件」走 /api/export 仍然 200，同一面板两个按钮行为不一致）。
//
// 因此放行：客户端真正需要的全部产物 —— 节点池（all/all-raw）、
// 完整规则配置（mihomo.yaml）、六个客户端格式。
//
// 明确拒绝：
//   - history.yaml   保留节点的 sub_url，即上游机场的完整订阅地址（含 token）。
//     客户端完全不需要它，而它会泄漏**比订阅 token 更值钱**的上游凭据。
//   - nodes-view.json 前端内部视图载荷，含 _state 等内部标记。
func groupFileAllowed(name string) bool {
	// 只接受纯文件名，拒绝任何子路径（与 share_handler 的
	// filepath.Base(filepath.Clean(relPath)) != relPath 同口径）
	if name != filepath.Base(filepath.Clean(name)) || strings.Contains(name, "..") {
		return false
	}
	switch name {
	case "all.yaml", "all-raw.yaml", "mihomo.yaml",
		"surge.conf", "loon.conf", "qx.conf",
		"singbox.json", "stash.yaml", "egern.yaml":
		return true
	default:
		return false
	}
}

// UnifiedAuthMiddleware 提供全站统一鉴权中间件
// 优先级支持：
// 1. URL Query 参数: ?token=xxx 或 ?api_key=xxx
// 2. HTTP Header: X-API-Key: xxx
// 3. HTTP Header: Authorization: Bearer xxx
//
// 【安全修复 2026-12-13】删除了入参 expectedKey 兜底分支。
// 原实现在 SubscriptionToken() 为空时用入参比对，而生产调用点传的正是
// config.GlobalConfig.APIKey —— 于是配置为空的那一刻，管理凭据可以直接
// 把订阅端点打开，这正是「订阅链接 = 管理凭据」的第二条通道。
// 现在订阅端只认 config.SubscriptionToken()：该凭据缺失时 app 层会自动生成
// 并写回配置（见 App.ensureCredentials），此处只做「未配置即失败关闭」。
//
// 【安全修复 2026-11-10】该函数运行时每次请求动态读取配置，
// 杜绝「中间件闭包捕获初始 key、配置热重载后旧 key 永久有效」的问题。
func UnifiedAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 空 key 视为「未配置凭据」并拒绝，不再放行。
		// 此前这里是 c.Next()：一旦订阅凭据被清空（配置误写或热重载读到空值），
		// 全部 /group/* 订阅端点会对匿名完全开放。安全默认应当是失败关闭。
		currentKey := config.SubscriptionToken()
		if currentKey == "" {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"code":    503,
				"message": "订阅凭据未配置（subscription-key 为空），请重启服务以自动生成",
			})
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
			// 与 /api 共用同一个 Bearer 解析函数，避免两处判定分叉。
			token = extractBearerToken(c.GetHeader("Authorization"))
		}

		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(currentKey)) != 1 {
			// 配置了独立的 subscription-key 时，api-key 在订阅端会被拒。
			// 单独给出提示，避免管理员以为是「订阅坏了」而反复排查。
			if config.GlobalConfig != nil && strings.TrimSpace(config.GlobalConfig.SubscriptionKey) != "" &&
				subtle.ConstantTimeCompare([]byte(token), []byte(strings.TrimSpace(config.GlobalConfig.APIKey))) == 1 {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"code":    401,
					"message": "订阅端点不接受 api-key（管理凭据），请使用配置中的 subscription-key",
				})
				return
			}
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "API密钥无效或未提供，请通过 ?token=xxx、X-API-Key 或 Bearer Token 进行鉴权",
			})
			return
		}

		c.Next()
	}
}

// Sub-Store 面板路由已于 2026-11-25 随 Sub-Store 一同移除。
// 原先这里用 gin 的 NoRoute 兜底把官方前端挂在根路径上；
// 现在没有任何前端需要服务，主程序路径之外的请求直接 404。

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
		// 【安全修复 2026-11-30】订阅 token 可拉取的文件白名单。
		//
		// 此前这条路由只做组名正则 + 路径穿越校验，对文件名**没有任何限制**，
		// 于是持有订阅 token 的任意客户端（token 按设计分发给了每个订阅使用者）
		// 都能 GET /group/<组名>/history.yaml 拿到历史池，
		// 而 history.yaml 的设计要求保留节点的 sub_url —— 那是**上游机场的完整订阅地址**
		// （实测 output/groups/mtf/history.yaml 含 9 条，形如
		//  https://api.xn--9kqv4zdq7a.com/s/20e3660d74e34e193e268ed17cf760fc）。
		// 这使「低权限订阅凭据」能反查出价值更高的上游付费凭据，与凭据分层直接矛盾。
		//
		// 与 app/share_handler.go 的 shareAllowedFiles 同一原则：
		// mihomo.yaml 内嵌 token、history.yaml 含 sub_url、nodes-view.json 是内部视图载荷，
		// 这三类都不该经由订阅入口外发。
		if !groupFileAllowed(relPath) {
			c.String(http.StatusForbidden, "该文件不允许通过订阅端点访问")
			return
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
				// 产物内嵌的 token 一律取订阅专用凭据，而不是「请求者带来的 token」。
				// 这是纵深防御：即便上游鉴权环节哪天被绕过、放行了 api-key，
				// 落进客户端配置里的也只会是低权限的 subscription-key。
				token := config.SubscriptionToken()

				content := string(data)
				// 动态替换 Provider 直链的基准网络地址与鉴权 Token。
				// 本机兜底端口必须按实际 listen-port 拼，硬编码 8199 在改端口后会整体失配。
				localBase := "http://127.0.0.1:" + config.ListenPortNumber(config.GlobalConfig.ListenPort)
				content = strings.ReplaceAll(content, localBase, baseURL)
				content = strings.ReplaceAll(content, strings.Replace(localBase, "http://", "https://", 1), baseURL)
				// 产物里的 token 是上一轮检测时的凭据快照，轮换后必须按当前值重写。
				//
				// 【修复 2026-12-12】旧实现以「文件里含字面量 token=wenxi-admin」
				// 为前提，而 save 层写的是 SubscriptionToken() 的真实值 ——
				// 替换命中数恒为 0，于是轮换 subscription-key 后已生成的
				// mihomo.yaml 继续下发旧 token，客户端拉 provider 直接 401，
				// 而面板显示「配置已保存」。
				//
				// 现在只改写「指向本服务 /group/ 的 provider 直链」里的 token 值：
				// 按行定位、只换值（保留参数顺序与 #组名 片段），第三方 provider
				// 自带的 token 参数原样保留；token 为空时不做任何改写 ——
				// 宁可不换，也不删掉参数把客户端改成匿名拉取。
				if token != "" {
					content = rewriteOwnProviderTokens(content, baseURL+"/group/", token)
				}

				c.Header("Content-Type", "text/plain; charset=utf-8")
				c.String(http.StatusOK, content)
				return
			}
		}

		c.File(targetFile)
	})
}

// providerURLPattern 从一行里提取 URL 值（引号可选：模板落盘后
// goccy 序列化无引号纯 URL，126 模板源文件则带引号，两种形态都要命中）。
var providerURLPattern = regexp.MustCompile(`"?(https?://[^"\s]+)"?`)

// rewriteOwnProviderTokens 把「指向自身 /group/ 的 provider 直链」注入当前订阅凭据：
// 盘上已有 token 时替换值；盘上无 token 时同样追加（产物落盘不含凭据是既定取舍，
// 凭据只能在网关下载期出现）。其它行（第三方 provider）原样返回。
//
// marker 是 baseURL + "/group/"：上面的地址替换已把所有自身直链归一成 baseURL
// 前缀，因此用 marker 定位即可，不会误伤第三方 URL 自带的 token 参数
//（那类行的 host 不是本服务）。注入用结构化解析（url.Parse + Query().Set），
// 因此参数编码、#片段（订阅链接的组名标记）天然保留。
func rewriteOwnProviderTokens(content, marker, token string) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if !strings.Contains(line, marker) {
			continue
		}
		m := providerURLPattern.FindStringSubmatch(line)
		if m == nil {
			// 引号形态异常：保留原行不注入，避免裸正则误改第三方参数。
			continue
		}
		rawURL := m[1]
		u, err := url.Parse(rawURL)
		if err != nil {
			continue
		}
		q := u.Query()
		// api_key 是网关同样接受的别名写法（见 UnifiedAuthMiddleware）。
		// 若盘上直链写的是 ?api_key=旧值，只 Set("token") 会留下一个旧凭据
		// 和新 token 并存——客户端实际用哪个取决于解析顺序，不可控。
		// 注入前先删掉别名键，保证出口只剩当前凭据一种形态。
		for k := range q {
			if strings.EqualFold(k, "api_key") {
				delete(q, k)
			}
		}
		q.Set("token", token)
		u.RawQuery = q.Encode()
		lines[i] = strings.Replace(line, rawURL, u.String(), 1)
	}
	return strings.Join(lines, "\n")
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

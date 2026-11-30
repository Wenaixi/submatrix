package app

import (
	"crypto/subtle"
	"net/http"
	"os"
	"path/filepath"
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
//                    客户端完全不需要它，而它会泄漏**比订阅 token 更值钱**的上游凭据。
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
// 【安全修复 2026-11-10】该函数改为运行时每次请求动态读取 config.GlobalConfig.APIKey，
// 杜绝「中间件闭包捕获初始 key、配置热重载后旧 key 永久有效」的凭据轮换失效问题（CRITICAL）。
func UnifiedAuthMiddleware(expectedKey string) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 订阅端认哪个凭据，唯一依据是 config.SubscriptionToken()：
		// 配了 subscription-key 就只认它（此时 api-key 在订阅端失效），
		// 留空则退回 api-key（现有部署行为不变）。
		// 入参 expectedKey 仅作兜底：配置尚未加载时（启动早期/单测）用它比对。
		currentKey := config.SubscriptionToken()
		if currentKey == "" {
			currentKey = expectedKey
		}
		// 空 key 视为「未配置凭据」并拒绝，不再放行。
		// 此前这里是 c.Next()：一旦 api-key 被清空（配置误写或热重载读到空值），
		// 全部 /group/* 订阅端点会对匿名完全开放。安全默认应当是失败关闭。
		if currentKey == "" {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"code":    503,
				"message": "订阅鉴权未配置（api-key 为空），请先在配置中设置 api-key",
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
				token == strings.TrimSpace(config.GlobalConfig.APIKey) {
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

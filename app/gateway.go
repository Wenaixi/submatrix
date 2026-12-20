package app

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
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
	// APPWEB-16：订阅凭据的错误尝试同样按来源退避。
	// 每实例一份记录表，与 /api 的同名实现同一套语义、互不共享计数。
	throttle := &loginThrottle{entries: make(map[string]*loginThrottleEntry)}
	return func(c *gin.Context) {
		// appweb-9（收窄）：订阅响应带凭据语义（URL 含 token 时中间缓存会按 URL 缓存），
		// 禁止共享缓存存副本。只在订阅端点设，不做全站一刀切。
		c.Header("Cache-Control", "no-store")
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

		source := getClientIP(c)
		// 没带凭据不是「猜测」，不计数（与 /api 同口径）。
		if token != "" && !throttle.allow(source, time.Now()) {
			rejectAPIKeyThrottled(c)
			return
		}
		if token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(currentKey)) == 1 {
			throttle.success(source)
			c.Next()
			return
		}
		if token != "" && !throttle.fail(source, time.Now()) {
			rejectAPIKeyThrottled(c)
			return
		}
		// appweb-6：凭据类型不区分文案。原先「持 api-key 来拉订阅」
		// 会得到一句点名管理凭据的提示，等于告诉攻击者「你这把钥是
		// 真实存在的管理钥，只是用错了端点」——可用来探测凭据类型。
		// 订阅端与管理端统一回同一句 401（状态码本就同为 401），
		// 不再区分「没带钥 / 钥错了 / 钥用错端点」。统一的理由见
		// server.go authMiddleware 同名注释。
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"code":    401,
			"message": "API密钥无效或未提供，请通过 ?token=xxx、X-API-Key 或 Bearer Token 进行鉴权",
		})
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
		// APPWEB-7：词法判界挡不住软链，按真实路径再判一次并使用解析后的路径。
		realFile, ok := resolveUnderDir(groupDir, targetFile)
		if !ok {
			c.String(http.StatusBadRequest, "文件路径非法")
			return
		}
		targetFile = realFile

		// 智能自适应网关：若请求的是 mihomo.yaml 完整规则配置，动态将模板中的直链 BaseURL 与 Token 替换为官方公网域名或客户端真实访问源
		if relPath == "mihomo.yaml" {
			data, err := os.ReadFile(targetFile)
			if err == nil {
				// r8appweb-8：三端点共用出口。基址归一 + 当前订阅凭据注入
				// （凭据取 SubscriptionToken() 而非请求者带来的 token，
				// 纵深防御理由见 renderMihomoForClient）；轮换后按行重写
				// token 值，第三方 provider 行原样保留，#片段保留。
				content := renderMihomoForClient(string(data), c)
				c.Header("Content-Type", "text/plain; charset=utf-8")
				c.String(http.StatusOK, content)
				return
			}
		}

		c.File(targetFile)
	})
}

// providerURLPattern 从一行里提取每一个 URL（引号可选：模板落盘后
// goccy 序列化无引号纯 URL，126 模板源文件则带引号，两种形态都要命中）。
// 双引号与单引号都必须排除：引号是 YAML 的包裹而不是 URL 本身，
// 被吞进来时 url.Parse 会把收尾引号算进 query 值（重写 query 时引号丢失）
// 或 Path（路径判据失配，永不注入）。成对引号留在匹配之外，
// 由 rewriteProviderURLs 按下标回写原样保留。
var providerURLPattern = regexp.MustCompile(`https?://[^"'\s]+`)

// renderMihomoForClient 是三端点共用出口（r8appweb-8）：/group 动态出口、
// /api/export 附件下载、preview 预检渲染共用同一套「基址归一 + 凭据注入」
// 语义，杜绝三处各写一遍、在基址来源或注入标记上漂移。
//
// 步骤与顺序同 gateway 动态出口原实现：先把盘上本机基址（http/https 两形）
// 替换为 canonical baseURL，再以 baseURL+"/group/" 为标记注入当前订阅凭据。
// 凭据取 config.SubscriptionToken()（纵深防御：即便上游鉴权被绕过放行了
// api-key，落进客户端配置的也只会是低权限值）。token 为空时只切基址不注入。
// 只改写指向自身 /group/ 的直链，第三方 provider 原样保留；#片段保留。
func renderMihomoForClient(content string, c *gin.Context) string {
	baseURL := GetCanonicalBaseURL(c)
	localBase := "http://127.0.0.1:" + config.ListenPortNumber(currentConfig().ListenPort)
	content = strings.ReplaceAll(content, localBase, baseURL)
	content = strings.ReplaceAll(content, strings.Replace(localBase, "http://", "https://", 1), baseURL)
	if token := config.SubscriptionToken(); token != "" {
		content = rewriteOwnProviderTokens(content, baseURL+"/group/", token)
	}
	return content
}

// splitFlowSuffix 把裸 URL 末尾粘着的 YAML flow 结构字符（, } ]）剥出来。
// 无引号 flow 形态（`{url: http://x/all.yaml, name: y}`）下正则会连 `,` 一起
// 吞进 URL：不剥就解析成路径的一部分，改写后逗号被百分号编码、右括号消失，
// 整行结构损坏。调用方在替换时把 suffix 原样回填。
// 引号不会出现在 raw 里（providerURLPattern 已排除），成对引号由行内
// 下标回写保留，不需要在这里配对。
func splitFlowSuffix(raw string) (urlPart, suffix string) {
	end := len(raw)
	for end > 0 && strings.ContainsRune(",}]", rune(raw[end-1])) {
		end--
	}
	return raw[:end], raw[end:]
}

// ownArtifactPath 判断解析后的 URL 路径是否为本程序的组产物相对路径：
// /group/<组名>/(all|all-raw|mihomo).yaml。收敛到 config.GroupArtifactRelPath
// 一处判定（PROXY-4），与 proxy 包的同名消费点同源，不再各写一套。
func ownArtifactPath(u *url.URL) bool {
	return u != nil && config.GroupArtifactRelPath.MatchString(u.Path)
}

// rewriteProviderURLs 是网关注入与分享改写共用的逐行 URL 变换器：
// 只在含 marker 的行上工作，对行内**每一个** URL 调用 rewrite，
// 改不改由 rewrite 按解析后的 host/path 决定；没命中的 URL 逐字保留。
//
// 为什么逐个 URL 判定而不是只取第一个：
//   - 一行里可以有多个 URL（flow 列表/映射），本组直链未必是第一个；
//   - 旧实现「行含 marker 就改第一个 URL」会因 marker 只出现在别人的
//     query/fragment 里而误改第三方 URL（注入订阅凭据或换成分享地址）。
//
// 替换按下标逆序进行：前面的替换不会让后面的位置漂移；同一 URL 在一行出现
// 多次时也只改它自己那一段，不会像 strings.Replace 那样误伤首个相同子串。
func rewriteProviderURLs(content, marker string, rewrite func(u *url.URL) bool) string {
	// 先逐行找出真正会被改写的行，一行都不改就原样返回：
	// 旧实现无条件 Split/Join 整份配置，每个 mihomo.yaml 请求都白复制一遍。
	// 行边界用 IndexByte 扫描，只有含 marker 的行才进正则解析。
	type changedLine struct {
		start, end int
		text       string
	}
	var changed []changedLine
	for off := 0; off < len(content); {
		end := len(content)
		if i := strings.IndexByte(content[off:], '\n'); i >= 0 {
			end = off + i + 1
		}
		line := content[off:end]
		if strings.Contains(line, marker) {
			if text, ok := rewriteProviderLine(line, rewrite); ok {
				changed = append(changed, changedLine{start: off, end: end, text: text})
			}
		}
		off = end
	}
	if len(changed) == 0 {
		return content
	}
	var b strings.Builder
	b.Grow(len(content))
	last := 0
	for _, cl := range changed {
		b.WriteString(content[last:cl.start])
		b.WriteString(cl.text)
		last = cl.end
	}
	b.WriteString(content[last:])
	return b.String()
}

// rewriteProviderLine 对单行内**每一个** URL 调用 rewrite，替换按下标逆序进行
// （前面的替换不会让后面的位置漂移）。返回 ok=false 表示该行没有任何改动。
func rewriteProviderLine(line string, rewrite func(u *url.URL) bool) (string, bool) {
	matches := providerURLPattern.FindAllStringIndex(line, -1)
	changed := false
	for j := len(matches) - 1; j >= 0; j-- {
		start, end := matches[j][0], matches[j][1]
		urlPart, suffix := splitFlowSuffix(line[start:end])
		if urlPart == "" {
			continue
		}
		u, err := url.Parse(urlPart)
		if err != nil || !rewrite(u) {
			continue
		}
		line = line[:start] + u.String() + suffix + line[end:]
		changed = true
	}
	return line, changed
}

// rewriteOwnProviderTokens 把「指向自身 /group/ 的 provider 直链」注入当前订阅凭据：
// 盘上已有 token 时替换值；盘上无 token 时同样追加（产物落盘不含凭据是既定取舍，
// 凭据只能在网关下载期出现）。其它 URL（第三方 provider）原样返回。
//
// 判据是 URL 自身，而不是「这一行里出现过 marker」：
//   - host 必须与 marker 的 origin 相同（大小写不敏感）；
//   - 路径必须精确命中 config.GroupArtifactRelPath（组产物白名单）。
//
// 这样 query/fragment 里带着本服务 marker 的第三方 URL 不会被注入凭据
// （凭据一旦进了第三方地址就是订阅 token 外泄），同一行里的多个 URL 也各判各的。
// 基址漂移：marker 本就含当前 origin，旧 host 的直链连 marker 都命中不了
// （旧实现同样如此），host 判据不会让漂移情况更糟；渲染前对 127.0.0.1 基址的
// 替换（renderMihomoForClient）负责把本机直链归一成当前基址。
// 注入用结构化解析（url.Parse + Query().Set），参数编码与 #片段天然保留。
func rewriteOwnProviderTokens(content, marker, token string) string {
	base, err := url.Parse(marker)
	if err != nil || base.Host == "" {
		return content
	}
	return rewriteProviderURLs(content, marker, func(u *url.URL) bool {
		if !ownArtifactPath(u) || !strings.EqualFold(u.Host, base.Host) {
			return false
		}
		q := u.Query()
		// token 与 api_key 都是网关接受的凭据键，且键名大小写/百分号编码不受盘上文件控制。
		// 先用共用判定（先解码再 EqualFold）删尽各变体键，再只写一份小写 token：
		// 否则 ?Token=OLD 会与新 token 双留（④⑤ 共用同一判定语义）。
		for k := range q {
			if utils.IsCredentialQueryKey(k) {
				delete(q, k)
			}
		}
		q.Set("token", token)
		u.RawQuery = q.Encode()
		return true
	})
}

// isOwnProviderHost 判断 provider URL 的 host 是否属于本程序：
//   - 与参照 host（当前分享/订阅地址的 origin）一致；
//   - 或是本机字面量（127.0.0.0/8、::1、localhost、0.0.0.0）。
//
// 为什么必须认可回环字面量：未配置 public-url 时 save 层的 groupProviderURL
// 用 config.LocalBaseURL() 落盘成 http://127.0.0.1:<listen-port>/...，
// 而分享地址的 host 是访客实际请求的域名。只比较 host 相等会让 provider
// 永不改写，且下一轮检测仍按同一基址落盘，永不自愈。
// 回环地址指向的是客户端自己，不可能是第三方服务；再叠加本组产物路径判定，
// 不会放宽到别人的 provider。
//
// 不比较 scheme：host:port 才是服务身份，scheme 只是传输方式，且命中后
// 整条 URL 会被分享地址替换（http 落盘基址升级为 https 分享是正确方向）。
func isOwnProviderHost(u *url.URL, expectedHost string) bool {
	if u == nil {
		return false
	}
	if strings.EqualFold(u.Host, expectedHost) {
		return true
	}
	// 复用 share_handler.go 的纯文本回环判定（不查 DNS，离线也可靠）。
	return isLoopbackHostname(u.Hostname())
}

// rewriteShareProviderURLs 把分享 mihomo.yaml 内指向本组的 provider 直链
// 改写为分享作用域地址，是分享出口对「provider 刷新必 401」的修复。
//
// 为什么必须改写：provider 直链在盘上不含凭据（落盘剥离），而 /share 路由
// 没有 /group 那层「下载期按订阅凭据注入」，客户端首次靠内联 proxies 可用，
// 一旦按 interval 刷新 provider 就会 401，依赖 use: 的策略组全部变空。
//
// 为什么只能带分享码：分享码本身就是 /share 文件路由的验证凭据
// （?code= 或 X-Share-Code 头），分享使用者本来就持有它；而 api-key /
// subscription-key 是管理侧与订阅侧的凭据，绝不能出现在分享产物里。
// 这里整条 URL 被替换，磁盘上哪怕残留旧 token 也会随之消失，
// 出口随后还会再剥一次作为兜底。
//
// marker 用「/group/<组名>/」圈定本组，但 host 必须是自有 host：
// 路径定位对基址漂移免疫的代价是「同路径第三方 provider 也会被命中」，
// 而分享改写是整条 URL 替换，会把别人的 provider 指到我们的分享上
// （并把分享码扩散出去）。因此这里多重判据：路径圈本组 + 精确产物路径 +
// isOwnProviderHost（分享地址 host 或本机回环字面量）。
// 代价：public-url 变更后，旧产物里的旧公网 host 不再命中，客户端刷新 provider
// 会 401，直到下一轮检测按新基址重新落盘；而 127.0.0.1 落盘形态不受影响。
// 这是有意的安全取舍。
func rewriteShareProviderURLs(content, groupName, shareURL string) string {
	marker := "/group/" + groupName + "/"
	share, err := url.Parse(shareURL)
	if err != nil || share.Host == "" {
		return content
	}
	return rewriteProviderURLs(content, marker, func(u *url.URL) bool {
		if !strings.HasPrefix(u.Path, marker) || !ownArtifactPath(u) ||
			!isOwnProviderHost(u, share.Host) {
			return false
		}
		u.Scheme = share.Scheme
		u.Host = share.Host
		u.Path = share.Path
		u.RawQuery = share.RawQuery
		// 原片段是订阅名标记，换成分享地址后已无意义，且会干扰 ?code= 的解析。
		u.Fragment = ""
		return true
	})
}

// GetCanonicalBaseURL 计算当前请求的权威基准 URL（优先 public-url，次之反代头，兜底 Host）。
//
// APPWEB-4：只有**可信代理**转发的 X-Forwarded-Host/Proto 才采信。
// 此前未配 public-url 时无条件采信这两个头，任何直连客户端都能用伪造的
// X-Forwarded-Host 把下发/拼出的订阅直链指到自己的域名（token 随链接外流）。
// 可信代理的判定与来源 IP 解析共用 trusted-proxy-ips（isTrustedProxy）；
// 未配置白名单时等同于完全不信 XFF 的严格模式，与 getClientIP 同口径。
// XFH 还要过字符集校验：它会被拼进订阅直链和 YAML，引号/空格/换行会破坏客户端配置。
func GetCanonicalBaseURL(c *gin.Context) string {
	if base, ok := config.ExternalBaseURL(); ok {
		return base
	}
	// 未配置 public-url，或显式配成回环/本机：都按「没有外部地址」处理，
	// 退到请求头推导。显式回环绝不能比不配更糟。
	proto := "http"
	if c.Request.TLS != nil {
		proto = "https"
	}
	host := c.Request.Host
	if remoteHost, _, err := net.SplitHostPort(c.Request.RemoteAddr); err == nil && isTrustedProxy(remoteHost) {
		if strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
			proto = "https"
		}
		if xfh := strings.TrimSpace(c.GetHeader("X-Forwarded-Host")); isValidForwardedHost(xfh) {
			host = xfh
		}
	}
	if host == "" {
		return config.LocalBaseURL()
	}
	return proto + "://" + host
}

// isValidForwardedHost 校验反代头里的 host[:port] 字符集。
// 只允许域名/IPv4 字符、端口冒号与 IPv6 方括号；长度上限防超长头。
func isValidForwardedHost(host string) bool {
	if host == "" || len(host) > 255 {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '-', r == ':', r == '[', r == ']':
		default:
			return false
		}
	}
	return true
}

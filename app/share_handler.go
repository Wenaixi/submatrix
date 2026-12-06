package app

import (
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// ---------- 常量 ----------

// shareAllowedFiles 分享可暴露的文件白名单（防任意文件泄漏）。
// 【安全修复 2026-11-10】mihomo.yaml / history.yaml 从白名单移除：
// mihomo.yaml 内嵌真实 API key（groupProviderURL 写入 token=），history.yaml 保留上游订阅原始 URL（sub_url 含 token），
// 仅凭分享码即可拉取 = 分享码即管理员钥匙（CRITICAL）。
var shareAllowedFiles = map[string]bool{
	"all.yaml":     true,
	"all-raw.yaml": true,
}

// rateLimit 每分钟每 IP 每分享的拉取上限（防刷）。
const rateLimitPerMin = 60

// ---------- 速率限制（内存 token bucket / 固定窗口） ----------

type rateKey struct {
	ip   string
	code string
}

type rateEntry struct {
	windowStart time.Time
	count       int
}

var (
	rateMu  sync.Mutex
	rateMap = make(map[rateKey]*rateEntry)
)

// allowRequest 检查请求是否在速率限制内；超限返回 false。
//
// 【修复 2026-11-30】容量上限检查提到函数开头并对所有分支生效。
//
// 原先 `if len(rateMap) > 10000` 的清理块嵌在「新建条目」分支内，
// 且只删除窗口超过 10 分钟的条目。攻击者在 10 分钟内用大量源 IP、对大量
// 不同的分享码发请求时，每次都是「新建 + 窗口新鲜」，清理条件一条都不成立，
// map 可无界增长（实测预置 10001 条后灌 5000 个新 IP → size=15002）。
func allowRequest(ip, code string) bool {
	now := time.Now()
	key := rateKey{ip: ip, code: code}
	rateMu.Lock()
	defer rateMu.Unlock()

	// 容量保护：无论新建还是已有条目，只要表超限就清理一遍过期项。
	if len(rateMap) > rateMapMaxEntries {
		for k, v := range rateMap {
			if now.Sub(v.windowStart) > 10*time.Minute {
				delete(rateMap, k)
			}
		}
		// 清理后仍然超限：拒绝新 key，避免无界增长（与 login_throttle 的失败关闭同策略）
		if len(rateMap) > rateMapMaxEntries {
			if _, exists := rateMap[key]; !exists {
				return false
			}
		}
	}

	e, ok := rateMap[key]
	if !ok || now.Sub(e.windowStart) >= time.Minute {
		rateMap[key] = &rateEntry{windowStart: now, count: 1}
		return true
	}
	e.count++
	return e.count <= rateLimitPerMin
}

// rateMapMaxEntries 是速率限制表的条目上限（防内存膨胀）。
const rateMapMaxEntries = 10000

// ---------- IP 获取（防伪造） ----------

// getClientIP 优先取 X-Forwarded-For 最左值，但若为私有/回环则忽略（防伪造）；
// 回退 RemoteAddr。
func getClientIP(c *gin.Context) string {
	// 默认严格：不信任任何 X-Forwarded-For，限速/统计基于 TCP 连接真实来源（RemoteAddr）。
	// 攻击者无法伪造 RemoteAddr（TCP 层），因此直连场景 XFF 伪造完全失效。
	// 仅当配置 trusted-proxy-ips 白名单（如 Cloudflare 边缘 IP）且 RemoteAddr 命中时，
	// 才信任 XFF 最右值（CF 追加的真实客户端 IP）。
	remoteHost, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		remoteHost = c.Request.RemoteAddr
	}

	if isTrustedProxy(remoteHost) {
		xff := c.GetHeader("X-Forwarded-For")
		if xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.TrimSpace(parts[i])
				if cand != "" && !isPrivateIP(cand) {
					return cand
				}
			}
		}
	}
	return remoteHost
}

// 可信代理 IP 白名单（配置 trusted-proxy-ips 填充）。
//
// 【修复 2026-12-04】注释此前与实现相反。
// 旧注释写「空 = 默认宽松模式（信 XFF 最右）」，而 isTrustedProxy 的实现是
// `if !set.enabled { return false }` —— 空 = **严格模式**，完全不信 XFF，
// 一律以 TCP 真实来源（RemoteAddr）为准。
//
// 为什么必须如实描述：本项目的生产形态是 Cloudflare Tunnel，cloudflared 在
// 宿主机回源，所有外部访客的 RemoteAddr 都是 127.0.0.1。此时若 trusted-proxy-ips
// 为空，全体访客会被算成同一个来源 —— 一个访客连输 5 次错密码，
// 所有人都被 429 封 5 分钟。因此隧道部署下配 trusted-proxy-ips 是必配项，
// 不是可选项；启动时若发现 public-url 是公网域名而该字段为空，会打 Warn
// （见 app/config_migrate.go 的 warnTrustedProxyMissing）。
//
// 【2026-12-01】原先这里是三个包级变量（map + 切片 + bool），
// 由 configureTrustedProxies 原地重建。加进热重载路径后产生
// 「并发 map 读 + 写」→ Go 运行时 fatal，进程直接退出。
// 现在改为 trustedProxySnapshot（atomic.Value）持有不可变快照，见其定义处。

// configureTrustedProxies 从配置填充可信代理白名单。
//
// 【修复 2026-11-30】支持 CIDR 段（如 Cloudflare 边缘 173.245.48.0/20）。
//
// 此前只做 map[string]bool 的精确字符串匹配，而 config/config.go 对该字段的
// 注释就写着「如 Cloudflare 边缘 IP 段」—— 文档承诺支持网段，实现不支持。
// 用户按文档填 CIDR 后所有条目永不命中，trustedProxiesEnabled 虽为 true
// 但远端 IP（如 173.245.48.5）不匹配字符串 "173.245.48.0/20"，
// 于是 XFF 被整体忽略、所有请求都被算成同一个 CF 边缘 IP：
// 一个访客连输 5 次错密码，全体管理员一起被 429 封 5 分钟。
// trustedProxySet 是一份**不可变**的可信代理快照。
//
// 【安全修复 2026-12-01】改成整体快照 + atomic.Value，修掉一个由「热重载刷新白名单」
// 自己引入的进程级崩溃竞态：
//
// 原实现用三个包级变量（trustedProxies map / trustedNets 切片 / trustedProxiesEnabled bool），
// 由 configureTrustedProxies 直接 make 新 map 再逐条插入。它在启动时写一次是安全的，
// 但 2026-11-30 把它加进了 onConfigChange（配置热重载路径）之后就有了并发：
//   T0  保存配置 goroutine → onConfigChange → configureTrustedProxies（正在重建 map）
//   T1  同时到达的登录/管理请求 → getClientIP → isTrustedProxy（读同一个 map）
//   T2  Go 运行时检测到并发 map 读写 → fatal error，**进程直接退出且无法 recover**
//
// 改成「构建完整快照 → 一次性 Store」：读侧 Load 拿到的是一个再也不会被改动的结构，
// 写侧永远构造新对象。这是 Go 里无锁共享配置的标准做法，且天然不会读到半新半旧的表。
type trustedProxySet struct {
	enabled bool
	exact   map[string]bool
	nets    []*net.IPNet
}

var trustedProxySnapshot atomic.Value // 存的类型是 *trustedProxySet

// currentTrustedProxySet 返回当前可信代理快照，未初始化时返回一个空集合（不阻塞、不 panic）。
func currentTrustedProxySet() *trustedProxySet {
	if v, ok := trustedProxySnapshot.Load().(*trustedProxySet); ok && v != nil {
		return v
	}
	return &trustedProxySet{}
}

// configureTrustedProxies 从配置构建**一份新的**可信代理快照并原子替换。
//
// 支持 CIDR 段（如 Cloudflare 边缘 173.245.48.0/20）：
// config/config.go 对该字段的注释就写着「如 Cloudflare 边缘 IP 段」，
// 而旧实现只做精确字符串匹配，用户按文档填 CIDR 后所有条目永不命中，
// 导致 XFF 被整体忽略、所有请求被算成同一个 CF 边缘 IP。
func configureTrustedProxies(ips []string) {
	set := &trustedProxySet{
		exact: make(map[string]bool, len(ips)),
	}
	for _, raw := range ips {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		// 含 / 视为 CIDR 段；否则按精确 IP/主机名处理
		if strings.Contains(raw, "/") {
			if _, cidr, err := net.ParseCIDR(raw); err == nil {
				set.nets = append(set.nets, cidr)
				continue
			}
			// CIDR 解析失败：退回精确匹配（至少不会静默丢弃这一条）
			slog.Warn("trusted-proxy-ips 中的 CIDR 无法解析，按字面量处理", "entry", raw)
		}
		set.exact[raw] = true
	}
	set.enabled = len(set.exact) > 0 || len(set.nets) > 0
	// 整体替换：读侧要么看到旧的完整表、要么看到新的完整表，不存在中间态
	trustedProxySnapshot.Store(set)
}

// isTrustedProxy 判断来源 IP 是否命中可信代理白名单（精确 IP 或 CIDR 段）。
func isTrustedProxy(host string) bool {
	// 一次性 Load 拿快照：整个判断都在这份不可变结构上完成，
	// 期间 configureTrustedProxies 可以任意 Store 新快照而不影响本次读。
	set := currentTrustedProxySet()
	if !set.enabled {
		return false
	}
	if set.exact[host] {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		for _, cidr := range set.nets {
			if cidr.Contains(ip) {
				return true
			}
		}
	}
	return false
}

// isPrivateIP 判断 IP 是否为私有/回环/链路本地（不可信 XFF 来源）。
//
// 【修复 2026-12-01】此前这里各自写了一遍判定，漏了 100.64.0.0/10（CGNAT）
// 与组播段。配了 trusted-proxy-ips 后，第三方可在 X-Forwarded-For 里填一个
// 100.64.x.x 地址，使限流按这个伪造 IP 独立计数、彼此互不影响，永远触发不了封禁。
// 现统一用 utils.IsInternalIP 作为唯一口径（与 guardDialer、dialguard 同源）。
func isPrivateIP(ip string) bool {
	return utils.IsInternalIP(net.ParseIP(ip))
}

// warnTrustedProxyMissing 在「隧道/反代部署但没配可信代理白名单」时给出启动警告。
//
// 为什么需要：本项目生产形态是 Cloudflare Tunnel，cloudflared 在宿主机回源，
// 于是所有外部访客的 RemoteAddr 都是 127.0.0.1。而 isTrustedProxy 在
// trusted-proxy-ips 为空时返回 false（严格模式，不信 XFF），getClientIP 因此
// 把所有访客算成同一个回环 IP。后果是分享页/登录的限流按单一起点计数 ——
// 一个访客连输 5 次错密码，全体用户一起被 429 封 5 分钟。
//
// 判定刻意保守，只在「配了公网 public-url」且「白名单为空」时警告：
//   - public-url 为空或指向回环/内网 → 本机直连部署，不配白名单是正常的，不刷警告
//   - 白名单非空 → 用户已配，无需提示
//
// 与 ensureAPIKey 里「subscription-key 与 api-key 相同」的警告同一范式：
// 只提示后果与解法，不阻断启动，也不擅自替用户改配置。
func warnTrustedProxyMissing() {
	if len(config.GlobalConfig.TrustedProxyIPs) > 0 {
		return
	}
	publicURL := strings.TrimSpace(config.GlobalConfig.PublicURL)
	if publicURL == "" {
		return
	}
	// 仅公网形态才警告：解析失败或指向本机字面量都不算反代部署。
	host := publicURL
	if u, err := url.Parse(publicURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	if isLoopbackHostname(host) {
		return
	}
	slog.Warn("已配置公网 public-url 但未配置 trusted-proxy-ips，限流会把所有访客算成同一来源",
		"后果", "一个访客连输 5 次错密码，全体用户一起被封 5 分钟",
		"建议", "在 Cloudflare 后面部署时填入 CF 边缘 IP 段，如 173.245.48.0/20、103.21.244.0/22 等")
}

// isLoopbackHostname 判断主机名是否为回环/本机字面量（不查 DNS，纯文本）。
// 与 proxy 包的 isLoopbackLiteral 同口径：这里只用于决定是否打启动警告，
// 绝不能依赖 DNS 解析（解析失败在离线环境下会误判）。
func isLoopbackHostname(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	return false
}

// ---------- 分享文件服务 ----------

// serveShareFile 校验并返回分享文件：
// 鉴权链：码校验 → 分享存在 → 启用 → 未过期 → 文件白名单 → 记统计 → 返回
func serveShareFile(c *gin.Context, code, fileName, clientIP string) {
	// 输入码与分享码常量时间比较
	store := GetShareStore()
	sh, ok := store.Get(code)
	if !ok || !sh.Enabled {
		c.String(http.StatusForbidden, "分享不存在或已停用")
		return
	}
	// 过期检查（ExpiresAt 零值 = 永不过期）
	if !sh.ExpiresAt.IsZero() && time.Now().After(sh.ExpiresAt) {
		c.String(http.StatusForbidden, "分享已过期")
		return
	}

	// 文件白名单
	if !shareAllowedFiles[fileName] {
		c.String(http.StatusForbidden, "文件类型不允许")
		return
	}
	// 分享限定的文件列表（Files 空 = 全部）
	if len(sh.Files) > 0 {
		allowed := false
		for _, f := range sh.Files {
			if f == fileName {
				allowed = true
				break
			}
		}
		if !allowed {
			c.String(http.StatusForbidden, "文件不在分享范围内")
			return
		}
	}

	// 组名白名单（防路径穿越）
	if !groupNamePattern.MatchString(sh.GroupName) && sh.GroupName != "" {
		c.String(http.StatusForbidden, "组名非法")
		return
	}

	// 定位组产物目录
	groupDir := filepath.Join(outputDir(), "groups", sh.GroupName)
	if sh.GroupName == "" {
		// 空组名 = 全部组？此处兼容：仅允许根产物目录（实际为 groups 下全部，简化：拒绝）
		c.String(http.StatusForbidden, "分享未绑定组")
		return
	}
	absPath := filepath.Join(groupDir, fileName)
	// 防路径穿越双保险
	if !strings.HasPrefix(absPath, groupDir) {
		c.String(http.StatusForbidden, "非法路径")
		return
	}
	if _, err := os.Stat(absPath); os.IsNotExist(err) {
		// 文件不存在统一 403（与分享不存在/停用同响应，防文件存在性探测）
		c.String(http.StatusForbidden, "分享不存在或已停用")
		return
	}

	// 记录统计（内存累加，定时落盘）
	store.RecordHit(code, clientIP, fileName, c.Request.UserAgent())

	// 返回文件（无缓存，保证拉取总是最新）
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("Pragma", "no-cache")
	c.File(absPath)
}

// registerShareRoutes 注册按组分享路由：
//
//	GET /share/:code          分享首页（HTML 向导）
//	GET /share/:code/:file    文件直链（需 ?code= 或 X-Share-Code 头鉴权）
//
// 安全：统一 403 防探测；速率限制；白名单；统计记录。
func (app *App) registerGroupShareRoutes(router *gin.Engine) {
	router.GET("/share/:code", func(c *gin.Context) {
		code := c.Param("code")

		// 先查 store：此前这里对任意随机码都渲染「分享已启用」的 200 页面，
		// 于是任何人都能构造一个看起来有效的分享入口用于钓鱼。
		// 不存在或已停用时，与文件下载保持同一语义（403），不暗示码有效。
		store := GetShareStore()
		sh, ok := store.Get(code)
		if !ok || !sh.Enabled {
			renderSharePage(c, http.StatusForbidden, SharePageData{
				Title:       "分享不可用",
				HeaderColor: "var(--muted)",
				HeaderIcon:  templateHTML(svgLockOff),
				HeaderTitle: "分享不存在或已停用",
				Description: templateHTML("该分享链接无效或已被管理员停用。"),
				BadgeStyle:  "danger",
				BadgeText:   "Unavailable",
			})
			return
		}
		if !sh.ExpiresAt.IsZero() && time.Now().After(sh.ExpiresAt) {
			renderSharePage(c, http.StatusForbidden, SharePageData{
				Title:       "分享已过期",
				HeaderColor: "var(--danger)",
				HeaderIcon:  templateHTML(svgXCircle),
				HeaderTitle: "分享已过期",
				Description: templateHTML("该分享链接已过期，请联系分享者获取新的链接。"),
				BadgeStyle:  "danger",
				BadgeText:   "Expired",
			})
			return
		}

		renderSharePage(c, http.StatusOK, SharePageData{
			Title:       "订阅分享",
			HeaderColor: "var(--accent)",
			HeaderIcon:  templateHTML(svgShieldCheck),
			HeaderTitle: "分享已启用",
			// 注意：code 来自 URL，只经 ShareCode 字段转义插值进入模板，
			// 绝不拼进 templateHTML 字符串（防反射型 XSS）。
			Description: templateHTML("此分享受分享码保护。把下方的订阅地址填进客户端即可。"),
			BadgeStyle:  "success",
			BadgeText:   "Share",
			ShareCode:   code,
			// 完整直链由 buildShareSubscriptionLink 统一构造，与 WebUI 面板同源，
			// 避免两处各拼一次、其中一处漏掉 all.yaml 或 ?code= 又制造同类问题。
			SubscriptionURL: buildShareSubscriptionLink(sh),
			FooterText:      "Shared via SubMatrix",
			ExtraHint:       templateHTML("管理分享见 WebUI「节点分组」页，点击对应组的分享图标。分享码泄漏即可拉取，请妥善保管。"),
		})
	})

	router.GET("/share/:code/*filepath", func(c *gin.Context) {
		code := c.Param("code")
		// 文件直链鉴权：?code= 或 X-Share-Code 头
		inputCode := c.Query("code")
		if inputCode == "" {
			inputCode = c.GetHeader("X-Share-Code")
		}
		if inputCode == "" || !equalConstantTime(inputCode, code) {
			c.String(http.StatusForbidden, "需要分享码")
			return
		}

		// 速率限制（防刷）
		ip := getClientIP(c)
		if !allowRequest(ip, code) {
			c.String(http.StatusTooManyRequests, "请求过于频繁")
			return
		}

		relPath := strings.TrimPrefix(c.Param("filepath"), "/")
		if relPath == "" || relPath == "/" {
			c.Redirect(http.StatusFound, "/share/"+code)
			return
		}
		// 仅允许白名单内的单文件名（拒绝子目录/nested 路径）
		cleanName := filepath.Base(filepath.Clean(relPath))
		if cleanName != relPath {
			c.String(http.StatusForbidden, "非法路径")
			return
		}
		serveShareFile(c, code, cleanName, ip)
	})
}

// templateHTML 辅助：string → template.HTML（避免每个调用点转换）。
func templateHTML(s string) template.HTML {
	return template.HTML(s)
}

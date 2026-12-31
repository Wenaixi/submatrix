package app

import (
	"encoding/base64"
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
	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
	"github.com/Wenaixi/submatrix/utils"
)

// ---------- 常量 ----------

// shareAllowedFiles 分享可暴露的文件白名单（防任意文件泄漏）。
//
// 【安全修复 2026-12-13】在白名单里恢复 mihomo.yaml 与六种转换格式。
//
// 原先只留 all.yaml / all-raw.yaml，把 mihomo.yaml 排除在外的理由是：
// 它通过 provider 直链内嵌了订阅凭据，分享码一旦外泄，拿到的人就能凭
// 那条直链无限拉取。现在该前提已消除，两道改动共同保证产物不含凭据：
//   - 新规则预设（mrs/sukka/minimal）的骨架中没有 proxy-providers，
//     节点以 proxies 内联写入，策略组用 include-all 匹配；
//   - save 层落盘前还会无条件剥离 token 参数（stripProviderTokens），
//     覆盖 custom 预设与用户自建模板这两条不受控路径。
//
// 因此即便本路由不做下载期 token 重写，下发的文件也不含任何凭据。
//
// 六种转换格式经核实只从节点字段拼装，不读配置与 token，可安全分享。
//
// 仍然拒绝：history.yaml（保留 sub_url，即上游机场的完整订阅地址）、
// nodes-view.json（含 _state 等内部标记）。
var shareAllowedFiles = map[string]bool{
	"all.yaml":     true,
	"all-raw.yaml": true,
	"mihomo.yaml":  true,
	"surge.conf":   true,
	"loon.conf":    true,
	"qx.conf":      true,
	"singbox.json": true,
	"stash.yaml":   true,
	"egern.yaml":   true,
}

// rateLimit 每分钟每 IP 的拉取上限（防刷）。
// 全部分享共用一个桶：per-share 隔离需要以分享码分桶，而分享码在鉴权前
// 由调用方提供，会被用来灌满限流表（见下方 rateKey 注释）。
const rateLimitPerMin = 60

// ---------- 速率限制（内存 token bucket / 固定窗口） ----------

// rateKey 的第二维是**固定桶名**（share / sub-verify），不是分享码。
//
// 【安全修复 2026-12-12】此前第二维是 URL 路径里的分享码：路由只要求 ?code=
// 与路径里的 code 一致，于是匿名攻击者把两处填成同一个随机串即可无限新建条目
// （不消耗 bcrypt、不受任何前置凭据限制）。每个新条目的窗口都是「刚刚」，
// 10 分钟清理条件一条都不成立，表能被灌到 10000+ 条并稳定保持超限 ——
// 此后所有「新 key」都被拒绝，包括正常访客的新分享码与 sub-verify 桶，
// 全站分享下载与加密分享验证一起 429。
// 桶名只由本包代码给出，攻击者无法影响，条目数因此收敛为「来源数 × 桶数」。
type rateKey struct {
	source string
	bucket string
}

type rateEntry struct {
	windowStart time.Time
	count       int
}

var (
	rateMu  sync.Mutex
	rateMap = make(map[rateKey]*rateEntry)
	// rateBucketCounts 记录每个桶的条目数：容量守卫按桶判定，
	// 一个桶被打满不会饿死另一个桶（分享下载与分享码验证互不牵连）。
	rateBucketCounts = make(map[string]int)
)

// 限流桶名。只能是固定字面量，禁止传入任何来自请求的值。
const (
	rateBucketShare     = "share"
	rateBucketSubVerify = "sub-verify"
)

// allowRequest 检查请求是否在速率限制内；超限返回 false。
//
// 【修复 2026-11-30】容量上限检查提到函数开头并对所有分支生效。
//
// 原先 `if len(rateMap) > 10000` 的清理块嵌在「新建条目」分支内，
// 且只删除窗口超过 10 分钟的条目。攻击者在 10 分钟内用大量源 IP、对大量
// 不同的分享码发请求时，每次都是「新建 + 窗口新鲜」，清理条件一条都不成立，
// map 可无界增长（实测预置 10001 条后灌 5000 个新 IP → size=15002）。
func allowRequest(source, bucket string) bool {
	now := time.Now()
	key := rateKey{source: source, bucket: bucket}
	rateMu.Lock()
	defer rateMu.Unlock()

	e, ok := rateMap[key]
	if ok {
		if now.Sub(e.windowStart) < time.Minute {
			e.count++
			return e.count <= rateLimitPerMin
		}
		// 窗口已过：原地重置，条目数不变
		e.windowStart = now
		e.count = 1
		return true
	}

	// 容量保护只在该桶要**新建条目**时生效，已有条目永远放行 ——
	// 否则表一满，连正在正常拉取的老访客也一起被拒。
	if rateBucketCounts[bucket] >= rateMapMaxEntries {
		for k, v := range rateMap {
			if k.bucket == bucket && now.Sub(v.windowStart) > 10*time.Minute {
				delete(rateMap, k)
				rateBucketCounts[bucket]--
			}
		}
		// 清理后仍超限：拒绝该桶的新来源，避免无界增长（与 login_throttle 的失败关闭同策略）
		if rateBucketCounts[bucket] >= rateMapMaxEntries {
			return false
		}
	}
	rateMap[key] = &rateEntry{windowStart: now, count: 1}
	rateBucketCounts[bucket]++
	return true
}

// rateMapMaxEntries 是**单个桶**的条目上限（防内存膨胀）。
const rateMapMaxEntries = 10000

// ---------- IP 获取（防伪造） ----------

// getClientIP 返回请求的真实来源（限流、统计、登录退避共用这一处）。
//
// 判据（2026-12-12 重写，R1 收紧）：
//  1. 来源（TCP RemoteAddr）不是可信代理 → 一律以 RemoteAddr 为准，
//     X-Forwarded-For 整体不可信（直连部署下伪造 XFF 完全失效；回环同理，
//     见下）。
//  2. 来源是可信代理（trusted-proxy-ips 命中）→ 从 XFF **右往左**走，
//     跳过全部可信 hop，取第一个非可信地址作为真实客户端。
//     右侧条目由代理追加、不可伪造；左侧条目全由客户端自填，必须永不采信。
//
// R1：回环不再无条件采信 XFF。仅当 127.0.0.1/::1 显式列入
// trusted-proxy-ips 时回环才走第 2 条；trusted 为空时回环返回 127.0.0.1。
// 可信代理 IP 段命中才信 XFF：来源 RemoteAddr 命中精确 IP 或 CIDR 才走第 2 条。
// Cloudflare Tunnel 回源 RemoteAddr=127.0.0.1，不属 CF 边缘 IP 段，
// 必须显式把 127.0.0.1 加入 trusted-proxy-ips 才不塌缩（全体访客同一桶）。
//
// 【安全修复 2026-12-12】旧实现是「从右往左跳过私有候选、继续往左找」，
// 与注释「私有/回环则忽略（防伪造）」正好相反：真实客户端是内网地址时
// （XFF 形如 "1.2.3.4, 192.168.1.50"），真实来源被跳过，函数返回攻击者自填的
// 1.2.3.4 —— 伪造一个公网 IP 即每次请求都是新来源，登录退避形同不设限。
func getClientIP(c *gin.Context) string {
	remoteHost, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		remoteHost = c.Request.RemoteAddr
	}
	return resolveClientIP(remoteHost, c.GetHeader("X-Forwarded-For"))
}

// resolveClientIP 是 getClientIP 的纯函数内核（便于单测，无需构造请求）。
// 规则见 getClientIP 的判据说明。
//
// R1 降级确认：回环仅在显式列入 trusted-proxy-ips 时才采信 XFF；
// trusted 为空时回环返回 127.0.0.1，不采信 XFF。
// 可信代理 IP 段（精确 IP/CIDR）命中才信 XFF。Cloudflare Tunnel 回源
// RemoteAddr=127.0.0.1，不属 CF 边缘段，必须显式把 127.0.0.1/::1 加入
// trusted-proxy-ips 才不塌缩；本机回环反代同理需显式加回环。
func resolveClientIP(remoteHost, xff string) string {
	if !isTrustedProxy(remoteHost) {
		return remoteHost
	}
	if xff == "" {
		return remoteHost
	}
	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		cand := strings.TrimSpace(parts[i])
		if cand == "" {
			continue
		}
		// 候选可能带端口/方括号（如 1.2.3.4:5678、[2001:db8::1]:443）：
		// 先剥成裸 IP 再判，不能因带端口就解析失败而提前塌缩。
		host := stripIPPort(cand)
		if host == "" {
			continue
		}
		// 可信 hop 同样可能带端口/方括号，两种形态都认。
		if isTrustedProxy(host) || isTrustedProxy(cand) {
			continue
		}
		// 非法值不能当限流键（否则每次请求都是「新来源」），继续向左扫描；
		// 全部候选都非法才回退 TCP 来源。
		if net.ParseIP(host) == nil {
			continue
		}
		return host
	}
	return remoteHost
}

// stripIPPort 剥去候选地址的端口与 IPv6 方括号，返回裸 IP 字面量。
// XFF 条目可能是 `1.2.3.4:5678` 或 `[2001:db8::1]:443`，不剥就 ParseIP
// 失败，会把合法客户端误判非法而塌缩回 remoteHost。
func stripIPPort(cand string) string {
	if host, _, err := net.SplitHostPort(cand); err == nil {
		return host
	}
	if strings.HasPrefix(cand, "[") && strings.HasSuffix(cand, "]") {
		return cand[1 : len(cand)-1]
	}
	return cand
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
//
//	T0  保存配置 goroutine → onConfigChange → configureTrustedProxies（正在重建 map）
//	T1  同时到达的登录/管理请求 → getClientIP → isTrustedProxy（读同一个 map）
//	T2  Go 运行时检测到并发 map 读写 → fatal error，**进程直接退出且无法 recover**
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
	if len(config.Current().TrustedProxyIPs) > 0 {
		return
	}
	// 仅公网形态才警告：未配置或显式回环都不算反代部署。
	// 与 gateway / save / 组间引用共用 config.ExternalBaseURL 的同一口径。
	if _, ok := config.ExternalBaseURL(); !ok {
		return
	}
	slog.Warn("已配置公网 public-url 但未配置 trusted-proxy-ips，来源判定不采信 X-Forwarded-For，全体访客将塌缩为回源地址",
		"后果", "隧道回源 RemoteAddr=127.0.0.1 时所有访客共用同一限流/退避桶，一人输错锁全体",
		"建议", "把回源地址显式加入 trusted-proxy-ips：Cloudflare Tunnel 填 127.0.0.1（回源是回环不在 CF 边缘段）；直连 CF 边缘回源再填 CF 边缘 IP 段如 173.245.48.0/20；trusted-proxy-ips 非空但未含回环时同样不采信回环回源，回环需显式列入 trusted-proxy-ips")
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

// validateUnderDir 判断 target 是否位于 dir 之内（且不是 dir 自身）。
//
// 判据收在 utils.WithinDir 一处（全仓唯一的词法判界内核），这里只是 app 包内
// 的旧入口名，保留以让既有调用点与测试不改名。字符串前缀比较（HasPrefix）做不到这件事：
// output/groups/g10/x.yaml 以 output/groups/g1 开头，却是兄弟目录不是子路径；
// 分隔符写法差异（正反斜杠、大小写）也会让前缀比较失真。
func validateUnderDir(dir, target string) bool {
	return utils.WithinDir(dir, target)
}

// resolveUnderDir 在 validateUnderDir 的词法判界之后再按**真实路径**判一次。
//
// APPWEB-7：词法判据只看字面路径，而 Stat / ReadFile / c.File 都会跟随
// 符号链接。组目录内一个指向目录外的软链（或软链目录）就能把文件读出去，
// 词法检查完全看不出来。这里对 base 与 target 都做 EvalSymlinks，
// 再用同一个 Rel 判据比较，并把解析后的路径返回给调用方使用 ——
// 检查与读写必须是同一个路径，否则又留出 TOCTOU 窗口。
//
// ok=false 表示越界或无法解析（目标不存在时也会失败；调用方应已先做过
// 存在性检查，因此这里一律按拒绝处理）。
func resolveUnderDir(dir, target string) (string, bool) {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", false
	}
	if !validateUnderDir(realDir, realTarget) {
		return "", false
	}
	return realTarget, true
}

// resolveGroupFile 把组内相对路径解析为真实文件路径，并确认结果仍落在该组的
// 预期目录内。outputRoot 必须是受信任的输出根（不能是从请求拼出的组目录）：
// 先以 outputRoot 的真实路径构造 groups/<name>，再校验 EvalSymlinks(target)
// 仍位于该目录。组目录自身软链、文件软链逃出组目录、跨组目录链接都会拒绝。
func resolveGroupFile(outputRoot, groupName, relPath string) (string, bool) {
	if groupName == "" || !groupNamePattern.MatchString(groupName) {
		return "", false
	}
	realRoot, err := filepath.EvalSymlinks(outputRoot)
	if err != nil {
		return "", false
	}
	groupDir := filepath.Join(realRoot, "groups", groupName)
	target := filepath.Join(groupDir, relPath)
	if !validateUnderDir(groupDir, target) {
		return "", false
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil || !validateUnderDir(groupDir, realTarget) {
		return "", false
	}
	return realTarget, true
}

// serveShareFile 校验并返回分享文件：
// 鉴权链：码校验 → 分享存在 → 启用 → 未过期 → 文件白名单 → 记统计 → 返回
func serveShareFile(c *gin.Context, code, fileName, clientIP string) {
	// 按分享码查表；码的常量时间比对在路由层（registerGroupShareRoutes）完成。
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

	// 文件白名单 + 分享范围（Files 空 = 全部）：统一由 shareAllows 判定，
	// 与分享页文件列表、订阅直链、通用链接同一口径。
	if !shareAllows(sh, fileName) {
		c.String(http.StatusForbidden, "文件不在分享范围内")
		return
	}

	// 组名白名单（防路径穿越）
	if !groupNamePattern.MatchString(sh.GroupName) && sh.GroupName != "" {
		c.String(http.StatusForbidden, "组名非法")
		return
	}

	// 定位组产物目录
	outRoot := outputDir()
	groupDir := filepath.Join(outRoot, "groups", sh.GroupName)
	if sh.GroupName == "" {
		// 空组名 = 全部组？此处兼容：仅允许根产物目录（实际为 groups 下全部，简化：拒绝）
		c.String(http.StatusForbidden, "分享未绑定组")
		return
	}
	absPath := filepath.Join(groupDir, fileName)
	// 防路径穿越双保险：filepath.Rel 判定目标确实在组目录之内。
	// 不用 strings.HasPrefix 比较 —— 前缀相同不等于子路径，
	// output/groups/g10 也是 output/groups/g1 的字符串前缀（兄弟目录）。
	if !validateUnderDir(groupDir, absPath) {
		c.String(http.StatusForbidden, "非法路径")
		return
	}
	if _, err := os.Stat(absPath); os.IsNotExist(err) {
		// 文件不存在统一 403（与分享不存在/停用同响应，防文件存在性探测）
		c.String(http.StatusForbidden, "分享不存在或已停用")
		return
	}
	// APPWEB-7：词法判界挡不住软链，按真实路径再判一次并使用解析后的路径。
	realPath, ok := resolveGroupFile(outRoot, sh.GroupName, fileName)
	if !ok {
		c.String(http.StatusForbidden, "非法路径")
		return
	}
	absPath = realPath

	// 记录统计（内存累加，定时落盘）
	store.RecordHit(code, clientIP, fileName, c.Request.UserAgent())

	// 返回文件（无缓存，保证拉取总是最新）
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("Pragma", "no-cache")

	// 【安全修复 2026-12-13】对含规则文件的分享在出口再剥一次 token。
	//
	// 落盘时已经剥过（save 层 stripProviderTokens），但那是「写盘那一刻」
	// 的状态：用户可能把 126 模板放进 output/、或用 custom 预设指向外部模板，
	// 甚至直接手工替换了磁盘上的产物。而 /share 路由与 /group 不同 ——
	// 它没有「下载期按当前订阅凭据重写 token」那一层（gateway.go 才有），
	// 因此磁盘上带什么就原样发什么。
	//
	// 在出口兜一次，让所有分享路径与订阅端点的凭据处理保持一致：
	// 无论文件来自哪条链路，分发出去的内容里都不含 token 参数。
	// R3：白名单内九种产物全为文本（.yaml/.json/.conf），统一「读字节→剥离→c.Data」，
	// 读失败直接 500，永不 c.File 回退发未剥原文（TOCTOU/读失败 fail-open）。
	// 白名单无二进制类型（见 shareAllowedFiles），不存在二进制绕过面。
	raw, rerr := os.ReadFile(absPath)
	if rerr != nil {
		slog.Error("分享文件读取失败，拒绝回退发送原文", "file", fileName, "err", rerr)
		c.String(http.StatusInternalServerError, "读取文件失败")
		return
	}
	content := string(raw)
	// 【2026-12-19】mihomo.yaml 的 provider 直链在盘上不含凭据，而 /share
	// 没有 /group 的下载期注入层。这里按分享作用域重写本组 provider 直链，
	// 让客户端刷新 provider 时仍能取到节点，且绝不写入订阅凭据。
	if fileName == "mihomo.yaml" {
		content = renderShareMihomo(content, sh, GetCanonicalBaseURL(c))
	}
	cleaned, stripped := stripSharedTokenParams(content)
	if stripped {
		slog.Warn("分享出口已剥离凭据参数", "file", fileName, "share", maskShareCode(code))
	}
	// Content-Type 必须按实际文件名（扩展名）给：c.String 默认恒为
	// text/plain，singbox.json 也会被标成 text/plain，sing-box 客户端
	// 按 MIME 判断时直接拒绝导入（app-web-6）。
	//
	// 不能按订阅目标（target）传：serveShareAuto 在分享范围回退时会换成
	// 另一个文件，target 与真实文件已不对应，按 target 会给出错配的类型。
	c.Header("Content-Type", shareFileContentType(fileName))
	// 用 c.String 而不是 c.Data：后者要先 []byte(cleaned) 整份复制一次，
	// 而 String 渲染走 io.WriteString；已显式设置 Content-Type，它不会覆盖。
	c.String(http.StatusOK, cleaned)
}

// shareFileContentType 按分享文件扩展名返回 MIME 类型。
//
// 分享白名单内的产物都是文本（yaml/json/conf），只需区分这三种；
// 未知扩展名退回 text/plain，保持与旧行为一致。
func shareFileContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".json":
		return "application/json; charset=utf-8"
	case ".yaml", ".yml":
		return "text/yaml; charset=utf-8"
	default:
		return "text/plain; charset=utf-8"
	}
}

// shareProviderSource 选出分享 mihomo.yaml 内 provider 应指向的节点列表文件。
//
// provider 的内容必须是「含顶层 proxies 的 YAML」：all.yaml / all-raw.yaml
// 正是该形态。两者都不在分享范围（或尚未生成）时退回 mihomo.yaml 自身 ——
// 它同样含顶层 proxies（mergeMihomoTemplate 写入），mihomo 的 provider 解析
// 只读 proxies 字段，可用但会多传一份规则文本。返回空串表示不改写。
func shareProviderSource(sh *Share) string {
	for _, f := range []string{"all.yaml", "all-raw.yaml", "mihomo.yaml"} {
		if shareAllows(sh, f) && groupFileExists(sh.GroupName, f) {
			return f
		}
	}
	// 兜底：范围内一个都还没生成时仍给首个允许项，至少不会把 provider
	// 指回必然 401 的 /group 直链。
	for _, f := range []string{"all.yaml", "all-raw.yaml", "mihomo.yaml"} {
		if shareAllows(sh, f) {
			return f
		}
	}
	return ""
}

// renderShareMihomo 把分享 mihomo.yaml 里的本组 provider 直链改写成
// 分享作用域地址。baseURL 取当前请求的权威基址（public-url 优先）。
func renderShareMihomo(content string, sh *Share, baseURL string) string {
	source := shareProviderSource(sh)
	if source == "" {
		return content
	}
	shareURL := strings.TrimRight(baseURL, "/") + "/share/" + sh.ID + "/" + source +
		"?code=" + url.QueryEscape(sh.ID)
	return rewriteShareProviderURLs(content, sh.GroupName, shareURL)
}

// stripSharedTokenParams 删除文本中所有 URL 查询串形式的凭据参数。
//
// 与 save 包的 stripProviderTokens 共用 utils 语义：键名先百分号解码再
// 与 token/api_key/apikey/key/secret/password 大小写不敏感比对（仅 query 语境）。
// 保证编码形态也剥掉；节点 password 字段本身不经此路径，不误伤。
func stripSharedTokenParams(content string) (string, bool) {
	return utils.StripCredentialQueryParams(content)
}

// serveShareAuto 按 User-Agent 把该分享的产物按对应格式发出去。
//
// 设计目标对齐 Sub-Store 的「一个通用链接通吃所有客户端」：
// 分发方只发这一条地址，后端按客户端类型挑对应的落盘产物。
//
// 为什么不在这里重新转换节点：产物在检测阶段已按 8 种格式落盘，
// 运行时再转一次既费 CPU，又可能与磁盘产物不一致。这里只挑文件。
// 唯一例外是 Base64 节点列表 —— 它不是落盘文件，必须运行时编码。
func serveShareAuto(c *gin.Context, code, clientIP string) {
	targetName, target := resolveSubscriptionTarget(c.Query("target"), c.Request.UserAgent())
	sh, _ := GetShareStore().Get(code)

	// Base64 形态没有落盘产物，走运行时生成分支；它只能由 all.yaml 生成。
	if strings.HasSuffix(targetName, ":runtime") {
		if shareAllows(sh, "all.yaml") {
			serveShareBase64(c, code, clientIP)
			return
		}
		serveShareFile(c, code, sharePreferredFile(sh), clientIP)
		return
	}

	// UA/显式 target 选中的文件不在该分享范围内时退回首选允许文件：
	// 分享范围是硬约束，不能因为客户端类型不同而 403。
	if !shareAllows(sh, target.file) {
		serveShareFile(c, code, sharePreferredFile(sh), clientIP)
		return
	}

	// 其余目标复用文件路由的全套校验（分享启用/过期/白名单/范围/
	// 组名/路径穿越/存在性/统计），一处修改两处受益。
	serveShareFile(c, code, target.file, clientIP)
}

// serveShareBase64 把该组的节点列表编码成 Base64 订阅内容。
//
// Shadowrocket 与 v2rayN/v2rayNG 这类客户端只接受「Base64 编码的一行行
// 节点 URI」，没有其它格式可给。产物里没有这种形态的文件，只能运行时生成。
//
// 输入取 all.yaml（仅 alive 节点），不用 all-raw.yaml：
// 后者含被协议过滤的节点，给出去等于把用户明确排除的协议又塞回去。
func serveShareBase64(c *gin.Context, code, clientIP string) {
	store := GetShareStore()
	sh, ok := store.Get(code)
	if !ok || !sh.Enabled {
		c.String(http.StatusForbidden, "分享不存在或已停用")
		return
	}
	if !sh.ExpiresAt.IsZero() && time.Now().After(sh.ExpiresAt) {
		c.String(http.StatusForbidden, "分享已过期")
		return
	}
	if !groupNamePattern.MatchString(sh.GroupName) || sh.GroupName == "" {
		c.String(http.StatusForbidden, "分享未绑定有效组")
		return
	}
	// all.yaml 必须在该分享的文件范围内（Files 空 = 全部），判据与文件路由同一处。
	if !shareAllows(sh, "all.yaml") {
		c.String(http.StatusForbidden, "文件不在分享范围内")
		return
	}

	// 复用文件路由的真实路径边界校验：先在 outputDir 内拼接，再解析符号链接
	// 并确认仍落在 outputDir 下，最后才读取。避免直接 ReadFile 绕过边界检查。
	store.RecordHit(code, clientIP, "base64", c.Request.UserAgent())
	data, err := readShareGroupFile(sh.GroupName, "all.yaml")
	if err != nil {
		c.String(http.StatusForbidden, "分享不存在或已停用")
		return
	}

	// 从 all.yaml 取节点，转成 URI 列表后整体 Base64。
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Proxies) == 0 {
		c.String(http.StatusServiceUnavailable, "该组暂无可用节点")
		return
	}

	ps := make([]model.Proxy, 0, len(doc.Proxies))
	for _, raw := range doc.Proxies {
		ps = append(ps, model.Normalize(raw))
	}
	uriData, err := producer.Produce(ps, "uri", producer.Options{DeleteUnderscoreFields: true})
	if err != nil || len(uriData) == 0 {
		c.String(http.StatusServiceUnavailable, "该组暂无可用节点")
		return
	}

	encoded := base64.StdEncoding.EncodeToString(uriData)
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("Pragma", "no-cache")
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(encoded))
}

// readShareGroupFile 在完成路径边界校验后读取组产物文件。
// 校验逻辑与 serveShareFile 保持一致：拒绝越界路径、拒绝符号链接逃逸、拒绝目录。
func readShareGroupFile(groupName, fileName string) ([]byte, error) {
	if !groupNamePattern.MatchString(groupName) || groupName == "" {
		return nil, os.ErrPermission
	}
	resolved, ok := resolveGroupFile(outputDir(), groupName, fileName)
	if !ok {
		return nil, os.ErrPermission
	}
	st, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, os.ErrPermission
	}
	return os.ReadFile(resolved)
}

// sharePageFileEntries 构造分享页上的文件列表。
//
// 每个条目带「文件名 + 完整直链 + 内容说明」，让访客一眼看出该选哪个：
// mihomo.yaml 是规则+节点，all.yaml 只有节点，六种转换格式按客户端区分。
//
// 只列磁盘上真实存在的文件：某组若从未产出过 surge.conf（例如零可用轮次
// 跳过了多格式写入），页面上就不该出现一个点了会 403 的按钮。
func sharePageFileEntries(sh *Share, code, base string) []FileEntry {
	prefix := shareURLPrefix(base) + "/share/" + code

	available := map[string]bool{}
	for _, name := range listGroupFiles(sh.GroupName) {
		available[name] = true
	}

	// 顺序即页面上从上到下的展示顺序，把最常用的放前面。
	// 与订阅链接的回退顺序共用 shareFileOrder（shares_api.go），
	// 避免「页面推荐的」和「首推链接指向的」不是同一份文件。

	out := make([]FileEntry, 0, len(shareFileOrder))
	for _, o := range shareFileOrder {
		// 磁盘存在 + 在该分享的文件范围内，两者缺一都会让按钮点了 403。
		if !available[o.File] || !shareAllows(sh, o.File) {
			continue
		}
		out = append(out, FileEntry{
			Name: o.File,
			URL:  prefix + "/" + o.File + "?code=" + url.QueryEscape(code),
			Note: o.Note,
		})
	}
	return out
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

		// R6：首页与文件路由同桶限流（在 store.Get 前），防无限枚举 Oracle。
		ip := getClientIP(c)
		if !allowRequest(ip, rateBucketShare) {
			c.String(http.StatusTooManyRequests, "请求过于频繁")
			return
		}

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

		base := GetCanonicalBaseURL(c)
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
			SubscriptionURL: buildShareSubscriptionLink(sh, base),
			// 通用链接：同一个地址发给任何客户端都能拿到匹配格式，
			// 这是分享页上最该被复制的那个链接。
			UniversalURL: buildShareUniversalLink(sh, base),
			FooterText:   "Shared via SubMatrix",
			ExtraHint:    templateHTML("管理分享见 WebUI「节点分组」页，点击对应组的分享图标。分享码泄漏即可拉取，请妥善保管。"),
			// 列出该组目录下所有可分享的产物，让访客按自己的客户端挑。
			// 默认直链是 mihomo.yaml（规则+节点），其余为各客户端专属格式。
			Files: sharePageFileEntries(sh, code, base),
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
		if !allowRequest(ip, rateBucketShare) {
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

		// 通用订阅链接：/share/<code>/auto 按 User-Agent 自动挑格式。
		//
		// 为什么混在 catch-all 里而不是单独注册 /share/:code/auto：
		// gin 的路由树不允许 catch-all 通配符与同前缀静态段共存，
		// 两者同时注册会在启动时直接 panic（already tested）。
		// auto 本就相当于「按客户端类型选文件名」，并入这里是语义最自然的位置，
		// 且沿用上面全部的鉴权与限速。
		if cleanName == "auto" {
			serveShareAuto(c, code, ip)
			return
		}

		serveShareFile(c, code, cleanName, ip)
	})
}

// templateHTML 辅助：string → template.HTML（避免每个调用点转换）。
func templateHTML(s string) template.HTML {
	return template.HTML(s)
}

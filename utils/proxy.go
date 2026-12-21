package utils

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/metacubex/mihomo/common/convert"
)

// CheckProxyResult 代理检测结果
type CheckProxyResult struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	ProxyUsed string `json:"proxy_used,omitempty"` // 实际检测的代理地址（空值时返回给前端展示）
	Error     string `json:"error,omitempty"`
}

var (
	// IsSysProxyAvailable / IsGhProxyAvailable 是进程级代理可用标志。
	//
	// appcore-5：改 atomic.Bool。原为裸 bool，InitEnvironment（每轮检测入口）写、
	// 拉取策略（proxy/fetch.go/go-routine 读）读， race detector 下是真实数据竞争。
	// IsGhProxyAvailable 同口径一并迁移，避免只修一个半边。
	//
	// ponytail: 全局 env 仍是进程级共享（HTTP_PROXY 等），本批只收竞态面、
	// 不做请求级传递（fix-later）。残留：Unset/Setenv 序列已用 proxyEnvMu
	// 串行化，但「取 env 拼 client」与「改 env」之间仍无隔离，两路并发探测
	// 仍会互相看到对方设的 env 快照——需请求级传递时再根治。
	IsSysProxyAvailable atomic.Bool
	IsGhProxyAvailable  atomic.Bool
)

// proxyEnvMu 串行化进程级代理 env 的 Unset/Setenv 序列（appcore-5）。
// 覆盖 GetSysProxy 与 UnsetAllProxyEnvVars 的全部 env 读写；
// findAvailableSysProxy 的网络探测不在锁内（慢操作不堵 env 临界区）。
var proxyEnvMu sync.Mutex

// ghProxyUsed 是最近一次 GetGhProxy 命中的可用代理串（归一化后形态）。
// appcore-5-1：原写点 config.GlobalConfig.GithubProxy = result.ProxyUsed 删去后，
// 下载侧（updater 策略 2 拼 ghProxy+AssetURL、assets 下载）需要这份命中值。
// 用 atomic.Value[string] 存，不回写无锁共享的 GlobalConfig。
var ghProxyUsed atomic.Value

// commonProxies 常见系统代理端口
var commonProxies = []string{
	"http://127.0.0.1:7890",
	"http://127.0.0.1:7891",
	"http://127.0.0.1:7892",
	"http://127.0.0.1:1080",
	"http://127.0.0.1:1082",
	"http://127.0.0.1:1194",
	"http://127.0.0.1:10808",
	"http://127.0.0.1:10809",
	"http://127.0.0.1:3067",
	"http://127.0.0.1:60011",
}

// IsLoopbackLiteralURL 纯文本判断 URL 是否指向回环字面量，不做 DNS 解析。
//
// 与 IsLocalURL 的区别：IsLocalURL 会解析域名且失败时保守返回 true，
// 只适合「能不能放行」的保守校验；本函数只回答「是不是回环字面量」，
// DNS 故障不会把公网地址误判成本机。回环集合的唯一实现在 config 包
// （import 方向所致），此处转调同口径，避免两份逻辑漂移。
func IsLoopbackLiteralURL(raw string) bool {
	return config.IsLoopbackLiteralURL(raw)
}

// IsLocalURL 判断给定的 URL 是否指向本地/局域网地址
func IsLocalURL(urlStr string) bool {
	// 解析 URL（支持 http://、https://、ws:// 等，也支持不带 scheme 的如 localhost:8080）
	u, err := url.Parse(strings.ToLower(urlStr))
	if err != nil {
		// 如果解析失败，尝试加上 http:// 再试一次（兼容用户直接传 hostname:port）
		if u2, err2 := url.Parse("http://" + urlStr); err2 == nil {
			u = u2
		} else {
			return false
		}
	}

	host := u.Hostname() // 自动提取主机名部分，去掉端口

	// 裸 host（如 example.com、example.com:8080、127.0.0.1:8199）没有 scheme 时，
	// url.Parse 把它放进 Path 或当成 scheme，Hostname() 为空，曾恒命中下方 host=="" 分支判本地。
	// Host 为空时补 http:// 重解析再判；带 scheme 的输入 Host 非空，走原语义不变。
	if host == "" {
		if u2, err2 := url.Parse("http://" + strings.ToLower(urlStr)); err2 == nil {
			host = u2.Hostname()
		}
	}

	if host == "" ||
		host == "localhost" ||
		host == "127.0.0.1" ||
		host == "::1" ||
		host == "0.0.0.0" ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".lan") ||
		!strings.Contains(host, ".") { // 裸主机名如 mypc、MY-PC
		return true
	}

	ip := net.ParseIP(host)
	if ip == nil {
		// 【安全修复 2026-11-10】域名（字面非 IP）必须解析 DNS 验证：
		// 拦截 127.0.0.1.nip.io、169.254.169.254.nip.io 这类「解析到回环/私有的域名」，
		// 修掉 IsLocalURL 只看文本不查 DNS 的 SSRF 绕过（HIGH）。
		// 使用 ResolveIPAddr 走系统 DNS；超时兜底保守拦截（宁可误拦不可漏防）。
		// 超时给足 5 秒：受限网络下境外域名的 DNS 查询偶尔超过 2 秒，
		// 过短超时会把合法订阅源误判成本机地址，触发「组 URL 不允许指向本机地址」。
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		addrs, resErr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if resErr != nil {
			// 解析失败：保守视为本地，拒绝放行（宁严勿松）
			return true
		}
		for _, a := range addrs {
			if IsInternalIP(a.IP) {
				return true
			}
		}
		return false
	}

	return IsInternalIP(ip)
}

// internalPrefixes 特殊用途 IPv4 段，Go 标准库 IsPrivate/IsLoopback 不覆盖这些：
// 0.0.0.0/8 本地量程、192.0.0.0/24 IETF 特殊用途、198.18.0.0/15 基准测试保留、
// 240.0.0.0/4 实验保留（含 255.255.255.255 广播）。fetch guardDialer 与 fallback 拨号共用此口径。
var internalPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// embeddedIPv4 从 IPv6 过渡地址里取出嵌入的 IPv4：
// NAT64 知名前缀 64:ff9b::/96 与 RFC 8215 本地前缀 64:ff9b:1::/48 取末 32 位，
// 6to4 2002::/16 取第 16-48 位。不是这几类返回 nil。
// ::ffff:0:0/96 映射地址已由 net.IP.To4 覆盖，这里不重复处理。
func embeddedIPv4(ip net.IP) net.IP {
	v6 := ip.To16()
	if v6 == nil || ip.To4() != nil {
		return nil
	}
	// 64:ff9b::/96
	if v6[0] == 0x00 && v6[1] == 0x64 && v6[2] == 0xff && v6[3] == 0x9b &&
		v6[4] == 0 && v6[5] == 0 && v6[6] == 0 && v6[7] == 0 &&
		v6[8] == 0 && v6[9] == 0 && v6[10] == 0 && v6[11] == 0 {
		return net.IPv4(v6[12], v6[13], v6[14], v6[15])
	}
	// 64:ff9b:1::/48（RFC 8215，IPv4 同样在末 32 位）
	if v6[0] == 0x00 && v6[1] == 0x64 && v6[2] == 0xff && v6[3] == 0x9b &&
		v6[4] == 0x00 && v6[5] == 0x01 {
		return net.IPv4(v6[12], v6[13], v6[14], v6[15])
	}
	// 2002::/16（6to4，第 16-48 位是嵌入的 IPv4）
	if v6[0] == 0x20 && v6[1] == 0x02 {
		return net.IPv4(v6[2], v6[3], v6[4], v6[5])
	}
	return nil
}

// IsInternalIP 判断 IP 是否属于「不应对其发起出站请求」的内网/特殊段。
//
// 这是全仓唯一的判定入口。此前 utils.IsLocalURL、check/dialguard.go 的
// isDangerousIP、proxy/fetch.go 的 guardDialer 三处各自调用 ip.IsPrivate()，
// 而 Go 的 IsPrivate() 只覆盖 RFC1918 三段（10/8、172.16/12、192.168/16）
// 与 RFC4193 的 fc00::/7，**不含 100.64.0.0/10（运营商级 NAT，CGNAT）**。
// 部分云内网与 Docker 自定义网段也用该段，于是「内网端口扫描」的防线在那里是缺口。
// 统一到这里后，任何调整只需改一处，不会再制造口径分叉。
//
// NAT64/6to4 过渡地址先还原嵌入的 IPv4 再判定（config-utils-r3）：
// 这类地址在对应网络里会被路由到嵌入的 IPv4 目标，不还原就等于给内网开了后门。
func IsInternalIP(ip net.IP) bool {
	if ip == nil {
		return true // 解析失败按不可信处理
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if embedded := embeddedIPv4(ip); embedded != nil && IsInternalIP(embedded) {
		return true
	}
	if addr, ok := netip.AddrFromSlice(ip.To4()); ok {
		for _, p := range internalPrefixes {
			if p.Contains(addr) {
				return true
			}
		}
	}
	return false
}
func IsValidGitHubToken(token string) bool {
	token = strings.TrimSpace(token)
	// GitHub Token 的最低长度通常为 40 位（Classic Token）
	if len(token) < 40 {
		return false
	}

	// 常见的 GitHub Token 前缀
	prefixes := []string{
		"ghp_",        // Personal Access Token (Classic)
		"github_pat_", // Fine-grained Personal Access Token
		"gho_",        // OAuth Access Token
		"ghu_",        // GitHub App user-to-server token
		"ghs_",        // GitHub App server-to-server token
		"ghr_",        // GitHub App refresh token
	}

	for _, prefix := range prefixes {
		if strings.HasPrefix(token, prefix) {
			return true
		}
	}
	return false
}

// InjectGitHubToken 安全地向官方域名注入 Token
func InjectGitHubToken(req *http.Request, token string) {
	if !IsValidGitHubToken(token) {
		// Token 不合法或为空，直接跳过
		return
	}

	// 用 Hostname() 而不是 Host：后者含端口（github.com:443），
	// 会让 host == "github.com" 这类精确比较永远不成立。
	host := strings.ToLower(req.URL.Hostname())
	// 仅对 GitHub 官方域名及其子域注入，严防 Token 泄露给第三方（如 ghproxy 等）
	//
	// 【安全修复 2026-11-30】`githubusercontent.com` 分支原先**没有点边界**：
	// `strings.HasSuffix(host, "githubusercontent.com")` 会命中
	// notgithubusercontent.com / evil-githubusercontent.com / mygithubusercontent.com
	// 这些任何人可注册的普通域名，把 Token 明文发给它们。
	// 同仓 proxy/fetch.go 的 isGitHubRequest 用的是精确白名单，两处口径必须一致。
	// 现补上点边界（与 .github.com 那条同款）；"githubusercontent.com" 裸域名
	// 本身并不存在，因此只需匹配 ".githubusercontent.com"。
	if host == "github.com" ||
		host == "api.github.com" ||
		strings.HasSuffix(host, ".github.com") ||
		strings.HasSuffix(host, ".githubusercontent.com") {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}
}

// GetSysProxy 检测系统代理是否可用，并设置环境变量
//
// appcore-5：本函数只返回探测结论并落 env + atomic 标志，绝不再回写
// GlobalConfig.SystemProxy——那是用户配置（加载/保存路径拥有），探测的
// 临时命中值写回全局会与保存/重载并发整结构覆盖互撞，且会在下次保存
// 时被当成用户值持久化。调用方需要代理串请读 env 或本函数快照返回值对齐。
func GetSysProxy() bool {
	proxyEnvMu.Lock()
	unsetAllProxyEnvVarsLocked()
	proxyEnvMu.Unlock()

	// "direct" 是显式禁用系统代理的硬开关，不再回退自动探测常见端口。
	if isDirectProxyConfig(config.GlobalConfig.SystemProxy) {
		slog.Info("系统代理已禁用", "strategy", "direct")
		IsSysProxyAvailable.Store(false)
		return false
	}

	// 优先使用配置文件中的代理，其次检测常见端口
	// ponytail: 探测在锁外跑（网络 IO 秒级），env 的 Unset/Setenv 序列各自
	// 在 proxyEnvMu 内成段完成，探测期间 env 可见性由调用序保证而非锁。
	proxy := findAvailableSysProxy(config.GlobalConfig.SystemProxy, commonProxies)
	if proxy != "" {
		proxyEnvMu.Lock()
		os.Setenv("HTTP_PROXY", proxy)
		os.Setenv("HTTPS_PROXY", proxy)
		os.Setenv("http_proxy", proxy)
		os.Setenv("https_proxy", proxy)
		os.Setenv("ALL_PROXY", proxy)
		proxyEnvMu.Unlock()

		slog.Debug("系统代理", "proxy", proxy)
		IsSysProxyAvailable.Store(true)
		return true
	}

	proxyEnvMu.Lock()
	unsetAllProxyEnvVarsLocked()
	proxyEnvMu.Unlock()
	slog.Debug("未找到可用代理，清除代理环境变量")
	IsSysProxyAvailable.Store(false)
	return false
}

func isDirectProxyConfig(proxy string) bool {
	return strings.EqualFold(strings.TrimSpace(proxy), "direct")
}

// UnsetAllProxyEnvVars 清理所有可能的代理环境变量
//
// appcore-5：序列在 proxyEnvMu 内成段完成，与 GetSysProxy 的 Setenv 互斥。
// 本批最小收口：不再碰 GlobalConfig（仅清 env + 标志由调用方负责），
// 请求级传递仍是残留竞态面（见 proxyEnvMu 注释的 fix-later 说明）。
func UnsetAllProxyEnvVars() {
	proxyEnvMu.Lock()
	defer proxyEnvMu.Unlock()
	unsetAllProxyEnvVarsLocked()
}

// proxyEnvKeys 是会被清掉的全部代理 env 键（与 unsetAllProxyEnvVarsLocked 同集）。
var proxyEnvKeys = []string{
	"HTTP_PROXY", "http_proxy",
	"HTTPS_PROXY", "https_proxy",
	"ALL_PROXY", "all_proxy",
	"NO_PROXY", "no_proxy",
}

// ProxyEnvSnapshot 是一次 env 快照：值 + 是否原本存在。
type ProxyEnvSnapshot map[string]proxyEnvEntry

type proxyEnvEntry struct {
	value  string
	exists bool
}

// SnapshotProxyEnv 在 proxyEnvMu 内成段读取全部代理 env（含未设置状态）。
// APPCORE-08：策略段清 env 前先快照，整段跑完再恢复，禁止无条件清全局 env 不恢复。
func SnapshotProxyEnv() ProxyEnvSnapshot {
	proxyEnvMu.Lock()
	defer proxyEnvMu.Unlock()
	snap := make(ProxyEnvSnapshot, len(proxyEnvKeys))
	for _, k := range proxyEnvKeys {
		v, ok := os.LookupEnv(k)
		snap[k] = proxyEnvEntry{value: v, exists: ok}
	}
	return snap
}

// RestoreProxyEnv 在 proxyEnvMu 内成段把 env 还原为快照逐字原样（含未设置状态）。
func RestoreProxyEnv(snap ProxyEnvSnapshot) {
	if snap == nil {
		return
	}
	proxyEnvMu.Lock()
	defer proxyEnvMu.Unlock()
	for _, k := range proxyEnvKeys {
		e, ok := snap[k]
		if !ok || !e.exists {
			os.Unsetenv(k)
			continue
		}
		os.Setenv(k, e.value)
	}
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.CloseIdleConnections()
	}
}

// unsetAllProxyEnvVarsLocked 是 UnsetAllProxyEnvVars 的锁内实现，
// 调用方必须已持有 proxyEnvMu。
func unsetAllProxyEnvVarsLocked() {
	for _, key := range []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
		"NO_PROXY", "no_proxy",
	} {
		os.Unsetenv(key)
	}
	// 强制关闭 HTTP 空闲长连接，确保代理环境变量更改立即对后续的默认 Client 生效
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.CloseIdleConnections()
	}
}

// FindBestGhProxyResult 查找最佳 GhProxy 的结果结构体
type FindBestGhProxyResult struct {
	OK        bool    `json:"ok"`
	ProxyUsed string  `json:"proxy_used,omitempty"`
	LatencyMS int64   `json:"latency_ms,omitempty"`
	SpeedKBps float64 `json:"speed_kbps,omitempty"`
	Error     string  `json:"error,omitempty"`
	FromGroup bool    `json:"-"` // 用于标记是否来自代理组，严格保持原有的日志打印逻辑
}

// uniqueStrings 字符串切片去重过滤空值
func uniqueStrings(input []string) []string {
	u := make([]string, 0, len(input))
	m := make(map[string]bool)
	for _, val := range input {
		val = strings.TrimSpace(val)
		if val != "" && !m[val] {
			m[val] = true
			u = append(u, val)
		}
	}
	return u
}

// FindBestGhProxy 从单一配置和组配置中检测并找出最佳的 GitHub 代理
// isManual: 标识是否为前端 WebUI 手动触发
func FindBestGhProxy(manualProxy string, isManual bool) FindBestGhProxyResult {
	var ghProxy string
	var GhProxyGroup []string

	if isManual {
		if manualProxy != "" {
			// 场景 A: 前端输入框有明确的值，只测这一个
			ghProxy = manualProxy
			GhProxyGroup = nil
		} else {
			// 场景 B: 前端输入框被清空，说明用户对当前保存的值不满意
			// 强制跳过单测，把原来保存的值放进组里，和组内代理一起并发赛跑！
			ghProxy = ""
			GhProxyGroup = append([]string{}, config.GlobalConfig.GithubProxyGroup...)
			if config.GlobalConfig.GithubProxy != "" {
				GhProxyGroup = append(GhProxyGroup, config.GlobalConfig.GithubProxy)
			}
			GhProxyGroup = uniqueStrings(GhProxyGroup) // 去重
		}
	} else {
		// 场景 C: 后端定时或自动发起的常规检测
		ghProxy = config.GlobalConfig.GithubProxy
		GhProxyGroup = config.GlobalConfig.GithubProxyGroup
	}

	if ghProxy == "" && len(GhProxyGroup) == 0 {
		return FindBestGhProxyResult{Error: "未配置 GitHub 代理"}
	}

	// 1. 如果有单独的代理需要测（场景 A 和 C 都会走到这）
	if ghProxy != "" {
		start := time.Now()
		if ok, normalized, speed := checkGhProxyAvailable(ghProxy); ok {
			cost := time.Since(start)
			return FindBestGhProxyResult{
				OK:        true,
				ProxyUsed: normalized,
				LatencyMS: cost.Milliseconds(),
				SpeedKBps: speed,
				FromGroup: false,
			}
		}
		// 如果是前端手动指定的值（场景 A），一旦失败直接返回，不再测组
		if isManual && manualProxy != "" {
			return FindBestGhProxyResult{Error: "指定的 GitHub 代理检测失败"}
		}
	}

	// 2. 并发检测组内代理（场景 B 和 场景 C 失败后会走到这）
	if len(GhProxyGroup) > 0 {
		slog.Debug("开始并发检测 GhProxyGroup 内的代理")

		type result struct {
			proxy     string
			ok        bool
			cost      time.Duration
			speedKBps float64
		}

		score := func(r result) float64 {
			latencyScore := 1.0 / r.cost.Seconds()
			return r.speedKBps*0.7 + latencyScore*0.3
		}

		resultCh := make(chan result, len(GhProxyGroup))
		var wg sync.WaitGroup

		for _, proxy := range GhProxyGroup {
			wg.Add(1)
			go func(p string) {
				defer wg.Done()
				start := time.Now()
				ok, normalized, speedKBps := checkGhProxyAvailable(p)
				cost := time.Since(start)
				resultCh <- result{proxy: normalized, ok: ok, cost: cost, speedKBps: speedKBps}
			}(proxy)
		}

		go func() {
			wg.Wait()
			close(resultCh)
		}()

		var best result
		var bestScore float64
		for r := range resultCh {
			if r.ok {
				if s := score(r); s > bestScore {
					bestScore = s
					best = r
				}
			}
		}

		if best.ok {
			return FindBestGhProxyResult{
				OK:        true,
				ProxyUsed: best.proxy,
				LatencyMS: best.cost.Milliseconds(),
				SpeedKBps: best.speedKBps,
				FromGroup: true, // 标记为来自代理组
			}
		}
	}

	return FindBestGhProxyResult{Error: "所有配置的 GitHub 代理均不可用"}
}

// findBestGhProxyForTest 仅供测试注入替身（生产恒 nil）。
var findBestGhProxyForTest func(manualProxy string, isManual bool) FindBestGhProxyResult

// SetFindBestGhProxyForTest 注入替身（仅测试用）；传 nil 还原。
func SetFindBestGhProxyForTest(f func(manualProxy string, isManual bool) FindBestGhProxyResult) {
	findBestGhProxyForTest = f
}

// GetGhProxy 检测 github 代理是否可用。
// appcore-5-1：与 GetSysProxy 同口径，不回写 GlobalConfig.GithubProxy——
// GlobalConfig 是无锁整结构替换的共享态，并发回写会与 loadConfig 的
// *GlobalConfig = newConfig 撞车（半新半旧）；可用代理只走 IsGhProxyAvailable
// 原子标记，下载侧需要代理串时经 FindBestGhProxyResult.ProxyUsed 取（
// CheckUpdateAndRestart 的 ghProxy 拼接需同步改为取结果值，见 updater.go）。
func GetGhProxy() bool {
	// 配置未加载时直接判不可用：本函数会被 updater 的后台 goroutine 调用，
	// 而 goroutine 可能晚于启动它的测试/请求执行，此时 GlobalConfig 可能已被
	// 置空（测试隔离或关闭流程）。与 authMiddleware 的 nil 保护同一模式。
	cfg := config.GlobalConfig
	if cfg == nil {
		IsGhProxyAvailable.Store(false)
		return false
	}
	if cfg.GithubProxy == "" && len(cfg.GithubProxyGroup) == 0 {
		slog.Debug("未配置 githubproxy，将不使用 githubproxy")
		IsGhProxyAvailable.Store(false)
		return false
	}

	// 后端自动调用时，isManual 传 false，走常规逻辑
	findBest := FindBestGhProxy
	if findBestGhProxyForTest != nil {
		findBest = findBestGhProxyForTest
	}
	result := findBest("", false)

	if result.OK {
		// appcore-5-1：命中值存 atomic 快照供下载侧读取，不回写 GlobalConfig。
		ghProxyUsed.Store(result.ProxyUsed)

		if result.FromGroup {
			cost := time.Duration(result.LatencyMS) * time.Millisecond
			if cost.Milliseconds() < 1000 {
				slog.Info("最佳GitHub代理", "URL", result.ProxyUsed,
					"耗时", strconv.FormatInt(cost.Milliseconds(), 10)+"ms",
					"速度", strconv.FormatFloat(result.SpeedKBps, 'f', 1, 64)+"KB/s",
				)
			} else {
				slog.Info("最佳GitHub代理", "URL", result.ProxyUsed,
					"耗时", strconv.FormatFloat(cost.Seconds(), 'f', 2, 64)+"s",
					"速度", strconv.FormatFloat(result.SpeedKBps, 'f', 1, 64)+"KB/s",
				)
			}
		} else {
			slog.Debug("GitHub代理", "normalized", result.ProxyUsed)
		}

		IsGhProxyAvailable.Store(true)
		return true
	}

	slog.Debug("未找到可用的 GitHubProxy，将不使用 GitHubProxy")
	IsGhProxyAvailable.Store(false)
	return false
}

// GithubProxyUsed 返回最近一次 GetGhProxy 命中的可用代理串（归一化后，
// 带尾斜杠）。未命中过返回空串。下载侧拼 ghProxy+AssetURL 时用它，
// 不再读可能已被重载替换的 GlobalConfig.GithubProxy（appcore-5-1）。
func GithubProxyUsed() string {
	if v := ghProxyUsed.Load(); v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// normalizeGhProxy 把 GitHub 代理串归一成可直接拼接的形态：
// 缺 scheme 补 https://，缺尾斜杠补 /，空串返回空串。
//
// 探测（checkGhProxyAvailable）与实际拼接（WarpURL）必须共用同一口径，
// 否则会出现「探测成功、拼出的却是非法 URL」的断链（config-utils-r4）。
func normalizeGhProxy(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "https://" + s
	}
	return s
}

// checkGhProxyAvailable 检查指定的 githubproxy 是否可用，并返回处理后的地址和速度
func checkGhProxyAvailable(githubProxy string) (bool, string, float64) {
	githubProxy = normalizeGhProxy(githubProxy)
	if githubProxy == "" {
		return false, githubProxy, 0
	}

	const (
		testTarget = "https://raw.githubusercontent.com/golang/go/080aa8e9647e5211650f34f3a93fb493afbe396d/src/net/http/transport.go"
		// curl -L "https://raw.githubusercontent.com/golang/go/080aa8e9647e5211650f34f3a93fb493afbe396d/src/net/http/transport.go" | sha256sum
		expectedHash = "cbb44007f7cc4cd862acfdb70fbbf5bd89cd800de78a2905bfbc71900e7639e2"
		minSizeBytes = 50 * 1024
	)

	testURL := githubProxy + testTarget

	// 地址来自配置或请求，拨号点必须复核并限制重定向（见 newProbeClient）。
	client := newProbeClient(nil, true)

	// 1. 手动创建 Request 对象，以便后续修改 Header
	req, err := http.NewRequest("GET", testURL, nil)
	if err != nil {
		return false, githubProxy, 0
	}

	// 2. 判断并安全注入 Token
	token := config.GlobalConfig.GithubToken
	if IsValidGitHubToken(token) {
		InjectGitHubToken(req, token)
	}

	start := time.Now()
	// 3. 使用 client.Do 发送带 Header 的请求，而不是 client.Get
	resp, err := client.Do(req)
	if err != nil {
		return false, githubProxy, 0
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false, githubProxy, 0
	}

	hasher := sha256.New()
	n, err := io.Copy(hasher, resp.Body)
	if err != nil {
		return false, githubProxy, 0
	}

	if n < minSizeBytes {
		return false, githubProxy, 0
	}

	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if actualHash != expectedHash {
		slog.Debug("ghproxy 内容校验失败",
			"proxy", githubProxy,
			"actual", actualHash,
		)
		return false, githubProxy, 0
	}

	elapsed := time.Since(start).Seconds()
	speedKBps := float64(n) / elapsed / 1024

	return true, githubProxy, speedKBps
}

// probeMaxRedirects 探测请求允许的最大重定向次数。
// 探测目标是固定公网地址，正常情况零跳或一跳；超过上限即判探测失败，
// 防止恶意代理/上游用重定向链拖住探测或把请求引向别处。
const probeMaxRedirects = 4

// probeDialControl 在连接建立前校验已解析的目标 IP，拒绝私网/回环/链路本地等
// 不可出站地址。与 proxy/fetch.go 的 guardDialer 同一思路：Control 拿到的是
// 真正要连的 IP:port，预检查与拨号之间的 DNS rebinding 没有时间窗口。
// utils 不能反向依赖 proxy，故在此独立实现；内网口径复用 IsInternalIP（全仓唯一实现）。
func probeDialControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("拒绝拨号：无法解析目标地址 %s", address)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("拒绝拨号：无法确认目标地址 %s", address)
	}
	if IsInternalIP(ip) {
		return fmt.Errorf("拒绝连接到本机/内网地址: %s", ip)
	}
	return nil
}

// probeCheckRedirect 限制探测请求的重定向：次数上限 + 不得跨主机。
// 跨主机跳转是 SSRF 的常见载体（恶意代理 302 到内网地址），
// 同一主机的跳转（CDN 内部跳转等）仍放行。
func probeCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= probeMaxRedirects {
		return fmt.Errorf("重定向次数超过上限 %d", probeMaxRedirects)
	}
	if len(via) > 0 && !sameProbeHost(req.URL, via[0].URL) {
		return fmt.Errorf("拒绝跨主机重定向: %s -> %s", via[0].URL.Hostname(), req.URL.Hostname())
	}
	return nil
}

// sameProbeHost 比较两个 URL 的主机名：大小写不敏感，忽略末尾点与端口。
func sameProbeHost(a, b *url.URL) bool {
	norm := func(u *url.URL) string {
		if u == nil {
			return ""
		}
		return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	}
	return norm(a) == norm(b)
}

// newProbeClient 构造探测客户端。
//
// guarded 为 true 时（目标地址来自 HTTP 请求的路径，如 /api/proxy/check 与
// check-github）：拨号点做私网守卫，并限制重定向次数与跨主机。检查时解析过一次
// DNS 不代表拨号时还是同一结果，守卫必须在真正连接前按最终 IP 复核。
//
// guarded 为 false 时保持原有行为，供内部探测使用：系统代理通常就是本机进程
// （127.0.0.1:7890），一刀切拦截会让系统代理探测永远失败。
func newProbeClient(proxyURL *url.URL, guarded bool) *http.Client {
	transport := &http.Transport{
		// 探针必须校验证书，防中间人伪造可用代理
		TLSClientConfig: &tls.Config{InsecureSkipVerify: false},
	}
	if proxyURL != nil {
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	if guarded {
		transport.DialContext = (&net.Dialer{
			Timeout: 10 * time.Second,
			Control: probeDialControl,
		}).DialContext
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   15 * time.Second,
	}
	if guarded {
		client.CheckRedirect = probeCheckRedirect
	}
	return client
}

// isSysProxyAvailable 并发检测代理是否可用
// 要求 Google 204 和 GitHub Raw 两个检测目标都成功
func isSysProxyAvailable(ctx context.Context, proxy string) bool {
	return isSysProxyAvailableWith(ctx, proxy, false)
}

// isSysProxyAvailableWith 是探测内核。guarded 语义见 newProbeClient：
// /api/proxy/check 传 true；内部系统代理探测传 false。
func isSysProxyAvailableWith(ctx context.Context, proxy string, guarded bool) bool {
	proxyURL, err := url.Parse(proxy)
	if err != nil {
		return false
	}

	client := newProbeClient(proxyURL, guarded)

	// 检测目标列表
	testURLs := []struct {
		url        string
		expectCode int
	}{
		{"http://www.gstatic.com/generate_204", http.StatusNoContent},                           // 204
		{"https://raw.githubusercontent.com/github/gitignore/main/Go.gitignore", http.StatusOK}, // 200
	}

	var wg sync.WaitGroup
	results := make(chan bool, len(testURLs))

	// 并发检测
	for _, t := range testURLs {
		wg.Add(1)
		go func(target string, expect int) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, "GET", target, nil) // 传入 ctx
			if err != nil {
				results <- false
				return
			}
			req.Header.Set("User-Agent", convert.RandUserAgent())
			resp, err := client.Do(req)
			if err != nil {
				results <- false
				return
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body) // 确保读完
			results <- (resp.StatusCode == expect)
		}(t.url, t.expectCode)
	}

	// 等待所有检测完成
	wg.Wait()
	close(results)

	// 必须全部成功
	for ok := range results {
		if !ok {
			return false
		}
	}
	return true
}

// findAvailableSysProxy 优先检测配置文件中的代理，不可用则并发检测常见端口
func findAvailableSysProxy(configProxy string, candidates []string) string {
	// Step 1: 优先检测配置文件中的代理
	// 用独立 ctx 避免影响后续并发检测
	stepCtx, stepCancel := context.WithCancel(context.Background())
	defer stepCancel()
	if configProxy != "" && isSysProxyAvailable(stepCtx, configProxy) {
		return configProxy
	}

	// Step 2: 并发检测候选代理，找到第一个即取消其余
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resultCh := make(chan string, 1)
	var wg sync.WaitGroup

	for _, proxy := range candidates {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			if isSysProxyAvailable(ctx, p) {
				select {
				case resultCh <- p: // 只取第一个可用的
					cancel() // 通知其余 goroutine 退出
				default:
				}
			}
		}(proxy)
	}

	// 等待所有 goroutine 完成后关闭 channel
	go func() {
		wg.Wait()
		close(resultCh)
	}()

	// 返回第一个可用代理
	if proxy, ok := <-resultCh; ok {
		return proxy
	}
	return ""
}

// CheckProxy 支持前端手动检测系统代理可用性，获取可用系统代理
func CheckProxy(proxyAddr string) CheckProxyResult {
	const timeout = 15 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// requested 记录地址是否由调用方显式指定：只有这种地址来自外部输入，
	// 需要拨号守卫；自动探测出的本机代理是程序自己的候选列表。
	requested := proxyAddr

	// 空值 → 先看启动时是否已探测到，没有则现场探测一次
	if proxyAddr == "" {
		detected := config.GlobalConfig.SystemProxy

		// 已探测到且非 direct，直接用
		if detected != "" && !isDirectProxyConfig(detected) {
			proxyAddr = detected
		} else {
			// 现场探测常见端口
			found := findAvailableSysProxy("", commonProxies)
			if found == "" {
				return CheckProxyResult{
					Error: "未检测到可用的系统代理，请确认代理程序正在运行",
				}
			}
			proxyAddr = found
		}
	}

	// direct → 前端已隐藏按钮，后端防御处理
	if isDirectProxyConfig(proxyAddr) {
		return CheckProxyResult{Error: "直连模式，无需代理检测"}
	}

	if _, err := url.Parse(proxyAddr); err != nil {
		return CheckProxyResult{Error: "代理地址格式无效: " + err.Error()}
	}

	start := time.Now()
	// 调用方显式给了代理地址时（HTTP 请求路径）拨号点必须复核私网并限制重定向；
	// 自动探测出来的本机代理（commonProxies 全是 127.0.0.1）走原有不设防路径，
	// 否则系统代理探测会永远失败。
	ok := isSysProxyAvailableWith(ctx, proxyAddr, requested != "")
	latency := time.Since(start).Milliseconds()

	if ok {
		return CheckProxyResult{OK: true, LatencyMS: latency, ProxyUsed: proxyAddr}
	}
	return CheckProxyResult{
		ProxyUsed: proxyAddr,
		Error:     fmt.Sprintf("代理不可用（%s）", proxyAddr),
	}
}

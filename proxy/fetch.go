package proxies

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/proxy/parse"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/metacubex/mihomo/common/convert"
)

// 日期占位符正则表达式
var (
	dateRegexes = []struct {
		re     *regexp.Regexp
		format string
	}{
		// 1. 完整年月日组合格式（长匹配优先）
		{regexp.MustCompile(`(?i)(\$\{ymd\}|\{ymd\}|\$\{yyyymmdd\}|\{yyyymmdd\}|%Y%m%d|\[yyyymmdd\])`), "20060102"},
		{regexp.MustCompile(`(?i)(\$\{y-m-d\}|\{y-m-d\}|\$\{yyyy-mm-dd\}|\{yyyy-mm-dd\}|%Y-%m-%d|\[yyyy-mm-dd\])`), "2006-01-02"},
		{regexp.MustCompile(`(?i)(\$\{y_m_d\}|\{y_m_d\}|\$\{yyyy_mm_dd\}|\{yyyy_mm_dd\}|%Y_%m_%d|\[yyyy_mm_dd\])`), "2006_01_02"},
		{regexp.MustCompile(`(?i)(\$\{y/m/d\}|\{y/m/d\}|\$\{yyyy/mm/dd\}|\{yyyy/mm/dd\}|%Y/%m/%d|\[yyyy/mm/dd\])`), "2006/01/02"},

		// 2. 四位年份 (2006)
		{regexp.MustCompile(`(?i)(\$\{yyyy\}|\{yyyy\}|\$\{yy\}|\{yy\}|\$\{y\}|\{y\}|%Y|\[yyyy\])`), "2006"},

		// 3. 两位月份——仅花括号/方括号变体；裸 %m 由 bareCodeRegexes 处理
		{regexp.MustCompile(`(?i)(\$\{mm\}|\{mm\}|\[mm\])`), "01"},
		// 一位月份 (1)
		{regexp.MustCompile(`(?i)(\$\{m\}|\{m\}|\[m\])`), "1"},

		// 4. 两位日期——同上；裸 %d 由 bareCodeRegexes 处理
		{regexp.MustCompile(`(?i)(\$\{dd\}|\{dd\}|\[dd\])`), "02"},
		// 一位日期 (2)
		{regexp.MustCompile(`(?i)(\$\{d\}|\{d\}|\[d\])`), "2"},
	}

	// bareDateCodeRe 处理裸 %m / %d（含它们相邻连写的形式）。
	//
	// 【修复 2026-12-04】实测 `https://x/sub?x=%d0%bf%d1%81`
	// （UTF-8 中文的 percent-encoded 形态）里 `%d0` 的前两字符 `%d`
	// 被替换成当天的日号，URL 变成 `040%bf041%81` 彻底损坏。
	// 机场订阅地址出现 percent-encoded 路径是常态，这不是理论风险。
	//
	// Go regexp 不支持 lookahead，因此用「捕获组 + 显式尾随字符」表达：
	// 尾随字符必须不是十六进制（或已到末尾），替换时把它原样保留（$2）。
	//
	// 捕获组写成 `(?:%[ymd])+` 而不是单个 `%[md]`：`%m%d` 这种相邻写法
	// （不带年份的日期订阅格式）若逐个替换，第一个匹配的尾随字符正好是
	// 下一个占位符的 `%`，它会随 $2 被原样保留，结果变成 `12%04`。
	// 整段序列一次匹配、逐码拼接，才能得到 `1204`。反向的 `%d%m` 同理。
	//
	// 裸 `%y` 不在其中：`(?i)` 下它本来就被四位年份的 `%Y` 先匹配掉
	// （既有行为，`%y` 产出四位年份）。`%Y%m%d` 组合形式由第 1 组处理。
	bareDateCodeRe = regexp.MustCompile(`(?i)((?:%[ymd])+)([^0-9a-f]|$)`)
)

const (
	warnLimitSize = 20 << 20

	// maxPreallocBytes 按 Content-Length 预分配缓冲区的上限
	maxPreallocBytes = 32 << 20

	// sniffBytes 读取响应体开头这么多字节，用于尽早识别“明显不是订阅”的二进制内容。
	sniffBytes = 1024

	// dialTimeout 建立 TCP 连接（含 DNS 解析）的最长耗时。
	//
	// 原实现的 Transport 没有设置拨号超时，对黑洞地址（SYN 被丢弃）只能等到
	// 整个请求超时（>=10s）才放弃；死链越多，被白白占用的并发槽位越多。
	dialTimeout = 10 * time.Second

	// tlsHandshakeTimeout TLS 握手最长耗时。
	tlsHandshakeTimeout = 10 * time.Second

	// hostBreakerTTL 主机熔断的有效期。到期后会重新放行探测一次。
	hostBreakerTTL = 3 * time.Minute
)

var (
	// errNotText 响应体头部含 NUL 字节：二进制文件（图片/压缩包/可执行文件等），不可能是订阅。
	errNotText           = errors.New("响应内容为二进制数据，不是有效订阅")
	errEmptySubscription = errors.New("订阅响应内容为空")

	// errTooLarge 订阅文件超过 maxSubscriptionBytes。
	errTooLarge = errors.New("订阅文件过大")
)

// currentMaxSubscriptionBytes 直接从全局配置中读取文件大小限制
func currentMaxSubscriptionBytes() int64 {
	if config.GlobalConfig != nil && config.GlobalConfig.SubUrlMaxSizeMB > 0 {
		return int64(config.GlobalConfig.SubUrlMaxSizeMB) << 20
	}
	// 兜底安全值：如果配置未正常初始化，则默认使用 50MB
	return 50 << 20
}

// clientMap 用于缓存不同代理策略的 HTTP Client
// key: "direct" 或 proxyUrl (e.g. "http://127.0.0.1:7890")
// clientMapCache 使用 sync.Map 存储复用的 http.Client
// （下方 var 声明处见 101 行）

// testEndpoints 是测试显式登记的「允许指向本机」端点（host:port）。
//
// 为什么需要它：guardDialer 的白名单在生产环境只放行本程序的监听端口，
// 而 httptest.Server 用的是随机端口。若测试无法登记自己的端口，
// 所有「拉取本地测试服务器」的用例都会被 SSRF 防护拦下——
// 这会逼着人把防护改回「放行整个 127.0.0.1」，等于废掉它。
//
// 仅在测试中非空；生产代码没有任何写入路径。
var (
	testEndpointsMu sync.RWMutex
	testEndpoints   = make(map[string]bool)
)

// RegisterLocalEndpointForTest 把 host:port 登记进拉取白名单。
// 仅供测试使用（测试服务器使用随机端口，无法写进配置的 listen-port）。
// 返回一个注销函数，调用方应在测试结束时执行。
func RegisterLocalEndpointForTest(hostPort string) (unregister func()) {
	hostPort = strings.TrimSpace(hostPort)
	if hostPort == "" {
		return func() {}
	}
	testEndpointsMu.Lock()
	testEndpoints[hostPort] = true
	testEndpointsMu.Unlock()

	// 缓存里已有旧白名单的 client 会被复用，必须清掉让它重建
	ClearCache()

	return func() {
		testEndpointsMu.Lock()
		delete(testEndpoints, hostPort)
		testEndpointsMu.Unlock()
		ClearCache()
	}
}

// Key: proxyAddr (string), Value: *http.Client
var clientMapCache sync.Map

// failClass 描述一次失败「值不值得再试」。
//
// 原实现只区分 404/410（fatal）与其它，其余一律整轮重试：
// 对“域名不存在 / 拒绝连接 / 证书错误”这类确定性失败，白白重试 (SubUrlsReTry+1) 轮，
// 每轮还要 sleep，且全程占用一个并发槽位，死链一多整体就被拖垮。
type failClass int

const (
	// failTransient 瞬时错误，重试（并换 UA）可能成功：5xx、429、401/403、连接被重置、EOF 等。
	failTransient failClass = iota
	// failTimeout 连接已建立后的超时（等待响应头 / 读取响应体）。
	// 对端可能只是首次生成订阅较慢、二次请求有缓存，所以允许再试一次，再超时就放弃。
	//
	// 连接阶段（拨号 / TLS 握手）的超时不属于此类：对端挂死、黑洞丢包时重试几乎不可能成功，
	// 只会让每个死链额外多占用一整个超时周期，这类超时直接归为 failPermanent，见 classifyTransportError。
	failTimeout
	// failPermanent 确定性失败，重试没有意义：DNS 不存在、拒绝连接、证书错误、其它 4xx、非文本内容等。
	failPermanent
)

// fetchFailure 单次请求失败的完整描述。
type fetchFailure struct {
	err        error
	class      failClass
	fatal      bool // 404/410/文件过大：不再尝试其它策略与重试（日期占位符链接除外），沿用原语义
	hostLevel  bool // 连接层失败（DNS/拒绝连接/拨号或 TLS 握手超时），计入熔断
	proxyLevel bool // 连接的是上游代理本身失败：熔断记在代理上，而不是目标主机上
	definitive bool // 结论确定（DNS 域名不存在），熔断阈值为 1
}

// statusError HTTP 状态码错误。
// Error() 必须保持返回纯数字字符串：proxies.go 中 logFatal / getErrorReason 依赖 strconv.Atoi(err.Error()) 识别状态码。
type statusError struct{ code int }

func (e *statusError) Error() string { return strconv.Itoa(e.code) }

// classifyStatus 按状态码分类。
func classifyStatus(code int) *fetchFailure {
	f := &fetchFailure{err: &statusError{code: code}, class: failPermanent}
	switch {
	case code == http.StatusNotFound || code == http.StatusGone:
		f.fatal = true
	case code == http.StatusUnauthorized || code == http.StatusForbidden || // 换 UA / 换策略可能放行
		code == http.StatusRequestTimeout || code == http.StatusTooEarly ||
		code == http.StatusTooManyRequests || code >= 500:
		f.class = failTransient
	}
	return f
}

// classifyTransportError 对网络层错误分类。
func classifyTransportError(err error) *fetchFailure {
	f := &fetchFailure{err: err, class: failTransient}

	// 1. DNS 域名不存在：确定性结果
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		f.class, f.hostLevel, f.definitive = failPermanent, true, true
		return f
	}

	msg := strings.ToLower(err.Error())

	// 2. 证书 / 协议不匹配：换 UA、重试都不会改变结果
	var (
		unknownAuth x509.UnknownAuthorityError
		hostnameErr x509.HostnameError
		invalidCert x509.CertificateInvalidError
		verifyErr   *tls.CertificateVerificationError
		recordErr   tls.RecordHeaderError
	)
	if errors.As(err, &unknownAuth) || errors.As(err, &hostnameErr) ||
		errors.As(err, &invalidCert) || errors.As(err, &verifyErr) || errors.As(err, &recordErr) {
		f.class = failPermanent
		// 老用户的自签 / 内网订阅源升级后会在这里失败，提示一次可用的配置项。
		// 只提示一次：同一次拉取会按候选 x 策略 x 重试轮次反复走到本分支。
		warnInsecureSubURLOnce()
		return f
	}
	if strings.Contains(msg, "server gave http response to https client") {
		f.class = failPermanent
		return f
	}

	// 3. 拒绝连接 / 网络不可达：主机或端口确实不在服务
	//    Windows 的报错文案不同（"actively refused"），errors.Is(syscall.ECONNREFUSED) 在 Windows 上也不可靠，故用文案匹配。
	if strings.Contains(msg, "connection refused") || strings.Contains(msg, "actively refused") ||
		strings.Contains(msg, "no route to host") || strings.Contains(msg, "network is unreachable") {
		f.class, f.hostLevel = failPermanent, true
		return f
	}

	// 4. 超时：区分“连接阶段”（主机大概率已死，不重试）与“响应阶段”（允许再试一次）
	if errors.Is(err, context.DeadlineExceeded) || isTimeoutErr(err) {
		if hasDialOp(err) || strings.Contains(msg, "tls handshake timeout") {
			f.class, f.hostLevel = failPermanent, true
		} else {
			f.class = failTimeout
		}
	}
	// 连接上游代理失败（含拒绝连接、拨号超时）：记在代理上
	if f.hostLevel && hasProxyConnectOp(err) {
		f.proxyLevel = true
	}

	return f
}

// isTimeoutErr 判断错误链中是否有 Timeout() == true 的 net.Error。
func isTimeoutErr(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// hasDialOp 判断错误链中是否出现拨号阶段的 net.OpError（含连接代理失败 proxyconnect）。
func hasDialOp(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect")
}

// hasProxyConnectOp 判断是否是连接上游代理本身失败（net/http 对此使用 Op=="proxyconnect"）。
func hasProxyConnectOp(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "proxyconnect"
}

// hostBreaker 主机级熔断器。
//
// 订阅清单里经常有大量链接指向同一个已经挂掉的域名/服务器（例如整站下线）。
// 逐个请求都要各自等一遍拨号超时，是死链拖慢整体速度的主要原因之一。
// 同一「代理策略 + host:port」连接层连续失败达到阈值后，在 TTL 内直接短路后续请求。
//
// 只统计连接层失败（DNS 不存在、拒绝连接、拨号/TLS 握手超时），不统计 HTTP 状态码，
// 因此不会因为某个 URL 返回 404/429 而误伤同主机上的其它订阅。
type hostBreaker struct {
	mu sync.Mutex
	m  map[string]*breakerEntry
}

type breakerEntry struct {
	fails int
	until time.Time // 非零表示熔断中
	err   error
}

var subHostBreaker hostBreaker

// check 熔断中返回缓存的错误，否则返回 nil。
func (b *hostBreaker) check(key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.m[key]
	if e == nil || e.until.IsZero() {
		return nil
	}
	if time.Now().After(e.until) {
		delete(b.m, key)
		return nil
	}
	return e.err
}

// fail 记录一次连接层失败。definitive 为 true（如 DNS 域名不存在）时 1 次即熔断，否则 2 次。
func (b *hostBreaker) fail(key string, err error, definitive bool) {
	threshold := 2
	if definitive {
		threshold = 1
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = make(map[string]*breakerEntry)
	}
	e := b.m[key]
	if e == nil {
		e = &breakerEntry{}
		b.m[key] = e
	}
	e.fails++
	if e.fails >= threshold {
		e.until = time.Now().Add(hostBreakerTTL)
		e.err = err
	}
}

// ok 请求成功，清除失败记录。
func (b *hostBreaker) ok(key string) {
	b.mu.Lock()
	delete(b.m, key)
	b.mu.Unlock()
}

// clear 清空（每轮检测开始时由 ClearCache 调用）。
func (b *hostBreaker) clear() {
	b.mu.Lock()
	b.m = nil
	b.mu.Unlock()
}

// overrideProxyKey 决定本次请求使用的代理键。
//
// !useProxy 是硬直连策略（回环自拉等）：proxyOverride 不得覆盖它，
// 否则 127.0.0.1 会被 fetch-proxy/system-proxy 送给上游代理（代理端访问不到客户端回环）。
// proxyOverride 非空时为组级显式 fetch-proxy，只走该代理。
// 返回的键直接作为 getClient 的缓存键，"direct" 表示不走代理。
func overrideProxyKey(useProxy bool, proxyOverride string) string {
	if !useProxy {
		return "direct"
	}
	if p := strings.TrimSpace(proxyOverride); p != "" {
		return p
	}
	if useProxy {
		if config.GlobalConfig == nil {
			return ""
		}
		return strings.TrimSpace(config.GlobalConfig.SystemProxy)
	}
	return "direct"
}

// FetchSubsDataWithProxy 拉取订阅（包含重试、占位符处理、代理策略）。
//
// proxyURL 非空（组级显式）时只走该代理，不混入默认策略链；
// 为空（继承全局）时走默认策略链（含直连兜底）。
func FetchSubsDataWithProxy(rawURL, proxyURL string) ([]byte, error) {
	return fetchSubsDataWithProxy(rawURL, proxyURL)
}

// fetchSubsDataWithProxy FetchSubsData 的内部实现，proxyOverride 见 FetchSubsDataWithProxy。
func fetchSubsDataWithProxy(rawURL string, proxyOverride string) ([]byte, error) {
	rawURL = strings.TrimSpace(parse.CleanURL(rawURL))
	if rawURL == "" {
		return nil, errors.New("订阅 URL 为空")
	}

	// 处理为标准的GitHub raw地址
	rawURL = utils.NormalizeGitHubRawURL(rawURL)
	rawURL = parse.EnsureScheme(rawURL)

	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("解析订阅 URL 失败: %w", err)
	}
	if parsedURL.Hostname() == "" {
		return nil, errors.New("订阅 URL 缺少主机名")
	}
	switch strings.ToLower(parsedURL.Scheme) {
	case "http", "https":
	default:
		return nil, fmt.Errorf("不支持的订阅 URL 协议: %s", parsedURL.Scheme)
	}

	// 用 stripQuery 脱敏：rawURL 可能含 ?token=<APIKey>，开 debug 会明文落日志
	slog.Debug("正在下载订阅", "URL", stripQuery(rawURL))

	conf := config.GlobalConfig
	if conf == nil {
		conf = &config.Config{}
	}
	maxRetries := max(1, conf.SubUrlsReTry)
	timeout := max(10, conf.SubUrlsTimeout)

	candidates, hasPlaceholder := buildCandidateURLs(rawURL)

	// 定义请求策略
	type strategy struct {
		useProxy bool
		urlFunc  func(string) string
	}

	warpFunc := func(s string) string { return utils.WarpURL(parse.EnsureScheme(s), true) }
	originFunc := func(s string) string { return parse.EnsureScheme(s) }

	strategies := make([]strategy, 0, 3)
	switch {
	case isLoopbackLiteral(rawURL):
		// 本机地址不能交给上游代理：代理端访问不到客户端自己的回环地址。
		//
		// 【修复 2026-12-04】这里原本调 utils.IsLocalURL(rawURL)。
		// 那个函数在域名 DNS 解析失败时**保守返回 true**（见 utils/proxy.go 的
		// `if resErr != nil { return true }`），于是 DNS 一抖动，
		// 所有公网订阅 URL 都被判成本机地址：fetch-proxy 被静默跳过，
		// 只剩 ghproxy 改写这一条路，ghproxy 不可用时整批失败。
		// 策略选择宁可多走代理，也不能因 DNS 故障误判本机。
		// 因此改用纯文本的 isLoopbackLiteral，完全不碰 DNS。
		strategies = append(strategies, strategy{useProxy: false, urlFunc: warpFunc})
	case strings.TrimSpace(proxyOverride) != "":
		// 组级 fetch-proxy：订阅拉取只走这一个代理，不混入 ghproxy 改写与直连策略，
		// 避免「配了代理却仍从直连拉取」造成用户以为代理已生效的错觉。
		strategies = append(strategies, strategy{useProxy: true, urlFunc: originFunc})
	default:
		if utils.IsSysProxyAvailable.Load() && conf.SystemProxy != "" && strings.TrimSpace(conf.SystemProxy) != "" {
			strategies = append(strategies, strategy{useProxy: true, urlFunc: originFunc})
		}
		if utils.IsGhProxyAvailable.Load() {
			strategies = append(strategies, strategy{useProxy: false, urlFunc: warpFunc})
		}
		strategies = append(strategies, strategy{useProxy: false, urlFunc: originFunc})
	}

	if len(strategies) == 0 {
		return nil, errors.New("没有可用的订阅下载策略")
	}

	// UA 列表池：统一使用 clash-verge，部分订阅站只认这个 UA（其它 UA 会 403 或返回空节点）
	uaList := []string{
		"clash-verge/v1.6.0",
	}

	// GitHub 地址使用浏览器 ua 和curl
	if isGitHubContentURL(parsedURL) {
		uaList = []string{
			convert.RandUserAgent(),
		}
	}

	// 当前调用内的永久失败策略；避免重复消耗网络和并发槽位。
	permDead := make(map[string]struct{}, len(candidates)*len(strategies))
	// 响应阶段超时最多允许一次额外尝试。
	timeoutCnt := make(map[string]uint8, len(candidates)*len(strategies))

	var lastErr error
	attempts := maxRetries + 1

	for round := 0; round < attempts; round++ {
		if round > 0 {
			time.Sleep(time.Duration(max(1, conf.SubUrlsRetryInterval)) * time.Second)
		}

		ua := uaList[round%len(uaList)]
		retryable := false
		triedThisRound := make(map[string]struct{}, len(candidates)*len(strategies))

		for _, candidate := range candidates {
			for _, strat := range strategies {
				targetURL := strat.urlFunc(candidate)
				key := targetURL + "|" + strconv.FormatBool(strat.useProxy)

				if _, ok := triedThisRound[key]; ok {
					continue
				}
				triedThisRound[key] = struct{}{}

				if _, dead := permDead[key]; dead {
					continue
				}

				slog.Debug("尝试下载", "Target", stripQuery(targetURL), "Proxy", strat.useProxy, "round", round+1)

				body, fail := fetchOnce(targetURL, strat.useProxy, timeout, ua, proxyOverride)
				if fail == nil {
					return body, nil
				}

				lastErr = fail.err

				// 如果致命失败(404/410/文件过大)，并且不存在占位符，直接短路放弃所有其它策略的重试
				if fail.fatal && !hasPlaceholder {
					return nil, redactErrURL(fail.err)
				}

				var se *statusError
				if errors.As(fail.err, &se) &&
					(se.code == http.StatusUnauthorized || se.code == http.StatusForbidden) &&
					strat.useProxy {
					slog.Debug("代理访问被拒，尝试下一策略", "URL", stripQuery(targetURL), "status", se.code)
				}

				switch fail.class {
				case failPermanent:
					// 404/410 等只杀死当前策略，不阻止其它代理策略继续尝试。
					permDead[key] = struct{}{}

				case failTimeout:
					timeoutCnt[key]++
					if timeoutCnt[key] >= 2 {
						permDead[key] = struct{}{}
					} else {
						retryable = true
					}

				default:
					retryable = true
				}
			}
		}

		// 日期占位符的语义是尝试今天和昨天，不再额外重复整轮请求。
		// 只有「候选耗尽且最后错误确为 404/410」时才返 ErrIgnore（今日/昨日皆不存在）；
		// 其余（网络/5xx/证书等真实错误）必须透出 lastErr 原状，否则错误归因丢失，
		// 排障会被引向「日期占位符不可用」这条错误方向。
		if hasPlaceholder {
			var se *statusError
			if errors.As(lastErr, &se) && (se.code == http.StatusNotFound || se.code == http.StatusGone) {
				return nil, ErrIgnore
			}
			return nil, redactErrURL(lastErr)
		}

		if !retryable {
			break
		}
	}

	if lastErr == nil {
		lastErr = errors.New("未知错误")
	}

	if maxRetries == 0 {
		return nil, redactErrURL(lastErr)
	}

	return nil, redactErrURL(fmt.Errorf("%d次重试后失败: %w", maxRetries, lastErr))
}

// fallbackDNS 系统 DNS 解析失败时使用的备用 DNS（UDP 53）：阿里、腾讯。
var fallbackDNS = []string{"223.5.5.5:53", "114.114.114.114:53", "1.1.8.8:53"}

// lookupViaServers 并发向所有备用 DNS 查询，返回最先得到的结果；整体最多等 3 秒。
func lookupViaServers(ctx context.Context, host string, servers []string) []string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	ch := make(chan []string, len(servers)) // 带缓冲，提前返回时其余 goroutine 不会阻塞泄漏
	for _, srv := range servers {
		go func(srv string) {
			r := &net.Resolver{
				PreferGo: true,
				Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, network, srv)
				},
			}
			ips, err := r.LookupHost(ctx, host)
			if err != nil {
				ch <- nil
				return
			}
			ch <- ips
		}(srv)
	}

	for range servers {
		select {
		case ips := <-ch:
			if len(ips) > 0 {
				return ips
			}
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

// guardDialer 给 Dialer 装上「连接前目标 IP 校验」，堵住 SSRF 在拨号层的两个绕过路径：
//
//  1. 重定向：上游若 302 到 http://169.254.169.254/ 或 http://10.0.0.1:8080/，
//     客户端会照常拨过去。这里在 Control 回调里拦下。
//  2. DNS rebinding：预检查时域名解析到公网 IP，实际拨号时解析到内网 IP。
//     预检查与拨号是两次独立解析，中间有时间窗；Control 拿到的是「真正要连的地址」，
//     这是唯一可信的校验点。
//
// Control 在 connect 之前对每个目标调用（含每次重定向），因此一次覆盖全部跳转。
//
// allowedHosts 是「用户显式配置、允许指向内网」的主机名白名单：宿主代理
// （host.docker.internal:10801）与本机 API（127.0.0.1/localhost + listenPort）。
// 这些是用户正当配置，不能与「订阅源被劫持到内网」混为一谈——
// 一刀切拦截会直接打断组间引用与 fetch-proxy 功能。
//
// 比对方式：Control 里按允许主机名动态重解析（localhost/host.docker.internal 等）
// 得到当前 IP 集，再与目标 IP:port 比对；不再用构建期解析快照——快照里的裸
// localhost 条目永远命中不了（Control 拿到的是解析后的 IP），且快照会随
// DNS 变化过时（构建时解析一次，之后 IP 换了就放行不到）。
// isLiteralLoopbackHostPort 判断原始 host:port 是否为「字面回环/localhost + 监听口（或白名单端点）」组合。
// 字面回环指 127.0.0.1 等 IP 字面量（含 inet_aton 形态）或 localhost；端口须命中 allowedHosts 精确端点
// 或为配置 listen-port。域名解析到回环但原始 host 非此组合时不放行（见 guardedDialContext）。
func isLiteralLoopbackHostPort(rawHost, rawPort string, allowedHosts map[string]bool) bool {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "" {
		return false
	}
	isLoop := host == "localhost" || isLoopbackIPLiteral(host)
	if !isLoop {
		return false
	}
	// 端口须精确命中监听口或白名单端点；无端口时按 default port 不放行。
	if rawPort == "" {
		return false
	}
	if hp := net.JoinHostPort(host, rawPort); allowedHosts[hp] {
		return true
	}
	if config.GlobalConfig != nil {
		if p := config.ListenPortNumber(config.GlobalConfig.ListenPort); p != "" && p == rawPort {
			return true
		}
	}
	// 测试端口经 RegisterLocalEndpointForTest 登记在 allowedHosts，上面已覆盖；
	// 字面 127.0.0.1:8199 且监听口未知（未配置）时不放行，避免任意本地端口被当成本机 API。
	return false
}

// denyNonLiteralLoopbackDial 判断「域名解析到回环/监听口但原始 host 非字面组合」是否应拒。
// 返回 true 表示应拒绝：原始 host 非字面回环/localhost，且解析后 IP 落在本机（回环或监听相关内网）
// 并指向监听口/白名单端口附近时拒；字面组合与非监听口公网域名不受影响。
func denyNonLiteralLoopbackDial(rawHost, rawPort string, resolvedIP net.IP, allowedHosts map[string]bool) bool {
	if resolvedIP == nil {
		return false
	}
	if isLiteralLoopbackHostPort(rawHost, rawPort, allowedHosts) {
		return false
	}
	// 原始 host 是字面回环但端口不对：交由 Control 层既有白名单/内网判定处理，这里不重复拒。
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "localhost" || isLoopbackIPLiteral(host) {
		return false
	}
	// 域名解析到回环/未指定地址：无论端口都拒（evil.example.com → 127.0.0.1:8199 即此情形）。
	if resolvedIP.IsLoopback() || resolvedIP.IsUnspecified() {
		return true
	}
	// 域名解析到内网且端口为监听口：拒（防域名指向本机内网监听服务）。
	lp := ""
	if config.GlobalConfig != nil {
		lp = config.ListenPortNumber(config.GlobalConfig.ListenPort)
	}
	if lp != "" && rawPort == lp && utils.IsInternalIP(resolvedIP) {
		return true
	}
	return false
}

// ipLookupFunc 是 dialResolver 的可替换解析函数（测试替身两次解析翻转应拒时注入）。
type ipLookupFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

var dialLookupIPAddr ipLookupFunc = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// redirectLookupIPAddr 是 checkRedirectTarget 的可替换解析函数（测试注入，避免真实 DNS）。
var redirectLookupIPAddr ipLookupFunc = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// checkRedirectTarget 对重定向的每一跳目标做内网判定，与 guardDialer 同口径：
// 字面 IP 用 utils.IsInternalIP；localhost/.local/.lan/裸主机名按纯文本直接拒；
// 其余域名解析一次后逐 IP 判定，解析失败保守拒绝
// （guardedDialContext 同样「预解析失败直接报错」，绝不回落放行）。
//
// 为什么必须在这里做：配了 fetch-proxy 时 DialContext 只拨代理，
// guardDialer 的 Control 看到的永远是代理端点（通常还在白名单内），
// 真实目标它根本看不到；订阅源 302 到 http://127.0.0.1:... 就能打到内网。
// 仅代理模式调用：直连模式 guardDialer 已经按真实 IP:port 校验（含白名单口径）。
func checkRedirectTarget(ctx context.Context, u *url.URL) error {
	if u == nil {
		return nil
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	shown := stripQuery(u.String())
	if host == "" {
		return fmt.Errorf("拒绝重定向：目标缺少主机名 %s", shown)
	}
	if ip := net.ParseIP(host); ip != nil {
		if utils.IsInternalIP(ip) {
			return fmt.Errorf("拒绝重定向到本地/内网地址: %s", shown)
		}
		return nil
	}
	// 纯文本层：与 utils.IsLocalURL 的文本分支同口径，但不继承它
	// 「DNS 失败即返回 true」的保守语义（失败单独给明确理由）。
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".lan") || !strings.Contains(host, ".") {
		return fmt.Errorf("拒绝重定向到本地/内网地址: %s", shown)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := redirectLookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("拒绝重定向：目标域名无法解析 %s", shown)
	}
	for _, a := range addrs {
		if utils.IsInternalIP(a.IP) {
			return fmt.Errorf("拒绝重定向到本地/内网地址: %s（解析到 %s）", shown, a.IP.String())
		}
	}
	return nil
}

// newGuardedDialerContext 是生产拨号助手（getClient 与替身测共用同一构造）：
// 域名预解析一次后校验并直拨预解析 IP 集，预解析失败直接报错、绝不回落域名二次解析
// （禁止二次解析翻转窗口）；字面 IP/字面回环原始 host 例外走 guardDialer 白名单口径。
func newGuardedDialerContext(proxyAddr string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return newGuardedDialerContextWithInner(proxyAddr, nil)
}

// newGuardedDialerContextWithInner 是生产助手的可测构造：innerDialFunc 非 nil 时用作内层拨号
// （测试替身记录实际被拨地址）；nil 时用生产内层（dialWithDNSFallback(guardDialer(...))）。
// 替身测与生产共用同一构造路径，避免测手拼组合与生产脱节。
func newGuardedDialerContextWithInner(proxyAddr string, innerDialFunc func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	allowed := dialGuardAllowlist(proxyAddr)
	inner := innerDialFunc
	if inner == nil {
		inner = dialWithDNSFallback(guardDialer(&net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}, allowed))
	}
	return guardedDialContext(inner, allowed)
}

// guardedDialContext 在拨号前以原始 hostname 判定并绑定同一次解析结果（防 rebinding）：
// 域名只解析一次，校验与直拨都用这一次的 IP 集，直拨已校验 IP（Host 语义由 TLS SNI 与
// HTTP Host 头保留，与 save 侧「解析后直连 IP、原域名不变」的同法一致）。
// 预解析结果先经 denyNonLiteralLoopbackDial 拒绝回环/内网误指向，再直拨 IP；
// 生产内层 guardDialer 仍对 Control 拿到的每个 IP:port 执行白名单与内网拦截，
// 二者叠加构成防线（不再维护未接入生产的预解析集合 Control）。
// 字面 IP/字面回环原始 host 不做预解析，交 guardDialer 的 Control 判定。
// 预解析失败（DNS 错误/空结果）直接报错，不回落域名二次解析——回落即翻转窗口。
func guardedDialContext(inner func(ctx context.Context, network, addr string) (net.Conn, error), allowedHosts map[string]bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		rawHost, rawPort, err := net.SplitHostPort(addr)
		if err != nil {
			return inner(ctx, network, addr)
		}
		// 字面 IP 拨号：原始 host 即 IP，不做域名判定，交给 Control 的白名单/内网口径。
		if net.ParseIP(rawHost) != nil || isLoopbackIPLiteral(strings.ToLower(strings.TrimSuffix(rawHost, "."))) {
			return inner(ctx, network, addr)
		}
		// 域名：只解析这一次；解析失败直接报错，绝不回落域名二次解析（回落即 rebinding 窗口）。
		ips, lerr := dialLookupIPAddr(ctx, strings.TrimSuffix(rawHost, "."))
		if lerr != nil || len(ips) == 0 {
			if lerr != nil {
				return nil, lerr
			}
			return nil, fmt.Errorf("域名解析无结果: %s", rawHost)
		}
		allowed := allowedHosts
		preResolved := make(map[string]bool, len(ips))
		for _, a := range ips {
			preResolved[a.IP.String()] = true
			if denyNonLiteralLoopbackDial(rawHost, rawPort, a.IP, allowed) {
				return nil, fmt.Errorf("拒绝连接到本地/内网地址: %s（原始主机非字面回环，解析到 %s:%s）", rawHost, a.IP.String(), rawPort)
			}
		}
		// 直拨已校验 IP 集：逐个尝试，任一成功即用，全失败回最后一个错误。
		// 直拨绕过 inner 的二次解析，Control 拿到的就是预解析 IP，翻转无窗口。
		var lastErr error
		for _, a := range ips {
			ipStr := a.IP.String()
			// 仅拨预解析集合内的 IP（此处构造的就是该集合，恒真；写明防未来改动绕过）。
			if !preResolved[ipStr] {
				continue
			}
			target := net.JoinHostPort(ipStr, rawPort)
			c, derr := inner(ctx, network, target)
			if derr == nil {
				return c, nil
			}
			lastErr = derr
			// Control 拒掉的错误不继续试其他 IP（同集合内翻转已由上层拒过）。
			if strings.Contains(derr.Error(), "拒绝连接到本地/内网地址") {
				return nil, derr
			}
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("域名解析无可拨 IP: %s", rawHost)
	}
}

func guardDialer(d *net.Dialer, allowedHosts map[string]bool) *net.Dialer {
	d.Control = func(network, address string, _ syscall.RawConn) error {
		// Control 拿到的 address 是「已解析的 IP:port」。
		// 白名单按「IP 属于允许主机当前解析集 + port 精确」匹配，而不是按裸主机名
		// 粗放行——后者等于
		// 对整台内网主机放行全部端口（127.0.0.1 全端口放行意味着
		// 订阅源被 302 到 http://127.0.0.1:6379/history 时也能连上 Redis）。
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return fmt.Errorf("无法解析目标地址: %s", address)
		}
		if dialAllowedByHost(ip, port, allowedHosts) {
			return nil
		}
		// 用 utils.IsInternalIP 作为唯一口径：它显式包含 100.64.0.0/10（CGNAT），
		// 而 Go 的 IsPrivate() 不含该段——此前这里只调 IsPrivate，
		// 于是恶意订阅源的节点 server 写成 100.64.x.x 就能真正拨号成功。
		if utils.IsInternalIP(ip) {
			return fmt.Errorf("拒绝连接到本地/内网地址: %s（端口 %s）", host, port)
		}
		return nil
	}
	return d
}

// dialAllowedByHost 判断目标 IP:port 是否属于允许主机名当前解析集且端口一致。
// allowedHosts 的键为小写主机名（IPv6 host 不含方括号）；IP 字面量直接比对。
func dialAllowedByHost(ip net.IP, port string, allowedHosts map[string]bool) bool {
	for h := range allowedHosts {
		// h 形如 "host:port" 或裸主机名+port 已拆？统一按 host:port 键解析。
		ah, ap, err := net.SplitHostPort(h)
		if err != nil {
			continue
		}
		if ap != port {
			continue
		}
		if pip := net.ParseIP(ah); pip != nil {
			if pip.Equal(ip) {
				return true
			}
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, ah)
		cancel()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if a.IP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

// dialGuardAllowlist 收集「允许指向内网」的**精确端点**（host:port，主机名形态）。
//
// 【2026-11-26 加固】此前登记的是裸主机名/IP，等于对整台内网主机放行全部端口：
// 订阅源被 302 到 http://127.0.0.1:6379/history 时，guardDialer 看到
// 127.0.0.1 命中白名单直接放行，连接打到 Redis。现在只放行
// 「本程序自己的监听端口」与「用户显式配置的代理端点端口」。
//
// 注意 Control 拿到的是已解析 IP:port，所以这里只登记主机名:port，
// 实际比对时由 guardDialer 按主机名动态重解析当前 IP 集（见 dialAllowedByHost），
// 不再在构建期解析成 IP 快照——裸 localhost 条目在快照形态下永远命中不了。
func dialGuardAllowlist(proxyAddr string) map[string]bool {
	allowed := make(map[string]bool)

	// 本机 API 端口：组间引用（/group/<name>/all.yaml）走这里。
	// 只放行配置里的监听端口，不再放行 127.0.0.1 的全部端口。
	if config.GlobalConfig != nil {
		port := config.ListenPortNumber(config.GlobalConfig.ListenPort)
		if port != "" {
			for _, host := range []string{"127.0.0.1", "::1", "localhost"} {
				allowed[net.JoinHostPort(host, port)] = true
			}
		}
	}

	// 测试显式登记的端点（见 RegisterLocalEndpointForTest）
	testEndpointsMu.RLock()
	for ep := range testEndpoints {
		allowed[ep] = true
	}
	testEndpointsMu.RUnlock()

	// 代理端点的精确 host:port（主机名形态，拨号时动态重解析）。
	add := func(host, port string) {
		if host == "" {
			return
		}
		if port != "" {
			allowed[net.JoinHostPort(host, port)] = true
		}
	}

	if proxyAddr != "" && proxyAddr != "direct" {
		if u, err := url.Parse(normalizeProxyAddr(proxyAddr)); err == nil {
			port := u.Port()
			// 未显式写端口时按 scheme 补默认端口，否则登记不到实际端点
			if port == "" {
				switch u.Scheme {
				case "https":
					port = "443"
				case "http":
					port = "80"
				case "socks5", "socks5h":
					port = "1080"
				}
			}
			add(u.Hostname(), port)
		}
	}
	return allowed
}

// normalizeProxyAddr 给无 scheme 的代理串补 http://（PROXY-12）。
// 示例配置口径即裸 host:port 按 http 代理处理；空 Host 不放宽，仍会被
// 上层 scheme/Host 校验拒掉。socks5 等须写全 scheme，裸地址无法区分。
func normalizeProxyAddr(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.Contains(trimmed, "://") {
		return s
	}
	// host: 空端口形态不补 scheme 默认端口，交由上层校验拒绝（PROXY-12 断言③）。
	if strings.HasSuffix(trimmed, ":") {
		return s
	}
	return "http://" + trimmed
}

// dialWithDNSFallback 先用系统 DNS 拨号；仅当失败原因是 DNS 解析失败时，
// 才改用备用 DNS 解析后直连 IP 重试（TLS 的 SNI 仍使用原域名，不受影响）。
// 备用 DNS 也解析不到时返回原始错误，因此「域名确实不存在」的判定与熔断逻辑保持不变。
func dialWithDNSFallback(base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := base.DialContext(ctx, network, addr)
		if err == nil {
			return conn, nil
		}

		if _, ok := errors.AsType[*net.DNSError](err); !ok {
			return nil, err
		}
		host, port, splitErr := net.SplitHostPort(addr)
		if splitErr != nil || net.ParseIP(host) != nil {
			return nil, err
		}

		for _, s := range lookupViaServers(ctx, host, fallbackDNS) {
			ip := net.ParseIP(s)
			if ip == nil || ip.IsLoopback() || ip.IsUnspecified() { // 过滤被污染的回环 / 0.0.0.0 结果
				continue
			}
			if c, e := base.DialContext(ctx, network, net.JoinHostPort(s, port)); e == nil {
				slog.Debug("系统 DNS 解析失败，已通过备用 DNS 连接", "host", host, "ip", s)
				return c, nil
			}
		}
		return nil, err
	}
}

// githubToken 是 GlobalConfig.GithubToken 的 nil 安全 getter（与同文件既有守卫同口径）。
func githubToken() string {
	if config.GlobalConfig == nil {
		return ""
	}
	return config.GlobalConfig.GithubToken
}

// allowInsecureSubURL 读取「订阅拉取跳过证书校验」开关，默认关闭。
func allowInsecureSubURL() bool {
	return config.GlobalConfig != nil && config.GlobalConfig.AllowInsecureSubURL
}

var insecureSubURLWarnOnce sync.Once

// warnInsecureSubURLOnce 在证书校验失败时提示一次 allow-insecure-sub-url。
// 只提示一次：失败会在候选、策略与重试轮次之间反复发生，逐次打日志只会刷屏。
func warnInsecureSubURLOnce() {
	if allowInsecureSubURL() {
		return
	}
	insecureSubURLWarnOnce.Do(func() {
		slog.Warn("订阅源 TLS 证书校验失败：若该源是自签证书或内网自建地址，可显式开启 allow-insecure-sub-url",
			"提示", "开启后该源内容可被中间人读取或篡改，仅对可信自建源使用")
	})
}

// urlInErrText 匹配错误文本里的 http/https 地址。
// *url.Error 的 Error() 形如 `Get "https://host/sub?token=xxx": EOF`。
var urlInErrText = regexp.MustCompile(`https?://[^\s"'<>]+`)

// redactedError 只替换 Error() 文本，Unwrap 仍指向原始错误。
// 下游用 errors.As / errors.Is 分类错误，脱敏不能顺手把链断掉。
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// redactErrURL 返回 Error() 已脱敏的错误，供日志与 SubStats.ErrMsg 使用。
//
// 运输层错误的典型文本是 `Get "https://...?token=xxx": EOF`，
// 这段文本会被 group_fetch.go 写进 SubStats.ErrMsg，最终落进
// stats/subs-analysis.yaml 并随 /api/analysis-report 下发到 WebUI。
func redactErrURL(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	redacted := urlInErrText.ReplaceAllStringFunc(msg, stripQuery)
	if redacted == msg {
		return err
	}
	return &redactedError{msg: redacted, err: err}
}

// clientCacheKey 把配置指纹（TLS 开关 + 监听端口）纳入缓存键：
// 热重载改了这两项时旧 Client 不会被误复用，不必依赖 ClearCache 时机。
func clientCacheKey(proxyAddr string) string {
	insecure := allowInsecureSubURL()
	port := ""
	if config.GlobalConfig != nil {
		port = config.ListenPortNumber(config.GlobalConfig.ListenPort)
	}
	return fmt.Sprintf("%s|insecure=%v|listen=%s", proxyAddr, insecure, port)
}

// getClient 根据代理地址获取复用的 Client
func getClient(proxyAddr string) *http.Client {
	cacheKey := clientCacheKey(proxyAddr)
	if v, ok := clientMapCache.Load(cacheKey); ok {
		return v.(*http.Client)
	}

	// 创建新的 Transport
	transport := &http.Transport{
		// 默认校验证书：订阅内容含节点凭据与 ?token= 订阅令牌，关闭校验等于把
		// 这份内容交给任何能插入证书的位置（公共 WiFi、企业透明代理、被劫持的
		// system-proxy / fetch-proxy）。allow-insecure-sub-url 仅供自签或内网源开启。
		//
		// 缓存键已包含 TLS 开关与监听端口指纹（见 clientCacheKey），
		// 热重载改这两项会自然换新 Client，不依赖 ClearCache 时机。
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: allowInsecureSubURL()},
		MaxIdleConns:        100,              // 全局最大空闲连接
		MaxIdleConnsPerHost: 20,               // 每个 Host 最大空闲连接
		IdleConnTimeout:     90 * time.Second, // 空闲超时
		DisableKeepAlives:   false,            // 开启长连接复用

		// 连接阶段快速失败：死链/黑洞地址不再傻等整个请求超时；
		// 系统 DNS 解析失败时自动改用备用 DNS 再试。
		// guardDialer 在每次实际连接前校验目标 IP（含每次重定向），
		// 堵住「302 到内网」与「DNS rebinding」两条 SSRF 绕过路径；
		// 白名单内的宿主代理与本机 API 地址不受影响。
		DialContext:         newGuardedDialerContext(proxyAddr),
		TLSHandshakeTimeout: tlsHandshakeTimeout,
	}

	// 设置代理（无 scheme 的裸 host:port 按 http 处理，PROXY-12）
	proxyMode := false
	if proxyAddr != "direct" {
		if u, err := url.Parse(normalizeProxyAddr(proxyAddr)); err == nil && u.Scheme != "" && u.Host != "" {
			transport.Proxy = http.ProxyURL(u)
			proxyMode = true
		}
	} else {
		transport.Proxy = nil
	}

	// 请求级 context 负责超时。这里不能设置固定的 Client.Timeout，
	// 否则配置超过 60 秒时仍会被隐藏上限截断。
	newClient := &http.Client{
		Transport: transport,
		Timeout:   0,
		// 【2026-11-26 加固】限制跳转次数并在跨主机跳转时剥除本机凭据头。
		//
		// 此前未设 CheckRedirect，走 Go 默认策略：最多 10 次跳转，
		// 且自定义头（X-API-Key 不属 Go 自动剥除的 Authorization/Cookie 之列）
		// 会被完整带到跳转目标。配合「本机 URL 会注入真实 api-key」的机制，
		// 一条 302 到第三方地址就能把管理密钥明文送出去。
		// 拨号层的 guardDialer 已拦住「302 到内网」，这里补上「凭据不跨域」与「跳转次数」。
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return http.ErrUseLastResponse
			}
			// https→http 降级跳转直接拒绝（PROXY-1）：明文跳转会把订阅内容
			// 与已剥头前的凭据暴露点降级到无加密通道，宁可失败不可降级。
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
				return fmt.Errorf("拒绝 https→http 降级重定向: %s", stripQuery(req.URL.String()))
			}
			// 代理模式下逐跳判内网：此时 DialContext 只拨代理，guardDialer 看不到真实目标，
			// 这里是唯一能看到「302 要去哪」的校验点（直连模式由 guardDialer 按 IP:port 兜底）。
			if proxyMode {
				if err := checkRedirectTarget(req.Context(), req.URL); err != nil {
					return err
				}
			}
			// 跨主机跳转：剥除只对本站有意义的凭据头。
			// Referer 由标准库在 CheckRedirect 前写入前一跳完整 URL（含 ?token=），
			// 必须显式删除；Authorization 不只依赖标准库子域敏感头规则（PROXY-1）。
			if len(via) > 0 && !sameRedirectHost(req.URL, via[0].URL) {
				req.Header.Del("Referer")
				req.Header.Del("Authorization")
				req.Header.Del("X-API-Key")
				req.Header.Del("X-From-Subs-Check-pro")
				q := req.URL.Query()
				changed := false
				for _, k := range []string{"from_subs_check", "token", "api_key", "apikey", "api-key", "X-API-Key", "access_token", "auth_token", "jwt", "session", "auth", "key", "password", "passwd", "secret"} {
					for qk := range q {
						if strings.EqualFold(qk, k) {
							q.Del(qk)
							changed = true
						}
					}
				}
				if changed {
					req.URL.RawQuery = q.Encode()
				}
			}
			return nil
		},
	}

	// LoadOrStore 保证并发安全：如果其他协程已经创建了，就用它的，否则用我的
	actual, loaded := clientMapCache.LoadOrStore(cacheKey, newClient)
	if loaded {
		// 并发竞争中落败：释放自己多建的 Transport，避免连接/goroutine 泄漏
		transport.CloseIdleConnections()
	}
	return actual.(*http.Client)
}

// fetchOnce 执行单次 HTTP 请求 (使用连接池)。成功返回 (body, nil)，失败返回 (nil, 失败描述)。
//
// proxyOverride 非空时使用该地址作为代理（用于组级 fetch-proxy）；
// 为空时沿用旧行为，即 useProxy 为 true 则取全局 system-proxy。
func fetchOnce(target string, useProxy bool, timeoutSec int, ua string, proxyOverride string) ([]byte, *fetchFailure) {
	// 1. 确定 Client Key
	proxyKey := overrideProxyKey(useProxy, proxyOverride)
	if proxyKey != "direct" {
		if proxyKey == "" {
			return nil, &fetchFailure{
				err:   errors.New("系统代理地址为空"),
				class: failPermanent,
			}
		}

		proxyURL, err := url.Parse(normalizeProxyAddr(proxyKey))
		if err != nil || proxyURL.Scheme == "" || proxyURL.Host == "" {
			if err == nil {
				err = errors.New("代理 URL 缺少协议或主机名")
			}
			return nil, &fetchFailure{
				err:   fmt.Errorf("系统代理地址无效: %w", err),
				class: failPermanent,
			}
		}
	}

	// 2. 获取复用的 Client
	client := getClient(proxyKey)

	// 3. 创建带超时的连接
	timeoutSec = max(1, timeoutSec)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)

	defer cancel()

	// 4. 创建请求
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, &fetchFailure{err: err, class: failPermanent}
	}

	// 4.0 熔断：「代理策略 + host:port」或上游代理本身已被判定不可达，直接短路
	breakerKey := proxyKey + "|" + req.URL.Host
	proxyBreakerKey := ""
	if proxyKey != "direct" {
		proxyBreakerKey = proxyKey + "|<proxy>"
		if cached := subHostBreaker.check(proxyBreakerKey); cached != nil {
			slog.Debug("上游代理已熔断，跳过", "Target", stripQuery(target), "原因", redactErrURL(cached))
			return nil, &fetchFailure{err: cached, class: failPermanent}
		}
	}
	if cached := subHostBreaker.check(breakerKey); cached != nil {
		slog.Debug("主机已熔断，跳过", "Target", stripQuery(target), "原因", redactErrURL(cached))
		return nil, &fetchFailure{err: cached, class: failPermanent}
	}

	// UA 为空时兜底为随机浏览器 UA；显式传入的 UA 必须原样使用，
	// 否则 clash-verge 这类只有 19 个字符但必须精确匹配的 UA 会被误替换。
	if strings.TrimSpace(ua) == "" {
		ua = convert.RandUserAgent()
	}
	req.Header.Set("User-Agent", ua)

	// 4.1 GitHub 域名：使用 Token 提升速率限制 (未认证 60次/h → 认证 5000次/h)
	if isGitHubRequest(req.URL) {
		if strings.EqualFold(req.URL.Hostname(), "api.github.com") {
			req.Header.Set("Accept", "application/vnd.github+json")
		} else {
			req.Header.Set("Accept", "*/*")
		}
		// GitHub 域名：使用 Token 提升速率限制 (未认证 60次/h → 认证 5000次/h)
		utils.InjectGitHubToken(req, githubToken())
	}

	// 4.2 处理本地请求特殊 Header
	if isLocalRequest(req.URL) {
		req.Header.Set("X-From-Subs-Check-pro", "true")
		// 注入订阅凭据，不是管理凭据：这条请求拉的是本机 /group/* 产物，
		// 只需要订阅级权限。配置了 subscription-key 时若还注入 api-key，
		// 等于程序自己把管理钥匙塞进每一次内部拉取，一旦产物或日志外泄就全盘失守。
		// 凭据未配置时不发空头（空头无益，且下游会误以为已提供凭据）。
		if token := config.SubscriptionToken(); token != "" {
			req.Header.Set("X-API-Key", token)
		}
		q := req.URL.Query()
		q.Set("from_subs_check", "true")
		req.URL.RawQuery = q.Encode()
	}

	// 5. 执行请求
	resp, err := client.Do(req)
	if err != nil {
		f := classifyTransportError(err)
		switch {
		case f.proxyLevel && proxyBreakerKey != "":
			subHostBreaker.fail(proxyBreakerKey, err, false)
		case f.hostLevel:
			subHostBreaker.fail(breakerKey, err, f.definitive)
		}
		return nil, f
	}
	defer resp.Body.Close()

	// 收到 HTTP 响应即证明目标主机/上游代理连接成功。
	// host breaker 只统计连接层失败，因此此处立即清除旧的连接失败记录。
	subHostBreaker.ok(breakerKey)
	if proxyBreakerKey != "" {
		subHostBreaker.ok(proxyBreakerKey)
	}

	// 重定向超限（ErrUseLastResponse）后 resp 仍是 3xx：提示页正文不是订阅，
	// 归为 transient 并留状态码，不进 readSubscriptionBody（PROXY-11）。
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 128*1024))
		slog.Debug("重定向未完成", "url", stripQuery(req.URL.String()), "状态码", resp.StatusCode)
		return nil, &fetchFailure{
			err:   fmt.Errorf("重定向超限未完成，状态码 %d", resp.StatusCode),
			class: failTransient,
		}
	}

	if resp.StatusCode >= 400 {
		// 读取128KB，超过的放弃连接复用
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 128*1024))
		// req.URL 带 query（可能含 token），日志脱敏
		slog.Debug("错误", "url", stripQuery(req.URL.String()), "代理", useProxy, "状态码", resp.StatusCode, "UA", req.UserAgent())
		// 401/403 仅是"访问受阻"，不阻断后续策略；404/410 为 fatal
		return nil, classifyStatus(resp.StatusCode)
	}

	body, fail := readSubscriptionBody(resp)
	if fail != nil {
		return nil, fail
	}

	return body, nil
}

// readSubscriptionBody 读取响应体。
//
// 相比原先的 io.ReadAll(LimitReader(100MB))：
//  1. 先读 sniffBytes 做嗅探，含 NUL 的二进制内容立即中止，不再把几十上百 MB 的垃圾文件读进内存；
//  2. Content-Length 已知时一次性预分配，避免 ReadAll 的倍增扩容（峰值内存约为数据量的 2~3 倍）。
func readSubscriptionBody(resp *http.Response) ([]byte, *fetchFailure) {
	maxBytes := currentMaxSubscriptionBytes()

	// 1. 如果 Content-Length 存在且超过限制，直接报错，避免无谓的读取
	if resp.ContentLength > maxBytes {
		return nil, &fetchFailure{
			err: fmt.Errorf(
				"%w: %.1f MB（限制 %d MB）",
				errTooLarge,
				float64(resp.ContentLength)/(1<<20),
				maxBytes>>20,
			),
			class: failPermanent,
			fatal: true,
		}
	}

	// 用于标记是否已经打印过体积警告，避免 Content-Length 触发一次，读完后又触发一次
	warnedSize := false
	if resp.ContentLength >= warnLimitSize {
		slog.Warn(
			"订阅文件较大",
			"URL", stripQuery(resp.Request.URL.String()),
			"size_mb", fmt.Sprintf("%.1f", float64(resp.ContentLength)/(1<<20)),
			"warn_mb", warnLimitSize>>20,
			"limit_mb", maxBytes>>20,
		)
		warnedSize = true
	}

	// 2. 头部嗅探
	head := make([]byte, sniffBytes)
	n, err := io.ReadFull(resp.Body, head)
	head = head[:n]
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, classifyTransportError(err)
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return nil, &fetchFailure{err: errNotText, class: failPermanent}
	}

	if n == 0 {
		return nil, &fetchFailure{err: errEmptySubscription, class: failPermanent}
	}

	// 极端情况：如果限制大小比 sniffBytes 还小，在此处触发超限
	if int64(n) > maxBytes {
		return nil, &fetchFailure{
			err: fmt.Errorf(
				"%w: 大小超出限制（限制 %d MB）",
				errTooLarge,
				maxBytes>>20,
			),
			class: failPermanent,
			fatal: true,
		}
	}

	if err != nil {
		// 响应体不足 sniffBytes，已经读完
		return head, nil
	}

	// 3. 读取剩余部分
	capHint := 64 << 10
	if cl := resp.ContentLength; cl > 0 {
		// 额外留出 bytes.MinRead：Buffer.ReadFrom 每轮都要求至少 MinRead 的空闲空间，
		// 否则在读到 EOF 之前会多触发一次整体倍增扩容。
		capHint = int(min(cl, int64(maxPreallocBytes))) + bytes.MinRead
	}
	capHint = max(capHint, n+bytes.MinRead)

	buf := bytes.NewBuffer(make([]byte, 0, capHint))
	_, _ = buf.Write(head)

	// 多读 1 字节用于判断是否超限。
	remain := maxBytes - int64(n) + 1
	if _, err := buf.ReadFrom(io.LimitReader(resp.Body, remain)); err != nil {
		return nil, classifyTransportError(err)
	}

	size := int64(buf.Len())
	if size > maxBytes {
		// 此时我们只知道文件大小 > maxBytes，但不知道实际大小，因为读取被截断了。
		return nil, &fetchFailure{
			err: fmt.Errorf(
				"%w: > %.1f MB（限制 %d MB）", // 提示 "> 50.0 MB" 而不是 "50.0 MB"
				errTooLarge,
				float64(maxBytes)/(1<<20),
				maxBytes>>20,
			),
			class: failPermanent,
			fatal: true,
		}
	}

	// 如果之前因为没有 Content-Length 没触发警告，读完后发现文件很大，这里补报
	if !warnedSize && size >= warnLimitSize {
		slog.Warn(
			"订阅文件较大",
			"URL", stripQuery(resp.Request.URL.String()),
			"size_mb", fmt.Sprintf("%.1f", float64(size)/(1<<20)),
			"warn_mb", warnLimitSize>>20,
			"limit_mb", maxBytes>>20,
		)
	}

	return buf.Bytes(), nil
}

// buildCandidateURLs 生成候选链接
func buildCandidateURLs(u string) ([]string, bool) {
	if !hasDatePlaceholder(u) {
		return []string{u}, false
	}

	now := time.Now()
	yesterdayTime := now.AddDate(0, 0, -1)
	today := replaceDatePlaceholders(u, now)
	yesterday := replaceDatePlaceholders(u, yesterdayTime)

	slog.Debug("检测到日期占位符，将尝试今日和昨日日期")

	if today == yesterday {
		return []string{today}, true
	}
	return []string{today, yesterday}, true
}

// hasDatePlaceholder 判断 URL 里是否真的含**日期占位符**。
//
// 【修复 2026-12-01】原先是对整个 URL 做裸子串扫描（`strings.Contains("mm")`
// / `"dd"` / `"yy"` / `"day"` / `"month"` 等），把大量正常 URL 误判成占位符。
// 实测被误判的真实订阅地址：
//
//	https://example.com/sub?token=abcmmdef     （token 里含 mm）
//	https://api.example.com/s/summary-clash    （含 mm）
//	https://example.com/today.yaml             （含 day）
//	https://example.com/command/latest         （含 mm）
//	https://sub.example.com/subdays/2026       （含 day）
//
// 误判的后果不是"无害"：
//  1. fetch.go:514 的 `if fail.fatal && !hasPlaceholder { return nil, redactErrURL(fail.err) }`
//     短路被跳过 —— 404/410 这类确定性失败会继续对所有代理策略重试，白等超时。
//  2. 全部策略失败后无条件返回 `ErrIgnore`（现已收紧为仅 404/410 候选耗尽），上游把它记成
//     「日期占位符链接今日/昨日均不可用」——**真实网络错误被错误归因**，
//     排障时会被引向完全错误的方向。
//
// 正确判据：真实占位符必须带明确标记（`${ymd}` / `{ymd}` / `%Y%m%d` /
// `[yyyymmdd]` 这一族），也就是 dateRegexes 里那些正则。
// 直接复用同一份正则，保证「判断有没有」与「怎么替换」两个口径不分叉。
func hasDatePlaceholder(s string) bool {
	for _, item := range dateRegexes {
		if item.re.MatchString(s) {
			return true
		}
	}
	return bareDateCodeRe.MatchString(s)
}

func replaceDatePlaceholders(s string, t time.Time) string {
	out := s
	for _, item := range dateRegexes {
		if item.re.MatchString(out) {
			out = item.re.ReplaceAllString(out, t.Format(item.format))
		}
	}
	// 裸 %m / %d 单独处理：整段占位符序列一次匹配，逐码拼接后再补回尾随字符。
	out = bareDateCodeRe.ReplaceAllStringFunc(out, func(m string) string {
		g := bareDateCodeRe.FindStringSubmatch(m)
		if len(g) < 3 {
			return m
		}
		seq, tail := g[1], g[2]
		var b strings.Builder
		for i := 0; i+1 < len(seq); i += 2 {
			switch strings.ToLower(seq[i+1 : i+2]) {
			case "y":
				b.WriteString(t.Format("06"))
			case "m":
				b.WriteString(t.Format("01"))
			case "d":
				b.WriteString(t.Format("02"))
			}
		}
		b.WriteString(tail)
		return b.String()
	})
	return out
}

// isLoopbackLiteral 纯文本判断 URL 是否指向本机回环地址，不做任何 DNS 解析。
//
// 与 isLocalRequest 的区别：
//   - isLocalRequest 服务于「是否允许注入订阅凭据」，因此额外要求端口等于监听端口、
//     且路径像本程序产物（all/history），口径必须严。
//   - isLoopbackLiteral 只服务于「这条 URL 能不能交给上游代理」，
//     判据只需回答「它是不是回环字面量」。回环地址交给上游代理必然失败，
//     而公网地址多走一次代理只是多一跳，不会产生错误结果。
//
// 绝不能换成 utils.IsLocalURL：那个函数在 DNS 解析失败时保守返回 true，
// 用于策略选择会把所有公网订阅误判成本机（详见调用点注释）。
func isLoopbackLiteral(raw string) bool {
	u, err := url.Parse(raw)
	// url.Parse 对 "localhost:8199/x" 不报错，但会把 host 解析成 "localhost:8199"
	// 之外的形态（scheme="localhost"）。因此只要 Hostname 为空就补 scheme 再试。
	if err != nil || u.Hostname() == "" {
		if u2, err2 := url.Parse("http://" + raw); err2 == nil {
			u = u2
		} else {
			return false
		}
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" {
		return true
	}
	if isLoopbackIPLiteral(host) {
		return true
	}
	return false
}

// isLoopbackIPLiteral 用 netip 解析主机字面量并判 IsLoopback/IsUnspecified。
// netip.ParseAddr 只认标准点分/冒号形态，认不了 127.0.0.2 之外的怪写法：
//   - 整数形态（2130706433）：按 32 位整数还原成点分四元组再判；
//   - 十六进制形态（0x7f000001）：同样按整数还原；
//   - v4-mapped IPv6（::ffff:127.0.0.1）：netip 原生认，但 IsLoopback
//     对映射地址的判定依实现而异，这里先 Unmap 再判，口径统一。
//
// 拨号层 guardDialer 仍是最终兜底：它拿到的是已解析 IP，本判定只
// 服务于「不行的话直接拒绝」的前置文本检查，不替代拨号层。
func isLoopbackIPLiteral(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	// inet_aton 兼容：127.1、0177.0.0.1、0x7f.0.0.1 等非标准点分写法。
	if addr, ok := parseInetAton(host); ok {
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	// 整数 / 十六进制形态：0x 前缀按 16 进制，其余纯数字按 10 进制。
	s := host
	base := 10
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		base = 16
		s = s[2:]
	}
	if s == "" {
		return false
	}
	for _, c := range s {
		if base == 10 && (c < '0' || c > '9') {
			return false
		}
		if base == 16 && !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	n, err := strconv.ParseUint(s, base, 32)
	if err != nil {
		return false
	}
	addr := netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
	return addr.IsLoopback() || addr.IsUnspecified()
}

// parseInetAton 按 inet_aton 语义解析点分数字形态：
// 每段可为十进制、八进制（0 前缀）或十六进制（0x 前缀）；
// 段数 1~4，末段按剩余字节宽度展开（如 127.1 → 127.0.0.1）。
// 只接受纯数字段组成的字面量，域名直接返回 false。
func parseInetAton(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, p := range parts {
		if p == "" {
			return netip.Addr{}, false
		}
		base := 10
		s := p
		if len(s) > 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
			base, s = 16, s[2:]
		} else if len(s) > 1 && s[0] == '0' {
			base, s = 8, s[1:]
			if s == "" {
				s = "0"
			}
		}
		if s == "" {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(s, base, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	// 非末段必须 ≤255；末段按 (5-n) 字节宽校验。
	n := len(vals)
	for i := 0; i < n-1; i++ {
		if vals[i] > 255 {
			return netip.Addr{}, false
		}
	}
	maxLast := uint64(1)<<(8*(5-n)) - 1
	if vals[n-1] > maxLast {
		return netip.Addr{}, false
	}
	var b [4]byte
	for i := 0; i < n-1; i++ {
		b[i] = byte(vals[i])
	}
	last := vals[n-1]
	for i := 3; i >= n-1; i-- {
		b[i] = byte(last)
		last >>= 8
	}
	return netip.AddrFrom4(b), true
}

// isLocalRequest 判断请求是否指向「本机自己的订阅产物」，这类请求才允许注入订阅凭据。
//
// 【安全修复 2026-11-30】此前传的是 u.Hostname()（裸主机名）给 utils.IsLocalURL，
// 而 url.Parse("evil.example.com") 的结果是 Host=""、Path="evil.example.com"，
// u.Hostname() 返回空串 —— 空串命中 IsLocalURL 的 `host == ""` 分支，恒返回 true。
// 于是本函数退化成「只看路径是否含 all/history」，任意第三方域名只要路径含 all
// 就会通过，fetch.go 随之把 X-API-Key: config.SubscriptionToken() 明文发给它。
// 默认配置 subscription-key 为空时，那个 token 就是 api-key（完整管理凭据）。
//
// 【为什么不用 utils.IsLocalURL(u.String())】
// 该函数对域名做 DNS 解析，且**解析失败时保守返回 true**（utils/proxy.go:93）。
// 在无 DNS 的环境（离线测试、DNS 故障、受限容器）里，这会把所有公网 URL
// 都判成本机 —— 既会把凭据发给第三方，也会让组间引用全挂。
// 因此这里改用**纯文本**判定：只认回环/本机字面量，不做 DNS。
// 安全性由「端口必须等于本机监听端口」这一条兜底：第三方域名即使碰巧
// 解析到 127.0.0.1，端口也对不上本程序。
func isLocalRequest(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	// 只认明确的本机字面量，不做 DNS 解析（理由见上）；含 inet_aton 非标准回环写法。
	if host != "" && host != "localhost" && !isLoopbackIPLiteral(host) {
		return false
	}
	// 端口必须与本机监听端口一致：只有本程序自己起的 HTTP 服务才是「本机产物」。
	// 端口为空时不放行（http://127.0.0.1/path 指向 80，不是本服务）。
	// GlobalConfig 为 nil（测试/启动前）判非本机，不裸解引用。
	if config.GlobalConfig == nil {
		return false
	}
	if u.Port() != config.ListenPortNumber(config.GlobalConfig.ListenPort) {
		return false
	}
	return strings.Contains(u.Fragment, "Keep") ||
		strings.Contains(u.Path, "history") ||
		strings.Contains(u.Path, "all")
}

// sameRedirectHost 判断重定向前后是否同一主机（大小写不敏感、忽略尾点；端口按显式值比对）。
func sameRedirectHost(a, b *url.URL) bool {
	norm := func(u *url.URL) string {
		if u == nil {
			return ""
		}
		h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		if p := u.Port(); p != "" {
			return net.JoinHostPort(h, p)
		}
		return h
	}
	return norm(a) == norm(b)
}

// isGitHubRequest 判断是否为 GitHub 相关域名
// 涵盖 API、raw 内容、releases 下载等场景
func isGitHubRequest(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "github.com" ||
		host == "api.github.com" ||
		host == "raw.githubusercontent.com" ||
		host == "objects.githubusercontent.com" ||
		strings.HasSuffix(host, ".github.com") ||
		strings.HasSuffix(host, ".githubusercontent.com")
}

func isGitHubContentURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "raw.githubusercontent.com" ||
		host == "objects.githubusercontent.com" ||
		strings.HasSuffix(host, ".githubusercontent.com")
}

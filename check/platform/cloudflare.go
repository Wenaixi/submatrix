// Package platform 解锁检测平台
package platform

import (
	"context"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wenaixi/submatrix/utils"
	"github.com/metacubex/mihomo/common/convert"
)

// CfCdnApis 精选子集：仅保留「自身即在 CF 边缘且无需 key」的端点。
//
// 筛选依据是下方注释自认的坏源清单：api.ipbase.com / api.ip2location.io 需 key，
// ifconfig.co 对机房 IP 常返 403，均已剔除；其余非 CF 边缘或需识别的源（ipify/ipapi.co/
// myip/ipquery 等）也一律不留，免得 1/3 概率抽中根本拿不到 /cdn-cgi/trace 的端点。
//
// 取舍（r8checkplat-12）：保留 3 个已验端点 + 单测内容断言（≥3 且全 https
// CF 边缘），不扩至 6 个未验端点——未验端点抽中即浪费一次竞速名额，
// 反而稀释已验端点的命中率；待有第二个已验CF边缘源再扩池。
//
// 204 先验通路（CheckCloudflareCtx 的 generate_204）只作提示（r8checkplat-7）：
// 仍须 https trace 拿到 loc/ip 才判 true，明文 http 兜底已删——
// http 204 任何在途者都能伪造，不再单独作通过依据。
var CfCdnApis = []string{
	"https://www.cloudflare.com",
	"https://4.ipw.cn",
	"https://api.ip.sb",
}

// cfCommonHeaders 请求头，避免被 ban
func cfCommonHeaders() map[string]string {
	return map[string]string{
		"User-Agent":      convert.RandUserAgent(),
		"Accept-Language": "en-US,en;q=0.5",
		// "Accept":             "*/*",
		"Sec-Ch-Ua":          "\"Chromium\";v=\"122\", \"Google Chrome\";v=\"122\", \"Not A(Brand\";v=\"99\"",
		"Sec-Ch-Ua-Mobile":   "?0",
		"Sec-Ch-Ua-Platform": "\"Windows\"",
		"Accept":             "text/html,application/xhtml+xml,application/xml;q=0.9,image/webp,*/*;q=0.8",
	}
}

// CheckCloudflareCtx 检测当前客户端是否可以访问 Cloudflare CDN，生命周期交给调用方的 ctx：
// 本轮检测取消时，204 预检与 trace 探测都会立即收敛，不再各自跑满固定超时。
// 204 只作提示：仍须 https trace 拿到 loc/ip 才判 true（见下方）。
func CheckCloudflareCtx(ctx context.Context, httpClient *http.Client) (cloudflare bool, cfRelayLoc string, cfRelayIP string) {
	const retries = 2
	var ok bool
	var err error

	// 204 先验：仅作提示信号。退避等待受 ctx 控制，父取消立即收敛，
	// 不再用串行 time.Sleep 跑满时长。明文 http 兜底已删（r8checkplat-7）：
	// http 204 任何在途者都能伪造，不能单独作通过依据。
	// 无论 204 结果如何，最终仍须 https trace 拿到 loc/ip 才判 true。
precheck:
	for i := range retries {
		ok, err = checkCFEndpoint(ctx, httpClient, cfGenerate204URL)
		if ok {
			break
		}
		if err == nil && !ok {
			break
		}
		if i < retries-1 {
			select {
			case <-ctx.Done():
				// 裸 break 只退出 select，循环还会再发一次 204 预检；
				// ctx 已取消时必须退出整层预检循环。
				break precheck
			case <-time.After(time.Duration(i+1) * 300 * time.Millisecond):
			}
		}
	}
	slog.Debug("Cloudflare 204 连通性预检提示", "error", err, "ok", ok)
	cfRelayLoc, cfRelayIP = getCFTrace(ctx, httpClient)

	if cfRelayLoc != "" && cfRelayIP != "" {
		slog.Debug("Cloudflare CDN 检测成功", "loc", cfRelayLoc, "ip", cfRelayIP)
		return true, cfRelayLoc, cfRelayIP
	}

	return false, "", ""
}

// cfGenerate204URL 是 204 连通预检的端点提示（https）：仅作提示，
// 最终判定仍须 https trace 拿到 loc/ip。http 兜底已删。
var cfGenerate204URL = "https://cp.cloudflare.com/generate_204"

// cfTraceBudget 单次 CF trace 的总预算。
//
// 仍取 10s，不收紧：免费节点的首包与握手常慢到 3-5s，把预算压到 3s 会把
// 活节点判成「CF 不可达」，在 drop-bad-cf-nodes 开启时直接丢节点——那是拿
// 准确性换取消速度，属于另一个错误。本项修复只做「可取消」，不动时长。
const cfTraceBudget = 10 * time.Second

// GetCFTrace 获取 Cloudflare Trace 的 loc 和 ip。
// 旧无 ctx 包装已删，统一带 ctx 参数。
func GetCFTrace(ctx context.Context, httpClient *http.Client) (string, string) {
	return getCFTrace(ctx, httpClient)
}

// getCFTrace 在调用方 ctx 之上叠加 cfTraceBudget：父 ctx 先取消时立即收敛。
func getCFTrace(ctx context.Context, httpClient *http.Client) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, cfTraceBudget)
	defer cancel() // 必须保留：竞速中落败的 goroutine 全靠它收敛
	return FetchCFTraceFirstConcurrent(httpClient, ctx, cancel)
}

// shuffle 返回一个新切片，元素是原切片的随机乱序版本
func shuffle(in []string) []string {
	out := append([]string(nil), in...)
	rand.Shuffle(len(out), func(i, j int) {
		out[i], out[j] = out[j], out[i]
	})

	return out
}

// FetchCFTraceFirstConcurrent 并发处理 FetchCFCDNTrace
func FetchCFTraceFirstConcurrent(httpClient *http.Client, ctx context.Context, cancel context.CancelFunc) (string, string) {
	type result struct {
		loc string
		ip  string
	}

	// 乱序 + 截取前 3，减轻网络负载的同时保留竞速冗余。
	//
	// 只取 1 路的后果不是「精度略降」，而是把 13 路并发首胜退化成单点抽签：
	// 端点表里 api.ipbase.com、api.ip2location.io 需要 key，ifconfig.co 对机房 IP
	// 常返 403，而 FetchCFTrace 要求 status==200 且 loc、ip 同时非空，抽中一次失败
	// 就没有第二次机会，once/WaitGroup/首胜取消全部空转。
	// 取 3 路仍远低于端点总数，却让并发首胜真正生效。
	const cfTraceConcurrency = 3
	apis := shuffle(CfCdnApis)
	if len(apis) > cfTraceConcurrency {
		apis = apis[:cfTraceConcurrency]
	}

	resultChan := make(chan result, 1)
	var once sync.Once
	var wg sync.WaitGroup

	// 每个端点只试一次。
	// 原写法 min(max(SubUrlsReTry, 1), 1) 恒等于 1（min 的上限就是 1），
	// 既没用上配置又读起来像「有上限控制」，容易误判。这里直接写死并说明理由：
	// CF trace 是竞速探测，失败就该立刻换端点，重试只会贴着失败源头狂刷请求。
	const retries = 1

	for _, baseURL := range apis {
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			for range retries {
				select {
				case <-ctx.Done():
					return
				default:
				}
				loc, ip := FetchCFTrace(httpClient, ctx, url)
				if loc != "" && ip != "" {
					// 只送结果，不在这里 cancel。
					// 旧写法在 once.Do 里紧跟 cancel()，于是 select 的两条分支
					// （resultChan 就绪、ctx.Done 就绪）几乎同时成立，Go 随机选一条，
					// 有一半概率把已经拿到的 loc/ip 丢掉并返回空串，节点被误判 CF 不可达。
					// cancel 统一由 getCFTrace 的 defer 负责：select 取到结果后函数返回，
					// defer 这时才取消，落败的 goroutine 也随之收敛。
					once.Do(func() {
						resultChan <- result{loc, ip}
					})
					return
				}
				// 失败后短暂退避再重试
				select {
				case <-ctx.Done():
					return
				case <-time.After(300 * time.Millisecond):
				}
			}
		}(baseURL)
	}

	go func() {
		wg.Wait()
		close(resultChan)
	}()

	select {
	case r := <-resultChan:
		return r.loc, r.ip
	case <-ctx.Done():
		// 结果与取消同时就绪时 select 随机选支，可能丢掉已到的首胜。
		// 先非阻塞 drain 一次 resultChan，已就绪的结果优先返回。
		select {
		case r := <-resultChan:
			return r.loc, r.ip
		default:
			return "", ""
		}
	}
}

// FetchCFTrace 从cloudflare 的cdn-cgi/trace API获取CDN节点位置
func FetchCFTrace(httpClient *http.Client, ctx context.Context, baseURL string) (string, string) {
	url := utils.JoinURL(baseURL, "cdn-cgi/trace")

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", ""
	}

	for key, value := range cfCommonHeaders() {
		req.Header.Set(key, value)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", ""
	}
	// 修复：非 200 时原先直接 return，响应体未关闭导致连接泄漏
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}

	// 增加 LimitReader，防止罕见的恶意节点返回无限数据
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024))
	if err != nil && err != io.EOF {
		return "", ""
	}

	var loc, ip, fl, ts string
	for line := range strings.SplitSeq(string(body), "\n") {
		switch {
		case strings.HasPrefix(line, "loc="):
			loc = strings.TrimPrefix(line, "loc=")
		case strings.HasPrefix(line, "ip="):
			ip = strings.TrimPrefix(line, "ip=")
		case strings.HasPrefix(line, "fl="):
			fl = strings.TrimPrefix(line, "fl=")
		case strings.HasPrefix(line, "ts="):
			ts = strings.TrimPrefix(line, "ts=")
		}
	}
	// 真 trace 恒同时带 fl 与 ts。两条都要求出现且值合理：
	// - ts 须为数字（允许小数时间戳）且落在合理纪元区间；
	// - fl 须非空且合理（含 FPS 或键值/标识符形态），拒绝单 fl 伪 trace。
	loc = strings.TrimSpace(loc)
	ip = strings.TrimSpace(ip)
	flT := strings.TrimSpace(fl)
	tsT := strings.TrimSpace(ts)
	if flT == "" || tsT == "" || !isReasonableCFFl(flT) {
		return "", ""
	}
	tsVal, err := strconv.ParseFloat(tsT, 64)
	if err != nil || !isReasonableCFTimestamp(tsVal) {
		return "", ""
	}
	if !reCFLoc.MatchString(loc) || net.ParseIP(ip) == nil {
		return "", ""
	}
	return loc, ip
}

var reCFLoc = regexp.MustCompile(`^[A-Z]{2}$`)

// isReasonableCFTimestamp 判断 ts 是否落在合理纪元区间：
// 下限 1e9（2001-09）排除 0/占位值；毫秒级 ts（>=1e12）先除以 1000
// 归一到秒（1e12 秒约为公元 33658 年，真实秒级 ts 不可能达到）；
// 上限当前时间 +10 年，容忍本机时钟漂移与超前时间。
// NaN/Inf 与两个边界比较均不成立，一并被拒。
func isReasonableCFTimestamp(ts float64) bool {
	if ts >= 1e12 {
		ts /= 1000
	}
	if ts < 1e9 {
		return false
	}
	return ts <= float64(time.Now().AddDate(10, 0, 0).Unix())
}

// isReasonableCFFl 判断 fl 值是否像真实 trace 的字段：
// 含 FPS 标记，或键值形态（k=v / k:v），或至少两位的标识符 token。
// 单字符/空白/纯符号一律拒绝，避免 fl=x 之类伪 trace 蒙混。
// 纯字母且不足三位的 token（如 "ab"）也拒绝：真实 fl 是边缘节点的十六进制
// 标识或长串，两位纯字母只是占位形态。
func isReasonableCFFl(fl string) bool {
	if fl == "" {
		return false
	}
	if strings.Contains(strings.ToUpper(fl), "FPS") {
		return true
	}
	if i := strings.IndexAny(fl, "=:"); i > 0 && i < len(fl)-1 {
		return true
	}
	if len(fl) < 2 {
		return false
	}
	hasDigit := false
	for _, r := range fl {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	if !hasDigit && len(fl) < 3 {
		return false
	}
	return true
}

// checkCFEndpoint 检查指定的 Cloudflare 端点是否可达，并返回是否成功和错误信息。
//
// ctx 由调用方传入：旧实现自建 context.Background() + 3s，调用方取消后
// 预检仍会逐个跑满 3 秒，一轮检测的收尾被这条分支拖住。
func checkCFEndpoint(ctx context.Context, httpClient *http.Client, url string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false, err
	}

	for key, value := range cfCommonHeaders() {
		req.Header.Set(key, value)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	// 与 gstatic 同口径：2xx 且响应体为空即视为连通。
	// 代理常把 204 改写成 200 空体；若只认 204 会把这些节点误杀。
	// 用 GET 而非 HEAD：Go 对 HEAD 响应恒置 NoBody，读 1KB 永远为 0，
	// 无法发现 200 劫持/提示页正文；GET 保留前 1KB 空体判定。
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if readErr != nil && len(body) == 0 {
			return false, readErr
		}
		if len(body) > 0 {
			slog.Debug("CF 测活响应带正文，疑似劫持页或提示页", "url", url, "length", len(body))
			return false, nil
		}
		slog.Debug("正常访问 CF 2xx 空体", "code", resp.StatusCode)
		return true, nil
	}
	switch resp.StatusCode {
	case 403:
		slog.Debug("CF 代理访问自身返回 403，剔除")
		return false, nil
	default:
		slog.Debug("CF 返回非预期状态码", "code", resp.StatusCode)
		return false, nil
	}
}

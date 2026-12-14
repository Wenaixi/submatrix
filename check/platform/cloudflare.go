// Package platform 解锁检测平台
package platform

import (
	"context"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wenaixi/submatrix/utils"
	"github.com/metacubex/mihomo/common/convert"
)

var CfCdnApis = []string{
	"https://4.ipw.cn",
	"https://www.cloudflare.com",
	"https://api.ipify.org",
	"https://iplark.com",
	"https://ifconfig.co",
	"https://api.ip2location.io",
	"https://api.ip.sb",
	"https://realip.cc",
	"https://ipapi.co",
	"https://free.freeipapi.com",
	"https://api.myip.com",
	"https://api.ipbase.com",
	"https://api.ipquery.io",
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

// CheckCloudflare 检测当前客户端是否可以访问 Cloudflare CDN。
//
// 保留无 ctx 的签名：check.go 的调用点仍在使用它，改签名会连带改动消费侧。
// 需要跟随本轮检测取消的调用方改用 CheckCloudflareCtx。
func CheckCloudflare(httpClient *http.Client) (cloudflare bool, cfRelayLoc string, cfRelayIP string) {
	return CheckCloudflareCtx(context.Background(), httpClient)
}

// CheckCloudflareCtx 与 CheckCloudflare 同语义，但生命周期交给调用方的 ctx：
// 本轮检测取消时，204 预检与 trace 探测都会立即收敛，不再各自跑满固定超时。
func CheckCloudflareCtx(ctx context.Context, httpClient *http.Client) (cloudflare bool, cfRelayLoc string, cfRelayIP string) {
	const retries = 2
	var ok bool
	var err error

	for i := range retries {
		ok, err = checkCFEndpoint(ctx, httpClient, "http://cp.cloudflare.com/generate_204", 204)
		if ok {
			break
		}
		if err == nil && !ok {
			break
		}
		if i < retries-1 {
			time.Sleep(time.Duration(i+1) * 300 * time.Millisecond)
		}
	}

	if err != nil || !ok {
		slog.Debug("Cloudflare 204 连通性预检失败", "error", err, "ok", ok)
		cfRelayLoc, cfRelayIP = getCFTrace(ctx, httpClient)

		if cfRelayLoc != "" && cfRelayIP != "" {
			slog.Debug("Cloudflare CDN 检测成功", "loc", cfRelayLoc, "ip", cfRelayIP)
			return true, cfRelayLoc, cfRelayIP
		}

		return false, "", ""
	}
	slog.Debug("Cloudflare 204 连通性 OK")
	return true, "", ""
}

// cfTraceBudget 单次 CF trace 的总预算。
//
// 仍取 10s，不收紧：免费节点的首包与握手常慢到 3-5s，把预算压到 3s 会把
// 活节点判成「CF 不可达」，在 drop-bad-cf-nodes 开启时直接丢节点——那是拿
// 准确性换取消速度，属于另一个错误。本项修复只做「可取消」，不动时长。
const cfTraceBudget = 10 * time.Second

// GetCFTrace 获取 Cloudflare Trace 的 loc 和 ip。
//
// 保留无 ctx 的签名：既有测试与旧调用点仍在用它。需要节点级取消的调用方
// 改用 getCFTrace 或 CheckCloudflareCtx。
func GetCFTrace(httpClient *http.Client) (string, string) {
	return getCFTrace(context.Background(), httpClient)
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

	var loc, ip string
	for line := range strings.SplitSeq(string(body), "\n") {
		if after, ok := strings.CutPrefix(line, "loc="); ok {
			loc = after
		}
		if after, ok := strings.CutPrefix(line, "ip="); ok {
			ip = after
		}
	}
	return loc, ip
}

// checkCFEndpoint 检查指定的 Cloudflare 端点是否可达，并返回是否成功和错误信息。
//
// ctx 由调用方传入：旧实现自建 context.Background() + 3s，调用方取消后
// 预检仍会逐个跑满 3 秒，一轮检测的收尾被这条分支拖住。
func checkCFEndpoint(ctx context.Context, httpClient *http.Client, url string, expectedStatus int) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "HEAD", url, nil)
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

	switch resp.StatusCode {
	case expectedStatus:
		slog.Debug("正常访问 CF 204")
		return true, nil
	case 403:
		slog.Debug("CF 代理访问自身返回 403，剔除")
		return false, nil
	default:
		slog.Debug("CF 返回非预期状态码", "code", resp.StatusCode)
		return false, nil
	}
}

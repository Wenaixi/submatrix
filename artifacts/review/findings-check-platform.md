# check/platform 只读审查发现清单

范围：check/platform/ 全部文件（含 *_test.go）。共 14 条：P0 0 / P1 4 / P2 7 / P3 3。
排序：P0（数据丢失/安全/必崩）> P1（功能错）> P2（边界/体验）> P3（轻微）。本次未发现 P0。

| id | 严重度 | 位置 | 标题 | 置信 |
|---|---|---|---|---|
| check-platform-01 | P1 | check/platform/cloudflare.go:131 | FetchCFTraceFirstConcurrent 成功结果可能被 select 随机丢弃（cancel 与返回值竞速） | high |
| check-platform-02 | P1 | check/platform/cloudflare.go:105 | CF trace 只随机探 1 个端点，13 个备选全被砍掉，并发/once/WaitGroup 结构空转 | high |
| check-platform-03 | P1 | check/platform/openai.go:68 | CheckClient / CheckCookies 不看 HTTP 状态码，4xx/5xx 错误页被当成「OpenAI 可用」 | high |
| check-platform-04 | P1 | check/platform/speed.go:89 | speed-test-url 用 Contains 判 random：自定义 URL 被静默覆盖；随机池为空时字面量 random 被当 URL 发出 | high |
| check-platform-05 | P2 | check/platform/openai.go:40 | CheckCookies 的关键词 unsupported_country 是键名 unsupported_countries 的子串，可能恒判「不支持」 | low |
| check-platform-06 | P2 | check/platform/google.go:27 | 测活回退分支 checkCFEndpoint 自建 Background ctx，调用方取消后仍逐个跑满 3 秒 | high |
| check-platform-07 | P2 | check/platform/cloudflare.go:81 | GetCFTrace 硬编码 10 秒 Background 超时，节点级无法取消或缩短 | high |
| check-platform-08 | P2 | check/platform/gemini.go:108 | Gemini 非 200 一律返回普通 error，403/451 的地区封锁语义与 bot 分支不一致，封锁地区拿不到标签 | medium |
| check-platform-09 | P2 | check/platform/netflix.go:18 | Netflix 只按 200 判解锁，跟随重定向后落地的首页/登录页同样是 200 | medium |
| check-platform-10 | P2 | check/platform/youtube.go:51 | YouTube 除 301/302 外不判状态码，429/403 错误页被当成「可访问但解析不出地区」，由调用方用 Google 地区兜底 | medium |
| check-platform-11 | P2 | check/platform/speed.go:162 | 测速中途连接重置时已下载的字节被整体丢弃，快节点被判 speed_fail/slow | medium |
| check-platform-12 | P3 | check/platform/iprisk.go:41 | CheckIPRisk 解析依赖固定行号，且失败返回空串+nil 把「解析失败」伪装成「没有风险」 | high |
| check-platform-13 | P3 | check/platform/tiktok.go:32 | CheckTikTok 每次调用都 MustCompile 正则，逐节点重复编译 | high |
| check-platform-14 | P3 | check/platform/google.go:10 | CheckGoogle 零调用且把子检测错误吞成 nil，与同文件 CheckAliveWithFallback 修好的错误契约相反 | high |

---

## check-platform-01 · P1 · FetchCFTraceFirstConcurrent 成功结果可能被 select 随机丢弃（cancel 与返回值竞速）

- 位置：check/platform/cloudflare.go:131
- 置信度：high
- 后果：CheckCloudflare 返回 false，DropBadCfNodes 打开时该节点被当作故障（scoreAndRecycle ... alive_fail）丢弃并计入失败；即使不丢弃，CfLoc/CfIP 为空也会让后续地区判定与命名降级。

原文：

```go
			loc, ip := FetchCFTrace(httpClient, ctx, url)
			if loc != "" && ip != "" {
				once.Do(func() {
					resultChan <- result{loc, ip}
					cancel()
				})
				return
			}
```

**为什么是缺陷**：goroutine 先往容量 1 的 resultChan 塞入成功结果，紧接着调用 cancel()。此时函数末尾的 select（cloudflare.go:154-159）里 `case r := <-resultChan` 与 `case <-ctx.Done()` 同时就绪，而 Go 的 select 在多路就绪时随机选择。约一半概率走 ctx.Done() 分支返回 (",")，把已经拿到的 loc/ip 丢掉。

**触发条件**：节点 204 预检失败但 cdn-cgi/trace 成功（例如 HEAD 被中间设备拦截、GET trace 通），CheckCloudflare 走 GetCFTrace 分支且 trace 真的返回了 loc 与 ip。

**最小修复**：

once.Do 里只送结果、不在这里 cancel；其余 goroutine 由 GetCFTrace 的 defer cancel() 统一收敛：
```go
once.Do(func() {
	resultChan <- result{loc, ip} // 只送结果：cancel 会让 Done 与 resultChan 同时就绪，select 随机丢掉成功值
})
```

## check-platform-02 · P1 · CF trace 只随机探 1 个端点，13 个备选全被砍掉，并发/once/WaitGroup 结构空转

- 位置：check/platform/cloudflare.go:105
- 置信度：high
- 后果：CF 可达性判定变成掷骰子：同一节点多次测得的 IsCfAccessible/CfLoc/CfIP 不稳定；DropBadCfNodes 下可用节点被随机丢弃，命名与地区兜底随之抖动。

原文：

```go
	// 乱序 + 截取前1, 减轻网络负载
	apis := shuffle(CfCdnApis)
	if len(apis) > 1 {
		apis = apis[:1]
	}
```

**为什么是缺陷**：CfCdnApis 有 13 条（cloudflare.go:18-32），被砍成 1 条后：retries 恒为 1、只有一个 goroutine、once/WaitGroup/close(resultChan) 全部只服务一个请求，所谓「并发取第一个成功」实际不存在。命中哪一个完全随机，而 api.ipbase.com / ipapi.co / ifconfig.co 这类需要 key 或对机房 IP 返回 403/HTML，FetchCFTrace 又严格要求 loc 与 ip 都非空才算成功，于是「这次抽到谁」直接决定该节点是否被判为 CF 可达。

**触发条件**：节点 204 预检失败后进入 trace 分支，且随机抽中的那个端点不可用（无需 key 的可选项只占少数）。

**最小修复**：

保留前 3 条即可让既有并发结构真正生效（首胜 cancel 已具备）：
```go
	if len(apis) > 3 {
		apis = apis[:3]
	}
```

## check-platform-03 · P1 · CheckClient / CheckCookies 不看 HTTP 状态码，4xx/5xx 错误页被当成「OpenAI 可用」

- 位置：check/platform/openai.go:68
- 置信度：high
- 后果：节点名被写上 GPT / GPT⁺（check.go:1285-1289：clientOK||cookiesOK → GPT，两者皆真 → GPT⁺），产物 all.yaml 里出现标称「OpenAI 可用」但实际不可用的节点，用户按标签挑节点必然踩空。

原文：

```go
	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return false, err
	}

	// 检查是否包含 "unsupported_country" 和 "vpn 关键词
	lower := strings.ToLower(string(body))
	return !strings.Contains(lower, "unsupported_country") && !strings.Contains(lower, "vpn"), nil
```

**为什么是缺陷**：判定完全建立在响应正文的两个关键词上，statusCode 从头到尾没被读取。403（Cloudflare 拦截页或地区封锁）、502/503（上游错误页）、429（限流页）只要正文里不含 unsupported_country 与 vpn，就返回 true。CheckCookies（openai.go:40-46）同样只看正文。

**触发条件**：节点落地到被 OpenAI/Cloudflare 直接拒绝的出口 IP，或上游返回任意 4xx/5xx 页面，且页面正文不含这两个关键词。

**最小修复**：

两个函数各在读 body 前加一道状态码闸：
```go
	if resp.StatusCode >= 400 {
		return false, nil // 4xx/5xx 不是「可用」，错误页正文不可信
	}
```

## check-platform-04 · P1 · speed-test-url 用 Contains 判 random：自定义 URL 被静默覆盖；随机池为空时字面量 random 被当 URL 发出

- 位置：check/platform/speed.go:89
- 置信度：high
- 后果：(1) 用户指定的测速目标被悄悄换掉，速度与门槛判定与预期不符（跨境测速偏低 → 节点被判 slow，只进 all-raw）；(2) 所有节点对 `random` 发请求失败，整组 0 可用。

原文：

```go
	// 确定测速 URL，根据配置使用随机下载测速链接
	url := strings.TrimSpace(speedURL)
	if strings.Contains(url, "random") && len(testURLs) > 0 {
		url = testURLs[rand.IntN(len(testURLs))]
	}
	if url == "" {
		slog.Debug("测速 URL 为空，跳过测速", "downloadMB", downloadMB)
		return 0, 0, nil
	}
```

**为什么是缺陷**：两处语义错误叠在一处。(1) 用 Contains 把「配置值等于 random」写成了「任意位置含 random」：组内 speed-test-url 配成 https://mirror.example.com/random/1gb.bin 或带 ?tag=random 的地址时会被整条替换成内置随机址，配置静默失效。(2) 空值语义只认 url == ""，一旦 testURLs 为空（speed_var.go 由测试生成，历史上真实发生过被覆盖成空数组），len(testURLs) > 0 不成立，字面量 random 会留在 url 里继续往下走。

**触发条件**：(1) 组配置的测速地址路径或 query 含 random；(2) fastSpeedTestURLs 与 SpeedTestURLs 同时为空（生成脚本写入空数组且 init 回退失效）。

**最小修复**：

改成等值判定，并在随机池为空时走「关闭测速」语义：
```go
	if url == "random" {
		if len(testURLs) == 0 {
			return 0, 0, nil // 没有可用的随机址，等同关闭测速
		}
		url = testURLs[rand.IntN(len(testURLs))]
	}
```

## check-platform-05 · P2 · CheckCookies 的关键词 unsupported_country 是键名 unsupported_countries 的子串，可能恒判「不支持」

- 位置：check/platform/openai.go:40
- 置信度：low
- 后果：cookiesOK 恒 false，check.go:1285 的双条件退化为只看 clientOK：全量节点最多只被标成 GPT，永远拿不到 GPT⁺；「cookies 检测」这条判据整体失效（既不拦截也不加分）。

原文：

```go
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return false, err
	}

	// 服务器明确返回 unsupported_country：有结论，不是错误
	return !strings.Contains(strings.ToLower(string(body)), "unsupported_country"), nil
```

**为什么是缺陷**：该端点返回的是「不支持国家清单」，键名若为 unsupported_countries（复数），其字节序列包含 unsupported_country，Contains 恒为 true → cookiesOK 恒 false。confidence=low：缺少证据，需要抓一次真实响应体确认键名（curl -s -A 'Mozilla/5.0' https://api.openai.com/compliance/cookie_requirements | head -c 400），仓库内没有该响应样本。

**触发条件**：响应体里出现形如 "unsupported_countries":{...} 的键，任何地区都一样，与当前 IP 是否受支持无关。

**最小修复**：

用带结尾引号的精确形态匹配，避开复数键名：
```go
	// 键名是 unsupported_countries，Contains("unsupported_country") 会恒命中
	return !strings.Contains(string(body), `"unsupported_country"`), nil
```

## check-platform-06 · P2 · 测活回退分支 checkCFEndpoint 自建 Background ctx，调用方取消后仍逐个跑满 3 秒

- 位置：check/platform/google.go:27
- 置信度：high
- 后果：检测进入取消阶段后仍有 worker 卡在每个失败节点上最多 3 秒，取消不生效：整轮收尾时间被拉长，容器 stop 或强制关闭时无法及时退出。

原文：

```go
func CheckAliveWithFallback(httpClient *http.Client, ctx context.Context) (bool, error) {
	ok1, err1 := CheckGstatic(httpClient, ctx)
	if err1 == nil && ok1 {
		return true, nil
	}
	// 回退 Cloudflare 端点（cp.cloudflare.com 国内可达）
	ok2, err2 := checkCFEndpoint(httpClient, "http://cp.cloudflare.com/generate_204", 204)
	if err2 == nil && ok2 {
		return true, nil
	}
```

**为什么是缺陷**：gstatic 分支把 ctx 一路透传给 http.NewRequestWithContext，而回退分支调用的 checkCFEndpoint（cloudflare.go:204-207）签名里根本没有 ctx，内部是 context.WithTimeout(context.Background(), 3*time.Second)。于是只有回退这一半完全不吃调用方的取消与超时。

**触发条件**：本轮检测已被取消（checkCtxDone 为真、ForceClose、或组级 ctx 超时）时，仍有节点在 checkAlive 内失败并走进回退分支。

**最小修复**：

给 checkCFEndpoint 加 ctx 参数并派生超时，CheckAliveWithFallback 传入调用方 ctx：
```go
func checkCFEndpoint(ctx context.Context, httpClient *http.Client, url string, expectedStatus int) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
```
另一处调用点 cloudflare.go:54 传 context.Background() 即可保持原行为。

## check-platform-07 · P2 · GetCFTrace 硬编码 10 秒 Background 超时，节点级无法取消或缩短

- 位置：check/platform/cloudflare.go:81
- 置信度：high
- 后果：一轮检测中 CF 阶段的耗时被这类节点线性放大（数千节点乘最坏 13 秒量级），与 worker 并发数相乘后表现为「检测长时间卡在活体阶段」；取消整轮也压不住这段尾巴。

原文：

```go
// GetCFTrace 获取 Cloudflare Trace 的 loc 和 ip,并设置 10s 超时
func GetCFTrace(httpClient *http.Client) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return FetchCFTraceFirstConcurrent(httpClient, ctx, cancel)
}
```

**为什么是缺陷**：这是节点级最贵的路径，硬超时比同模块的 204 预检（3s）大三倍以上，而且没有 ctx 入参：调用链 CheckCloudflare(job.Client.Client) → GetCFTrace 完全拿不到 job 的 ctx，media-check-timeout 或组 timeout 这类配置对它无效。

**触发条件**：任一节点 204 预检失败（网络错误或非 204），每个这样的节点最多再占用 10 秒；免费源里失效与慢节点占大头。

**最小修复**：

把 ctx 从上层透传进来并把硬超时降到预检同量级：
```go
func GetCFTrace(ctx context.Context, httpClient *http.Client) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return FetchCFTraceFirstConcurrent(httpClient, ctx, cancel)
}
```
需同时给 CheckCloudflare 加 ctx 参数，并在 check.go:903 传入本轮 ctx。

## check-platform-08 · P2 · Gemini 非 200 一律返回普通 error，403/451 的地区封锁语义与 bot 分支不一致，封锁地区拿不到标签

- 位置：check/platform/gemini.go:108
- 置信度：medium
- 后果：同一地区的结论随响应形态漂移：有的节点被标 GM 或 GMˀ，有的完全没有 Gemini 标记，产物里出现「同地区一部分节点解锁 Gemini」的假象。

原文：

```go
	// bot 检测：被重定向到 /sorry/ 后停止，最终落在非 200 页面
	if botDetected {
		return GeminiStatus{}, ErrGeminiBotDetected
	}

	if resp.StatusCode != http.StatusOK {
		// 非 200 且非 sorry，视为地区不可访问（如 403/451）
		return GeminiStatus{}, fmt.Errorf("gemini: unexpected status %d", resp.StatusCode)
	}
```

**为什么是缺陷**：注释自己写了「403/451 视为地区不可访问」，实现却只是 fmt.Errorf。调用方 check.go:1372-1381 里只有 errors.Is(err, ErrGeminiBotDetected) 会降级到 CheckGeminiByCountry，其余 err 全归入「Gemini 不可达」直接放弃。同一个封锁地区，被 /sorry/ 拦截能得出结论，直接返回 451 就什么结论都没有；isRetryable 对这类错误返回 false，也不会重试纠正。

**触发条件**：出口 IP 所在地区 Gemini 直接返回 451（法律限制）或 403（地区封锁页），且未触发 /sorry/ 重定向。

**最小修复**：

把地区封锁做成与 ErrGeminiBotDetected 同级的哨兵错误，交给调用方降级：
```go
var ErrGeminiRegionBlocked = errors.New("gemini: region blocked (403/451)")

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnavailableForLegalReasons {
		return GeminiStatus{}, ErrGeminiRegionBlocked
	}
```
调用方沿用 check.go:1372 那条 CheckGeminiByCountry 降级分支即可。

## check-platform-09 · P2 · Netflix 只按 200 判解锁，跟随重定向后落地的首页/登录页同样是 200

- 位置：check/platform/netflix.go:18
- 置信度：medium
- 后果：Netflix 解锁标记在多数地区恒真，节点名上的 NF 角标失去区分度；按标签筛节点会挑到实际看不到内容的节点。

原文：

```go
	defer resp.Body.Close()

	if resp.StatusCode == 200 {
		return true, nil
	}
	return false, nil
```

**为什么是缺陷**：http.Client 默认跟随重定向，代码既没设 CheckRedirect，也没校验 resp.Request.URL 是否仍停在 /title/<id>，更没看正文。任何 200 都算解锁：被重定向到首页、登录页、地区提示页（这些通常也是 200）都会被判 true。

**触发条件**：节点出口地区无版权或触发地区提示，Netflix 把 /title/81280792 重定向或直接返回 200 的提示页。

**最小修复**：

补一道最终 URL 校验（最小改动，不引入正文解析）：
```go
	if resp.StatusCode == http.StatusOK && strings.Contains(resp.Request.URL.Path, "/title/81280792") {
		return true, nil
	}
	return false, nil
```
更强判据是读正文匹配 "Not available in your region"，属后续增量。

## check-platform-10 · P2 · YouTube 除 301/302 外不判状态码，429/403 错误页被当成「可访问但解析不出地区」，由调用方用 Google 地区兜底

- 位置：check/platform/youtube.go:51
- 置信度：medium
- 后果：被 YouTube 限流或封锁的节点仍被写成 YT 地区（并带 ⁻Premium 后缀）进入产物标签，与「节点实际打不开 YouTube」相反。

原文：

```go
	// CN IP 常见情形：302 跳转到非 YouTube 域，body 为空或极短
	// 直接在状态码层面识别，不依赖 body 内容
	if resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusMovedPermanently {
		loc := resp.Header.Get("Location")
		if strings.Contains(loc, "google.cn") || strings.Contains(loc, "sorry") {
			return "CN", nil
		}
	}

	// INNERTUBE_CONTEXT_GL 在页面前 256KB 内，超出无需读取
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
```

**为什么是缺陷**：只有 301/302 分支看了状态码，其余一律读 body 找 INNERTUBE_CONTEXT_GL。429（限流）、403（风控或地区封锁）、503（错误页）读不到特征码就返回空串，而调用方 check.go:1348 的降级分支 `case job.GoogleCountry != "" && ytRaw != "CN"` 会把 job.GoogleCountry 直接写成 YouTube 地区，即按 Google 策略页的地区报「YouTube 解锁」。顺带一处注释与代码不符：注释写「前 256KB」，LimitReader 只有 128KB，特征码若落在 128~256KB 会被静默截断。

**触发条件**：YouTube 返回 429/403/503（免费节点出口 IP 被 Google 风控的常见形态），且同节点 GetGoogleCountry 有值。

**最小修复**：

在读 body 前拦住明确的失败状态，别让它落到降级分支：
```go
	if resp.StatusCode >= 400 {
		return "", nil // 429/403/503 不是地区结论，不能作为「可访问」
	}
```
同时把注释的 256KB 改成 128KB，或把 LimitReader 提到 256KB。

## check-platform-11 · P2 · 测速中途连接重置时已下载的字节被整体丢弃，快节点被判 speed_fail/slow

- 位置：check/platform/speed.go:162
- 置信度：medium
- 后果：带宽其实够的节点因为一次 RST 被踢出赛马：可用节点偏少，all.yaml 与 all-raw 的差异里混进「其实够快」的节点。

原文：

```go
	copiedBytes, err := io.Copy(io.Discard, limitedReader)

	// 如果错误是“超时”或“EOF”，这是测速的正常结束状态，不应视为 Failure
	// 使用 errors.Is 处理嵌套错误。因为网络超时抛出的错误通常是被包装过的
	if err != nil && err != io.EOF && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		return 0, 0, err
	}
```

**为什么是缺陷**：只有超时、EOF、Canceled 三类被视为正常结束。免费源节点最典型的失败形态是下载到一半被上游 RST（ECONNRESET、io.ErrUnexpectedEOF），此时 copiedBytes 已经很大、速度其实达标，但函数直接 return (0,0,err)；check.go:997 的 `success := err == nil && speed >= pc.grp.MinSpeed` 于是判失败，节点被标 _state=slow 只进 all-raw，不进 all.yaml。

**触发条件**：downloadMB 尚未读满时连接被重置或对端提前断开（ECONNRESET、io.ErrUnexpectedEOF、unexpected EOF）。

**最小修复**：

先把已读字节转成速度，只有一点都没读到才算失败：
```go
	readErr := err
	if readErr != nil && readErr != io.EOF && !errors.Is(readErr, context.DeadlineExceeded) && !errors.Is(readErr, context.Canceled) && copiedBytes == 0 {
		return 0, 0, readErr
	}
```
copiedBytes > 0 时继续往下算速度，日志里带上 readErr 便于观测。

## check-platform-12 · P3 · CheckIPRisk 解析依赖固定行号，且失败返回空串+nil 把「解析失败」伪装成「没有风险」

- 位置：check/platform/iprisk.go:41
- 置信度：high
- 后果：IP 风险列静默为空：WebUI 与报告里看不出「查不到」还是「0% 风险」，排查时没有线索；变量 rist 只参与非空条件、不参与输出，也是该解析路径未完成的旁证。

原文：

```go
		lines := strings.Split(contentAfterAPI, "\n")

		if len(lines) < 7 {
			return "", fmt.Errorf("IP Fraud Risk API响应格式不正确")
		}
		var score, rist string
		{
			score = secondField(strings.TrimSpace(lines[4]))
			rist = secondField(strings.TrimSpace(lines[5]))
		}

		if score != "" && rist != "" {
			// return score + "%" + " " + rist, nil   // 如果要同时输出 rist
			return score + "%", nil
		}
```

**为什么是缺陷**：两个独立问题。(1) 行号 4/5 硬编码：scamalytics 页面只要多或少一个空行、或换行风格变化，就会取到别的字段甚至空串，而长度闸只有 `< 7` 这种粗粒度判断。(2) 两个字段都非空才返回结果，否则掉出 if 落到函数尾部 `return "", nil`，错误被吞成 nil：调用方 check.go:1415 的 `if err == nil { job.Result.IPRisk = risk }` 无法区分失败与无风险，只在失败时写日志的分支（check.go:1418）永远不触发。

**触发条件**：scamalytics 页面结构变动、被 Cloudflare 挑战页替换（200 + HTML）、或该 IP 无记录页。

**最小修复**：

解析不出就如实报错，让调用方的日志与重试逻辑生效：
```go
		if score == "" || rist == "" {
			return "", fmt.Errorf("IP Fraud Risk 字段解析失败: %q / %q", lines[4], lines[5])
		}
```

## check-platform-13 · P3 · CheckTikTok 每次调用都 MustCompile 正则，逐节点重复编译

- 位置：check/platform/tiktok.go:32
- 置信度：high
- 后果：纯 CPU 与分配浪费：媒体检测阶段每秒多出成百次正则编译，拖慢整轮检测吞吐（不改变结论正确性，故列 P3）。

原文：

```go
	// 使用正则匹配 "region":"XX"
	re := regexp.MustCompile(`"region"\s*:\s*"([A-Z]{2})"`)
	matches := re.FindSubmatch(body)
	if len(matches) >= 2 {
		return string(matches[1]), nil
	}
```

**为什么是缺陷**：这个正则是常量，却在每个节点的每次调用（含 withRetry 重试）里重新编译。regexp.Compile 的成本远高于匹配本身，而媒体检测阶段并发度高、节点数以千计，等于对同一个常量模式做数千次编译。同包其他文件（youtube.go:11、google_loc.go:13、gemini.go:33-38）都把正则提到包级 var，此处是唯一例外。

**触发条件**：组内启用 tiktok 平台检测且存活节点数量可观（如 free-a 抓取的上万节点里存活数百个，再叠加重试）。

**最小修复**：

提成包级变量，函数内只匹配：
```go
var reTikTokRegion = regexp.MustCompile(`"region"\s*:\s*"([A-Z]{2})"`)
```
函数体里改用 reTikTokRegion.FindSubmatch(body)。

## check-platform-14 · P3 · CheckGoogle 零调用且把子检测错误吞成 nil，与同文件 CheckAliveWithFallback 修好的错误契约相反

- 位置：check/platform/google.go:10
- 置信度：high
- 后果：当前是死代码不产生后果；一旦被接回调用链，测活失败原因立刻恒为 <nil>，重现「某组 0 可用却看不到超时或证书错误」的排查困境。

原文：

```go
func CheckGoogle(httpClient *http.Client, ctx context.Context) (bool, error) {
	if success, err := checkGoogleEndpoint(httpClient, ctx, "https://gstatic.com/generate_204", 204); err == nil && success {
		return checkGoogleEndpoint(httpClient, ctx, "https://www.google.com/generate_204", 204)
	}
	return false, nil
}
```

**为什么是缺陷**：全仓 grep CheckGoogle( 只有定义处，生产路径只走 CheckAliveWithFallback（check.go:1198）。而这个死函数在 gstatic 探测出现错误时 `return false, nil`，把网络错误吞成「无错误但不成功」——正是 google.go:24-26 注释里点名要杜绝的写法（那段注释说的就是「此前两个分支都把子检测的 err 吞成 nil」）。同一文件两种错误契约并存，后来者接回它就会重新踩坑。

**触发条件**：未来把 CheckGoogle 接回测活路径，且节点 gstatic 超时或连接被拒。

**最小修复**：

零调用直接删除；若要保留，透传错误：
```go
	if success, err := checkGoogleEndpoint(httpClient, ctx, "https://gstatic.com/generate_204", 204); err != nil {
		return false, err
	} else if !success {
		return false, nil
	}
```


# check 核心包只读审查发现（check-core）
范围：`check/check.go`、`check/progress.go`、`check/eta.go`、`check/decay.go`、`check/dialguard.go`、`check/mihomo.go`、`check/analysis_stats.go`、`check/proxy_dialer.go`
共 15 条：P1 3 / P2 8 / P3 4

## check-core-01 [P1] 测速阶段向媒体阶段转发时，取消分支丢弃 job 且不 Close，节点与 mihomo 实例静默泄漏
- 位置：`check/check.go:1051`
- 置信度：high

```go
				// 流转：与 alive 阶段保持一致，用 select 响应取消。
				// 裸发送在媒体闸门被 NetGuard 长期压制时会卡住发送方，
				// 导致本轮收尾被无谓延迟。
				select {
				case pc.mediaChan <- job:
				case <-ctx.Done():
				}
```

**为什么是缺陷**

触发：组配置 success-limit>0 且达到上限（check.go:1047 的 cancel()）或用户强制关闭（check.go:533 的 cancel()）。此刻 select 两个分支同时就绪（媒体 worker 仍在排空 mediaChan），Go 随机选支；选中 <-ctx.Done() 时既没有把 job 送进 mediaChan，也没有 job.Close()，更没有 CountSpeed/CountMedia。后果：该节点既不进 pc.results（all.yaml / all-raw.yaml / nodes-view.json 都看不到），也不进慢速结果；job.Client 的 mihomo proxy 实例、clientCtx、conns 表全部保留到进程结束；分阶段进度分母 aliveSuccess 包含它、done 不含它，进度永久差一截（直到 Finalize 兜到 100%）。达到上限那一轮在途节点越多丢得越多。

**触发条件**

success-limit 命中或强制关闭时，任意正处于「测活通过→测速通过→转发媒体」窗口的节点

**最小修复**

```go
select {
	case pc.mediaChan <- job:
	case <-ctx.Done():
		if job.speedMarked.CompareAndSwap(false, true) {
			pc.pt.CountSpeed(false)
		}
		job.Close()
	}
```

## check-core-02 [P1] GenerateAnalysisReport 统计不排除 _state=slow，报告可用数与落盘产物口径分叉
- 位置：`check/analysis_stats.go:295`
- 置信度：high

```go
	localSuccess := make(map[string]int)
	for _, result := range pc.results {
		if result.Proxy != nil {
			if subURL, ok := result.Proxy["sub_url"].(string); ok {
				localSuccess[subURL]++
			}
		}
	}
```

**为什么是缺陷**

同一份 pc.results 里，save.go:517 只让 state==alive 进 all.yaml，CollectGroupAliveNodes（本文件 104 行）也已按 _state 过滤；但这里的 localSuccess 与后面 318-334 行的 globalAnalysis/subAnalysis 遍历完全不看 _state。触发：任一组 min-speed>0 且存在测速不达标节点（生产常态，slow 是软禁用、仍留在 pc.results）。后果：SubStats 的 Success、subs_ranking 成功率、global_analysis.alive_count、subs-filter.yaml 达标清单、LastCheckResultStr 里 GUI 显示的可用数全部把 slow 算成可用；用户对账会看到「报告 10 个可用、客户端只加载 7 个」，差额随门槛变化。

**触发条件**

组开启 check-speed 且存在速度低于 min-speed 的 slow 节点

**最小修复**

```go
for _, result := range pc.results {
	if result.Proxy == nil {
		continue
	}
	if st, ok := result.Proxy["_state"].(string); ok && st != "" && st != "alive" {
		continue
	}
	localSuccess[subURL]++
}
```

## check-core-03 [P1] 测活通过后向测速转发时取消分支直接丢弃节点，结果彻底消失且无状态标记
- 位置：`check/check.go:928`
- 置信度：high

```go
				if speedON {
					select {
					case pc.speedChan <- job:

					case <-ctx.Done():
						job.Close()
					}
```

**为什么是缺陷**

触发：speedON 为真且 ctx 被取消（success-limit 命中或强制关闭）。job.Close() 释放了资源，但这个节点既没进 pc.results 也没被标成 slow/untested：不在 all.yaml、不在 all-raw.yaml、不在 nodes-view.json，日志也没有「丢弃 N 个节点」的汇总。后果与 01 同型但更隐蔽（不泄漏）：测活明明通过却永远看不到这些节点，数量无法核对；speedMarked 保持 false，分阶段进度 speedDone 永远追不上 aliveSuccess。

**触发条件**

success-limit / 强制关闭发生在节点刚从测活阶段通过、正转发到测速阶段时

**最小修复**

```go
case <-ctx.Done():
	if job.speedMarked.CompareAndSwap(false, true) {
		pc.pt.CountSpeed(false)
	}
	if job.Result.Proxy != nil {
		job.Result.Proxy["_state"] = "untested"
		job.Result.Proxy["_state_reason"] = "检测被中断"
		pc.resultChan <- job.Result
	}
	job.Close()
```

## check-core-04 [P2] reconcileCountries 只从单个分项扣一次，remain 未耗尽，sum(地区)!=alive 仍成立
- 位置：`check/analysis_stats.go:1263`
- 置信度：high

```go
		if remain > 0 {
			topKey, topVal := "", 0
			for k, v := range st.Countries {
				if k != "Unknown" && v > topVal {
					topKey, topVal = k, v
				}
			}
			if topKey != "" {
				st.Countries[topKey] -= min(topVal, remain)
			}
		}
```

**为什么是缺陷**

diff>0 且 Countries 的 Unknown 项缺失时，只挑当前最大的一个键扣 min(topVal, remain) 就收尾，没有循环。触发：节点名含 3 个以上国旗/角标（如 HK/SG/JP 三旗中转名），applyNodeToStats 给 Countries 加 3 次、Total 只加 1 次，diff=2，而最大分项计数只有 1，扣掉 1 后 sum 仍比 Total 多 1。后果：项目自己的硬不变式 sum(geography_distribution)==alive_count 依旧被破坏，前端地区之和仍对不上，而日志已经打了 Error，看起来像已修复，后续排查会当成无害日志放过。

**触发条件**

单个节点名里出现 3 个及以上可解析的国旗/角标组合

**最小修复**

```go
for remain > 0 {
	topKey, topVal := "", 0
	for k, v := range st.Countries {
		if k != "Unknown" && v > topVal {
			topKey, topVal = k, v
		}
	}
	if topKey == "" {
		break
	}
	cut := min(topVal, remain)
	st.Countries[topKey] -= cut
	remain -= cut
}
```

## check-core-05 [P2] 全局合并报告仍按包级 speedON（最后一组的开关）决定是否输出平均速度与速度门槛
- 位置：`check/analysis_stats.go:766`
- 置信度：high

```go
			sb.WriteString(" }\n")
			// 输出平均速度
			if speedON && st.SpeedCount > 0 {
				avgSpeed := st.SpeedSum / st.SpeedCount
				sb.WriteString("    avg_speed: ")
				if avgSpeed < 100 {
					sb.WriteString(strconv.Itoa(avgSpeed))
					sb.WriteString(" KB/s\n")
				} else {
					sb.WriteString(strconv.FormatFloat(float64(avgSpeed)/1024, 'f', 1, 64))
					sb.WriteString(" MB/s\n")
				}
```

**为什么是缺陷**

WriteGlobalAnalysisReport 明确用 speedON=true 灌数据（本文件 472-476 行注释就是为此），但紧接着的 saveDetailedAnalysis 又回到包级 speedON 判断。触发：多组混合配置（A 组 check-speed:true、B 组 false，且 B 排在最后）。后果：A 组已测出的 SpeedSum/SpeedCount 在全局报告每条 subs_ranking 里被整段丢弃（avg_speed 缺失），check_min_speed 写成 0、summary 写未开启下载测速，与「全局报告=所有组的全貌」定位矛盾，用户看到的是最后一组的配置而不是真实数据。

**触发条件**

最后一个被检测的组 check-speed=false，而前面某组 check-speed=true 且节点有速度

**最小修复**

```go
if st.SpeedCount > 0 {   // 以数据判定，不读包级 speedON
	avgSpeed := st.SpeedSum / st.SpeedCount
```

## check-core-06 [P2] 本轮零可用节点时直接 return，磁盘上残留上一轮的 subs-analysis.yaml 被当作本轮结果
- 位置：`check/analysis_stats.go:457`
- 置信度：high

```go
	globalAliveMu.Unlock()

	if len(keys) == 0 {
		slog.Warn("全局报告跳过：本轮没有任何可用节点")
		return
	}
```

**为什么是缺陷**

WriteGlobalAnalysisReport 在 keys 为空时只打一条 Warn 就返回，既不重写也不清空 stats/subs-analysis.yaml。触发：某一轮全部订阅源拉取失败或全部节点测活不过（免费源场景常见）。后果：前端「节点质检分析报告」继续读旧文件，展示上一轮的 alive_count、地区分布、订阅排行，用户以为这轮还有这么多可用节点；文件不更新意味着连时间戳都不矛盾，若不展示原始时间就完全看不出来是旧数据。

**触发条件**

一轮检测里没有任何 alive 节点（全组拉取失败或全灭）

**最小修复**

```go
if len(keys) == 0 {
	slog.Warn("全局报告：本轮零可用节点，写出空报告覆盖旧结果")
	saveDetailedAnalysis(newAnalysisStats(), map[string]*AnalysisStats{}, nil, totalPulled, nil)
	return
}
```

## check-core-07 [P2] DNS 解析失败即放行，与 mihomo 自用解析器两套口径，SSRF 拦截可被绕过
- 位置：`check/dialguard.go:43`
- 置信度：medium

```go
	// 域名：解析后判定。这里给 2 秒上限，避免 DNS 慢导致测活整体变慢。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		// 解析失败 = 连接必然失败，放行让节点自己判死
		return false
	}
```

**为什么是缺陷**

注释断言「解析失败 = 连接必然失败，放行让节点自己判死」。但本检查走 net.DefaultResolver，真正拨号的是 mihomo：check/mihomo.go 会把 resolver.ProxyServerHostResolver 换成配置的 proxy-server-nameserver。触发：订阅源给出 server=internal.corp.example.com，本机默认 DNS 解析失败或 2s 超时，而配置的 proxy-server-nameserver 能解析该内网域名。后果：这里放行，mihomo 用自己的解析器拿到内网地址并成功握手，「检测结果里的存活/超时即内网扫描输出」这条被文档明确禁止的攻击面重新成立，注释那句「必然失败」是错的。

**触发条件**

节点 server 为域名 + 默认 DNS 解析失败 + 配置了 proxy-server-nameserver 且其能解析到内网地址

**最小修复**

```go
if err != nil {
	// 解析失败不代表安全：mihomo 用自己的 ProxyServerHostResolver 可能解析成功
	return true
}
```

## check-core-08 [P2] HTTP CONNECT 握手用固定 10s 硬 deadline 且完全忽略 ctx，取消后仍卡满 10s
- 位置：`check/proxy_dialer.go:87`
- 置信度：high

```go
	connectReq += "User-Agent: SubMatrix/1.0\r\n\r\n"

	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte(connectReq)); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write CONNECT request to proxy %s failed: %w", proxyAddr, err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	_ = conn.SetDeadline(time.Time{})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read CONNECT response from proxy %s failed: %w", proxyAddr, err)
	}
```

**为什么是缺陷**

写 CONNECT 与读响应之间用 conn.SetDeadline(now+10s)，而不是 ctx 的 deadline，也没在写完后检查 ctx.Err()。触发：组配了 group_proxy 而该代理不通（端口错、被墙、认证失败不回包），或用户点强制关闭 / success-limit 触发 cancel()。后果：每节点建连固定最多阻塞 10s，与组级 timeout（可配 5s）不一致，大节点量下检测时长按 10s×并发放大；ctx 已取消后仍要等满 10s 才返回，关停被无谓拖延且不可被任何信号打断。

**触发条件**

group_proxy 指向不可用/不回包的代理，或检测过程中被取消

**最小修复**

```go
if dl, ok := ctx.Deadline(); ok {
	_ = conn.SetDeadline(dl)
} else {
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
}
if err := ctx.Err(); err != nil {
	_ = conn.Close()
	return nil, err
}
```

## check-core-09 [P2] Processed 被两套语义同时写（Add(1) 与 Store(进度换算值)），对外 processed 字段不可信且会回退
- 位置：`check/progress.go:108`
- 置信度：high

```go
func (pt *ProgressTracker) CountAlive(success bool) {
	pt.aliveDone.Add(1)
	Processed.Add(1)
	AliveCount.Add(1)
	if success {
		pt.aliveSuccess.Add(1)
	}
	pt.refresh()
}
```

**为什么是缺陷**

CountAlive 每完成一个节点就 Processed.Add(1)（本段），但 refreshDynamic 结尾又用进度换算出的 mapped 覆盖它（progress.go:296 Processed.Store(min(mapped, realTotal))）。触发：任意一轮检测。后果：/api/status（app/server.go:991）与 gui.go:57 的 processed 既不是已测活数也不是进度，会在节点完成与 tick 之间来回跳甚至变小；它以进度为源，等于把 Progress 复制一份，任何拿它做「已处理 N 个」展示或告警的地方都读到错数字。

**触发条件**

任意一轮检测（每次 CountAlive 后的 refresh 都会覆盖）

**最小修复**

```go
// progress.go:296 只写 Progress，删除 Processed.Store(...) 那一行
Progress.Store(min(mapped, uint32(realTotal)))
// Processed 保持单语义：由 CountAlive 的 Add(1) 独占
```

## check-core-10 [P2] 分阶段模式下进度基数归零，滑动窗口速率为负被吞，ETA 在阶段切换瞬间跳到荒谬值
- 位置：`check/eta.go:94`
- 置信度：medium

```go
	pct := float64(done) / float64(total) * 100

	// 滑动窗口实时速率
	var rtRate float64
	rateHistMu.Lock()
	if len(rateHist) >= 2 {
		oldest := rateHist[0]
		winSec := time.Since(oldest.t).Seconds()
		winN := int64(Progress.Load()) - int64(oldest.n)
		if winSec > 0 && winN >= 0 {
			rtRate = float64(winN) / winSec
		}
	}
	rateHistMu.Unlock()

	// 全局平均兜底（刷新页面后立即可用）
	if rtRate <= 0 && elapsed > 0 && done > 0 {
		rtRate = float64(done) / elapsed
	}
```

**为什么是缺陷**

stage 模式下 refreshStage 在切换阶段时把 Progress 换成新阶段的小数字（progress.go:330 done=speedDone，从 0 开始）。本段用 rateHist 最早样本的 n 与当前 Progress 求差，winN 变负后被 winN >= 0 拦掉，rtRate=0；随即回落到全局平均 done/elapsed，而 done 刚被重置到接近 0、elapsed 已累积几分钟。触发：任何一次 stage 模式检测的测活→测速、测速→媒体切换。后果：ETA 从 1m30s 瞬间跳成几小时或直接显示 --:--，这条信息在切换点不可用，要等旧样本被 60s 窗口挤出才恢复。

**触发条件**

progress-mode=stage 且检测进入下一阶段

**最小修复**

```go
// 阶段切换时清空速率样本，避免 Progress 归零造成负增量
func ResetRateHistory() {
	rateHistMu.Lock()
	rateHist = rateHist[:0]
	rateHistMu.Unlock()
}
```

## check-core-11 [P2] 地区过滤丢弃节点时既不计数也不写 _state，节点在产物与明细里同时消失且原因不可见
- 位置：`check/check.go:915`
- 置信度：high

```go
				// 地区过滤
				if !job.checkJobLocation(db, ctx) {
					pc.scoreAndRecycle(job.Result.Proxy, "untested", 0, nil) // 未通过地区过滤，算作无伤丢弃，保留原分数
					job.Close()
					continue
				}
```

**为什么是缺陷**

checkJobLocation 返回 false（GetProxyCountry 出错或国家不在 node-loc 白名单）时只做 scoreAndRecycle + Close，既没有 pc.pt.CountAlive(false) 也没有 _state/_state_reason。触发：配置 node-loc 白名单且节点国家不符，或位置查询在 MediaCheckTimeout 内失败。后果：(1) 这些节点不出现在 nodes-view.json 的任何状态里，用户无法解释「拉取 1000、可用 300、另外 700 去哪了」；(2) aliveDone 与 totalJobs 分母不匹配，分阶段进度与 AliveCount 都少算。

**触发条件**

配置 node-loc 白名单，或位置查询在该节点上失败/超时

**最小修复**

```go
if !job.checkJobLocation(db, ctx) {
	if job.aliveMarked.CompareAndSwap(false, true) {
		pc.pt.CountAlive(false)
	}
	if job.Result.Proxy != nil {
		job.Result.Proxy["_state"] = "filtered"
		job.Result.Proxy["_state_reason"] = "地区不在 node-loc 白名单或位置查询失败"
		pc.resultChan <- job.Result
	}
	pc.scoreAndRecycle(job.Result.Proxy, "untested", 0, nil)
	job.Close()
	continue
}
```

## check-core-12 [P3] Bucket 是非原子包级指针，run() 结尾置 nil 与 transport goroutine 判空存在 TOCTOU，命中即 nil 解引用
- 位置：`check/check.go:1901`
- 置信度：medium

```go
	if n > 0 {
		c.readCounter.Add(uint64(n))
		// 在连接层消耗 token
		if Bucket != nil && c.networkLimit {
			Bucket.Wait(int64(n))
		}
	}
```

**为什么是缺陷**

run() 在 check.go:404 赋值、697 置 nil；这段代码跑在 HTTP transport 的独立 goroutine 里，判空后调用 Wait 没有任何同步。触发：上一组连接在 job.Close() 之后仍有 Read 返回 n>0，而 run() 刚好把 Bucket 换成新对象或置 nil。后果：间隙内指针可能已是 nil，Wait 直接 nil 解引用 panic；该 panic 发生在 net/http transport goroutine 里，recover 兜不住，进程直接退出，日志上表现为「检测跑一半进程消失」。

**触发条件**

连接层 Read 仍在进行时 run() 结束并把 Bucket 置 nil（或下一组重建 Bucket）

**最小修复**

```go
var bucketCur atomic.Pointer[ratelimit.Bucket]
// 读侧：
if b := bucketCur.Load(); b != nil {
	b.Wait(int64(n))
}
```

## check-core-13 [P3] 代理端口补全用 strings.Contains(host, ":") 判断，IPv6 字面量代理地址永远补不上端口
- 位置：`check/proxy_dialer.go:42`
- 置信度：high

```go
	scheme := strings.ToLower(d.proxyURL.Scheme)
	proxyAddr := d.proxyURL.Host
	if !strings.Contains(proxyAddr, ":") {
		if scheme == "socks5" || scheme == "socks5h" {
			proxyAddr += ":1080"
		} else {
			proxyAddr += ":8080"
		}
	}
```

**为什么是缺陷**

url.Parse 出来的 Host 对 http://[::1] 是 "[::1]"，本身含冒号，于是不追加 8080/1080，直接拨 "[::1]"。触发：代理配成 IPv6 字面量且省略端口（容器内 IPv6 回环/宿主代理场景）。后果：直拨报 missing port in address；更糟的是 CreateClient 的 dialErr 分支会退化成直连（check.go:1712-1716），表现为「配了组代理却全部直链出网」，且没有任何日志提示。

**触发条件**

代理 URL 为 IPv6 字面量且省略端口

**最小修复**

```go
if _, _, err := net.SplitHostPort(proxyAddr); err != nil {
	port := "8080"
	if scheme == "socks5" || scheme == "socks5h" {
		port = "1080"
	}
	proxyAddr = net.JoinHostPort(strings.Trim(proxyAddr, "[]"), port)
}
```

## check-core-14 [P3] 自定义 DNS 分支无条件覆盖 SystemResolver，与本文件注释记录的全线 0 可用事故同型且无回退
- 位置：`check/mihomo.go:118`
- 置信度：medium

```go
	// 实例化并将构造好的 Resolver 注入
	finalResolvers := dns.NewResolver(cfg)

	// 主 DNS / 系统 DNS
	resolver.DefaultResolver = finalResolvers.Resolver
	resolver.SystemResolver = finalResolvers.Resolver

	// 节点专属 DNS：精准识别并赋值给真正处理 Policy 的 ProxyResolver
	// Mihomo 的 .Invalid() 命名比较怪异，实际上返回 true 代表“有配置且可用”
	if finalResolvers.ProxyResolver != nil && finalResolvers.ProxyResolver.Invalid() {
		resolver.ProxyServerHostResolver = finalResolvers.ProxyResolver
	} else {
		// 兜底降级
		resolver.ProxyServerHostResolver = finalResolvers.Resolver
	}
```

**为什么是缺陷**

本文件 19-30 行注释明确写下教训：用 dns.NewResolver(cfg) 覆盖 SystemResolver 会在受限网络下导致所有解析失败，正解是「无自定义 DNS 时什么都不做」。但自定义分支里仍把 SystemResolver 指向 finalResolvers（123 行）；一旦配置的 nameserver 不可达（容器只放通特定 DNS、nameserver 写错），连 mihomo 在 dns 包 init() 里构造的系统解析器也被替换，所有节点域名解析一起失败，表现为「整组节点 0 可用、耗时不到 1 秒」。另外 52-54 行那次 bootstrap 赋值（此时 cfg 里还没有 Main）是纯多余的两步覆盖，注释自己也承认无意义。

**触发条件**

配置了 nameserver 但该 DNS 在运行环境不可达或被限流

**最小修复**

```go
// 只注入 DefaultResolver，保留 mihomo init() 构造的 SystemResolver 作兜底
resolver.DefaultResolver = finalResolvers.Resolver
// 删除 123 行的 SystemResolver 覆盖与 52-54 行的 bootstrap 两步赋值
```

## check-core-15 [P3] StartProgress/StopProgress 生命周期不幂等，重入时旧 ticker goroutine 永久留在旧 channel 上
- 位置：`check/progress.go:414`
- 置信度：medium

```go
func StopProgress() {
	if !config.GlobalConfig.PrintProgress {
		return
	}
	if progressDone != nil {
		close(progressDone)
		<-progressFinished
		progressDone = nil
		progressFinished = nil
	}
}
```

**为什么是缺陷**

StartProgress 每次都重新 make 两个 channel 覆盖包级变量；StopProgress 只看 config.GlobalConfig.PrintProgress 的当前值。触发：PrintProgress 在 StartProgress 之后变 false（配置热重载），或检测入口被重入调用一次 Start。后果：先前那个 goroutine 永远阻塞在已被覆盖、再无人 close 的旧 progressDone 上，其 ticker 每 100ms 继续往 stdout 打一行进度（终端刷屏、goroutine 与 ticker 永久泄漏）；PrintProgress 转 false 时 StopProgress 直接 return，close 与等待 finished 都不做。

**触发条件**

PrintProgress 在 StartProgress 之后变为 false，或 StartProgress 被重入调用

**最小修复**

```go
func StopProgress() {
	if progressDone == nil {
		return
	}
	close(progressDone)
	<-progressFinished
	progressDone, progressFinished = nil, nil
}
```

# R1 并行审查 — check 核心（check/*.go，不含 platform 子包）

- 基线：工作区当前状态（`git status` 大量未提交改动；`git log` HEAD=`22ec1b5`），以工作区源码为准。
- 范围：`check/check.go`(2509)、`analysis_stats.go`(1384)、`progress.go`(537)、`eta.go`、`decay.go`、`dialguard.go`、`history_load.go`、`mihomo.go`、`proxy_dialer.go`。
- 依据：CLAUDE.md 第 10/14/15/16/18/19/22/39/40 节（命名块、角标互斥、`sum==alive_count` 双不变式、`_state` 三态、串行按组检测）。

---

### CHECK-01 [P1] 上游可伪造内部状态字段 `_state`/`skipped`/`history_score`，直通检测且成功路径不清除

- 位置：`check/check.go:823-828`、`check/check.go:990-997`、`check/check.go:1110-1113`；对比 `check/history_load.go:53-58`
- 证据：`distributeJobs` 见 `mapping["skipped"]==true` 即 `CountAlive(true)` 后直通 `resultChan`，不测活不测速；成功路径（媒体阶段 1240-1249）从不写/清除 `_state`，仅 slow 分支写 `_state=slow`、地区过滤写 `skipped`。拉取层 `proxy/group_fetch.go:273-277` 只在命中协议过滤时**写入**这些字段，从不删除入站节点已有的同名字段；`proxy/parse/normalize.go` 对 `_state`/`skipped`/`history_score` 零处理。而代码自己在 history 路径上意识到了这一点——`history_load.go:56-58` 显式 `delete(p,"_state"/"_state_reason"/"skipped")` 并注释说明原因，新鲜拉取路径没有等价清洗。
- 可达性与消费方：YAML 格式订阅（字段透传的解析路径）可携带 `skipped:true`、`_state:"slow"`、`history_score:9999`（URI 逐行构造的 map 不含这些字段）。消费方：`save/save.go:771-782` 以 `_state` 优先判状态——被测活成功的节点若残留伪造 `_state=slow`，会被当 slow 排除出 `all.yaml` 且原因文案是伪造值；`skipped:true` 的未测节点进入 `all-raw.yaml`/`nodes-view.json`。`isAliveResult`（`analysis_stats.go:168-180`）同口径受影响。
- 触发条件：订阅源返回带上述键的节点。
- 建议修法：拉取清洗处（与 `sub_url` 赋值同位置）无条件删除 `_state`/`_state_reason`/`skipped`/`history_score`，只允许本程序自己写入；或在 `distributeJobs` 入口统一剥离。与 history 路径对齐即可。
- 置信度：0.8

### CHECK-02 [P2] `GroupProxyDialer.ListenPacket` 直连监听，组级前置代理对 UDP 协议完全旁路

- 位置：`check/proxy_dialer.go:111-114`
- 证据：`ListenPacket` 实现为裸 `net.ListenConfig.ListenPacket`，不经 `proxyURL`。Hysteria2/TUIC 等 UDP-based 协议经 mihomo 的 `ListenPacket` 路径拨号时绕过组级前置代理直连目标。
- 可达性与消费方：组配置了 `proxy` 前置代理且节点为 UDP 协议时触发；消费方是 mihomo 适配器（`adapter.WithDialerForAPI(dialer)`，`check.go:2033-2038`）。后果：受限网络下本应经前置代理的节点直连失败被误判死节点；或隐私预期上节点出口与配置不符。
- 建议修法：不支持 UDP-over-proxy 时在 `CreateClient` 明确告警/拒绝该组合；或实现 UDP ASSOCIATE 转发。至少加日志让误判可定位。
- 置信度：0.8

### CHECK-03 [P2] 私网拨号拦截存在 DNS rebinding TOCTOU 窗口

- 位置：`check/dialguard.go:43-56`；`check/check.go:2019-2028`、`check/check.go:2100-2104`
- 证据：`isForbiddenDialTarget` 对域名做一次 `LookupIPAddr` 后放行，但真正的拨号由 mihomo 内部对其维护的解析器重新解析（`pc.mProxy.DialContext`，`check.go:2107`）；`baseTransport.DialContext` 里的二次检查针对的是 HTTP 请求目标主机（固定公网地址），不覆盖节点 server。攻击者控制权威 DNS 并以 TTL=0 轮换记录时，校验时返回公网 IP、拨号时返回内网 IP 即可绕过。对比拉取侧 `guardDialer` 用 `net.Dialer.Control` 在建连瞬间判定、无窗口。
- 可达性与消费方：恶意订阅源给出权威在攻击者手中的域名节点；`allow-private-targets=false`（默认）下仍可达。
- 触发条件：节点 server 为攻击者域名 + rebinding DNS。
- 建议修法：把解析结果钉住后交给 mihomo（自定义 `ProxyServerHostResolver`），或在 Control 回调层面拦截；短期可接受则在代码注释中明确记录该残余窗口（现注释宣称「以挡住 nip.io」但未提 rebinding）。
- 置信度：0.65

### CHECK-04 [P2] 地区查询失败被误标为「地区不在允许列表内」并软禁用

- 位置：`check/check.go:2407-2437`（`checkJobLocation`）、`check/check.go:986-997`（消费方）
- 证据：`checkJobLocation` 在查询出错（`err!=nil || country==""`）和「国家不在 `NodeLoc` 内」两种情况都返回 `false`；消费方无条件写 `_state=skipped`、`_state_reason="地区不在允许列表内"` 并送入 collector。`checkJobLocationSafe` 的 panic 隔离同样落这条路径（`check.go:1298-1308`）。
- 可达性与消费方：位置查询（`GetProxyCountry`）网络抖动/超时即触发。消费方 `save` 按 `_state!=alive` 排除出 `all.yaml`，`nodes-view` 展示误导性原因——实测存活的节点被当作「地区过滤」淘汰，用户按原因排查会走错方向。此状态可由下一轮恢复，故 P2。
- 建议修法：`checkJobLocation` 返回三态（通过/不在名单/查询失败）；查询失败时按存活放行（与 ISP 标签失败降级同口径）或至少写明真实原因。
- 置信度：0.9

### CHECK-05 [P2] 块模式可产出空节点名，无任何防线

- 位置：`check/check.go:1611-1683`（`buildNameFromBlocks`）、`check/check.go:1873-1888`（块模式直接 return）
- 证据：块拼装对取不到值的块一律跳过；若配置块为 `[country, index]` 且位置查询全失败，名字只剩 index 占位符。旧 switch 路径有 `Rename("","")` 海盗旗兜底，块路径没有。`updateProxyName` 块模式分支直接赋值返回，不做空名检查。
- 可达性与消费方：消费方 `save/save.go:796` 回填占位符后首个节点名为空串，`utils.RenameDuplicateNodes`（`utils/dedup.go:307-330`）对空名无守卫（第一个空名原样保留，后续变 `-1`）。空名 proxy 写入 `all.yaml`，mihomo 客户端按名引用策略组时行为未定义/整份拒绝的风险。统计侧空名节点记 `Unknown` 地区，不违反双不变式，但产物坏。
- 触发条件：块配置缺少恒定块（groupName/rawName/custom）且国家查询失败。
- 建议修法：`buildNameFromBlocks` 返回空时回退到原始名或组名；并在 save 层对空名统一兜底（两层各一道）。
- 置信度：0.75

### CHECK-06 [P2] `SetupMihomoDNS` 覆写 `resolver.SystemResolver`，且中间态写空解析器

- 位置：`check/mihomo.go:49-54`、`check/mihomo.go:119-123`
- 证据：函数先把仅带 Default 的 `bootstrapResolvers` 同时赋给 `DefaultResolver` 和 `SystemResolver`（52-54 行），再构建 final 后二次覆写（122-123 行）。函数上方注释（49-51 行）自述「直接建正确的那个」，但代码仍保留两段式赋值；且 CLAUDE.md 第 10 节已固化结论：绝不能覆盖 `SystemResolver`（无自定义 DNS 时回退 SystemResolver 是正确路径），这里在有自定义 DNS 时把它替换成自建解析器，`nameserver` 全解析失败时 Main 为空、系统兜底被换走。
- 可达性与消费方：任意配置了任一自定义 DNS 字段的组每轮触发（`check.go:558`）；消费方是 mihomo 全局解析入口，中间态窗口内并发的落盘后 dial（上一组收尾/回调）会用到空 Main 解析器。
- 建议修法：删掉 bootstrap 中间赋值，只写 final 一次；且只赋 `DefaultResolver`/`ProxyServerHostResolver`，不动 `SystemResolver`。
- 置信度：0.8

### CHECK-07 [P2] 每组无条件固定等待 10 秒收敛，与流水线收尾重复

- 位置：`check/check.go:38`（`reportSettleDelay`）、`check/check.go:720-730`
- 证据：`run()` 在 `runMediaStageAndCollect` 返回后（各阶段 wg 已全部 Join、collector 已退出）仍 `time.Sleep(10s)`，注释理由是「让最后一批原子计数与流量统计落定」。但三阶段 worker 的计数均在 wg.Wait 之前完成，`ProxyClient.Close` 的流量累加也发生在 worker 收尾内（`check.go:2187-2197`），收敛已由 Join 保证。另外 `SetCheckEndTime` 在 sleep 之前，报告耗时不含这 10 秒，但轮次总时长含——每组 +10s，N 组串行即 +10N 秒死时间（叠加其后的 `NetGuard.WaitSettled` 条件等待）。
- 可达性与消费方：所有组、每轮必现；WebUI「检测中」状态被拉长，定时检测周期被占用。
- 建议修法：删除固定 sleep，只保留 `WaitSettled` 的条件等待；若确有个别计数来源晚于 Join，把该来源点名并在那里同步。
- 置信度：0.85

### CHECK-08 [P3] `SuccessLimit` 超额节点进 `all-raw`/`nodes-view` 但不进 `all.yaml`，计数口径分叉

- 位置：`check/check.go:1120-1148`、`check/check.go:1236-1256`、`check/check.go:705`；`save/save.go:816-819`
- 证据：达到上限后 `cancel()`，但已在媒体阶段内的节点（speed 开启时媒体池不查取消）仍完整跑完改名、`scoreAndRecycle("success")` 并发送 `resultChan`，`len(pc.results)` 可超过上限（日志「可用节点数量」以此为准）。save 层只截断 `proxiesList`，`rawList`/`nodes-view` 含全部超额节点，节点明细的 alive 数可大于 `all.yaml` 实际数。
- 可达性与消费方：设置 `check-success-limit` 的组；超额量 ≤ 在途并发数。
- 建议修法：明确语义二选一——要么上限在媒体收尾处统一截断三份产物，要么在 nodes-view 标注超额。至少日志数改为截断后口径。
- 置信度：0.8

### CHECK-09 [P3] 协议过滤直通与免检直通的计数口径不一致

- 位置：`check/check.go:823-828` vs `check/check.go:832-843`
- 证据：免检路径（`!CheckAlive`）在送 `resultChan` 后调 `incrementAvailable()` 并检查 `SuccessLimit`；skipped 路径只 `CountAlive(true)`，不计 available 也不检查上限。而 `pt.aliveSuccess` 两条路都计入成功，导致 stage 模式下媒体阶段分母（`progress.go:364-368`）含 skipped 节点、其永远不经媒体池，进度靠 `Finalize` 硬拉 100%。
- 可达性与消费方：配置了 `filter-protocols` 的组；消费方是进度条与 `Available` 状态接口。
- 建议修法：skipped 路径不要 `CountAlive(true)`（或单独计数），使其不进入 aliveSuccess 分母。
- 置信度：0.85

### CHECK-10 [P3] 报告生成路径无锁读 `SubStats`，与注释声明的「无并发写者」前提不符

- 位置：`check/analysis_stats.go:381-397`（注释自认不加锁）、`check/analysis_stats.go:767-770`、`check/analysis_stats.go:864`、`check/analysis_stats.go:1190`
- 证据：写侧全程持 `SubStatsMutex`（`check.go:185-189` 的 `Job.Close`、`group_fetch.go:297-311`）；`WriteGlobalAnalysisReport` 正确加锁取键（580-584），但 `GenerateAnalysisReport` 与 `saveDetailedAnalysis` 全裸读。前提「调用时无并发写者」依赖 app 层串行轮次这条未类型化的不变量；下一轮检测一旦与报告生成重叠（或回调脚本触发拉取），即数据竞争。`slices.SortFunc` 比较器内还逐次加锁（588-590），同一函数内锁口径自相矛盾。
- 建议修法：读侧统一快照拷贝后脱锁处理，与写侧同口径。
- 置信度：0.7

### CHECK-11 [P3] `StartProgress`/`StopProgress` 包级变量无线同步且可二次 close panic

- 位置：`check/progress.go:415-455`
- 证据：`progressDone`/`progressFinished` 为裸包级变量；显示 goroutine 在 select 中读 `progressDone`（432 行），`StopProgress` 并发写 nil（452-453 行），无 happens-before；`StopProgress` 被重复调用时若两次都读到非 nil 先后 close 同一 channel 即 panic。当前唯一消费方 `app/app.go:644-645` 串行调用，实际触发需重入。
- 建议修法：`sync.Once` 或把生命周期收进 `ProgressTracker` 实例。
- 置信度：0.75

### CHECK-12 [P3] `speedON`/`mediaON`/`progressWeight` 包级全局与组配置三处耦合

- 位置：`check/check.go:62-67`、`check/check.go:347-348`；`check/progress.go:80`、`check/progress.go:160-200`、`check/progress.go:295-303`；`check/analysis_stats.go:366`、`check/analysis_stats.go:654`
- 证据：三阶段 worker 闭包、`ProgressTracker` 阶段推进、单组报告（`speedON` 决定是否累加速度，366 行）都读包级布尔，而非 `pc.grp`。正确性完全依赖「按组串行 + 每轮先赋值后启动」的隐性不变量（`recordGlobalGroupThreshold` 的 `globalAnySpeedEnabled` 补丁正是此耦合的产物，见 `analysis_stats.go:512-517` 对全局报告的同类修复）。任何直接构造 `ProxyChecker` 的调用方（测试/未来并行组检测）都会拿到上一轮状态。
- 建议修法：三值收进 `ProxyChecker`/`ProgressTracker` 结构体，worker 读实例字段。
- 置信度：0.85

### CHECK-13 [P3] ETA 上限回退取全局 `success-limit`，且总任务数 int32 截断

- 位置：`check/eta.go:47-51`、`check/eta.go:60-68`
- 证据：`SetETATotalJobs` 以 `int32(total)` 截断（`NewProgressTracker` 有 `MaxInt32` 钳制，此处没有）；`etaLimit()` 在组级上限为 0（不限）时回退全局 `SuccessLimit`，于是无上限组在全局上限已满足后 ETA 直接归零，与本组实际无限运行矛盾。
- 可达性与消费方：`/api/status` 的 ETA 展示（仅展示层）。
- 建议修法：组级 0 即不限，不回退全局；截断与 tracker 同钳制口径。
- 置信度：0.8

---

已核实无问题（避免重复上报）：双不变式 `sum(geography)==alive_count`、`sum(protocol)==alive_count` 由 `applyNodeToStats` 逐节点恰好各计一次构造性保证（`analysis_stats.go:247-296`），复合角标互斥（`classifyByTag:224-240`），`reCFConsistent` 已排除 U+2070（28 行）；阶段间通道关闭链完整（distribute→alive→speed→media 依次 closeBare 发送均有 collector 持续排空，无发送后关闭 panic 路径）；`abandonJob`（`check.go:2249-2271`）对交棒取消的计数配平与 Close 收尾齐全；各 worker 池 panic 恢复齐全。

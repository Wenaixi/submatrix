# R2 对抗复核 — check-core（13条）

基线：工作区源码逐行核对（证伪优先）。统计：confirmed 9 / downgrade 4 / refuted 0 / upgrade 0。

## CHECK-01 [P1] 上游伪造 `_state`/`skipped`/`history_score` — verdict: confirmed（P1保留，history_score子主张夸大）

完整数据流：
- 拉取入口不清：远程 `proxy/group_fetch.go:273-277` 与本地 `:344-348` 仅在 `MatchesProtocol` 命中时**写入** `skipped/_state/_state_reason`，无条件删除入站同名字段的代码不存在；随后 `parse.NormalizeNode`（`proxy/parse/normalize.go:18-131` 全文）对三字段零处理（grep 0命中）。
- 解析透传：YAML分块 `proxy/parse/yamlchunk.go:389-394` 把 `map[string]any` 原样 yield，未知键不剥；URI行式构造不含这些键，故可达面仅YAML/JSON类订阅，与原文一致。
- 检测入口真不清：`check/check.go:823-828` 见 `mapping["skipped"]==true` 即 CountAlive(true)+scoreAndRecycle("success")+直通 resultChan，不测活；成功路径 `check.go:1240-1249`（media阶段）只调 updateProxyName/scoreAndRecycle/发送，从不删除/覆写 `_state`，仅slow分支 `:1110-1111` 与地区过滤 `:992-993` 写入。
- save判定受污染属实：`save/save.go:771-787` `_state`优先——伪造 `_state=slow` 使测活成功节点被排除 `all.yaml`；更甚：伪造 `_state=alive`+`skipped:true` 的未测节点可借 `_state` 优先直接进 `all.yaml`。`save/save.go:926-934 countAlive` 与 `check/analysis_stats.go:172-179 isAliveResult` 同口径受影响。
- 历史池回灌分叉：**history_score 回灌属实但被夸大**——`check.go:2463-2470` 只认 `int/float64`，goccy的YAML整数为 uint64 时落default（score=10），且 `:2495-2497` 封顶20，伪造9999无法直通；仅JSON/float形态或本机写入的int可达上限附近。`_state/skipped` 不回灌：`save/save.go:889,965` 落盘剥离 + `check/history_load.go:56-58` 回读删除，对照说明新鲜拉取路径缺等价清洗成立。Score污染可经 `check.go:383-385 mergeHistoryPoolWithGroup` 跨轮续存（封顶20）。

## CHECK-02 [P2] ListenPacket直连旁路组代理 — verdict: confirmed
`check/proxy_dialer.go:111-114` 裸 `net.ListenConfig.ListenPacket`，不经 proxyURL；SOCKS5分支 `:64-71` 只走TCP Dial，HTTP分支 `:75` 只连TCP CONNECT。UDP协议走 mihomo ListenPacket 时绕过组代理。机制属实。

## CHECK-03 [P2] 私网拦截DNS rebinding TOCTOU — verdict: confirmed（可达面窄于原文）
`check/dialguard.go:46` 一次 LookupIPAddr 放行；真正的节点拨号在 `check/check.go:2107 pc.mProxy.DialContext` 由mihomo自解析，`:2100-2104` 二次检查对象是HTTP目标host（固定公网），`:2019-2028` 预检与拨号两次解析不一致。窗口存在，但需攻击者权威DNS以TTL轮换两次应答，原文置信度0.65合理，不升级。

## CHECK-04 [P2] 地区查询失败误标不在名单 — verdict: confirmed
`check/check.go:2424-2430` 查询出错/空 与 不在NodeLoc 两路同返false；消费方 `:988-994` 无条件写 `_state=skipped`/`地区不在允许列表内`。误标+软禁用属实（计数 CountAlive(false) 已在 `:987-989`，不丢节点行）。

## CHECK-05 [P2] 块模式空节点名 — verdict: downgrade → P3
`check/check.go:1611-1683` 空块跳过、`:1873-1888` 块模式直接 return 无空名兜底；`[country]` 全失败可得真空名，`[country,index]` 经 `save/save.go:268-271,289` 首节点strip后为空名。`utils/dedup.go:307-330` 无空名守卫。但触发需用户自配块表缺少恒定块（groupName/rawName/custom）且国家全失败，属误配置组合，降P3。

## CHECK-06 [P2] SetupMihomoDNS覆写SystemResolver+中间态 — verdict: confirmed
`check/mihomo.go:52-54` 先赋仅Default的bootstrap给 Default+SystemResolver，底注 `:49-51` 自称直接建正确的却保留两段式；`:122-123` 再覆写最终值且同样覆盖 SystemResolver。无自定义DNS时 `:33-35` return正确，不受影响；有自定义时Main解析失败/为空仍换走SystemResolver兜底，与CLAUDE第10节固化结论冲突。中间态窗口为同函数解析期间，并发dial可能读到空Main。

## CHECK-07 [P2] 每组固定sleep 10s — verdict: confirmed
`check/check.go:38 reportSettleDelay=10s`，`:720-726` SetCheckEndTime后无条件 Sleep；此时 alive/speed/media wg 已全Join（`:1026,1163,1262`），collector已退出，计数/流量均在worker收尾内完成，sleep冗余。N组串行死等属实。

## CHECK-08 [P3] SuccessLimit超额口径分叉 — verdict: confirmed
`check/check.go:1120-1148,1218-1233` 达限只 cancel()，媒体阶段内节点仍跑完 `1240-1249` 写名打分送resultChan；`save/save.go:816-819` 只截 proxiesList，rawList/nodes-view全量，日志 `check.go:705 len(pc.results)` 为未截数。

## CHECK-09 [P3] skipped直通计数不一致 — verdict: confirmed
`check/check.go:823-828` 只 CountAlive(true)，免检路 `:832-843` 另增 incrementAvailable+限额检查；两路均计 aliveSuccess（`check/progress.go:130-137`），stage分母被skipped抬高，靠 Finalize 硬拉100%。仅进度/Available展示层。

## CHECK-10 [P3] 报告无锁读SubStats — verdict: downgrade（潜伏，非现行可达）
裸读点存在：`check/analysis_stats.go:388-397,767-770,864,1190`，注释 `:383-387` 自认靠串行不变量。但现调用链（run内wg全Join后生成、WriteGlobal组间串行）无并发写者证据，属「前提未类型化」的潜伏竞态，原文「与前提不符」夸大可达性，降为潜伏项。

## CHECK-11 [P3] StartProgress包级变量无线同步 — verdict: confirmed（潜伏）
`check/progress.go:415-416,423-424,432,449-454`：goroutine读 progressDone、StopProgress并发close+置nil无同步/Once，二次Stop可double-close panic。现唯一消费方串行调用，实际触发需重入。

## CHECK-12 [P3] speedON/mediaON包级耦合 — verdict: downgrade（潜伏债务）
`check/check.go:62-67,347-348`、 `check/progress.go:80,160-200`、 `check/analysis_stats.go:366` 确读包级布尔而非 pc.grp，正确性靠组串行不变量。生产串行下无现行错果，属可测性/未来并行风险。

## CHECK-13 [P3] ETA全局回退+int32截断 — verdict: downgrade（int32子主张证伪，etaLimit属实）
`check/eta.go:48-51 SetETATotalJobs(int32(total))` 无MaxInt32钳制属实，但触发需>21亿节点，不可构造，实际证伪。`etaLimit :60-68` 组限为0时回退全局 SuccessLimit、`:101-107` 达限即ETA=0，与无上限组矛盾属实，仅展示层，整体降P3保留。

---
统计：confirmed 9（01,02,03,04,06,07,08,09,11）/ downgrade 4（05,10,12,13）/ refuted 0 / upgrade 0。
P1清单：仅 CHECK-01（`_state`/`skipped`伪造直通+落盘污染部分，confirmed）。
最被夸大：CHECK-01 的 `history_score:9999` 子主张——uint64落default且封顶20（`check.go:2463-2470,2495-2497`），实际危害远小于原文暗示的任意分数直通。

# R1 app-core 并行审查报告（app 核心生命周期）

审查范围：`app/app.go`、`app/config*.go`（含 `config_redact_list.go`）、`app/cron.go`、`app/gui.go`、`app/updater.go`、`app/monitor/**`、`app/atomicfile.go`。
方法：先读 CLAUDE.md 中行尾（§37.4/§38：源码 LF、仅 config.yaml 为 CRLF）、配置写锁（§37.2 AC-01：`withConfigWrite` 串行读-改-写）、cron（§6：`SecondOptional` 共用解析器、`nextRunTime` 重算、间隔下限 60）、生命周期（§36/§37 已修项）规范，再逐行审工作树源码 + grep 调用图核可达性。本轮只审不修。

## 基线

- `git log --oneline -15` HEAD = `22ec1b5 fix(ci): 统一 checkout 到 v7 与 docker 工作流对齐`，前两提交 `455728e`（九路审查修复落地）、`be7b839`（按组独立检测）。
- 工作树严重脏：`git status` 显示 152 文件已修改/新增（含审查范围 8 文件 diff 合计 +502/-127），均为_round1 之前各代理轮次的未提交工作。本报告所有行号以工作树当前内容为准。
- 行尾核验：审查范围内 9 个 .go 文件 CRLF 计数均为 0，符合「源码 LF」规范，无行尾污染。
- 审查文件行数：app.go 1008、config.go 604、config_migrate.go 1450、config_redact_list.go 150、cron.go 224、gui.go 262、updater.go 579、monitor/memory.go 326、atomicfile.go 127。

严重度口径：P0 进程崩溃/数据丢失可达；P1 严重功能失效或并发致命错误；P2 明确缺陷、触发条件受限；P3 小缺陷/展示/潜伏。类别分「真缺陷 / 潜伏死代码 / 风格」。

---

## APPCORE-01 [P1] 全局配置无锁整结构替换 + 浅拷贝默认值，并发读写可致命崩溃

- 位置：`app/config.go:46,60`；消费面遍布 `app/app.go:210,216,362,421,621,648,758,900`、`app/cron.go:57,135,140`、`app/updater.go:73,88,316` 等（本包内 `GlobalConfig` 引用 50+ 处）。
- 类别：真缺陷（已知架构债，CLAUDE §36.9 已记录「单独一轮」未修）。
- 证据：
```go
newConfig := *config.OriginDefaultConfig        // config.go:46 浅拷贝：切片/映射与默认值共享底层
if err := yaml.Unmarshal(yamlFile, &newConfig); err != nil { ... }
*config.GlobalConfig = newConfig                // config.go:60 逐字段整结构覆盖，无锁
```
同文件自述（config.go:367-369）「`loadConfig` 是逐字段整结构覆盖，正在跑的那轮检测会读到一半新一半旧，且没有锁保护」；现有防护仅靠 `checking` 标志延后重载（检测期间不换），但 HTTP handler、updater、cron 回调在非检测期仍可与 `loadConfig` 并发读写同一结构体。
- 可达路径与消费方：热重载（轮询 3s / inotify / `ApplyConfigAfterSave`）→ `onConfigChange` → `loadConfig` 写；同时检测线程经 `config.ResolveAllGroups(*config.GlobalConfig)`（app.go:648，整体解引用拷贝）与各 handler 读 `config.GlobalConfig.*`。`Config` 含 `Platforms []string` 等切片字段（config/config.go:277），浅拷贝使新旧两份共享底层数组。
- 触发条件：重载瞬间恰有请求/检测读到正在被覆盖的结构体；涉及 map 字段（参见 CLAUDE §36.9 提及的 `ProxyServerNameserverPolicy`）时可触发运行时 `fatal error: concurrent map read and map write`，进程直接退出且不可 recover。
- 建议修法：`atomic.Pointer[config.Config]` 快照替换（读方 Load、写方 Store 新指针），或给 `GlobalConfig` 加 RWMutex 并全量改读取点；默认值拷贝改深拷贝（切片/maps 复制）。本轮按既有决议只记账，先补 race detector 回归。
- 置信度：机制高（代码自述 + 无锁事实）；致命崩的概率中（需 map 字段恰在重载窗口被读写）。

## APPCORE-02 [P1] 内存超限自重启端口交接死锁：旧进程不退、新进程绑不上端口，且不断孵出重复进程

- 位置：`app/monitor/memory.go:112-148`、`:296-312`；消费方 `app/server.go:242-245`（先 `net.Listen` 成功才 `MarkReady`）。
- 类别：真缺陷。
- 证据：
```go
cmd := selfCommandFn(); ... cmd.Start()          // memory.go:120 新进程启动
if !waitNewProcessReady(pid) { return false }    // memory.go:138 等就绪文件 30s
os.Exit(1)                                       // memory.go:147 只有等到就绪才退
```
新进程就绪信号在 `server.go:242-245`：`net.Listen` 成功后才 `monitor.MarkReady()`。但新旧进程监听同一 `listenAddr`，全仓 grep 无 `SO_REUSEPORT`，旧进程未退时新进程 `Listen` 必失败（日志「HTTP服务器启动失败」后 goroutine 返回），永远写不出就绪文件 → 旧进程 30s 超时返回 false → 轮询下一轮（memory.go:34-43）再孵一个子进程。新进程 HTTP 起不来但进程本体继续跑 `Run()`，同样会触发检测，形成多进程并发检测/写产物。
- 触发条件：设置 `SUB_CHECK_MEM_LIMIT` 且进程内存超限（其设计用途正是此环境变量），并配置了 `listen-port`（默认即配）。未配端口时同理：不启 HTTP 就永不写就绪文件。
- 建议修法：旧进程先释放端口（停 HTTP server 并确认释放）再拉子进程，或子进程先写「已启动」文件、由旧进程先退再由子进程 bind（交接窗口期靠 supervisor/重试 bind）；同时超时后对未就绪子进程做回收（Kill+Wait），禁止无限孵化。
- 置信度：高（可达路径完整：Start→Listen 同端口冲突→无就绪文件→超时→再孵化）。

## APPCORE-03 [P1] 就绪文件固定路径永不删除，陈旧文件让下一次重启误判就绪、旧进程提前自杀

- 位置：`app/monitor/memory.go:156-181`、`:235-248`、`:308-310`。
- 类别：真缺陷（与 02 同功能，独立机理）。
- 证据：`getSelfCommand` 注入固定路径（`readyPathFunc(0)` → `submatrix-ready.txt`，memory.go:309）；`waitNewProcessReady` 只判 `os.Stat(path)` 存在（:242）；全仓 grep 无任何 `os.Remove(...ready...)` 删除就绪文件的代码。
- 可达路径与消费方：某次重启成功（或人为运行过带该 env 的进程）后文件留在可执行目录；下一次内存超限时，新子进程尚在初始化（未 bind）阶段，旧进程轮询第一圈即见陈旧文件 → 返回 true → `os.Exit(1)`；子进程随后 bind 失败或初始化失败 → 服务无人运行（裸机部署永久停机，与 2026-12-12 修复 02 时「Start 成功才退」的初衷相悖）。
- 触发条件：同目录第二次触发内存重启（或就绪文件被预置）。
- 建议修法：等待前删除旧就绪文件；就绪内容校验 pid=子进程 pid 且时间在 Start 之后（`WriteReadyFile` 已写 pid+RFC3339Nano，memory.go:196，读侧完全没验）。
- 置信度：高（无删除 + 只判存在，两条事实俱在）。

## APPCORE-04 [P2] `Run()` 的两个 goroutine 永不退出，关闭后仍可触发检测

- 位置：`app/app.go:291-314`（shareFlushTicker goroutine、checkChan 消费 goroutine）、`:486-493`（`TriggerCheck`）。
- 类别：真缺陷（资源泄漏 + 状态机缺口）。
- 证据：
```go
shareFlushTicker := time.NewTicker(30 * time.Second)
go func() { for range shareFlushTicker.C { GetShareStore().Flush() } }()  // 292-299
defer shareFlushTicker.Stop()
...
go func() { for range app.checkChan { go app.triggerCheck() } }()          // 307-311
<-app.stopCh                                                                // 314
```
`Ticker.Stop()` 不关 channel，`for range ticker.C` 永不结束（仅靠进程退出收尸）；`checkChan` 全程无人 `close`（审查范围内 grep 无），该 goroutine 同样常驻。更关键：`TriggerCheck()` 用非阻塞发送，关闭流程没有封口——进程退出窗口内外部调用仍可入队并 `go triggerCheck()` 真正开始一轮检测，与 `Shutdown` 的停机动作竞速。另：若 `Run()` 在未 `Initialize()` 时被调用，`app.stopCh` 为 nil，`<-(nil chan)` 永久阻塞。
- 触发条件：正常启停即可见 goroutine 泄漏；GUI 路径反复 `Initialize`→`Run`→`Shutdown` 时泄漏叠加。
- 建议修法：两个 goroutine 改 `select { case <-app.done/ctx.Done(): return }`；`TriggerCheck` 入口先判 `shuttingDown`；`Run` 入口判 `stopCh==nil` 直接返回错误。
- 置信度：高。

## APPCORE-05 [P2] `Shutdown` 不等待在途检测，且多处把 `cron.Stop()` 的返回 ctx 丢弃（误以为已等完）

- 位置：`app/app.go:278-283`、`424-439`、`882-887`、`app/cron.go:44`；`cron.Stop` 语义经 robfig/cron v3.0.1 源码核实（cron.go:323-336）：`Stop()` 只发停止信号并立即返回 ctx，等待 job 退出要在 `<-ctx.Done()`。
- 类别：真缺陷（错误吞没/误用 API）。
- 证据：
```go
if old := app.takeUpdateCron(); old != nil { old.Stop() }   // app.go:885-887，返回值 ctx 被丢弃
```
`shutdownOnceBody`（app.go:842-923）全程不读 `app.checking`、不等在途 `triggerCheck`；仅 `app.cancel()`（:867）通知组间循环（`checkAborted` 只在组边界查 ctx，app.go:693）。在途 `CheckGroup` 的收尾 `save.SaveGroup`/通知/回调仍可与 HTTP 关闭、进程退出（信号路径 8s 强制 `os.Exit`）并发；`Run` 的 defer 里同样的丢弃使「停干净」只是名义。
- 触发条件：检测进行中触发 Shutdown（信号/WebUI/更新重启均可达）。
- 建议修法：保存 Stop 返回的 ctx 并在 Shutdown 内限时等待（如 5s）；Shutdown 追加「等 checking 落空（带超时）」一步；至少把丢弃处改为显式注释+日志说明不等。
- 置信度：高（库源码已核）。

## APPCORE-06 [P2] 更新类 cron 注册非原子：读旧 ID→删→加→写 ID 之间可插并发调用，产生孤儿任务且失败后 ID 陈旧

- 位置：`app/cron.go:121-183`（`UpdateSelfUpdateCron`）、`:186-224`（`UpdateGeoDBCron`）。
- 类别：真缺陷（竞态）。
- 证据：
```go
app.updateMu.Lock(); prevID := app.idSelfUpdate; app.updateMu.Unlock()  // cron.go:128-130
if prevID != 0 { uc.Remove(prevID) }                                     // 131-133 锁外删
id, err := uc.AddFunc(schedule, ...)                                     // 150 锁外加
if err != nil { slog.Error(...); return }                                // 172-175 失败直接返回，idSelfUpdate 仍指向已删的旧 ID
app.updateMu.Lock(); app.idSelfUpdate = id; app.updateMu.Unlock()        // 177-179
```
两个并发调用（`onConfigChange` 热重载 goroutine 与 `SetupUpdateTasks` 启动路径）可交错：A、B 都读到同一 prevID，A 删并加得 id1 写回，B 再删 prevID（已无此项）并加得 id2 写回——id1 的任务无人再删、永久留存，此后每轮重注册都会多攒一个。AddFunc 失败时旧任务已被删、新任务没建成，`idSelfUpdate` 保留已删 ID（下次 Remove 是无害空转，但「本轮无更新任务」无任何状态外显）。
- 触发条件：热重载与启动/手动重配在窗口内并发（`onConfigChange` 由轮询、防抖、保存三路触发，config.go:371/389/513）。
- 建议修法：整段「读旧 ID→Remove→AddFunc→写新 ID」持 `updateMu` 一次完成（AddFunc 本身快）；失败分支把 ID 清 0 并记日志。
- 置信度：高（窗口明确存在；触发概率取决于并发频率）。

## APPCORE-07 [P2] 重载在「已消费 mtime」后失败不置 pending：瞬时读失败/解析失败的那次变更此后不再重试

- 位置：`app/config.go:336-390`（`reloadByModTimeInner`）、`:437-457`（`applyPendingReload`）。
- 类别：真缺陷（错误吞没→状态丢失）。
- 证据：
```go
app.configModMu.Lock(); app.lastConfigMod = modTime; app.configModMu.Unlock()  // 360-364 先消费
defer app.reloading.Store(false)
if !force && app.checking.Load() && !app.waitForIdle(10s) { pendingReload.Store(true); return false, _ } // 371-375 有 pending 兜底
select { case <-app.ctx.Done(): return false, time.Time{}; default: }                                     // 379-384 已消费、不置 pending（关闭期，可接受）
return app.onConfigChange() == nil, modTime                                                                  // 389 失败则 false，但 pending 未置、mtime 已消费
```
`onConfigChange` 失败含瞬时情形：编辑器半截写入被读到、`loadConfig` 读失败、解析失败。mtime 已前进 → 后续轮询 `!After` 直接跳过（:344），这次变更在用户下一次改文件之前永不生效，且无任何待办标记（`applyPendingReload` 只认 `pendingReload` 布尔）。注释 :319 声称「中途放弃返回 false 让调用方保持 pending」，实现只在两条分支做到了。
- 触发条件：保存瞬间被轮询读到半截文件（原子写已降低但轮询 stat 与编辑器非原子写仍可撞；`tryRecoverFromBackup` 只救解析失败且存在备份时）。
- 建议修法：`onConfigChange` 返回 err 时同样 `pendingReload.Store(true)`（或不消费 mtime，把推进挪到成功后，与 `ApplyConfigAfterSave` 的 advance 逻辑对齐）。
- 置信度：中高（逻辑确凿；「瞬时失败」窗口窄）。

## APPCORE-08 [P2] 更新探测/策略把进程级 env 代理无条件清掉且不恢复，污染整个进程后续流量

- 位置：`app/updater.go:366-370`（无 token 时探测即 `utils.UnsetAllProxyEnvVars()`）、`:291-294`（策略 `clearProxy`）、`:534,561,543,570`（多条策略 clearProxy=true）；实现见 `utils/proxy.go:268-291`（删 HTTP_PROXY 等 8 个变量 + 关空闲连接，不可逆）。
- 类别：真缺陷（副作用越界）。
- 证据：`detectLatestReleaseCtx` 在「无有效 GitHub token」时无条件清 env——连只读探测（启动提示路径，cron.go:77-83 每启动都跑）都会执行。env 是进程全局，清除后本进程所有依赖 `HTTP_PROXY` 的默认transport 流量（订阅拉取兜底、其他外呼）被静默改道为直连，直到进程重启；且 `_` 无恢复点。
- 可达路径与消费方：启动探测（每次启动）/ 定时探测（每周）→ 清 env；此后 `proxy` 包走默认 Client 的请求与明确配了 fetch-proxy 的请求行为分裂，表现为「更新检查跑过之后部分源拉不到」。
- 触发条件：宿主机部署依赖 env 代理且未配独立 `fetch-proxy`（容器内 CLAUDE 已要求清空 PROXY，恰好掩盖）；有 token 时探测不清，但策略 2/3 仍清（clearProxy=true）。
- 建议修法：只在下载策略内按策略临时隔离（构造带独立 Transport 的 client），探测路径禁止改全局 env；或清前快照、策略结束恢复（注意 `proxyEnvMu` 已串行 env 写，需同锁内成段）。
- 置信度：中高（env 清除事实确凿；实际影响取决于部署是否用 env 代理）。

## APPCORE-09 [P2] 更新超时后下载 goroutine 只限时排空 5s 就放行下一策略：两策略可并发写同一 exe；且解锁后重启窗口可并发第二轮更新

- 位置：`app/updater.go:324-353`（`tryUpdateOnce` drain）、`:437-454`（`CheckUpdateAndRestart` 解锁后重启）。
- 类别：真缺陷（资源/文件竞态，代码注释自认 ponytail 妥协）。
- 证据：
```go
drainErrCh := func() { select { case <-errCh: case <-done: case <-time.After(5s): slog.Warn("...放行下一策略") } } // 335-342
...
case <-ctx.Done(): drainErrCh(); return ctx.Err()                                                                  // 345-350
```
5s 后若 `UpdateTo` goroutine 仍卡在网络/写盘（ctx 已取消但库内不应答时），本函数返回错误，调用方立刻进下一策略再次 `UpdateTo(..., exe)` 写同一可执行文件路径——两写者并发覆写，最终 exe 可能混杂（校验在下载段、写盘前，挡不住交错写）。另 `:451-453` 成功先 `unlock()` 再 `restartAfterUpdate`：窗口内另一路 `TryLock` 可成功并开始新一轮下载，与正在重启的本路并发（注释 :440 已自认该窗口存在，理由是「旧进程正退出」——但 Windows 路径要先 `Shutdown`（含 HTTP 5s 关闭 + `Sleep(500ms)`），窗口并不短）。
- 触发条件：单策略超时（默认 2 分钟，慢网可达）/ 更新成功瞬间另一路定时任务触发。
- 建议修法：drain 改为等 `done` 无限时（或带硬上限且超时后整轮放弃、不再进下一策略）；重启改为持锁到真正 Exec/Exit 前一刻，并让 Windows 的 `Shutdown` 不经 `takeUpdateCron` 抢同一把锁（调整锁序：先摘 updateCron 再持 updateMu 重启）。
- 置信度：中高（竞态窗口确凿；写盘交错需 goroutine 不理会 ctx 取消）。

## APPCORE-10 [P2] `Initialize` 中途失败不回收已启动的监听/轮询/信号处理，GUI 重试即叠加重复 goroutine；HTTP 绑定失败被吞、Initialize 仍报成功

- 位置：`app/app.go:229-265`；HTTP 异步绑定见 `app/server.go:236-250`（`go func(){ ln,err:=net.Listen; err!=nil → slog.Error; return }()`）。
- 类别：真缺陷（生命周期）。
- 证据：顺序为 `initConfigWatcher()`（:229，起 poll goroutine + fsnotify + 防抖 goroutine）→ `initHTTPServer()`（:236-238，失败直接 `return err`，不关 watcher、不停 poll、不注销信号）。CLI 模式 main 随即 `os.Exit(1)` 掩盖了泄漏；GUI（Wails）路径下同一 App 重试 `Initialize` 时 `pollConfigFile` 和信号 handler 会再起一份（`SetupSignalHandler` 每次新建 channel 与 goroutine，`app.stopCh` 被覆盖）。
- 附加：HTTP 真正 bind 在 goroutine 里，`Initialize` 返回 nil 时端口可能根本没起（靠前面的 `CheckPortConflict` 预探兜底，但预探 `checkPortFree` 是 bind-then-close，与正式 Listen 之间存在 TOCTOU 窗口，app/gui.go:127-139）。结果：进程在跑、管理面没起，日志只有一行 Error。
- 触发条件：GUI 模式下初始化失败后用户改配置重试；或预探之后端口被他进程抢占。
- 建议修法：`Initialize` 失败路径统一走已有的 `Shutdown()`（幂等）再返回；HTTP bind 改为在 `initHTTPServer` 内同步 `net.Listen` 成功后再起 Serve goroutine，失败上报给 `Initialize`。
- 置信度：中高（泄漏路径确凿；重复 Initialize 是否发生取决于 GUI 外壳用法，仓内无 GUI 入口调用点）。

## APPCORE-11 [P2] `SetPorts` 改磁盘+改内存但不换运行中监听，成功返回值误导调用方【潜伏死代码·仓外消费】

- 位置：`app/gui.go:141-165`（`SetPorts`）、`:181-211`（`savePortsToYAML`，函数头注释 :173 自认「当前仓内零调用（GUI 外壳可能在仓外调用）」）。
- 类别：潜伏死代码 / 真缺陷（若仓外 GUI 调用则生效）。
- 证据：
```go
config.GlobalConfig.ListenPort = httpPort       // gui.go:162 裸写全局，无锁（与 APPCORE-01 同面）
config.GlobalConfig.SubStorePort = subStorePort // :163
return nil                                       // 运行中的 httpServer.Addr 从未变更，无重启监听动作
```
写盘会触发轮询重载（mtime 前进），`onConfigChange` 也只重配定时器、从不重启 HTTP server——用户在 GUI 改端口看到成功，当前进程仍在旧端口，重启后才去新端口，内存/磁盘/实际监听三态分裂。`SubStorePort` 自 §26 Sub-Store 整体移除后无任何消费点，此字段写入纯属无效。
- 建议修法：要么删除该对函数，要么在保存后明确走「重启监听或提示重启生效」并拒绝裸写全局（经 `loadConfig` 统一入口）。
- 置信度：高（仓内零调用已 grep 确认；仓外是否调用未知，故归潜伏）。

## APPCORE-12 [P2] `triggerCheck`/`triggerGroupCheck` 无 recover：检测 panic 直接崩进程（defer 只释放标志）

- 位置：`app/app.go:496-521`、`:572-593`；审查范围 grep `recover()` 零命中。
- 类别：真缺陷（健壮性缺口）。
- 证据：
```go
released := false
defer func() { if !released { app.checking.Store(false) } }()  // 516-520 只复位 checking，不 recover
if err := app.checkProxies(""); err != nil { ... }
```
`triggerCheck` 由 ticker goroutine（:473）、cron job（:424）、checkChan 派生 goroutine（:309）直接调用，均无上层 recover；`checkProxies` 内任一 panic（如 mihomo 组件、空指针类历史缺陷型）将穿透 goroutine 杀死整个进程——defer 复位在 panic 展开时确实执行，但进程已无救。注释（:513）称 released 是「兜 panic 路径」，表述易误读为已防护。
- 触发条件：检测链路任意一处 panic（历史上有同类真实事故记录，CLAUDE §多处）。
- 建议修法：两入口 defer 内 `recover()` + 记日志 + 复位 checking/CurrentStepName 后吞下（或上抛给 ticker 层统一记）。
- 置信度：中（无 recover 事实确凿；实际 panic 概率取决于 check 包健壮性，不在本区）。

## APPCORE-13 [P3] 每次检测收尾的 `waitGoroutinesDrain` 以「启动时基线」为判据，goroutine 存量偏大时固定空等满 30 秒

- 位置：`app/app.go:775-811`（`releaseMemory` / `waitGoroutinesDrain`）。
- 类别：真缺陷（性能/状态机时长）。
- 证据：
```go
baseline := runtime.NumGoroutine()
for time.Now().Before(deadline) {  // deadline = +30s
    if current <= baseline/2 || current < 50 { break }
    time.Sleep(100ms)
}
```
基线在清理后此刻取样；若进程常驻 goroutine >100（HTTP 连接、隧道、cron 等），阈值 `baseline/2` 本身不难达，但只要略高于阈值就会等满 30s 才放弃，且此等待在 `checking=true` 期间（triggerCheck 尾部，:548），直接推迟下一次可触发时间与 pending 重载生效；`runtime.GC()+FreeOSMemory` 在 STW 级别同步执行（:784-786），长尾配额下频繁全量检测时每轮付出固定成本。注释自认「大约 30-50」闲置（:803），与生产形态不符。
- 建议修法：判据改为「不再下降」斜率判据或固定短超时（如 3s）；或后台异步做 GC/FreeOSMemory 不堵 checking。
- 置信度：中高。

## APPCORE-14 [P3] 错误吞没组：落盘/回调结果被丢弃且日志报成功

- 位置：`app/app.go:710-711`（`save.SaveGroup` 为 void 签名，内部失败已记日志，但调用方无条件打「组检测完成」）、`:761`（`utils.ExecuteCallback(totalResults)`，该函数返回 error——`utils/callback.go:39`——其错误只靠被调方自记日志，调用方丢弃返回值违背其签名注释「返回 error 而不是静默失败」）、`app/atomicfile.go:107,113`（`pruneConfigBackups` 的 Glob/Remove 错误静默，备份可无界堆积）、`app/app.go:888-890`（`lastErr = watcher.Close()` 覆盖语义：随后 HTTP 关闭失败才再覆盖，中间错误被冲掉）。
- 类别：真缺陷（小）/ 风格。
- 可达路径：组名非法或写盘失败时监控页/日志显示「完成」，实际产物未更新；回调脚本失败时检测收尾无感知。
- 建议修法：`SaveGroup` 改回 error 或至少内部失败打 Error 级且调用方据计数降级日志；`ExecuteCallback` 接住 error 记 Warn；prune 失败记 Warn。
- 置信度：高（丢弃事实确凿；影响面小，故 P3）。

## APPCORE-15 [P3] 迁移门控缺陷：组级 `rename-node`/`keep-success-proxies` 被顶层 typed view 门控而永不迁移；`dropKeyLine` 前置子串误判触发无谓写盘

- 位置：`app/config_migrate.go:99-120`（`if view.RenameNode != nil` / `KeepSuccessProxies != nil` 才调用按行重写）、`:151-158`（`strings.Contains(content, deadKey+":")` 决定 needWrite）。
- 类别：真缺陷（小）+ 潜伏。
- 证据：`migrateConfigView.RenameNode` 是顶层字段（:35）；重写函数 `rewriteRenameNode` 本可处理组内任意缩进（:853 注释自述），但调用被顶层指针门控——只有「顶层恰好还有 rename-node」时组内那份才顺带被迁；顶层不存在而组内存在的配置永远跳过，组级死键留存（现无消费者则仅是残留，未来若有人再读组级 rename-node 即踩坑）。`KeepSuccessProxies` 同理。`strings.Contains` 命中注释/字符串里的 `append-original-name:` 时 `needWrite=true` 且记一条 migrated，实际内容未变仍原子重写一次（启动期、监听未启，无循环风险，仅噪音）。
- 触发条件：历史配置仅在组内写了旧开关。
- 建议修法：门控改为文本扫描（`hasAnyLegacyNameKey` 已有同款判据可复用）；`dropKeyLine` 返回 changed 再置 needWrite。
- 置信度：中高。

## APPCORE-16 [P3] `useIntervalTimer` 对 `interval<=0` 无守卫：`time.NewTicker(0)` 会 panic【潜伏】

- 位置：`app/app.go:466`。
- 类别：潜伏缺陷（生产路径被 `clampCheckInterval` 覆盖）。
- 证据：`app.ticker = time.NewTicker(time.Duration(app.interval) * time.Minute)`，锁内只判 `done==nil`（:462），不判 interval。`nextRunTime` 有 `<=0` 守卫（:372），此处缺失成对性。若将来有路径在未设 interval 时调 `setTimer`/`useIntervalTimer`（如零值 App 经 `ApplyConfigAfterSave` 的 ctx==nil 分支误入 `onConfigChange`，该分支 :482-491 是故意绕开 setTimer 的，说明作者已知此面脆弱），即 panic。
- 建议修法：锁内 `iv := clampCheckInterval(app.interval)` 再建 ticker。
- 置信度：中（当前可达路径未发现，属纵深缺口）。

## APPCORE-17 [P3] GeoDB 定时回调的 TryLock 立刻 Unlock，门闩形同虚设

- 位置：`app/cron.go:198-212`。
- 类别：真缺陷（小，逻辑无效代码）。
- 证据：
```go
if !app.updateMu.TryLock() { return }
slog.Debug(...)
app.updateMu.Unlock()                       // 207 立刻释放
if err := assets.UpdateGeoLite2DB(); err != nil { ... }  // 208 真正下载在锁外
```
注释（:201）自述「下载在锁外执行，锁只护状态切换段」——但临界段只有打日志一句，起不到防并发的目的：两次回调可先后各 TryLock 成功、并发跑两份下载写同一 DB 文件（`UpdateGeoLite2DB` 内部若自带原子写则仅浪费流量，见存疑区）。与 `CheckUpdateAndRestart` 的无锁下载段（updater.go:516 等在 updateMu 内）口径不一致。
- 建议修法：删除无用 TryLock，或把下载整段纳入（接受阻塞更新门闩，GeoDB 每周一次可接受）。
- 置信度：高（代码即证据）。

## APPCORE-18 [P3] `formatNextRunTime` 时区偏移整除截断，半小时时区显示错误

- 位置：`app/app.go:332-342`。
- 类别：风格/展示。
- 证据：`offset/3600` 整除，UTC+5:30 显示为 `UTC+5`，UTC+5:45 显示 `UTC+5`。仅影响日志「下次检测时间」可读性。
- 建议修法：按 `±hh:mm` 格式化偏移。
- 置信度：高。

---

## 潜伏死代码（无仓内生产调用方，接入即生效或纯浪费）

### APPCORE-D1 [P3] `reloadConfigAfterSave` 零调用的陷阱包装（latent）
- 位置：`app/config.go:542-545`。grep 确认仓内无调用（server.go 三处均已改用 `ApplyConfigAfterSave` 双返回值，server.go:1084/1799/1919）。函数头注释自认「交接后应删除本函数」，但仍留着：下一个写 `server.go` 新接口的人若调它，会把「已保存待生效」渲染成「保存成功」（pending 语义丢失）。建议直接删除。置信度：高。

### APPCORE-D2 [P3] `GetRouter` 仓内零调用【潜伏】
- 位置：`app/app.go:322-324`。grep 无仓内调用点；注释称供 Wails GUI 复用。若仓外 GUI 在用则为活代码，风险在于直接把内部 `*gin.Engine` 指针交出（外部可再注册路由绕过鉴权链）。建议保留签名但在 doc 注明「不得再注册鉴权外路由」，或改为只读接口。置信度：中（仓外用法未知）。

### APPCORE-D3 [P3] Sub-Store 已删但三处仍在写其孤儿配置（latent dead code）
- 位置：`app/config_migrate.go:631-673`（`ensureSubStorePath`，仅当 `sub-store-port` 非空触发，而该键自 §26 起默认空、且整个子系统已移除）；`app/config.go:132-205`（`createDefaultConfig` 每次首创都注入随机 `sub-store-path` 并记 Info 日志）；`app/gui.go:147,163`（`SetPorts` 写 `SubStorePort`）。
- 影响：新装用户的 config.yaml 里多一条无人消费的 `sub-store-path: "/随机"`，排查时误导；`ensureSubStorePath` 让老配置每次启动在迁移链里空转（值非空即 no-op，成本仅一次全文件扫描）。建议整链删除（连同 `migrateConfigView.SubStorePort` 字段）。置信度：高（§26 已定版移除，grep 无消费方）。

### APPCORE-D4 [P3] singbox-latest / singbox-old→extra 迁移段（latent dead code）
- 位置：`app/config_migrate.go:160-236` 及 `rewriteSingboxBlock` :383-448。
- 依据：Sub-Store 移除后 `singbox-latest`/`singbox-extra` 无生产消费方（CLAUDE §29.5 已确认 `SubProcessConfig` 整个结构体无运行时消费、仅迁移在读）；这段每次启动若命中旧模板会改写用户配置为 sinspired 远程 URL（:182-185、:216-219），把外部基座的模板更新责任留给本进程。建议整段删除或至少改为「仅记录、永不改写」。置信度：中（消费方结论引用 CLAUDE 既有审计，本轮未重grep 全仓 singbox 消费点——见存疑区）。

### APPCORE-D5 [P3] `utils.BeforeExitHook` 被赋空函数，8 秒强制退出路径的第一道清理被短路（风格/潜伏）
- 位置：`app/app.go:244-246`：
```go
utils.BeforeExitHook = func() {
}
```
`utils/signal.go:110-116` 的兜底定时器在 `exitFunc(0)` 前调用该钩子；空实现使「退出前刷盘」承诺无法兑现（分享统计改由 `Shutdown` 开头 Flush 覆盖，:846，正常路径不丢；但钩子被永久占位后任何后来者想注册清理都会被此行覆盖）。建议删除空赋值，恢复钩子未注册语义。置信度：高。

---

## 存疑区（无证据或需运行时确认，不计入确认条数）

1. **mtime 粒度漏检**：`reloadByModTimeInner` 以 `After` 判前进（config.go:344），FAT/exFAT 2 秒粒度或同 mtime 的两次编辑会被当作未变化。无具体文件系统证据，存疑。
2. **`createDefaultConfig` 模板替换**：对 `sub-store-path` 行的手工拼装（config.go:139-187）在模板缺键时追加、键存在时替换；未核 `DefaultConfigTemplate` 是否含该键及格式，无法断定写出的 YAML 必合法（写后无预检，直接 `writeFileAtomic` 落盘 :194，与其他写口的预检口径不一致——此不一致本身已由肉眼确认，但是否会写坏取决于模板内容）。
3. **`rewriteSingboxBlock` 对标量型 json/js 的处理**：`skipArrayElements`（config_migrate.go:451-471）假设原值是数组；若用户配置写成字符串，跳行可能误吞后续行。缺真实样本，存疑（叠加 D4 后无实际意义）。
4. **`tryUpdateOnce` 超时后 goroutine 是否真能对 ctx 无响应**：go-selfupdate 的 `UpdateTo` 内部是否全程尊重 ctx 未核库源码；APPCORE-09 的并发写窗口以「不尊重」为前提，概率待定。
5. **`UpdateGeoLite2DB` 自带防重/原子性**：决定 APPCORE-17 后果是「重复流量」还是「文件撕裂」，其实现不在审查范围，未核。
6. **`cron.Stop()` 返回 ctx 在 `setTimer` 旧 cron 处的丢弃**（app.go:401）是否构成漏检：旧 cron 的在途 job 调 `triggerCheck` 时 `checking` CAS 已挡，至多多一次无谓唤醒；归入 APPCORE-05 口径，未单列。
7. **`originExePath` 包级变量**（updater.go:38）仅在 `CheckUpdateAndRestart` 成功进入策略段后赋值（:500）；若将来有第二调用路径（如手动 `updateSuccess`）先于赋值调用，`restartSelf` 的 `syscall.Exec("")` 报错而被 :204 吞为日志。当前唯一生产路径即该流程，不单列。
8. **`loadConfig` 备份递归**（config.go:56）：已按 CLAUDE §35.4 复核过终止条件（备份先自验，递归至多 2 层），本轮认同：**非缺陷**，不重复立案，仅记防误报。

## 已核实为非缺陷（防重复上报）

- `Run()` defer 与 `Shutdown` 双重 `watcher.Close()`：经 fsnotify v1.10.1 源码核实两后端均幂等（inotify `shared.close()` guard；windows `isClosed()` guard），不构成 double-close。
- `configModMu` 与 `reloading` 分工、`pendingReload` 成功后清零语义（config.go:454 要求 modTime 仍为最新才清）在正常路径成立，缺陷仅在 APPCORE-07 的失败分支。
- `GetGhProxy` 协程（updater.go:504）向缓冲 1 的 channel 发送，超时放弃后协程最终能退出，无 goroutine 泄漏立案。

## 账目

- 确认条数：**18 条真缺陷**（P1×3：APPCORE-01/02/03；P2×9：04–12；P3×6：13–18）+ **5 条潜伏死代码**（APPCORE-D1–D5）= 共 23 条编号条目。
- P1 以上清单：APPCORE-01、APPCORE-02、APPCORE-03。
- 存疑 8 条另列，不计入确认。

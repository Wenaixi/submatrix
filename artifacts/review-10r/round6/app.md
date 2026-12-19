# R6 复审 · app（只审不修）

- 范围：[decision-app.md](</D:/newC/work/submatrix/artifacts/review-10r/round3/decision-app.md>) fix-now 9 条（APPCORE-02/03/05/07/08/12、APPWEB-1/3/14），对照 [round4/appcore.md](</D:/newC/work/submatrix/artifacts/review-10r/round4/appcore.md>)、[round4/appweb.md](</D:/newC/work/submatrix/artifacts/review-10r/round4/appweb.md>) 与当前工作树实际代码逐项核对。
- 方法：读决策原意 → 读实现 file:line → 核副作用（范围/吞错/竞态）→ 核回归断言能否先红 → 亲自定向跑测试（PATH 加 `C:/Users/Administrator/sdk/go1.26.5/bin`，未跑 app 全量）。
- 统计：**pass 6 · partial 3 · fail 0**（逐条见下；NEW 问题 4 条）。
- 定向测试实跑（本轮亲自执行，全部 PASS）：
  - `go test ./app/monitor/ -run TestR9 -count=1 -v` → 4/4 PASS
  - `go test ./app/ -run 'TestR4...(8条)' -count=1 -v` → 8/8 PASS
  - `go test ./app/ -run 'TestSilentLogger|TestSubVerifyThrottle|TestUpdateConfigRejectsShortSharePassword|TestSaveGroupsTrimsNameAndToggleTrims' -count=1 -v` → PASS
  - `go vet ./app/... ./utils/... ./app/monitor/...` → 无输出；`go build ./app/... ./utils/...` → OK

---

## 逐条 verdict

### APPCORE-02 内存超限自重启端口交接死锁 [P1] — verdict=pass

- 决策原意三步：① 等待路径统一 `readyPathFunc(0)` 同源；② 监听 goroutine 先写就绪再绑端口重试 ~40s，注释改对；③ 等待失败先 Kill 回收子进程再返回。
- 实现核对：
  1. [app/monitor/memory.go:255-256](</D:/newC/work/submatrix/app/monitor/memory.go:255>) `waitNewProcessReadyFrom` 用 `readyPathFunc(0)`；注入端 [app/monitor/memory.go:362-364](</D:/newC/work/submatrix/app/monitor/memory.go:362>) 同源 `SUB_CHECK_MEM_READY_FILE=readyPathFunc(0)`。pid 路径等待分支已删（`defaultReadyPath` pid>0 分支保留供排查，等待端不用，符合决策）。
  2. [app/server.go:245-270](</D:/newC/work/submatrix/app/server.go:245>) goroutine 先 `monitor.MarkReady()`（:252）再 `net.Listen` 重试（每 200ms、总 40s，:255-266），注释写明「就绪 = 已初始化并将重试绑端口」及残余并发窗口（:246-251）。
  3. [app/monitor/memory.go:142-156](</D:/newC/work/submatrix/app/monitor/memory.go:142>) 等待失败 → `cmd.Process.Kill()`（:148）+ 等 `dead` 通道 5s 有界后 return false。
- 副作用：与 appweb 改动叠加核查（重点项）——监听 goroutine 段（server.go:245-270）与 APPWEB-1 的静默中间件（:407-424）、APPWEB-14 的组保存/切换（:1717-1731、:1882）、APPWEB-3 的强度校验（:1048-1055、启动 Warn :163-166）不在同一函数、无同名变量冲突；`initHTTPServer` 同函数内仅顺序共存（路由注册 → 监听 goroutine → URL 日志），无共享状态写竞争。本轮 `go build`+定向测试全绿，无叠加冲突。残余：子进程端口就绪前若已触发首轮检测仍可与旧进程短暂并发（`app.go:303-305` 空 cron 首检），决策已明示本批仅注释不扩大改动面，实现与决策一致（server.go:250-251）。
- 回归断言：`TestR9ReadyPathAlignsWithInjection`（源码锚点）+ `TestR9ReadyFileGate`（文件不存在→false、本 pid 写后→true、子进程死→false）+[memory.go](</D:/newC/work/submatrix/app/app/monitor/memory.go>) Kill/Remove 锚点。source-anchor 类断言对「路径改回 pid 分支」能红；行为类（Gate）对「文件存在即恒真」能红。
- 对抗：等待超时 30s（memory.go:339）< 绑定重试 40s（server.go:255），子进程重试窗口覆盖旧进程退出所需，未见对不齐。陈旧注释残留见 NEW-4（不影响行为）。
- 证据：`TestR9*` 4/4 PASS（本轮实跑）。

### APPCORE-03 就绪文件陈旧误判 [P2，随 02] — verdict=pass

- 决策原意：Start 前删就绪文件；读内容校验 pid==子 pid 且时间戳不早于 Start；保留 `processAlive` 死判据。
- 实现：[memory.go:122](</D:/newC/work/submatrix/app/monitor/memory.go:122>) Start 前 `os.Remove(readyPathFunc(0))`；`readyFileCurrent`（:274-286）校验 pid + `ts.Before(startedAt)`；`parseReadyFile`（:288-302）解析 `"<pid> <RFC3339Nano>"`；`processAlive` 死通道判据保留（:311-335）；时间戳取内容时间不用 mtime，符合决策「粒度纳秒」。
- 回归：`TestR9StaleReadyFileRejected`——旧 pid→false、本 pid 旧时间戳→false、本 pid 新鲜→true，三态全钉；修复前「仅 Stat 存在即 true」在第一态必红。`TestR9ReadyFileGate` 第四态（子进程死文件在→false）保留。
- 对抗：`waitNewProcessReady` 零值 startedAt 口径只校 pid（:273,282），旧调用方兼容；生产路径 `checkMemory` 走 `waitNewProcessReadyFrom(pid, startTime)`（:142）带 Start 时刻，无降级。
- 证据：`TestR9StaleReadyFileRejected` PASS（本轮实跑）。

### APPCORE-05 Shutdown 不等在途检测、cron.Stop() 丢弃 [P2] — verdict=partial

- 决策原意：① 新增 `stopCronAndWait(c,timeout)` 替换全部裸 `old.Stop()`（含 Run defer、关闭流程、setTimer 换 cron、updateCron 两处），不持 timerMu 调用；② `shutdownOnceBody` 在 cancel+shuttingDown 后、HTTP 关闭前加有界等待 checking 落空，与 HTTP 关闭共用 5s 总预算口径。
- 实现核对（大体落地，2 处未尽）：
  1. `stopCronAndWait`（[app.go:958-968](</D:/newC/work/submatrix/app/app.go:958>)）正确等待 `<-ctx.Done()` 有界；替换点 Run defer（:279-284）、setTimer（:402-404）、shutdownOnceBody（:902-907）均锁外调用。
  2. `waitCheckingIdle`（:972-980）+ 调用（:913-916）存在，cancel（:888）与 shuttingDown（:894）之后、HTTP 关闭（:922）之前，顺序对。
  - 未尽 ①（边缘残留）：`setTimer` 内 cron 解析失败分支仍裸 `c.Stop()`（[app.go:429](</D:/newC/work/submatrix/app/app.go:429>)）——该 cron 刚建未 Start、无在跑 job，等待无意义，不构成「停不干净」，记 NEW-2 而非本条 fail。
  - 未尽 ②（口径偏差）：决策要求「与 HTTP 关闭共用一个总预算 deadline（如 5s）」；实现 `shutdownDeadline = now+5s`（:913）只管等待 checking，HTTP 关闭另起独立 `context.WithTimeout(5s)`（:923），两段预算独立叠加（最坏约 10s+），不是共用同一 deadline。后果：关闭总时长比决策口径长数秒（体验/信号路径 8s 强制退出截断风险上升），不丢数据、不挂死。注释（:909-912）称「共用一个总预算」与代码不符。
- 回归：`TestR4StopCronAndWaitBounded`（阻塞 job 超时返回不挂死）、`TestR4WaitCheckingIdle`（落空 true、永不落空预算附近 false）——对「裸 Stop 假装停完」「无限等」均能红；但未断言「总预算共用」这一口径，故不能证明决策第 2 步的字面要求。
- 副作用/竞态：`waitCheckingIdle` 10ms 轮询 `checking.Load()` 无锁安全；`stopCronAndWait` 在 `takeCron` 后锁外调用，无持锁等待。`takeUpdateCron` 在 `updateMu` 内交换（:997-1003），调用方锁外 Stop，一致。
- 证据：上述 2 条测试 PASS（本轮实跑）；偏差证据 app.go:913 vs :923。
- 补齐建议（只审不修，记账）：HTTP 关闭改用 `context.WithDeadline(shutdownDeadline)` 或声明预算叠加并改注释口径。

### APPCORE-07 重载先消费 mtime、失败不置 pending [P2] — verdict=pass

- 决策原意：推进前存 `prevMod`；onConfigChange 失败回滚 mtime（仅当仍等于本次 modTime）+ 置 pending；关闭期 ctx.Done 分支不回滚不置 pending。
- 实现：[app/config.go:361-365](</D:/newC/work/submatrix/app/config.go:361>) 存 prevMod 并推进；失败分支（:392-400）锁内 `if lastConfigMod.Equal(modTime) { 回滚 }` + `pendingReload.Store(true)`；CAS 抢不到分支（:355-359）置 pending 不动 mtime（下 tick 重试）；checking 忙分支（:372-376）置 pending；关闭期分支（:380-385）直接 return 不置 pending 不回滚，与决策一致。
- 回归：`TestR4ReloadFailureRollsBackMtime`——非法 YAML+未来 mtime → false 且 `lastConfigMod` 未推进、pending 置位；换合法内容+新 mtime 复调成功。用真实文件非替身函数，修复前（mtime 已消费）第一断言必红、复调成功必红，满足「可失败」要求。
- 对抗：回滚加 `Equal(modTime)` 守卫，期间被更新变更推进时不倒退，正确；坏文件每 3s 重试仅日志噪音，决策已接受。
- 证据：PASS（本轮实跑，日志可见非法 YAML 失败→合法成功两段）。

### APPCORE-08 更新探测/策略无条件清 env 且不恢复 [P2] — verdict=partial

- 决策原意：① 探测路径（`detectLatestReleaseCtx`）禁改全局 env，删无 token 分支 Unset，新独立 Transport 直连；② 策略段快照→清除→恢复成段，`utils` 新增 Snapshot/Restore（8 键含未设置），全程 proxyEnvMu 串行。
- 实现核对：
  1. 探测侧：无 token 分支 Unset 已删（[updater.go:386-394](</D:/newC/work/submatrix/app/updater.go:386>) 只剩 `newDirectGitHubClient` 调用），grep 全文件 `UnsetAllProxyEnvVars` 仅剩 :314 策略段 1 处。
  2. 策略侧：`tryUpdateOnce`（:308-315）`snap := SnapshotProxyEnv(); defer RestoreProxyEnv(snap); Unset...` 成段；`utils/proxy.go` Snapshot/Restore（:300-330 区，键集与 unset 同集 8 键、含 exists 状态、Restore 恢复后关空闲连接）在 `proxyEnvMu` 内。
  - 未尽（核心偏差）：`newDirectGitHubClient`（:77-79）与 `newGitHubClient`（:88-97）完全等价，均走 `selfupdate.NewGitHubSource(cfg)` 库默认 client；`directTransport()`（:83-85，Proxy=nil）无人调用。round4 报告自认「库内部默认 client 仍可能读 env」。即决策第 1 步「独立 Transport 直连」仅完成「不再清全局 env」的半边，「探测不读 env 代理」未达成——go-selfupdate 若用 `http.DefaultClient`，探测仍可能被 env 代理影响（功能影响：宿主配了无效代理时探测走代理失败；不破坏宿主 env 本身）。
- 回归：`TestR4DetectDoesNotClearProxyEnv`（取消 ctx+无 token，修复前清 env 必红）钉住「不清空」半边，真绿；`TestR4ProxyEnvSnapshotRestoreRoundTrip` + `TestR4TryUpdateOnceRestoresProxyEnv`（助手链+源码锚点）钉住策略恢复。无断言钉「探测 Transport Proxy=nil」，该偏差当前测试绿不证明已修。
- 副作用：策略段恢复后下一策略快照即原始 env，自洽；`UnsetAllProxyEnvVars` 锁内关空闲连接（proxy.go unset 段），恢复后重拨，无功能影响。`directTransport` 死代码（NEW-3）。
- 证据：3 条测试 PASS（本轮实跑）；名实不符证据 updater.go:77-85 vs :394。
- 定级理由：决策的核心危害（进程 env 被永久清、后续全进程流量静默改道）已消除，故非 fail；但决策字面的「独立 Transport」未落地，记 partial + NEW-1。

### APPCORE-12 triggerCheck/triggerGroupCheck 无 recover [P2] — verdict=pass

- 决策原意：抽共用助手在两入口既有 defer 内调用，recover→Error 日志含 stack、CurrentStepName 置失败、未 released 时复位 checking 并置 released；注释写明只兜同 goroutine 天花板。
- 实现：`deferRecoverCheck`（[app.go:502-511](</D:/newC/work/submatrix/app/app.go:502>)）逐项对版；两入口 defer 第一行调用（:535、:598）；函数尾部 `released=true`（:585、:611）在正常路径置位，避免 defer 二次归零（既有双归零修复 :522-532 未被破坏）；天花板注释在 :500-501。
- 回归：`TestR4DeferRecoverCheck`（panic 吞掉+checking 复位+released 置位；正常返回不改变二者）行为级能红；`TestR4RecoverInCheckEntries` 源码锚点（两入口各 1 次、recover≥1）钉接线。
- 对抗：panic 时尾部 ticker Reset/applyPendingReload 不执行（展开跳过），但入口正常返回后 ticker/cron goroutine 循环继续，下轮可再触发，与决策描述一致；worker goroutine panic 不在本兜底内，决策已声明天花板。
- 证据：2 条测试 PASS（本轮实跑，日志含 stack）。

### APPWEB-1 静默日志判据过宽 [P2] — verdict=pass

- 决策原意：① 静默仅 `/group/` 前缀；② `hasValidInternalCredential` 仅认头（X-API-Key/Bearer），删 `?token=` 候选。
- 实现：[app/server.go:411](</D:/newC/work/submatrix/app/server.go:411>) 三条件 `marked && HasPrefix("/group/") && hasValid...`；`hasValidInternalCredential`（:489-504）候选仅两头、常量时间比对、expected 空→false（失败关闭）；内部自拉头注入在 `proxy/fetch.go`（决策已 grep 确认，本轮 build/测试兼容）。
- 回归：`TestSilentLoggerAppWeb1` 三钉——query-only 记日志、/api 带合法头仍记日志、/group 头静默；另有 `RejectsAPIKeyWhenNoSubscriptionKey`/`IgnoresAPIKeyWhen...`/`EmptyConfigNeverSilences`/`UnmarkedAlwaysLogged`/`RejectsBearerLookalike` 边界全保留。修复前 ①② 必红。
- 对抗：签名比对话 `?token=` 出现在 /api 请求仍被访问日志打码（formatAccessLog :431-445），不经静默通道无新泄漏面；订阅被拒凭据（api-key）不获静默（:490 只认 SubscriptionToken），纵深正确。
- 证据：`TestSilentLogger*` 全 PASS（本轮实跑 9 子项）。

### APPWEB-3 加密分享密码无限续杯+无强度 [P2] — verdict=partial

- 决策原意：① 两入口改走失败计数语义（allow 前判、fail 记、success 清，5 次/10 分钟/5 分钟冷却，来源 getClientIP，时钟可注入）；② `updateConfig` 非空具体值 <12 拒绝并点名，启动仅 Warn。
- 实现核对（主体落地，预占泄漏 1 处）：
  1. 新桶 `shareThrottle`（[app/share_throttle.go](</D:/newC/work/submatrix/app/share_throttle.go:1>)：allow 预占 pending+failures 判定（:71）、fail 转计数达阈值冷却（:106-109）、success 整删（:126-130）、nowFn 可注入（:34-39）、表满失败关闭不整表重置（:62-67）。两入口：POST `/sub/verify`（share_utils.go:256 allow@开头、:276 fail、:286 success）与 URL 直带码（:331 allow、:341 success、:368 fail）共用 `globalShareThrottle`。密码比对前判 allow，符合决策「比对之前判」。
  2. 强度：保存校验（server.go:1048-1055，probe.SharePassword 已还原占位符，rune 计 <12 拒、文案点名）+启动 Warn（:163-166）。
  - 未尽（NEW-1 级，见下）：`share_utils.go` 两处 `allow` 预占后，并非所有返回路径都结算 pending——POST 路径成功（:286 success 整删）✓、错密（:276 fail 转计数）✓，但 `handleSubVerify` 在 allow 后若前端解析异常走到 `code==""` 仍进 fail（:275-276）✓；URL 路径 hasCookie 分支未 allow 不预占 ✓；问题在通用情形：`allow` 返回 true 的请求若在比对前因其他原因 return（如 POST MaxBytesReader 后 ShouldBindJSON 异常且 code 空→走 fail ✓）。真正漏结算的是登录式 `release` 接口不存在的问题面——对照 `login_throttle.go` 有 release 撤销预占（:160），share 桶有 `release` 方法（share_throttle.go:113-124）但两个 handler 从不调用；当前两 handler 的所有 allow 后路径恰好都能走到 fail/success，故现行路径无实际泄漏，但任何新增早退都会把 pending 永久挂住（条目永不 GC，gcLocked 要求 pending==0）直至窗口过期重置。属潜伏缺口而非现行失效 → partial 而非 fail。
- 回归：`TestSubVerifyThrottleLocksAfterFiveFails`（5 错→第 6 次正确密码也 429 且不种 Cookie，可失败）、`TestSubVerifyThrottleCooldownExpires`（注入时钟冷却到期恢复）、`TestUpdateConfigRejectsShortSharePassword`（400 含字段名）。修复前固定窗口桶无累计封禁，①必红、③必红。
- 对抗：来源 `getClientIP`（可信代理口径）与登录一致；IP 轮换无防御决策已接受；旧 60/min 桶停用仅在密码路径，分享下载桶未动（决策要求）。
- 证据：3 条测试 PASS（本轮实跑）。
- 补齐建议：两 handler 在 allow 后所有非 fail/success 出口补 `release(src)`（与 login_throttle 同构），或删除未用 release 方法避免误读已结算。

### APPWEB-14 saveGroups 校验修剪后组名落盘未修剪 [P3] — verdict=pass

- 决策原意：保存循环带下标、校验后写回 `req.Groups[i].Name = trimmed`；toggle 入参先 TrimSpace 再匹配；不动 marshalGroupsBlock。
- 实现：[app/server.go:1717-1720](</D:/newC/work/submatrix/app/server.go:1717>) `g := &req.Groups[i]; g.Name = trimmed`（校验/查重/URLs/preset 循环同迭代内）；落盘 `marshalGroupsBlock(req.Groups)`（:1786）吃已修剪值；toggle（:1882）`req.Name = TrimSpace(...)` 后精确匹配（:1912）。分享联动用修剪集，与决策「仅此一处入口」一致。
- 回归：`TestSaveGroupsTrimsNameAndToggleTrims`——POST `" mtf "`→200、落盘不含 `" mtf "`、toggle 带空格命中。修复前落盘原值第一钉必红。
- 副作用：trim 后空名由 `validateGroupName` 拦（:1723）；重复在 TrimSpace 后查重（:1727），`" mtf "` 与 `"mtf"` 同批被拒，正确。无其他文件改动。
- 证据：PASS（本轮实跑，日志含默认分享按 `mtf` 建码）。

---

## APPCORE-02 与 appweb 叠加冲突专项结论

- **无冲突**。同文件 `app/server.go` 两批改动分属不相交函数：02 在 `initHTTPServer` 内监听 goroutine（:245-270）；APPWEB-1 在 `silentLoggerMiddleware`/`hasValidInternalCredential`（:407-504）；APPWEB-3 在 `updateConfig` 校验段（:1048-1055）与 `initHTTPServer` 内仅追加启动 Warn（:163-166，ensureCredentials 之后、路由注册之前）；APPWEB-14 在 `saveGroupsHandler`/`toggleGroupHandler`（:1717-1731、:1882）。
- 唯一同函数交叠 `initHTTPServer`：02 的 goroutine 段只读写 `ln/lerr/bindDeadline` 局部变量与 `srv`；APPWEB-3 的 Warn 只读 `config.GlobalConfig.SharePassword`，无写竞争。本轮联合定向测试（monitor 4 + app 8 + appweb 12 项）全绿、`go vet` 无输出，行为层面无干扰。

---

## 新问题清单（NEW-N）

### NEW-1 [P3·潜伏] APPWEB-3 预占无 release 结算口，新增早退即永久挂 pending

- 位置：[app/share_throttle.go:113-124](</D:/newC/work/submatrix/app/share_throttle.go:113>) `release` 定义存在但 `app/share_utils.go` 两 handler 零调用（对照 `app/login_throttle.go:160` release 在登录路径被调用）。
- 机理：`allow` 先 `pending++` 预占（share_throttle.go:74）；现行两 handler 的 allow 后路径恰好全走 `fail`（转计数）或 `success`（整删），无实际泄漏；但任何新增早退（如校验前 return、panic）不结算则 `pending` 永久 >0，该来源条目永不触发 `gcLocked` 的 pending==0 删除（:134），窗口过期分支 `expired && pending==0` 才整删、否则仅清 failures 保留 pending（:52-60），长期可致单来源假性限流。
- 处置建议：两 handler 在 allow 后非 fail/success 出口统一补 `release(src)`，或删未用方法并注释「当前路径全结算、新出口必须结算」。

### NEW-2 [P3] APPCORE-05 一处裸 c.Stop() 残留且关闭预算口径与决策/注释不符

- 位置：[app/app.go:429](</D:/newC/work/submatrix/app/app.go:429>) `setTimer` cron 解析失败分支裸 `c.Stop()`（cron 未 Start 无 job，不等无害，但属「全部裸 Stop 替换」的漏网）；[app/app.go:913](</D:/newC/work/submatrix/app/app.go:913>) 与 :923 两段独立 5s 预算，与决策「共用一个总预算 deadline」及代码注释（:909-912）表述不一致，最坏关闭时长约 10s。
- 处置建议：:429 改走 `stopCronAndWait` 或注释豁免；HTTP 关闭改用同一 `shutdownDeadline` 的 `WithDeadline`，或修正注释为「两段各 5s」。

### NEW-3 [P3] APPCORE-08 directTransport 死代码 + 探测直连名实不符

- 位置：[app/updater.go:77-85](</D:/newC/work/submatrix/app/updater.go:77>) `newDirectGitHubClient` 与 `newGitHubClient` 等价、`directTransport` 无调用方，均只有锚点价值。
- 机理：go-selfupdate 无 HTTPClient 注入面时探测仍走库默认 client（可能读 env 代理与 DefaultTransport）。宿主代理失效时探测失败但不毁 env，危害远小于原条（永久清 env），故不另立假修复问题，仅记录名实差与死代码。
- 处置建议：或向库提注入面/自建最小 GitHub 客户端，或删两死函数并把库限制保留在报告注释（现注释 updater.go:71-76 已自认该限制）。

### NEW-4 [P3·可读性] APPCORE-02/03 交接注释两处过期

- 位置：[app/monitor/memory.go:138-141](</D:/newC/work/submatrix/app/monitor/memory.go:138>) 旧注「等它写就绪文件（监听已就绪）后才退」+ :165-169 pid 路径旧注，与新语义（先就绪后重试绑端口、固定路径等待）矛盾；[memory.go:227-228](</D:/newC/work/submatrix/app/monitor/memory.go:227>) `MarkReady` 注「监听真正开始后调用」与 server.go:252 先写行为不符。
- 危害：仅误导后续维护者对交接顺序的理解（可能把 MarkReady「优化」回绑成功后写而复活死锁）。处置建议：下次改该文件时顺手对齐三处注释放（顺带把 wg 的 40s/30s 数字写入 memory.go 等待注，便于对账）。

---

## 总账

| 条 | verdict | 一句话 |
|---|---|---|
| APPCORE-02 | pass | 路径同源+先就绪重试绑+失败回收三步全落地，与 appweb 无叠加冲突 |
| APPCORE-03 | pass | 删前+pid/时间双校验+死判据，旧态必红 |
| APPCORE-05 | partial | 等停+等空闲已落地；HTTP 未共用同一 deadline（两段独立 5s）、一处裸 Stop 残留 |
| APPCORE-07 | pass | 回滚 mtime+置 pending+守卫，行为断言可失败 |
| APPCORE-08 | partial | 核心危害（永清 env）消除，策略成段恢复落地；探测独立 Transport 名实不符（库默认 client 仍可能读 env） |
| APPCORE-12 | pass | 共用助手两入口接线，panic 行为+源码双钉 |
| APPWEB-1 | pass | /group/ 前缀+仅头凭据双收窄，三态+边界全绿 |
| APPWEB-3 | partial | 退避+强度落地且断言可红；预占 release 口未接线（现行路径无泄漏，潜伏） |
| APPWEB-14 | pass | 写回修剪值+toggle 修剪，落盘断言可红 |

- 统计：**pass 6 · partial 3 · fail 0**；NEW 4 条（NEW-1 潜伏预占 / NEW-2 残留裸Stop+预算口径 / NEW-3 死代码名实差 / NEW-4 过期注释）。
- 未改源码、未 commit；本文件为唯一写入（`artifacts/review-10r/round6/app.md`）。

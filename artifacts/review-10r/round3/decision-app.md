# R3 决策 · app-core + app-web（只决策，不修源码）

- 范围：`round1/app-core.md`（18 真缺陷 + 5 潜伏 = 23 条）、`round1/app-web.md`（19 条）、`round2/app-core.md`、`round2/app-web.md` 全部复核结论，共 42 条。
- 口径：CLAUDE.md §37.4 三档。fix-now = 可达且后果落在安全绕过 / 权限误判 / 数据被他人看到或覆盖 / 请求被拒 / 进程停机 / 产物错误；fix-later = 真实但不可达（潜伏，写明接线条件）或仅体验/可读性；drop = 不可构造或无消费方（refuted 一律 drop）。每条 fix-now 均给出确切修法、新增长期回归断言、风险点与预估改动文件。
- 复核后严重度以 round2 为准；与 round2 分歧处在对应条目写明理由。
- 总账：**fix-now 9 条 · fix-later 32 条 · drop 1 条**。

---

## fix-now（9）

### APPCORE-02 [P1] 内存超限自重启端口交接死锁，反复孵化重复进程

- 决策理由：可达（设置 `SUB_CHECK_MEM_LIMIT` 超限即触发，正是该功能的设计用途）。双重机理已亲验：① 旧进程等 `readyPathFunc(pid)` 的 pid 路径（`app/monitor/memory.go:176-181,235-236`，env 未设时为 `submatrix-ready-<pid>.txt`），子进程被注入的却是固定路径（`memory.go:309`），路径不对齐；② 子进程 `net.Listen` 成功才写就绪文件（`app/server.go:240-245`），与旧进程同端口且无 `SO_REUSEPORT`，旧进程不退子进程必绑不上。结果：30s 超时→继续轮询再孵子进程，多个进程并发检测/写产物。
- 确切修法（根因一处改，不逐调用点补）：
  1. `app/monitor/memory.go` `waitNewProcessReady`：等待路径统一为 `readyPathFunc(0)`（与子进程注入的固定路径同源），删除 pid 路径分支（`defaultReadyPath` 的 pid>0 分支可保留供排查命名，但等待端不再用）。
  2. `app/server.go` 监听 goroutine（:235-249）：就绪信号与绑端口解耦——先由初始化完成点（或 Listen goroutine 入口）写就绪文件，再进入绑端口重试循环（bind 失败每 200ms 重试、总时长 ≥ 旧进程退出所需，约 40s）；旧进程退出释放端口后子进程自然绑上。同步改 :236-239 注释，写明"就绪 = 子进程已初始化并将重试绑端口"，不再声称"监听已就绪后旧进程才退"这一无法成立的顺序。
  3. `app/monitor/memory.go` `checkMemory`（:138-142）：等待失败（超时/子进程死）时先回收子进程（`cmd.Process.Kill()` + 等 `dead` 通道关闭）再返回 false，禁止把未就绪子进程留在外面继续 `Run()`。
- 长期回归断言（需要）：`app/monitor/memory_test.go` / `r9_ready_test.go` 扩展——断言等待端与注入端路径相等（`readyPathFunc(0)` 同源）；等待失败时子进程被回收（替身 cmd 记录 Kill 被调）。另需一次真实进程端到端：`SUB_CHECK_MEM_LIMIT` 设极小值启动真实二进制，观察交接完成后进程数恒为 1、端口由子进程持有。
- 风险点：交接窗口期端口短暂无人监听（秒级内，bind 重试覆盖）；子进程在端口就绪前若已触发首轮检测，仍可能与旧进程短暂并发（`app.go:302-304` 空 cron 首检）——本批不扩大改动面，仅在注释中写明该残余窗口。
- 预估改动文件：`app/monitor/memory.go`、`app/server.go`、`app/monitor/memory_test.go`（或 `r9_ready_test.go`）。

### APPCORE-03 [P2] 就绪文件陈旧误判（与 APPCORE-02 同批，不可分割）

- 决策理由：单独看概率低（首代等 pid 路径需 pid 复用），但一旦 APPCORE-02 改为固定路径等待，陈旧文件立刻变成确定性陷阱：已重启过的进程每次触发重启时固定路径文件必然已存在（上次交接写入、从未删除），旧进程第一圈轮询即误判就绪。且 `WriteReadyFile` 已写入 pid+时间（`memory.go:196`）读侧完全不用。故与 02 同批修才构成正确交接。
- 确切修法：`checkMemory` 在 `cmd.Start()` 之前删除就绪文件（`os.Remove(readyPathFunc(0))`，不存在不报错）；`waitNewProcessReady` 改为读文件内容校验：pid 等于子进程 pid、且文件时间（或内容中的 RFC3339Nano 时间戳）不早于本次 Start 时刻，两条都满足才算就绪。
- 长期回归断言（需要）：就绪文件预置为旧 pid 的陈旧内容 → `waitNewProcessReady(newPid)` 必须返回 false；预置本 pid 新鲜内容 → true；子进程已死但文件存在 → false（既有 `processAlive` 判据回归保留）。
- 风险点：时钟/文件时间戳粒度——以内容里的时间戳与 Start 时刻比较（同一进程内时钟单调性足够，粒度纳秒），不用文件 mtime。
- 预估改动文件：`app/monitor/memory.go`、`app/monitor/r9_ready_test.go`。

### APPCORE-05 [P2] Shutdown 不等在途检测，cron.Stop() 返回值被丢弃

- 决策理由：检测进行中走信号/更新重启退出即可达；`cancel()` 只通知组边界（`app.go:693`），在途组的 `SaveGroup`/回调收尾可与进程退出并发，产物（多文件落盘）可被拦腰切断；三处 `old.Stop()` 丢弃返回 ctx（`app.go:279,282,883,886` 及 setTimer 旧 cron 清理点）使"停干净"是名义的（robfig/cron v3 源码已核：Stop 只发信号立即返回，等待须 `<-ctx.Done()`）。
- 确切修法：
  1. `app/app.go` 新增助手 `stopCronAndWait(c, timeout)`：`ctx := c.Stop(); select { case <-ctx.Done(): case <-time.After(timeout): slog.Warn(...) }`，替换全部裸 `old.Stop()` 丢弃点（含 `Run` 的 defer、关闭流程、setTimer 换 cron 处），不持 `timerMu` 调用（沿用现有"取出与停止分开"约定）。
  2. `shutdownOnceBody`（`app.go:842-923`）：在 `cancel()` + `shuttingDown.Store(true)` 之后、HTTP 关闭之前，增加有界等待 `checking` 落空，等待与 HTTP 关闭共用一个总预算 deadline（如 5s，与信号路径的强制退出定时器对齐）；超时打 Warn 后继续原流程。
- 长期回归断言（需要）：新增 `app/fixes_r3_test.go`——① `stopCronAndWait` 对阻塞 job 的 cron：job 释放后在超时内返回、job 不释放时在超时附近返回且不挂死；② 关闭等待助手：`checking` 在预算内被另一 goroutine 置 false 时等待在其后返回，永不置 false 时在预算附近返回（断言耗时区间，不断言具体路径）。
- 风险点：单组 `CheckGroup` 在组内不响应 ctx 中止时，等待只能靠超时兜底——这是既有结构的天花板，本批只保证"不无限等、不假装等完"；总预算若被信号路径 8s 强制退出截断，产物一致性仍靠既有原子写，注释写明。
- 预估改动文件：`app/app.go`、`app/fixes_r3_test.go`（新建）。

### APPCORE-07 [P2] 重载先消费 mtime、失败不置 pending，瞬时失败变更永不生效

- 决策理由：普通编辑即可构造——编辑器非原子写、半截文件被 3s 轮询读到、`loadConfig` 瞬时读失败。`reloadByModTimeInner` 先推进 `lastConfigMod`（`app/config.go:360-364`），而 `onConfigChange` 失败分支（:389）不置 pending，后续轮询 `!After` 直接跳过：磁盘已是新配置、内存仍跑旧配置（含已撤销的安全相关设置），且无任何外显标记。`tryRecoverFromBackup` 只救解析失败且存在备份时，覆盖不了瞬时读失败。
- 确切修法：`app/config.go` `reloadByModTimeInner`——推进 mtime 前保存 `prevMod`；结尾改为 `err := app.onConfigChange(); if err != nil { 锁定后若 lastConfigMod 仍 == modTime 则回滚为 prevMod; app.pendingReload.Store(true); return false, modTime }`。回滚 mtime 使下个 3s tick 自然重试（主修复），置 pending 作为 belts-and-braces（与检测忙分支的既有语义对齐）。关闭期 `ctx.Done()` 分支（:379-384）不置 pending、不回滚（进程在退出，可接受，注释写明）。
- 长期回归断言（需要）：在既有重载测试文件（`app/fixes_appcore9_test.go` 一带）增一条行为用例——配置文件先写非法 YAML 并把 mtime 推到未来，调 `reloadByModTimeInner(false)` 返回 false 且 `lastConfigMod` 未前进；再换入合法内容（再次 `Chtimes` 推新 mtime）复调，断言重载成功且新值进入 `GlobalConfig`。构造失败用真实文件而非替身函数，保证断言可失败。
- 风险点：回滚 mtime 后若文件一直坏着，轮询每 3s 重试一次解析失败（仅日志噪音，节流靠既有防抖/日志级别，不放大处理面）。
- 预估改动文件：`app/config.go`、既有重载测试文件（或 `app/fixes_r3_test.go`）。

### APPCORE-08 [P2] 更新探测/策略无条件清进程 env 代理且不恢复

- 决策理由：每次启动都可达——无有效 GitHub token 时纯探测路径即清 env（`app/updater.go:366-370`，入口 `cron.go:77-83`），策略段 `clearProxy` 同样不可逆（`updater.go:291-294,534,561,570`）。`UnsetAllProxyEnvVars` 删 8 个进程 env 变量并关空闲连接、无恢复点：宿主机部署依赖 env 代理且未配独立 `fetch-proxy` 时，此后全进程流量（订阅拉取兜底、外呼）被静默改道直连，表现为"部分源拉不到"。容器形态因强制清空 PROXY 恰好掩盖。
- 确切修法（两处，一处根因）：
  1. 探测路径（`detectLatestReleaseCtx`）禁止改全局 env：删除 :368-370 无 token 分支的 `UnsetAllProxyEnvVars()`；探测 client 在无 token 时走独立 Transport（直连），在 `newGitHubClient` 增加显式参数或独立构造点，探测量与进程 env 解耦。
  2. 策略段 `tryUpdateOnce` 的 `clearProxy` 改为"快照→清除→恢复"成段：在 `utils/proxy.go` 新增 `SnapshotProxyEnv/RestoreProxyEnv` 小助手（覆盖被清的 8 个键，含"原本不存在"状态），`tryUpdateOnce` 开头快照、`defer` 恢复，整段在既有 env 写锁（`proxyEnvMu`）内串行，避免并发策略互相覆盖快照。
- 长期回归断言（需要）：新增于 `app/fixes_r3_test.go` 及 `utils` 侧——①快照/恢复往返：8 个键（含未设置状态）往返后逐字一致；②行为用例：`t.Setenv` 写满代理变量，以本地 httptest 资产端点构造 `Release`，`clearProxy=true` 跑一轮注定失败的 `tryUpdateOnce`，断言跑完 env 与跑前逐字一致（修复前此断言必红）；③探测路径：以已取消的 ctx 调 `detectLatestReleaseCtx`（修复前它在解码前已清 env），断言 env 未变。
- 风险点：策略 2/3 依赖清 env 实现直连，恢复后下一策略需重新清——其快照即原始 env，逻辑自洽；`UnsetAllProxyEnvVars` 顺带关空闲连接，恢复后连接需重拨，无功能影响。
- 预估改动文件：`app/updater.go`、`utils/proxy.go`、`app/fixes_r3_test.go`（新建，含 utils 用例或分置 `utils/proxy_env_test.go`）。

### APPCORE-12 [P2] triggerCheck/triggerGroupCheck 无 recover，检测 panic 直接崩进程

- 决策理由：三入口（ticker/cron/checkChan 派生）均无上层 recover，`checkProxies` 内任一 panic 穿透即杀进程（进程停机）；检测链路历史上存在真实 panic 事故记录；现有 defer 只复位 `checking`（`app.go:516-520,578-582`），注释"兜 panic 路径"易误读为已防护。修复点确切、两入口共用一处。
- 确切修法：`app/app.go` 抽一个共用助手（如 `deferRecoverCheck(app *App, released *bool)`，在两入口既有 defer 内调用）：`if r := recover(); r != nil { slog.Error("检测 panic 已恢复", "panic", r, "stack", string(debug.Stack())); check.CurrentStepName.Store("检测失败"); if !*released { app.checking.Store(false); *released = true } }`。panic 展开时函数尾部不再执行（ticker 复位等跳过），但 ticker/cron goroutine 循环因入口正常返回而继续，下轮可再触发。
- 长期回归断言（需要）：`app/fixes_r3_test.go` 新增助手级用例——在被测函数内先置 `checking=true` 再 panic，断言：panic 被吞、助手返回后 `checking==false`、`CurrentStepName` 为失败态；正常返回路径断言助手不改变 `released`。另补一条源码级断言（沿用本仓既有风格）：`app.go` 内 `recover()` 命中数 ≥1 且位于两入口 defer。
- 风险点：`recover` 只兜同 goroutine；`checkProxies` 内部 worker goroutine 的 panic 不在此列（其部分路径自带 recover，属 check 包范围）——注释写明该天花板，不在本批扩散。
- 预估改动文件：`app/app.go`、`app/fixes_r3_test.go`。

### APPWEB-1 [P2] 静默日志判据过宽，订阅凭据持有者可无痕爆破管理凭据

- 决策理由：完全可构造且前置≈无门槛：订阅凭据按设计发给每个订阅使用者；静默中间件全站生效（`app/server.go:134`），判据为三候选 any-match（:476-480），`?token=` 恰好只供静默判据用、管理端拒绝它(`server.go:742-746`)。攻击者带合法订阅 `?token=` + `from_subs_check_pro=true` + 猜测 `X-API-Key`，即可对 `/api/*` 无限试探且取证日志整段缺席。后果是审计链整段缺席 + 可静默在线猜测（自设弱 api-key 时直接变成功路径），属可达的安全放行辅助面；自动生成的 59bit key 本身不可爆破，故维持 P2 不升级。
- 确切修法（`app/server.go`，两处收窄，内部自拉不受损）：
  1. `silentLoggerMiddleware`（:386-392）：静默仅当请求路径为 `/group/` 前缀时才生效（内部自拉的实际端点）；`/api/*` 等一律正常记日志。
  2. `hasValidInternalCredential`（:466-482）：候选仅认头凭据 `X-API-Key` / `Authorization: Bearer`，删除 `?token=` query 候选。内部自拉同款组合走头（`proxy/fetch.go:1004-1012` 注入 `X-API-Key: SubscriptionToken()`），不受影响。
- 长期回归断言（需要）：在既有 `app/http_auth_share_regression_test.go` 增表驱动用例——①`GET /api/config?token=<订阅钥>&from_subs_check_pro=true` + 猜测头：`hasValidInternalCredential` 为 false 且中间件不跳过日志（以日志写入是否发生或中间件放行标记断言）；②头带合法订阅钥 + `/group/<g>/all.yaml`：仍静默（内部自拉不回归）；③query-only 合法 token：判据为 false。
- 风险点：若有内部自拉路径只带 query token（本轮 grep 未见，修前应再全仓核一遍 `from_subs_check` 注入点），收窄后只是多记日志、无功能影响。
- 预估改动文件：`app/server.go`、`app/http_auth_share_regression_test.go`。

### APPWEB-3 [P2] 加密分享密码可无限续杯猜解且无强度下限

- 决策理由：匿名可达且是该功能的正常使用路径。限流为固定分钟窗口原地重置（`app/share_handler.go:104-139`，60/min），无累计封禁，单 IP 3600/小时永久猜解；`share-password` 无任何长度校验（`config/config.go:247`，`updateConfig` 五道闸只验 URL/本地内容/预设），可设 4 位数字口令。猜中即读 `output/sub/` 全部文件，属密码门被绕过。而同仓管理登录已有"5 次失败 + 窗口 + 冷却"口径（`login_throttle.go`），此桶明显宽松，与既有安全基线不一致。
- 确切修法：
  1. `app/share_utils.go` 两入口（POST `/sub/verify` :254、URL 直带码 :324）：该桶改走失败计数语义——复刻 `loginThrottle` 的"窗口内失败计数 + 冷却期 + 成功清零"（新实例，参数对齐登录：5 次 / 10 分钟窗口 / 5 分钟冷却；来源用 `getClientIP`，与登录同口径），在比对密码之前判 allow、比对失败时记 fail、成功时清零。分享码的限速桶（`share_handler.go` 的 60/min）不动。
  2. 密码强度：`updateConfig` 校验加入——`share-password` 为非空具体值（非脱敏占位符）且长度 <12 时拒绝保存并点名要求；启动路径仅 Warn（已有弱密码不阻断启动，给运维迁移窗口）。
- 长期回归断言（需要）：`app/http_auth_share_regression_test.go` 或分享测试文件新增——①错密 5 次后第 6 次（即便密码正确）返回 429 且不执行比对；②冷却到期后正确密码可过（节流结构须可注入时钟，沿用 `login_throttle` 的可测写法）；③`updateConfig` 载荷含 `share-password: "1234"` 返回 400 含字段名。
- 风险点：按 IP 计数对 IP 轮换无防御（与登录限流同模型，接受）；下限校验会挡住既有弱密码的再次保存——属有意收紧，400 文案须写明改 ≥12 位，存量进程不保存配置则不受影响。
- 预估改动文件：`app/share_utils.go`、`app/share_handler.go`（桶参数/新节流实例）、`app/server.go`（保存校验与启动 Warn）、回归测试文件。

### APPWEB-14 [P3] saveGroups 校验修剪后组名、落盘未修剪原值

- 决策理由：普通管理员输入即可构造（组名带首尾空格 `" mtf "`）：校验/查重走修剪值（`app/server.go:1684-1696`，range 值拷贝从不写回），落盘按原值（:1751），分享联动却用修剪集（:1813-1818），toggle 精确名匹配（:1875）。结果磁盘组名带空格→`/group/<name>` 路由、产物目录、默认分享三处口径错位，表现为"保存成功但链接 403、分享挂错名"——产物错误 + 请求被拒，且是必然触发而非竞态。
- 确切修法：`app/server.go` 保存循环改带下标迭代，校验通过后写回 `req.Groups[i].Name = trimmed`；`toggleGroupHandler` 入参名先 `TrimSpace` 再匹配（:1875 一带）。仅此一处入口，不动 `marshalGroupsBlock`（其原样落盘语义保持）。
- 长期回归断言（需要）：既有组保存测试（`app/groups_handler_test.go`）增一条——POST 组名 `" mtf "` 返回 200，断言落盘 YAML/GET 列表中组名为 `mtf` 且不含空格；toggle 用带空格名调用命中同一组。
- 风险点：无。带空格组名本就不可用（路由与目录均按原值工作），写回修剪值只会修复既有矛盾。
- 预估改动文件：`app/server.go`、`app/groups_handler_test.go`。

---

## fix-later（32）

### app-core（17）

| ID | 等级 | 理由与接线条件 |
|---|---|---|
| APPCORE-01 | P2 | 无锁整结构替换真实存在，但 round2 已证伪 fatal 机理（整结构赋值只换 map 头、`ProxyServerNameserverPolicy` 全仓只读 len/range、写方有 CAS+checking 双门）；残余为非检测期撕裂读与两处锁外直连回滚点（`server.go:1777,1910`）。触发需重载瞬间恰有 handler 读同字段，后果是概率性撕裂读而非确定性丢失；根治（`atomic.Pointer[Config]` 快照/全量 RWMutex）动 50+ 读取点、风险高于收益（§36.9 既有决议）。接线条件：下次配置子系统重构时一次改到根，届时顺带收口两处直连点并补 race 回归。 |
| APPCORE-04 | P2 | 两 goroutine 不退出（`app.go:292-311`）与 `TriggerCheck` 不判 `shuttingDown` 属实，但 CLI 单次运行靠进程退出收尸、无叠加面；关闭期误触发一轮会被 `checkAborted` 跳过落盘（:693），实际后果限于白启一轮与 GUI 反复启停的泄漏；`Run` 未 Initialize 的 nil channel 阻塞无生产调用方。接线条件：GUI 外壳反复 Initialize/Run/Shutdown 时优先处理（goroutine 改 select ctx、`TriggerCheck` 入口判 shuttingDown、`Run` 判 stopCh==nil）。 |
| APPCORE-06 | P3 | 更新 cron 注册非原子（`cron.go:128-133,150,172-175`，GeoDB 段 :191-220 同形）属实，但两重载入口被 CAS 串行，仅剩启动期与首轮轮询的数秒窗口重叠；孤儿任务需窄窗口交错，AddFunc 失败留陈旧 ID 下轮 Remove 空转无害。与 APPCORE-17 同批记账：接线条件为下次改 `cron.go` 注册路径时整段持 `updateMu` 一次完成、失败清 0 ID。 |
| APPCORE-09 | P3 | 5s drain 放行（`updater.go:335-342`）与先解锁再重启（:451-453）窗口存在，但前者需 `UpdateTo` 不理会 ctx 取消（库行为未核）、后者是 2026-12-15 死锁修复的刻意锁序且第二轮前须过 30s 探测段。接线条件：触碰更新链（APPCORE-08 同批）时顺带处理——drain 改等 done 或超时整轮放弃、重启锁序与 Windows Shutdown 的 `takeUpdateCron` 一并理顺。 |
| APPCORE-10 | P3 | `Initialize` 失败不回收 watcher/轮询、HTTP 绑定失败被吞属实，但 CLI 模式失败即退出无叠加面，"GUI 重试叠加"仓内无调用点，预探 TOCTOU 窗口窄且 CLI 预探失败即 return。潜伏。接线条件：GUI 外壳启用重复 Initialize 时（失败路径统一走幂等 `Shutdown()`、HTTP 改同步 Listen 后再 Serve）。 |
| APPCORE-11 | P3 | `SetPorts` 写盘改内存不换监听（`gui.go:142-165`）属实，仓内零生产调用、仅测试调用；`SubStorePort` 已无消费点。潜伏死代码。接线条件：仓外 GUI 真正调用 `SetPorts` 时——须走统一配置入口并实现"重启监听或明确提示重启生效"，禁止裸写全局（同 APPCORE-01 面）。 |
| APPCORE-13 | P3 | `waitGoroutinesDrain` 基线判据（`app.go:799-811`）在常驻 goroutine 偏大时可等满 30s 并推迟下次触发/pending 生效，属时长与体验问题，不落 §37.4 后果清单。接线条件：下次改 `releaseMemory` 时改斜率判据或短超时/异步 GC。 |
| APPCORE-14 | P3 | 错误吞没组四处（`SaveGroup` void 签名致日志假完成、`ExecuteCallback` 丢 error、`pruneConfigBackups` 静默、`lastErr` 覆盖）均属实，但后果为日志误导与可观测性缺口（内部失败均已记日志），属体验/可读性档。接线条件：下次改检测收尾/回调链时批量接住（`SaveGroup` 回 error 或失败降级日志、回调记 Warn、prune 记 Warn、lastErr 不覆盖）。 |
| APPCORE-15 | P3 | 迁移门控缺陷属实（`config_migrate.go:99-120` 顶层门控使组级旧键永不迁移、:151-158 子串误判致无谓写盘），但组级 `rename-node`/`keep-success-proxies` 当前无任何消费方，残留死键无运行时后果；无谓重写仅启动期、无循环。潜伏。接线条件：未来重新引入组级同名开关或下次扩迁移链时改文本扫描门控并按 `dropKeyLine` 的 changed 置 needWrite。 |
| APPCORE-16 | P3 | `useIntervalTimer` 对 `interval<=0` 无守卫、`NewTicker(0)` 可 panic 属实，但生产路径被 `clampCheckInterval`（`app.go:233,346-354`）全覆盖，当前无可达路径。潜伏纵深缺口。接线条件：任何新增"未设 interval 即调 setTimer"路径接入时，锁内先 `clampCheckInterval` 再建 ticker（一行，顺手与 APPCORE-05 同批）。 |
| APPCORE-17 | P2（对 round2 升级的修正） | TryLock 立刻 Unlock（`cron.go:202-208`）与 `installMMDBDownload` 固定 `.tmp` 名（`assets/maxmind_db_process.go:283`）属实，round2 升级所依据的"文件并发写撕裂"后果成立——**但并发前提在当前生产接线下不可构造**：全仓 `UpdateGeoLite2DB` 唯一调用点就是该每周一次的 cron 回调（`cron.go:208`），robfig 同一 job 每周仅触发一次、下载有 30s 超时与 3 次重试（分钟级），两次回调无从重叠；真正能造出双下载的是 APPCORE-06 的孤儿重复条目（同分钟双触发），那是 P3 窄窗口竞态的产物。故定 fix-later（P2 严重度保留、档位降级，理由：后果重但触发链须先命中 06）。接线条件：与 APPCORE-06 同批修 `cron.go` 时——注册整段持锁消除重复条目，并把下载整段纳入 `TryLock` 临界区（失败跳过语义不变）；同时给 `installMMDBDownload` 换唯一临时文件名（`os.CreateTemp`）使文件层对未来任何并发调用者都不撕裂。 |
| APPCORE-18 | P3 | `formatNextRunTime` 时区偏移整除截断（`app.go:332-342`，UTC+5:30 显示 UTC+5）仅影响日志可读性，纯展示。接线条件：下次改该函数格式时按 ±hh:mm 输出。 |
| APPCORE-D1 | P3 | `reloadConfigAfterSave`（`config.go:542-545`）仓内零生产调用、注释自认交接后删除，三处已改用双返回值版。潜伏陷阱（新写接口者误调即丢 pending 语义）。接线条件：下次改 `server.go` 新接口时直接删除该函数（既有源码断言测试保证无调用残留，删除安全）；在此之前勿再新增调用点。 |
| APPCORE-D2 | P3 | `GetRouter`（`app.go:321-324`）仓内零调用、直接交出内部 `*gin.Engine`；仓外 GUI 用法未知。潜伏。接线条件：仓外 GUI 确认复用路由时——保留签名但 doc 注明不得再注册鉴权外路由，或改只读接口；在此之前不升格。 |
| APPCORE-D3 | P3 | Sub-Store 已移除但三处仍写其孤儿配置（`config_migrate.go:637-640`、`config.go:139-187`、`gui.go:163`），新装配置多一条无消费键，纯误导与空转。潜伏死代码。接线条件：下次改 `config_migrate.go` 迁移链时整链删除（连同 `migrateConfigView.SubStorePort` 与模板注入行，§26 已定版移除）。 |
| APPCORE-D4 | P3 | singbox 迁移段（`config_migrate.go:160-236,383-448`）改写远程 URL 属实，但"无生产消费方"一轮引用既有审计未重 grep、round2 亦无新证据，死代码结论未坐实，证据不足。潜伏（存疑）。接线条件：下次触碰该段前先全仓重 grep `singbox-latest/extra` 消费点——确无消费则删除或改为只记录不改写，勿按已确认结论直接删。 |
| APPCORE-D5 | P3 | `BeforeExitHook` 被赋空函数（`app.go:245-246`），8s 强制退出路径的第一道清理被短路、后续注册者被覆盖；正常路径由 `Shutdown` 头部 Flush 覆盖故不丢数据。与 GLUE 信号批同源。潜伏。接线条件：改信号/关机链（APPCORE-05 同批）时——删除空赋值恢复未注册语义，或注册真实 flush 并注释二选一。 |

### app-web（15）

| ID | 等级 | 理由与接线条件 |
|---|---|---|
| APPWEB-2 | P3 | 检查时解析、拨号不复核及重定向不限（`server.go:1485-1501`、`utils/proxy.go:501-507,566-575`）机制真实，但两端点须持 api-key（管理凭据全权，§38 后订阅钥被显式拒绝），在既有全权之上的边际增益小；`checkGhProxyAvailable` 的命中判据使内网 oracle 面极窄。潜伏（纵深）。接线条件：探测端点信任模型变化（降权到脚本级凭据）或新增同型探测端点时接 `guardDialer` + 重定向目标重跑本地判据限 3 次。 |
| APPWEB-4 | P3 | `public-url` 空时 XFH/XFP 无条件采信污染订阅直链（`gateway.go:254-272,201-207`）属实，但须先持订阅凭据、且污染配置要害于"他人导入该份文件"一步（自伤为主、传播靠交文件），客户端自身拉取不带伪造头；现网隧道形态配 public-url 不走此分支。潜伏（部署形态依存）。接线条件：部署形态改为"public-url 留空 + 不可信前端"时——XFH/XFP 仅在来源命中 `trusted-proxy-ips` 时采信（与 `getClientIP` 同口径），并对 host 做字符集校验。 |
| APPWEB-5 | P3 | token 注入取行内第一个 URL 而非 marker 开头的 URL（`gateway.go:220-248`，注释保证未兑现）逻辑缺口真实，但要求盘上模板存在"第三方 URL 在前、marker 在后"的特定行形——正常内置预设不触发，需 custom/手工放入 `output/` 的不受控模板且客户端真实拉第三方 provider。潜伏。接线条件：下次改 `gateway.go` 注入逻辑时加一行断言（`HasPrefix(rawURL, marker)` 不满足保留原行），与注释保证对齐——零行为风险，顺手可做，但不单独立项。 |
| APPWEB-6 | P3 | 会话写接口无 Origin/Referer 校验、同站子域可发 text/plain 简单请求，靠 `SameSite=Lax` 兜底——依赖"攻击者可控同站子域"这一非默认部署前提，跨站主场景已覆盖。潜伏。接线条件：部署在多子域同站形态时——会话认证 POST 统一校验 Origin（有则同源、无则要求自定义头）；脚本走 api-key 头不受影响。 |
| APPWEB-7 | P3 | 四处文件出口路径校验均词法判定、无 `EvalSymlinks`（`app/` 内 grep 零命中），`share_handler.go:429` 残留 HasPrefix 前缀判据（当前因白名单不可利用）。利用需对 `output/` 的本地写原语造符号链接。潜伏。接线条件：`output/` 变为共享卷/多写者形态时——读前对目标 `EvalSymlinks` 后再 Rel 判界，:429 同步换 Rel 判据。 |
| APPWEB-8 | P3 | `RegisterGroupRoutes` 对 nil 中间件 fail-open（`gateway.go:115-119`）属实，但唯一生产调用点正确（`server.go:203`），仅测试装配传 nil。潜伏。接线条件：新增该函数调用点时——删除参数（函数内固定 `UnifiedAuthMiddleware()`）或 nil 时以 503 中间件拒绝并 panic。 |
| APPWEB-9 | P3 | `/sub/` 与 `/more/` 两目录无文件白名单（`share_utils.go:392,400-424,429-470`），与其余三出口白名单原则不一致；"放什么分享什么"是该两目录既有设计语义，触发取决于运维误放文件。潜伏。接线条件：两目录开始被当通用文件分享用、或收紧对外出口清单时——补与 `shareAllowedFiles` 同口径白名单并同步列表页过滤。 |
| APPWEB-10 | P3 | 多处错误响应原样回显 `err.Error()`/用户 URL（`server.go:817,1030,1469,1567,1669,1711-1712,1821` 等），only preview 已脱敏——但均在鉴权组内、回显对象多为调用者自身输入，无未授权泄漏面，后果仅口径不一致与转述排障时的凭据卫生，属可读性档。接线条件：下次改任一被点名 handler 时抽 `redactErrText` 共用（现 preview 实现上提），内部错误只回通用文案。 |
| APPWEB-11 | P3 | 敏感键清单人工维护（`server.go:847-863`，注释自认历史漏登 7+ 键）、无反射防漂移测试——本轮所列键判断齐全，问题在未来新增凭据字段忘记登记时经 `/api/config` 明文下发。潜伏（未来条件）。接线条件：下次新增任何凭据类配置字段时必须同步登记——届时一并补反射测试（枚举 config yaml 标签含 `password\|token\|secret\|access\|api-key` 者必在清单或显式豁免）。 |
| APPWEB-12 | P3 | 访问日志路径未净化换行可伪造日志行（`server.go:409-424`），匿名可达——但影响止于日志完整性/取证可信度，不落 §37.4 后果清单，属可读性档。接线条件：下次改访问日志中间件时路径写日志前把控制字符替换为 `\xNN` 或 `?`。 |
| APPWEB-13 | P3 | 多处 `GlobalConfig` 裸解引用无 nil 守卫（`server.go:1585-1586`、`gateway.go:270`、`sub_info.go:154,160` 等），生产装配先加载后监听不触发，仅测试/早期装配可达（gin Recovery 兜 500）。潜伏。接线条件：测试装配方式或启动顺序变化时——各 handler 入口统一 nil→503（对齐 `export_api.go:37-40` 既有守卫）。 |
| APPWEB-15 | P3 | `/sub-info` 匿名注册暴露流量/时间元信息、归零窗口每次请求整报告读盘（`sub_info.go:34-46,202-224`）；信息对订阅客户端显示属设计需要，放大受报告文件大小约束，定级 P3 恰当。潜伏（性能/暴露面边际）。接线条件：报告文件变大或该端点被高频扫描时——兜底读加 30~60s TTL 缓存、`Cache-Control: no-store`，长期把信息头只发在需凭据出口。 |
| APPWEB-16 | P3 | 初始用户名仅 16 位熵、管理员密码下限 8 位、管理/订阅凭据在线猜测无节流（`auth.go:154-160,359-376`、`server.go:719-766`、`gateway.go:63-107`）数值属实，但用户名在验会话后才下发、非真实防线；59/95bit 凭据在线爆破不可行，缺的只是纵深退避。APPWEB-1 修复后猜测恢复可见，剩余风险为卫生级。潜伏。接线条件：凭据长度/下限策略再改时——失败尝试按 `getClientIP` 加与登录同款窗口、`MinPasswordLength` 提到 12、初始用户名熵提到 4 字节。 |
| APPWEB-17 | P3 | 死常量 `defaultAPIKeyLiteral`（`server.go:52-55`，全仓零消费）与 `maskSecret` 保留首尾各 2 位（>12 字符）属实，纯代码卫生/日志掩码尺度，无运行时后果。风格档。接线条件：下次改 `server.go` 常量与启动日志时顺手删常量、`maskSecret` 阈值提到 20（自动凭据皆 ≤16 → 全掩）。 |
| APPWEB-19 | P4 | `ShareStore` 全局单例懒加载无锁判空赋值（`share_store.go:81-89`）属实，但生产装配在监听前由初始化路径单线程建立首实例（`app.go:203`），handler 并发首调窗口不可构造，仅测试装配直赋单例。潜伏记账。接线条件：启动装配顺序变化（实例改懒加载且监听先行）或测试需要并发首调时——改 `sync.Once`/`atomic.Pointer`。 |

---

## drop（1）

### APPWEB-18 [refuted] 脱敏还原按序配对错位改写

- 机制在文本函数层面存在（`server.go:906-937` 按序配对、`:940-959` 收集），但**消费方缺失、触发后零运行时后果**，与上一轮 verify1/verify2 对同一机制的 drop 结论同因：
  1. `config.GroupConfig` 内 grep `share-password` 与全部敏感键均零命中——多组各自的组级敏感键在 typed schema 中不存在，goccy 解析后即丢弃，错配只改写解析即丢的未知键文本；
  2. 真实敏感键均为全局单例（`config/config.go:235,246,247` 一类），正常 UI 文本编辑链路（`updateConfig` 整份文本写回）不会产生第二处同名合法条目，可构造形态仅剩手工 duplicate-key 畸形配置，而 duplicate-key 在 YAML 本就是 last-wins 歧义；
  3. 被"错配改写"的对象只剩未知键文本，无任何运行行为改变其值。
- 防重复上报要点：再报此条须先证明 `GroupConfig` 存在组级敏感字段（typed schema 新增），或证明同一敏感键可合法出现多次且各有独立运行时消费——两者在当前代码下均不成立。round2 verdict=refuted，按口径一律 drop。

---

## 账目

| 档 | 条数 | 明细 |
|---|---|---|
| fix-now | 9 | APPCORE-02（P1）、APPCORE-03（P2，随 02）、APPCORE-05（P2）、APPCORE-07（P2）、APPCORE-08（P2）、APPCORE-12（P2）、APPWEB-1（P2）、APPWEB-3（P2）、APPWEB-14（P3） |
| fix-later | 32 | app-core 17（01,04,06,09,10,11,13,14,15,16,17,18,D1,D2,D3,D4,D5）+ app-web 15（2,4,5,6,7,8,9,10,11,12,13,15,16,17,19） |
| drop | 1 | APPWEB-18（refuted） |
| 合计 | 42 | 与 round1 编号条数一致 |

与 round2 的分歧仅三处，均已在条目写明：APPCORE-17 由"升级 P2"改为 fix-later（后果成立、并发前提当前不可构造、与 06 同批）；APPCORE-03 由单独 P2 升为随 02 同批 fix-now（路径统一后陈旧文件由概率问题变确定性陷阱）；APPCORE-01/04 维持 P2 但定 fix-later（后果为概率性撕裂读/泄漏，不落确定性 §37.4 后果面，且根治面过大）。

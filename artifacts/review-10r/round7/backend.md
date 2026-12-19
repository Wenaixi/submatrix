# R7 二次核实 · backend（app NEW-1..4 + check NEW-1..4，只核实不修）

- 范围：[round6/app.md](</D:/newC/work/submatrix/artifacts/review-10r/round6/app.md>) NEW-1..NEW-4 与 [round6/check.md](</D:/newC/work/submatrix/artifacts/review-10r/round6/check.md>) NEW-1..NEW-4，逐项亲自读原文代码 + grep 调用图核实。未改源码、未跑真实外网端点（PLATFORM-1/6 的待核项本身即「仓内无真实端点证据」，以代码/测试/注释为证据面）。
- 统计：**confirmed 6 · refuted 0 · downgrade 2**。P1 清单：**无**（建议升 P1 的只有 PLATFORM-6 实测失败时，见 check NEW-4）。

---

## app 区

### app NEW-1 `share_throttle.release` 无调用方、pending 永久挂住 — verdict=confirmed，严重度 P3（潜伏，与 R6 同级）

- 证据（定义+零生产调用）：`release` 定义在 [app/share_throttle.go:113-124](</D:/newC/work/submatrix/app/share_throttle.go:113>)；全仓 grep `.release(` 生产命中仅登录桶 [app/auth_api.go:47](</D:/newC/work/submatrix/app/auth_api.go:47>)、:55、:380 三处（`login_throttle.release`，定义 [app/login_throttle.go:160](</D:/newC/work/submatrix/app/login_throttle.go:160>)）；分享桶本身只有测试直调（`app/fixes_appweb_regression_test.go:74` 测试自建桶），[app/share_utils.go](</D:/newC/work/submatrix/app/share_utils.go>) 两 handler 内 `globalShareThrottle` 调用只有 allow/fail/success（:256/:276/:286 与 :331/:341/:368），无 release。
- 证据（现行路径恰好全结算，无现行泄漏）：POST 路径 allow（share_utils.go:256）后，错密/空码走 fail（:275-276）、对码走 success（:286），之间无其他 return；URL 路径 allow 仅在 `inputCode!="" && !hasCookie` 时预占（:330-331），对码 success（:341）、错码 fail（:367-368）、已持 Cookie 时根本没有预占（:345-346），下游 return（:415/:428/:441）都在结算之后。故 R6「现行无实际泄漏、新增早退才泄漏」属实。
- 证据（泄漏后不可回收）：预占在 [app/share_throttle.go:74](</D:/newC/work/submatrix/app/share_throttle.go:74>) `pending++`；窗口过期分支（:52-60）`expired && pending==0` 才整删，否则只清 failures/blockedUntil 保留 pending；`gcLocked`（:134）删除条件要求 `pending==0`。精度补正：泄漏未饱和（pending<5）时一次成功 `success`（:126-130 整删）可自愈；泄漏到 5 时 `failures+pending>=5`（:71）永久挡在 allow 外、成功永远进不来，只能靠整删外的路径——即「饱和后永久假性限流」成立，未饱和只是计数污染。
- 严重度建议：P3 潜伏维持。不是现行失效，加新早退出口（如校验前 return）前必须补 release 或在 allow 后统一 defer 结算。

### app NEW-2 `app.go:429` 裸 `c.Stop()` 与关闭预算两段独立 — verdict=confirmed，严重度 P3（与 R6 同级）

- 证据（裸 Stop 残留）：[app/app.go:429](</D:/newC/work/submatrix/app/app.go:429>) `setTimer` cron 解析失败分支确为裸 `c.Stop()`；全文件 `.Stop()` grep：cron 真停路径已全走 `stopCronAndWait`（:280/:283/:403/:903/:906，定义 :958-968 等 `<-ctx.Done()`），仅此一处裸留。无害性属实：该 cron 刚 `cron.New`+`AddFunc` 失败（:425-428）、尚未 `Start`（Start 在 `setCron` :438），无在跑 job，两说都对——属「全部裸 Stop 替换」的漏网，记账级。
- 证据（预算口径）：注释 [app/app.go:909-912](</D:/newC/work/submatrix/app/app.go:909>) 与助手注释 :971 均称「与 HTTP 关闭共用一个总预算 deadline（5s）」；代码 `shutdownDeadline = now+5s`（:913）只喂 `waitCheckingIdle`（:914），HTTP 关闭另起独立 `context.WithTimeout(5s)`（:923），两段预算独立、最坏叠加约 10s（另加 :948 的 500ms Sleep 与两段 `stopCronAndWait` 各 5s 上界，见下）。注释与代码不符属实。
- 精度补正：R6「最坏约 10s」只算两段 5s；把 stopCronAndWait 两段（都有 5s 有界等待，:903/:906）也算上，理论上界更高，但正常路径 job 立即退出、不消耗预算。体验风险（SIGTERM 后编排器宽限期被吃）成立，不丢数据、不挂死。
- 严重度建议：P3 维持。修法二选一：HTTP 关闭改用 `WithDeadline(shutdownDeadline)`，或改注释为「两段各 5s 独立预算」。

### app NEW-3 APPCORE-08 `directTransport` 死代码名实不符 — verdict=confirmed，严重度 P3（与 R6 同级）

- 证据：[app/updater.go:77-79](</D:/newC/work/submatrix/app/updater.go:77>) `newDirectGitHubClient` 体仅 `return newGitHubClient(useToken)`，与 [app/updater.go:88-97](</D:/newC/work/submatrix/app/updater.go:88>) `newGitHubClient` 完全等价（同一 `selfupdate.NewGitHubSource(cfg)`、同一 token 逻辑）；[app/updater.go:83-85](</D:/newC/work/submatrix/app/updater.go:83>) `directTransport()` 返回 `Proxy=nil` 的 Transport，全仓 grep `directTransport()` 除定义与两份报告外零生产/零测试调用。探测调用点 [app/updater.go:394](</D:/newC/work/submatrix/app/updater.go:394>) 走的正是这个等价封装，注释 :71-76 与 :386-388 自认「库内部默认 client 仍可能读 env」。
- 判定边界：决策「探测不改全局 env」半边已达成（无 token 分支 Unset 已删，仅策略段 :314 一处 Unset 且成段恢复）；「探测独立 Transport 直连」未达成属实。危害止于「宿主 env 代理失效时探测失败」，不毁 env，远小于原条。
- 严重度建议：P3 维持（死代码+名实差；若只按死代码论可 P4，但 `direct` 命名会误导维护者以为已直连，故不降）。

### app NEW-4 交接注释过期诱导死锁顺序 — verdict=confirmed，严重度 P3（可读性，与 R6 同级）

- 证据（三处旧注 vs 新行为）：
  1. [app/monitor/memory.go:138-141](</D:/newC/work/submatrix/app/monitor/memory.go:138>) 旧注称「必须等它写就绪文件（监听已就绪）后才退」，与新语义（先就绪、后重试绑端口 40s）矛盾；现行等待本体在 :255-256 用 `readyPathFunc(0)` 固定路径、:245-249 新注已写对。
  2. [app/monitor/memory.go:165-169](</D:/newC/work/submatrix/app/monitor/memory.go:165>) 旧注仍描述 pid 路径 `ready-<pid>.txt`「等该文件出现才退」，但等待端已不用 pid 路径（:256），pid 分支仅 `defaultReadyPath` 保留排查。
  3. [app/monitor/memory.go:227-228](</D:/newC/work/submatrix/app/monitor/memory.go:227>) `MarkReady` 注称「新进程在监听真正开始后调用（见 server.go ListenAndServe 成功路径）」，实际唯一调用点 [app/server.go:252](</D:/newC/work/submatrix/app/server.go:252>) 在 `net.Listen` 重试循环（:255-266）**之前**，且其上方注释（:246-251）明示「等绑成功才写就绪是死锁」。
- 危害链属实但为未来时：若维护者按 :227-228 把 MarkReady「优化」回绑成功后写，就绪文件永不出现到旧进程退出、端口永不释放，复活 APPCORE-02 死锁。当前运行行为无错。
- 严重度建议：P3 维持（纯注释、零运行影响；下次改该文件时顺手对齐三处注释放）。

---

## check 区

### check NEW-1 `proxy/group_fetch.go` 入口未清洗伪造 `_state/skipped` — verdict=downgrade，严重度 P3 潜伏 fix-later（事实确认，但非本轮新增、非现行可达）

- 证据（入口确实不清洗）：远程路 [proxy/group_fetch.go:272-276](</D:/newC/work/submatrix/proxy/group_fetch.go:272>) 与本地路 :343-347 只在 `MatchesProtocol(typ)` 命中时**写入** `skipped/_state/_state_reason`，未命中不 delete；`proxy/parse` 内 grep `_state` 零命中（NormalizeNode 不剥）；`FetchGroupProxies`（:193）直接返回仍带上游伪造三键。
- 证据（现行检测路不可绕过）：全仓 `FetchGroupProxies(` 生产调用仅 [check/check.go:364](</D:/newC/work/submatrix/check/check.go:364>) 一处，结果必经 `distributeJobs` 总闸 [check/check.go:813](</D:/newC/work/submatrix/check/check.go:813>) `sanitizeInboundState`（:1317-1326 无条件 delete 三键、命中才重写）在三条放行路（协议直通 :832、免检直通 :841、测活入队）之前执行；另一生产消费 `ProbeGroupSources`（[app/group_preview_api.go:72](</D:/newC/work/submatrix/app/group_preview_api.go:72>) 调用，定义 proxy/group_fetch.go:55-95）只回 `len(nodes)` 计数，不返回节点 map，伪造键在此无可见面。
- 与 R5 的关系（本项关键订正）：此缺口 **R5 已完整登记为 fix-later**——[round5/integration.md:62](</D:/newC/work/submatrix/artifacts/review-10r/round5/integration.md:62>)「仍记账未修」+ :65-77 §4 裁定建议（结论「当前无生产消费方能看到伪造键，总闸方案在现调用图下闭环」，建议 R8 在 proxy 两路汇合点补 3 行 delete 并同批对齐口径）。R6 以 NEW-1 重新登记，事实无新增，属 carry-over 而非新发现；severity 不得按 CHECK-01a 原 P1 计（原 P1 后果「伪造直通落盘」已被总闸在生产路上挡住）。
- 严重度建议：**降为 P3 潜伏 fix-later**（堵未来直调方/预检回传节点明细的防御纵深位，与 R5 建议同一排期；新增生产直调方时必须同批补清洗）。

### check NEW-2 CHECK-04 失败分支无用例 — verdict=confirmed，严重度 P3（测试缺口，与 R6 口径一致）

- 证据：真实查询失败分支在 [check/check.go:2489-2492](</D:/newC/work/submatrix/check/check.go:2489>)（`err!=nil || country=="" → locQueryFailed` 并 Warn 放行）；唯一用例 `TestR4CheckJobLocationThreeState`（[check/r4_fix_now_test.go:31-54](</D:/newC/work/submatrix/check/r4_fix_now_test.go:31>)）四态全是经 `checkJobLocationSafe` 注入桩 fn 返回枚举值（含 panic 桩），从不以 `fn=nil` 走真实 `checkJobLocation`，grep `checkJobLocation(` 仅定义（:2473）与 Safe 的 nil 分发（:1359）两处，无测试触达 :2490-2492。消费方口径读码属实：仅 `locNotAllowed` 写 `_state=skipped`+原因（[check/check.go:994-1003](</D:/newC/work/submatrix/check/check.go:994>)），`locQueryFailed` 落空放行（:1008 注）。
- 补正：这唯一调用点上「查询失败放行后计 Unknown 一次」的不变式，R6 是靠临时探针在 `applyNodeToStats` 层验的（check.md:56-58），仓内无回归锁定；删掉 :2490 分支（如改判失败）现有桩测试仍绿——缺口为真。
- 严重度建议：P3 测试缺口。补桩 `GetProxyCountry` 报错/空串用例断言三态=查询失败且消费方不写 `_state`，并锁 `sum(geography)==alive_count`（Unknown 一次）。

### check NEW-3 PLATFORM-1 仍合成样本 — verdict=downgrade，严重度 P4 证据缺口（事实确认，严重度下调）

- 证据（全为合成 httptest 回放）：`{"cookie_consent_required":false}` 等四形态在 [check/platform/r4_fix_now_test.go:20-23](</D:/newC/work/submatrix/check/platform/r4_fix_now_test.go:20>) 与 [check/platform/regression_test.go:215-216](</D:/newC/work/submatrix/check/platform/regression_test.go:215>) 均为手写字面量经 `httptest.NewServer` 回放；`{"status":"normal"}` 在 r4_fix_now_test.go:38 与 regression_test.go:181；仓内 grep HAR/实测抓取样本零命中，无脱敏真实响应进回归。推测形态面属实：`clientServerStatusSupported`（[check/platform/openai.go:155-187](</D:/newC/work/submatrix/check/platform/openai.go:155>)）的阻断键表（:162）与 `supported/available=true` 兼容分支（:178-185）无实测样本支撑，`status` 白名单含 `"normal"`（:172）。
- 下调理由：两端均 fail-closed（cookies 缺键/非 bool → false，openai.go:197-201 一带；client 无正向证据 → false，:186）；真实形态若不合预期，后果是 GPT 标签漏报（假阴性）、不是假解锁，不产生错误产物。合同已真对齐（真路径 openai.go:25-26、状态码闸 :78/:125），缺的只是实证强度。
- 严重度建议：**降为 P4**（证据缺口：在可达网络补两条脱敏实测样本替换合成样本；在此之前维持 partial 记账，不进修复队列）。

### check NEW-4 PLATFORM-6 X bearer 未真实复测 — verdict=confirmed，严重度 P2（证据+失效无告警；真实端点实测失败即升 P1）

- 证据（代码形态）：`xBearer` 在 [check/platform/x.go:13](</D:/newC/work/submatrix/check/platform/x.go:13>) 已写入，[x.go:29](</D:/newC/work/submatrix/check/platform/x.go:29>) POST + :36 `Authorization: Bearer`，2xx 仍须非空 `guest_token`（:45-56）、429/5xx 带 `ErrRetryableStatus`（:58-60）；但 :61-62 其余 4xx（含轮换后 403）确定性 `(false, nil)`，全文件无日志/告警。
- 证据（无真实复测、无来源留痕）：注释 [x.go:11-12](</D:/newC/work/submatrix/check/platform/x.go:11>) 只写「来源：X web 前端 bundle」，无抓取日期、无 bundle 版本、无 HAR 落点；仓内用例仅 [check/platform/r4_fix_now_test.go:66-95](</D:/newC/work/submatrix/check/platform/r4_fix_now_test.go:66>) `TestR4CheckXPostBearer` 的 httptest 替身（断言方法/头/403 口径），只能证请求形态、不能证该 bearer 在真实 `guest/activate.json` 换到 token；round4 自认未做真实网络复测（round4/check.md:37）、decision 要求修复时取真实值+注释来源与轮换形态+修复后可达网络复测一次——三项均无仓内证据。
- 严重度建议：**P2**。理由：较原 P1（GET 无 bearer 在真实端点必然 403、恒假已证）已前进到「形态对齐、值高度疑似为公开老 bearer，但仓内零实证」；当前风险是「绿替身测试给已修错觉 + 轮换时全体静默 false 无线索」。处置 well-defined：在可达网络用当前 bearer 打一次真实端点留证（200+guest_token 或明确 403+响应头），来源/日期/失效判据写进 x.go 注释；若实测失败，立即升 P1 并更新 bearer。

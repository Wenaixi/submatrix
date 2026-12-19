# R6 对抗复审：R4 测试质量（只审不修）

- 范围：`git diff HEAD` 中全部 `*_test.go` 与 `frontend/scripts/check-naming-preview.mjs`（含未跟踪的 R4 新测试文件 8 个，739 行）；外加被点名的历史假绿文件 `check/decay_test.go`、`utils/notify_test.go`、`app/share_store_test.go`。
- 方法：逐条读断言 → 对实现 → 问「把实现改坏，这条会不会变红」；并实跑相关用例取证（`go test` 指定 `-run`：proxy/parse、utils、save、check、check/platform 均为 PASS；`node frontend/scripts/check-naming-preview.mjs` 输出「通过 59 项，失败 0 项」）。未改任何源码，未 commit。
- 统计：抽查 **20 条**（下表 1–20）；假绿 **5 条**（TEST-1～TEST-5）；另有 3 处弱断言/死断言单列，不计入假绿。

## 逐条结论（抽查 20 条）

| # | 被测条目 | 结论 | 证据（文件:行） |
|---|---|---|---|
| 1 | `TestR4StopCronAndWaitBounded`（APPCORE-05） | 能红 | 阻塞 job + `stopCronAndWait(c,300ms)` 后断言 elapsed ≤2s（`app/fixes_r4_appcore_test.go:20-36`）。实现改成无限等待会挂死该测试（go test 超时红）。弱点：靠 sleep 1300ms 等 job 启动，调度极慢时可能假红，非假绿。 |
| 2 | `TestR4WaitCheckingIdle`（APPCORE-05） | 能红 | 双向断言：落空后返回 true 且耗时 ≥50ms、永不落空返回 false 且耗时在预算附近（:39-62）。提前返回/永不返回都会红。 |
| 3 | `TestR4ReloadFailureRollsBackMtime`（APPCORE-07） | 能红（强） | 写非法 YAML + 未来 mtime → 断言重载失败、mtime 未被消费、`pendingReload` 已置位 → 换合法内容复调断言成功（:65-103）。把回滚删掉第二段必红。走真实 `reloadByModTimeInner`，非复刻逻辑。 |
| 4 | `TestR4ProxyEnvSnapshotRestoreRoundTrip`（APPCORE-08） | 能红 | 8 键含「未设置」态往返，断言已设置值还原、未设置键不凭空出现（:106-136）。 |
| 5 | `TestR4DetectDoesNotClearProxyEnv`（APPCORE-08） | 能红 | 已取消 ctx + 无 token 分支（旧实现的清 env 点）调真实 `detectLatestReleaseCtx`，断言两键不变（:139-176）；实现 `app/updater.go:386-391` 已删该分支。注：GlobalConfig 为 nil 时跳过置空（:160），但那种情况下 token 本就为空，断言仍成立。 |
| 6 | `TestR4TryUpdateOnceRestoresProxyEnv`（APPCORE-08） | **假绿 TEST-4** | 前半只测 `Snapshot/Unset/Restore` 助手往返（与 #4 重复），后半是 `strings.Contains(updater.go, "defer utils.RestoreProxyEnv(snap)")` 源码字符串锚点（:181-200）。`snap` 改到清除 env 之后再拍、或 defer 落进永假分支，字符串仍在照样绿。测的是助手+源码文本，不是 `tryUpdateOnce` 行为（作者注释 :178-180 自认构造不出非空 Release）。 |
| 7 | `TestR4DeferRecoverCheck`（APPCORE-12） | 能红 | 真 panic 进助手，断言 checking 复位 + released 置位；正常路径断言两者不动（fixes_r4_appcore_test.go 尾段）。把 recover 删掉首段必红。 |
| 8 | `TestR4RecoverInCheckEntries`（APPCORE-12） | 弱（不单独编号） | 纯源码计数：`deferRecoverCheck(app, &released)` ≥2 次、`recover()` ≥1 次（app.go 全文）。单独看，调用点改成死代码仍绿；靠 #7 行为测试兜底才成立。 |
| 9 | `TestSubVerifyThrottleLocksAfterFiveFails`（APPWEB-3） | 能红（强） | 真实 gin handler：5 次错密均 302 → 第 6 次正确密码断言 429 且**不种 Cookie**（`app/fixes_r4_appweb_test.go:32-69`）。删限流分支第 6 次必变 302/种 Cookie 而红。 |
| 10 | `TestSubVerifyThrottleCooldownExpires` / `TestUpdateConfigRejectsShortSharePassword` | 能红 | 前者可注入时钟断言冷却前后 `allow`（:71-90）；后者走真实 `updateConfig` 断言短密码 400 且文案点名字段（:92-102）。附带核对：`app/config_scheme_test.go` 的 162 行全红全绿是行尾噪音，`--ignore-all-space` 仅 1 行真实改动（`share-password: 'pw'`→`'pw-123456789'`），正是为适配这条新强度校验，**无旧断言被删**。 |
| 11 | `TestSaveGroupsTrimsNameAndToggleTrims`（APPWEB-14） | 大体能红（弱半边） | save 半边查落盘内容不含带空格形态（:128-131），能红；toggle 半边只断言 200（:138-140）——因未命中组返回 404（`app/server.go` toggle `notfound` 分支），200 确实证明 TrimSpace 后命中了，但**未断言落盘 `enabled:false` 已翻转**，翻转写错值不会被抓。 |
| 12 | `TestR4SanitizeInboundStateStripsForged`（CHECK-01a） | 能红 | 伪造 `skipped/_state/_state_reason` 三键断言全剥离，再断言本程序过滤写回（`check/r4_fix_now_test.go:16-28`）。删剥离逻辑首段必红。 |
| 13 | `TestR4CheckJobLocationThreeState`（CHECK-04） | **假绿 TEST-3** | 注入的 `fn` 自己返回什么 verdict 就断言什么（:31-54），只证明了 `checkJobLocationSafe` 的透传 + panic 隔离（`check/check.go:1349-1360`），**真实判定函数 `checkJobLocation`（三态映射本身）零覆盖**：把真实判定改成恒 `locPass` 本测试仍全绿。命名「ThreeState」与被测对象不对应。仅 panic 子断言能红。 |
| 14 | `TestR4EmptyBlockNameFallback`（CHECK-05） | 弱断言 | `fallbackEmptyName` 两分支、`RenameDuplicateNodes` 空名/重名不变式都是精确断言，能红；但首断言只要求「去掉占位符后非空」（:62-64），注释称应回退原始名，实现若回退组名 "g1" 也会绿——期望值没钉死。 |
| 15 | `TestR4SetupMihomoDNSKeepsSystemResolver`（CHECK-06） | **部分假绿 TEST-5** | 自定义 DNS 半边能红：带非法 nameserver 调真实 `SetupMihomoDNS()`，旧实现在 `check/mihomo.go` diff 中确有 `resolver.SystemResolver = …` 覆盖行，身份断言会红。但「DefaultResolver 应非 nil」（`check/r4_mihomo_dns_test.go:32-34`）未先把 DefaultResolver 置 nil 就调用：整个函数改成 no-op、且初始 DefaultResolver 非 nil 时照样绿——「本函数设置了 DefaultResolver」未被验证。 |
| 16 | `TestR4OpenAICookiesRealShape`（PLATFORM-1） | 能红 | httptest 真服务回四种 body 喂真实 `CheckCookies`，含正/负对照（:14-37）；`status:"normal"` 正向证据与 `openaiClientURL` 真路径常量锁定（:38-43）。改回旧子串匹配会红。 |
| 17 | `TestR4GeminiUnknownIsNoConclusion`（PLATFORM-5） | 能红（强） | 未知码/空码断言空结论，**同时**断言 CN=Blocked、US=Normal 带 Region（:47-63），恒空桩与恒解锁桩都会红；实跑 PASS。 |
| 18 | `TestR4CheckXPostBearer`（PLATFORM-6） | 能红（尾部死断言） | 服务端捕获 method/Authorization 断言 POST+Bearer、403 确定性口径（`check/platform/r4_fix_now_test.go:66-91`），实跑 PASS。但 :92-94 的 `errors.Is(err, error(nil))` 在 :89 已断言 err 为 nil 之后恒真、不可达红——死断言，不构成整测假绿。 |
| 19 | `TestEnsureSchemeNoDNS` / `TestLoopbackLiteralNoDNS` / `TestWarpURLPublicGitHubStillWarped`（PROXY-2） | 能红（计时维度弱） | bool/结果断言能红：`.invalid` 对旧 `IsLocalURL` 会保守回 true（`utils/proxy.go:76` 注释口径），新纯文本判定必须 false，结果断言抓得住（`proxy/parse/url_utils_r4_test.go:10-26`、`utils/loopback_literal_r4_test.go:12-57`，实跑均 PASS）。但「零 DNS」靠 `elapsed > 2s` 计时代理断言：快速 NXDOMAIN 环境下旧路径也可能 <2s，该维度可假绿、亦可慢网假红；未在断网下证明。 |
| 20 | `check-naming-preview.mjs` 十四「sampleTags fromProbe」 | 能红 | 脚本真 import `namingPreviewCore.js`；期望由 `[true,true]` 改为 `[false,false]` 与实现三处 `fromProbe.push(false)`（namingPreviewCore.js:139/147/155）及注释「示例值不得假装来自探测」双侧对应，改回 true 必红；实跑 59 项全过。属实现语义变更后的期望同步，非放水。 |

## 假绿清单（TEST-N）

### TEST-1【最严重，R4 新增】`save/template_loopback_r4_test.go:12-32` `TestTemplateBranchLoopbackLiteralOnly`
命名与注释声称回归 SAVE-10「`fetchMihomoTemplate` 本地分支判据」，实际通篇只调 `utils.IsLoopbackLiteralURL` 断言真/假（:19、:28），**从未调用 `save` 包的分支函数**——分支点在 `save/save.go:89` `if utils.IsLoopbackLiteralURL(source)`。把 `save.go:89` 改回旧 `utils.IsLocalURL(source)`，本测试仍全绿（utils 纯函数没坏）。且与 `utils/loopback_literal_r4_test.go` 的回环/公网用例集几乎重复，等于同一纯函数被测两遍、真实分支零覆盖。这是 R4 新增测试里最典型的假绿：标题对得上条目，断言对错了对象。

### TEST-2【历史存量，R4 未修】`utils/notify_test.go:43-61` 三条零断言
`TestBroadcastNotify`、`TestSendNotifyCheckResult`、`TestSendNotifyDetectLatestRelease` 体内只有调用、无任何 `t.Fatal/Error` 断言，注释自认「验证函数能正常执行」。且 `withTestConfig` 填入空 `TestURLs`，`broadcastNotify` 走异步 goroutine（`utils/notify.go:390-392`）内部在 `RecipientURL` 为空时早退（:399-402）——改坏文案拼装、改成静默丢弃、甚至改成 no-op，三条都绿。对比同文件 `TestNotify` 有门控 Skip（:26-28）是诚实的跳过，不计假绿；R4 在此文件只新增了有断言的脱敏测试，未动这三条。

### TEST-3 `check/r4_fix_now_test.go:31-54`（见 #13）
注入 fn 自证三态，真实判定 `checkJobLocation` 零覆盖。

### TEST-4 `app/fixes_r4_appcore_test.go:181-200`（见 #6）
助手往返自证 + 源码字符串锚点，`tryUpdateOnce` 行为未测。

### TEST-5 `check/r4_mihomo_dns_test.go:32-34`（见 #15）
DefaultResolver 非 nil 断言未先置 nil，未排除 no-op 实现。

## 历史教训复核
- **decay 式打印充数**：已修复。`check/decay_test.go` 现为 `checkDecayInvariants` 真断言 f(0)=base、上/下界、单调、逼近区间，`TestLogDecayConcreteValues` 钉具体取值区间；文件头注释明确记录旧伪测试形态。R4 diff 无新增打印充数（全测试 diff 内无新增 `t.Log/fmt.Print` 断言位）。
- **构造不存在文件假通过**：`TestShareExpiry`（`app/share_store_test.go:250` 起）已补强——用全局 store 指向、构造真过期分享、经真实 `serveShareFile` 断言 403 且文案为「已过期」以区别于文件不存在分支，能红。R4 对该文件的 diff 仅为 Toggle/Delete 的 `(bool,error)` 签名适配与尾行换行，无断言删除。
- **删旧断言审计**：`assets/asn_db_test.go`（84 行）整文件删除不构成掩盖回归——被测的 `LookupASN`/`resolveASNPath` 与 `assets/asn_db_process.go` 已随本地 ASN 降级路径一并删除（`proxy/isp_resolve.go:14` 注释口径），替代覆盖为 `assets/mmdb_family_test.go`（DatabaseType 族匹配）、`assets/maxmind_install_test.go` 新增 65 行、`proxy/isp_quality_test.go:215` 的 local 模式空串断言。其余测试 diff 的删除行（dangerous scheme、toggle 签名等）均有对应新增行；`app/config_scheme_test.go` 的大面积红绿仅行尾噪音（见 #10）。

## 汇总
抽查 20 条：能红 12、弱断言/死断言 3 条（#8/#14/#19 计时维度，另 #11 半边弱、#18 尾部死断言）、假绿 5 条（TEST-1～TEST-5，其中 TEST-1 为 R4 新增且命名与被测对象错位，最严重）。R4 本轮新增测试整体质量明显高于历史存量（decay/share_expiry 均已修复），但 TEST-1/3/4 三条「测了个邻近对象」的假绿说明新增回归仍存在对着替身/源码文本断言的倾向。

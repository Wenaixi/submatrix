# R7 二次核实：TEST-1~5 假绿 + HYG-01/02 行尾污染（只核实不修）

- 基线：HEAD=`22ec1b5`（亲跑 `git rev-parse --short HEAD` 确认）。工作目录 `D:\newC\work\submatrix`。
- 方法：TEST 类逐条读测试原文→读被测实现与调用链→构造“改回旧/错误形态”探针（推理+调用链证据，未改源码文件）；HYG 类亲跑 `git show HEAD:<path> | grep -c $'\r'` 与工作区 `grep -c $'\r'` 比对，并核 round4 原文声称。
- 判定口径：`confirmed`=原指控成立（改坏实现测试仍绿）；`refuted`=原指控不成立；`downgrade`=事实成立但严重度/范围应下调。

## TEST 类逐项复核

### TEST-1 `save/template_loopback_r4_test.go:12-32` TestTemplateBranchLoopbackLiteralOnly — verdict=confirmed（最严重）

- 证据：全文件只调 `utils.IsLoopbackLiteralURL`（:19、:28）断言真/假，从未调用 `save` 包任何函数；真实分支点在 `save/save.go:89` `if utils.IsLoopbackLiteralURL(source)`（已亲读 save.go:53-100，确认本地分支→readLocalMihomoTemplate→本地文件、非本地→fetchAny 远程）。
- 探针（改回旧形态）：把 `save.go:89` 改回旧 `utils.IsLocalURL(source)`，`utils` 纯函数完好 → 本测试断言对象未变 → 仍全绿。公网 `.invalid` URL 在旧实现会被保守判本地误入分支，正是 SAVE-10 要防的回归，本测试测不到。
- 重复覆盖：与 `utils/loopback_literal_r4_test.go:22,34` 同测一个纯函数，等于测两遍、真实分支零覆盖。命名/注释声称测“fetchMihomoTemplate 本地分支判据”，与断言对象错位。
- 真断言写法：直接驱动 `fetchMihomoTemplate`：在临时 OutputPath 放已知模板文件，设 `MihomoOverwriteURL=http://127.0.0.1:<port>/X.yaml` 断言返回本地文件内容（走本地分支）；设公网 `.invalid` URL 断言走远程路径（本地文件不存在时报错文案为远程失败而非“本地模板不可达”/读不到本地文件），或用 httptest 服务器计数请求次数证明公网 URL 真发了 HTTP 请求。改回 `IsLocalURL` 后公网用例必红（误入本地分支读不到文件/不发请求）。

### TEST-2 `utils/notify_test.go:43-61` 三条零断言 — verdict=confirmed

- 证据：`TestBroadcastNotify`/`TestSendNotifyCheckResult`/`TestSendNotifyDetectLatestRelease` 体内只有调用、无任何 `t.Fatal/Error` 断言（已亲读 :43-62，注释自认“验证函数能正常执行”）。`withTestConfig` 填空 `TestURLs`（:12-16 全注释、:21 赋值空切片）→ `broadcastNotify`（notify.go:390-392）起 goroutine 调 `broadcastNotifySync`，其 :399-402 在 `RecipientURL` 为空时直接 return，文案拼装/发送逻辑根本不执行。
- 探针：把三函数改成 no-op、或改坏标题/正文拼装、或静默丢弃 → 仍无断言可红 → 全绿。对比同文件 `TestNotify` 有门控 Skip（:25-29）属诚实跳过，不计假绿，此点原报告正确。
- 真断言写法：给 `RecipientURL` 填 httptest 服务地址（或注入 mock sender 捕获 NotifyRequest），调用后同步断言捕获到的 Title/Body/URLs 含预期检查结果文案；或直接测同步路径 `broadcastNotifySync` 并断言请求到达 mock 服务器。空 Recipient 时应断言日志/无请求（负向对照），不能只调用。

### TEST-3 `check/r4_fix_now_test.go:31-54` TestR4CheckJobLocationThreeState — verdict=confirmed

- 证据：四次调用全部传入自造 `fn`，断言结果与 fn 返回值逐字相同（:34-53）。被测的只是包装器 `checkJobLocationSafe`（check.go:1349-1360）的透传 + panic 隔离（panic 子断言这一半能红，原报告已承认）。真实三态映射函数 `checkJobLocation`（check.go:2473-2504：无过滤→locPass、查询失败/空国家→locQueryFailed、不在名单→locNotAllowed、命中→写 Result 并 locPass）零覆盖——测试里从未以 `fn=nil` 走真实路径。
- 探针：把 `checkJobLocation` 改成恒 `locPass`（break 地区过滤）→ 测试注入的 fn 不变 → 仍全绿。生产调用点 check.go:995 传 `fn=nil`，走的正是未被测的真实路径，假绿可直接掩盖地区过滤失效。
- 真断言写法：不传 fn（nil）驱动真实 `checkJobLocation`：①全局 NodeLoc 为空断言 locPass；②NodeLoc 非空 + CfLoc/CfIP 构造使 `GetProxyCountry` 失败/空国家断言 locQueryFailed（放行）；③命中允许名单国家断言 locPass 且 Result.Country 已写；④不在名单断言 locNotAllowed。若 GetProxyCountry 难构造样本，至少抽出纯映射（filterLocs, country, err → verdict）单独测三态。

### TEST-4 `app/fixes_r4_appcore_test.go:181-200` TestR4TryUpdateOnceRestoresProxyEnv — verdict=confirmed（与 TEST-1 同级：测了邻近对象）

- 证据：前半（:184-189）只测 `utils.Snapshot/Unset/Restore` 助手往返，与同文件 TestR4ProxyEnvSnapshotRestoreRoundTrip 重复；后半（:191-200）是 `strings.Contains(updater.go, "defer utils.RestoreProxyEnv(snap)")` 源码文本锚点。作者注释（:178-180）自认 `selfupdate.Release` 字段未导出、无法构造非空 Release——即 `tryUpdateOnce`（updater.go:305-315，snap 在 :312、defer 在 :313、Unset 在 :314）行为本身未被驱动。
- 探针：把 snap 挪到 Unset 之后再拍（快照到已清除状态）、或把 defer 落进永假分支、或 Restore 改成空操作 → 两行字符串仍在源码里 → 后半恒绿；前半测的是助手非 tryUpdateOnce，助手没坏 → 全绿。
- 真断言写法：需可测缝：给 tryUpdateOnce 注入可构造的 Release 替身或把“策略段”抽成已导出的纯编排函数，在段内放探针（记录当时 env 已清除）并断言函数返回后 env 恢复原值；退而求其次，把断言从“源码含字符串”升级为行为断言——用反射/构造最小 Release 调真实 tryUpdateOnce 并断言 HTTP_PROXY 回到原值。字符串锚点最多作静态门禁，不能充当行为回归。

### TEST-5 `check/r4_mihomo_dns_test.go:32-34`（TestR4SetupMihomoDNSKeepsSystemResolver 后半） — verdict=downgrade（部分假绿，非整条假绿）

- 证据：前半能红成立——带非法 nameserver 调真实 `SetupMihomoDNS()`（mihomo.go:15 起，当前实现 :116 只写 `resolver.DefaultResolver`、从不写 SystemResolver），断言 `SystemResolver` 身份不变；旧实现确有覆写行，改回必红，此半边与原报告一致。但后半断言 :32-34「DefaultResolver 应非 nil」未先置 nil：测试开始时 `oldDef` 是包 init 已设的非 nil 值（亲查：本测试仅在 Cleanup 恢复，mihomo.go:116 是全仓唯一生产赋值点）。
- 探针：把整个 `SetupMihomoDNS` 改成 no-op（仅保留无自定义 return）→ SystemResolver 不变（前半仍绿）、DefaultResolver 保持 init 非 nil（后半仍绿）→ 全绿。故“本函数设置了 DefaultResolver”未被验证，原指控核心成立。
- 降级理由：条目下半是真回归（SystemResolver 不被覆写）且能红，假绿的只是“设置了 DefaultResolver”一条附带断言，不构成整测无守护。原报告标“部分假绿”定性准确，本复核降为部分假绿（非整条 confirmed 假绿）。
- 真断言写法：调用前先置 `resolver.DefaultResolver = nil`（Cleanup 恢复），自定义 DNS 路径调用后断言非 nil 且 `!= oldDef`；无自定义路径断言仍为 nil（return 不设置）。两条合起来才能区分“真设置”与“no-op”。

## HYG 类逐项复核（亲自 CR 比对）

### HYG-01 `check/mihomo.go` 整文件 CRLF 翻转 — verdict=confirmed

亲测（HEAD=22ec1b5）：HEAD CR=0 → 当前 CR=131；`git diff --numstat` 131+/138-，`--ignore-all-space --numstat` 仅 2+/9-（逻辑改动：删 bootstrap + SystemResolver 覆写删除，干净）。与 round6/hygiene.md:19 数字逐字一致。mtime 2026-12-16 18:45:42（`ls -l` 亲证），属 R4 CHECK-06 窗口。污染事实与归属均确认。

### HYG-02 `app/config_scheme_test.go` 整文件 CRLF 翻转 + round4 声称不符 — verdict=confirmed

亲测：HEAD CR=0 → 当前 CR=162；普通 diff 162+/162-，`--ignore-all-space` 仅 1+/1-（样本密码 `'pw'`→`'pw-123456789'`，正为适配短密码校验）。round4/appweb.md:24 原文：“本批文件 CR=0（`config_scheme_test.go` 曾被改 CRLF，已还原 LF）”——现状 CR=162，声称不属实，确认 round6 判定（自述清理未落地）。mtime 18:47:37（`ls -l` 亲证）。

### 污染文件准确清单（全工作区 vs HEAD，亲测 CR 计数）

| 文件 | HEAD CR | 当前 CR | 普通 diff | --ignore-all-space diff | 是否计入 R4 |
|---|---|---|---|---|---|
| check/mihomo.go | 0 | 131 | 131+/138- | 2+/9- | 是（HYG-01，R4 窗口） |
| app/config_scheme_test.go | 0 | 162 | 162+/162- | 1+/1- | 是（HYG-02，R4 窗口） |
| .gitignore | 0 | 159 | 159+/158- | 1+/0-（+.gocache-f1/） | 否（HYG-03，12-15 在途） |
| go_build.ps1 | 0 | 231（UTF-16LE+BOM，15752B，git 判 Bin） | 二进制 | 无效 | 否（HYG-03，12-15 在途；HEAD 9149B LF） |

说明：go_build.ps1 当前 CR 本复核实测 231（round6 记 236，grep 口径对 NUL/尾行差异小差，不影响污染结论；编码翻转与 HEAD 9149B 均亲测一致）。R4 窗口内污染文件恰 2 个，与 round6 计数一致；全工作区共 4 个（另 2 个为 R4 前在途）。

### round4 “已还原 LF” 声称核对结论

- appweb.md:24 “config_scheme_test.go 已还原 LF、本批 CR=0” → **不属实**（现 CR=162）。
- appcore.md:5/64 “六文件 CR 全 0”、front.md:21 “四文件 CR 0”、glue.md:70 “utils/notify_test.go 已还原” → 本轮只对被点名两文件及 HYG-03 两文件亲测（见上表）；appcore/front/glue 自述文件不在 HYG-01/02 点名范围内，未逐一复测，不替其背书。

## 汇总判定

| 项 | verdict |
|---|---|
| TEST-1 | confirmed（最严重） |
| TEST-2 | confirmed |
| TEST-3 | confirmed |
| TEST-4 | confirmed |
| TEST-5 | downgrade（部分假绿，前半 SystemResolver 断言能红） |
| HYG-01 | confirmed |
| HYG-02 | confirmed（含 round4 声称不属实） |

确认 6 项（TEST-1~4 + HYG-01/02）、降级 1 项（TEST-5）、推翻 0 项。

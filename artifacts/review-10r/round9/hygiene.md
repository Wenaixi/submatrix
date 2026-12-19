# R9 终检 · 卫生与台账对齐（只核查不修源码）

- 基线：HEAD=`22ec1b5`。工作目录 `D:\newC\work\submatrix`。本报告为本轮唯一写入文件；未改源码、未 commit、未还原任何在途改动。
- 方法：①`git status --short` + `git diff HEAD --stat` 全量清单，按 round1–8 报告自述归属 + 文件 mtime 时间窗双证据归类（mtime 为佐证，报告自述优先）；②逐文件比对 HEAD 与工作区 CR 计数（排除 `config/config.yaml` 与 `config.yaml.example` 本身）；③台账对齐 round3 `decision-*.md` fix-now 共 37 条 + round7 确认残留项，逐条在 round4/round8 报告找完成证据；④`git diff HEAD` 新增行扫明文密钥/api-key/token/password 字面量（排除测试占位与脱敏常量）；⑤报告目录结构盘点。

## 终检计数（结论先行）

| 项 | 数 |
|---|---|
| 行尾污染残留（全工作区 vs HEAD） | **2**（`.gitignore`、`go_build.ps1`，均为 R4 前在途 HYG-03，R4/R8 窗口内残留 **0**） |
| 未闭环 | **5**（见 §3：PLATFORM-6 本体、GLUE-9 第二步、PROXY-4 app 层 fragment P3、PLATFORM-1 P4 证据缺口、glue NEW-3 孤儿 chunks 入库产物未删） |
| 敏感命中（生产代码明文凭据字面量） | **1**（`check/platform/x.go:16` 公开型 X web bearer） |

---

## ① 全量清单与归类（git status / git diff --stat）

亲跑结果：已跟踪改动 **165 文件**（含删除 2，`git diff HEAD --stat` 合计 6106 insertions / 2979 deletions）；未跟踪 **89 路径**（含 `artifacts/review-10r/` 49 个报告文件）；合计变更路径 **254**。

按 mtime 时间窗 + round4/round8 报告自述归类如下（完整逐文件清单见附录 A）：

| 类别 | 已跟踪 | 未跟踪 | 判据与说明 |
|---|---:|---:|---|
| 在途既有改动（R4 前，mtime 2026-12-15） | 109 + 删除 2 | 16 | round6/hygiene.md 已定性：R4 窗口（12-16 18:44–19:01 起）之外。含 `converter/**` 9 文件（processor/filters、producer/singbox、producer/uri、script/artifact、script/engine、script/proxyutils 及 3 测试，mtime 12-15 07:26–09:19，round4 glue 报告与 round6 HYG-04 双证 R4 未碰）、`.gitignore`、`go_build.ps1`、删除的 `assets/asn_db_process.go`/`assets/asn_db_test.go`（与同批 12-15 的 `assets/asn_db.go`、`proxy/proxies.go` -891 行同窗）、`frontend/src/components/ErrorBoundary.tsx` 等 12-15 在途前端源码及其烤入的 dist 产物 |
| R4 修复窗口（mtime 2026-12-16，round4 六报告自述条目） | 54 中的 R4 主体 | 相应新增回归测试等 | 六份 round4 报告自述文件：appcore（`app/app.go`、`app/config.go`、`app/monitor/memory.go`、`app/updater.go`、`utils/proxy.go`、`app/server.go` 监听段）、appweb（`app/share_throttle.go` 新增、`app/share_utils.go`、`app/config_scheme_test.go`、`app/server.go` 静默段）、check（`check/check.go`、`check/mihomo.go`、`check/platform/{openai,gemini,x}.go`、`utils/dedup.go` 空名防线）、front（`config/config.go` 默认七块、`frontend/src/views/groups/GroupDetailDrawer.tsx`、`namingPreviewCore.js`）、glue（`.github/workflows/ci.yml`、`.dockerignore`、`utils/{notify,instance,processlist_windows}.go`、`assets/maxmind_db_process.go`、`cmd/subctl/{config_cmds,main}.go`、`webui/cache.go` 新增）、proxy-save（`proxy/{fetch,group_fetch}.go`、`proxy/parse/url_utils.go`、`save/save.go`、`config/group.go` 校验族、`utils/{utils,dedup}.go` 根因助手）。均已在各报告冲突节声明写域外扩落点，无未声明越界（与 round6 HYG-04 结论一致） |
| R8 残留修复（mtime 2026-12-16 晚，round8 四报告自述） | 与上行同批 54 文件内交叠 | `app/share_throttle_release_test.go`、`app/r8_shutdown_budget_test.go`、`app/r8_updater_deadcode_test.go`、`app/name_blocks_persist_test.go`、`app/r8appweb_round9_test.go`、`proxy/group_fetch_sanitize_test.go`、`check/platform/x_live_test.go`、`frontend/scripts/prune-orphan-chunks.mjs` 等 | round8 backend：share_throttle release 兜底、shutdown 单 deadline、directTransport 死代码删除、memory.go 注释对齐、group_fetch 拉取层清洗、x.go 可观测+门控测试、mihomo.go 行尾还原；round8 naming：`marshalGroupsBlock` nil 组删键（`app/config_migrate.go`）；round8 proxy-save：url_utils `[::1]` 回环短路修复、no_token 测试加固、.dockerignore 收紧 **/*.tmp + 否定行去重（`.dockerignore` mtime 19:24，为本批最晚生产文件）；round8 tests：TEST-1~5 改真断言（save/template、utils/notify、check/r4_fix_now、app/fixes_r4_appcore、check/r4_mihomo_dns）+ config_scheme_test.go 行尾还原 |
| 审查报告本身 | — | 49（round1–8 全部报告） | `artifacts/review-10r/**` 未跟踪，属评审产物非源码改动；本报告（round9/hygiene.md）为第 50 个 |

归类可信度说明：mtime 时间窗将绝大多数文件无歧义分入在途（12-15）与 R4/R8 窗口（12-16）；同日交叠文件（12-16 的 `app/server.go`、`app/app.go`、`check/check.go`、`proxy/group_fetch.go` 等被 R4 与 R8 先后触碰）以报告自述条目为准做双归属记录，不强行单分。未发现无报告对应的 12-16 窗口外源码改动。

## ② 行尾终检（vs HEAD CR 计数，排除两 config 本身）

方法：对全部 165 个已跟踪改动文件逐一数 `git show HEAD:<f>` 的 CR 数与工作区文件 CR 数（`config/config.yaml` 本身不计：其 HEAD 不存在/未跟踪，工作区 CR=0；`config/config.yaml.example` 已跟踪改动 8 行但按派工排除，顺带记录其 HEAD_CR=0、CUR_CR=0，非污染）。

结果：**除在途两文件外，全部已跟踪改动文件 CR 计数与 HEAD 一致**；89 个未跟踪路径 CR 全为 0。

| 文件 | HEAD CR | 当前 CR | 判定 |
|---|---:|---:|---|
| `check/mihomo.go` | 0 | **0** | 已还原至 LF ✓（round8 backend ⑧：sed 还原 131→0，diff 收敛为 2+/9- 逻辑差；本轮亲测确认） |
| `app/config_scheme_test.go` | 0 | **0** | 已还原至 LF ✓（round8 tests：162→0，diff 只剩样本密码 1+/1-；本轮亲测确认，round4 appweb「已还原」声称至此方属实） |
| `.gitignore` | 0 | 159 | 在途污染（HYG-03，mtime 2026-12-15 07:58，逻辑仅 +.gocache-f1/ 一行）。按派工**只记录不还原** |
| `go_build.ps1` | 0 | 236 | 在途污染（HYG-03，UTF-16LE+BOM 15752B vs HEAD 9149B LF，含真实 Zig→纯 Go 逻辑改动非纯行尾；mtime 2026-12-15 09:07）。按派工**只记录不还原** |

结论：**污染残留数 = 2**，均为 R4 前在途文件（HYG-03）；R4/R8 窗口内污染残留 **0**。`config/config.yaml.example`（排除项）实测 HEAD_CR=0、CUR_CR=0，无污染。

## ③ 台账对齐（round3 fix-now 37 条 + round7 残留项）

round3 口径核对：decision-app 9（APPCORE-02/03/05/07/08/12、APPWEB-1/3/14）+ decision-check 8（CHECK-01a/04/05/06、PLATFORM-1/2/5/6）+ decision-conv-glue 9（GLUE-1/2/4/5/6/7/8/9/11）+ decision-front 2（FRONTVIEW-01/02）+ decision-proxy-save 9（PROXY-1/2/4/8/10/11/12、SAVE-01/10）= **37 条**，与派工一致。

逐条完成证据（round4 六报告自述 done + 回归名；round5 集成确认；round8 补残留）：

| ID | 归属轮次 | 完成证据 | 状态 |
|---|---|---|---|
| APPCORE-02 | R4 | round4/appcore.md done，`app/monitor/memory.go`+`app/server.go` 监听段，`TestR9ReadyPathAlignsWithInjection`/`TestR9ReadyFileGate` | 已闭环 |
| APPCORE-03 | R4 | 同上，删陈旧就绪文件+pid/时间戳校验，`TestR9StaleReadyFileRejected` | 已闭环 |
| APPCORE-05 | R4 | `stopCronAndWait`+`waitCheckingIdle`，`TestR4StopCronAndWaitBounded`/`TestR4WaitCheckingIdle`（R8 ②又统一双段预算） | 已闭环 |
| APPCORE-07 | R4 | mtime 回滚+pending 置位，`TestR4ReloadFailureRollsBackMtime` | 已闭环 |
| APPCORE-08 | R4 | 探测不再清 env+策略段快照恢复，`TestR4ProxyEnvSnapshotRestoreRoundTrip`/`TestR4DetectDoesNotClearProxyEnv`（R8 ③删新直连封装死代码） | 已闭环 |
| APPCORE-12 | R4 | `deferRecoverCheck` 双入口，`TestR4DeferRecoverCheck`/`TestR4RecoverInCheckEntries` | 已闭环 |
| APPWEB-1 | R4 | 静默判据收窄（/group 前缀门、删 ?token= 候选），`TestSilentLoggerAppWeb1` | 已闭环 |
| APPWEB-3 | R4 | 新建 `shareThrottle` + 密码 ≥12 位，`TestSubVerifyThrottleLocksAfterFiveFails` 等（R8 ①补 release 兜底） | 已闭环 |
| APPWEB-14 | R4 | 组名写回修剪值+toggle 先 Trim，`TestSaveGroupsTrimsNameAndToggleTrims` | 已闭环 |
| CHECK-01a | R4 本体 + R8 拉取层 | R4：`distributeJobs` 总闸 `sanitizeInboundState` 剥三键（`TestR4SanitizeInboundStateStripsForged`）；R8 backend ⑤：`proxy/group_fetch.go` 两路汇合点无条件 delete 三键，`TestFetchGroupProxiesStripsForgedState` 先红后绿。**R8 已补拉取层**，R5 §4 裁定建议与 R7 check NEW-1（降 P3 fix-later）至此落地 | **已闭环（R8）** |
| CHECK-04 | R4 | 三态映射 `locQueryFailed` 放行，`TestR4CheckJobLocationThreeState`（R8 ⑥+TEST-3 补真实查询失败不变式 `TestR8CheckJobLocationRealQueryFailed`） | 已闭环 |
| CHECK-05 | R4 | `fallbackEmptyName` 双兜底 + `RenameDuplicateNodes` 入口空名→node，`TestR4EmptyBlockNameFallback` | 已闭环 |
| CHECK-06 | R4 | `mihomo.go` 删 SystemResolver 覆写（R8 ⑧还原 LF） | 已闭环 |
| PLATFORM-1 | R4 代码 + 证据缺口残留 | R4：consent=false 判据+真路径+status normal，`TestR4OpenAICookiesRealShape`；R7 NEW-3 判 downgrade P4「仍合成样本」；R8 未修仅记账（fail-closed 无假解锁） | 代码闭环，**P4 证据缺口未闭环**（见下） |
| PLATFORM-2 | R4 | `mergeRetryBool` 共用纯函数，`TestR4PlatformMergeMonotonic` | 已闭环 |
| PLATFORM-5 | R4 | Unknown→空结论，`TestR4GeminiUnknownIsNoConclusion` | 已闭环 |
| PLATFORM-6 | R4 形态 + R8 可观测，**本体未做** | R4：GET→POST+Bearer 形态对齐（`TestR4CheckXPostBearer` httptest 替身）；R7 NEW-4 判 P2「未真实复测」；R8 ⑦补失效 Warn/Debug + 环境门控 `TestCheckXLiveRealEndpoint`（无 token 时 Skip），自认「真实端点实测留证本轮环境未执行」 | **未闭环**（见下） |
| GLUE-1 | R4 | ci.yml cross-compile 双矩阵（windows+darwin），R8/R5 确认 darwin 格在 proxy 红灯消除后转绿 | 已闭环 |
| GLUE-2 | R4（R8 收紧） | .dockerignore 追加清单；R8 ④收紧 `**/*.tmp`→`**/*.tmp-*`、删重复否定行。注：R4 自认未实跑 docker build 断言，R8 亦未起构建，验证缺口仍在但规则已落地 | 已闭环（附验证缺口） |
| GLUE-4 | R4 | `redactNotifyURL`，`TestRedactNotifyURLStripsPassword` | 已闭环 |
| GLUE-5 | R4 | `identityStillStale` 双重验，`TestIdentityStillStaleRejectsRecycledPID` | 已闭环 |
| GLUE-6 | R4 | `CommandContext`+5s 超时+枚举地板，`TestProcessAliveTodayDeadPID`（既有单对象 JSON bug 已记，非本条） | 已闭环 |
| GLUE-7 | R4 | 唯一临时文件+Sync+校验+rename，`TestDecompressEmbeddedMMDBNoFixedTmpAndConcurrentSafe` | 已闭环 |
| GLUE-8 | R4 | 非标量走 `redactYAMLValue`，`TestMaskSensitiveValueRedactsSliceURLs` | 已闭环 |
| GLUE-9 | R4 第一步，**第二步未做** | 第一步：Sync+唯一备份名+显式报错（`TestSaveConfigBackupUniqueAndValid`）；第二步：行级键编辑替整 Marshal 保注释/未知键，round4 glue 冲突④与 round5 §5 双记留账，`cmd/subctl/main.go` 注释已声明现限制 | **未闭环（第二步）** |
| GLUE-11 | R4 | `webui/cache.go` 分档中间件+`app/server.go` 三行接线，`TestStaticCacheHeader` | 已闭环 |
| FRONTVIEW-01 | R4 读路径 + R8 写路径 | R4：默认七块（`TestOriginDefaultNameBlocks`）；R7 glue-front NEW-1 判 P1 写路径回写冲掉修复；R8 naming：`marshalGroupsBlock` 对 nil 组删 `name-blocks` 键，`TestMarshalGroupsBlockPreservesNameBlocksTriState` 先红后绿，三态保住 | 已闭环（R8） |
| FRONTVIEW-02 | R4 | 免检折叠命名区，vite 产物含文案、tsc 0、脚本 59 项 | 已闭环 |
| PROXY-1 | R4 | CheckRedirect 跨主机剥三头+降级拒，`TestCrossHostRedirectStripsHeaders` | 已闭环 |
| PROXY-2 | R4（R8 修 `[::1]` 短路） | 纯文本回环判定替代 IsLocalURL（`TestLoopbackLiteralNoDNS`/`TestWarpURLPublicGitHubStillWarped`）；R7 proxy NEW-1 抓 `[::1]:8199` Split 取段 bug，R8 ②整串判定修复 | 已闭环 |
| PROXY-4 | R4 本体，**app 层 P3 记账残留** | R4：产物判定收敛 `config.GroupArtifactRelPath`、回环拒、fragment 放行（`TestValidateSubURLPROXY4`+`TestValidateRuntimeConsistencyPROXY4`）；R7 纠正 round6 误判（history 外站放行非分叉），真实缺口=`app/server.go` `groupArtifactRelPattern` 漏 `[?#]` 后缀致「能拉却存不进」；R8 proxy-save ①按 round7 裁定明确**记账不扩改**（落点在禁碰的 app/server.go） | 本体已闭环，**P3 跟进未闭环** |
| PROXY-8 | R4 | stripQuery 失败剥 userinfo，`TestStripQueryParseFailureStripsUserinfo` | 已闭环 |
| PROXY-10 | R4 | 指纹补 h2 path/xhttp Host，`TestGenerateProxyKeyDistinguishesTransportPaths` | 已闭环 |
| PROXY-11 | R4 | 3xx 超限不进正文解析，`TestFetchOnceRedirectLimitNotParsedAsSubscription` | 已闭环 |
| PROXY-12 | R4 | `normalizeProxyAddr` 三处归一，`TestSchemelessFetchProxyRegistered` | 已闭环 |
| SAVE-01 | R4 | 正则对齐 `(?i)(token\|api_key)=`+小写双关键词预筛，`TestStripProviderTokens` 新增 4 子例（R8 ③加固不变式大小写/双关键词，refuted 转 P4 加固完成） | 已闭环 |
| SAVE-10 | R4（R8 改真断言） | 本地分支判据换纯文本回环判定（R8 TEST-1 改为真驱动 `fetchMihomoTemplate`） | 已闭环 |

round7 确认残留项对齐（round7/backend、glue-front、tests-hygiene 共 14 项 confirmed/downgrade）：app NEW-1/2/3/4 → R8 ①②③④全修；check NEW-1（CHECK-01a 拉取层）→ R8 ⑤已修；check NEW-2（CHECK-04 失败分支）→ R8 ⑥以测试补齐；check NEW-3（PLATFORM-1 合成样本，downgrade P4）→ R8 未修记账；check NEW-4（PLATFORM-6，confirmed P2）→ R8 部分修（可观测+门控），实测本体未做；glue NEW-1（FRONTVIEW-01 写路径 P1）→ R8 naming 已修；glue NEW-2（.dockerignore P4）→ R8 ④已收紧；glue NEW-3（孤儿 chunks P3）→ R8 ⑤落地 prune 脚本但**未删 3 份已入库孤儿产物**（`AuthShell.CxA4A0yo.js`、`ThemeSwitch.CVRr9bsl.js`、`auth.BInNKEwg.js` 本轮亲测仍在盘且仍被 git 跟踪，脚本待构建时运行/lead 提交时定夺）；proxy NEW-1 → R8 ②已修；proxy NEW-2 → refuted，R8 ③按 P4 加固；TEST-1~4 → R8 tests 改真断言；TEST-5（downgrade 部分假绿）→ R8 补置 nil 断言；HYG-01/02 → R8 ⑧/tests 还原 LF（§2 亲测确认）。

### 未闭环清单（5 条）与归属

| # | ID | 内容 | 归属轮次 |
|---|---|---|---|
| 1 | PLATFORM-6 真实端点本体 | `check/platform/x.go` 的 xBearer 未在可达网络对真实 `guest/activate.json` 实测留证（200+guest_token 或明确 403+响应头）、注释无来源日期/bundle 版本；失效时全体 X 静默 false 无告警（R8 已补 Warn/Debug 分流，判定语义未改）。实测失败即升 P1 并更新 bearer | **R10 终局**（需可达网络与真实 token，非本轮可伪造） |
| 2 | GLUE-9 第二步 | `cmd/subctl/main.go saveConfig` 行级键编辑替代整 struct Marshal（保注释/未知键），需重建 set/groups toggle 路径语义。第一步（Sync/唯一备份/报错）已闭环，`main.go` 注释已声明现行整 Marshal 为已知限制 | **fix-later**（随下次改 subctl 保存路径一并做） |
| 3 | PROXY-4 app 层 P3 记账 | `app/server.go` `isValidSubURL` 独立正则 `groupArtifactRelPattern` 不含 `[?#].*` 后缀，与运行时 `config.ValidateSubURL` 口径不一致（带 `#tag`/`?token=` 的相对产物路径经 WebUI 保存被误拒）。修法：改调 `config.ValidateSubURL`（或引用 `GroupArtifactRelPath`）+ 补 fragment/query 两格断言。PROXY-4 本体已由 partial 升 pass 附此 P3 跟进 | **fix-later**（P3 可用性，非安全绕过；下次改保存层时收敛两份正则） |
| 4 | PLATFORM-1 P4 证据缺口 | OpenAI 两端判据仍只有合成 httptest 样本，无脱敏真实响应进回归（阻断键表、`supported/available=true` 兼容分支、`status:"normal"` 白名单无实测支撑）。两端均 fail-closed，后果仅 GPT 标签漏报（假阴性），R7 已降 P4。代码本体 R4 已闭环 | **fix-later**（可达网络时补两条脱敏实测样本替换合成样本） |
| 5 | glue NEW-3 孤儿 chunks 入库产物 | `webui/static/dist/chunks/{AuthShell.CxA4A0yo,ThemeSwitch.CVRr9bsl,auth.BInNKEwg}.js`（约 148KB）仍被 git 跟踪且无入口引用；R8 已落地 `frontend/scripts/prune-orphan-chunks.mjs` 清理脚本但未手删入库产物。处置本身已落地，删文件须走正常提交流程 | **R10 终局**（终局提交时定夺删除并入提交，或留待下次 vite build 运行脚本清理） |

特别项答复：PLATFORM-6 真实端点本体 → 未闭环（#1，R10 终局）；GLUE-9 第二步 → 未闭环（#2，fix-later）；CHECK-01a 拉取层 → **已由 R8 补闭环**（backend ⑤+`TestFetchGroupProxiesStripsForgedState`，不再记未闭环）；PROXY-4 P3 记账 → 未闭环（#3，fix-later，round7 已纠正降级理由，当前以 app 层 fragment 缺口为准）。

## ④ 敏感扫描（git diff HEAD 新增行）

方法：对 tracked diff 新增行（`+` 行）扫 `api-key|api_key|token|password|secret|bearer` 关键词 + 字面量赋值形态，候选 21 行逐行人工定性（排除测试占位、脱敏常量、字段名与 minified 产物误报）。

| 命中 | 位置 | 定性 |
|---|---|---|
| **1（真命中）** | `check/platform/x.go:16` `var xBearer = "AAAA…"`（公开型 X web bearer，`:39` 以 `Authorization: Bearer` 发出） | 生产代码硬编码凭据字面量，但来源为 X web 前端公开 bundle、与 disney 既有内嵌 Bearer 同形，非私人密钥（round6 HYG-05 已定性）。端点轮换风险与 PLATFORM-6 未闭环同源，在此计数 1 |
| 排除（测试占位） | `app/config_scheme_test.go` share-password `'pw-123456789'`；`app/silent_logger_test.go` `sub-token-xyz`；`proxy/group_fetch_test.go` `token=wenxi-admin`/`token=x`；`proxy/parse/yamlchunk_test.go` `token=secret`；`save/no_token_in_output_test.go` `api_key=secret`/`Token=secret`/`token=secret` 子例；`utils/dedup_test.go` `"password": "pw"` 夹具 | 均为测试假值/剥离断言样本，按派工排除不计（`sub-s.wenxi.dev` 测试域名 1 处为 round6 HYG-06 已记既有范式放大，非本次新引入生产问题） |
| 排除（脱敏/正则/字段名） | `save/save.go` `providerTokenPatternStrict` 正则常量；`check/platform/x.go` `GuestToken` json 字段名；`save/no_token_in_output_test.go` 不变式注释 | 非凭据字面量，不计 |
| 排除（产物误报） | `webui/static/dist/{app.css,app.js,login.js,setup.js}` minified 行内 `token` 子串（如 `word-break` 类 CSS / 压缩变量名） | 非字面量凭据，不计 |

另核：diff 中无真实 api-key/密码/私钥进生产代码；既有 disney 内嵌 Bearer 在 HEAD 已有、非本次 diff 引入，不计入本次命中。**敏感命中数 = 1**（`check/platform/x.go:16`）。

## ⑤ 报告目录完整度（artifacts/review-10r/）

亲跑 `find artifacts/review-10r -type f` 共 49 文件（加本报告 50），目录 round1–round8 均在：

| 轮次 | 文件数 | 清单 | 齐全度 |
|---|---:|---|---|
| round1 | 10 | app-core、app-web、check-core、check-platform、converter-adv、front-ui、front-views、glue、proxy-config、save-converter | 齐 |
| round2 | 10 | 同上 10 区 | 齐 |
| round3 | 5 | decision-app、decision-check、decision-conv-glue、decision-front、decision-proxy-save | 齐 |
| round4 | 6 | appcore、appweb、check、front、glue、proxy-save | 齐 |
| round5 | 1 | integration | 齐（单文件集成轮） |
| round6 | 6 | app、check、glue-front、hygiene、proxy-save、tests | 齐 |
| round7 | 3 | backend、glue-front、tests-hygiene | 齐 |
| round8 | 4 | backend、naming、proxy-save、tests | 齐 |
| round9 | 1 | hygiene（本报告，本轮新建目录） | 仅卫生终检一份；round9 其余子代理报告未在本目录，是否齐全不在本报告证据面内 |
| round10 | 0 | — | 未开始（终局轮），不算缺失，在此记录以备终局核对 |

结论：round1–8 报告齐全无缺；round9 目前仅本卫生报告；round10 尚未产生（终局待办，含 §3 未闭环 #1/#5 的处置）。

## 附录 A：全量变更清单（归类用，亲测生成）

生成口径：已跟踪 = `git diff --name-only HEAD` 逐文件 mtime 分组；未跟踪 = `git ls-files --others --exclude-standard`。删除文件无 mtime，单独列出（判据见 §1 在途类）。


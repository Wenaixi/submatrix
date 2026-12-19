# R10 终局对抗审计 · 台账轴（只审不修）

- 范围：`round3/decision-*.md` fix-now 37 条、`round7 三份`确认残留、`round8 四份`修复证据、`round9 三份`（hygiene/front/backend）。
- 方法：逐条对 R3 决策原文 → R4 六报告/R8 四报告完成证据 → 亲手 grep 在仓测试名与关键落点（`func Test*` 53 名全命中、落点源码行号亲验）；auth 链读 `webui/templates` + 三入口 tsx + `dist/{app,auth}.css`；孤儿 chunk 亲跑 `git ls-files` + 入口引用 grep。未改源码、未 commit、未重跑全量测试（测试存否以在仓亲验为准，绿否引 R9 backend 亲跑记录）。

## ① 闭环对账

**结论先行：R3 37 条中 32 条「代码落点 + 在仓测试名」双证据亲验闭环；5 条存疑/未完全闭环（清单 A）。另 3 条计入闭环但验证证据偏薄（清单 B）。R9 hygiene 的「未闭环 5 项」漏记 APPCORE-08 直连半边，严格口径应为 6 项未完全闭环（见 ④）。**

### 清单 A：存疑 / 未完全闭环（5 条）

| ID | 声称证据 | 亲验结果 | 判定 |
|---|---|---|---|
| PLATFORM-6 | `TestR4CheckXPostBearer`（替身）+ R8 `TestCheckXLiveRealEndpoint` | 测试名在仓（`check/platform/r4_fix_now_test.go:66`、`x_live_test.go:19`），但_live 无 `X_BEARER_TOKEN` 时 Skip，R9 backend:33 亲跑亦 Skip_；`x.go:12-15` 注释自认仓内无真实端点留证、无来源日期/bundle 版本 | **未闭环**：形态对齐 ≠ 端点实测。本体与 R9#1 同项 |
| GLUE-9 第二步 | `TestSaveConfigBackupUniqueAndValid`（`cmd/subctl/saveconfig_glue9_test.go:13` 在仓 ✓） | 第一步（Sync/唯一备份/显式报错）确已落地；行级键编辑替整 Marshal 保注释/未知键未做，R4 glue 冲突④、R5 §5、R8 均记账 | **未闭环（第二步）**，与 R9#2 同项 |
| PROXY-4（app 层） | `TestValidateSubURLPROXY4`（`config/group_test.go:214`）、`TestValidateRuntimeConsistencyPROXY4`（`proxy/group_fetch_test.go:150`）均在仓 ✓ | 本体（`config.GroupArtifactRelPath` 收敛、回环拒、fragment 运行时放行）闭环属实；但 `app/server.go:1641` `groupArtifactRelPattern` 亲验仍为 `^/group/...\.yaml$`、无 `[?#].*`，`:1669` 保存入口仍用之——带 `#tag`/`?token=` 的相对产物路径「能拉却存不进」原样在 | **本体闭环、app 层 P3 未闭环**，与 R9#3 同项 |
| PLATFORM-1（证据） | `TestR4OpenAICookiesRealShape`（`check/platform/r4_fix_now_test.go:14` 在仓 ✓） | 代码本体（consent=false 判据、真路径、status normal 白名单）R4 确已改；但样本仍全为手写合成 httptest，无脱敏真实响应进回归（R7 NEW-3 downgrade P4 属实） | **代码闭环、证据缺口未闭环**，与 R9#4 同项，计存疑 |
| APPCORE-08（直连半边） | `TestR4ProxyEnvSnapshotRestoreRoundTrip`、`TestR4DetectDoesNotClearProxyEnv`、`TestR4TryUpdateOnceRestoresProxyEnv`（`app/fixes_r4_appcore_test.go:106/139/181` 均在仓 ✓） | 「不再清全局 env + 策略段快照恢复」半边达成且后者经 R8 升级为函数体内顺序断言（亲读 :190-214：能红于挪序/删 defer，但仍非行为驱动，Release 未导出无法真跑，R7 TEST-4 指出属实）；决策第 1 步「探测独立 Transport 直连」从未达成——R4 的 `newDirectGitHubClient`/`directTransport` 经 R7 证实与普通构造等价且零调用，R8 干脆删除（`app/updater.go:70-71` 注释自认库无注入面、默认 client 仍可能读 env） | **存疑（半闭环）**：R9 hygiene 记「已闭环」高估一格；应记「库限制下已尽，残余为探测可能仍读 env 代理」，不计入 32 |

### 清单 B：计入闭环但验证证据偏薄（3 条，名不副实风险低）

| ID | 证据现状 |
|---|---|
| GLUE-2 | `.dockerignore` 收紧已落地（R8 ④），但 R4/R8 均自认未实跑 `docker build --target builder`，验证命令留待后续。规则层闭环、构建层未验 |
| GLUE-6 | `TestProcessAliveTodayDeadPID` 在仓（`utils/instance_grace_test.go:16`），但 R4 自述真机枚举因 PowerShell 单对象 JSON 既有 bug Skip，靠接缝注入测试。超时改动（CommandContext+5s）在码，端到端未锁 |
| FRONTVIEW-02 | 无在仓自动化测试名。证据为源码门控（亲验 `GroupDetailDrawer.tsx:829` 免检说明行）+ R9 front 构建后 bundle 含文案 + tsc 0。决策只要求浏览器验证，未硬性要求测试名，故计闭环但最薄 |

### 其余 29 条（32 − B 的 3 条）双证据亲验通过

测试名全部在仓亲验命中（grep `func Test…`）：APPCORE-02/03（`TestR9ReadyPathAlignsWithInjection/TestR9StaleReadyFileRejected/TestR9ReadyFileGate`，`app/monitor/r9_ready_test.go:15,53,96`）、APPCORE-05（`TestR4StopCronAndWaitBounded/TestR4WaitCheckingIdle`，`fixes_r4_appcore_test.go:20,39`）、APPCORE-07（`:65`）、APPCORE-12（`:218`+`TestR4RecoverInCheckEntries:247`）、APPWEB-1（`TestSilentLoggerAppWeb1`，`silent_logger_test.go:200`）、APPWEB-3（`fixes_r4_appweb_test.go:32,71,92`）、APPWEB-14（`:104`）、CHECK-01a（check 层 `TestR4SanitizeInboundStateStripsForged` `check/r4_fix_now_test.go:56` + R8 拉取层 `TestFetchGroupProxiesStripsForgedState` `proxy/group_fetch_sanitize_test.go:12`，两测试均在仓，R8 补齐属实）、CHECK-04（`TestR4CheckJobLocationThreeState:71` + R8 真实路径 `TestR8CheckJobLocationRealQueryFailed:27`）、CHECK-05（`:118`）、CHECK-06（`TestR4SetupMihomoDNSKeepsSystemResolver`，且亲读该测试 :25-40 已按 R8 补置 nil 断言，前半能红后半不再假绿，TEST-5 修复属实）、PLATFORM-2（`:145`）、PLATFORM-5（`r4_fix_now_test.go:47`）、GLUE-1（ci.yml 双矩阵，R9 backend ④ darwin build 已转绿亲跑为据）、GLUE-4（`TestRedactNotifyURLStripsPassword` `utils/notify_test.go:158`）、GLUE-5（`TestIdentityStillStaleRejectsRecycledPID` `instance_grace_test.go:32`）、GLUE-7（`TestDecompressEmbeddedMMDBNoFixedTmpAndConcurrentSafe` `assets/maxmind_install_test.go:88`）、GLUE-8（`TestMaskSensitiveValueRedactsSliceURLs` `config_cmds_mask_test.go:29`）、GLUE-11（`TestStaticCacheHeader`/`TestCacheControlMiddlewareSetsHeader` `webui/cache_test.go:12,33`）、FRONTVIEW-01（`TestOriginDefaultNameBlocks` `config/name_blocks_test.go:72` 读路径 + `TestMarshalGroupsBlockPreservesNameBlocksTriState` `app/name_blocks_persist_test.go:13` 写路径，R8 闭环属实）、PROXY-1（`TestCrossHostRedirectStripsHeaders`+`TestHTTPSDowngradeRedirectRejected` `fetch_redirect_test.go:22,66`）、PROXY-2（`TestLoopbackLiteralNoDNS/TestWarpURLPublicGitHubStillWarped/TestEnsureSchemeNoDNS`）、PROXY-8（`TestStripQueryParseFailureStripsUserinfo`）、PROXY-10（`TestGenerateProxyKeyDistinguishesTransportPaths`）、PROXY-11（`TestFetchOnceRedirectLimitNotParsedAsSubscription`）、PROXY-12（`TestSchemelessFetchProxyRegistered`）、SAVE-01（`TestStripProviderTokens` `save/no_token_in_output_test.go:19`，R8 双关键词加固属实，R7 NEW-2 refuted 判定正确）、SAVE-10（`TestTemplateBranchLoopbackLiteralOnly` 在仓，R7 TEST-1 指控的「只测纯函数」已由 R8 改为真驱动 `fetchMihomoTemplate`，R9 backend ⑦附行亲跑 PASS）。

### R7 确认残留对账

- 已修且测试名在仓亲验：app NEW-1（`TestShareThrottleReleaseSettlesPending`）、NEW-2（`TestR8ShutdownSharesSingleDeadline`）、NEW-3（死代码已删，`TestR8UpdaterDeadcodeAndHandoffComments` 锚点在仓，亲验 `app/updater.go` 已无两函数定义只剩注释）、NEW-4（memory.go 三处注释，同一锚点测试锁）、check NEW-1（拉取层清洗，见上）、check NEW-2（真实失败分支测试，见上）、glue NEW-1（nil 落盘删键，见 FRONTVIEW-01）、glue NEW-2（.dockerignore 收紧，规则层，构建验证缺口见清单 B）、proxy NEW-1（`[::1]` 整串判定 + 补测，R8 ②）、proxy NEW-2（refuted，P4 加固已做）、TEST-1~4（R8 改真断言，R9 backend ⑦附行亲跑全 PASS）、TEST-5（部分假绿已补，亲验）、HYG-01/02（R9 hygiene §2 亲测 CR=0，R8 还原属实）。
- 未修：check NEW-3 = PLATFORM-1 证据缺口（P4，清单 A）；check NEW-4 = PLATFORM-6 本体（清单 A）；glue NEW-3 孤儿 chunk——prune 脚本已落地（`frontend/scripts/prune-orphan-chunks.mjs`），但亲验三份 `AuthShell.CxA4A0yo.js`/`ThemeSwitch.CVRr9bsl.js`/`auth.BInNKEwg.js` 仍被 git 跟踪、入口 grep 零引用，**未删**（R9#5 属实）。

## ② 敏感命中追因

- 位置：`check/platform/x.go:16` `var xBearer = "AAAAAAAA…%3D…"`，`:39` 以 `Authorization: Bearer` 发出，`:12-13` 注释自述来源。
- 判定：**公开型凭据，非私人密钥**。该值是 X web 前端公开 bundle 内嵌 bearer（与 `disney.go` 既有内嵌 Bearer 同形，HEAD 已有、非本轮 diff 引入），无账号、无密码、无私人 token 结构；任何人抓 X 网页即可见。定性维持 R9 数 1，但严重度按「公开常量轮换风险」看待，与 PLATFORM-6 未闭环同源（轮换即全体静默 false，现靠 `:70` Warn 留痕），不是泄漏事件、不需轮换/吊销处置。除此一处外，R9 排除的测试占位（`pw-123456789`、`sub-token-xyz`、`token=secret` 等）与脱敏常量复核无异议，**真私人密钥命中 = 0，公开 bearer 命中 = 1**。

## ③ auth 入口样式问题核实

**R9 front §4.1 新发现不属实（对实际服务页面而言）——引错了加载链的一端。**

亲验链条：

1. 实际服务模板三页**同时**链两份样式：`webui/templates/login.html:9-10`、`setup.html:9-10`、`share.html:10-11` 均为 `app.css` 在前、`auth.css` 在后。
2. `app.css` 即 `frontend/src/styles/index.css` 构建产物，`:root` 变量定义在 `frontend/src/styles/index.css:7-42`（亮）、暗色 `:122-151`；亲验 `webui/static/dist/app.css` 首行即 `:root{--surface-0:…--card:…--accent:…}`，含 auth 页用到的 `--surface-*/--text-*/--border*/--btn-primary-*` 全套。故变量在登录/初始化/分享页**有定义**。
3. R9 所述三入口只 `import './auth.css'` 属实（`frontend/src/auth/main-login.tsx:13`、`main-setup.tsx:7`、`main-share.tsx:7`，亲验；主应用 `main.tsx:7` 引 `styles/index.css`），但该 import 只决定 Vite 为 auth 入口抽出哪份 css 文件，页面最终是否缺变量取决于 HTML 模板链了什么——模板已补 `app.css`，入口 import 不构成缺链。
4. `dist/auth.css` 无 `:root` 定义属实（亲读全文件：只有 `.auth-page{…var(--surface-1)…}` 等消费、无一处 `--x:` 定义），但它本就靠 `app.css` 定义（`auth.css:6-7` 注释「颜色全部复用主应用 CSS 变量」+ 模板顺序正是此意）。R9 引的「auth 页 HTML 只引 /auth.css」指的是 `dist/auth/login.html`（Vite 构建副本，由 `frontend/auth/login.html:9` 生成，根绝对路径坏引用），而该副本无路由服务（GLUE-10 已记账：服务端走 `templates/*.html`），非活路径。

裁定：**drop（误报）**。可达性＝活页面不可达；影响面＝零真实缺陷。不必在 auth 入口补 `:root` 语义色板（那会复制一份随主题漂移的第二定义源）。唯一残余真实风险是 GLUE-10 双来源结构本身（改错文件不生效、CI 测不到模板漂移），已在 fix-later 账内，不应借本条升格。

## ④ 未闭环 5 项定级复核

| # | 项 | R9 定级 | 本审裁定 | 理由 |
|---|---|---|---|---|
| 1 | PLATFORM-6 真实端点本体 | R10 终局 | **认可，但应明确为「fix-now 待外部证据」而非普通记账** | 唯一能实测失败即升 P1 的悬置项；在可达网络跑 `TestCheckXLiveRealEndpoint`（带真实 token）留证是终局动作项，不可再顺延为 fix-later |
| 2 | GLUE-9 第二步（行级编辑） | fix-later | **认可** | operator 本机 CLI 自伤面（毁注释/未知键），无安全/远程后果；随下次动 subctl 保存路径一并做正确。第一步已闭环不连坐 |
| 3 | PROXY-4 app 层 P3 | fix-later | **认可** | 亲验缺口在 `app/server.go:1641`；后果是 WebUI 保存误拒（手改配置可绕），非安全绕过。顺手级修法（改调 `config.ValidateSubURL`+两格断言），排下次动保存层 |
| 4 | PLATFORM-1 P4 证据缺口 | fix-later | **认可** | 两端 fail-closed，后果仅 GPT 标签假阴性漏报；代码本体已闭环，补脱敏实测样本属证据增强，随可达网络窗口做 |
| 5 | glue NEW-3 孤儿 chunks | R10 终局 | **认可，处置定为「终局提交内删除」而非再记账** | 亲验三份仍 tracked、148KB、零入口引用，prune 脚本已就位；终局提交时跑脚本+`git rm` 三份或留待下次构建运行，两者择一当场了结，不再溢出轮次 |

另：清单 A 的 APPCORE-08 半边建议补记一条（其级别只是「探测可能仍读 env 代理」的库限制残余，后果为探活失败不毁 env，P4 卫生级），R9 hygiene 的 5 项清单因此严格应为 6 项未完全闭环。GLUE-2 的 docker build 验证建议在终局前随手跑一次（成本极低，补上清单 B 最大缺口）。

## 汇总回执

- 闭环确认：32/37 代码+在仓测试名双证据亲验；存疑清单见 §①清单 A（5 条）+ 清单 B（3 条证据偏薄）。
- 敏感命中：`check/platform/x.go:16` 公开型 X web bearer，命中数 1 属实，但非私人密钥、真泄漏 0。
- auth 问题：**不属实，裁定 drop**——活模板三页链 `app.css`（含 `:root` 定义）+`auth.css`，R9 引的是无路由的 `dist/auth/*.html` 死副本。
- 未闭环定级：5 项全部认可（#1 须按 fix-now 待外部证据执行、#5 须终局提交内了结；另建议补记 APPCORE-08 半边为第 6 项）。

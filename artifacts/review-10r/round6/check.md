# R6 复审 — check 区（只审不修）

- 范围：`round3/decision-check.md` + `round4/check.md` 所列 CHECK-01a/04/05/06 + PLATFORM-1/2/5/6，对照当前工作树 `git diff`（未 commit）逐项核：判据是否对齐上游契约、重试证据是否保留、伪造清洗总闸与绕过路、不变式 `sum(geography)==alive_count`（边界输入实测）。
- 定向测试（亲跑，PATH=`C:/Users/Administrator/sdk/go1.26.5/bin`）：`go test ./check/ ./check/platform/ -run 'TestR4|TestCheckJobLocation|TestCheckOpenAI|TestCheckX|TestNameBlock|TestDistributeJobs|TestSetupMihomo|TestR4Setup|TestRename' -count=1 -v` → 两包 ok（check 0.846s、platform 0.439s，EXIT 0）；`go test ./check/platform/ -count=1` 全量 ok 2.159s。边界探针为临时 `zz_r6_probe_test.go`（已删除，不留痕）。
- 计量：8 条中 pass 4 / partial 3 / fail 1；新问题 NEW-1..NEW-4。

## 逐条 verdict

### CHECK-01a `_state/skipped/_state_reason` 伪造清洗 — partial

- 证据（总闸成立）：`check/check.go:809-838` `distributeJobs` 每条节点先 `sanitizeInboundState(mapping, filtered)`（`check/check.go:1316-1326` 无条件 delete 三键，命中本组协议才重写本程序 skipped），且清洗在三条放行路之前：协议 skipped 直通（:832）、免检直通 `!CheckAlive`（:841）、正常测活入 `aliveChan`（:873）。远程/本地/历史三路最终都经 `check/check.go:364 FetchGroupProxies → :385 mergeHistoryPoolWithGroup → :659 distributeJobs`；历史池 `check/history_load.go:56-58` 入池即删三键，与总闸同口径。`TestR4SanitizeInboundStateStripsForged` + `TestDistributeJobsSkippedAndCancel`（`check/r9_regression_test.go:347-359` 改为合法协议过滤形态）均 PASS。
- partial 理由（落点与 decision 不一致 + 一条非检测旁路）：decision 指定 `proxy/group_fetch.go` 两入站处清洗；现实现只在 `check` 总闸。`proxy/group_fetch.go:272-276,343-347` 两处只「命中才写 skipped」、从不 delete，`FetchGroupProxies`（`proxy/group_fetch.go:193`）的直接返回仍带伪造键。全仓 `FetchGroupProxies(` 仅一个生产调用方（`check/check.go:364`），故检测落盘路无绕过；但函数本身作为公开出口仍吐伪造状态（`ProbeGroupSources` 只计数不返回节点，不受影响）。按「入口总闸」标准判 partial 而非 pass：总闸有效，边界未封。
- NEW-1：`proxy/group_fetch.go` 未做入口清洗，`FetchGroupProxies` 直接调用方（含未来非检测消费方）仍见伪造 `_state/skipped`。建议在该文件两处与 `distributeJobs` 共用同一小函数（delete 后再按 `MatchesProtocol` 写回），或明确把 `FetchGroupProxies` 契约写成「未清洗」。

### CHECK-04 地区查询失败三态 — partial

- 证据：`check/check.go:2473-2504` `checkJobLocation` 返回三态（`err!=nil||country==""→locQueryFailed` 并 `slog.Warn` 放行；不在名单→`locNotAllowed`；在名单→`locPass` 并写 Result 字段）；`:994-1008` 消费方仅 `locNotAllowed` 写 `_state=skipped`+原因；panic 经 `checkJobLocationSafe`（:1304-1315 一带）转 `locQueryFailed`。`TestR4CheckJobLocationThreeState`、`TestCheckJobLocationSafeRecoversPanic` PASS。
- partial 理由（测试未真正打到真实查询失败）：`TestR4CheckJobLocationThreeState` 只注入桩函数返回三态，真实 `GetProxyCountry` 报错/空国家分支（`check.go:2490-2492`）无用例；且查询失败放行后该节点国家未知，靠 `applyNodeToStats` 的 `Unknown` 口径恰计一次（探针证：空名/无旗名 `countries={Unknown:1}`、sum=total=1），不变式不破，但「失败节点计 Unknown」是隐含行为、无测试锁定。
- NEW-2：补一条以桩 `GetProxyCountry` 报错/空串的用例，断言三态=查询失败且消费方不写 `_state`；并断言该放行节点在单组报告里 `sum(geography)==alive_count`（计 Unknown 一次）。

### CHECK-05 块模式空名兜底 — pass

- 证据：`check/check.go:1328-1342 fallbackEmptyName`（剔占位符后空才回退 `raw_name→组名`，保留 index 占位符）；`buildNameFromBlocks` 出口（diff `check.go` 1734 一带）与 `updateProxyName` 块分支双兜底；`utils/dedup.go:322-330 RenameDuplicateNodes` 入口空/空白名→`node` 再去重。`TestR4EmptyBlockNameFallback` PASS；探针：`[{"name":""},{"name":"  "}]` → `[node, node-1]` 无空名无重名。
- 备注：decision 要求两道防线均已落地；`utils/dedup.go` 改动超出 round4 声明的 check 写域内一小段，与 decision 一致，不计问题。

### CHECK-06 `SetupMihomoDNS` 不覆写 SystemResolver — pass

- 证据：`check/mihomo.go` 已删 bootstrap 中间赋值，仅 final 一次写 `DefaultResolver`+`ProxyServerHostResolver`，无 `resolver.SystemResolver =` 赋值（diff 全量替换为 LF，逻辑等价于 decision 修法）。`TestR4SetupMihomoDNSKeepsSystemResolver`（`check/r4_mihomo_dns_test.go:18-45`）PASS，含自定义 nameserver 全失败与无 DNS 两路，且 `t.Cleanup` 还原解析器与全局配置。
- 备注：该文件 diff 呈整文件行尾翻转（CRLF→LF），未见逻辑外溢；与 CLAUDE 第 38 节行尾污染教训相反，此次为 LF 归一，不单独立条。

### PLATFORM-1 OpenAI 判据对齐真实端点 — partial

- 证据（真对齐）：`check/platform/openai.go:26` client URL 改真路径 `/server_status/v1`；`:191-201 cookieRequirementsSupported` 只认 `cookie_consent_required==false`（缺键/非 bool fail-closed）；`:155-187 clientServerStatusSupported` 白名单含 `"normal"`（:172）且要求正向证据、无证据 fail-closed；状态码闸 2xx 外 fail（:78,:125），429/5xx 走 `ErrRetryableStatus`。`TestR4OpenAICookiesRealShape`、`TestCheckOpenAIClientStatusGate`、`TestCheckOpenAICookiesBodySemantics` PASS。
- partial 理由（失败模式真实但实测覆盖为合成样本）：`{"status":"normal"}`、`{"cookie_consent_required":false}` 均为 round2 实测形态的合成回放，本机无外网未打真实端点（round4 残留风险 3/4 自认）；且 `clientServerStatusSupported` 的阻断键表（`unsupported_country/blocked/...`）与 `supported/available=true` 兼容分支是推测形态，真实响应若只回 `{"status":"normal"}` 以外的字段集仍可能全判 false——属 fail-closed 安全侧，不判 fail。
- NEW-3：真实端点可达时各补一条 `server_status` 与 `cookie_requirements` 的实测抓取样本（脱敏后）进 `regression_test.go`，把合成样本替换为实测样本；在此之前 PLATFORM-1 按「契约已对齐、实测未验」记 partial。

### PLATFORM-2 withRetry 不覆盖正向证据 — pass

- 证据：共用纯函数 `mergeRetryBool`（`check/check.go:2462-2469`：err 轮 `acc||cur`，确定性轮覆盖）；三闭包统一（X :1489、OpenAI :1503-1504、Copilot :1519-1520）；X/Copilot 已去掉 err 直接 break（:1492-1493、:1523-1524 有证据即落盘），OpenAI 走 `applyOpenAIResult`（:1456 一带：err 且两侧无正向证据才无结论）。`isRetryable` 认 `ErrRetryableStatus`（:2402-2404），429/5xx 真重试。`TestR4PlatformMergeMonotonic` PASS（四组合：err 轮保留、确定性轮覆盖）。
- 备注：旧用例序列（第1轮 true/429、第2轮 502、尾轮确定性 false）在纯函数层已覆盖；闭包层无脚本化响应序列用例，但三处共用同一纯函数且 X/OpenAI/Copilot 落盘口径已逐条读码核实，不另立 NEW。

### PLATFORM-5 Gemini 未知码假解锁 — pass

- 证据：`check/platform/gemini.go:179-182` `CheckGeminiByCountry` 在 `ByName` 后判 `countries.Unknown→空结论`；`:190-196 toAlpha2` Unknown→`""`，两路径口径统一。`TestR4GeminiUnknownIsNoConclusion` PASS（XAA→空、CN→Blocked、US→Normal、空码→空、toAlpha2 未知→空）。
- 备注：主路径 `toAlpha2` 改空串后，调用方若曾把非空原样码当地区用，现统一无结论，方向正确（fail-closed）。

### PLATFORM-6 X POST+Bearer 契约 — fail

- 证据（实现形似、契约未证）：`check/platform/x.go:13 xBearer` 已写入公开 web bearer，`:29/36` 改 POST + `Authorization: Bearer`，`:45-62` 2xx 仍须读到非空 `guest_token`、403 确定性 `(false,nil)`、429/5xx 带 `ErrRetryableStatus`。`TestR4CheckXPostBearer`、`TestCheckXStatusSemantics` PASS（皆为 httptest 替身断言方法/头/状态码）。
- fail 理由：decision 明文要求「bearer 取值须在修复时从当前 X 前端 bundle/HAR 取真实值并注释来源与轮换失效形态」且「修复后需在可达网络复测真实端点一次」；round4 残留风险 3 自认未做真实网络复测。替身测试只能证「发了 POST+Bearer」，不能证「该 bearer 在真实 `guest/activate.json` 上换得到 `guest_token`」——历史上该条恒判不可用正是死在真实端点不认请求形态上。未证真实端点接受，按本条通过标准（真对齐上游契约）判 fail，而非 partial。
- NEW-4：`xBearer` 值（`x.go:13`）未标注抓取日期/来源 bundle 版本，轮换失效形态为全体 X 判 false 且确定性不重试（`x.go:61-62`），无告警线索。需在可达网络用当前 bearer 打一次真实端点留证（200+guest_token 或明确 403+响应头），并把来源与失效判据写进 `x.go` 注释；复测前 X 标签仍不可信。

## 不变式 `sum(geography)==alive_count`（构造边界输入验证）

- 方法：临时探针 `TestR6ProbeGeographySum`（已删）：对 `newAnalysisStats()+applyNodeToStats` 喂 11 种边界名再跑 `reconcileCountries`，并对清洗/isAliveResult/RenameDuplicateNodes 各探一条。结果 PASS（探针退出 0）。
- 实测（原始 sum → reconcile 后 sum，均 == total）：`🇺🇸US¹_1` 1、`🇺🇸US¹-US⁰_1` 1（复合角标互斥生效）、`🇸🇬SG²_1` 1、`🏴‍☠️_1` 1(Unknown)、纯文本无旗 1(Unknown)、`🇭🇰🇸🇬HK-SG_1` 1（双旗只计首旗 HK，不双计）、`🇺🇸US⁰_1` 1、`""`/`" "` 1(Unknown)、`🇺🇸US⁻¹_1` 1、`🇯🇵JP⁺_1` 1；空名节点 sum=total=1。
- 代码层保证：`applyNodeToStats`（`check/analysis_stats.go:247-325`）每节点 `Total++` 且恰一条地区分支（角标互斥 `classifyByTag:224-240` 或首旗或 Unknown 兜底）；`reconcileCountries`（:1335-1384）双向修正到 Total 并打 Error。全局路（:517）与单组路（:366）共用同一函数，`CollectGroupAliveNodes`（:97-152）只收 `isAliveResult` 节点去重入池，计数口径一致。
- 结论：不变式在探针边界输入下成立；探针同时确认 `isAliveResult` 对非字符串 `_state`（如 int 123）回退为 alive（见 NEW-1 旁注），但该形态经 `distributeJobs` 入总闸清洗后不存在（delete 后无键），仅当绕过总闸直接构造 `Result` 时可达。

## 新问题清单

| 编号 | 一句话 | 位置 |
|---|---|---|
| NEW-1 | `proxy/group_fetch.go` 未在入口清洗，`FetchGroupProxies` 返回仍带伪造 `_state/skipped`（检测路经总闸无绕过，直接调用方有） | `proxy/group_fetch.go:193,272-276,343-347` |
| NEW-2 | CHECK-04 真实查询失败分支无用例，「失败放行节点计 Unknown 一次」无锁定测试 | `check/check.go:2490-2492`、`check/r4_fix_now_test.go:31-54` |
| NEW-3 | PLATFORM-1 样本仍为合成回放，真实端点抓取样本未入回归 | `check/platform/regression_test.go`、`check/platform/r4_fix_now_test.go:13-44` |
| NEW-4 | PLATFORM-6 bearer 未经真实端点复测、未注抓取来源/日期，失效为静默全体 false | `check/platform/x.go:11-13,61-62` |

## 最危险一条

PLATFORM-6（NEW-4）：替身测试全绿会给人「X 已修好」的错觉，但 bearer 是否被真实端点接受零证据；一旦失效（轮换/端点改版），X 标签全体恒空且确定性不重试、无告警，与修复前「恒判不可用」同形，极易被误判为「该批节点真不可用」长期潜伏。

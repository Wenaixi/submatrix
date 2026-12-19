# R4 修复 — check 区（8 条 fix-now）

工作目录 `D:\newC\work\submatrix`，未 commit。依据 `round3/decision-check.md` 确切修法逐条实施；`history_score` 子主张已 drop 未修。

## 完成条数：8/8（其中 CHECK-01a 落点按写域调整，见残留风险）

| 条目 | 落点 | 修法 |
|---|---|---|
| CHECK-01a | `check/check.go` `distributeJobs` 总闸 + `sanitizeInboundState`（写域 check/** 内；decision 原落点 `proxy/group_fetch.go` 在 r4-fix-proxy-save 写域，未越界改） | 每节点无条件 delete `_state/_state_reason/skipped`，再按 `grp.MatchesProtocol` 写回本程序 `skipped/_state/_state_reason`（复用既有字符串，未新增 _state 值）；远程+本地两路最终都经此分发，历史池 load 已有同口径清洗 |
| CHECK-04 | `check/check.go` `checkJobLocation` 三态 `locVerdict{locPass,locNotAllowed,locQueryFailed}`；`checkJobLocationSafe` panic→locQueryFailed；消费方仅 locNotAllowed 写 skipped；查询失败 slog.Warn+放行（不写 _state） | 旧测试 `fixes_checkcore_regression_test.go:TestCheckJobLocationSafeRecoversPanic` 同步新签名/语义 |
| CHECK-05 | `check/check.go` `fallbackEmptyName` + `buildNameFromBlocks` 出口 + `updateProxyName` 块分支双兜底（raw_name→组名，保留 index 占位符）；`utils/dedup.go` `RenameDuplicateNodes` 入口空名→`node`（decision 与 lead 写域的 utils/** 有差，实际已改 utils/dedup.go 并在此声明） | 空名两道防线 |
| CHECK-06 | `check/mihomo.go`：删 bootstrap 中间赋值两行，final 只赋 `DefaultResolver`+`ProxyServerHostResolver`，删 `SystemResolver` 覆写 | 系统解析器指针不变 |
| PLATFORM-1 | `check/platform/openai.go`：`cookieRequirementsSupported` 改 `cookie_consent_required==false`（缺键/非bool fail-closed）；`openaiClientURL` 改 `/public-api/mobile/server_status/v1`；status 白名单加 `normal`；状态码闸不变 | GPT+ 不再恒不可达 |
| PLATFORM-2 | `check/check.go` 共用纯函数 `mergeRetryBool(acc,cur,err)`：err 轮 `acc||cur`，确定性轮覆盖；X/OpenAI/Copilot 三闭包统一，Copilot/X 去掉 err 直接 break 改为有证据即落盘 | 正向证据不被末轮可重试错误抹掉 |
| PLATFORM-5 | `check/platform/gemini.go`：`CheckGeminiByCountry` Unknown→空结论；`toAlpha2` Unknown→`""` | 未知码不再 Normal 假解锁 |
| PLATFORM-6 | `check/platform/x.go`：GET→POST，`Authorization: Bearer <web bearer>`（包级 `xBearer`，来源：X web 前端公开 bundle，与 disney 内嵌 Bearer 同形），端点已是包级 `xProbeURL`；成功判据 guest_token 非空不变，403 确定性口径不变 | X 不再恒判不可用 |

## 回归测试（新增，均先红后绿）

- `check/r4_fix_now_test.go`：`TestR4SanitizeInboundStateStripsForged`（CHECK-01a 伪造剥离+过滤重写）、`TestR4CheckJobLocationThreeState`（CHECK-04）、`TestR4EmptyBlockNameFallback` + `RenameDuplicateNodes` 空名（CHECK-05）、`TestR4PlatformMergeMonotonic`（PLATFORM-2）。
- `check/r4_mihomo_dns_test.go`：`TestR4SetupMihomoDNSKeepsSystemResolver`（CHECK-06，保存/恢复解析器）。
- `check/platform/r4_fix_now_test.go`：`TestR4OpenAICookiesRealShape`（PLATFORM-1：consent false/true/缺键/非bool、status normal、真路径）、`TestR4GeminiUnknownIsNoConclusion`（PLATFORM-5）、`TestR4CheckXPostBearer`（PLATFORM-6：断言 POST+Bearer、403 确定性）。
- 更新旧样本：`check/platform/regression_test.go` OpenAI 用例换真实形态（consent false/缺键、status normal）；`check/r9_regression_test.go:TestDistributeJobsSkippedAndCancel` 改为本程序协议过滤合法形态（入站 skipped 已被清洗，不再当直通输入）。

## 验证（PATH=C:/Users/Administrator/sdk/go1.26.5/bin）

- `go build ./...` → BUILD=0（过程中一度被并行代理的 `proxy/group_fetch.go` 未用导入挡住，属他写域半成品，后已恢复通过，非本区回归）。
- `go vet ./check/...` → VET=0。
- `go test ./check/ ./check/platform/ -run 'TestR4|TestCheckJobLocation|TestCheckOpenAI|TestCheckX|TestNameBlock|TestDistributeJobs' -count=1` → 两包 ok（check 5.6s、platform 0.3s）。
- `go test ./check/platform/ -count=1` 全量 → ok 1.518s（无外网依赖失败）。
- `go test ./check/ -count=1` 全量 → 仅剩其余并行改动引入的失败（如 TestDistributeJobs 已单独定向通过；全量中另见地区统计不一致 WARN 为既有测试数据日志）；本区新增/相关用例定向全绿。未跑统计不变式端到端（需真实检测轮次），代码层保证：未新增 _state 字符串、查询失败节点仍经既有 Unknown 口径计入地区分布（sum 与 alive 一致的结构未动）。

## 残留风险

1. **CHECK-01a 落点与 decision 不完全一致**：decision 指定 `proxy/group_fetch.go` 两入站处清洗，lead 写域为 `check/**`。本轮在 `distributeJobs` 总闸实现等价语义（远程/本地/历史三路最终汇合点，且免检直通在清洗之后），但 `FetchGroupProxies` 直接调用方（预检 `ProbeGroupSources`、其它非检测消费方）仍可能看到原始伪造键。建议 lead 裁定：或把 `proxy/group_fetch.go` 两处清洗补上（r4-fix-proxy-save 写域），或认可总闸方案并在预检返回前清洗。本轮未越域改 proxy。
2. **CHECK-05 utils 防线越出 lead 字面写域**：decision 第 33 行明确要求改 `utils/dedup.go`，已改并在此声明；若写域严格只认 check/**，请 lead 确认保留（仅入口 6 行空名兜底，不改其它逻辑）。
3. **PLATFORM-6 bearer 真实值**：`xBearer` 取 X web 公开 bundle 值，未做真实网络复测（本机 curl/外网不可达，decision 亦列为修复时验证动作）；端点轮换失效形态为全体 X 判 false（确定性），withRetry 不重试，需复测时更新包级变量。
4. **PLATFORM-1/2 端到端标签未实测**：httptest 已覆盖主要分支；`applyOpenAIResult` 二标签组合未新增用例（既有逻辑未动）。
5. 并行工作区其余失败与本区无关，未处理。

# R9 全量回归 · backend（只验证不修源码）

- 工作目录：`D:\newC\work\submatrix`；Go 前缀：每条命令前置 `PATH=C:/Users/Administrator/sdk/go1.26.5/bin:$PATH`（工具链自动升至 go1.27.0 windows/amd64）。
- 依据：[round5/integration.md](</D:/newC/work/submatrix/artifacts/review-10r/round5/integration.md>) 与 [round8/backend.md](</D:/newC/work/submatrix/artifacts/review-10r/round8/backend.md)>、[round8/tests.md](</D:/newC/work/submatrix/artifacts/review-10r/round8/tests.md)> 确认本轮新增测试名清单（见 ⑥ 节）。
- 纪律：未改任何源码、未 commit、未碰 converter 在途 diff（`git status` 显示 converter 9 文件 modified + 2 新增测试，系 R8 既有在途，本轮零触碰）；报告只写本文件。

## 逐项结果（①-⑦）

| # | 命令 | 退出码 | 结果 | 失败归因 |
|---|---|---|---|---|
| ① | `go build ./...` | 0 | 全仓构建通过，无输出 | — |
| ② | `go vet ./...` | 0 | 全仓 vet 通过，无输出，无需拆包 | — |
| ③ | `GOOS=windows CGO_ENABLED=0 go build ./...` | 0 | 通过 | — |
| ④ | `GOOS=darwin CGO_ENABLED=0 go build ./...` | 0 | 通过（R5 的 regexp 红格已消、无新增 darwin 专属错） | — |
| ⑤ | `go test ./config/ ./save/ ./proxy/... ./check/... ./converter/... ./utils/... ./assets/... ./cmd/... ./webui/... -count=1` | 0 | 15 包全 ok：config 0.207s / save 2.643s / proxy 3.499s / proxy/parse 2.054s / check 14.099s / check/platform 14.794s / converter/model 0.198s / converter/parser 2.956s / converter/processor 0.276s / converter/producer 13.733s / converter/script 13.643s / utils 16.141s / assets 13.293s / cmd/subctl 12.342s / webui 11.185s。含 check/platform 外网/门控测试无红：`TestCheckXLiveRealEndpoint` 无 `X_BEARER_TOKEN` 时预期 SKIP（见 ⑦ 附行），其余 platform 用例在本地 httptest/门控下全绿，无需 `-run` 定向区分既有门控问题 | 无红项；R8 已把外网测试改为门控/httptest，本机网络可达时全绿 |
| ⑥a | `go test ./app/ -run 'TestR4\|TestR8\|TestR9\|TestSilentLogger\|TestSubVerify\|TestShareThrottleRelease\|TestSaveGroupsTrims\|TestRedact\|TestUpdateConfigRejectsShortSharePassword\|TestUpdateConfigRejectsEmpty\|TestUpdateConfigRejectsInvalid\|TestUpdateConfigRejectsOversized\|TestValidateGroupName\|TestSyncShares\|TestEnsureDefault\|TestMigrateGroup\|TestPruneDefaults\|TestDeleteShare\|TestGroupPreview\|TestSubscriptionKey\|TestEnsureAPIKeyOnReload\|TestDualCredential' -count=1 -timeout 300s` | 0 | `ok github.com/Wenaixi/submatrix/app 11.547s`（名单内 TestR4* 8 条 / TestR8* 8 条 / TestR9* 6 条 / SilentLogger 9 条 / SubVerify 2 条 / ShareThrottleRelease 1 条 / Redact 4 / ValidateGroup 1 / Sync/Ensure/Migrate/Prune/DeleteShare 10 条 / GroupPreview 2 条 / SubscriptionKey 系列 / UpdateConfigRejects* 4 条等全绿） | 无红项。**未跑 `go test ./app/` 全量**（遵任务单禁令：含 bcrypt cost12 慢测 `TestLoginSuccessResetsCounter` 等，整包易超时）。未跑存量范围：登录/鉴权/分享/网关/迁移/sub_info 等其余 Test*（约 100+ 条，含 `TestShareAllowedFiles` 已在 R8 前修为断言拒绝名单，本轮未跑不判红绿）；本轮只对 R4/R8/R9 新增/改动名作定向验证 |
| ⑥b | `go test ./app/monitor/ -run TestR9 -count=1` | 0 | `ok 0.751s`，4/4：`TestR9ReadyFileGate/TestR9StaleReadyFileRejected/TestR9ReadyPathAlignsWithInjection/TestR9WriteReadyFileAtomicNoPartial` | — |
| ⑦ | grep 确认 `sum(geography)==alive_count` 测试存在并跑通：`grep -rn "geography.*alive" check/*_test.go` 命中 `check/r4_fix_now_test.go:26,43`（`TestR8CheckJobLocationRealQueryFailed` 注释与断言「无旗名计 Unknown 一次，sum(geography)==alive_count」）；命令 `go test ./check/ -run 'TestR8CheckJobLocationRealQueryFailed\|TestR4CheckJobLocationThreeState\|TestAnalysisStats\|TestGlobalAnalysis\|TestGeography\|TestApplyNode' -count=1 -v` 退出 0：`TestApplyNodeToStatsCountries PASS`、`TestApplyNodeToStatsDoubleFlagCountedOnce PASS`、`TestR8CheckJobLocationRealQueryFailed PASS`、`TestR4CheckJobLocationThreeState PASS` | 0 | 不变式抽查通过 | — |

### ⑥ 名单来源（round8 报告收集）

- round8/backend.md 新增：`TestShareThrottleReleaseSettlesPending`、`TestR8ShutdownSharesSingleDeadline`、`TestR8UpdaterDeadcodeAndHandoffComments`、proxy `TestFetchGroupProxiesStripsForgedState`、check `TestR8CheckJobLocationRealQueryFailed`、platform `TestCheckXLiveRealEndpoint`（门控）。
- round8/tests.md 改真断言：`TestTemplateBranchLoopbackLiteralOnly`（save）、`TestBroadcastNotifyDelivers/TestSendNotifyCheckResultDelivers/TestSendNotifyDetectLatestReleaseDelivers`（utils）、`TestR4CheckJobLocationThreeState/TestR4SetupMihomoDNSKeepsSystemResolver`（check）、`TestR4TryUpdateOnceRestoresProxyEnv`（app）。
- round5/integration.md 基线名单：app `TestR4*/TestSilentLogger*/TestSubVerifyThrottle*/TestUpdateConfigRejectsShortSharePassword/TestSaveGroupsTrims*/TestRedact*`、monitor `TestR9*`、utils `TestIdentityStillStale/TestSelectStale/TestPurgeGrace/TestProcessAlive/TestRedactNotify`、check `TestR4*/TestCheckJobLocation*/TestCheckOpenAI*/TestCheckX*/TestNameBlock*/TestDistributeJobs`。本轮 ⑥a 的 `-run` 正则为上述名单的并集；`go test ./app/ -list` 复核共列出 70+ 条命中名，实际运行退出 0。

### ⑦ 附行：R8 增强项单跑复核（归入 ⑤/⑥ 证据链）

| 命令 | 退出码 | 结果 |
|---|---|---|
| `go test ./save/ -run TestTemplateBranchLoopbackLiteralOnly -count=1` | 0 | ok 0.391s |
| `go test ./utils/ -run 'TestBroadcastNotifyDelivers\|TestSendNotifyCheckResultDelivers\|TestSendNotifyDetectLatestReleaseDelivers' -count=1` | 0 | ok 0.306s |
| `go test ./check/ -run TestR4SetupMihomoDNSKeepsSystemResolver -count=1` | 0 | ok 0.352s |
| `go test ./check/platform/ -run 'TestCheckXLiveRealEndpoint\|TestR4CheckXPostBearer\|TestCheckXStatusSemantics' -count=1 -v` | 0 | `TestR4CheckXPostBearer PASS`、`TestCheckXStatusSemantics` 6 子例 PASS、`TestCheckXLiveRealEndpoint SKIP`（无 `X_BEARER_TOKEN` 预期门控，非红） |

## 归因总览

- **全绿 7 项 / 红 0 项**（①②③④⑤⑥⑦；⑥ 拆 a/b 两行均绿）。
- 无「本轮引入」红灯，无需 git stash 对照；R5 曾记的 darwin regexp 红格与 app/server.go:151 中途签名红格在 live 代码已消（④ 退出 0 为证）。
- 唯一 SKIP 为 `TestCheckXLiveRealEndpoint` 的环境门控（round8/backend.md ⑦ 已声明：无 token 时 Skip 并写明契约 URL，真实端点实测本体仍记 P2 待可达网络），不计红项、不判本轮引入。
- 未跑范围声明：`./app/` 全量未跑（bcrypt 慢测禁令），存量约 100+ 条未覆盖；⑤ 已全量覆盖 config/save/proxy/check/converter/utils/assets/cmd/webui 共 15 包，本轮新增逻辑面（app 两处 handler defer release、shutdown 单 deadline、updater 死代码删除、proxy 入口清洗、check 三态、platform X 可观测）均由 ⑥/⑦ 定向名覆盖。
- 未改源码、未 commit、converter 在途 diff 零触碰（见文件头）。

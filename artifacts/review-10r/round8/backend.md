# R8 残留修复 · backend（app NEW-1..4 + check NEW-1/2/4 + mihomo 行尾）

- 范围：[round7/backend.md](</D:/newC/work/submatrix/artifacts/review-10r/round7/backend.md>) 逐项 verdict 与 [round6/app.md](</D:/newC/work/submatrix/artifacts/review-10r/round6/app.md)>、[round6/check.md](</D:/newC/work/submatrix/artifacts/review-10r/round6/check.md)> NEW 项原文。confirmed 且属 fix-now 的修复；refuted/downgrade-to-later 只记不修。
- 统计：**已修 7 · 未修 2**（未修：check NEW-3 downgrade P4、PLATFORM-6 真实端点实测本体，见文末）。另顺带行尾还原 1 文件。
- 纪律：最小 diff、改前重读、LF（全部改动文件 CR=0 已核）、每条留可失败断言；未碰 app/server.go 的 saveGroups/toggle 专属段与 frontend；未 commit；未跑 app 全量。

---

## 逐条处置

### ① app NEW-1 share_throttle.release 无调用方 — verdict=confirmed P3，本轮已修

- 改法：[app/share_utils.go](</D:/newC/work/submatrix/app/share_utils.go>) 两 handler 在 allow 预占后统一 `defer globalShareThrottle.release(src)` 兜底（POST 验证 handleSubVerify 与 URL 直带码 handleEncryptedShare）；fail/success 整删条目后 release 为 no-op，不重复结算。pending 永久挂住的潜伏口封死，新增早退出口自动结算。
- 回归：新增 [app/share_throttle_release_test.go](</D:/newC/work/submatrix/app/share_throttle_release_test.go>) `TestShareThrottleReleaseSettlesPending`——真实 handler 连打 5 次错密后断言条目 pending=0 且窗口过期可被 gcLocked 回收（修复前 pending 残留必红）；隔离桶替换 globalShareThrottle 并 Cleanup 还原。

### ② app NEW-2 app.go 裸 c.Stop() 与双段独立 5s 预算 — verdict=confirmed P3，本轮已修

- 改法：[app/app.go](</D:/newC/work/submatrix/app/app.go>) setTimer cron 解析失败分支删除裸 `c.Stop()`（该 cron 刚 New、AddFunc 失败、从未 Start，无在跑 job，直接弃用实例并注释豁免；stopCronAndWait 头注同步记例外）；HTTP 关闭改 `context.WithDeadline(context.Background(), shutdownDeadline)` 复用同一 5s 总预算（checking 等待已耗尽时立即到期走错误分支，不挂死），注释与代码口径一致。
- 回归：新增 [app/r8_shutdown_budget_test.go](</D:/newC/work/submatrix/app/r8_shutdown_budget_test.go>) `TestR8ShutdownSharesSingleDeadline` 源码锚点（同一 deadline / 无独立 WithTimeout 5s / 无裸 c.Stop()，改回即红）；行为侧既有 `TestR4WaitCheckingIdle`/`TestR4StopCronAndWaitBounded` 仍绿。

### ③ app NEW-3 directTransport 死代码名实不符 — verdict=confirmed P3，本轮已修

- 改法：删除 [app/updater.go](</D:/newC/work/submatrix/app/updater.go>) 中与 newGitHubClient 完全等价的 newDirectGitHubClient 与零调用的 directTransport（连带去掉仅其使用的 net/http import），保留一条注释作为「go-selfupdate 无 HTTPClient 注入面、库默认 client 仍可能读 env」的唯一限制出处；探测调用点 detectLatestReleaseCtx 改直调 newGitHubClient，不改全局 env 的已达成半边不变。
- 回归：新增 [app/r8_updater_deadcode_test.go](</D:/newC/work/submatrix/app/r8_updater_deadcode_test.go>) 与 NEW-4 同条锚点断言两函数定义不得复活；既有 `TestR4DetectDoesNotClearProxyEnv` 仍绿。

### ④ app NEW-4 交接注释过期 — verdict=confirmed P3，本轮已修（纯注释）

- 改法：[app/monitor/memory.go](</D:/newC/work/submatrix/app/monitor/memory.go>) 三处对齐新语义：等待注改「先就绪、后重试绑端口 40s」；就绪文件注改「等待端固定 readyPathFunc(0)，pid 路径仅排查」；MarkReady 注改「唯一调用点在 net.Listen 重试循环之前，等绑成功才写就绪是死锁」。顺带把 defaultReadyPath 内一句「以 pid 路径优先」旧口径同步改正。零运行行为变化。
- 回归：同 ③ 锚点断言三处旧措辞不得回来；`go test ./app/monitor/ -run TestR9` 4/4 仍绿。

### ⑤ check NEW-1 proxy/group_fetch.go 入口清洗 — verdict=downgrade P3 fix-later（R7），本轮按 lead 点名提前修

- 改法：[proxy/group_fetch.go](</D:/newC/work/submatrix/proxy/group_fetch.go>) FetchGroupProxies 远程路与本地路在 MatchesProtocol 判定前无条件 `delete _state/_state_reason/skipped`，命中本组协议过滤才重写本程序 skipped 口径，口径与 check 层 sanitizeInboundState 总闸一致；在拉取总入口封住未来直调方可见面。
- 回归：新增 [proxy/group_fetch_sanitize_test.go](</D:/newC/work/submatrix/proxy/group_fetch_sanitize_test.go>) `TestFetchGroupProxiesStripsForgedState`——上游 YAML 伪造三键，未命中过滤的 ss 节点三键全无（修复前必红，已先验红后修复）、命中 http 过滤的节点被重写为本程序 skipped 且原因覆盖伪造值。

### ⑥ check NEW-2 CHECK-04 真实查询失败分支 — verdict=confirmed P3，本轮以测试补齐（并发改动已先行落地主体）

- 现状订正：动手期间并发改动已把三态映射抽为纯函数 applyLocVerdict 并在 TestR4CheckJobLocationThreeState 内补了 fn=nil 真实路径与纯函数三态断言（且自修一处 Result 指针笔误）；本轮不重复改 check.go 逻辑，只补尚未锁定的不变式部分。
- 回归：[check/r4_fix_now_test.go](</D:/newC/work/submatrix/check/r4_fix_now_test.go>) 新增 `TestR8CheckJobLocationRealQueryFailed`——必失败 Transport 驱动真实 GetProxyCountry 路径，断言 locQueryFailed、消费方不写 _state=skipped、无旗名计 Unknown 一次且 sum(geography)==alive_count。

### ⑦ PLATFORM-6/NEW-4 X bearer 无真实端点证据 — verdict=confirmed P2，本轮修可观测+门控测试，实测本体未做

- 改法：[check/platform/x.go](</D:/newC/work/submatrix/check/platform/x.go>) 注释补端点契约 URL 并写明仓内无实测留证；网络层失败加 Debug「端点不可达」、确定性 4xx 拒绝加 Warn「节点不可用或 bearer 失效」（只记状态码），区分两类失效且不改任何判定/重试语义。新增环境门控测试 [check/platform/x_live_test.go](</D:/newC/work/submatrix/check/platform/x_live_test.go>) `TestCheckXLiveRealEndpoint`：无 X_BEARER_TOKEN 时 Skip 并写明契约 URL，有值时以该值打真实端点留证、网络失败与确定性拒绝分别报。
- 未达部分：真实端点实测留证需可达网络与真实 token，本轮环境未执行（无 token 实跑为 Skip，已验），仍记 P2；若实测失败按 R7 升 P1 并更新 bearer。

### ⑧ check/mihomo.go 行尾污染顺带还原

- 改前确认：`git diff --ignore-all-space` 只剩既有 CHECK-06 逻辑差（删 bootstrap 两步、只写一次 DefaultResolver、不再覆写 SystemResolver），无未提交逻辑混入行尾还原。
- 操作：`sed -i 's/\r$//'`，CR 131→0；还原后 diff 收敛为同一 11 行逻辑差（2 insertions / 9 deletions），`git diff --stat` 由整文件翻转回到逻辑规模。

---

## 未修项及理由

| 条 | verdict | 不修理由 |
|---|---|---|
| check NEW-3 PLATFORM-1 仍合成样本 | downgrade P4（R7） | 两端均 fail-closed，后果只是 GPT 标签漏报（假阴性）、不产生错误产物；真实抓取样本替换合成样本属证据增强，非本轮 fix-now，已在 R7 记账待可达网络时补 |
| PLATFORM-6 真实端点实测本体 | confirmed P2（部分修复） | 本轮已补失效可观测与环境门控真实端点测试（无 token 时 Skip）；真正打一次真实 `guest/activate.json` 留证需可达网络与真实 bearer，本轮环境不具备，实测失败即升 P1 的处置留待有网络时执行，不在本轮伪造证据 |

## 验证结果（亲跑，PATH 加 C:/Users/Administrator/sdk/go1.26.5/bin）

- `go build ./...` → EXIT 0
- `GOOS=windows CGO_ENABLED=0 go build ./...` → EXIT 0
- `go vet ./app/... ./proxy/ ./check/ ./check/platform/` → 无输出 EXIT 0
- 定向测试全绿：proxy（StripsForgedState/LocalContent）、check（R8RealQueryFailed/R4ThreeState/SanitizeInbound/DistributeJobs）、check/platform（R4CheckXPostBearer/CheckXStatusSemantics/CheckOpenAI，Live 为预期 Skip）、app（ReleaseSettlesPending/SubVerifyThrottle/R8Shutdown/R8UpdaterDeadcode/R4WaitCheckingIdle/R4StopCron/DetectDoesNotClear）、app/monitor（TestR9 4/4）。未跑 app 全量（按纪律）。
- 行尾核对：13 个改动/新增文件 CR 均为 0；app/server.go 的 saveGroups/toggle 相关 diff 为任务外既有未提交改动，本轮未触碰。
- 未 commit。

# R8 残留修复：TEST-1~5 假绿改真断言 + HYG-02 行尾还原

- 基线：HEAD=`22ec1b5`，工作区含大量在途未提交改动（165 文件），本轮只碰下方文件。
- 写域：`save/template_loopback_r4_test.go`、`utils/notify_test.go`、`check/r4_fix_now_test.go`、`app/fixes_r4_appcore_test.go`、`check/r4_mihomo_dns_test.go`、`app/config_scheme_test.go`（仅行尾）、`check/check.go`（抽纯函数缝，行为不变）。未碰 `check/mihomo.go`、`.gitignore`、`go_build.ps1`。
- 验证：`PATH` 加 `C:/Users/Administrator/sdk/go1.26.5/bin` 后定向 `-run` 全绿（见末节）。

## 逐条改写与先红推导

### TEST-1 `save/template_loopback_r4_test.go`
- 改法：不再只测 `utils.IsLoopbackLiteralURL` 纯函数；改为真驱动 `fetchMihomoTemplate`——临时 `OutputDir` 放已知模板文件，回环字面量（127.0.0.1/localhost/[::1]）断言返回本地文件内容，公网 `.invalid` URL 断言走远程路径（不得读到本地内容、不得报"本地模板不可达"）。
- 先红推导：把 `save/save.go:89` 改回旧 `utils.IsLocalURL(source)` 后，公网 `.invalid` 被保守判本地 → 误读本地文件返回成功（断言"不得读到本地内容"红）或报"本地模板不可达"（断言"不得误入本地分支"红）。

### TEST-2 `utils/notify_test.go`
- 改法：新增 `captureServer` httptest 探针（记录收到的 `NotifyRequest`）+ 三条送达断言 `TestBroadcastNotifyDelivers`/`TestSendNotifyCheckResultDelivers`/`TestSendNotifyDetectLatestReleaseDelivers`，断言捕获到的 Title/Body 含预期检查结果/版本/下载地址；旧三条零断言仍在但不再是唯一覆盖。
- 先红推导：把 `SendNotifyCheckResult` 的 Body 拼装改空、或把 `broadcastNotifySync` 改成 no-op、或改坏标题来源 → 探针超时（`waitFor` Fatal）或内容断言红。

### TEST-3 `check/r4_fix_now_test.go`
- 改法：保留 panic 隔离断言；新增真实路径（`fn=nil`）：空 `NodeLoc` → `locPass`、带名单 + 不可达查询 → `locQueryFailed`；并抽纯函数 `applyLocVerdict`（`check/check.go` 新增，`checkJobLocation` 改为调用它，行为逐字不变）直接断言三态映射（查询失败/空国家放行、名单外拦截、命中写 `Result` 放行）。
- 先红推导：把 `applyLocVerdict` 改成恒 `locPass`（break 地区过滤）→ 名单外断言（期望 `locNotAllowed`）与查询失败断言（期望 `locQueryFailed`）必红。

### TEST-4 `app/fixes_r4_appcore_test.go`
- 改法：保留助手往返断言；源码锚点由"整文件含字符串"升级为限定 `tryUpdateOnce` 函数体内的顺序断言——快照在清除前、`defer` 恢复在快照后且在清除前注册。
- 先红推导：把 `snap :=` 挪到 `UnsetAllProxyEnvVars()` 之后（快照到已清除状态）或删/挪 `defer utils.RestoreProxyEnv(snap)` → 顺序断言 `snapIdx < deferIdx < unsetIdx` 必红；旧"含字符串"写法仍绿，新写法红。

### TEST-5 `check/r4_mihomo_dns_test.go`（降级项，补缺的半条）
- 改法：调用前先 `resolver.DefaultResolver = nil`（Cleanup 恢复），自定义 DNS 路径调用后断言非 nil 且 `!= oldDef`；无自定义 DNS 路径断言仍为 nil。前半 `SystemResolver` 不变断言保留。
- 先红推导：把 `SetupMihomoDNS` 改成 no-op（仅保留无自定义 return）→ 置 nil 后仍为 nil，`DefaultResolver 应非 nil` 断言必红；旧写法（未置 nil）仍绿。

## HYG-02 行尾还原
- `app/config_scheme_test.go`：`sed -i 's/\r$//'` 后 CR 162→0；`git diff --ignore-all-space --stat` 与普通 `git diff --stat` 一致，只剩 1+/1- 真实改动（样本密码 `'pw'`→`'pw-123456789'`）。
- `check/mihomo.go` 未碰（另一代理负责）；`.gitignore`/`go_build.ps1` 未碰未还原（12-15 在途，HYG-03 不计 R4）。

## CR 复核结果
| 文件 | 还原前 CR | 还原后 CR | diff |
|---|---|---|---|
| app/config_scheme_test.go | 162 | 0 | 普通与 `--ignore-all-space` 均 1+/1-，只剩真实改动 |

## 定向测试结果（PATH 加 go1.26.5/bin 后）
- `go test ./save/ -run TestTemplateBranchLoopbackLiteralOnly` — PASS（日志证公网 URL 走远程三策略）
- `go test ./utils/ -run 'TestBroadcastNotifyDelivers|TestSendNotifyCheckResultDelivers|TestSendNotifyDetectLatestReleaseDelivers'` — PASS×3
- `go test ./check/ -run 'TestR4CheckJobLocationThreeState|TestR4SetupMihomoDNSKeepsSystemResolver'` — PASS×2
- `go test ./app/ -run TestR4TryUpdateOnceRestoresProxyEnv` — PASS

## 实现真 bug 发现
- 无。TEST-3 为可测性抽 `applyLocVerdict` 纯函数缝，`checkJobLocation` 调用它，行为与原实现逐字一致，未改任何判定逻辑。

# R10 终局复验报告

- 工作目录：`D:\newC\work\submatrix`
- 执行时间：2026-12-16 19:50–19:51 (+08:00)
- Go 版本：`go1.27.0 windows/amd64`（PATH 追加 `C:/Users/Administrator/sdk/go1.26.5/bin`，工具链自动提升）
- 依据：`fix-subctl.md`（subctl NameBlocks 三态）、`fix-platform.md`（② X / ③ Netflix / PLATFORM-5 Gemini 记账）、`fix-credstrip.md`（④⑤⑥ 凭据剥离）
- 约束遵守：只验证不改源码；未 commit；未碰在途改动与 `converter/**`；本报告为唯一写入文件；⑤ 未跑 app 全量。

## 逐项结果

| # | 命令 | 退出码 | 结论 |
|---|---|---:|---|
| ① | `go build ./...` | 0 | PASS，无输出 |
| ② | `go vet ./save/... ./app/... ./utils/... ./cmd/... ./config/... ./check/platform/...` | 0 | PASS，无输出 |
| ③ | `go test ./cmd/... ./config/ ./save/ ./utils/ -count=1` | 0 | PASS，四包全 ok |
| ④ | `go test ./check/platform/ -run 'TestCheckX\|TestCheckNetflix\|TestR4' -count=1` | 0 | PASS，含新增子例全绿 |
| ⑤ | `go test ./app/ -run 'TestMarshalGroupsBlock\|TestR4\|TestSilentLogger\|TestSubVerify\|TestUpdateConfigRejects\|TestSaveGroups' -count=1` | 0 | PASS，定向用例全绿 |
| ⑥ | `GOOS=windows CGO_ENABLED=0 go build ./...` | 0 | PASS，无输出 |

## 关键输出证据

### ①②⑥
三项均无编译/静态检查诊断输出，退出码均为 0。⑥ 与 ① 同为全仓构建，仅目标平台/CGO 不同，交叉构建亦通过。

### ③
```
ok  github.com/Wenaixi/submatrix/cmd/subctl   0.522s
ok  github.com/Wenaixi/submatrix/config       0.355s
ok  github.com/Wenaixi/submatrix/save         0.862s
ok  github.com/Wenaixi/submatrix/utils        3.050s
```
覆盖 fix-subctl 的 `TestSaveConfigPreservesNameBlocksTriState`（含于 cmd/subctl 包测试）与 fix-credstrip 的 save/utils 新增用例。

### ④
定向子例全 PASS，含本轮新增反例：
- `TestCheckXStatusSemantics/200_空白_token` PASS（对应 ②：`{"guest_token":"  "}` → false）
- `TestCheckNetflixDetectsGeoBlockPage/200_空正文` PASS、`200_封锁语变体` PASS（对应 ③）
- `TestR4CheckXPostBearer`、`TestR4GeminiUnknownIsNoConclusion`、`TestR4OpenAICookiesRealShape`（4 子例）PASS
- `TestCheckXLiveRealEndpoint` SKIP（未设 `X_BEARER_TOKEN`，环境门控预期跳过，非失败）

### ⑤
定向用例全 PASS，包括：
- `TestMarshalGroupsBlockPreservesNameBlocksTriState`、`TestMarshalGroupsBlockParses`（subctl 同口径的 app 侧三态）
- `TestR4TryUpdateOnceRestoresProxyEnv`（⑥ 恒假包裹双闸修复点）、`TestR4StopCronAndWaitBounded`、`TestR4WaitCheckingIdle`、`TestR4ReloadFailureRollsBackMtime`、`TestR4ProxyEnvSnapshotRestoreRoundTrip`、`TestR4DetectDoesNotClearProxyEnv`、`TestR4DeferRecoverCheck`、`TestR4RecoverInCheckEntries`
- `TestSilentLogger*` 全组（RequiresCredential/SilencesValidInternal/AppWeb1/RejectsAPIKeyWhenNoSubscriptionKey/IgnoresAPIKeyWhenSubscriptionKeySet/EmptyConfigNeverSilences/UnmarkedAlwaysLogged/RejectsBearerLookalike）
- `TestSubVerifyThrottleLocksAfterFiveFails`、`TestSubVerifyThrottleCooldownExpires`
- `TestUpdateConfigRejects*`（DangerousSubURLScheme 4 子例、ShortSharePassword、EmptyContent、InvalidYAML、OversizedBody）
- `TestSaveGroups*`（TrimsNameAndToggleTrims、HandlerReportsWriteFailure、ReportsPendingReload、RejectsEmptyGroups）

日志中出现的 WARN/ERROR 行均为用例内预期拒绝/失败注入路径的正常输出，测试最终 PASS。

## 与修复报告的差异注记

`fix-platform.md` 记录当时 `go build ./...` 因 `app/share_handler.go:12 "regexp" imported and not used` 失败并归因于并行在途改动。本次复验时该文件已由 fix-credstrip 修复线（删除正则、改走 `utils.StripCredentialQueryParams`）落地，①②⑥ 均退出 0，该历史红灯已消除，非本轮引入、无需归因存续。

## 红项清单

无。六项命令退出码全部为 0，无 FAIL；④ 中 1 项 SKIP 为真实端点测试的环境门控跳过，不计红项。

## 是否可宣告十轮收口

可以宣告十轮收口。本轮三份修复（subctl NameBlocks 三态、X/Netflix 平台假阳性、凭据剥离④⑤⑥）对应的定向回归在全仓 build/vet/核心包测试/平台定向/app 定向/Windows 交叉构建六道门禁下全部复跑通过，未发现本轮引入的回归。PLATFORM-5 Gemini 一项按 fix-platform.md 结论为不可达内部路径、只记账不改行为，其既有断言 `TestR4GeminiUnknownIsNoConclusion` 在 ④ 中保持绿，不构成收口阻挡，但潜伏风险（未来调用方直传原始地区串）应在接线改动时先加 ISO alpha-2 严格校验。

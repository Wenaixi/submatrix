# R4 · APPWEB-1/3/14 修复记录

## 完成条数：3/3

### APPWEB-1 静默日志判据收窄（server.go）
- `silentLoggerMiddleware` 增加 `/group/` 前缀门：`/api/*` 一律记日志。
- `hasValidInternalCredential` 删除 `?token=` query 候选，仅认 `X-API-Key`/`Bearer` 头。
- 回归：`TestSilentLoggerAppWeb1`（query-only 记日志、/api 记日志、/group 头静默）+ 旧静默用例迁移到组端点。

### APPWEB-3 加密分享密码退避+强度（share_throttle.go 新建、share_utils.go、server.go）
- 新 `shareThrottle`（5 次/10 分钟窗口/5 分钟冷却，`allow` 预占/`fail` 计数/`success` 清零，`nowFn` 可注入），两入口（POST `/sub/verify`、URL 直带码）共用 `globalShareThrottle`，来源用 `getClientIP`。旧 60/min 固定窗口桶在密码比对路径已停用，分享下载桶不动。
- `updateConfig` ④a：`share-password` 非空具体值 <12 位（rune 计）拒绝并点名字段；启动路径仅 Warn。
- `config_scheme_test.go` 样本 `'pw'` → `'pw-123456789'`（12 位）防连带误伤。
- 回归：`TestSubVerifyThrottleLocksAfterFiveFails`、`TestSubVerifyThrottleCooldownExpires`、`TestUpdateConfigRejectsShortSharePassword`。

### APPWEB-14 组名修剪写回（server.go）
- 保存循环改带下标，`g.Name = trimmed` 写回；`toggleGroupHandler` 入参先 `TrimSpace` 再匹配。
- 回归：`TestSaveGroupsTrimsNameAndToggleTrims`。

## 验证
- `go build ./...` 通过（首次 proxy 未用 import 已由同批改动消除，复跑 BUILD_DONE 无报错）。
- `go test ./app/ -run '<新测试>|<静默旧用例>' -count=1` 全部 PASS（26.19s）。
- `go vet ./app/...`：仅 `app/fixes_r4_appcore_test.go:16` 未用 import（另一代理写域，非本批）报错，本批文件无 vet 报错。
- 行尾：本批文件 CR=0（`config_scheme_test.go` 曾被改 CRLF，已还原 LF）。

## 冲突
无与另一代理同函数冲突：`ensureCredentials` 仅追加 Warn，未碰 `app.go/cron/updater/monitor/gui/atomicfile/config`。`proxy/group_fetch.go` 首次构建的 `regexp` 未用 import 属他人在途改动，复跑已消失，未碰。
未 commit。

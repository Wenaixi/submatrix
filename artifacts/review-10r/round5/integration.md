# R5 集成报告（唯一集成小修人）

工作目录 `D:\newC\work\submatrix`。依据任务单按序执行：先读 `round4/glue.md`、`round4/check.md` 残留/冲突节，再全仓基线、消解冲突、裁定建议、前端验证、git 自查。未 commit、未 push；未改 `artifacts/review-10r/round4/*`；未碰 `converter/**`（其 diff 为既有在途改动，见 §6）。

## ① 每项命令与真实结果

环境：`go version go1.27.0 windows/amd64`（PATH 加 `C:/Users/Administrator/sdk/go1.26.5/bin`，工具链自动升级）。

| # | 命令 | 退出码 | 结果 |
|---|---|---|---|
| 1 | `go build ./...` | 0 | 全仓构建通过，无输出 |
| 2 | `go vet ./...` | 0 | 全仓 vet 通过，无输出（无需按包拆） |
| 3 | `GOOS=windows CGO_ENABLED=0 go build ./...` | 0 | 通过 |
| 4 | `GOOS=darwin CGO_ENABLED=0 go build ./...` | 0 | 通过（GLUE-1 darwin 格转绿，见 §2c） |
| 5 | `go test ./check/ ./check/platform/ -run 'TestR4\|TestCheckJobLocation\|TestCheckOpenAI\|TestCheckX\|TestNameBlock\|TestDistributeJobs' -count=1` | 0 | check ok 0.502s、check/platform ok 0.292s |
| 6 | `go test ./proxy/... ./save/ ./config/ ./utils/ -count=1` | 0 | proxy 3.001s / proxy/parse 1.096s / save 2.542s / config 0.180s / utils 4.301s 全 ok |
| 7 | `go test ./app/ -run 'TestR4\|TestSilentLogger\|TestSubVerifyThrottle\|TestUpdateConfigRejectsShortSharePassword\|TestSaveGroupsTrims\|TestRedact' -count=1` | 0 | ok 8.610s（appcore+appweb 新增用例全绿；未跑 ./app/ 全量，遵任务单禁令，避慢 bcrypt） |
| 8 | `go test ./app/monitor/ -run TestR9 -count=1` | 0 | ok 2.120s |
| 9 | `go test ./utils/ -run 'TestIdentityStillStale\|TestSelectStale\|TestPurgeGrace\|TestProcessAlive\|TestRedactNotify' -count=1` | 0 | ok 1.740s |
| 10 | `go test ./assets/ -count=1` | 0 | ok 1.385s |
| 11 | `go test ./cmd/subctl/ -count=1` | 0 | ok 0.210s |
| 12 | `go test ./webui/ -count=1` | 0 | ok 0.202s |
| 13 | `cd frontend && npx vite build` | 0 | built in 3.08s，产物写入 `webui/static/dist/`（app.js 220.73 kB） |
| 14 | `node scripts/check-naming-preview.mjs` | 0 | 通过 59 项，失败 0 |
| 15 | `npx tsc --noEmit` | 0 | 无输出，退出 0 |

前端先后顺序核对（脱节陷阱）：`webui/static/dist/app.js` 时间戳 2026-12-16 18:51:02 晚于源码 `GroupDetailDrawer.tsx` 18:46:11，R4 前端代理已 `vite build` 在先；本轮复跑 vite build 后再次重写产物，Go 构建结果（#1）在 vite 之后不变绿——顺序正确（vite build → go build），无脱节。

## ② 集成小修清单（本轮实际改动）

**0 项代码小修。** 两处报告中的红格在 R4 收口时已被同批代理自行消除，本轮重读 live 代码确认现状正确，未做任何代码编辑（符合任务单「只做最小集成修，不要重做任何条目逻辑」）。

逐项裁定如下：

### 2a. proxy/group_fetch.go:7 "regexp" imported and not used — 已由 proxy-save 代理消除，非本轮所修

- 现场：文件 imports（L3-12）为 `fmt/log/slog/neturl/strings/config/parse/utils`，无 `regexp`。grep 全文件 `regexp` 零命中。
- `groupArtifactPath` 未被删除，而是被收敛：`proxy/group_fetch.go:479 var groupArtifactPath = config.GroupArtifactRelPath`，`config/group.go:586` 为唯一正则定义（PROXY-4）。消费点 L486 `groupArtifactPath.MatchString` 仍在，引用完整。
- glue.md 冲突①所述「删除 groupArtifactPath 后遗留 import」是 R4 并行中途快照；proxy-save 在 PROXY-4 同步删了空出的 import（其报告 L17 自述）。不存在残留引用，无需恢复逻辑。
- 本轮动作：仅重读确认 + grep 核对，零编辑。darwin 格随之转绿（#4）。

### 2b. app/server.go:151 类型错误 — 已由 GLUE-11 接线正确落地（gin 版），保留

- 现场：`app/server.go:151-154` 为 `fs.Sub` + `router.Group(StaticPrefix)` + `staticRouter.Use(webui.CacheControlGinMiddleware())` + `StaticFS("/", http.FS(staticSub))`。
- 类型核对：`webui.CacheControlGinMiddleware()` 返回 `gin.HandlerFunc`，可直接 `Use`；`StaticFS` 收 `http.FileSystem`，`http.FS(staticSub)` 正确。proxy-save 报告的「`webui.CacheControlMiddleware` 类型不匹配」是 GLUE-11 落地中途的 Handler 型签名，glue 已改为 gin 版收口（glue.md L49-51 自述）。
- 判定：GLUE-11 三行属必要接线（中间件本体在 `webui/cache.go`，`app/server.go` 仅挂载），逻辑闭环（`StaticCacheHeader` 分档 + gin 中间件 + 备用 `CacheControlMiddleware`）。保留，在此写明。
- 验证：`go build ./...` #1、`go vet ./...` #2、`go test ./webui/` #12 全绿。

### 2c. darwin 红格归因

仅 `regexp` 一处导致（glue.md L69 自述「仅一处」）。该 import 已被 proxy-save 删除，本轮复跑 `GOOS=darwin CGO_ENABLED=0 go build ./...` 退出 0，无其他 darwin 专属错误。

## ③ 仍红项与归因（既有 vs 本轮引入判别）

本轮基线（#1-#15）**无红项**。判别法（留给 R6/R8）：

- 本轮引入（mine）：本轮对代码零编辑，故任何新红不可能归因于本轮；产物侧仅 `vite build` 重写 `webui/static/dist/*`，与 R4 前端产物逐字一致性由 `git diff webui/static/dist/` 核对（构建确定性，非手改）。
- 既有（R4 前及 R4 并行中途）：glue.md 冲突①（regexp）、proxy-save.md L49（app/server.go:151 中途签名）均为「某代理落盘中途、另一代理读到的快照」，收口后均已绿。R6 复审若再见红，先 `git stash` 回基线复跑同命令：stash 后仍红 = 既有；stash 后转绿 = 本工作区改动引入。

仍记账未修（非红、非本轮范围）：

- **CHECK-01a 拉取层清洗（见 §4 裁定建议）**：`FetchGroupProxies` 非检测直调方仍可见伪造键，本轮只建议不扩修。
- **GLUE-9 第二步**：行级编辑替整 Marshal 维持留账（§5）。

## ④ 裁定建议：CHECK-01a 拉取层是否补清洗（只建议，不在本轮扩改）

问题：check 代理已在 `distributeJobs` 总闸（`check/check.go:813` `sanitizeInboundState`）无条件剥离 `_state/_state_reason/skipped` 再按本组协议过滤写回，远程+本地+历史三路检测路径全覆盖。但 `proxy.FetchGroupProxies` 的直接调用方仍可能看到上游伪造键。

消费方证据（grep 全仓生产调用，两条）：

1. **正式检测链**：`check/check.go:364` 调 `FetchGroupProxies`，结果必经 `distributeJobs` 总闸清洗——伪造键无落盘、无出口（save 层另有 `stripInternalState` 剥离）。✅ 已防护。
2. **导入预检链**：`app/group_preview_api.go:72` 调 `ProbeGroupSources`，返回 `[]ProbeResult{Kind,Ref,OK,Nodes,Error,FailKind,FailedNodes}`——**纯计数结构，不含节点 map 本体**（`proxy/group_fetch.go:55-95` 只回 `len(nodes)` 与失败计数）。伪造键在此无可见面。✅ 无暴露。
3. 其余 `FetchGroupProxies` 命中均为测试文件（`proxy/*_test.go`、`check/fetching_flag_test.go`），无生产消费方。

结论：**当前无生产消费方能看到伪造键，总闸方案在现调用图下闭环。** 但 `FetchGroupProxies` 是导出函数，未来新增直调方（尤其若预检改回传节点明细）会静默绕过总闸——这正是 decision-check.md:18 原要求「两入站处清洗」的防御纵深意图，当时因写域落在 check 而未落地 proxy。

建议（fix-later，R8 排期）：在 `proxy/group_fetch.go` 的远程与本地两路入站汇合点（或 `FetchGroupProxies` 出口前）补 3 行 `delete` 清洗，与 `sanitizeInboundState` 同口径（`_state`/`_state_reason`/`skipped` 三键无条件删除，过滤标记仍由 check 层写回），并补一条「直调 FetchGroupProxies 断言三键全无」回归。本轮按任务单不扩改，标注 fix-later：无风险一行级防御，但跨 proxy 写域、且需与 check 层双写口径对齐确认后同批落地，避免两处清洗语义漂移。

## ⑤ GLUE-9 第二步维持留账确认

glue.md GLUE-9 节 + 冲突④ 记录完整：第一步（`Sync` + 唯一备份名 + 显式报错）已闭环并有 `TestSaveConfigBackupUniqueAndValid`；第二步（行级键编辑替整 struct Marshal，保注释/未知键）落点 `cmd/subctl/main.go saveConfig`，需重建 `set`/`groups toggle` 路径语义（嵌套块与切片字段），`main.go` 注释已声明当前整 Marshal 为已知限制。本轮确认记录无缺失，维持留账，未做。

## ⑥ git 自查（行尾污染与改动总览）

- `git status --short`：已修改 165 个跟踪文件 + 未跟踪新增（R4 各代理新测试与 `webui/cache*.go`、`artifacts/review-10r/` 等）。全量清单过长，此处只给判据与本轮相关项。
- `git diff --stat`：165 files changed, +6214/-3264。`git diff --ignore-all-space --stat`：162 files, +5571/-2621。差值集中在既有大改文件（`proxy/proxies.go` 删 891 行、`proxy/fetch.go`、`proxy/group_fetch.go`、`app/server.go` 等 R4 条目本体），**无整文件行尾翻转特征**（无单文件 ±整文件行数异常）；关键文件 `proxy/group_fetch.go`、`app/server.go`、`webui/cache.go`、`check/check.go` CR 计数均为 0，LF 未污染。普通 diff 与 ignore-all-space diff 行量同量级，符合 R4 各代理「已自查 LF」声明。
- `converter/**`：`git diff --stat converter/` 显示 9 文件 +241/-40（`processor/filters.go`、`producer/singbox.go`、`producer/uri.go`、`script/*` 等）——系既有在途改动，与 R4 六路及本轮均无关。本轮零触碰、零还原（未执行任何 converter 写操作）。
- 未 commit、未 push；`artifacts/review-10r/round4/*` 未改（仅新增本文件于 round5）。

## ⑦ R6 复审应重点看的 5 处

1. **`proxy/group_fetch.go` PROXY-4 收敛是否真闭环**：`groupArtifactPath = config.GroupArtifactRelPath`（L479）引用方向与 history 判定表（相对/同源绝对/外站绝对三形态）注释是否与 `config/group.go:582-588` 一致；`TestValidateRuntimeConsistencyPROXY4` 与 `TestValidateSubURLPROXY4` 双侧口径是否仍对齐。曾出现中途半成品快照（regexp 红），重点防同类半成品测试固化错误口径。
2. **`app/server.go:151-154` GLUE-11 接线与 `webui/cache.go` 分档表**：入口/html `no-cache`、`/chunks/` 长缓存是否与 vite 产物实际路径一致（chunks 目录在 `webui/static/dist/chunks/`，请求路径含 `/static/dist/chunks/`——`StaticCacheHeader` 用 `strings.Contains(path, "/chunks/")` 命中，需确认真实请求路径形态）；中间件只挂静态组、无全局副作用。建议起真实进程 `curl -sI` 冒烟（glue 未实跑）。
3. **CHECK-01a 总闸与拉取层双口径（§4）**：`check/check.go:813` 的 `sanitizeInboundState` 三键删除 + 本组过滤写回，是否与 `save` 层 `stripInternalState`、历史池 load 清洗三口径一致；新增直调方时拉取层 fix-later 是否已排期。伪造键用例在 `check/r4_fix_now_test.go:TestR4SanitizeInboundStateStripsForged`，但 decision 原要求的两入站处用例（远程/本地各一条断言 `FetchGroupProxies` 出口三键全无）仍缺——R6 应确认缺口登记。
4. **`app/` 包两处并行同文件改动（appcore 监听 goroutine × appweb 静默日志/凭据）**：`initHTTPServer` 同函数内两代理改动交错（APPCORE-02 绑端口重试段 + APPWEB-1 `silentLoggerMiddleware`/GLUE-11 挂载段），重点核对 `MarkReady` 与绑端口解耦注释、就绪文件校验（pid+时间戳）与重试循环无死锁窗口；APPWEB-3 的 `shareThrottle` 来源 `getClientIP` 口径与登录限流一致性。
5. **前端产物与源码同源性**：`vite build` 后 `webui/static/dist/app.js` 含 FRONTVIEW-02 文案「命名与打标不生效」，且 `namingPreviewCore.js` 注释与 `OriginDefaultConfig` 默认七块同源（front.md）；`tsc --noEmit` 本轮退出 0（CLAUDE.md §32.5 既有红灯未复现），R6 deploy 前须确认镜像构建顺序为 vite build 在 go build/docker build 之前（第 7/20 节陷阱），否则旧产物进镜像。

# R6 复审 — glue + front（只审不修）

依据：`round3/decision-conv-glue.md`、`round3/decision-front.md`（fix-now 定级与确切修法）、`round4/glue.md`、`round4/front.md`（落地记录）。本轮逐项核 `git diff HEAD`（HEAD=`22ec1b5`，全部改动未提交）并实跑交叉编译、回归测试、前端重建与三态序列化探针。未改源码、未 commit；唯一写入为本文件。

统计：**pass 8 / partial 2 / fail 1**（共 11 条：GLUE-1/2/4/5/6/7/8/9/11、FRONTVIEW-01/02）。新问题 NEW-1（FRONTVIEW-01 落盘回写破坏 nil 语义，P1）、NEW-2（.dockerignore 重复/误伤风险，P3）、NEW-3（前端孤儿 chunks 堆积，P3）。

## GLUE-1 [P1] CI 无 Windows 矩阵 — verdict=pass

- 证据：`.github/workflows/ci.yml` 新增 `cross-compile` job，`strategy.matrix.goos=[windows, darwin]`、`fail-fast: false`、`runs-on: ubuntu-latest`、`env GOOS=${{ matrix.goos }}` + `CGO_ENABLED: "0"`，步骤 `go build ./...` + `go vet ./...`，与决策文件 §GLUE-1 确切修法逐项一致；顶层 `permissions: contents: read` 顺手落 GLUE-17 零成本项。`docker.yml` 未动（仅 checkout 版本对齐，与本条无关）。
- CI 等价性：本机复跑 `GOOS=windows CGO_ENABLED=0 go build ./...`（exit 0）、`GOOS=windows go vet ./...`（exit 0）、`GOOS=darwin CGO_ENABLED=0 go build ./...`（exit 0）、`GOOS=darwin go vet ./...`（exit 0）、linux `go build ./...`（exit 0）——与 CI 两条命令等价且全绿。round4 记的 darwin 红 `proxy/group_fetch.go:7 'regexp' imported and not used` 已在当前工作区自愈（diff 删掉 `"regexp"` import 与 `groupArtifactPath` 变量，文件头已无该 import，`grep regexp\.` 在该文件零命中），不再挡 darwin 格。
- 覆盖面：windows 活路径 `utils/callback_proc_windows.go`（`//go:build windows`，Job Object）、`utils/processlist_windows.go`、`utils/memlimit_windows.go`，`GOOS=windows go build ./...` 必带它们编译，类型/符号错误会在 CI 红。darwin 格当前仓内无 `*_darwin.go` 文件（`ls utils/*darwin*` 为空），属前瞻覆盖、无害。
- 保留意见（不降级）：CI 用 `ubuntu-latest` 交叉编译而非 windows runner，与决策选定方案一致（本仓已无 cgo）；能抓类型/符号错误，抓不到 windows 专属运行时问题（如路径分隔符实测），决策已明示接受此取舍。

## GLUE-2 [P2] .dockerignore 漏孤儿临时文件与嵌套敏感文件 — verdict=partial

- 已修部分：`.dockerignore` 末尾追加决策清单全集——`config/.subctl-*`、`config/*.tmp-*`、`**/*.tmp`、`**/.env`、`**/.env.*`、`!**/.env.example`、`!**/.env.example`、`*.pem`、`*.key`、`**/*.pem`、`**/*.key`，且文件顶部另加根目录 `.env`/`.env.*`/`!.env.example` 三行。既有 `config/auth.json` 等与源代码保护注释未动。
- 降级原因：①round4 自认未实跑 `docker build --target builder`，纯文本核对；本轮亦无 docker 复跑，`COPY . .` 上下文是否真排除只能靠规则阅读——规则本身正确（`**/*.tmp` 与 `config/*.tmp-*` 均能命中原子写残留名 `config.yaml.tmp-123`/`config/.subctl-x.tmp` 形态），但无构建证据。②新增风险见 NEW-2：`**/*.tmp` 会连带排除合法的 `*.tmp` 源文件/测试夹具；`!.env.example` 与 `!**/.env.example` 两条否定行并存，其中根目录否定可被后续 `**/.env.*` 再次吞掉（dockerignore 否定行只对其后规则生效的语义下顺序敏感，本文件根规则在前、`**` 规则在后，根目录 `.env.example` 的最终命中需实测）。现行命中关系无实证，故 partial。

## GLUE-4 [P2] notify 原始 proxyURL（含口令）进日志 — verdict=pass

- 证据：`utils/notify.go` 的 `getClient` 无效代理 Warn 行由 `"proxy", proxyURL` 改为 `"proxy", redactNotifyURL(proxyURL)`，复用同文件既有脱敏函数（sibling 行另两处已在用），未新写脱敏逻辑，符合决策「复用 :79-92 既有函数」。
- 回归：`utils/notify_test.go` 新增 `TestRedactNotifyURLStripsPassword`（断言脱敏后不含口令、`getClient` 回退不断）；本轮实跑 `go test ./utils -run 'TestRedactNotifyURL|TestIdentityStillStale|TestSelectStale|TestProcessAlive' -count=1` → ok。

## GLUE-5 [P2] stale-instance PID 复用可误杀无辜进程 — verdict=pass

- 证据：`utils/instance.go` 新增 `sameInstanceIdentity`（exe 规范化相等 + cmdline 解析出的 `-f` 路径必须为绝对路径且规范化相等；相对路径判不可验证直接 false，不以本进程 cwd `filepath.Abs` 硬比——决策③兑现）与 `identityStillStale`（重新枚举、PID 仍在且身份仍匹配才放行，枚举失败保守中止）；`terminateStaleInstance` 在发 `Signal` 前重验一次、宽限期每轮重验、强杀（`Kill`）前再验一次，身份变即 Warn 中止。身份判定复用 `selectStaleInstances` 的 exe+cmdline 口径（`normalizeInstancePath`/`configPathFromCmdline`），未新造第三套口径，符合决策「改共享判定」。
- 回归：`utils/instance_grace_test.go` 新增 `TestIdentityStillStaleRejectsRecycledPID`（接缝注入假清单：身份变拦截、相对路径拦截、一致放行、PID 消失判死）；本轮实跑 `go test ./utils -run 'TestIdentityStillStale|TestSelectStale|TestProcessAlive|...' -count=1` → ok，`GOOS=windows go vet ./utils/...` → exit 0。
- 残余窗口（可接受）：信号发出后到强杀前仍存在秒级 PID 回收窗口，窗口内每轮枚举复验已把暴露面压到「枚举间隔内且中间无复验点」——与决策②「信号与 Kill 前各重验一次」完全一致，不构成降级。

## GLUE-6 [P2] PowerShell 子进程无超时 — verdict=pass

- 证据：`utils/processlist_windows.go` 改 `exec.CommandContext` + `context.WithTimeout(processEnumTimeout=5s)`，常数集中定义、超时走既有错误路径（枚举失败只记错、不杀清单外进程）；`utils/instance.go` 宽限期枚举刷新加地板 `purgeReenumInterval=500ms`，不再每 100ms spawn 一个 PowerShell，存活判断改走身份快照复验（`identityStillStale`）。与决策两项逐条对应。
- 回归：注入接缝 `listInstancesForPurge` 测试绿（同上）；本轮 `go test ./utils -run 'TestPurgeGrace|...' -count=1` → ok。`TestProcessAliveTodayDeadPID` 本机枚举真实路径仍走 PowerShell（约 4.1s 返回但被既存的单对象 JSON 解码问题 Skip），存量问题非本改动引入、不降级，但记 NEW 观察（见 NEW-3 附注）。

## GLUE-7 [P2] MMDB 固定 .tmp 名且无 Sync — verdict=pass

- 证据：`assets/maxmind_db_process.go` 删两处固定 `.tmp` 名；解压路径改 `os.CreateTemp(dir, base+".tmp-*")` → 写 → `file.Sync()` → Close → 在临时文件上 `validateMMDBForPath` → `publishMMDBAtomically`（Rename + 目录 Sync）；在线安装改 `downloadToUniqueTemp`（唯一临时名 + 下载后二次 Sync）→ validate → 同一原子发布。顺序与 `app/atomicfile.go`（唯一临时 + Sync + validate + Rename + 目录 Sync）同序同语义，校验判据只搬位置。附带新增族校验（Country/ASN）属同批加固，不改变既有体积+可打开判据。
- 回归：新增 `TestDecompressEmbeddedMMDBNoFixedTmpAndConcurrentSafe`（并发解压后库可打开、无固定 `.tmp` 残留）；本轮实跑 `go test ./assets -count=1` → ok（含截断下载保留旧库断言）。

## GLUE-8 [P2] subctl get 切片字段原样打印订阅 token — verdict=pass

- 证据：`cmd/subctl/config_cmds.go` 的 `maskSensitiveValue` 改分流——标量走既有 fast-path（敏感键脱敏、普通字符串剥 URL query）；slice/map/struct 一律经 `yaml.Marshal → Unmarshal → redactYAMLValue` 递归脱敏（敏感键整值替换 + 字符串剥 query），不再按路径形状分流，不复制脱敏逻辑。`get sub-urls`/`get groups.0.urls` 两路径均落 slice 分支，`?token=` 必剥。额外：无参整段 `get` 与容器路径默认脱敏、`--raw` 才明文，方向正确不误伤标量 `get`。
- 回归：新增 `cmd/subctl/config_cmds_mask_test.go::TestMaskSensitiveValueRedactsSliceURLs`（切片 token 剥离断言 + 标量敏感/普通行为不变）；本轮实跑 `go test ./cmd/subctl -count=1` → ok。
- 注：`redactYAMLValue` 对敏感键整值替换用 `maskKeyForCLI(fmt.Sprint(val))`，切片内敏感键值若为非标量会先 Sprint 再打码，输出仍不含原值——无泄漏面，不降级。

## GLUE-9 [P2] subctl saveConfig 有损重写 + 无 Sync + 秒级备份可被覆盖 — verdict=partial

- 第一步（本轮范围）已闭环：`cmd/subctl/main.go::saveConfig` 写临时文件后 `tmp.Sync()` 再 Rename、Rename 后目录 Sync（同 `app/atomicfile.go` 顺序，Windows 目录 Sync 失败忽略）；备份名改纳秒粒度 `20060102-150405.000000000`（同秒两次不互覆，测试有 Glob 断言）；备份源在目标存在时读失败改为显式报错中止保存，Stat 其他错误同样中止；备份写入走 `writeFileSync`（Sync 后才算成功）。回归 `cmd/subctl/saveconfig_glue9_test.go::TestSaveConfigBackupUniqueAndValid` 本轮实跑 `go test ./cmd/subctl -count=1` → ok。
- 降级原因：决策把本条拆两步——第一步 Sync/唯一备份/显式报错（「本轮」），第二步行级键编辑替代整 struct Marshal 保注释/未知键（「同条跟进，改 subctl 保存路径时完成」）。round4 明示第二步未做、理由为 set/groups toggle 两处调用面均依赖整 struct 回写模型，一次性替换风险高。后果客观仍在：每次 `subctl set` 仍会抹掉配置注释与 struct 外键（`main.go` 注释自认已知限制）。按决策原文第二步不属本轮强求，故 partial 而非 fail；但「已修」口径不得写成全条闭环，须在台账保留第二步未决项。

## GLUE-11 [P2] 入口 js 固定未哈希名 + embed 零 modtime — verdict=pass

- 证据：中间件本体在新文件 `webui/cache.go`（`StaticCacheHeader` + `CacheControlGinMiddleware` + `CacheControlMiddleware` 备用 HTTP 版）；`app/server.go` 静态挂载处由 `router.StaticFS(StaticPrefix, http.FS(staticSub))` 改为分组三行接线——`staticRouter := router.Group(StaticPrefix)` + `staticRouter.Use(webui.CacheControlGinMiddleware())` + `staticRouter.StaticFS("/", http.FS(staticSub))`（另有两行注释，非逻辑行）。分档口径与决策一致：入口固定名 `app.js/login.js/setup.js/share.js` 与全部 `*.html` → `Cache-Control: no-cache, must-revalidate`；路径含 `/chunks/` → `public, max-age=31536000, immutable`；其余（css/png）不覆盖。未改 vite 入口命名与 templates 引用（哈希入口属 GLUE-10 更大改造），与决策「最小且不拆模板生成管线」一致。
- 无副作用核查：①`StaticCacheHeader` 纯字符串函数、中间件只在表头为空时跳过、非空时 `c.Header` 覆盖——静态组内无其他 Cache-Control 来源（gin StaticFS 本身不写该头），无双写冲突；②分组名与原 `router.StaticFS(StaticPrefix=...)` 同前缀、同 FS，后续路由（`registerStaticRoutes`、`/admin`、`/api`）注册顺序与前缀不变；③`?v=` 剥除叶子（login 模板）走 templates FS 非 StaticFS，不经此组，不受影响；④命中规则按 `path.Base` + 小写后缀，`*.html` 在 chunks 子目录下不存在，优先级（入口名 → html → chunks）无冲突路径。
- 回归：`webui/cache_test.go` `TestStaticCacheHeader`（11 条路径分档断言）+ `TestCacheControlMiddlewareSetsHeader`；本轮实跑 `go test ./webui -count=1` → ok，`go build ./app/ ./webui/`（含 linux 全量 build）→ exit 0。端到端 `curl -sI /static/dist/app.js` 冒烟未实跑（需起进程；中间件为写头纯函数，分档表已单测覆盖），不降级。

## FRONTVIEW-01 [P1] 默认七块后端补齐 vs 迁移/显式空语义 — verdict=fail

- 已兑现部分：`config/config.go` 的 `OriginDefaultConfig.NameBlocks` 已补默认七块（country→countryTag→index→speed→platform→isp→custom），顺序与 `namingPreviewCore.js:33-41 DEFAULT_NAME_BLOCKS` 逐项一致；`loadConfig`（`app/config.go:46`）浅拷贝该默认后 Unmarshal——本机实测探针：无 `name-blocks` 键 → 七块保留；组级 `name-blocks: []` → 覆盖为空；自定义 2 块 → 整体替换不追加；迁移路径（`app/config_migrate.go:142`）只合成块写盘且写前解析校验，写过的块在下次 Unmarshal 时整体覆盖默认，幂等。前端徽标已改 `effectiveBlocks.length > 0 ? 1 : 0`，两处假注释已改述。`config/name_blocks_test.go::TestOriginDefaultNameBlocks` 本轮实跑 PASS。
- 判 fail 的实测证据（探针复现，非推测）：`GroupConfig.NameBlocks` 的 yaml/json tag 无 `omitempty`（`config/group.go:242`），goccy `yaml.Marshal` 把 nil 切片输出为 `name-blocks: []`、JSON 输出 `null`。每次前端「保存分组」经 `marshalGroupsBlock`（`app/config_migrate.go:1159`，`saveGroupsHandler`/`toggleGroupHandler` 两入口共用）整段重写 groups 块，未触碰的组 nil 块被写成显式 `[]`；重载后 `EffectiveNameBlocks()` 返回 nil（走旧 switch），即用户未动过块列表的组在保存后静默切回旧命名规则，与抽屉预览的默认七块分叉——正是本条要消灭的「预览说七块、落盘走旧规则」，换了个触发点复发。`toggleGroupHandler` 的磁盘解析路径同样中招（组从磁盘读出为 nil → marshal 写回 `[]`）。另注意 `name-blocks: null`（顶层显式 null）经浅拷贝 Unmarshal 后保留默认七块（探针实测），与组级 null 的「继承」语义一致，此支无问题；问题仅在上述落盘回写支。
- 根因定位：前端 `newGroupTemplate`/草稿侧三态守得住（`resolveDraftBlocks`：undefined→未配、[]→显式空，且注释中已正确记录 `NameBlocks` 的 yaml tag 语义），后端序列化侧无 `omitempty` 守不住。修法方向（本轮只审不修，记 NEW-1）：给 `NameBlocks` yaml/json tag 加 `omitempty`（JSON 端须确认 `groups` GET 下发 nil→字段省略后前端三键兜底读不到值时 `??` 解析仍为 undefined 三态成立），或 `marshalGroupsBlock` 前对 nil 块组跳过该键。加 tag 前必须复跑本条三态探针 + `TestOriginDefaultNameBlocks`。

## FRONTVIEW-02 [P1] 免检时命名区死编辑 + 预览生成探测标签 — verdict=pass

- 证据：`frontend/src/views/groups/GroupDetailDrawer.tsx` 命名 `Section` 以已有 `checkAlive` 变量为门，`false` 时只渲染与探测区同样式的一行说明（「免检模式仅直连放行节点，命名与打标不生效」），整块折叠块编辑/分隔符/预览；`true` 时原样渲染。`namingPreviewCore.js`/`namingFieldsFromDraft` 未改短路逻辑，与探测区（`:820-825` 同口径）一致。免检时块配置仍保留在草稿中不写坏，开测活即恢复；bundle 经 grep 确认含该文案（`app.js` 命中 1 次）。
- 回归：`node frontend/scripts/check-naming-preview.mjs` 本轮实跑 59 项全过；`npx vite build` 成功（1612 modules）。按决策「/browser 实测」项未在本轮浏览器复跑，代码路径上门控条件单一（`checkAlive` 布尔）、无状态副作用（不写草稿、不触 baseline），故 pass。

## 前端产物是否经 vite build 生成（横切核查）— 结论：是，未见手改

- `frontend/vite.config.ts` outDir 指向 `webui/static/dist`，入口固定名 `entryFileNames: ${chunk.name}.js`、chunks 哈希 `chunks/[name].[hash].js`，`emptyOutDir: false`（GLUE-16 既有取舍、多入口共享目录所致）。
- 本机 `npm --prefix frontend run build`（`tsc && vite build`）5.58s 成功，产物逐字节复现已提交的 `app.js`/`login.js`/`setup.js`/`share.js`、`index.html`、`auth/*.html` 及三份哈希 chunks（`AuthShell.BUgEDeCg.js`、`ErrorBoundary.ze6wwTTX.js`、`auth.BzZZIqSi.js`）——mjs/tsc 均 exit 0，重建后 `git status` 对 dist 仅剩任务开始前既有的修改态，无本轮重建新增差异。`app.js` 开头即 `import ... from "./chunks/ErrorBoundary.ze6wwTTX.js"` 的标准 Rollup 形态，含 `命名与打标不生效`/`免检模式仅直连放行节点` 两串（各 1 次），与源码同步。判定：产物由构建管线生成，无手改痕迹。
- 唯一瑕疵见 NEW-3（孤儿 chunks），不影响本结论。

## 新问题

### NEW-1 [P1] nil 块经后端保存回写成显式 []，未触碰组静默回旧规则（见 FRONTVIEW-01 fail）

- 位置：`config/group.go:242`（tag 无 omitempty）、`app/config_migrate.go:1159 marshalGroupsBlock`、`app/server.go:1786/1923` 两保存入口、`app/server.go:1614 getGroupsHandler`（JSON 下发 null）。
- 触发：任意终端经 WebUI 保存分组（哪怕只改了优先级）→ 未触碰组的 `NameBlocks=nil` 被 marshal 写成 `name-blocks: []` → 重启/重载后该组走旧 switch，前端抽屉仍按全局默认七块预览。用户配置无旧四键、无现成块时首次保存即触发，无需改块。
- 修复建议（只审不修，仅记方向）：①`NameBlocks` tag 加 `omitempty`（yaml+json），并复跑三态探针确认 GET 下发省略字段后前端 `resolveDraftBlocks(undefined)` 仍判未配；②或 `marshalGroupsBlock` 内对 nil 块组不写该行。落地须补一条「保存→重载→EffectiveNameBlocks 仍七块」回归。

### NEW-2 [P3] .dockerignore 否定行顺序与 `**/*.tmp` 过宽（GLUE-2 附带）

- 位置：`.dockerignore` 新增段。根 `.env`/`.env.*`/`!.env.example` 在文件前段、`**/.env`/`**/.env.*`/`!**/.env.example` 在后段；dockerignore 中否定行须位于同路径规则之后才生效，根目录 `.env.example` 的最终可见性依赖引擎顺序语义，未实测。`!**/.env.example` 若在 `**/.env.*` 中被回吞，example 文件进不了构建上下文（后果低：仅示例文件缺失，不构成凭据泄漏）。
- `**/*.tmp` 同时命中仓库内合法 `*.tmp` 测试夹具/模板（若存在），将来 `docker build` 失败会先怀疑 Go 而非忽略规则。建议收窄为 `config/**/*.tmp-*` + `**/*.tmp-*`，并实跑一次 builder 层断言（哑 `.env`/`x.pem`/`.subctl-x.tmp` 不在上下文、`.env.example` 在）。

### NEW-3 [P3] 孤儿 chunks 单调堆积（GLUE-16 已知取舍的实测落点）

- 证据：`webui/static/dist/chunks/` 现存 6 文件，其中 `AuthShell.CxA4A0yo.js`、`ThemeSwitch.CVRr9bsl.js`、`auth.BInNKEwg.js` 三份无任何入口引用（`app.js`/`login.js`/`setup.js`/`share.js` 及各 html 的引用清单已逐一核对，仅命中新三份哈希）。源头即 `emptyOutDir: false`（`frontend/vite.config.ts`，为多入口共享目录必需）——GLUE-16 已记为 fix-later，属已知非新引入。
- 附注存量（非本轮引入、给后续清理参考）：`TestProcessAliveTodayDeadPID` 实测路径中 PowerShell `ConvertTo-Json` 单条结果返回 object 而非 array 的既有解码问题（round4 已记，建议强制 `@(...)` 包裹），与 GLUE-6 的超时修复无关，仍未修。

## 验证命令汇总（本轮实跑）

- `GOOS=windows CGO_ENABLED=0 go build ./...` / `go vet ./...` → exit 0；`GOOS=darwin CGO_ENABLED=0 go build ./...` / `go vet ./...` → exit 0；linux `CGO_ENABLED=0 go build ./...` → exit 0
- `go test ./config/ -run TestOriginDefaultNameBlocks -count=1 -v` → PASS；`go test ./utils/ -run 'TestIdentityStillStale|TestSelectStale|TestProcessAlive|TestRedactNotify'` → ok；`go test ./assets/ -count=1` → ok；`go test ./cmd/subctl/ -count=1` → ok；`go test ./webui/ -count=1` → ok
- `node frontend/scripts/check-naming-preview.mjs` → 59 项全过；`npm --prefix frontend run build` → exit 0，产物与已提交 dist 逐字节一致
- 三态序列化探针（临时程序，跑完已删，不留文件）：global 三支（无键/显式空/自定义/null）与 group 三支（无键/显式空/自定义）+ JSON 三支（缺失/[]/null）的 EffectiveNameBlocks 结果见 FRONTVIEW-01 节；落盘回写探针确认 nil 组经 marshalGroupsBlock 变 `name-blocks: []` 且重载后 EffectiveNameBlocks 为 nil

最危险一条：NEW-1——WebUI 一次任意保存就把未触碰组从「继承默认七块」静默改写成「显式空走旧规则」，预览与落盘再次分叉且无任何日志/提示，用户无从察觉。

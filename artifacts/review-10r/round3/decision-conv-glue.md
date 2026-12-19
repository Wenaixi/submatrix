# R3 决策 — converter/script + glue（round3）

依据：`round1/converter-adv.md`（CONV-1..13）、`round1/glue.md`（GLUE-1..17）、`round2/converter-adv.md`、`round2/glue.md`，按 CLAUDE.md §37.4 三档口径裁定。只决策，不修源码。

三档口径（§37.4）：

| 档 | 含义 |
|---|---|
| fix-now | 可达 + 后果落在「安全绕过 / 权限误判 / 数据被他人看到或覆盖 / 请求被拒 / 进程停机 / 产物错误」，本轮必须修且留可失败回归 |
| fix-later | 缺陷真实但当前不可达，或后果只是可读性/一致性/体验；记账，接线或改动该块时优先处理 |
| drop | 触发不可构造或后果链断在消费方；refuted 必 drop |

## 0. 前提核实（决定全部 converter 定级）

- R2 全仓 grep 复核属实（round2/converter-adv.md §0）：生产代码（main/app/save/proxy/check）对 `converter/processor`、`converter/script` 的 import 与调用为 **0**；`ScriptHandler`/`InputHandler` 唯一赋值在 script 包 `hook.go:14`、`filemode.go:11` 的 `init()`，而 script 包本身无生产 import，`init()` 当前永不执行；`config.SubProcessConfig` 无运行时消费点，无字段提供算子序列/脚本文本，`callback-script` 走 `utils/callback.go` 的 exec 白名单、不经 goja。**无任何用户输入面能喂进 `Script Operator`，无间接接线。**
- R2 判词：CONV-1..13 全部 confirmed，refuted 0（CONV-7 仅定级偏重备注，不构成推翻）。
- R2 glue 判词：GLUE-16 条 confirmed，GLUE-3 downgrade（P2→P3），refuted 0。**两轨均无 refuted，故 drop = 0。**

## 1. converter/script：13 条全部 fix-later（潜伏），接线前硬门禁

裁定理由：13 条代码缺陷全部真实（R1/R2 双确认行号），但按 §37.4「当前不可达 → fix-later」，且与 §35.9、§37.3-1 既有裁定一致——不可达 ≠ 不存在，记账不丢弃，故无一 drop。CONV-1/2 的 P1 是「接线后」后果等级，不改变当前不可达事实。

### 1.1 接线前必修清单（blocker：未完成禁止把 script 包接进生产）

| ID | 级别 | 必修内容（接线时一次性完成） |
|---|---|---|
| CONV-6 | P2 潜伏 | 「无声上膛」先拆：删除 `converter/script/hook.go:13-15`、`filemode.go:10-12` 的 `init()` 自动注册，改为应用入口显式 `script.Install()`（确认沙箱前置齐备后调用一次）并打 Info 日志；或保留 init 则必须环境变量门控（默认关）+ 日志。没有这一步，CONV-1/2/3/4 只需一行 import 即生效。 |
| CONV-1 | P1 潜伏 | 无超时路径改到根：`Operator`/`runFileMode` 增加 `ctx` 参数透传，三处执行点（`operator.go:92,135`、`filemode.go:67`）一律走 `RunStringContext`，ctx 由管线以 `context.WithTimeout(defaultScriptTimeout)` 派生；无超时版 `RunString` 删除或改内部默认走超时。`defaultScriptTimeout`（`engine.go:215-217`）当前零消费，接线时必须真正消费。 |
| CONV-2 | P1 潜伏 | `ProxyUtils.download`（`proxyutils.go:201-223`）复用 `proxy/fetch.go` 的 guardDialer（抽到 utils 共用或同口径实现：连接前查已解析 IP、拦私网/回环/链路本地、DNS rebinding 无窗口），加 `CheckRedirect`（限 3 次、跨主机剥凭据头）与脚本级总下载预算（次数+字节数）。 |
| CONV-3 | P2 潜伏 | goja 无堆上限，接线前必须定方案二选一并落地：①脚本子进程隔离 + 资源限额（彻底）；②至少脚本源码长度上限（如 256KB）+ 输出回读体积上限 + 禁止外部拿裸 Runtime（配合 CONV-9）。只靠 `Interrupt` 不得冒充内存防护（打不断单步分配）。 |

### 1.2 接线时同步处理（强烈建议同批，均为潜伏 P2/P3 fix-later）

| ID | 级别 | 处理 |
|---|---|---|
| CONV-4 | P2 | `engine.go:51-83` console 加计数+截断（每脚本条数上限、每条字节上限，超限汇总一条 Warn）；`slog.Log(nil,...)` 改传 ctx。 |
| CONV-5 | P2 | 统一坏正则口径：`conditional.go:60-65` 编译失败改 Warn+明确策略（与 `filters.go` 对齐写进注释）；`pipeline.go:69-70` 错误包裹算子名/参数上下文；pattern 加长度上限。RE2 无 ReDoS，不按 ReDoS 修。 |
| CONV-7 | P2→备注 P3 | `globals.go:20-23` 假承诺二选一：注入最小 `$substore`（至少静态字段）或把注释改「未实现」。R2 已注其后果与 CONV-8 同级（改写静默不生效、原节点保留），修法以消除假注释为准。 |
| CONV-9 | P3 | `engine.go:210-213` `Runtime()` 导出面收窄（包内私有访问）；文档写死「单 Engine 单 goroutine、非并发安全」。 |
| CONV-11 | P3 | `pipeline.go`：给 `Operator` 加 `Disabled`+`Raw` 并在 `ParseOperators` 填充、`Run` 跳过 disabled；或删除 `RawOperator` 与注释承诺。二选一，不留假保留。 |
| CONV-8 | P3 | `operator.go:57-67` 子串匹配改 goja 解析后探测 `typeof operator`；最低成本是误判分支多打含方向日志。容错链已核实（不丢数据），不单独排期。 |
| CONV-10 | P3 | `resolve.go:94-119` 有条件时改 `net.Resolver.LookupIPAddr(ctx,...)` 使超时真取消；否则把 sem=8 封顶量级写进算子文档。 |
| CONV-12 | P3 | `operator.go:82-107` 同批复用一个 Engine（每节点只重置 `$server`）；统一快捷/函数式两路 `$options` 传参口径（`operator.go:90` nil vs `:120` 空 map）。 |
| CONV-13 | P3 | `globals.go:28-39` 十处吞错误改为返回 error 由三处调用方处理，或至少 Warn 含失败变量名。 |

说明：CONV-8/10/12/13 可随首次接线一并完成，但不构成接线 blocker；CONV-6/1/2/3 是硬门禁——门禁未过不得 import script 包进生产代码。

## 2. glue：逐条定级（R2 已对抗复核，refuted 0）

### 2.1 fix-now（9 条）：GLUE-1、2、4、5、6、7、8、9、11

每条给出确切修法、文件清单、回归验证。修法均按 §37.4「一次改到根」：同源问题改共享函数，不逐调用点打补丁。

#### GLUE-1 [P1 confirmed] CI 无 Windows 矩阵，windows 文件从不编译 — fix-now

- 理由：可达。Makefile 明确支持 windows 发布目标（`Makefile:54,57,60` GOOS=windows 三架构，R2 已核），`utils/callback_proc_windows.go`（Job Object/unsafe）、`utils/processlist_windows.go` 是 Windows 启动活路径（`utils/instance.go:173` 门控），`.github/workflows/**` 全仓零 `GOOS`/`windows-latest`/`matrix`。后果：windows 文件类型错误可全绿合并、Windows 发布直接构建失败，落 §37.4「产物错误」。且修法零成本。`stdout_windows.go` 无调用者一事不降低本条（其他 windows 文件是活路径）。
- 确切修法：在 `.github/workflows/ci.yml` 新增 cross-compile job（`runs-on: ubuntu-latest`，env `GOOS` matrix 取 windows、darwin，`CGO_ENABLED=0`），步骤 `go build ./...` + `go vet ./...`。不另起 windows runner（本仓已无 cgo，交叉编译可覆盖 windows-tagged 文件的类型/符号错误）。docker.yml 不动（其 linux 多架构职责与 ci 分离，§37.5）。
- 文件清单：`.github/workflows/ci.yml`（仅此一文件）。
- 回归验证：①故意在 `utils/callback_proc_windows.go` 引入类型错误提 PR/本地同命令模拟（`GOOS=windows go build ./...`、`GOOS=windows go vet ./...`），job 必须红；②还原后转绿；③确认 job 在无改动 PR 上正常跳过/通过（不增加无关红灯）。

#### GLUE-2 [P2 confirmed] .dockerignore 漏孤儿临时文件与嵌套敏感文件 — fix-now

- 理由：可达。`cmd/subctl/main.go:116` 写 `config/.subctl-*.tmp`、`app/atomicfile.go:33` 写 `config/*.tmp-*`，崩溃/断电中途保存即在 `COPY . .`（`Dockerfile:15`）下进 builder 层；嵌套 `.env`、`*..pem`/`*.key` 同样无规则。后果落「凭据被他人看到」（builder 层/cache 导出面，与 §36.7 C-37 已修通道同源）。最终镜像只拷二进制不降低本条——泄漏面在 builder/cache，这正是 .dockerignore 该守的层。
- 确切修法：`.dockerignore` 增补 `config/.subctl-*`、`config/*.tmp-*`、`**/*.tmp`、`**/.env`、`**/.env.*`（保留 `!.env.example` 例外）、`*.pem`、`*.key`、`**/*.pem`、`**/*.key`。不动既有 config 规则。
- 文件清单：`.dockerignore`（仅此一文件）。
- 回归验证：①在 config/ 下放哑文件 `.subctl-x.tmp`、`config.yaml.tmp-123`，根目录放哑 `.env`、`x.pem`；②`docker build --target builder -t glue2check .` 后 `docker run --rm --entrypoint ls glue2check /app/config`（及根目录）断言上述文件不存在；③`!.env.example` 哑文件应仍在上下文（`docker build` 不报错即覆盖否定规则未误伤）。

#### GLUE-4 [P2 confirmed] notify 原始 proxyURL（含口令）进日志 — fix-now

- 理由：可达。`utils/notify.go:235` 把 `system-proxy` 原样打 slog，而 sibling 行（:99、:125）已用 `redactNotifyURL`——同文件已有正确零件、独此一处漏用。日志经 `/api/logs` 可读、lumberjack 保留多日，后果落「凭据被他人看到」。
- 确切修法：`utils/notify.go:235` 改为 `redactNotifyURL(proxyURL)`（复用 :79-92 既有函数，不新写脱敏逻辑）。
- 文件清单：`utils/notify.go`（+ `utils/notify_test.go` 加回归若现有测试无此断言）。
- 回归验证：设畸形带口令 proxy URL（如 `http://user:secretpass@host:99999`）触发该 Warn，捕获 slog 输出断言不含 `secretpass` 且含脱敏占位；`go test ./utils -run Notify -count=1` 绿。

#### GLUE-5 [P2 confirmed] stale-instance PID 复用可误杀无辜进程 — fix-now

- 理由：可达（窗口窄但逻辑确定）。`utils/instance.go` 身份校验只在枚举期做一次（:30-52），`terminateStaleInstance` 信号（:131）与 3 秒宽限后 `Kill()`（:140）只按 PID 走，`processAliveToday`（:152-163）只判「PID 还在」。旧实例退出且 PID 在窗口内被回收 → 杀错进程，后果落「进程停机」。相对 `-f` 路径以新进程 cwd 用 `filepath.Abs`（:59）归一化，对端 cwd 无从得知（:70-73 注释自认），可误判同配置或漏判真旧实例。
- 确切修法：①信号与 Kill 前各重验一次身份（exe+cmdline 与枚举期一致才动手，不一致/枚举失败即中止终止并 Warn）；②`processAliveToday` 升级为按目标身份存活检查（PID 存在且身份仍匹配），或由终止循环持有枚举快照逐次比对；③相对 `-f` 路径视为不可验证：跳过该条同配置判定，而不是以本进程 cwd Abs。身份比对复用 `selectStaleInstances` 既有判定，不新造口径。
- 文件清单：`utils/instance.go`（+ 其 windows 测试文件加回归/SEAM 注入点若需要）。
- 回归验证：①构造「枚举后 PID 身份变化」场景（以测试 seam 注入枚举结果或在 windows 上以真进程替换模拟）断言不发 Signal/Kill；②`GOOS=windows go vet ./utils/...` 与 `go test ./utils -count=1`（windows 本地或 CI windows 矩阵）绿；③正常同配置旧实例仍能被终止（正向用例不断）。

#### GLUE-6 [P2 confirmed] PowerShell 子进程无超时，启动可无限挂死 — fix-now

- 理由：可达。每一次 Windows 启动都走 `PurgeStaleInstances`（门控 `instance.go:173`），`utils/processlist_windows.go:32` 是无 context 的 `Output()`，WMI/CIM 挂死即启动无限停滞；宽限循环每 100ms 新 spawn 一个 PowerShell（最多约 30 次），AV/慢环境下雪上加霜。后果落「进程停机」（永远起不来）。
- 确切修法：①`listProcessInstances` 改 `exec.CommandContext`，枚举超时 5s（超时走既有错误路径而非挂死）；②宽限循环的存活复查不再每 100ms 全量重枚举——改查目标 PID 单点（配合 GLUE-5 的身份快照复用），枚举刷新间隔不低于 500ms。超时常数集中定义，不散落魔数。
- 文件清单：`utils/processlist_windows.go`、`utils/instance.go`（与 GLUE-5 同批改，同一轮审查）。
- 回归验证：①以可控慢脚本替身验证超时在上限内返回错误而非挂起（测试 seam 或 windows 本地用挂起 CIM 替身）；②`GOOS=windows go vet ./utils/...`、`go test ./utils -count=1` 绿；③正常枚举结果与改动前一致（正向冒烟：本机 windows 启动一次应用，stale 清理正常走完）。

#### GLUE-7 [P2 confirmed] MMDB 固定 .tmp 名且无 Sync，并发互相覆盖 — fix-now

- 理由：可达。`assets/maxmind_db_process.go:107,283` 解压与在线安装共用 `dbPath + ".tmp"`，全文件无 `Sync`；cron 更新（`app/cron.go:208`）与检测轮次打开/重建库（`check/check.go:458`）可重叠，validate 通过的是 A 写字节、rename 发布 B 的混合体；rename 后断电丢数据无目录同步兜底。后果落「产物错误/数据被覆盖」。对照样板 `app/atomicfile.go`（temp+Sync+目录Sync+rename）现成。
- 确切修法：两条路径统一走「同目录唯一临时文件（`os.CreateTemp`）→ 写 → 文件 `Sync` → 在临时文件上 validate → `Rename` → 目录 Sync」，与 `writeFileAtomic` 同序同语义；删除固定 `.tmp` 名。校验逻辑只搬位置不改判据。
- 文件清单：`assets/maxmind_db_process.go`（+ `assets/*_test.go` 现有 MMDB 用例回归）。
- 回归验证：①并发测试：同时跑解压路径与安装路径（或两次并发 open 的 delete-retry 路径），断言最终库可被 maxminddb 正常打开且无固定 `.tmp` 残留；②损坏截断输入断言不发布（旧库保持）；③`go test ./assets -count=1` 绿、CI 全包绿。

#### GLUE-8 [P2 confirmed] subctl get 切片字段原样打印订阅 token — fix-now

- 理由：可达。`cmd/subctl/config_cmds.go:213-230` 整段脱敏只认容器路径，`sub-urls`（单段非 groups）与 `groups.0.urls`（≥3 段）落到 `maskSensitiveValue`，后者只处理标量字符串（:336-341）、slice/map 原样返回（:340）。`subctl get sub-urls` 把 `?token=` 全量打印，正是该脱敏功能（防粘贴进 issue/chat，:613-618 注释）要防的动作，后果落「凭据被他人看到」。
- 确切修法：非标量结果（slice/map/struct）一律走既有 `redactYAMLValue` 脱敏，不再按路径形状分流；标量保留现有 fast-path。改分流条件一处，不复制脱敏逻辑。
- 文件清单：`cmd/subctl/config_cmds.go`（+ `cmd/subctl/*_test.go` 回归）。
- 回归验证：①构造含 `?token=SECRET` 的 `sub-urls` 与 `groups.0.urls` 配置，跑 `subctl get sub-urls`、`get groups.0.urls`，断言输出不含 `SECRET`；②标量 get（如单字符串）行为不变；③`go test ./cmd/subctl -count=1` 绿。

#### GLUE-9 [P2 confirmed] subctl saveConfig 有损重写 + 无 Sync + 秒级备份可被覆盖 — fix-now

- 理由：可达。每一次 `subctl set` 都触发：整 struct Marshal 毁注释/顺序、丢 struct 外键（`main.go:92-95` 自认），`CreateTemp+Write+Close+Rename` 无 Sync（:116-136），备份秒级命名且读失败静默跳过（:103-104），两保存同秒互覆唯一备份。后果落「数据被覆盖」（配置评论与未知键永久丢失、断电后空配置）。其中无 Sync 与备份是确定性可修项；有损重写是本条最重部分，一并在本条内分两步收口，不另拆条目。
- 确切修法：①第一步（本轮）：写文件补文件 Sync + rename 后目录 Sync（同 `app/atomicfile.go` 顺序）；备份名改唯一（加纳秒/随机后缀）；备份读取失败在目标文件存在时改为显式报错中止保存，不再静默跳过。②第二步（同条跟进，改 subctl 保存路径时完成）：行级键编辑替代整 struct Marshal（按 `app/config_migrate.go` 的 renameKeyLine 模式在 cmd/subctl 内实现行编辑或复用其模式），保注释/顺序/未知键。
- 文件清单：`cmd/subctl/main.go`（saveConfig/buildBackupName 等）；第二步同批触及 `cmd/subctl/config_cmds.go` 的 set 保存调用面（如需）。
- 回归验证：①含中文注释与一个 struct 外键的 config 上跑一次 `subctl set`，断言第一步后备份两份同秒生成不互覆、备份失败路径报错；第二步完成后断言注释与未知键原样保留；②`go test ./cmd/subctl -count=1` 绿；③保存后 `subctl validate` 仍通过（无格式破坏）。

#### GLUE-11 [P2 confirmed] 入口 js 固定未哈希名 + embed 零 modtime，陈旧缓存 — fix-now

- 理由：可达，每一次前端发布都触发。`frontend/vite.config.ts:20` 入口名固定（只有 chunks 哈希），templates 硬引用固定名，`StaticFS` 无 Cache-Control 覆盖，浏览器启发式缓存继续用旧 `app.js`——正是 CLAUDE 第 20 节记录过的「普通 reload 用缓存旧 JS」之痛，后果落「产物错误」（用户跑旧前端、运维误判已升级）。
- 确切修法（最小且不拆模板生成管线）：在静态挂载层按文件名分档下发缓存头——入口文件与 html（`app.js`/`login.js`/`setup.js`、`*.html`）下发 `Cache-Control: no-cache, must-revalidate`；哈希 chunks 下发长缓存 immutable。入口挂载点在 `app/server.go` 的 StaticFS 路由组加轻量中间件，不动 vite 入口命名与 templates 引用（哈希入口名需模板从构建生成，属更大改造，留待 GLUE-10 单一来源收口时一并做）。
- 文件清单：`app/server.go`（static 挂载处中间件）；若中间件抽成独立文件需同批补测试文件。
- 回归验证：①起进程后 `curl -sI /static/dist/app.js` 断言入口带 `no-cache`，`curl -sI /static/dist/chunks/<哈希>.js` 断言长缓存头；②`go test ./app -run <Static/Cache 相关> -count=1` 绿（或新增对应断言）；③发新版前端后普通 reload 即拿到新 js（手动浏览器冒烟一例记录即可）。

### 2.2 fix-later（8 条）：GLUE-3、10、12、13、14、15、16、17

| ID | 级别（R2 后） | 裁定理由（一句后果口径） |
|---|---|---|
| GLUE-3 | P3（R2 downgrade） | TOCTOU 窗口真实（`callback.go:65,129` 同路径名检查/执行），但前提是攻击者已有 `output/` 写权限——该权限本身即可放任意脚本被白名单执行，窗口边际收益近零，落同信任域。修法（持 fd + `/proc/self/fd` execveat，Windows 临执行前重 EvalSymlinks）记账，改 callback 时一并做。不 drop：窗口客观存在，与 §37.3「机制成立但后果链短」的 P3 处置一致。 |
| GLUE-10 | P2 | 双来源属实（templates 活、dist/auth 死且路径坏），但当前服务页由 templates 正确提供、后果主要是漂移不可检的维护风险，非当前用户可见的产物错误。单一来源收口（停发 dist/auth 或改走 dist 并修路径）排在下次动 login 入口时做，与 GLUE-11 的哈希入口改造同批，避免两次动模板管线。 |
| GLUE-12 | P2 | `io.ReadAll` 无上限（`updatesubs.go:93`）与部分失败返回 nil（:228-231）属实，但触发端点是 operator 自己配置的 MihomoAPIURL（通常本地可信），需敌意/故障的本地端点才放大，属健壮性。用 `LimitReader`（如 32MB）+ 聚合错误返回，改 updatesubs 时一并做。 |
| GLUE-13 | P3 | SIGTERM 中途切断 SaveGroup 多文件落盘可致组产物不一致（`signal.go:88-99`、`app.go:245-247` 空 BeforeExitHook、`app.go:831-904` Shutdown 不等检测 goroutine）。窗口窄、后果为不一致而非丢配置，P3 fix-later；修法记账：Shutdown 在退出预算内等 `checking==false`，BeforeExitHook 要么真 flush 要么删空注册。 |
| GLUE-14 | P3 | shebang 全文件 ReadFile（`callback.go:105,108`）与整环境传递（:135）属实，但脚本作者是 operator 本人（可信域），是健壮性/最小权限而非远程面。修法记账：ReadAt 只读 2 字节、最小 env（PATH/HOME/计数变量）与 GLUE-3 同批改 callback。 |
| GLUE-15 | P3 | `set` 逗号切分（`config_cmds.go:541-552`）与几乎不复验（:373-375）属实，但操作者是本机 CLI 的 operator（自伤型），P3 fix-later。修法记账：切片字段收 YAML/JSON 数组或按空白切分，写后复跑 validate 问题清单，命中拒绝保存。 |
| GLUE-16 | P3 | `emptyOutDir: false`（`vite.config.ts:9-10`）致旧哈希 chunks 单调堆积、嵌入二进制膨胀，属体积/一致性，无用户后果。改法已确（四入口同一 invoke，`emptyOutDir: true` 安全），但排期随下次前端构建管线改动一并做，不占用本轮 fix-now。 |
| GLUE-17 | P3 | 供应链加固类（无 `permissions:`、action 仅 major tag、无 race/govulncheck、docker job 无 timeout、基础镜像 mutable tag、无 HEALTHCHECK），无单点可证利用。整体 fix-later；其中 `permissions: contents: read` 与 docker job `timeout-minutes` 两项成本为零，允许搭 GLUE-1 的 CI 改动同批顺手落，其余（digest pin、race、HEALTHCHECK、scanner）单独立项。 |

### 2.3 drop：0 条

两轨 R2 均无 refuted：converter 13 confirmed、glue 16 confirmed + 1 downgrade。本轮无「触发不可构造/后果链断」到可 drop 的条目——GLUE-3 采 fix-later（窗口真实、仅边际收益低）而非 drop，GLUE-10 采 fix-later（当前不服务但漂移真实存在）而非 drop，均已在裁定理由中写明不可 drop 的依据，防下轮重复上报时误判。

## 3. 统计

| 轨 | fix-now | fix-later | drop | 合计 |
|---|---:|---:|---:|---:|
| converter/script（CONV-1..13） | 0 | 13 | 0 | 13 |
| glue（GLUE-1..17） | 9 | 8 | 0 | 17 |
| **总计** | **9** | **21** | **0** | **30** |

fix-now ID 清单：GLUE-1、GLUE-2、GLUE-4、GLUE-5、GLUE-6、GLUE-7、GLUE-8、GLUE-9、GLUE-11。

## 4. 最关键决策理由

**converter 全部潜伏 P1/P2 仍判 fix-later 而非 drop 或 fix-now，关键在接线门槛最低而非危险最低。** R2 全仓 grep 已证生产零引用、无配置喂入面、`init()` 永不执行（round2/converter-adv.md §0），所以今天不可达，按 §37.4 进 fix-later；但 CONV-6 的一行 import 即同时激活 CONV-1（无超时）、CONV-2（SSRF）、CONV-3（OOM）、CONV-4（日志刷爆），且包内无任何开关或日志——因此没有记「以后再说」，而是把 CONV-6/1/2/3 列成接线硬门禁（§1.1）：门禁未过禁止接线，接线同批必须拆 init、补超时传参、补 guardDialer 复用、定内存隔离方案。这与 §35.9、§37.3-1「不可达≠不存在、记账不丢弃」的既有裁定同口径。

**GLUE-1 判 fix-now**：windows 是 Makefile 明示的发布目标且活路径文件（Job Object/PowerShell 枚举）从不进 CI，「全绿合并损坏 Windows 构建」是当前可达的发布面缺陷，修法只是一个交叉编译 job，与 CLAUDE 第 23 节「CGO_ENABLED=0 本机可构建」的现网事实一致，不需要 windows runner。

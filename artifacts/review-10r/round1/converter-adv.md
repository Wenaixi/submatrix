# converter/processor + converter/script 对抗审查（R1）

审查范围：`converter/processor/**`（8 文件）与 `converter/script/**`（18 文件）。
方法：逐文件通读 + 全仓 grep 调用图判定生产可达性；只审不修，不改源码。
日期：2026-12-16。工作目录：`D:\newC\work\submatrix`。

## 0. 生产可达性总判定（所有条目的前提）

全仓调用图证据（2026-12-16 grep，含 `*.go` 过滤与无过滤双查）：

- `converter/processor` 的非测试 import 者只有 `converter/script/{hook,filemode}.go` 与自身 `*_test.go`；`converter/script` 的 import 者全为其自身 `*_test.go`（含空白 import `_ ".../converter/script"`）。生产二进制（`main` / `app` / `save` / `proxy` / `check`）对两包引用为 **0**。`save/multiformat.go` 只 import `converter/producer`。
- `processor.Run` / `RunInput` / `ResolveDomain` / `ParseOperators` 的调用点全部落在 `*_test.go` 或未接线的 `converter/script` 内部（`hook.go:14`、`filemode.go:11` 赋值，`operator.go` / `filemode.go` 执行）。
- 配置层：`config.SubProcessConfig`（`config/config.go:26-49`，含 `ResolveDomain/NodeSplit/RegexFilter/SubInfo`）全仓仅 `app/config_migrate.go` 读 `ResolveDomain` 一行做迁移，**无运行时消费点**；且没有任何字段提供算子序列或脚本文本（`callback-script` 走 `utils/callback.go` 的 exec 白名单，不经 goja）。即：今天没有任何用户输入面能把 `Operator{Type:"Script Operator", Args:{content:...}}` 喂进这两包。

因此下述每条都按「接线条件」标注：代码缺陷真实存在，但触发输入面尚未接入，属**潜伏缺陷（latent）**而非活缺陷。接线条件统一记为：**在生产代码中 import `converter/script`（触发 `hook.go`/`filemode.go` 的 `init()` 副作用，或直接调用 `script.Operator`）并把外部可控的算子序列/脚本文本喂给 `processor.Run/RunInput`**。`engine.go:1-13` 包注释已自述此状态，与 grep 结论一致。

严重度口径：潜伏缺陷按「接线后立即生效的后果」定级（P0/P1/P2/P3），并在可达性栏标潜伏。P0 = 接线即 RCE/进程级崩溃/凭据外泄且无需额外条件；P1 = 接线后单脚本/单订阅即可 DoS 或 SSRF；P2 = 数据错乱/资源耗尽需特定输入；P3 = 契约不一致/可观测性缺口。

---

## CONV-1 [P1 · 潜伏] goja 沙箱执行路径默认无超时，两条生产调用方都走 RunString 而非 RunStringContext(带超时变体)

- 位置：`converter/script/engine.go:187-191`（`RunString` 以 `context.Background()` 调用）、`converter/script/engine.go:195-208`（`RunStringContext`，`context.AfterFunc` + `rt.Interrupt`）、`converter/script/engine.go:215-217`（`defaultScriptTimeout=5s` 常量，从未被引用，grep 全仓 0 消费）、`converter/script/operator.go:92`、`converter/script/operator.go:135`、`converter/script/filemode.go:67`（三处真实执行点全部调用无超时版）。
- 证据：grep `RunString(` 在 script 包命中：`operator.go:92`（快捷脚本逐节点）、`operator.go:135`（函数式）、`filemode.go:67`（文件模式），均用 `e.RunString(code)`；带超时变体 `RunStringContext` 仅被 `engine.go:123` 测试调用（`engine_test.go:120` 用 50ms ctx 的死循环用例）。`defaultScriptTimeout` 除定义外零引用 —— 「5 秒上限」只是注释与常量，不是代码。
- 触发与消费方：一条 `while(true){}`（或慢嵌套循环/`$server.name` 自引用拼接）脚本使 `processor.Run` 在同一 goroutine 内永久阻塞。`RunStringContext` 本身的实现是正确的（`AfterFunc` 注册中断、`ClearInterrupt` 收尾），问题在于**没有一个生产调用方用它**，且 `Operator`/`runFileMode` 都没有透传 ctx 的参数位 —— 接线方想修也无入口，只能改函数签名。最严重后果：一次检测轮次（将来若在 HTTP 请求路径同步执行 `processor.Run`）被单个坏脚本永久占用一个核 + 一个 goroutine，直到进程重启；检测协程池若同步等待则整轮挂死。
- 可达性：潜伏。当前生产引用 0；接线条件 = import script 包 + 把算子喂给 `processor.Run/RunInput`。`engine.go:9-11` 与 `engine.go:188-189`、`199` 三处注释已自认「接线前必须改走 RunStringContext」，属已登记的 fix-later，不是未知缺陷 —— 但注释自认不降低等级，因为修法还欠「签名透传 ctx + 每脚本预算」这一步。
- 建议修法：`Operator` / `runFileMode` 增加 `ctx context.Context` 参数（或在 `Engine` 上存默认超时），内部一律 `RunStringContext(ctx, code)`，`ctx` 由管线调用方以 `context.WithTimeout(defaultScriptTimeout)` 派生；删除无超时版 `RunString` 或令其内部也走默认超时（保留测试兼容可打 `//go:linkname` 式标注，但更干净是直接删）。
- 置信度：高（代码事实 + 调用图双确认）。

## CONV-2 [P1 · 潜伏] ProxyUtils.download 无 SSRF 防护，直连 http.Client 绕过 proxy/fetch.go 的 guardDialer

- 位置：`converter/script/proxyutils.go:201-223`（`utilsDownload`）；注入点 `converter/script/globals.go:31`（每个脚本全局挂 `ProxyUtils`）、`converter/script/proxyutils.go:48`（`"download": utilsDownload`）。
- 证据：`utilsDownload` 现仅有 scheme 白名单（http/https，`proxyutils.go:202`）+ 15s 超时 + 10MB `LimitReader`。无 IP 私网/回环/链路本地拦截、无重定向目标校验、无端口限制、无 DNS rebinding 防护。对照本仓已落地的同类防护 `proxy/fetch.go` 的 `guardDialer`（`net.Dialer.Control` 在连接前查已解析 IP，白名单按 `host:port` 精确匹配）—— 这里完全没有复用。作者注释（`proxyutils.go:199-200`「ponytail: 本批仅加 scheme 白名单预埋；私网拦截…接线时必须补」、`engine.go:12-13`）已自认此点。
- 触发与消费方：脚本 `ProxyUtils.download("http://169.254.169.254/latest/meta-data/")` 或任意内网地址 → 响应体被脚本读回，可写入节点名/`$server` 字段后经产出落盘外带；亦可做内网存活探测（超时/拒绝指纹）。scheme 白名单只挡 `file:`/`ftp:`，挡不住 http 内网目标。单次 15s/10MB 上限挡不住**循环调用**：脚本 `for(;;) download(...)` 无轮次预算，带宽与内存（每次 10MB 读入后又被脚本拼进字符串）可被打满。
- 可达性：潜伏。当前生产引用 0；接线条件同 CONV-1。`engine.go:12-13` 已列为接入前置条件。
- 建议修法：复用 `proxy/fetch.go` 的 guardDialer（或抽到 `utils` 供两处共用）挂到 `http.Transport.DialContext` 的 `Control`；给 `http.Client` 配 `CheckRedirect`（限 3 次、跨主机剥凭据头，与 fetch.go 同口径）；脚本级加总下载预算（字节数 + 次数）并在超限时返回空串而非继续拉。
- 置信度：高。

## CONV-3 [P2 · 潜伏] goja 无内存上限，单脚本可 new Array(1e9) / 字符串倍增打爆进程内存

- 位置：`converter/script/engine.go:38-45`（`New()` 只 `goja.New()` + 设 console，全仓 grep `SetMax`/`Interrupt` 内存相关零命中）；执行点 `operator.go:82-107`（快捷模式逐节点新建 Engine，见 CONV-12）。
- 证据：goja 的 `Runtime` 不设堆上限时按 Go 堆自由分配；`new Array(1e8)`、`"x".repeat(1e8)`、或 `while` 内字符串自我拼接都是单行可达的 OOM 路径。`Interrupt` 只能打断执行、**打不断正在分配的单步操作**，且当前默认路径连 Interrupt 都没有（CONV-1）。`RunStringContext` 的 ctx 超时只在循环回边/函数调用处生效，长时间单表达式求值（如巨型数组字面量解析）不查 ctx。
- 触发与消费方：一个恶意或写坏的脚本在一次 `Run` 内把进程堆吃到 OOM，容器被 kill，检测轮次与 Web 服务一同中断；在逐节点模式下每节点一个新 Engine，峰值是「当前节点脚本的分配」而非累加，但单节点即可打爆。
- 可达性：潜伏，接线条件同 CONV-1。
- 建议修法：goja 无原生堆上限 API 时的现实选项：①脚本执行放进独立子进程并设资源限额（隔离最彻底，成本最高）；②在 ctx 中断基础上加脚本源码长度上限（如 256KB）+ 输出回读体积上限，挡住「巨型字面量」类；③至少在 `New()` 里对 `rt` 做封装、禁止脚本拿到 `Runtime()` 裸句柄再无限制分配（见 CONV-9）。短期最低成本是子进程隔离，接线时一并决策，不要以「Interrupt 能停」冒充内存防护。
- 置信度：高（无上限是代码事实；goja 分配行为为引擎已知语义）。

## CONV-4 [P2 · 潜伏] console 无节流、无截断，脚本可刷爆 slog 日志并放大单条日志体积

- 位置：`converter/script/engine.go:51-64`（`consoleObject`，五方法直通 `slog.Log`）、`converter/script/engine.go:70-83`（`formatConsoleArgs` 全量拼接）。
- 证据：`logFn` 每次调用无次数计数、无字节上限、无采样；`formatConsoleArgs` 对每个参数 `fmt.Sprint` 全量拼进一条字符串，脚本 `console.log("x".repeat(1e7))` 或循环 `console.log(1)` 万次都会逐条落 slog。本仓日志有轮转（lumberjack）与 `/api/logs` 读取面，刷爆日志的直接后果是：磁盘被打满、正常日志被轮转挤掉（`/api/logs` 只能看到脚本噪音）、CPU 被格式化吃掉（`fmt.Sprint` 对 goja 对象深打印）。且 `slog.Log(nil, ...)` 传 nil context，团队若以后加日志上下文会踩空。
- 触发与消费方：单脚本循环打印即可；后果落在可观测性与磁盘，不直接丢数据，故 P2 而非 P1。
- 可达性：潜伏，接线条件同 CONV-1。
- 建议修法：console 包装加计数器 + 字节上限（如每脚本 1000 条 / 每条截断 4KB，超限后静默丢弃并在收尾打一条汇总 Warn）；`formatConsoleArgs` 对超长字符串参数截断再拼。
- 置信度：高。

## CONV-5 [P2 · 潜伏] processor 管线对外部算子参数零校验：正则算子把不可信 pattern 直接 regexp.Compile，ReDoS 与错误传播不对称

- 位置：`converter/processor/filters.go`：`regexFilter:22-25`、`regexDiscard:43-46`、`regexRename:165-168`、`regexDelete:186-189` 均 `return nil, err`；`converter/processor/conditional.go:60-65` 的 `matches` 分支编译失败**静默返回 false**（丢节点无日志）；`converter/processor/pipeline.go:68-71` 任一算子报错即整条 `Run` 失败返回 `(nil, err)`。
- 证据：①Go `regexp`（RE2）本身不回溯，经典 ReDoS 不成立 —— 这点必须说清，不能误报。真实风险是另外两条：a) 坏 pattern（用户在前端填错）让整条管线中途失败且 `Run` 返回 nil，调用方若不判 err 会拿到空节点集静默清空产物；b) `conditional.go:61-64` 编译失败返回 `false` 意味着「条件写错」与「条件不匹配」不可区分，节点被静默丢弃且无日志，与 `filters.go` 三兄弟「报错中止」的口径正好相反，排障时两边行为对不上。②pattern 长度/复杂度无上限，超大 pattern 编译本身耗时可观（虽非回溯型，但编译期开销仍可被放大）。
- 触发与消费方：订阅配置里一个算子的 `regex` 写成非法表达式 → 整轮处理失败或（条件分支）悄悄丢一片节点。后果取决于接线方对 `Run` 返回值的处理 —— 没有生产消费方时无法断言被吞还是被放大。
- 可达性：潜伏，接线条件 = 有外部可控算子喂给 `processor.Run`。注：空 pattern 守卫在 `filters.go:15-21/38-42/159-163/181-185` 已正确补齐（Round0 的空正则洞已闭合），此处不重复上报；剩余洞是「坏 pattern 的双口径（报错中止 vs 静默丢弃）」与「无长度上限」。
- 建议修法：统一口径 —— `conditional.go` 的编译失败改走日志 Warn + 按「不匹配」处理或按参数缺失原样保留（与 `filters.go` 的空参策略对齐，二选一写进注释）；`Run` 报错时由调用方决定是否降级为空集还是原样透传，`processor` 层至少在错误上包裹算子名（`pipeline.go:69-70` 的裸 `return nil, err` 丢失了是哪个算子、哪份参数错的上下文）。
- 置信度：中高（双口径是代码事实；后果取决于未来消费方如何处理 err，故不升 P1）。

## CONV-6 [P2 · 潜伏] script 包 init() 副作用注册：任何 import 都静默启用脚本执行，是「无声上膛」

- 位置：`converter/script/hook.go:13-15`（`init()` 设 `processor.ScriptHandler = Operator`）、`converter/script/filemode.go:10-12`（`init()` 设 `processor.InputHandler = runFileMode`）。
- 证据：两个 `init()` 无条件覆写全局函数变量，没有开关、没有日志、没有唯一的挂载入口。任何未来代码只要 `import _ "converter/script"`（或为用其别的符号而 import），`processor.Run` 遇 `Script Operator` 就从「透传」静默变成「执行任意 JS」。这是审查中最该记账的一条架构风险：CONV-1/2/3/4 的触发条件不是「显式接线并配超时」，而是「有人 import 了一行」。`filemode.go` 的 `runFileMode` 同理：官方 mihomo 分支会跑 `main(config)` 并用 `safeDump` 回写 `$content`，一旦接线，覆写 YAML 的改写能力随 import 一起生效。
- 触发与消费方：未来开发者为复用 script 包内某个小工具（或测试文件把空白 import 抄进生产文件）即打开执行面，且无任何日志告知「脚本执行已启用」，安全评审在 diff 里看不到开关变化。
- 可达性：潜伏（当前生产 import 为 0），但**接线门槛最低的一条** —— 不需要改配置、不需要改调用方的一行适配，只需要一行 import。
- 建议修法：去掉 `init()` 自动注册，改为显式 `script.Install()` / `processor.SetScriptHandler(...)` 由应用入口在确认沙箱前置条件（超时、SSRF、内存预算）齐备后调用一次；调用点打一条 Info 日志使启用可审计。若保留 `init()`，至少加环境变量门控（如 `SUBMATRIX_ENABLE_JS_OPERATOR=1` 才注册）并在注释与日志双写明。
- 置信度：高。

## CONV-7 [P2 · 潜伏] $substore 注释称「部分实现」但 injectScriptGlobals 未注入任何 $substore 全局

- 位置：`converter/script/globals.go:20-23`（注释「已实现：…`$substore(部分)`」）、`converter/script/globals.go:28-39`（实际注入表：`$arguments/$options/ProxyUtils/yaml/b64d/b64e/DOMAIN_RESOLVERS/flowUtils/produceArtifact/lodash`，无 `$substore`）。注：官方 `new Function` 参数表里 `$substore` 在 `globals.go:14-18` 的注释中有列。
- 证据：注释与代码不一致。脚本若写 `$substore.xxx` 会抛 `ReferenceError`，快捷模式下该节点按原文保留（`operator.go:92-96` 容错），函数模式整批按原文保留（`operator.go:135-139`），所以后果是「改写静默不生效」而非崩溃或丢数据 —— 与 CLAUDE.md 第 36.8 节记过的「注释说做了其实没做」同类陷阱。
- 触发与消费方：任何依赖 `$substore` 的官方脚本在接线后行为与官方不一致，表现为「跑通但不生效」，排障成本高。
- 可达性：潜伏，接线条件同 CONV-1。
- 建议修法：注入一个最小 `$substore` 对象（至少 `version` 等静态字段）或把注释改成「未实现」并在脚本侧 `typeof $substore` 降级，二选一，不要留假承诺。
- 置信度：高。

## CONV-8 [P3 · 潜伏] isFunctionForm 纯子串匹配，误判后果被容错掩盖但契约脆弱

- 位置：`converter/script/operator.go:57-67`（`isFunctionForm` 查 `"function operator"`/`"operator="`/`"operator ="`/`"async function operator"` 子串）。
- 证据：纯子串匹配有四类误判：注释里写了 `function operator`（误判走函数式）、字符串字面量里含 `operator=`（误判）、真实定义写成 `const operator = (...) =>`（含 `"operator ="` 恰好命中，偶然正确）、`async function operator` 与 `"function operator"` 双子串重叠冗余。误判走错分支时，两条路都保留原节点（`operator.go:94-96` / `137-139`），所以**不丢数据**，最差是「该生效的改写没生效」+ 一条 Warn。定级 P3 而非 P2 正是因为这条容错链已核实成立（行号已逐条对过）。
- 触发与消费方：含上述字样的脚本；消费方是脚本作者与排障者。
- 可达性：潜伏，接线条件同 CONV-1。
- 建议修法：用 goja 解析后探测 `typeof operator`（或对脚本做 AST 级扫描）再决定分支；最低成本是解析失败/误判时多打一条含分支方向的日志。
- 置信度：高（误判面是代码事实；「不丢数据」是已核实的容错链）。

## CONV-9 [P3 · 潜伏] Engine.Runtime() 暴露裸 goja 运行时句柄，沙箱边界可被接线方绕过

- 位置：`converter/script/engine.go:210-213`（`Runtime()` 返回 `*goja.Runtime`）。
- 证据：任何拿到 `Engine` 的代码都能拿裸 `rt` 自行 `RunString` / `Set`，绕过（未来加上的）超时与注入策略，也能把未脱敏的 Go 对象塞给脚本。当前包内消费方只有 `globals.go:31`（传给 `proxyUtils(rt)`，见 `proxyutils.go:35` 只用 rt 做 `yamlParseNative` 的 JSON.parse 构造）。导出面比使用面宽。
- 可达性：潜伏。若将来有并发复用（同一 `Engine` 多 goroutine 共用同一 `rt`），goja Runtime 非并发安全，`RunStringContext` 的 `AfterFunc` + `ClearInterrupt` 还会互相干扰 —— 当前 `operator.go` 每节点新建 Engine 且串行执行，未触发；这是接线时若改并发执行会立刻踩的坑，现记一笔。
- 建议修法：`Runtime()` 改为文件内私有访问（包内同包可直达字段），或加注释与 `//go:tmps` 式约束禁止外部调用；若接线方需要并发，`Engine` 增加互斥或文档写死「单 Engine 单 goroutine」。
- 置信度：中高。

## CONV-10 [P3 · 潜伏] resolveDomain 的超时管不住底层解析 goroutine（注释已自认，量级被 sem 封顶）

- 位置：`converter/processor/resolve.go:94-119`（`resolveWithTimeout`，缓冲 1 通道 + 5s timer）。调用方 `resolve.go:51-86`：`sem`（默认 concurrent=8）限制在途数，`wg.Wait()` 等全部完成。
- 证据：`net.LookupHost` 不接受 context，超时后 goroutine 继续跑到系统 DNS 返回（代码注释 `resolve.go:96-100` 已明说）。非永久泄漏（缓冲 1 保写完即退），但慢 DNS 下 5s 超时后每节点可滞留一个 goroutine 直到系统解析器自己的超时（可达数十秒），滞留量 = 在途 `sem` 配额（默认 8），不是无限累积 —— 这点与注释一致，定级 P3。另：`argInt`（`resolve.go:134-149`）已修正「双 Sscanf 不查 err」（Round0 的 E 条已闭合，当前为单次扫描并检查 err），不重复上报。
- 触发与消费方：慢/坏 DNS 环境下整轮 `ResolveDomain` 拖长（每批 8 并发 × 系统超时），节点数大时整轮处理被拉长数分钟，表现为「检测迟迟不结束」。
- 可达性：潜伏，接线条件 = 算子序列含 `Resolve Domain Operator` 且 DNS 慢。生产无消费方。
- 建议修法：用 `net.Resolver` + `LookupIPAddr(ctx, ...)` 替代 `net.LookupHost` 使超时真能取消底层查询；或在注释基础上把 `concurrent` 默认值与超时写进算子文档，让接线方知晓量级。
- 置信度：高（注释与代码一致，量级已按 sem 核实）。

## CONV-11 [P3 · 潜伏] pipeline 的 disabled/未知字段保留只完成了阅读侧，Operator 结构丢字段且 disabled 无消费点

- 位置：`converter/processor/pipeline.go:17-25`（`Operator` 只有 `Type/Args/CustomName`）、`converter/processor/pipeline.go:27-30`（`RawOperator` 类型已定义但全仓 0 引用，grep 确认）、`converter/processor/pipeline.go:33-53`（`ParseOperators` 只摘三字段）、`converter/processor/pipeline.go:57-75`（`Run` 不查 disabled）。
- 证据：注释（`pipeline.go:27-29`）说「结构化体读取会丢字段，反过来会让前端保存时覆盖掉这些设置」，为此定义了 `RawOperator` 保字段；但 `ParseOperators` 返回的仍是三字段的 `Operator`，`RawOperator` 无人调用 —— 「保留全部原始字段」的承诺只兑现了类型定义，没兑现回写路径。`disabled` 在 `converter/` 全仓只出现在那条注释里（grep 唯一命中），`Run`/`RunInput` 都不读它：被用户禁用的算子若走 `ParseOperators`→`Operator` 路径会被当作启用执行。注意这条与 CONV-8 等条不同：它伤的是「禁用状态丢失」这一前端契约，不是数据丢失。
- 触发与消费方：将来接线方拿前端回传的算子数组经 `ParseOperators` 解析后执行 —— 禁用算子误执行、额外字段在保存时被前端覆盖。
- 可达性：潜伏，接线条件 = 接线方使用 `ParseOperators` 喂 `Run`（这是唯一现成的喂入点，故放量需在这里）。
- 建议修法：`Operator` 增加 `Disabled bool` 与 `Raw map[string]any`，`ParseOperators` 填充，`Run`/`RunInput` 跳过 `Disabled`；或删除 `RawOperator` 与注释承诺，避免假承诺（与 CONV-7 同类）。
- 置信度：高。

## CONV-12 [P3 · 潜伏] 快捷脚本逐节点 New Engine + 每节点全量 JSON 往返，O(n) 个运行时批量构造

- 位置：`converter/script/operator.go:82-107`（`runQuickForm` 每节点 `New()` + `SetGlobal` + `GetGlobal`）、`converter/script/engine.go:92-98`（`SetGlobal` 对 map/slice 走 `json.Marshal` + `RunString("JSON.parse(...)")`）。
- 证据：节点列表动辄数千时，每节点新建一个 goja Runtime（初始化全局对象、console 等）并至少两次跨界序列化（注入 `$server` + 取回导出）。功能正确（JSON 往返保证可变副本，`engine.go:85-91` 注释说明了原因），但批量成本是 O(n) 个运行时构造。另注意 `runQuickForm` 里 `injectScriptGlobals(arguments, nil)` 传 nil options（`operator.go:90`），`SetGlobal("$options", nil)` 经 `toJSValue` 默认分支走裸 Set —— 脚本读 `$options` 为 nil 与函数式模式传空 map（`operator.go:120`）口径不一致，属小的契约缝隙，一并记入。
- 触发与消费方：大订阅（数千节点）走快捷脚本时延迟显著放大；消费方是算子配置方（官方主流脚本多为快捷形态）。
- 可达性：潜伏，接线条件同 CONV-1。
- 建议修法：同一节点批内复用一个 `Engine`（每节点只重置 `$server`），或按节点数设阈值降级为函数式一次性执行；顺手统一两条路径的 `$options` 传参（都传空 map 或都传 nil 并注释说明）。
- 置信度：中高（代码路径确定；具体放大倍数未经实测，不夸大）。

## CONV-13 [P3 · 潜伏] injectScriptGlobals 的十处 SetGlobal 全部吞错误，注入失败静默表现为脚本里变量缺失

- 位置：`converter/script/globals.go:28-39`（十行 `_ = e.SetGlobal*`）。
- 证据：`SetGlobal` 的失败路径是 JSON 序列化失败或 `JSON.parse` 构造失败（`engine.go:105-120`）—— 对纯数据型 arguments 几乎不触发，但一旦触发（如 arguments 里含不可序列化值），脚本侧只是「变量不存在」而非「注入失败」，排障要多绕一圈。`runFileMode`（`filemode.go:56-58`）与 `runFunctionForm`（`operator.go:117`）读路径已经把注入失败走 error 返回了，唯独 `injectScriptGlobals` 这一层吞掉。
- 另注：Round0 前序审查曾报「artifactProviderHolder 无同步」——已核实 `artifact.go:30` 现为 `atomic.Value` 且注释自述（saveconv-12），属实已闭合，不重复上报；`isIPv4/isIPv6` 已改为 `net.ParseIP`（`proxyutils.go:55-68`，注释自述 saveconv-7），亦已闭合。
- 可达性：潜伏。
- 建议修法：`injectScriptGlobals` 改为返回 error 并由三处调用方（`operator.go:90/120`、`filemode.go:59`）处理；最低成本是至少 Warn 一条含失败变量名的日志。
- 置信度：中（触发概率低，但吞错误的事实确定）。

---

## 核实为「已闭合 / 不成立」清单（防止重复上报）

| 项 | 证据 |
|---|---|
| 空正则污染（regexRename/regexDelete） | `filters.go:159-163`、`181-185` 已加空 pattern 守卫，与 Filter/Discard 同口径；Round0 的洞已闭合。 |
| `argInt` 双扫描不查 err | `resolve.go:134-149` 已改为单次扫描并检查 err（注释自述 E 条闭合）。 |
| `isIPv4/isIPv6` 按字符计数误判 | `proxyutils.go:55-68` 已统一 `net.ParseIP`（saveconv-7）。 |
| `artifactProviderHolder` 无同步 | `artifact.go:30` 已为 `atomic.Value`（saveconv-12）。 |
| `isFunctionForm` 误判丢数据 | 不成立：两条分支均保留原节点（`operator.go:94-96`/`137-139`），最差是改写不生效，单列 CONV-8 P3。 |
| Go regexp ReDoS | 不成立：RE2 无回溯；CONV-5 只报双口径与长度问题，不报 ReDoS。 |
| 「ctx 超时已防护」误判 | `RunStringContext` 本身正确，但无生产调用方（CONV-1），不得据此声称已防护 —— 与 CLAUDE.md 第 35.9 节的既有裁定一致。 |

## 消费方与接线条件一览

| 接线动作 | 随之生效的条目 |
|---|---|
| 生产代码 import `converter/script`（或 `_` 空白 import） | CONV-1（超时）、CONV-2（SSRF）、CONV-3（内存）、CONV-4（日志）、CONV-6（init 副作用）、CONV-7、CONV-8、CONV-9、CONV-12、CONV-13 全部 |
| 把算子序列喂给 `processor.Run`/`RunInput`（含 `ParseOperators` 入口） | CONV-5（坏正则双口径）、CONV-10（DNS 滞留）、CONV-11（disabled 丢失）叠加生效；其中 CONV-2 的脚本文本可达性取决于算子是否由外部可控面（订阅配置/前端回传）产生 |

无接线则以上全部不可达（当前状态）；任何一条接线落地时，应先关 CONV-6（把 init 自动注册改显式）再逐条补齐 CONV-1/2/3/4 的前置条件。

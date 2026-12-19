# converter-adv R2 对抗复核（converter/processor + converter/script）

对象：`artifacts/review-10r/round1/converter-adv.md` 13 条（CONV-1..13）。
方法：证伪优先。逐条读源码核行号 + 全仓 grep 调用图（import / 调用点 / 配置消费点），
不信报告与注释的自述，只信代码。工作目录 `D:\newC\work\submatrix`，2026-12-16。
只审不修，不改源码。

## 0. 范围总判定：「生产零引用」属实，无间接接线

- `converter/(script|processor)` import 命中（全仓）：`converter/script/{hook,filemode}.go`
  import processor（非测试）；script 包 import 者全为自身 `*_test.go`
  （含空白 import `_ ".../converter/script"`，见 `converter/script/*_test.go:7-8`）；
  `save/save.go:134,150` 仅注释提及 script，无 import。`save/multiformat.go:9-10`
  只 import `converter/{model,producer}`。**生产代码（main/app/save/proxy/check）对两包引用为 0，属实。**
- `processor.(Run|RunInput|ResolveDomain|ParseOperators)` 调用点（70 命中）全部落在
  `converter/{script,processor}/*_test.go`；无生产调用方。`ScriptHandler`/`InputHandler`
  声明在 `converter/processor/pipeline.go:108`、`converter/processor/input.go:43`，
  唯一赋值点是 `converter/script/hook.go:14`、`converter/script/filemode.go:11` 的 init()，
  且 script 包本身无生产 import —— init() 当前永不执行。**无间接接线。**
- 配置面：`config.SubProcessConfig`（`config/config.go:26-49`）全仓仅
  `app/config_migrate.go:38,240-242` 读 `ResolveDomain` 做迁移，无运行时消费；
  无字段提供算子序列/脚本文本（`callback-script` 走 `utils/callback.go` exec 白名单，
  不经 goja）。**没有用户输入面能把 `Script Operator` 喂进两包，属实。**

结论：13 条全部为潜伏缺陷（latent），定级口径「接线后立即生效的后果」与项目既有裁定
（CLAUDE §35.9、§37.3-1：不可达 ≠ 不存在，应记账不丢弃）一致。R1 的可达性总判定成立。

## 重点条目深核：CONV-1 / CONV-2 的证据与定级

### CONV-1 [P1 · 潜伏] 无超时执行路径 — verdict=confirmed（P1 恰当）

- 证据链全部复现：`converter/script/engine.go:187-191` `RunString` 以
  `context.Background()` 调 `RunStringContext`；带超时变体仅被
  `converter/script/engine_test.go:123` 测试调用；三处真实执行点
  `converter/script/operator.go:92`、`converter/script/operator.go:135`、
  `converter/script/filemode.go:67` 全调无超时版 `RunString`；
  `defaultScriptTimeout`（`engine.go:215-217`）全仓仅定义处命中，0 消费。
  `Operator`/`runFileMode` 签名无 ctx 参数位（`operator.go:26`、`filemode.go:34`），属实。
- 定级挑战：P1 是否过高？R1 口径是「潜伏 P1 = 接线后单脚本即可 DoS」。接线条件与
  CONV-6 的 init 短板叠加：只要一行 import，`while(true){}` 即永久占核且不可取消，
  进程只能重启 —— 单输入触发、持续性占资源、需重启恢复，符合 P1（DoS）而非 P2
  （需特定输入条件）。且包注释（`engine.go:9-11`、`engine.go:188-189`、`engine.go:199`）
  三处自认须改走带超时版，说明作者亦按「接入前必须修」定级，与 P1 一致。
  唯一可商榷处：R1 称「检测协程池若同步等待则整轮挂死」是假设性后果（当前无接线方），
  属接线后风险而非现网事实 —— 但 R1 已在可达性栏标潜伏，未冒充活缺陷，故不构成夸大。
- 判词：confirmed，潜伏 P1 恰当。建议维持（接线前必修，与 CLAUDE §35.9 裁定一致）。

### CONV-2 [P1 · 潜伏] ProxyUtils.download 无 SSRF 防护 — verdict=confirmed（P1 恰当）

- 证据链全部复现：`converter/script/proxyutils.go:201-223` `utilsDownload` 只有
  scheme 白名单（:202）+ 15s 超时（:205）+ 10MB LimitReader（:218），无私网/回环/链路本地
  拦截、无重定向校验、无端口限制、无 DNS rebinding 防护。对照本仓 `proxy/fetch.go`
  的 `guardDialer`（连接前查已解析 IP）确实未复用。注入点
  `converter/script/globals.go:31`、`converter/script/proxyutils.go:48` 属实。
  作者注释（`proxyutils.go:199-200`、`engine.go:12-13`）自认接线时必须补。
- 定级挑战：scheme 白名单 + 15s/10MB 上限是否使 P1 过高、应降 P2？否。R1 已指出
  scheme 白名单只挡 `file:`/`ftp:`，挡不住 `http://169.254.169.254/...` 与内网 http
  目标；响应体可被脚本读回写入节点字段后落盘外带；单次上限挡不住脚本循环调用。
  这是单脚本即可达的 SSRF + 潜在凭据/内网信息外带，符合 P1（接线后单脚本 SSRF）。
  与 CONV-1 同理，可达性栏已标潜伏，未夸大为活缺陷。
- 判词：confirmed，潜伏 P1 恰当。建议维持（与 CLAUDE §35.9 裁定一致）。

## 逐条判词（CONV-3..13）

| 条目 | R1 定级 | verdict | 核实证据（file:line） |
|---|---|---|---|
| CONV-3 无内存上限 | P2 潜伏 | confirmed | `converter/script/engine.go:38-45` New() 只 goja.New()+set console；无堆上限 API 调用。单步分配打爆内存的论述与 goja 语义一致；逐节点新建 Engine（`operator.go:85`）使峰值为单节点分配，R1 已声明，未夸大。P2 恰当。 |
| CONV-4 console 无节流 | P2 潜伏 | confirmed | `converter/script/engine.go:51-64` 五方法直通 slog.Log、无计数/截断；`engine.go:70-83` formatConsoleArgs 全量 fmt.Sprint 拼接；`slog.Log(nil,...)`（:54）属实。后果限可观测性/磁盘，P2 恰当。 |
| CONV-5 正则双口径 | P2 潜伏 | confirmed | `converter/processor/filters.go:22-25,43-46,165-168,186-189` 四处 Compile 失败 `return nil,err`；`converter/processor/conditional.go:60-65` matches 分支失败静默 return false、无日志；`converter/processor/pipeline.go:68-71` 任一算子报错整条 Run 返回 (nil,err)。R1 明确排除 RE2 ReDoS（正确），空 pattern 守卫（`filters.go:15-21,38-42,159-163,181-185`）确已存在，未重复上报旧洞。双口径属实，P2 恰当。 |
| CONV-6 init 无声上膛 | P2 潜伏 | confirmed | `converter/script/hook.go:13-15`、`converter/script/filemode.go:10-12` 无条件覆写全局函数变量，无开关/日志。R1 称其为「接线门槛最低」属实：一行 import 即启用，与 CONV-1/2 接线条件同源。P2 恰当（架构风险而非直接可利用缺陷）。 |
| CONV-7 $substore 注释假承诺 | P2 潜伏 | confirmed | `converter/script/globals.go:20-23` 注释称 `$substore(部分)` 已实现；实际注入表 `globals.go:28-39` 无 $substore。后果为改写不生效（`operator.go:92-96,135-139` 容错保留原节点），R1 已声明非崩溃/丢数据。P2 略重但在「契约假承诺」口径内可接受；注：严格按后果（静默不生效）亦可 P3，本轮不下调。 |
| CONV-8 isFunctionForm 子串匹配 | P3 潜伏 | confirmed | `converter/script/operator.go:57-67` 四子串匹配属实；误判两分支保留原节点（`operator.go:94-96`、`operator.go:137-139`），不丢数据，R1 已核实容错链。P3 恰当。 |
| CONV-9 Runtime() 暴露裸句柄 | P3 潜伏 | confirmed | `converter/script/engine.go:210-213` 返回 *goja.Runtime 属实；包内唯一消费 `globals.go:31` 传 proxyUtils。并发复用风险为接线时注意事项，R1 已标潜伏未夸大。P3 恰当。 |
| CONV-10 resolveDomain 超时管不住 goroutine | P3 潜伏 | confirmed | `converter/processor/resolve.go:94-119` 缓冲1通道+5s timer，net.LookupHost 不收 ctx（注释 :96-100 自认）；sem 默认 concurrent=8（`resolve.go:38-41,51`）封顶滞留量，R1 量级估算正确。argInt 已单次扫描查 err（`resolve.go:134-149`），R1 未重复上报旧条，正确。P3 恰当。 |
| CONV-11 disabled/RawOperator 假保留 | P3 潜伏 | confirmed | `converter/processor/pipeline.go:17-25` Operator 仅 Type/Args/CustomName；`pipeline.go:27-30` RawOperator 已定义；全仓 grep RawOperator/disabled 仅命中该注释三行，0 引用；`pipeline.go:33-53` ParseOperators 只摘三字段；Run（:57-75）不查 disabled。属实，P3 恰当。 |
| CONV-12 逐节点 New Engine + JSON 往返 | P3 潜伏 | confirmed | `converter/script/operator.go:82-107` 每节点 New()+SetGlobal；`converter/script/engine.go:92-98` map/slice 走 JSON 往返；快捷路径传 nil options（`operator.go:90`）vs 函数式传空 map（`operator.go:120`）口径差属实。R1 声明放大倍数未经实测，未夸大。P3 恰当。 |
| CONV-13 injectScriptGlobals 吞错误 | P3 潜伏 | confirmed | `converter/script/globals.go:28-39` 十行 `_ = e.SetGlobal*` 属实；失败路径为 JSON 序列化/构造失败（`engine.go:105-120`）。R1 附带闭合两项复核属实：`converter/script/artifact.go:30` 已为 atomic.Value；`converter/script/proxyutils.go:55-68` isIPv4/isIPv6 已改 net.ParseIP。P3 恰当。 |

## R1 中可商榷但不构成推翻的点

1. CONV-7 定级 P2 略重：后果是「改写静默不生效」（容错保留原节点），按 CONV-8 同口径
   可落 P3。R1 已说明危害边界，本轮保留 confirmed 不下调，仅备注。
2. CONV-1「整轮挂死」后果依赖未来接线方在同步路径执行 Run，当前无证据表明接线方会
   同步等待 —— R1 用「若」字条件句表述（"将来若..."），未冒充现网后果，不扣分。
3. CONV-5 的「pattern 长度无上限、编译开销可放大」为弱论述（RE2 编译大 pattern 耗时
   有限），但 R1 核心论点（双口径 + 裸 err 丢上下文）成立，不影响判词。

## 统计

- R1 共 13 条。confirmed 13，refuted 0，downgrade 0，upgrade 0。
- 潜伏 P1：2 条（CONV-1、CONV-2）；潜伏 P2：5 条（CONV-3、4、5、6、7）；
  潜伏 P3：6 条（CONV-8、9、10、11、12、13）。
- 「生产零引用」总判定经全仓 grep 复核属实，无间接接线（无 embed、无空白生产 import、
  无配置喂入面）。R1 的潜伏标注与定级口径（接线后后果定级、记账不丢弃）与 CLAUDE
  §35.9/§37.3-1 既有裁定一致，未发现夸大可达性。

## 最被夸大的一条

无实质夸大。若必须指出相对最弱的一条：**CONV-7（$substore 注释假承诺）定 P2 偏重** ——
其实际后果与同为 P3 的 CONV-8（isFunctionForm 误判）同级：都是「改写静默不生效、
原节点保留」，不丢数据、不涉安全。R1 给 P2 的理由是「注释假承诺、排障成本高」，
属可观测性/契约问题，按 R1 自己的口径（P3=契约不一致）应为 P3。建议后续轮次将其
校准为 P3；本轮因 R1 已完整披露后果边界且仅高一级，不作 downgrade 判词，仅记此注。

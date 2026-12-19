# R3 决策 — check-core + check-platform（只决策，不修源码）

- 输入：`round1/check-core.md`（CHECK-01~13）、`round1/check-platform.md`（PLATFORM-1~13）、`round2/check-core.md`、`round2/check-platform.md`。
- 口径：`CLAUDE.md:37.4` 三档。fix-now=可达+严重后果（安全绕过/权限误判/数据被他人看到或覆盖/请求被拒/进程停机/产物错误）；fix-later=真实但不可达或仅可读性/一致性/体验；drop=触发不可构造或后果链断在消费方，refuted 子主张必 drop。
- 计量：按 26 条顶层条目计 fix-now 8 / fix-later 16 / drop 2（PLATFORM-8、PLATFORM-12）；另有 3 条被拆出的子主张单独 drop（CHECK-01 的 history_score 部分、CHECK-13 的 int32 部分、PLATFORM-7 的双计部分）。拆分后共 29 个决策单元 = fix-now 8 / fix-later 16 / drop 5。

---

## fix-now（8）

### CHECK-01a [P1，仅 `_state`/`skipped`/`_state_reason` 部分] 上游伪造内部状态直通检测并污染落盘

- 定级理由：YAML/JSON 订阅可携带 `skipped:true` 或 `_state:"alive"/"slow"`（`proxy/group_fetch.go:273-277,344-348` 只写不删，`proxy/parse/normalize.go` 零处理）。伪造 `skipped+_state=alive` 的未测节点绕过测活/测速进 `all.yaml`，伪造 `_state=slow` 把真存活节点排除出 `all.yaml`（`save/save.go:771-787`、`check/analysis_stats.go:172-179`）。可达+产物错误+状态造假，P1 保留。
- **范围限定：只修 `_state`/`skipped`/`_state_reason` 伪造子主张。`history_score` 部分不修（见 drop）。**
- 确切修法：在拉取清洗处加一个共用小函数（与 `sub_url` 赋值同位置），对每条入站节点无条件 `delete(mapping,"_state"); delete(mapping,"_state_reason"); delete(mapping,"skipped")`，随后原有 `MatchesProtocol` 命中再写入本程序自己的 `skipped/_state/_state_reason`（顺序不可反）。远程路（`group_fetch.go:273-277`）和本地内容路（`:344-348`）两处调用同一函数，与 `check/history_load.go:56-58` 的历史池清洗对齐。不动 `history_score` 的类型处理与封顶（`check/check.go:2463-2470,2495-2497`）——该子主张已被 round2 推翻/夸大。
- 改动文件：`proxy/group_fetch.go`（新增清洗调用，两条入站路径）、新增/扩展 `proxy/group_fetch_test.go`。不需改 `check/check.go`、`save/save.go`（消费方口径不变）。
- 需补回归断言：
  1. 入站 YAML 节点带 `skipped:true,_state:"alive"` → `FetchGroupProxies` 返回的 mapping 中三键全无（远程与本地两路各一条用例，必须先能红）。
  2. 协议过滤仍生效：命中 `filter-protocols` 的节点清洗后由本程序写入 `skipped:true`（断言仍能进 `all-raw.yaml`、不进 `all.yaml`）。
  3. 端到端一半：带伪造 `_state=slow` 的节点测活通过后进 `all.yaml`（或至少在 `nodes-view.json` 中状态由真实判定决定，不残留入站值）。
  4. 不变式：`total == alive+skipped+slow`；`sum(geography_distribution) == alive_count`；`sum(protocol_distribution) == alive_count`；`output/groups/*/all.yaml` 中 `_state` 出现 0 次（CLAUDE 第 14/16/18 节口径，改此路径必跑）。

### CHECK-04 [P2] 地区查询失败被误标「不在允许列表」并软禁用

- 定级理由：`checkJobLocation`（`check/check.go:2424-2430`）查询出错/空与不在 `NodeLoc` 同返 false，消费方 `:988-994` 无条件写 `_state=skipped`。位置查询网络抖动即触发，真存活节点被排除 `all.yaml`，且原因误导排查。可达+产物错误。
- 确切修法：`checkJobLocation` 改三态返回（通过/不在名单/查询失败）。消费方：不在名单才写 `_state=skipped`+原因「地区不在允许列表内」；查询失败（含 `checkJobLocationSafe` 的 panic 隔离路径，`:1298-1308`）按存活放行、不写 `_state`，并 `slog.Warn` 记节点名+错误（与 ISP 标签查询失败降级同口径）。
- 改动文件：`check/check.go`、`check/*_test.go`（新增三态用例，可放现有 check 测试文件风格内）。
- 回归断言：查询报错 → 节点存活进 `resultChan` 且无 `_state=skipped`；国家不在名单 → `_state=skipped` 且原因文案不变；国家在名单 → 存活原样。不变式：`sum(geography)==alive_count`（查询失败节点记 `Unknown` 恰一次）、`total==alive+skipped+slow`。

### CHECK-05 [P3] 块模式可产出空节点名

- 定级理由：round2 降 P3，但触发可由用户配置直接构造——块表只含 `[country]`（或 `[country,index]` 首节点）且该节点国家查询失败即得空名（`check/check.go:1611-1683,1873-1888`，`utils/dedup.go:307-330` 无空名守卫）。空名 proxy 落 `all.yaml`，mihomo 按名引用未定义/整份订阅可能被拒。可达+产物错误，修法一行兜底，故 fix-now（低优先序）。
- 确切修法（两道防线，与 R1 一致）：① `check/check.go` 块模式分支：拼装结果 `TrimSpace` 为空时依次回退原始名（`raw_name`）→ 组名；② `utils/dedup.go` `RenameDuplicateNodes` 入口对空名统一兜底为 `node` 再去重（防其他生产者）。
- 改动文件：`check/check.go`、`utils/dedup.go`，测试 `check/name_blocks_test.go`（已有块模式测试集）。
- 回归断言：`[country]`+国家失败+raw 名非空 → 用 raw 名；raw 也空 → 用组名；save 层喂空名列表 → 无空名、无重名。不变式不变：`sum(geography)==alive_count`、`sum(protocol)==alive_count`（空名节点此前记 Unknown，不受影响）。

### CHECK-06 [P2] `SetupMihomoDNS` 覆写 `SystemResolver` 且中间态写空解析器

- 定级理由：`check/mihomo.go:52-54` 先赋仅含 Default 的 bootstrap 给 `DefaultResolver`+`SystemResolver`，`:122-123` 再覆写且同样动 `SystemResolver`；与 CLAUDE 第 10 节固化结论（绝不能覆盖 `SystemResolver`，曾致全线 0 可用）正面冲突。有自定义 DNS 即每组每轮触发，nameserver 全失败时系统兜底被换走。可达+产物全灭风险，修法不涉架构。
- 确切修法：删掉 `:52-54` bootstrap 中间赋值，只写 final 一次（`:122-123` 保留）；且 final 只赋 `DefaultResolver` 与 `ProxyServerHostResolver`，删去对 `resolver.SystemResolver` 的赋值。无自定义 DNS 的 `:33-35` 直接 return 保持不变。
- 改动文件：`check/mihomo.go`，新增 `check/mihomo_dns_test.go`（注意保存/恢复包级解析器，`t.Cleanup` 还原）。
- 回归断言：调用前保存 `resolver.SystemResolver` 指针，`SetupMihomoDNS`（含自定义 nameserver 全失败情形）后断言指针不变；断言 `DefaultResolver` 非 nil；无 DNS 配置路径断言两解析器均未被改动。

### PLATFORM-1 [P1] OpenAI 判定与真实端点脱节，GPT+ 恒不可达

- 定级理由：round2 独立复抓坐实——`cookie_requirements` 真实响应只有 `cookie_consent_required`，无 `unsupported_countries` 两键，`cookieRequirementsSupported`（`check/platform/openai.go:203-209`）恒 false；实际请求根路径 `ios.chat.openai.com/` 恒 403（`:26,100`），且真路径 `server_status/v1` 的 `status` 真实值是 `normal`，不在当前白名单（`:168-186`）。`check/check.go:1419-1423` 要求 `clientOK && cookiesOK` → GPT+/GPT 永不打出。每次开 openai 检测必触发，系统性漏报。
- 确切修法：① cookies 判据改按真实响应：2xx 且 JSON 含 `cookie_consent_required` 键且为 bool false → `cookiesOK=true`；键缺失/非 bool → false（fail-closed 不变）；② client URL 改注释中的真路径 `/public-api/mobile/server_status/v1`；③ `clientServerStatusSupported` 白名单加 `"normal"`。状态码闸（2xx 外 fail-closed、`ErrRetryableStatus`）保持不变。
- 改动文件：`check/platform/openai.go`、`check/platform/regression_test.go`（替换虚构响应样本为实测形态：`:213` 附近的 `{"unsupported_countries":{}}` 与缺键用例）。
- 回归断言（httptest，样本取真实抓取形态）：`{"cookie_consent_required":false}` → cookiesOK=true；缺键 → false；`{"status":"normal"}` → clientOK=true；403 → (false, ErrRetryableStatus) 原口径不变。端到端断言两项皆真时 GPT+ 标签可打出。

### PLATFORM-2 [P1] withRetry 覆盖上一轮正向证据

- 定级理由：`check/check.go:2384-2403` 每轮整组覆盖闭包变量（`:1450` cookies/client、`:1460-1469` copilot、`:1434-1442` x）。429/5xx 为常态，末轮仍是可重试 err 时正向证据被抹掉，标签整体消失，与 `applyOpenAIResult`（`:1408-1424`）自注意图相悖。可达（限流即触发）+产物错误。round2 收窄：末轮为确定性 `(false,nil)` 时以最新轮为准，不算丢失——修法必须分清这两态。
- 确切修法：三个闭包统一口径——轮内 err 非 nil 时对 ok 做单调合并（`acc = acc || cur`）；轮内 err==nil（确定性结论）时直接以本轮值为准覆盖累积值。最终落盘时：OpenAI 走既有 `applyOpenAIResult(acc…)`；Copilot/X 改掉 err 非 nil 直接 break 不落盘（`:1466-1469`、`:1439-1442`）——有任一轮正向证据即写字段（`Copilot`/`X`），err 只决定是否继续重试。建议抽纯函数级合并逻辑供测试（三处共用，不逐处各写）。
- 改动文件：`check/check.go`（三处闭包消费点）、新增对应回归测试（`check/` 包内，与现有 platform 重试测试同文件或新文件）。
- 回归断言（先能红，脚本化响应序列）：第 1 轮 cookies=true/client=429、第 2 轮 cookies=502 → 最终 cookiesOK=true 不被抹；序列尾轮改确定性 `(false,nil)` → 以 false 为准（不误保留）；Copilot 主页 200 后 API 429、次轮主页 429 → `homeOK` 仍落盘为 true；X 同形一条。

### PLATFORM-5 [P2] Gemini 降级对未知国家码返回 Normal（假解锁）

- 定级理由：链条已闭合（round2）：policies 页返回库未收录三字母码 → `GetGoogleCountry` 原样返回（`check/platform/google_loc.go:51-55`）→ `check/check.go:1531-1541` 非空即走降级 → `CheckGeminiByCountry` 对 `countries.Unknown`（`Alpha3()==""`）查 `blockedRegions[""]` 未命中 → `AccessNormal`（`check/platform/gemini.go:179-184`）。产出假 GM 标签，产物错误。
- 确切修法：`CheckGeminiByCountry` 在 `ByName` 后加守卫——结果为 `countries.Unknown` 时返回空 Region（无结论）；主路径 `toAlpha2`（`:187-193`）同步：Unknown 时返回空串，使两条路径 Unknown 口径统一为无结论。
- 改动文件：`check/platform/gemini.go`、`check/platform/regression_test.go`。
- 回归断言：未收录码（如 `XAA`）→ 空结论（≠Normal）；已知受限码 → Blocked；已知正常码 → Normal；空 alpha2 → 空（原行为不变）。

### PLATFORM-6 [P1] X 探测方法与端点契约不符，恒判不可用

- 定级理由：round2 由 P2 升 P1 成立——`check/platform/x.go:16,25,30-31` 用 GET 无 `Authorization` 调 `guest/activate.json`，真实契约是 POST+Bearer（无 bearer 的 POST 同样 403，多源公开实测一致）。成功条件（读到非空 `guest_token`，`:48-51`）对真实端点永不成立，403 又被判 `(false,nil)` 确定性结论（`:53-57`）→ X 标签恒空，与 PLATFORM-1 同级的系统性漏报。
- 确切修法：改 POST 请求并加 `Authorization: Bearer <web bearer>` 头，bearer 取 X 前端公开 web bearer（与 `check/platform/disney.go:35` 内嵌 Bearer 同形；具体值须在修复时从当前 X 前端 bundle/HAR 取真实值并注释来源与轮换失效形态——决策阶段不编造该值）。端点抽为包级变量（仿 openai 的 `openaiClientURL` 形态）以便测试注入。成功判据不变（`guest_token` 非空）。
- 改动文件：`check/platform/x.go`、`check/platform/regression_test.go`（或同包测试文件）。
- 回归断言（httptest 替身）：请求方法为 POST 且带 `Bearer ` 前缀头；替身返回 `{"guest_token":"x"}` → (true,nil)；403 → (false,nil) 确定性口径不变；空 token → false。注：修复后需在可达网络复测真实端点一次（round2 本机 curl 超时未复现原始请求），此项列为修复时验证动作而非代码。

---

## fix-later（16 条顶层条目）

### check-core 侧

| ID | 理由（一行） | 何时处理 |
|---|---|---|
| CHECK-02 ListenPacket 旁路组代理 | 机制属实（`check/proxy_dialer.go:111-114`），但需「配了组代理 + UDP 协议节点」组合才触发；根治需实现 UDP ASSOCIATE（SOCKS5）/HTTP 无法承载 UDP 的取舍，属协议层改动，不宜本轮以日志冒充修复 | 做 proxy_dialer 重构时一并处理，届时不支持的组合须显式告警/拒绝 |
| CHECK-03 DNS rebinding TOCTOU | 窗口存在（`check/dialguard.go:46` 一次解析 vs mihomo 二次解析拨号），但需攻击者权威 DNS 以 TTL 轮换两次应答，条件苛刻；根治需把解析结果钉住交给 mihomo（自定义 resolver），架构级改动 | 与 dialguard/解析器改造同一轮，先在注释中记清残余窗口 |
| CHECK-07 每组固定 sleep 10s | 每轮必现的死时间（N 组串行 +10N 秒），但后果仅轮次时长/进度体验，无产物错误；删除前须逐一确认计数来源确全由 Join 保证（round2 已核：sleep 冗余） | 下次动 `run()` 收尾时删，只留 `WaitSettled` 条件等待 |
| CHECK-08 SuccessLimit 超额口径分叉 | 仅 nodes-view/日志计数与 `all.yaml` 不一致（`all.yaml` 本身正确），属一致性展示问题 | 定「上限」语义时统一截断三份产物或标注超额 |
| CHECK-09 skipped 直通计数不一致 | 仅进度分母与 `Available` 展示受影响，产物无错 | 与 CHECK-08 同批改计数口径 |
| CHECK-10 报告无锁读 SubStats | 裸读点存在，但现调用链无并发写者证据，属未类型化的潜伏前提；round2 已降为潜伏 | 读侧统一快照拷贝，与写侧同口径，随统计模块改动一并做 |
| CHECK-11 StartProgress 包级变量 | 二次 Stop 的 double-close panic 路径存在，但唯一消费方串行调用，需重入才触发，潜伏 | 给生命周期收进 `ProgressTracker` 实例（带 `sync.Once`）时处理 |
| CHECK-12 speedON/mediaON 包级耦合 | 生产串行下无现行错果，纯可测性/未来并行风险 | 与 CHECK-10/11 同批收进实例字段 |
| CHECK-13 etaLimit 回退全局（子主张部分） | 组上限为 0 时回退全局致 ETA 归零属实，但仅 `/api/status` 展示层 | 改组级 0=不限语义时顺带修；int32 部分 drop 单列 |

### platform 侧

| ID | 理由（一行） | 何时处理 |
|---|---|---|
| PLATFORM-3 双层超时口径 | 10s 短路 30s 属实，但 30s 非设计承诺（注释自认防挂死兜底）、10s 是固化默认；round2 已降 P2，后果是慢首包节点无结论+重试延迟，非假标签 | 定 platform 超时统一语义时一次对齐（client.Timeout 与 ctx 取同一口径），改前须确认放宽的流量预算决策 |
| PLATFORM-4 YouTube 3xx 闸口径 | 闸口径不一致是事实，但 Go client 默认跟随重定向，resp 见 3xx 仅剩超限/非 http(s) 跳转等异常形态，后果仅静默漏一个地区标签；round2 已降 P3 | 与 PLATFORM-1 同批把闸改 `<200 \|\| >=300` 口径时顺带 |
| PLATFORM-7 测速字节口径残留 | 「双计」表述已证伪（见 drop）；残留真实部分仅为 `minPartialSpeedBytes` 与速度分子不同源的精度瑕疵（个位数百分点量级） | 改测速口径时统一分子数据源，量级不值得本轮 |
| PLATFORM-9 Netflix Request==nil fail-open | 生产 `http.Client` 的 resp.Request 恒非 nil，仅自定义 Transport/测试替身可达；非英文提示页漏检亦属边缘 | 下次改 netflix 判据时顺带 fail-closed + marker 按键节点化 |
| PLATFORM-10 TikTok 正则大小写 | 「页面已改小写」为未实测假设，当前形态无样本可证已坏；放宽正则本身无害但缺触发证据 | 拿到真实页面样本或改 tiktok 时放宽大小写 + 结构变化 Debug 日志 |
| PLATFORM-11 Disney 字段缺失无日志 | 仅可观测性：字段改名导致全体 false 时无线索，产物本身与「不支持」同出口 | 改 disney 三步解析时补脱敏键集 Debug 日志 |
| PLATFORM-13 两处死参数 | `cancel`/`statusCode` 参数确属残留，但仅维护误读风险，无行为后果 | 删参数的纯清理，随下次触碰 cloudflare.go/google.go 时做 |

---

## drop（2 条顶层 + 3 条子主张）

| ID | 判定 | 理由（写清不可达点，防下一轮重报） |
|---|---|---|
| PLATFORM-8 CheckSpeed 显式 0 被压 30s | drop | 前提「显式 0 期望不限」已被 `config/group.go:471-481` 三态语义证伪（0/负数回落默认，非有效语义）；走 `ResolveGroup` 的生产路径拿到的是解析后正值，30s 分支仅裸调传 0 的测试路径可达，生产无消费方。err 分类抖动仅日志层。 |
| PLATFORM-12 CheckGoogle AND 语义 | drop | 全仓零外部调用（`CheckGoogle(` 仅定义行）；真活路径用 `CheckGstatic`。未来接线时按名改名/加注释即可，当前无消费方、无后果链，不立 fix 账。 |
| CHECK-01 的 `history_score` 子主张（拆出） | drop（子主张级） | round2 证伪原文夸大：`check/check.go:2463-2470` 只认 `int/float64`，goccy YAML 的 `uint64` 落 default=10，`:2495-2497` 封顶 20，伪造 9999 不可直通；仅 JSON/float 形态可达上限附近，且历史分仅影响池内排序、不进 `all.yaml` 准入。本轮按 lead 指令不修此子主张（不改类型分支、不改封顶）；CHECK-01 的 fix-now 只覆盖 `_state/skipped/_state_reason` 部分。 |
| CHECK-13 的 int32 截断子主张（拆出） | drop（子主张级） | 触发需 >21 亿节点，不可构造；`NewProgressTracker` 已有 MaxInt32 钳制，`SetETATotalJobs` 仅是口径不一致。 |
| PLATFORM-7 的「双计/系统性高估」子主张（拆出） | drop（子主张级） | round2 逐行证伪：`speed.go:214-225` 两源二选一赋值不相加，标题「双计」不成立；「系统性高估」无证据（TLS/TCP 头仅百分点量级）。残留口径瑕疵已在 fix-later 账内（PLATFORM-7 本条）。 |

---

## 执行边界

1. 本文件只决策，未改任何源码、未 commit。fix-now 的 8 条按上列确切修法实施时，每条须先落能红的回归断言再改（CLAUDE 37.4 门禁）。
2. 改统计/状态口径的条目（CHECK-01a、CHECK-04、CHECK-05）落地后必跑双不变式：`sum(geography_distribution)==alive_count`、`sum(protocol_distribution)==alive_count`，并核 `total==alive+skipped+slow`；不引入新的 `_state` 字符串。
3. PLATFORM-6 的 bearer 真实值与 PLATFORM-1 的端点样本须在修复时以真实抓取为准（本决策引 round2 的 2026-12-16 实测形态），不许凭样本虚构值写死判据或测试夹具。

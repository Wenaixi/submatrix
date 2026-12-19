# R1 check/platform 全面审查（只审不修）

- 范围：`check/platform/**` 全部平台判定（cloudflare/openai/netflix/youtube/gemini/copilot/speed/disney/tiktok/x/iprisk/google/google_loc）+ 直接消费方 `check/check.go` 相关分支（withRetry、mediaCheck、标签落盘）。
- 基线：CLAUDE.md 第 37 节 check-platform 结论（8 项已落地修复）逐项核对真伪，另查状态码闸、正文判据、重定向落地、并发首胜、超时、误判解锁标签、字节计数。
- 新发现：PLATFORM-1 ~ PLATFORM-13（共 13 条）。已真修复单列在文末，不重复报。
- 行号以当前工作区文件为准。

---

## PLATFORM-1 | P1 | OpenAI 判定与真实端点响应脱节，GPT⁺ 恒不可达（系统性漏报解锁）

- 位置：`check/platform/openai.go:94`（CheckCookies）、`check/platform/openai.go:140,155-187`（CheckClient / clientServerStatusSupported）
- 证据：
  - 实测（WebFetch，2026-12-16）：`GET https://api.openai.com/compliance/cookie_requirements` 实际返回 `{"cookie_consent_required": false}`，**根本没有 `unsupported_countries` 键**。当前 `cookieRequirementsSupported` 在两键都缺失时 fail-closed 返回 false（openai.go:203-209）→ cookiesOK 对真实端点**恒 false**。
  - 实测：`GET https://ios.chat.openai.com/`（HEAD 等价路径）返回 403 `{"cf_details":"Request is not allowed...", "type":"dc"}`，且根路径并非注释所写的 `/public-api/mobile/server_status/v1` JSON 接口（openai.go:99-100 注释与 openaiClientURL 变量不符，实际请求的是根路径）。403 经状态码闸 return false（openai.go:125-130）→ clientOK 只能为 false；即便 200，`clientServerStatusSupported` 要求 `status=ok/available/success` 或 `supported/available=true`，真实响应无此字段，一律 false。
  - 消费侧 `check/check.go:1419-1423`：`Openai=true(GPT⁺)` 要求 `clientOK && cookiesOK` 同时成立。两项对真实端点都不可能成立 → **GPT⁺ 永不打出**；`OpenaiWeb(GPT)` 单项成立也同理不可达。所有节点 OpenAI 标签恒空。
- 可达性：高（每次 mediaCheck 开 openai 平台必触发）。
- 触发条件：开启 openai 平台检测。
- 建议修法：先实测两端点真实响应再定判据：cookies 端点应以 `cookie_consent_required` 字段存在性+类型作正向证据（或改请求真实返回 unsupported_* 的接口）；client 端点 URL 改为注释中的 server_status 真实路径并按其实测 JSON 结构定正向字段。补一条 httptest 回归：响应形态取自真实抓取样本。
- 置信度：高（端点实测响应与代码判据直接冲突）。

## PLATFORM-2 | P1 | withRetry 重试后丢弃上一轮已得正向证据的 ok 值，瞬时 429/5xx 抹掉已确认解锁

- 位置：`check/check.go:1434-1455`（openai）、`:1460-1469`（copilot）、`:1434-1442`（x，同形）；`check/platform/openai.go:44-52`；`check/platform/copilot.go:45-47,72-73`
- 证据：
  - `withRetry`（check.go:2384-2403）重试时直接以新一轮返回值覆盖闭包变量 `cookiesOK/clientOK`、`homeOK/apiOK`、`ok`。`applyOpenAIResult` 的注释（check.go:1408-1414,1453-1454）明说「子检测 err 时仍按已有布尔写标签，不因一侧 err 整项丢弃」——该语义只在**最后一轮**成立：若第 1 轮 cookies=true、client=429 返回 (true,false,ErrRetryable)，第 2/3 轮 cookies 侧瞬时 502 → cookiesOK 被覆盖为 false，GPT 标签整体消失。与注释意图相悖。
  - Copilot 同形：`CheckCopilot` 主页 200 后 API 429 返回 `(true,false,err)`（copilot.go:72-73），重试轮若主页 429 → `(false,false,err)`，`homeOK=true` 被抹掉；且 check.go:1466-1468 最终 err 非 nil 直接 break，`homeOK/apiOK` 完全不落盘。
  - X 同形：check.go:1439-1442 err 非 nil 直接 break 不写 `job.Result.X`。
- 可达性：高（429/5xx 是常态，上游限流即触发）。
- 触发条件：任一轮拿到正向证据、后续轮瞬时失败（或反之首轮失败末轮成功但成功轮是确定性 (false,nil) 覆盖）。
- 建议修法：在闭包内对 ok 做单调合并（任一轮 true 即保留），或 withRetry 返回历轮结果取 OR；Copilot/X 与 OpenAI 统一口径（有正向证据即落盘，err 只决定是否重试）。
- 置信度：高（代码路径确定）。

## PLATFORM-3 | P1 | 平台探测超时被 mediaClient.Timeout（默认 10s）短路，组级 MediaCheckTimeout 与 30s 兜底双双失效，429 语义被超时误伤

- 位置：`check/platform/request_ctx.go:14,21-26`（platformReqTimeout=30s）；`check/check.go:1362-1370`（mediaClient.Timeout=MediaCheckTimeout，默认 10s）；`check/platform/openai.go:55-66,98-120`（网络错误透传 err）
- 证据：
  - 每个 CheckX 经 `newPlatformRequest` 在父 ctx 上再叠 30s（request_ctx.go:25）。但实际发请求用的是 `mediaClient`，其 `http.Client.Timeout`（10s，etags check.go:1369）是整请求硬上限，**先于** 30s ctx 到期。于是 30s 兜底恒不可达，慢首包节点在 10s 被判网络错误。
  - 网络错误在 isRetryable（check.go:2349-2365）中：`context.DeadlineExceeded`/`net.Error.Timeout()` → 可重试，withRetry 最多打 3 轮 × 10s + 退避；每轮都是同一天花板，无任何放宽。
  - 被标记重试的 err 是 client Timeout 的 `Client.Timeout exceeded`（`url.Error` 包裹），而非 platform 的 ErrRetryableStatus——日志与判定口径混杂，且地区性封锁（慢握手慢首包）被误记为网络故障重试三轮后仍无结论。
  - 对比：组级 DownloadTimeout 显式 0 已有三态注释（check.go:1086-1088），但 mediaTimeout ≤0 时强制 10（check.go:1363-1365），用户显式填 0 想「不限」的心智同样被静默改写（此处不同于 download 处注释，指 MediaCheckTimeout 这条）。
- 可达性：高（每次媒体检测）。
- 触发条件：`media-check-timeout<=10`（默认）或节点首包慢。
- 建议修法：两层超时取同一口径：mediaClient.Timeout 应 ≥ platformReqTimeout，或 platform 请求用浅拷贝 client 并清零 Timeout（参照 speed.go:114-122 的做法）；`mediaTimeout<=0` 时不要压 10s 与 30s 冲突，或在文档/UI 标明 0 的真实语义。
- 置信度：高。

## PLATFORM-4 | P2 | YouTube 3xx（301/302/307/308）未被状态码闸拦截，落到正文解析产生假地区/CN 误判

- 位置：`check/platform/youtube.go:63-68,77-83`
- 证据：`:77` 的闸是 `if resp.StatusCode >= 400`。Go http.Client 默认跟随重定向（至多 10 次），正常 3xx 不会出现在 resp 上——**除非重定向到非 http(s) 或超限**；但 301/302 分支（:63）只在 `Location` 含 google.cn/sorry 时回 CN，其余 3xx（如跳转到登录页/consent 页且跟随失败）会落入正文解析。而扶正文 CN 信号 `www.google.cn`（:95-99）对 consent/跳转页同样可能命中 → 非 CN 节点被判 CN（resolveYoutubeRegion 把 CN 转空，check.go:2283-2285，不打标签漏报）；反之跳转页残留 `INNERTUBE_CONTEXT_GL` 可打出未经 YouTube 页面验证的地区码。
- 可达性：中（需重定向链异常或 consent 跳转页 200）。
- 触发条件：CN/墙内 IP 触发 google.cn 跳转但非 301/302 型（如 307），或 resp 为 ErrUseLastResponse 形态。
- 建议修法：状态码闸改为 `<200 || >=300`（与 openai.go:78,125 同口径），301/302 只保留 CN Location 快路径；3xx 其余一律 ("",nil) 无结论。
- 置信度：中高（闸口径与同包其他平台不一致是事实；实际触发率取决于 Google 跳转形态）。

## PLATFORM-5 | P2 | Gemini 降级 CheckGeminiByCountry 对未知/空码返回 Normal，与主路径 fail-closed 口径相悖

- 位置：`check/platform/gemini.go:173-185,187-193`
- 证据：`CheckGeminiByCountry(alpha2)`：alpha2 为空返回空状态（:174-176，正确）；但 alpha2 无法识别时 `countries.ByName` 返回 Unknown，其 `Alpha3()` 为空串，`blockedRegions[""]` 不在名单 → 返回 `AccessNormal`（:181-184）。即「GoogleCountry 是个查不到的码」时降级结论是 Normal（可访问），而主路径 `toAlpha2` 对 Unknown 原样返回 a3（:188-191）再查 blockedRegions——两条同源数据的 Unknown 处理不一致。配合 check.go:1531-1541：bot/451 时只要 GoogleCountry 非空就落降级结论，未知码 → Normal 假解锁标签（GM）。
- 可达性：中（需 GoogleCountry 为 countries 库未收录码，如 XAA/XZZ 类占位或新码）。
- 触发条件：policies 页返回未收录 alpha-3，或 IP 归属地为未收录地区。
- 建议修法：`ByName==Unknown` 时返回空 Region（无结论），两条路径统一 Unknown→无结论。
- 置信度：中高（库语义已核对 biter777/countries v1.7.5 ByName 注释：未找到返回 Unknown）。

## PLATFORM-6 | P2 | X 探测方法与端点不符：GET 无 Bearer 调 guest/activate.json，真实接口要求 POST + Authorization，恒 403 被判确定性不可用

- 位置：`check/platform/x.go:16,25,30-31`
- 证据：`CheckX` 用 GET 请求 `https://api.x.com/1.1/guest/activate.json`，仅带 UA/Accept，无 Authorization 头。该接口真实契约是 **POST + `Authorization: Bearer <web bearer>`**（外部实测：无 bearer 的 POST 返回 403 `{"code":200,"message":"Forbidden."}`，带 bearer 的 POST 返回 200 guest_token）。GET 无 bearer 必然 403 → x.go:53-57 判 (false,nil) 确定性结论（不重试、不打标签）→ **X 平台检测对真实端点恒判不可用**，与 PLATFORM-1 同类的系统性漏报。
- 可达性：高（开启 x 平台必触发）。
- 触发条件：配置了 x 平台。
- 建议修法：改 POST + 嵌入 X 前端公开 web bearer（与 disney.go:35 内嵌 Bearer 的既有做法同形）；或换可匿名探测的端点。注意 bearer 会随前端发版轮换，需注释标注来源与失效形态。
- 置信度：高（外部多源实测一致；代码事实为 GET 且无 Authorization）。

## PLATFORM-7 | P2 | 测速字节计数双源不一致：copiedBytes 与 netBytes 可能重复计量同一数据，速度系统性高估

- 位置：`check/platform/speed.go:188,209-225,233`；`check/check.go:1085`（getNetBytes=BytesRead）
- 证据：`totalBytes` 优先取网络层增量 `curr-startNetBytes`（含 TLS/TCP 头），`useNetBytes` 为真时不再叠加 copiedBytes——此支无重复。**但兜底逻辑条件是 `if !useNetBytes || totalBytes <= 0`（speed.go:223）**，当 `curr>=startNetBytes` 但增量为 0（计数器未更新/连接复用缓存命中）时回退 `totalBytes=copiedBytes`，字段语义在两源间切换无日志区分（仅 Debug 的 use_net_bytes）。更关键的双计在限速路径：`networkLimitedReader` 按网络层字节触限返回人为 EOF（speed.go:56-58），而 `io.Copy` 统计的是应用层 copiedBytes；触限时 copiedBytes < limit ≈ netBytes，err==EOF 被当正常结束（speed.go:196），速度以 netBytes 计——**同一批字节被限流器与速度计算双重当作流量证据**，慢节点因限流触限被提前截断反而显高速。另 `minPartialSpeedBytes` 闸（:23,197）用的是应用层 copiedBytes，与最终速度分子（可能网络层）不是同一口径。
- 可达性：中（downloadMB 配置或连接复用时）。
- 触发条件：配置 download-mb，或复用连接读到缓冲数据网络层计数不涨。
- 建议修法：速度分子固定单一数据源（优先 copiedBytes，netBytes 只作上限校验告警）；触限 EOF 不参与速度判据或明确按 limit 计时截断；minPartialSpeedBytes 与分子同口径。
- 置信度：中（双计机理成立，但实际偏差量级取决于部署配置；本条记为口径缺陷而非必现数值错误）。

## PLATFORM-8 | P2 | CheckSpeed 超时双层叠加且 downloadTimeoutSec=0 时 client.Timeout 被父 client 覆盖语义混乱

- 位置：`check/platform/speed.go:114-138`
- 证据：`speedClient.Timeout` 在 downloadTimeoutSec>0 时设为该值、否则 30s（:118-122）；ctx 又叠同值 WithTimeout（:137）。组级显式 0（check.go:1086-1088 注释称「本组不额外等待」）在此被压成 30s——与调用方注释「显式 0 保留」的三态口径在测速侧不成立：用户填 0 期望不限速/不等待，实际收到 30s 硬顶。且 client.Timeout 与 ctxTimeout 同值时谁先到期取决于底层实现（http.Client.Timeout 是整请求墙钟，ctx 是同值），CancelCause 混杂，err 分类（DeadlineExceeded vs Client.Timeout）不稳定，影响上层 isRetryable/日志。
- 可达性：中（显式 0 或缺省配置时）。
- 触发条件：组级 download-timeout 显式 0。
- 建议修法：0 时 client.Timeout 清 0（不设）只靠 ctx，>0 时两者取其一并注释；与 config 层三态口径对齐。
- 置信度：中高。

## PLATFORM-9 | P3 | Netflix 落地 URL 判据用 Path 子串匹配，query/fragment 伪造可绕过；且 resp.Request 为 nil 时放行

- 位置：`check/platform/netflix.go:55-58`
- 证据：落地判据是 `!strings.Contains(resp.Request.URL.Path, "/title/81280792")`。① `resp.Request==nil` 时整个 if 跳过直接判地区解锁（:55 短路）；② query 中出现 `/title/81280792` 子串（如 `?next=/title/81280792`）落在 Path 概率低但登录页 URL 带 `?next=` 时 Path 是 `/login`，判据仍正确——真正残留是 ① 与「重定向到同片名页的地区提示变体 URL」（Path 仍含 title 但正文为提示页，此时靠正文两条英文 marker 兜底，:23-26，非英文提示页漏检）。
- 可达性：低中。
- 触发条件：resp.Request 为 nil（自定义 Transport/测试替身）或提示页非英文文案。
- 建议修法：resp.Request 为 nil 时 fail-closed 返回 false；marker 集补地区/多语言常见文案或改判据为「正文含片名关键节点」式正向证据。
- 置信度：中。

## PLATFORM-10 | P3 | TikTok 地区正则只认大写两字母，页面改用小写/带语言码即恒空（静默漏报）

- 位置：`check/platform/tiktok.go:50,52-57`
- 证据：`reTikTokRegion = "region"\s*:\s*"([A-Z]{2})"`。regression_test.go:434 已固化「小写不匹配」为预期行为，但真实 TikTok 页面的 region 字段历史上出现过小写与三字母形态；当前实现对任何非大写两字母一律返回空串 → check.go:1556-1558 不打标签，用户无从发现是页面改版还是地区不可用（无日志）。
- 可达性：低（取决于上游页面）。
- 触发条件：TikTok 改版 region 格式。
- 建议修法：正则放宽大小写并归一化大写；无法匹配时 Debug 一条结构变化日志（与 gemini.go:147-148 同口径）。
- 置信度：中低（「改版」为假设，当前大小写形态未实测）。

## PLATFORM-11 | P3 | Disney 三步状态码闸与 OpenAI 同形但 graphql 步骤 inSupportedLocation 缺失即 false，字段改名即全军覆没无日志

- 位置：`check/platform/disney.go:167-205`
- 证据：第三步 `inSupportedLocation` 缺失/非 bool 时 `_, _ := session[...].(bool)` 得 false 直接返回 (false,nil)（:203-205），与前两步畸形响应同出口，无结构变化日志。第一批修复已统一 429/5xx 哨兵（:20-28,56-61 等，核对属实），但「字段改名」这一类正文判据脆弱性未覆盖：上游改名即全体节点 Disney 恒 false 且不可观测。
- 可达性：低。
- 触发条件：Disney 改 GraphQL 字段名。
- 建议修法：缺失时 slog.Debug 记录 response 键集（脱敏后），便于区分「不支持」与「结构变化」。
- 置信度：中低。

## PLATFORM-12 | P3 | CheckGoogle 的 gstatic 成功后串行问 www.google.com，任一失败即整体 false，丢弃已确认证据

- 位置：`check/platform/google.go:11-16`
- 证据：`CheckGoogle` 先 gstatic 204 成功，再串行同一 httpClient 问 www.google.com/generate_204，后者失败即返回其 (false,err)。语义是「双端点都通才算通」，但函数名与注释（google.go:22-27 综合测活）暗示 OR 语义；且全仓无生产调用（grep 确认 CheckGoogle 零外部调用，仅 CheckGstatic 被 CheckAliveWithFallback 用）。属死代码口径陷阱：未来接线者会被名字误导。
- 可达性：当前不可达（零调用）。
- 触发条件：未来有人接线 CheckGoogle。
- 建议修法：删除 CheckGoogle 或改名为 RequireBothEndpoints 并注释 AND 语义。
- 置信度：高（调用图已核对）。

## PLATFORM-13 | P3 | 平台层两处旧式无 ctx 接口残留（GetCFTrace 的 cancel 参数、checkGoogleEndpoint 的 statusCode 未用参数）

- 位置：`check/platform/cloudflare.go:124,171-173`；`check/platform/google.go:69,86`
- 证据：① `FetchCFTraceFirstConcurrent(httpClient, ctx, cancel)` 的 `cancel` 参数在函数体内**从未被调用**（首胜防丢修复后 cancel 统一由 getCFTrace 的 defer 负责，cloudflare.go:165-173 注释自认），但签名保留该参数，regression_test.go:42-66 还专门断言它不被调用——死参数误导接线者以为竞速内部负责取消；② `checkGoogleEndpoint(..., statusCode int)` 参数被 `_ = statusCode` 丢弃（google.go:86），实际判据是硬编码 2xx（:87），调用方传 204 造成「严格 204」的错觉。
- 可达性：当前仅测试/内部调用。
- 触发条件：维护误读。
- 建议修法：删 cancel 参数与 statusCode 参数，ctx/timeout 语义单点表达。
- 置信度：高。

---

## 第 37 节 check-platform 已修复项核对（单列，不重复报）

以下 8 项经逐条读码核对，**确已落地**，本轮不再计为缺陷：

| # | 第37节结论 | 当前位置 | 核实结论 |
|---|---|---|---|
| 1 | cloudflare.go 并发首胜成功被 cancel 随机丢弃 | cloudflare.go:165-173,191-203 | 已修：once.Do 内不 cancel；ctx.Done 分支先 drain resultChan |
| 2 | CF trace 只探 1 端点（13 备选被砍） | cloudflare.go:31-35,137-141 | 已修：3 端点精选池（全 https CF 边缘），shuffle 后取前 3 并发 |
| 3 | openai.go CheckClient/CheckCookies 不看状态码 | openai.go:78-85,125-130 | 已修：2xx 外一律 fail-closed，429/5xx 回 ErrRetryableStatus |
| 4 | netflix.go 只按 200 判解锁 | netflix.go:47-58 | 已修：非 200 闸 + 落地 URL Path 判据 + 正文地区 marker |
| 5 | youtube.go 除 301/302 外不判状态码 | youtube.go:77-83 | 已修：>=400 闸，429/5xx 回哨兵（残留见 PLATFORM-4 的 3xx 口径） |
| 6 | speed.go 中途重置丢已下载字节 | speed.go:196-201 | 已修：copiedBytes>=128KiB 按已读计速，仅小量算失败（口径残留见 PLATFORM-7） |
| 7 | check.go x 分支赋可用值未真探测 | x.go 全文 + check.go:1429-1442 | 已修：真探测 guest_token（方法/凭据问题另见 PLATFORM-6） |
| 8 | YouTube 地区被另一服务覆盖 | check.go:1503-1508,2281-2287 | 已修：resolveYoutubeRegion 以 YouTube 为准，空/CN 不拿 GoogleCountry 兜底 |

另核对属实（第 37 节外、r8checkplat 系列）：Disney 三步 429/5xx 哨兵（disney.go:20-28）、Gemini 451 哨兵（gemini.go:124-136）、IPRisk 按字段名解析（iprisk.go:49-64）、CF trace 的 ctx 预算叠加（cloudflare.go:107-111）、204 预检只作提示（cloudflare.go:58-87）、OpenAI applyOpenAIResult 单侧 err 不整项丢弃（check.go:1415-1424，但 PLATFORM-2 指出重试覆盖残留）。

未发现第 37 节所列 8 项存在回退或虚报。

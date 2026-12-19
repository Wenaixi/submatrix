# R2 check/platform 对抗复核（只审不修）

- 对象：round1/check-platform.md PLATFORM-1 ~ PLATFORM-13
- 方法：证伪优先，逐条回源码原文；PLATFORM-1/2/3/6 额外对照上游真实响应形态（本机 curl 直连超时、127.0.0.1:10801 代理未监听，改用 WebFetch 只读抓取 + 公开实测交叉验证，抓取端点与键名见各条）。
- 裁定口径：confirmed = 缺陷与后果链成立；refuted = 不成立；downgrade = 成立但严重度/影响面被夸大；upgrade = 比原判更重。

## 汇总

| 编号 | 原级别 | 裁定 |
|---|---|---|
| PLATFORM-1 | P1 | confirmed（维持 P1） |
| PLATFORM-2 | P1 | confirmed（维持 P1，但触发面收窄，见正文） |
| PLATFORM-3 | P1 | downgrade（P1 → P2） |
| PLATFORM-4 | P2 | downgrade（P2 → P3） |
| PLATFORM-5 | P2 | confirmed（维持 P2） |
| PLATFORM-6 | P2 | upgrade（P2 → P1） |
| PLATFORM-7 | P2 | downgrade（P2 → P3），且“双计”表述证伪 |
| PLATFORM-8 | P2 | downgrade（P2 → P3） |
| PLATFORM-9 | P3 | confirmed（维持 P3，后半段表述收窄） |
| PLATFORM-10 | P3 | confirmed（维持 P3，属假设性） |
| PLATFORM-11 | P3 | confirmed（维持 P3） |
| PLATFORM-12 | P3 | confirmed（维持 P3） |
| PLATFORM-13 | P3 | confirmed（维持 P3） |

统计：confirmed 8（P1×2：PLATFORM-1/2，P2×1：PLATFORM-5，P3×5：PLATFORM-9/10/11/12/13），downgrade 4（PLATFORM-3/4/7/8），upgrade 1（PLATFORM-6），refuted 0。
即：13 条无一条全盘证伪，但 5 条严重度需修正（4 降 1 升）。

---

## PLATFORM-1 | P1 | OpenAI 判定与真实端点脱节 | verdict=confirmed（维持 P1）

亲测证据（WebFetch 只读抓取，2026-12-16）：

- `GET https://api.openai.com/compliance/cookie_requirements` → HTTP 200，正文 `{"cookie_consent_required": false}`。无 `unsupported_countries` / `unsupported_country` 两键。
- `GET https://ios.chat.openai.com/`（代码实际请求的根路径，openai.go:26,100）→ HTTP 403，正文 `{"cf_details":"Request is not allowed. Please try again later.", "type":"dc"}`。
- 注释里的真路径 `GET https://ios.chat.openai.com/public-api/mobile/server_status/v1` → HTTP 200，正文 `{"status":"normal","message":null,"button_url":null,"button_title":null}`。键 `status` 的真实值是 `normal`，代码只认 `ok/available/success`。

与代码判据逐键对照：

- cookiesOK：`cookieRequirementsSupported` 在两键都缺失时 fail-closed 返回 false（check/platform/openai.go:203-209）→ 对真实端点恒 false。属实。
- clientOK：根路径 403 经状态码闸 return false（check/platform/openai.go:125-130）；即便改走真路径，`clientServerStatusSupported` 要求 `status ∈ {ok,available,success}` 或 `supported/available=true`（check/platform/openai.go:168-186），真实值 `normal` 不在白名单 → 仍 false。属实，且比 R1 描述更深一层：即使修掉 URL，判据仍错。
- 消费侧要求 `clientOK && cookiesOK`（check/check.go:1419-1423，原文核对无误）→ GPT⁺ 恒不可达，GPT 单项亦不可达。属实。

补充：R1 称“实测（WebFetch）”与本次独立复抓一致，非虚报。回归测试固化的是虚构响应形态（check/platform/regression_test.go:213 `{"unsupported_countries":{}}`、:215 缺键判 false），与真实端点无关，假绿成立。

维持 P1。修法建议（URL 改真路径 + `status=normal` 纳入正向证据 + cookies 改判 `cookie_consent_required` 键存在性）方向正确。

## PLATFORM-2 | P1 | withRetry 覆盖上一轮正向证据 | verdict=confirmed（维持 P1，触发面收窄）

代码路径属实：

- `withRetry` 每次重试以新返回值覆盖闭包变量（check/check.go:2384-2403，`err = fn()` 后循环重跑）；openai 闭包 `cookiesOK, clientOK, e = platform.CheckOpenAI(...)`（check/check.go:1450）整组覆盖，无单调合并。
- `applyOpenAIResult` 的“单侧 err 不丢弃”只读最后一轮变量（check/check.go:1415-1424）。属实。
- copilot：CheckCopilot 主页 200 后 API 429 返回 `(true,false,err)`（check/platform/copilot.go:72-73）；消费侧 err 非 nil 直接 break、不写 Copilot 字段（check/check.go:1466-1469）。属实。
- x 同形（check/check.go:1439-1442）。属实。

收窄点（不影响 confirmed）：OpenAI 子检测是串行两步（check/platform/openai.go:44-52）。第 1 轮 cookies=true、client=429 时 `CheckOpenAI` 返回 `(true,false,cookiesErr?)`——实际优先返回 cookiesErr（:48-49），cookies 成功则返回 clientErr，`cookiesOK=true` 确实进闭包变量。第 2 轮 cookies 侧瞬时 502 返回 `(false, clientOK, err)` 覆盖 true，机制成立。但注意：若最后一轮是确定性 `(false,nil)`，withRetry 立即返回 err=nil，`applyOpenAIResult` 照写 false/false 不写标签——这是“最新一轮为确定性结论”，不算证据丢失；真正的丢失只发生在“末轮仍是可重试 err 且布尔已退化”时。martin 面比 R1 写的略窄，但 429/5xx 常态下可达，维持 P1。

## PLATFORM-3 | P1 | platformReqTimeout(30s) 被 mediaClient.Timeout(10s) 短路 | verdict=downgrade（P1 → P2）

机制属实：

- `platformReqTimeout=30s`，`newPlatformRequest` 在父 ctx 上再叠 30s（check/platform/request_ctx.go:14,25）属实。
- `mediaClient.Timeout=time.Duration(mediaTimeout)*time.Second`（check/check.go:1367-1370），而 `http.Client.Timeout` 是整请求硬上限、互不感知 ctx，先到期者生效。默认 10s 时 30s 兜底确实不可达。属实。

降级理由（影响面被夸大）：

1. 30s 并非“设计承诺被打破”，代码注释自认两者“同量级但更宽容”、“30s 只是防挂死，不替代调用方语义”（request_ctx.go:12-13）。没有谁承诺过平台探测能拿到 30s，这更像双层超时的冗余死代码，而非用户面错误。
2. 10s 触发 `Client.Timeout exceeded`（url.Error 包裹）后经 `isRetryable` 判超时可重试（check/check.go:2348-2351，errors.Is DeadlineExceeded 或 netErr.Timeout()），最多 3 轮。R1 说的“每轮同一天花板、无放宽”属实，但结果是延迟与误判，不是假解锁标签；且 10s 本身是 group_timeout_test 固化的默认值（config/group.go:149），现网节点首包慢到 >10s 的占比无数据支撑。
3. R1 称“mediaTimeout≤0 时强制 10 与显式 0 ‘不限’意愿冲突”——此点证伪：config 层三态已明写“未配置、填 0 或填负数都回落默认（显式 0 不是有效语义）”(config/group.go:471-481)，check.go:1363-1365 的 ≤0→10 与之同口径，用户填 0 本就拿不到“不限”。这是已成文的设计，不是静默改写。

保留 P2：两层超时取同一口径（`mediaClient.Timeout ≥ 30s` 或平台请求清零 Client.Timeout）仍值得做，属可达的一致性缺陷。原 P1 定级与 PLATFORM-1 的“标签恒空”不可同量。

## PLATFORM-4 | P2 | YouTube 3xx 未被状态码闸拦截 | verdict=downgrade（P2 → P3）

闸口径属实：301/302 只保留 CN Location 快路径（check/platform/youtube.go:63-68），状态闸是 `StatusCode >= 400`（youtube.go:77-83），307/308 等 3xx 落入正文解析，`www.google.cn` 信号可命中假 CN（youtube.go:95-99），经 `resolveYoutubeRegion`（check/check.go:2281-2287）CN 转空、不打标签。

降级理由：Go http.Client 默认跟随重定向至多 10 次，常规 301/302/307/308 在 client 层已消化，resp 上见到的 3xx 只剩“跟随失败/超限/ErrUseLastResponse”形态，而 CheckYoutube 未设自定义 CheckRedirect（youtube.go 全文核对无此设置），唯一来源是重定向到非 http(s) 协议或 10-hop 超限——两个都意味着上游在正常态之外。R1 自己也写“可达性：中（需重定向链异常或 consent 页 200）”、“置信度中高（闸口径不一致是事实；实际触发率取决于 Google 跳转形态）”。口径不一致（与 openai.go:78,125 的 `<200 || >=300` 不同）是事实，但后果只是静默漏报一个地区标签、且触发条件苛刻，定 P3。

## PLATFORM-5 | P2 | Gemini 降级对未知码返回 Normal | verdict=confirmed（维持 P2）

- `CheckGeminiByCountry`：alpha2 空返回空状态（check/platform/gemini.go:174-176）；无法识别时 `countries.ByName(alpha2)` 返回 Unknown，其 `Alpha3()` 为空串，`blockedRegions[""]` 不在名单 → 返回 `AccessNormal`（gemini.go:179-184）。属实。
- 主路径 `toAlpha2` 对 Unknown 原样返回 a3（gemini.go:187-193），Unknown 归一化不一致。属实。
- 库语义亲验：biter777/countries v1.7.5（go.mod:9）`ByName` 注释为“returns countries.Unknown, if country name not found or not valid”（countries.go:5477-5480），且 `isValid` 即 `Alpha2() != UnknownMsg`（countries.go:6031）。属实。
- 配合 check.go:1531-1541：bot/451 时只要 GoogleCountry 非空就落降级结论。属实（check/check.go:1528-1541）。

可达性补充（反而比 R1 更具体）：GoogleCountry 来源 `GetGoogleCountry` 对 Unknown 的处理是“原样返回 a3”（check/platform/google_loc.go:51-55），即 policies 页返回一个库未收录的三字母码时，GoogleCountry 就是该三字母原串、且非空，直接满足 check.go:1531 的降级门槛 → `CheckGeminiByCountry(未收录三字母)` 查不到 → Normal(GM) 假解锁。触发链完整闭合，维持 P2。

## PLATFORM-6 | P2 | X 探测 GET 无 Bearer 调 guest/activate.json | verdict=upgrade（P2 → P1）

- 代码事实属实：`CheckX` 用 GET 请求 `https://api.x.com/1.1/guest/activate.json`，仅带 UA/Accept，无 Authorization（check/platform/x.go:16,25,30-31）；403 判 `(false,nil)` 确定性结论（x.go:53-57）。
- 真实契约亲核：该接口要求 POST + `Authorization: Bearer <web bearer>`。多源一致（react-tweet issue #76 给出完整 curl 示例；twitterscraperapi 2026-06 实测 POST 无 bearer → 403 `{"code":200,"message":"Forbidden."}`、带 bearer → 200 guest_token）。本机 curl 因无代理/直连超时无法复现，但公开实测与官方客户端行为一致，置信度高。
- 关键点：GET 无 bearer 与 POST 无 bearer 同样被拒，即无论上游是否放行 GET，该探测的成功条件（读到非空 guest_token，x.go:48-51）在真实端点永不成立 → X 标签恒空。后果与 PLATFORM-1 同级（平台整体恒假），R1 定 P2 偏轻，升 P1。

## PLATFORM-7 | P2 | 测速字节计数双源不一致/双计 | verdict=downgrade（P2 → P3），“双计”表述证伪

逐行核对 speed.go：

- `totalBytes` 优先取网络层增量 `curr-startNetBytes`，兜底条件 `!useNetBytes || totalBytes <= 0` 时改用 `copiedBytes`（check/platform/speed.go:214-225）。两源是二选一赋值，不相加——**不存在“重复计量同一数据”的双计**。R1 正文自己也承认“此支无重复”，标题的“双计”名不副实。
- 限速路径：`networkLimitedReader` 按网络层字节触限返回 EOF（speed.go:56-58），`io.Copy` 统计应用层 `copiedBytes`（speed.go:188）；触限时 err==EOF 被当正常结束（speed.go:196）。速度分子用 `totalBytes`（netBytes 优先）。R1 说“同一批字节被限流器与速度计算双重当作流量证据，慢节点因限流触限被提前截断反而显高速”——机理夸大：限流器的作用是截断读取以省流量，其读到的字节确实是真实下载量，以它计时算速是自洽的，并非双重计量。
- 真实残留（成立但轻）：`minPartialSpeedBytes` 闸用应用层 copiedBytes（speed.go:23,197），与最终速度分子（可能网络层）不是同一口径；增量为 0 时回退 copiedBytes 的两源切换仅 Debug 日志（speed.go:239）。属口径瑕疵，影响的是个别慢/复用连接的测速精度，定 P3。原 P2 的“系统性高估”无证据支撑（netBytes 含 TLS/TCP 头只是几个百分点量级）。

## PLATFORM-8 | P2 | CheckSpeed 超时双层叠加、显式 0 被压 30s | verdict=downgrade（P2 → P3）

代码属实：downloadTimeoutSec ≤0 时 client.Timeout=30s 且 ctxTimeout=30s（check/platform/speed.go:114-138）。但 R1 的“显式 0 期望不限”前提已被 config 层证伪（见 PLATFORM-3 第 3 点：config/group.go:471-481 明写显式 0 不是有效语义、回落默认 10s）。走正常 ResolveGroup 路径时，CheckSpeed 拿到的 downloadTimeoutSec 是解析后正值（默认 10 或用户正值），30s 兜底只有在直接裸调 CheckSpeed 传 0 时才触发（测试路径），生产不可达。且 client.Timeout 与 ctx 同值先到期哪个取决于实现，err 分类（DeadlineExceeded vs Client.Timeout）不稳的说法成立，但后果仅为上层日志/重试分类抖动。定 P3。

## PLATFORM-9 | P3 | Netflix 落地 URL Path 子串匹配；resp.Request 为 nil 放行 | verdict=confirmed（维持 P3，前半表述收窄）

- `resp.Request != nil && resp.Request.URL != nil && !strings.Contains(Path, "/title/81280792")` 才判 false（check/platform/netflix.go:55-58），Request 为 nil 时整 if 跳过、直接判地区解锁。属实，fail-open 成立。
- 但 R1 标题“query/fragment 伪造可绕过”是误报自己随后的分析：判据读的是 `URL.Path` 不是原始 URL 字符串，query 中的 `/title/81280792` 不进 Path，绕不过去；R1 正文第二句已自认“落在 Path 概率低…判据仍正确”。真正残留是 ① Request==nil（自定义 Transport/替身才可达，生产 http.Client 恒非 nil）与 ② 英文提示 marker（netflix.go:23-26）对非英文提示页漏检。维持 P3，标题表述应改。

## PLATFORM-10 | P3 | TikTok 地区正则只认大写两字母 | verdict=confirmed（维持 P3，假设性）

- `reTikTokRegion = "region"\s*:\s*"([A-Z]{2})"`（check/platform/tiktok.go:50），小写/三字母返回空串经 check.go 不打标签。属实。
- 回归测试固化该行为为预期（check/platform/regression_test.go:434 `{"小写不匹配", `"region":"jp"`, ""}`）。属实。
- 但 R1 自己标注“‘改版’为假设，当前大小写形态未实测”、置信度中低。本轮亦未拿到 TikTok 页面样本可证当前 region 已为小写，故这条是“脆弱性假设”而非已坐实缺陷。维持 P3（条目成立、等级本就最低），修法（放宽大小写 + Debug 结构变化日志）合理。

## PLATFORM-11 | P3 | Disney graphql 字段缺失即 false 无日志 | verdict=confirmed（维持 P3）

- 第三步 `inSupportedLocation` 缺失/非 bool 时 `_, _ := session[...].(bool)` 得 false 直接返回 `(false,nil)`（check/platform/disney.go:203-205），与前两步畸形响应同出口、无结构变化日志。属实。
- 前两步同类（assertion :79-82、refresh_token :126-129）亦无日志，R1 未点出但同理。
- 429/5xx 哨兵口径已核属实（disney.go:20-28,56-61,102-107,167-172）。维持 P3。

## PLATFORM-12 | P3 | CheckGoogle AND 语义与命名暗示不符、零调用死代码 | verdict=confirmed（维持 P3）

- `CheckGoogle` 先在 gstatic 204 成功后串行问 www.google.com，后者失败即整体 false（check/platform/google.go:11-16）；函数无注释、名字像常规可用性检查。属实。
- 全仓 grep 确认 `CheckGoogle(` 在生产代码零外部调用（仅定义行 google.go:11），`CheckGstatic` 被 `CheckAliveWithFallback` 使用（google.go:29）。属实，死代码口径陷阱成立。维持 P3。

## PLATFORM-13 | P3 | 两处旧式无 ctx 接口残留（cancel 参数、statusCode 参数） | verdict=confirmed（维持 P3）

- ① `FetchCFTraceFirstConcurrent(httpClient, ctx, cancel)` 的 `cancel` 函数体内从未调用（check/platform/cloudflare.go:124 签名；正文 :165-173 的 once.Do 只发送、:191-203 select 取结果/ drain，均不调 cancel；cancel 统一由 `getCFTrace` 的 defer 负责，:107-110）。regression_test.go:42-66 专测“胜出路径不调 cancel”，签名保留死参数属实。
- ② `checkGoogleEndpoint(..., statusCode int)` 参数被 `_ = statusCode` 丢弃（check/platform/google.go:69,86），判据硬编码 2xx（:87），调用方传 204（:12,19）造成“严格 204”错觉。属实，文件注释 :54-68 还专门解释为什么不用严格 204，参数确属残留。
维持 P3。

---

## 再核：第 37 节 8 项与 r8checkplat 系列（R1 文末单列）

逐条回码确认均已落地、无回退，与 R1 表格一致：

1. cloudflare 并发首胜不 cancel（cloudflare.go:165-173,191-203）✔
2. CF trace 3 端点精选池（cloudflare.go:31-35,137-141）✔
3. openai 状态码闸（openai.go:78-85,125-130）✔（但判据形态错，见 PLATFORM-1）
4. netflix 非 200 闸+落地 URL+正文 marker（netflix.go:47-58）✔（残留见 PLATFORM-9）
5. youtube >=400 闸（youtube.go:77-83）✔（残留见 PLATFORM-4）
6. speed 中途重置按已读计速（speed.go:196-201）✔（残留见 PLATFORM-7）
7. x 真探测（x.go 全文）✔（方法/凭据错，见 PLATFORM-6）
8. resolveYoutubeRegion 以 YouTube 为准（check/check.go:2279-2287）✔

另：Disney 三步哨兵、Gemini 451 哨兵、CF trace ctx 预算（cloudflare.go:107-111）、204 预检只作提示（cloudflare.go:58-87）、applyOpenAIResult 单侧 err 不丢弃（check.go:1415-1424）均核对属实。R1 “未发现回退或虚报”结论成立。

## 复核端点核对方法（供后续复测）

- cookies：`WebFetch GET https://api.openai.com/compliance/cookie_requirements` → 看顶层键集合；现网为 `cookie_consent_required`。
- client：代码实际请求 `GET https://ios.chat.openai.com/`（openai.go:26）vs 注释路径 `/public-api/mobile/server_status/v1`（openai.go:99）各抓一次，比对状态码与 `status` 字段值。
- x：对照公开实测（POST+`Authorization: Bearer` → 200 `guest_token`；无 bearer → 403 `{"code":200,"message":"Forbidden."}`），再比对 x.go:25,30-31 的方法与头。本机 curl 直连该域超时且本地代理 127.0.0.1:10801 未运行，未能复现原始请求，需在可达网络下复测 GET 形态。

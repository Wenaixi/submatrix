# R2 对抗复核：proxy/** 与 config/**（13 条，只审不修）

复核基线：逐条回原文核 file:line、调用链与可达性；证伪优先。
统计：confirmed 9 / downgrade 1 / refuted 3 / upgrade 0。复核后 P2×2、P3×8，无 P0/P1。

## PROXY-1 [P2] 跨主机重定向 Referer 带出完整前一 URL（含 ?token=）—— confirmed

- 标准库行为属实：go1.26.5 `src/net/http/client.go:147-171` `refererForURL` 返回 `lastReq.String()` 全文（含查询串），仅剥 userinfo（159-170 行 auth 替换），仅 https→http 时 suppress（152 行）。赋值点在 `copyHeaders` 之后、`checkRedirect` 之前（client.go:688-713），即回调拿到请求时 Referer 已写入，回调删之可挡、不删即发。
- 本仓回调不删 Referer：`proxy/fetch.go:901-916` 跨主机只删 `X-API-Key`、`X-From-Subs-Check-pro` 并剥 `from_subs_check` 查询参，`Referer`、`Authorization` 均未处理（Authorization 靠标准库 sensitive 头在非子域剥除，GitHub token 注入在 `proxy/fetch.go:993-1001`）。
- 构造链成立：相对引用经 `appendSubscriptionToken`（`proxy/group_fetch.go:450,550-563`）把 `?token=` 拼进 `RawQuery`，绝对同源产物同样（`group_fetch.go:462-475,505-528`）；该 URL 原样进 `fetchOnce`（`proxy/fetch.go:965`）发首请求。第三方绝对 URL 由 `group_fetch.go:464` 原样返回，自带 `?token=` 时同样可达。任一上游跨主机 302（同 scheme 或 http→https），Referer 即为含 token 的全文，前一跳服务器/目标服务器访问日志均可见。
- 定级维持 P2：泄漏的是订阅凭据（`config.SubscriptionToken()`，#38 后永不回退 api-key），只能拉订阅、不能调 /api 管理面，不构成 P1；但令牌进第三方日志可被任意订阅链接持有者复用，P2 恰当。

## PROXY-2 [P3] EnsureScheme/WarpURL 仍用 IsLocalURL（DNS 且失败即判本机）—— confirmed

- `proxy/parse/url_utils.go:26` 对主机段调 `utils.IsLocalURL`；`utils/utils.go:41` `WarpURL` 对整串调。`utils/proxy.go:75-124`：域名走 `LookupIPAddr`（108-110 行，5s 超时），失败 `return true`（111-114 行）。
- 可达：`proxy/fetch.go:397` 每候选 URL 先经 EnsureScheme，`fetch.go:427` warp 策略经 WarpURL。EnsureScheme 两分支同为 http（26-30 行），该 DNS 纯浪费且最长拖 5s；WarpURL 误判本机则跳过 ghproxy 前缀（`utils/utils.go:41-43`）。不涉凭据注入（注入走 `isLocalRequest` 纯文本），P3 维持。

## PROXY-3 [P3] EnsureScheme 对无 scheme 公网主机补明文 http:// —— refuted（生产不可达）

- 函数事实成立：`proxy/parse/url_utils.go:26-30` 非 GitHub 非字面本机分支无条件 `http://`。
- 但声称的生产路径不通：组拉取先经 `expandGroupRelativeURL`（`proxy/fetch.go:397` 的 EnsureScheme 在其下游），无 scheme 且非 `/` 开头在 `proxy/group_fetch.go:426-428` 直接报错「既不是绝对地址也不是相对路径」，永不进 fetch。预检 `ProbeGroupSources` 同走展开（`group_fetch.go:63`）。`FetchSubsDataWithProxy` 生产调用方仅 `group_fetch.go:68,225` 两处且均传展开后 URL。无 scheme 公网地址真正落地点只有该函数自身，当前无生产消费方触达。函数缺陷属潜伏，R1 可达性叙述与代码不符，判 refuted；若接线直传原始串再按 P3 处理。

## PROXY-4 [P2] ValidateSubURL 与运行时展开三处口径不一致 —— confirmed

1. 绝对回环：`config/group.go:610-612` 任意 http/https 放行（含 `http://127.0.0.1:8199/group/x/all.yaml`），运行时 `proxy/group_fetch.go:418-421` `isLoopbackLiteral` 拒绝。保存过、执行败，成立。
2. 相对带 #fragment/?query：`config/group.go:580` 正则 `$` 锚定行尾拒绝；运行时相对分支亦调 `ValidateSubURL`（`group_fetch.go:433-435`）同拒。`appendSubscriptionToken`（`group_fetch.go:548-562`）保留 fragment 的能力只在绝对同源形态生效，相对形态 #tag 用法双关皆拒，成立。
3. history：运行时 `groupArtifactPath`（`group_fetch.go:478`）含 history，config 正则（`group.go:580`）不含；外站绝对 `https://mirror/group/x/history.yaml` 保存放行、运行时按本程序产物形态走同源判定（`group_fetch.go:466-475`）报错。口径相反成立（注：相对形态 history.yaml 两边一致拒绝，不一致只在绝对外站形态）。
- P2 维持：用户以保存结果判定可用、实际每轮失败且报错指向别处。

## PROXY-5 [P3] info.go 四处无界 ReadAll 且不用 ctx —— refuted（生产零调用）

- 代码事实成立：`proxy/info.go:207,286,327` 及 GetCFProxy 段 `io.ReadAll(resp.Body)` 无上限；`info.go:189,225,268,310` 用 `http.NewRequest` 无 ctx。
- 可达性证伪：全仓 grep 四函数（GetEdgeOneProxy/GetCFProxy/GetIPLark/GetMe）仅定义于 `info.go:178,223,261,302` 与一处测试引用（`check/platform/cloudflare_test.go`），生产调用方为 0。R1 所指 `check/check.go:1563,1851,2423` 调的是 `GetProxyCountry`，其实现（`info.go:94-176`）走 ipinfo 客户端 `GetAnalyzed`（133、156 行），不经这四个函数。所谓「经 check 位置/媒体阶段、端点被攻陷撑内存」的链条不存在。判 refuted；该四函数为死代码，接线前应先删或先修。

## PROXY-6 [P3] UA 写在被丢弃 req 上 —— refuted（同 PROXY-5，死代码）

- 代码事实成立：`proxy/info.go:189-195`、`225-231` 先 `req.Header.Set("User-Agent", …)`，随即 `httpClient.Get(url)` 新建请求，req 未用；同文件 `GetIPLark/GetMe` 用 `Do(req)`（274、315 行）反证。
- 与 PROXY-5 同根：两函数生产零调用，R1「位置探测链兜底」可达性叙述不成立。判 refuted（潜伏写法缺陷，随四函数一并处置）。

## PROXY-7 [P3] 预检节点计数未归一化 —— confirmed

- 预检：`proxy/group_fetch.go:73-78` 对 `fetchGroupSubscriptionWithFail`（163-184 行，流式回调无过滤全量 append）原始结果直接 `len(nodes)`。
- 正式：`group_fetch.go:261-287` 逐个过 nil、`typ` 空/invalid（266-269 行）与 `parse.NormalizeNode`（279-281 行）才计数。本地一路同口径（334-355 行）。畸形节点源预检报 OK、正式 0 节点，成立，P3 维持。

## PROXY-8 [P3] stripQuery 解析失败原样返回，userinfo 凭据可漏 —— confirmed

- `proxy/group_fetch.go:585-592`：`url.Parse` 失败仅按首个 `?` 截断，无 `?` 时原样返回全文；成功路径显式 `u.User = nil`（597 行），失败路径是唯一缺口，与成功口径不对称。
- 可达面：展开失败分支对用户原始串调 `stripQuery(u)`（`group_fetch.go:213,216`）后进日志/SubStats。需「userinfo 凭据 + 整体不可解析 + 无查询串」三条件同满，窗口窄但真实存在。P3 维持。

## PROXY-9 [P2] hasYamlAlias 漏检复杂键别名（`? *a`）—— downgrade → P3

- 机理成立：`proxy/parse/yamlchunk.go:101-124` 节点起始前驱集（109-112 行）为 `\n \r : - [ { ,`，无 `?`；词元回溯（114-122 行）分隔符同样无 `?` 且只认 `&`/`!` 起头。`? *a` 中回溯得 `?`（或含前文的词元首字非 `&!`），返回 false，放行整体解析，与 R1 推演一致。
- 降级理由：整个炸弹链未经实测——goccy 对复杂键位置别名的展开倍率、以及该形态文档经流式/分块入口后在落盘 Marshal 侧的实际放大均无证据；构造须以锚点膨胀链承载于订阅形态中本就罕见的复杂键节点。启发式漏检为真，但「漏检→全线放大」中间两环是推测而非观测。降 P3，修法不变：前驱集补 `?` 并补反例测试，实测放大后再议升格。

## PROXY-10 [P3] 去重指纹漏 h2-opts.path 与 xhttp-opts Host —— confirmed

- Host：`utils/dedup.go:39-54` 只取 ws-opts.headers.Host、顶层 host、obfs-opts.host，无 xhttp-opts.headers。
- Path：`utils/dedup.go:119-143` 取 ws/http/grpc/xhttp（path+mode），无 h2-opts。h2-opts 在生态中真实存在（`converter/parser/uri.go:311,547` 产出，`converter/producer/uri.go:260-286` hostOf/pathOf 均含 h2-opts）。
- cleanDomain：`utils/dedup.go:15` 正则无下划线、`231-234` >128 字符归空，两者把 Host/SNI 差异抹平，与 R1 一致。同 server/凭据、异 h2 path 或异 xhttp Host 的节点被 `DeduplicateNodes`（`group_fetch.go:385`）合并丢弃。P3 维持。

## PROXY-11 [P3] 重定向超 3 次后 3xx 正文被当订阅解析 —— confirmed

- `proxy/fetch.go:901-904` `len(via) >= 3` 返回 `http.ErrUseLastResponse`，标准库原样返回该 3xx 响应；`fetch.go:1036` 仅 `>=400` 判失败，其后（1045 行）`readSubscriptionBody` 读其正文进解析器。3 跳以上合法 CDN 链被误判「未知格式」且 ErrMsg 错指解析。与 R1 一致，P3 维持。

## PROXY-12 [P3] dialGuardAllowlist 对无 scheme fetch-proxy 登记不到端点 —— confirmed（机理细节更正）

- `proxy/fetch.go:734-750`：`url.Parse(裸 host:port)` 得不到可用 Hostname，`add` 空跳过，白名单缺端点，成立。
- 更正 R1 后半链：实际更早拦截——`fetchOnce` 在请求前校验代理串（`proxy/fetch.go:943-952` scheme/Host 缺一即 `failPermanent`），裸 `host:port` 在此即整组判死，错误文案为「系统代理地址无效：代理 URL 缺少协议或主机名」，并非 R1 所述 dialGuard 拦截或静默直连。`getClient` 的 Proxy 设置（881-887 行）同形态亦不生效。结果同为全组拉取失败，P3 维持，修法不变（解析前补 scheme 或 SplitHostPort 兜底）。

## PROXY-13 [P3] ghproxy 策略把 GitHub URL 全量交给第三方镜像 —— confirmed（R1 低估默认可达性）

- 事实成立：`proxy/fetch.go:451-453` warp 策略在 `IsGhProxyAvailable` 时启用，`utils/utils.go:51-57` 前缀拼接镜像，镜像可替换响应体。
- 更正：R1 称「用户须显式配置、示例默认留空（opt-in）」不准确——`config/config.yaml.example:500-505` 的 `ghproxy-group` 本身带 5 条公网镜像且默认启用，`proxy/init.go:34` 与 `utils/proxy.go:366-467` 启动即探测并自动置位，部署者复制示例后无需逐项选择即进入第三方信任。严重度仍按既定功能设计定 P3（拨号 guardDialer 兜内网、节点内容属设计内信任转移），但可达性应上修记录：默认示例配置即触发。

## 汇总

| 项 | 原判 | 复核 verdict | 复核定级 |
|---|---|---|---|
| PROXY-1 | P2 | confirmed | P2 |
| PROXY-2 | P3 | confirmed | P3 |
| PROXY-3 | P3 | refuted | — |
| PROXY-4 | P2 | confirmed | P2 |
| PROXY-5 | P3 | refuted | — |
| PROXY-6 | P3 | refuted | — |
| PROXY-7 | P3 | confirmed | P3 |
| PROXY-8 | P3 | confirmed | P3 |
| PROXY-9 | P2 | downgrade | P3 |
| PROXY-10 | P3 | confirmed | P3 |
| PROXY-11 | P3 | confirmed | P3 |
| PROXY-12 | P3 | confirmed | P3 |
| PROXY-13 | P3 | confirmed | P3 |

统计：confirmed 9 / downgrade 1 / refuted 3 / upgrade 0；复核后 P1 清单为空，P2 为 PROXY-1、PROXY-4。

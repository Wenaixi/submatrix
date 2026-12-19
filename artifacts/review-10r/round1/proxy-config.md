# R1 并行审查：proxy/** 与 config/**（只审不修）

范围：`proxy/**`、`config/**`，指纹去重经 `utils/dedup.go`（proxy 消费方）。
基线：CLAUDE.md 第 30/31/37/41 节结论已逐条复核，下列均为其之后仍成立或未覆盖的项。

## PROXY-1 [P2] 跨主机重定向时 Referer 带出完整前一 URL（含 ?token=），CheckRedirect 未剥除

- file:line：`proxy/fetch.go:901-916`（CheckRedirect 只删 `X-API-Key`、`X-From-Subs-Check-pro`、`from_subs_check` 查询参）
- 证据：Go 标准库 `net/http/client.go` 的 `refererForURL`（147-171 行）把前一请求 URL **全文**（含查询串，仅剥 userinfo）写入 `Referer`，且该赋值发生在 `copyHeaders` 之后、`checkRedirect` 之前（client.go:688-713）。本仓 CheckRedirect 回调在之后执行却不删 `Referer`。`Authorization`（GitHub token，`proxy/fetch.go:1000`→`utils/proxy.go:211`）靠标准库 sensitive 头规则在非子域时剥除，`X-API-Key` 有显式删除，唯独 Referer 无人管。
- 可达性与消费方：`FetchGroupProxies`（`check/check.go:364` 调用）→ 相对/同源绝对自引用经 `appendSubscriptionToken` 把订阅 token 拼进查询串（`proxy/group_fetch.go:450,474,550-562`）；第三方订阅 URL 本身也常带 `?token=`。任一上游返回跨主机 302，Referer 即把该 URL（含 token）送到跳转目标服务器的访问日志。
- 触发条件：订阅源（或自引用入口）对该 URL 返回跨主机 302；`token` 位于查询串（自引用场景必然如此）。
- 建议修法：CheckRedirect 中跨主机（`req.URL.Host != via[0].URL.Host`）时同时 `req.Header.Del("Referer")`，并显式 `Del("Authorization")` 不要只依赖标准库子域规则；另可拒绝 https→http 降级跳转。
- 置信度：高（标准库源码已核：`refererForURL` 在 go1.26.5 `client.go:159-170` 返回 `lastReq.String()` 全文）。

## PROXY-2 [P3] EnsureScheme/WarpURL 仍用保守语义的 utils.IsLocalURL：DNS 解析且失败即判本机

- file:line：`proxy/parse/url_utils.go:26`、`utils/utils.go:41`；`utils/proxy.go:75-124`（111-114 行 DNS 失败 `return true`，最长 5s）
- 证据：CLAUDE 第 36 节已把 fetch 主路径（`isLocalRequest`/`isLoopbackLiteral`）改纯文本，但这两处残留：无 scheme URL 走 `IsLocalURL(split(":")[0])`，GitHub 策略走 `WarpURL` 时对整串 URL 调 `IsLocalURL`（含一次真实 DNS）。
- 可达性与消费方：`fetchSubsDataWithProxy` 每条候选 URL 先经 `EnsureScheme`（`proxy/fetch.go:397`）；GitHub warp 策略经 `warpFunc`（`proxy/fetch.go:427`）。DNS 抖动时：判「本机」→ ghproxy 前缀被跳过（`utils.go:41-43` 直接返回原样），且每次多等最长 5s DNS 超时。不是凭据注入路径（注入走 `isLocalRequest`），故不升级。
- 触发条件：手写无 scheme 的订阅 URL，或 GitHub URL 在 DNS 故障期间拉取。
- 建议修法：两处换纯文本判定（localhost/回环字面量集合），与 `isLoopbackLiteral` 同口径；删除该次 DNS 只为「省 ghproxy」的无谓解析。
- 置信度：高。

## PROXY-3 [P3] EnsureScheme 对无 scheme 公网主机静默降级为明文 http://

- file:line：`proxy/parse/url_utils.go:10-31`（非 GitHub、非本机分支 26-30 行无条件 `http://`；26-28 与 30 两分支实际同为 http，无区别）
- 证据：`sub.example.com/<token>` 这类无 scheme 地址一律补 `http://`，token 查询串明文发出；仅 `raw.githubusercontent.com`/`github.com` 前缀走 https（21-23 行）。
- 可达性与消费方：保存层 `ValidateSubURL` 要求 http/https 前缀（`config/group.go:609-613`），但第 41.1 节已确认保存口径宽、且手改 `config.yaml` 是常态路径；`FetchGroupProxies` 拉取时经 `fetchSubsDataWithProxy:397` 的 `EnsureScheme` 落地。
- 触发条件：config.yaml 手写不带 scheme 的公网订阅地址。
- 建议修法：公网主机默认补 `https://`，仅回环/本机字面量补 http；或明确拒绝无 scheme 地址并在统计中留痕。
- 置信度：高。

## PROXY-4 [P2] ValidateSubURL 与运行时展开口径三处不一致（保存能过、执行必败，或相反）

- file:line：`config/group.go:580,596-614` vs `proxy/group_fetch.go:418-435,478,550-562`
- 证据：
  1. 绝对回环地址 `http://127.0.0.1:8199/group/<组>/all.yaml`：`ValidateSubURL` 的 http/https 前缀检查放行，但运行时 `expandGroupRelativeURL` 用 `isLoopbackLiteral` 拒绝（group_fetch.go:418-421）——保存成功、每轮检测失败（仅 Warn/留痕）。
  2. 相对引用带 `#fragment` 或 `?query`：正则 `^/group/<组>/(all|all-raw|mihomo)\.yaml$` 锚定行尾直接拒绝，而 `appendSubscriptionToken` 本身正确保留 fragment（group_fetch.go:548-562），第 15 节记载的 `/group/x/all.yaml#tag` 用法在相对形态下被拒。
  3. 运行时 `groupArtifactPath`（group_fetch.go:478）含 `history`，config 侧正则（580）不含：外国绝对地址 `https://mirror/group/x/history.yaml` 在运行时按「本程序产物」判异源并报错，与保存口径相反。
- 可达性与消费方：保存校验（config.ValidateSubURL）与每轮检测展开（FetchGroupProxies→expandGroupRelativeURL）是两道关，用户按保存结果判断「能用」、实际拉不到且排障文案指向别处。
- 触发条件：按上述三种形态写组 URL（回环绝对、相对带 #tag、绝对 history 产物路径）。
- 建议修法：收敛为同一口径——在 config 包统一产物路径正则并导出复用；ValidateSubURL 加回环字面量拒绝、允许可选 `#fragment`；history 是否属产物路径全仓定一个答案。
- 置信度：高。

## PROXY-5 [P2] proxy/info.go 四处响应体无界 io.ReadAll，且请求不用 caller 的 ctx

- file:line：`proxy/info.go:207,248,286,327`（`GetEdgeOneProxy`/`GetCFProxy`/`GetIPLark`/`GetMe`）；对比 `proxy/isp_quality.go:289` 有 `io.LimitReader(..., 64KB)`。
- 证据：四个函数对响应体 `io.ReadAll(resp.Body)` 无上限；且用 `http.NewRequest`（无 ctx，189/225/268/310 行）而非 `NewRequestWithContext`，超时只靠传入 client 若有 `Timeout`——check 层传入的节点 transport client 无此保证。
- 可达性与消费方：`GetProxyCountry`/`GetCFProxy` 等经 check 位置/媒体阶段调用（`check/check.go:1563,1851,2423`），端点为硬编码第三方地理 API 列表（`info.go:20-45`，含 qifu-api、letv、ctrip 等冷门第三方）。任一被攻陷/故障的端点返回超大响应体即可撑内存（进程级），节点 transport 无法提供上层限流。
- 触发条件：地理 API 被劫持、误配置为返回大文件的服务，或中间盒改写响应。
- 建议修法：与 isp_quality 对齐：`io.LimitReader(body, 64<<10)` + `NewRequestWithContext` 并传入调用方 ctx（或函数内固定短超时）。
- 置信度：高（代码事实）；触发概率中。

## PROXY-6 [P3] GetEdgeOneProxy/GetCFProxy 把 UA 写在被丢弃的 req 上，实际 httpClient.Get 不带该 UA

- file:line：`proxy/info.go:189-195`、`proxy/info.go:225-231`
- 证据：先 `req.Header.Set("User-Agent", ...)`，随后执行 `httpClient.Get(url)` 新建请求，`req` 从未使用。两函数同型。
- 可达性与消费方：位置探测链（GetProxyCountry 的 checkip 客户端与 CF trace 之外的兜底）；UA 被端点 403 时静默走下一兜底，表现为「某些节点位置探不到」难定位。
- 触发条件：端点按 UA 分流/拒绝默认 Go UA 时。
- 建议修法：统一改 `httpClient.Do(req)`（与 PROXY-5 的 ctx 改造同批）。
- 置信度：高。

## PROXY-7 [P3] 预检 ProbeGroupSources 的节点计数未归一化，与正式拉取口径不一致

- file:line：`proxy/group_fetch.go:73-78`（probe 直接数 `len(nodes)`）vs `proxy/group_fetch.go:261-287,334-355`（正式路径逐个过 `typ` 检查 + `parse.NormalizeNode` 才计数）
- 证据：probe 对 `fetchGroupSubscriptionWithFail` 的原始结果直接报 `Nodes: len(nodes)`；正式路径丢弃无 type/invalid、NormalizeNode 不合格者。只含畸形节点的源预检报「OK，N 个节点」，正式检测报 0 并以「未获取到任何节点」失败。
- 可达性与消费方：第 41.4 节的导入预检接口（`ProbeGroupSources` 供 app 层透出），其唯一目的是导入前诊断；计数虚高直接削弱该诊断价值。
- 触发条件：订阅含可解析但不合格节点（缺 server/port、wireguard 缺密钥等）。
- 建议修法：抽出正式路径的清洗计数为共用函数，probe 与 FetchGroupProxies 共用（同一 type 过滤 + NormalizeNode）。
- 置信度：高。

## PROXY-8 [P3] stripQuery 解析失败时原样返回全文，无 `?` 的 userinfo 凭据形态会漏过脱敏

- file:line：`proxy/group_fetch.go:585-592`
- 证据：`url.Parse` 失败时只按第一个 `?` 截断；`https://<token>@host/[畸形` 这类无查询串、解析失败的输入原样返回，token 随之进入日志/`SubStats` 键/`sub_url` 落盘。成功路径已显式 `u.User = nil`（597 行），失败路径是唯一缺口。
- 可达性与消费方：expand 失败分支对用户原始串调用 `stripQuery(u)`（group_fetch.go:213,216）；正常 fetchURL 已在上游解析成功，可达面窄但存在。
- 触发条件：用户在组 URL 里写含 userinfo 凭据且整体不可解析的畸形地址，且展开失败。
- 建议修法：解析失败时若串含 `@` 一律拒绝原样返回，退回 scheme+host 形态或固定占位；与 `stripURLForLog`（stream.go:15-32）的降级口径对齐审一遍。
- 置信度：高（代码事实），可达概率低。

## PROXY-9 [P2] hasYamlAlias 漏检 YAML 复杂键位置的别名（`? *a`）

- file:line：`proxy/parse/yamlchunk.go:101-124`（atNodeStart 的前驱字符集 109-112 行含 `: - [ { , \n \r`，不含 `?`）
- 证据：别名出现在复杂键指示符之后（`? *anchor\n: value`）时，回溯非空白字符为 `?`，既不在直认集，词元回溯（114-122 行）也只认以 `&`/`!` 起头的词元 → 返回 false，整份文档放行整体 `yaml.Unmarshal`。其余五入口（convert.go:89/774/876/1019、parse.go:66、stream.go:118）全部依赖这同一个启发式，漏检即全线放行到 goccy 展开。
- 可达性与消费方：攻击面是公网免费订阅源（无需凭据），与第 30/36 节别名炸弹同链；但构造须以复杂键形态承载膨胀链（节点本身须含 `?` 键），订阅形态罕见，故未定 P1。
- 触发条件：恶意订阅用 `? *a` 式复杂键引用锚点做横向膨胀。
- 建议修法：atNodeStart 前驱集补 `?`；更稳妥是补一条反例测试（复杂键 + 别名链）后决定是否需升级为结构化检测；本轮已实测标准形态（数字锚点、引号内、注释内）由 `alias_bomb_test.go` 覆盖，复杂键形态零覆盖。
- 置信度：中（机理成立于启发式源码推演，未实测 goccy 对该形态的展开倍率）。

## PROXY-10 [P3] 去重指纹漏 h2-opts.path 与 xhttp-opts 的 Host

- file:line：`utils/dedup.go:39-54`（Host 只取 ws-opts.headers / obfs-opts.host / 顶层 host）、`utils/dedup.go:119-143`（path 只取 ws/http/grpc/xhttp 的 path，不含 h2-opts）
- 证据：同 server/port/凭据、不同 `h2-opts.path` 的节点，或 xhttp-opts.headers.Host 不同的 CDN 节点，算出相同指纹被 `DeduplicateNodes` 合并丢弃（`proxy/group_fetch.go:385`）；流式跨解析器去重同口径（`proxy/parse/stream.go:196`）。
- 可达性与消费方：组内跨 URL 去重后节点直接减少且无日志（丢的正是有路径区分的真实入口）。
- 触发条件：多订阅源含 h2 网络或 xhttp 且入口路径/Host 不同。
- 建议修法：指纹补 `h2-opts.path`；Host 提取补 xhttp-opts.headers.Host（与 ws-opts 同路径）；附带 `cleanDomain`（231-247 行）拒绝下划线主机名与 >128 字符 SNI 会把这类差异一并抹平，建议一并放宽下划线。
- 置信度：高。

## PROXY-11 [P3] 重定向超 3 次返回 ErrUseLastResponse 后，3xx 响应体被当订阅正文解析

- file:line：`proxy/fetch.go:901-904`（上限逻辑）、`proxy/fetch.go:1036-1050`（仅 >=400 判失败，其后直接 `readSubscriptionBody`）
- 证据：`len(via) >= 3` 时返回 `http.ErrUseLastResponse`，标准库原样返回该 3xx 响应；`fetchOnce` 不识别 3xx，读其正文（多为重定向提示页）当订阅交给解析器，最终报「未知格式」而非重定向失败，SubStats.ErrMsg 误指解析。
- 可达性与消费方：合法 CDN 跳转链（http→https→www→路径，3 跳以上）较常见，受影响源整链误判；32MB 预读上限内无安全放大，纯正确性/可诊断性问题。
- 触发条件：上游需 ≥3 次重定向，含缓存刷新类跳转。
- 建议修法：`resp.StatusCode` 为 3xx 时归为 fetchFailure（transient，记状态码），与 >=400 分支同级留痕。
- 置信度：高。

## PROXY-12 [P3] dialGuardAllowlist 对无 scheme 的 fetch-proxy 地址登记不到端点，代理拨号被 guardDialer 拦死

- file:line：`proxy/fetch.go:734-750`（`url.Parse(proxyAddr)` 后取 `u.Hostname()`；无 scheme 时 Hostname 为空，add 直接跳过）
- 证据：`fetch-proxy: 127.0.0.1:10801`（手写常态）解析后 scheme 为空、Host 为空，白名单缺该端点；实际拨号命中的是解析后 IP:port，`dialAllowedByHost` 恒假，`IsInternalIP` 拦截 → 该组全部拉取失败。带 scheme 写法（示例配置口径）不受影响。
- 可达性与消费方：组级 `fetch-proxy`/`system-proxy` 经 `FetchSubsDataWithProxy`→`getClient`→`dialGuardAllowlist`；失败被分类为连接错误走重试，日志只见被拒端点，无「代理写法」提示。
- 触发条件：fetch-proxy/system-proxy 写成裸 `host:port`。
- 建议修法：解析前对无 scheme 串补 `http://`（或用 `net.SplitHostPort` 兜底解析 host/port）；同理 `getClient` 的 `transport.Proxy` 设置（881-887 行）在该形态下也静默失效为直连，应同批修并补一条用例。
- 置信度：高。

## PROXY-13 [P3] ghproxy 策略把 GitHub URL 全量交给第三方镜像，镜像可篡改节点内容

- file:line：`proxy/fetch.go:427,451-453`（默认策略链含 warp）、`utils/utils.go:51-57`（`GithubProxy + url` 前缀拼接）
- 证据：`IsGhProxyAvailable` 为真时，raw.githubusercontent/github 下载类 URL 经配置的 `github-proxy`/`ghproxy-group` 第三方镜像转发；镜像可见完整路径并可替换响应体，返回的节点（server/凭据）被当可信订阅解析，仅靠后续拨号层私网拦截兜底，公网恶意节点无拦截面。
- 可达性与消费方：用户须在 config 显式配置 github-proxy（opt-in），示例配置默认留空；但 `ghproxy-group` 探测命中即启用，运维易在不知情下启用第三方信任。
- 触发条件：配置了 github 代理且镜像被攻陷或不可信。
- 建议修法：文档与启动日志已部分提示；建议把「经第三方镜像拉取」在策略日志中显式打点（当前 warp 命中只在 Debug），并评估对最终内容做结构校验（节点数突变告警）——不改默认策略。
- 置信度：高（事实），严重度按 opt-in 定 P3。

## 已复核无问题（本轮确认，不重复上报）

- SSRF guardDialer：`proxy/fetch.go:631-658` Control 在拨号前拿已解析 IP:port，按 host:port 精确白名单 + `IsInternalIP`（含 CGNAT 段，`utils/proxy.go:129-162`），DNS rebinding 与 302 到内网均覆盖；白名单只放监听端口与用户代理端点（703-752 行）。
- TLS：默认校验证书（fetch.go:862），`allow-insecure-sub-url` 默认 false 且开关进 client 缓存键（838-845 行），热重载换新 Client。
- 重定向凭据头：X-API-Key 跨主机剥除（907 行）；Authorization 靠标准库 sensitive 规则（非子域剥除），仅 Referer 例外（PROXY-1）。
- YAML 别名：最先执行的 Sing-Box 入口、整体解析、流式、分块、行级四入口均有 `hasYamlAlias` + 8MB 整份上限（convert.go:58,70-93；parse.go:66-72；stream.go:118-130；yamlchunk.go:262），复杂键形态例外见 PROXY-9。
- token 脱敏：stripQuery 显式清 userinfo（598 行）、redactErrURL 经正则脱敏且保留 Unwrap 链（824-834 行）、日志/统计键/sub_url 全走 stripQuery。
- 指纹：username 已入指纹（dedup.go:96）、凭据大小写敏感（268-291 行修复注释）、uuid/password 互替是既定兼容语义。
- 三态继承：FetchProxy 显式空串=强制直连（group.go:224-226,361-367）、FilterProtocols 显式 []=全放行（368-371）、DownloadMB 显式 0=不限（466-469）、NameBlocks nil 继承/显式空回退旧规则（445-449）均与第 12/39 节口径一致；CheckSpeed 空测速地址强制关（493-495）。
- 订阅 token：`SubscriptionToken()` 永不回退 api-key（group.go:63-68），同源才拼 token（group_fetch.go:462-475,505-528，scheme+host+有效端口三比）。

## 汇总

13 条：P2 × 4（PROXY-1/-4/-5/-9），P3 × 9，无 P0/P1。

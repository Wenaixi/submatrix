# R6 复审：proxy-save（PROXY-1/2/4/8/10/11/12 + SAVE-01/10）

依据：`round3/decision-proxy-save.md`（fix-now 定稿）与 `round4/proxy-save.md`（修复报告），亲自核 `git diff`、新回归构造与 Go 标准库时序，并复跑定向测试。只审不修、未改源码未 commit。

测试复跑（`PATH` 加 `C:/Users/Administrator/sdk/go1.26.5/bin`）：
- `go test ./proxy/ ./proxy/parse/ ./save/ ./config/ ./utils/ -count=1` → 五包全 `ok`（proxy 2.99s / proxy/parse 0.87s / save 1.52s / config 0.24s / utils 2.83s）。
- `-run` 精选 13 条全部 PASS：`TestCrossHostRedirectStripsHeaders`、`TestHTTPSDowngradeRedirectRejected`、`TestFetchOnceRedirectLimitNotParsedAsSubscription`、`TestSchemelessFetchProxyRegistered`、`TestValidateSubURLPROXY4`、`TestValidateRuntimeConsistencyPROXY4`、`TestExpandGroupRelativeURLPathTraversal`、`TestStripQueryParseFailureStripsUserinfo`、`TestLoopbackLiteralNoDNS`、`TestWarpURLPublicGitHubStillWarped`、`TestEnsureSchemeNoDNS`、`TestStripProviderTokens`（含 10 子例）、`TestTemplateBranchLoopbackLiteralOnly`、`TestGenerateProxyKeyDistinguishesTransportPaths`。
- `go vet ./proxy/... ./save/ ./config/ ./utils/` → 无输出 EXIT 0。

## 逐条 verdict

### PROXY-1 Referer 跨主机泄漏 — pass
- 修法位置：`proxy/fetch.go:923` https→http 降级拒绝（文案 `stripQuery` 不带 token）+ `:929` 跨主机 `Del("Referer")`/`Del("Authorization")`（与决策「同根一次改完」一致，不是逐调用点补丁）。
- 时序已用标准库源码核实（go1.26.5 `net/http/client.go`）：`copyHeaders`（`stripSensitiveHeaders` 仅删 Authorization/Cookie/Www-Authenticate 四类）→ `refererForURL` 在 `checkRedirect` **之前**写入前一跳全文（含 `?token=`，仅https→http 时自动抑制）→ 本仓回调随后删 Referer，故改动真正生效，非假修。
- 误伤核查：跨主机判定用 `via[0].URL.Host`（首跳主机），同主机保留、同主机子域会走 host 不等分支删头——子域场景删的是回环/自引用 Referer，方向正确（fail-closed）。注释「防盗链被拒属可接受」与决策一致。测试 `proxy/fetch_redirect_test.go:22-63` 真构造 `http://127.0.0.1:8199/...?token=secret` 首跳 + 跨主机第二跳，同时断言三头剥除与同主机保留，构造可失败（非假绿）。

### PROXY-2 EnsureScheme/WarpURL 保守 DNS — pass（一条 P3 残余见 NEW-1）
- 修法位置同根：`config.IsLoopbackLiteralURL`（`config/group.go:594`，纯文本、含整数/十六进制/v4-mapped，与 `proxy/isLoopbackLiteral:1295`+`isLoopbackIPLiteral:1325` 同口径）→ `utils.IsLoopbackLiteralURL`（`utils/proxy.go:80` 转调）→ `EnsureScheme`（`proxy/parse/url_utils.go:32`）与 `WarpURL`（`utils/utils.go:39`）改用。`IsLocalURL` 本体未改，保守调用方语义不动，符合决策。
- 误伤核查：回环三字面量（含方括号、`[::1]:8199`、`127.0.0.1:8199`）仍命中，公网 `.invalid`/公网域名判非本机；`WarpURL` 对 GitHub 正常加前缀（`utils/loopback_literal_r4_test.go:42-57` 双向断言）。`proxy/local_request_test.go` 等既有用例全量仍绿。
- 定级：pass，但见 NEW-1（`[::1]` 无 scheme 形态的回环短路实际走兜底 http 分支，测试断言读不出来）。

### PROXY-4 ValidateSubURL 与运行时三口径 — partial
- 同根收敛属实：`config.GroupArtifactRelPath`（`config/group.go:586`，`^/group/<组>/(all|all-raw|mihomo)\.yaml([?#].*)?$`）一处导出，`proxy/group_fetch.go:479` 引用它删除自带含 history 的正则；`ValidateSubURL`（`:652`）绝对回环拒绝与相对 `#fragment`/`?query` 放行；运行时相对分支经 `config.ValidateSubURL` 复用（`group_fetch.go:432`）同批改对。既有测试改动（`TestExpandGroupRelativeURLPathTraversal` 由「带 query 拒绝」改「放行并覆盖旧 token」，旧 token 经 `appendSubscriptionToken` 的 `q.Set` 覆盖，`group_fetch.go:561` 已验证）语义自洽，不是迎合式改断言。
- partial 原因：**history 定死语义留了口径缺口**。相对形态与本程序同源绝对形态一致拒绝是对的（gateway 白名单本就拒 `history.yaml`，`app/gateway.go:145`）；但现行绝对外站形态 `https://mirror.example.com/group/x/history.yaml` 被保存与运行时双双放行原样拉取（`group_fetch_test.go:159,189-195` 固化为期望行为）。这条路径不含本程序凭据、本身无安全问题，却让「产物路径统一口径」的注释变得不完整：外站同名路径不再被当产物处理，运维看到保存放行以为与运行时报错对齐，实际结论是「一致放行」而非决策分工里「一致拒绝同源、放行外站」的那种对照表断言。决策原文要求「逐条对照表断言」，现测试只锁了三格，缺同源绝对 history 与外站 all 同源/异源两格。建议补表，不改变现行代码结论。

### PROXY-8 stripQuery 解析失败漏 userinfo — pass
- 修法位置同根：`proxy/group_fetch.go:588` 解析失败走 `stripFailedURLHost`（scheme://host 抽取、无 scheme 固定占位 `invalid-url`），含 `@` 先 `?` 截断再抽 host；顺带对齐 `proxy/parse/stream.go:15` `stripURLForLog`（解析失败、带 `?`/`#` 或裸 `@` 均返回 `invalid-url`）。
- 误伤核查：合法 URL 路径不变（`u.User=nil`+`u.RawQuery=""`，`strip_query_test.go` 既有用例全绿）；失败分支无 `@` 仍按首 `?` 截断。畸形串 `https://<token>@host/[畸形` 断言输出恰为 `https://host` 且不含 `<token>`/`@`，构造可失败。

### PROXY-10 去重指纹漏 h2 path 与 xhttp Host — pass
- 修法位置：`utils/dedup.go` Host 段 `:49-56` 补 `xhttp-opts.headers.Host`（与 ws-opts 同路径），path 段 `:142-146` 补 `h2-opts.path` 分支，`domainRegex` 纳入 `_`、>128 仍归空不变。方向只减少误合并，符合决策「不会误删」。
- 误伤核查：path 是 if/else-if 链，同一节点不会同时有 ws 与 h2，顺序不互顶；Host 提取中 xhttp 在 top-level `host` 之前、会被其后 `host`/obfs 覆盖——该覆盖是改前既有先后关系，新代码未引入冲突，xhttp-only 节点不受影响。测试 `utils/dedup_test.go:35-58` 双向构造（异 path/异 Host 指纹不同、相同仍一致、下划线主机名可区分），且 `TestGenerateProxyKeyPreservesCredentialCase`、username 区分类全量仍绿。

### PROXY-11 重定向超限 3xx 正文被解析 — pass
- 修法位置：`proxy/fetch.go:1066` `fetchOnce` 读正文前判 300≤code<400，归 `failTransient` 并留状态码文案「重定向超限未完成，状态码 %d」，不进 `readSubscriptionBody`；与 `>=400` 分支读尽短正文后返回同级，丢弃量 128KB 受控。
- 误伤核查：≤3 次的正常重定向由标准库跟随后最终仍是 200，不进此分支；测试 `proxy/fetch_redirect_test.go:84-106` 用 httptest 连续 302 断言含「重定向」与 `302`、不含「未知格式」、class=transient，构造可失败。

### PROXY-12 无 scheme fetch-proxy 整组失败 — pass
- 修法位置三处同批：`proxy/fetch.go:757` `normalizeProxyAddr`（无 scheme 补 `http://`，裸 `host:port` 按 http；`host:` 空端口形态不补）→ `dialGuardAllowlist`、`getClient` 的 Proxy 设置、`fetchOnce` 校验三处均走归一形态，符合决策「删除为判本机而做的 DNS」同思路（此处为登记端点）。
- 误伤核查：`fetchOnce` 走裸地址时不再走「缺少协议或主机名」permanent 拒绝，失败转为连接失败（`fetch_tls_verify_test.go:70-78` 以真 httptest 断言只排除校验判死）。空 Host 不放宽，`host:` 仍被上层拒绝并断言不登记默认端口。裸 socks5 被当 http 是决策明示的预期行为（文档须写全 scheme），代码注释已注明，非新增风险。

### SAVE-01 落盘剥离正则漏 api_key/大小写 — pass
- 修法位置同根：`save/save.go:563` `providerTokenPatternStrict` 改 `(?i)(\?|&)(token|api_key)=[^&"'\\s#]*`，与 share 出口 `app/shareTokenPattern`（`app/share_handler.go:472`，字面逐字一致）对齐；快速排除 `:584-585` 由 `Contains(content,"token=")` 改小写双关键词预筛，`Token=` 不再被短路跳过。测试 10 子例含 `?api_key=`、`?Token=`、引号三形态、`?foo=1&token=secret#g` 片段保留、不含凭据逐字节不变、名字中 `token=` 不误伤——构造均可失败且与实际输出逐字对照。
- 误伤核查：正则要求 `?`/`&` 前缀，节点名里的裸 `token=abc` 不命中（测试锁死）；作用域维持整份 `mihomo.yaml` 文本扫描（唯一调用点 `save.go:1168` 的 `stripProviderTokens`），未扩大到结构化全量重写。第三方 provider URL 若用 `?api_key=` 作合法参数也会被剥——但这正是落盘剥离与 share 出口的既有共同口径（盘上不留任何凭据形态参数，网关下载期按当前订阅凭据结构化重新注入），与既定「盘上文件唯一防线」方向一致，不构成新增误剥扩大。决策风险点「若误伤第三方 provider URL 的 api_key 参数会断直拉」在现行架构下已被网关重写覆盖，未闭合的残余是 custom 模板第三方直链依赖 `api_key` 才能拉取的场景——与改前 `?token=` 已有的同一残余面，未新增扩大。

### SAVE-10 模板拉取仍用 IsLocalURL — pass
- 修法位置：`save/save.go` `fetchMihomoTemplate` 本地分支判据由 `utils.IsLocalURL` 换 `utils.IsLoopbackLiteralURL`，与 PROXY-2 共用同一判定（同根一批）。触发面维持 R2 窄化（仅全局覆写 URL 兜底路，非 custom 预设路），代码未扩大。
- 误伤核查：回环字面量走本地分支、公网 overwrite URL（含 `.invalid` + 真公网域名）判非本地；output/assets/embed 命中顺序代码未动，save 包全量绿。测试 `save/template_loopback_r4_test.go:12-32` 五串双向断言。

## 写域外扩评价（utils/config 最小扩面）
- 合理。`utils/utils.go`（WarpURL，PROXY-2 落点）、`utils/dedup.go`（PROXY-10 落点）、`utils/proxy.go`（`IsLoopbackLiteralURL` 转调，import 方向迫使唯一实现落 `config`）、`proxy/parse/stream.go` 一行级对齐，均在决策文件清单内且改动限于这 9 条本身；`config/group.go` 只改校验函数族与新导出 `GroupArtifactRelPath`/`IsLoopbackLiteralURL`，未触 `OriginDefaultConfig` 默认块（`config/config.go`），`config.yaml` 未动。未发现借机夹带无关重构。
- 需要点名的是：`config/group.go` 里 `FetchProxy *string` 三态改造、`FindGroupByTagOrURL` 删除属同文件其他轮次的改动，与 PROXY-4 无关，本复审不对其单独定级，逐条核对时未计入 9 条成绩。

## 新问题

### NEW-1 [P3] EnsureScheme 回环短路对 `[::1]` 无 scheme 形态实际不命中、走兜底分支
- 证据：`proxy/parse/url_utils.go:32` 以 `strings.Split(s, ":")[0]` 取主机段，`"[::1]:8199/x"` 的首段是 `"["`，回环判定恒假；但兜底 `:36` 亦返回 `"http://" + s`，结果前缀相同，测试 `TestEnsureSchemeNoDNS:20` 只断言前缀 `http://`，测不出来。当前无行为差异，仅回环短路分支对 IPv6 字面量形同虚设；将来若兜底改 https 默认，这处会静默漂移。建议：改 `net.SplitHostPort` 或直接对整串调 `IsLoopbackLiteralURL`（其已能处理 `http://` 前缀回退），或补一条能区分分支的断言。

### NEW-2 [P3] SAVE-01 回归断言 `strings.Contains(got, "token=")` 对 `api_key` 残留盲视
- 证据：`save/no_token_in_output_test.go:98` 核心不变式只检查 `token=`，`?api_key=secret` 子例靠精确 `want` 逐字对照兜底（当前已锁死）。若后续有人改断言为只跑不变式，api_key 残留会假绿。建议在循环里同时断言不含 `api_key=`（大小写不敏感各一遍）。属测试强度问题，非现行代码缺陷。

## 统计
- pass 8：PROXY-1、PROXY-2、PROXY-8、PROXY-10、PROXY-11、PROXY-12、SAVE-01、SAVE-10。
- partial 1：PROXY-4（同根收敛与回环/fragment/query 双侧对齐均落地，但 history 外站绝对形态的「一致放行」未在决策对照表口径下闭合，测试缺同源绝对 history 一格）。
- fail 0。
- NEW：2 条，均 P3（NEW-1 分支假命中无当前行为差异；NEW-2 测试不变式盲视）。

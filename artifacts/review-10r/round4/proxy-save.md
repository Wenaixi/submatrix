# R4 proxy-save 修复报告（9 条 fix-now）

工作目录 `D:\newC\work\submatrix`，依据 `artifacts/review-10r/round3/decision-proxy-save.md` 的 PROXY-1/2/4/8/10/11/12 + SAVE-01/10 共 9 条，只做这 9 条，未动 SAVE-02 与其余 fix-later/drop 条目，未 commit。

## 逐条完成情况

### PROXY-1 [P2] 跨主机重定向 Referer 泄漏订阅 token — 已修
- `proxy/fetch.go` CheckRedirect：`req.URL.Host != via[0].URL.Host` 时在原有 `X-API-Key`/`X-From-Subs-Check-pro` 之外补 `Header.Del("Referer")` 与 `Header.Del("Authorization")`；`https→http` 降级直接返回错误（文案走 `stripQuery`，不带明文 token）。
- 回归：`proxy/fetch_redirect_test.go` `TestCrossHostRedirectStripsHeaders`（跨主机三头全剥、同主机保留）、`TestHTTPSDowngradeRedirectRejected`（降级被拒且文案不含 token）。

### PROXY-2 [P3] EnsureScheme/WarpURL 仍用保守语义 IsLocalURL — 已修（写域外扩，见冲突）
- 新增纯文本回环判定 `config.IsLoopbackLiteralURL`（`localhost`/回环字面量 IP 集合，含整数/十六进制与 v4-mapped 形态，与 `proxy/fetch.go:isLoopbackLiteral` 同口径，零 DNS）；`utils.IsLoopbackLiteralURL` 转调之（import 方向 config 被 utils 依赖，故实现落 config）。
- `proxy/parse/url_utils.go:EnsureScheme` 与 `utils/utils.go:WarpURL` 改用该判定，删除为判本机而做的 DNS；`IsLocalURL` 本身未改。
- 回归：`utils/loopback_literal_r4_test.go` `TestLoopbackLiteralNoDNS`（回环三字面量判本机且 <2s、`.invalid` 公网判非本机）、`TestWarpURLPublicGitHubStillWarped`（公网 GitHub 正常加 ghproxy）；`proxy/parse/url_utils_r4_test.go` `TestEnsureSchemeNoDNS`。

### PROXY-4 [P2] ValidateSubURL 与运行时展开三处口径不一致 — 已修
- 产物路径判定收敛到 `config.GroupArtifactRelPath` 一处导出（`^/group/<组名>/(all|all-raw|mihomo)\.yaml([?#].*)?$`），注释定死判定表：history 不算可引用产物路径，相对与本程序同源绝对形态一致拒绝；`proxy/group_fetch.go:groupArtifactPath` 改为引用该正则，删除自带含 history 的一份（顺带去掉由此空出的 `regexp` 导入）。
- `config.ValidateSubURL` 绝对形态拒绝回环字面量（`IsLoopbackLiteralURL` 同集合）；相对形态正则允许可选 `?query`/`#fragment`，与 `appendSubscriptionToken` 保留 fragment 对齐。
- 回归：`config/group_test.go:TestValidateSubURLPROXY4`；`proxy/group_fetch_test.go:TestValidateRuntimeConsistencyPROXY4`（回环拒、相对 #tag 放行且 fragment 不进请求行[展开结果 `token=k` 在查询串、尾缀 `#tag`]、外站绝对 `…/group/x/history.yaml` 保存与运行时结论一致为原样拉取）。既有 `TestExpandGroupRelativeURLPathTraversal` 中「相对带 ?token=x 应拒绝」一条随口径收敛改为放行并断言旧 token 被覆盖（该测试 config 同步改为 `SubscriptionKey`）。
- `config/group.go` 只改校验函数族与新导出，未触 `OriginDefaultConfig`（该默认块在 `config/config.go:273`，前端代理独占，本轮零触碰）。

### PROXY-8 [P3] stripQuery 解析失败原样返回，userinfo 凭据可漏 — 已修
- `proxy/group_fetch.go:stripQuery` 解析失败且串含 `@` 时不再原样返回：退回 `scheme://host` 抽取抽掉 userinfo（新增 `stripFailedURLHost`），无 scheme 返回固定占位 `invalid-url`；带 `?` 无 `@` 的失败串仍按首个 `?` 截断（既有行为不变）；合法 URL 路径不变（`RawQuery`/`User` 清空）。
- 顺带核对并对齐 `proxy/parse/stream.go:stripURLForLog` 的失败降级：解析失败串含 `@` 同样返回 `invalid-url`（该文件不在决策文件清单内，属「顺带核对」最小对齐，一行级）。
- 回归：`proxy/strip_query_test.go:TestStripQueryParseFailureStripsUserinfo`（`https://<token>@host/[畸形` 输出不含 token 与 `@`、等于 `https://host`）。

### PROXY-10 [P3] 去重指纹漏 h2-opts.path 与 xhttp Host — 已修（写域外扩，见冲突）
- `utils/dedup.go`：指纹 path 段补 `h2-opts.path` 分支；Host 提取补 `xhttp-opts.headers.Host`（与 ws-opts 同路径）；`cleanDomain` 正则纳入 `_`，>128 字符仍归空不变。
- 回归：`utils/dedup_test.go:TestGenerateProxyKeyDistinguishesTransportPaths`（异 h2 path 并存、异 xhttp Host 并存、完全相同仍合并、下划线主机名指纹非空且可区分）。

### PROXY-11 [P3] 重定向超 3 次后 3xx 正文被当订阅解析 — 已修
- `proxy/fetch.go:fetchOnce` 读正文前判 `300 <= StatusCode < 400`，归为 `failTransient` 并在 ErrMsg 留状态码（`重定向超限未完成，状态码 %d`），不进 `readSubscriptionBody`；与 `>=400` 分支同级（读尽丢弃短正文后返回）。
- 回归：`proxy/fetch_redirect_test.go:TestFetchOnceRedirectLimitNotParsedAsSubscription`（httptest 连续 3xx：ErrMsg 含状态码与「重定向」、不含「未知格式」、class 为 transient）。

### PROXY-12 [P3] 无 scheme 的 fetch-proxy 整组拉取失败 — 已修
- `proxy/fetch.go` 三处同批：新增 `normalizeProxyAddr`（无 scheme 串补 `http://`，裸 `host:port` 按 http 代理处理；`host:` 空端口形态不补、仍被上层校验拒绝）；`dialGuardAllowlist`、`getClient` 的 Proxy 设置、`fetchOnce` 代理校验三处解析前均走归一形态。
- 回归：`proxy/fetch_tls_verify_test.go:TestSchemelessFetchProxyRegistered`（`127.0.0.1:10801` 登记进白名单且校验放行、带 scheme 行为不变、`host:` 空端口仍被拒且不登记默认端口）。

### SAVE-01 [P2] 落盘剥离正则漏 api_key/大小写 Token — 已修（仅落盘剥离漏剥形态，未扩大到 SAVE-02）
- `save/save.go`：`providerTokenPatternStrict` 改为 `(?i)(\?|&)(token|api_key)=[^&"'\s#]*`，与 share 出口 `app/shareTokenPattern` 对齐；快速排除由 `Contains(content,"token=")` 改为小写后双关键词预筛，纯 `Token=` 输入不再被短路跳过。剥离作用域维持现行 provider url 文本扫描，未做结构化全量重写，未剥第三方 provider 合法 token 参数语义之外的东西、未动 SAVE-02 的 history 路径 token 残余。
- 回归：`save/no_token_in_output_test.go:TestStripProviderTokens` 新增 4 子用例（`?api_key=secret`、`?Token=secret`、引号三形态 `?foo=1&token=secret#g` 且 `#g` 保留、不含凭据参数逐字节不变）。

### SAVE-10 [P3] 模板拉取分支仍用 IsLocalURL 保守判定 — 已修（与 PROXY-2 同批）
- `save/save.go:fetchMihomoTemplate` 本地分支判据由 `utils.IsLocalURL(source)` 换为纯文本 `utils.IsLoopbackLiteralURL(source)`（与 PROXY-2 同一共用判定）。触发面维持 R2 窄化（仅全局 `mihomo-overwrite-url` 兜底路，非 custom 预设路）。
- 回归：`save/template_loopback_r4_test.go:TestTemplateBranchLoopbackLiteralOnly`（回环三字面量判本地、`.invalid` 公网判非本地）；output/assets/embed 命中顺序代码未动，既有模板用例全量通过。

## 验证（PATH 加 C:/Users/Administrator/sdk/go1.26.5/bin）

- `go build ./proxy/... ./save/... ./config/... ./utils/...` → 通过（`EXIT:0`）。全仓 `go build ./...` 在本工作区另有一处与本轮写域无关的既有编译错误（`app/server.go:151` 的 `webui.CacheControlMiddleware` 类型不匹配，该报错在复跑本轮新增测试时未出现，本轮未触碰 app/webui 文件），故 build 门禁以写域包为准并在此明示。
- `go vet ./proxy/... ./save/... ./config/... ./utils/...` → 通过（无输出）。
- 新增回归单测（`-run` 精选 13 个）→ 全绿。
- 写域包全量 `go test ./proxy/... ./save/ ./config/ ./utils/ -count=1` → 全绿（`ok proxy / ok proxy/parse / ok save / ok config / ok utils`）。
- 行尾自查：改动的 9 个生产文件 `grep -c $'\r'` 均为 0，LF 未污染；`config/config.yaml` 未触碰。

## 冲突与越界说明

1. **写域外扩（决策文件清单优先于派工字面写域）**：派工写域为 `proxy/**, save/**, config/group.go`，但 PROXY-2 的落点 `utils/utils.go`（WarpURL）、PROXY-10 的落点 `utils/dedup.go`、SAVE-10 的共用判定落点均在 `utils`，且回环判定实现因 import 方向（utils 依赖 config）必须落在 `config` 包。已按决策文件清单在 `utils/proxy.go`、`utils/utils.go`、`utils/dedup.go` 做最小改动并留回归，改动面限于这 9 条本身，未扩大。另 `proxy/parse/stream.go` 的一行级对齐属 PROXY-8「顺带核对」要求。
2. **口径定死点（PROXY-4）**：history 是否算产物路径定为「不算」——相对形态保存与运行时一致拒绝，本程序同源绝对形态一致拒绝；外站绝对 `…/group/x/history.yaml` 一致放行原样拉取（第三方源）。此点与既有测试 `TestExpandGroupRelativeURLPathTraversal` 的「带 query 应拒绝」断言冲突，已随口径收敛更新该断言（放行并断言 token 覆盖），其余拒绝项不变。
3. **未触碰**：`config/config.go` 的 `OriginDefaultConfig` 默认块零改动；`config.yaml` 本身未动；SAVE-02（history 路径 token 落盘残余）按决策 fix-later 未扩大处理。

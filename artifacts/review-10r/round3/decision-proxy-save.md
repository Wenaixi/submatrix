# R3 决策：proxy-config + save-converter（27 条）

依据 CLAUDE.md 37.4 三档：fix-now = 可达且后果属安全绕过/权限误判/数据被他人看到或覆盖/请求被拒/进程停机/产物错误；fix-later = 真实但当前不可达（latent，写明接线条件）或仅可读性/一致性/体验；drop = 触发不可构造、后果链断在消费方，refuted 必 drop。

总账：fix-now 9（P2×3、P3×6）/ fix-later 14 / drop 4，共 27 条。

## fix-now（9）

### PROXY-1 [P2] 跨主机重定向 Referer 泄漏订阅 token
- 确切修法：`proxy/fetch.go` CheckRedirect 中当 `req.URL.Host != via[0].URL.Host` 时，除现有删除外同时 `Header.Del("Referer")`、`Header.Del("Authorization")`（不只依赖标准库子域敏感头规则）；https→http 降级跳转直接拒绝重定向。
- 文件清单：`proxy/fetch.go`（CheckRedirect）；新增回归 `proxy/fetch_redirect_test.go`。
- 风险点：依赖 Referer 的同源防盗链源可能被拒，属可接受 fail-closed；同主机跳转不删头，无正常路径影响。
- 回归断言：①跨主机 302 时出站请求无 Referer/Authorization 且无 token 查询串泄漏；②同主机重定向保留原有头行为不变；③https→http 被拒并留痕。

### PROXY-2 [P3] EnsureScheme/WarpURL 仍用保守语义 IsLocalURL（与 SAVE-10 同根，一批修）
- 确切修法：两处换纯文本回环判定（`localhost`/回环字面量 IP 集合，与 `isLoopbackLiteral` 同口径），删除为判本机而做的 DNS 解析；`IsLocalURL` 本身不改（其他保守调用方语义不动）。
- 文件清单：`proxy/parse/url_utils.go`、`utils/utils.go`（WarpURL）；回归可并入 `proxy/parse` 或 `utils` 既有测试文件。
- 风险点：字面量集合必须与拉取侧 `isLocalRequest` 一致，漏 `::1` 带方括号形态会误判；不得把 DNS 名再引回来。
- 回归断言：①`127.0.0.1:8199`/`localhost:8199`/`[::1]:8199` 判本机且零 DNS 调用（可注入/计数或断言耗时远小于 5s）；②公网域名（含 DNS 不可达时）判非本机；③`WarpURL` 对公网 GitHub URL 正常加 ghproxy 前缀。

### PROXY-4 [P2] ValidateSubURL 与运行时展开三处口径不一致
- 确切修法：①产物路径判定收敛到 `config` 包一处（导出正则/函数），`proxy/group_fetch.go` 的 `groupArtifactPath` 与 `config/group.go:580` 共用之，history 是否算产物路径一次定死（建议：仅相对形态与本程序同源形态算，判定表写进函数注释）；②`ValidateSubURL` 拒绝绝对回环字面量地址（`isLoopbackLiteral` 同集合）；③相对形态正则允许可选 `#fragment`/`?query`，与 `appendSubscriptionToken` 保留 fragment 的运行时能力对齐。
- 文件清单：`config/group.go`、`proxy/group_fetch.go`；回归 `config` 包 validate 测试 + `proxy` 展开测试各补用例。
- 风险点：收紧回环拒绝会让已存的错误配置在保存期即 400（预期行为，文案须指名原因）；放宽 fragment 若漏改运行时相对分支会半通半败，两处必须同批。
- 回归断言：①`http://127.0.0.1:8199/group/x/all.yaml` 保存被拒；②`/group/x/all.yaml#tag` 保存与运行时拉取均通过且 fragment 不进请求行；③外站绝对 `…/group/x/history.yaml` 保存结论与运行时结论一致（逐条对照表断言）。

### PROXY-8 [P3] stripQuery 解析失败原样返回，userinfo 凭据可漏进日志/落盘
- 确切修法：`proxy/group_fetch.go:585-592` 解析失败且串含 `@` 时不原样返回，退回 `scheme://host` 形态抽取（无 scheme 则固定占位 `invalid-url`），与成功路径 `u.User = nil` 对齐；顺带核对 `stripURLForLog`（`proxy/parse/stream.go`）降级口径一致。
- 文件清单：`proxy/group_fetch.go`；回归并入 proxy 既有 stripQuery 测试。
- 风险点：占位过强会降低排障信息量，仅失败分支触发，正常 URL 不受影响。
- 回归断言：①`https://<token>@host/[畸形` 输出不含 token 与 `@`；②带 `?` 无 `@` 的失败串仍按首个 `?` 截断；③合法 URL 行为不变（RawQuery/User 清空）。

### PROXY-10 [P3] 去重指纹漏 h2-opts.path 与 xhttp Host
- 确切修法：`utils/dedup.go` 指纹补 `h2-opts.path`；Host 提取补 `xhttp-opts.headers.Host`（与 ws-opts 同路径）；`cleanDomain` 放宽下划线主机名（`_` 纳入允许字符集），>128 字符仍归空不变。
- 文件清单：`utils/dedup.go`；回归 `utils/dedup_test.go`（若无则新建）。
- 风险点：指纹变长只会减少误合并、增加重复计数概率，不会误删；但历史池指纹口径同源变更，跨版本去重结果会变，属预期修正。
- 回归断言：①同 server/凭据、异 h2 path 的两节点并存不合并；②异 xhttp Host 的两节点并存；③完全相同节点仍合并为一；④下划线主机名节点指纹非空且可区分。

### PROXY-11 [P3] 重定向超 3 次后 3xx 正文被当订阅解析
- 确切修法：`proxy/fetch.go` `fetchOnce` 在读正文前判 `300 <= StatusCode < 400`，归为 transient 类 fetchFailure 并在 ErrMsg 留状态码，不进 `readSubscriptionBody`。
- 文件清单：`proxy/fetch.go`；回归 `proxy` fetch 测试（httptest 三跳重定向）。
- 风险点：无正常路径影响（3xx 本就不是订阅正文）；错误分类变化可能影响上层重试计数，须与既有 `>=400` 分支同级处理。
- 回归断言：①httptest 返回连续 3xx 后 ErrMsg 含状态码且不含「未知格式」；②正常 200 路径不变；③超限原因经 SubStats 留痕可见。

### PROXY-12 [P3] 无 scheme 的 fetch-proxy 整组拉取失败
- 确切修法：`proxy/fetch.go` 三处同批：`dialGuardAllowlist`/`getClient` 解析前对无 scheme 串补 `http://`（或 `net.SplitHostPort` 兜底取 host:port 登记），`fetchOnce` 代理校验放行补 scheme 后的形态；裸 `host:port` 按 http 代理处理（示例配置口径）。
- 文件清单：`proxy/fetch.go`；回归 `proxy/fetch_tls_verify_test.go` 同目录新增用例。
- 风险点：裸地址无法区分 http/socks5，默认 http 与示例一致；补 scheme 后若地址实为 socks5 会行为变化，文档需注明须写全 scheme；不得放宽到接受空 Host。
- 回归断言：①`127.0.0.1:10801` 登记进白名单且校验通过；②带 scheme 写法行为不变；③`host:` 空端口仍被拒。

### SAVE-01 [P2] 落盘剥离正则漏 api_key/大小写 Token
- 确切修法：`save/save.go:562` 正则与 share 出口对齐为 `(?i)(token|api_key)=[^&"'\s#]*`，快速排除 `strings.Contains(content,"token=")`（583 行）改大小写不敏感预筛；不做结构化全量重写（三出口已核：gateway 结构化注入、share 出口已剥 api_key/Token，save 层只需补齐同名漏形态）。剥离范围维持对 `proxy-providers`/`rule-providers` url 的现行作用域，不得扩大到剥第三方 provider 的合法 token 参数。
- 文件清单：`save/save.go`；回归 `save/save_test.go`（无则就近补 `stripProviderTokens` 用例）。
- 风险点：正则加宽若误伤第三方 provider URL 的 api_key 参数会断其直拉——须以现行作用域为界并用例锁死；盘上残留 `%74oken=` 编码形态仍不剥（URL 解码后无凭据效力，R2 已证），不为它引结构化重写。
- 回归断言：①`?api_key=secret`、`?Token=secret`、引号三形态、`?foo=1&token=secret#g` 四类落盘后均无凭据值且 `#g` 片段保留；②纯 `Token=` 输入不再被快速排除短路跳过；③不含 token 的 URL 逐字节不变。

### SAVE-10 [P3] 模板拉取分支仍用 IsLocalURL 保守判定（与 PROXY-2 同根，一批修）
- 确切修法：`save/save.go:89` 分支判据换纯文本回环判定（与 PROXY-2 同一字面量集合/监听端口口径）；触发面以 R2 窄化为准（仅全局 `mihomo-overwrite-url` 兜底路，非 custom 预设路）。
- 文件清单：`save/save.go`（及 PROXY-2 的共用判定函数）；回归 save 包模板拉取用例。
- 风险点：判据收紧后公网模板 URL 在 DNS 故障时改走 fetchAny，是预期修复；不得误伤本机回环模板读取。
- 回归断言：①公网 overwrite URL + DNS 不可达仍走远程拉取不报错于本地分支；②回环字面量模板走本地读；③output/assets/embed 命中顺序不变。

## fix-later（14，含接线条件）

### PROXY-7 [P3] 预检节点计数未归一化，只虚高诊断数字
接线条件：下次改导入预检接口或 `FetchGroupProxies` 清洗逻辑时一并处理——抽正式路径清洗计数（nil/typ/NormalizeNode 过滤）为共用函数，`ProbeGroupSources`（`proxy/group_fetch.go:73-78`）与正式路径同口径。仅诊断面一致性，不影响正式产物，不单独排期。

### PROXY-9 [P3] hasYamlAlias 漏检复杂键别名（`? *a`），后果链未经实测
接线条件：先实测 goccy 对复杂键形态别名的展开倍率与落盘放大；实测成立即升 fix-now（`proxy/parse/yamlchunk.go` 前驱集补 `?` + 反例测试一并补齐）。实测不放大则 drop。启发式补 `?` 本身无害，可随下次动 yamlchunk 时顺手带上，但不以未证后果单独排期。

### PROXY-13 [P3] ghproxy 默认示例即启用第三方镜像，信任转移为既定设计
接线条件：下次改默认策略链（`proxy/fetch.go:451-453`）或示例配置时处理——warp 命中从 Debug 升 Info 打点（指名镜像域名），并评估节点内容结构校验（节点数突变告警）。改默认策略属用户级部署决策（国内 GitHub 可达性），本轮不动默认值。

### SAVE-02 [P3] history.yaml 路径型 token 落盘残余
接线条件：history.yaml 被加入任何出口白名单（gateway/share/export）、或出现 `/s/<路径token>` 型上游源、或回灌改走 HTTP 时，落盘时对 `sub_url` 做 hostname 归一化（查询串已有 `stripQuery` 前置剥离，`proxy/group_fetch.go:284`）。当前双出口白名单均关闭（`app/gateway.go:32-46`、`app/share_handler.go:46-56`），唯一消费为进程内 `loadGroupHistory`，无外发面。

### SAVE-03 [P3] 零可用轮次产物分叉仅缺版本标记（明示设计）
接线条件：下次改 `save/save.go` 零可用守卫或 multiformat 早退逻辑（`save/multiformat.go:43-45`）时，同步写 `meta`/`status` 标记（本轮 alive 数、上轮产物时间）或统一六格式版本。分层本身是 §37 固化设计，不改语义。

### SAVE-04 [P2→P3] 序号回填键在 index 非首段/空基名时的边界残留
接线条件：下次改命名块系统或序号回填（`save/save.go:265-292`）时，先定死分组键语义（左侧基名 + 右侧不可变标签，或排序后全局递增）再改，并对空基名与多分隔符残留补断言。默认块序不触发，属配置边界。

### SAVE-05 [P3] 行式格式跳过 hysteria2+obfs（正确语义，矩阵债）
接线条件：按 §37.6「客户端×协议×字段能力表」专项处理 converter 时一并收口（`converter/producer/producer.go:266-268`）。当前跳过+计数告警+删旧文件是诚实失败，非漏写 bug；矩阵表建成后再议个别客户端字段补齐。

### SAVE-07 [P3 latent] parser 端口无范围校验、丢弃 err
接线条件：`converter/parser` 被生产接线（`save/multiformat.go` 新增 import，或预检/脚本链启用 parser）时，`splitHostPort`/`atoiSafe`（`converter/parser/uri.go:648,662,711-717`）与 model 侧收口为同一 1-65535 校验、err 不得丢弃。当前生产零引用，仅未接线 script 引用。

### SAVE-08 [P3] model int() 静默返 0 路径
接线条件：与 SAVE-07 同批（parser/producer 收口时），在 `converter/model/proxy.go:119-151` 的 Normalize 层对 port 做范围校验并打 Warn 指名节点，或给 `int()` 加 ok 返回。触发输入（浮点/超界端口）无真实来源，不单独排期。

### SAVE-09 [P3 latent] clashyaml 别名/深度无守卫直通 Unmarshal
接线条件：同 SAVE-07 接线时与 `proxy/parse` 共用别名检测与流式上限（`converter/parser/clashyaml.go:17,38,45` 对照 `proxy/parse/yamlchunk.go:90`）。当前 parser 生产零引用。

### SAVE-11 [P3 latent] validateInput 未拦 Windows 保留名/尾随点空格
接线条件：出现传入用户可控文件名的调用方时，或下次动 `save/method/{local,stats}.go` 时复用 `windowsReservedNames` 统一校验。当前调用方均为内部固定名。

### SAVE-12 [P3 latent] sanitizeYAMLValue 不处理 map[any]any
接线条件：历史文件回读新字段组合出真实失败样本时，或下次统一走 `toStringMap` 深转时一并补（`save/save.go:329-349`）。goccy 常规解码产 `map[string]any`，当前可达性低。

### SAVE-13 [P3 latent] URI 产物 server 未转义、IPv6 裸拼歧义
接线条件：URI 目标进入 `save/multiformat.go` 目标表（现仅六格式）或未接线 script 链启用时，用 `net.JoinHostPort` 统一拼装并补 vless uuid 转义（`converter/producer/uri.go:75,199`）。当前 URI 产物不在生产链上。

### SAVE-14 [P3 latent] DeleteUnderscoreFields 与 Internal 组合语义反直觉
接线条件：出现 multiformat 之外的新直调 `Produce` 调用方时，或改 Options 结构时收口为显式枚举/固化传参常量（`converter/producer/singbox.go:46`、`mihomo.go:56`）。当前唯一生产调用传参正确（`save/multiformat.go:58-62`）。

## drop（4，refuted 必 drop）

- PROXY-3 [P3→refuted] EnsureScheme 公网补 http 的生产路径不通：无 scheme 地址在 `proxy/group_fetch.go:426-428` 展开期即报错，永不进 fetch；`FetchSubsDataWithProxy` 两处生产调用均传展开后 URL。函数缺陷属潜伏但本轮按 refuted 处置；未来若有直传原始串的新调用方，按 P3 重新立案。
- PROXY-5 [P3→refuted] info.go 四函数生产零调用：调用点实为 `GetProxyCountry`（走 ipinfo 客户端 `GetAnalyzed`，`proxy/info.go:94-176`），不经无界 ReadAll 的四函数。死代码处置（删或修）不属本轮条目，接线前另行立案。
- PROXY-6 [P3→refuted] 同 PROXY-5：UA 写丢弃 req 的两函数生产零调用，可达性叙述不成立；随 PROXY-5 一并处置。
- SAVE-06 [P2→refuted] surge/qx 为 `key=value` 参数无位置错位，大写/别名 type 落 default 跳过不产非法行（`converter/producer/surge.go:138` 精确匹配），Loon 已成对占位。三者差异符合各自语法本身。

## 最关键决策理由

SAVE-01（fix-now P2）与 SAVE-02（fix-later P3）同为凭据主题却分判两档，依据是出口覆盖证据而非缺陷形状：SAVE-01 的漏形态（api_key/Token）靠 gateway 结构化注入与 share 出口兜底，但 save 落盘剥离是盘上文件唯一防线，本地导入与组间自拉直接消费盘上文件，且补齐只需正则对齐的低风险改动；SAVE-02 的外泄链两端均已实证关闭（gateway/share 双白名单排除 history、写入点 `stripQuery` 已剥查询串与 userinfo），仅剩路径型 token 的落盘残余，无当前消费方。按出口证据定级，避免把已被纵深防御覆盖的项误升 P1-fix-now，也避免把无防线的落盘点误 drop。
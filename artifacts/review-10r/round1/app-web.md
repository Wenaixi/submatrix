# R1 并行审查报告 · app-web（网络层）

- 审查人：r1-app-web（只审不修）
- 工作目录：`D:\newC\work\submatrix`
- git 基线：`master`，HEAD `22ec1b5 fix(ci): 统一 checkout 到 v7 与 docker 工作流对齐`（其前 `455728e`、`be7b839`、`4a7e759`、`bb7f9de`）
- 基线状态：工作树**不干净**（大量已修改/未跟踪文件，含本范围多个文件与多份既有回归测试）。本报告以**当前工作区代码**为准；行号均对应当前文件。
- 范围：先读 `CLAUDE.md` 鉴权/分享/网关章节（§27/30/31/37/38 等），再审 `app/server.go`、`app/gateway*.go`、`app/auth*.go`、`app/login_throttle.go`、`app/share_*.go`、`app/shares_api.go`、`app/export*.go`、`app/group_preview_api.go`、`app/sub_info.go`（另只读追了消费方 `proxy/group_fetch.go`、`utils/proxy.go`、`app/group_check_api.go`、`app/subscription_target.go` 与前端 `LoginPage.tsx` 以定性可达性）。
- 结论计数：**19 条**（P0/P1：0；P2：5；P3：14）。真缺陷与潜伏缺陷已在每条标注类型；风格类单独标明。

---

## APPWEB-1 [P2 · 真缺陷] 内部自拉日志静默可被任意订阅凭据持有者触发，/api 鉴权爆破全程无日志

- 位置：`app/server.go:386-392`（`silentLoggerMiddleware`）、`app/server.go:466-482`（`hasValidInternalCredential`）
- 证据：
  - 静默条件只要 `marked`（query `from_subs_check_pro=true` 或头 `X-From-Subs-Check-pro: true`）且 `hasValidInternalCredential(c)` 为真，后者对三个候选（`X-API-Key` 头、Bearer、`?token=`）**任一命中**即真（`server.go:476-480` 的 any-match 循环）。
  - 订阅凭据是按设计分发给每个订阅使用者的低权限凭据（`config.SubscriptionToken()`，见 `gateway.go:71`）。持有者只需在任意请求上同时带 `?token=<合法订阅凭据>`、`?from_subs_check_pro=true`，再在 `X-API-Key` 头里放猜测值，即可对 `/api/*` 无限试探管理凭据且**整段零访问日志**；authMiddleware 本身无尝试限流（见 APPWEB-16）。
- 可达路径与消费方：`router.Use(app.silentLoggerMiddleware())` 全站生效（`server.go:134`），不区分端点；`/api/config`、`/api/groups` 等全部受影响。消费方是管理员事后用 `/api/logs` 取证，攻击流量直接缺席。
- 触发条件：持有合法订阅 token（任意订阅使用者）+ 能访问服务端口。
- 建议修法：静默只允许作用于 `/group/*` 路径（内部自拉的实际端点）；且「有效凭据」只认头凭据（X-API-Key/Bearer），不认 query 的 `?token=`（query 里两个参数同时出现正是可利用组合）。最低限度先把静默范围收窄到组端点。
- 置信度：高（代码路径确定可达，any-match 与全站适用均有行号证据）。

## APPWEB-2 [P2 · 潜伏] proxy/check 与 check-github 的内网拦截是「检查时 DNS 解析」判据，拨号时不复核，存在 rebinding/重定向 SSRF 探测面

- 位置：`app/server.go:1464-1501`（`proxyCheckHandler`/`rejectLocalTarget`）、`app/server.go:1560-1579`（`checkGhProxyHandler`）；消费方 `utils/proxy.go` 的 `isSysProxyAvailable`（约 :560）、`checkGhProxyAvailable`（约 :484）
- 证据：
  - `rejectLocalTarget` 调 `utils.IsLocalURL(host)`，其域名分支用 `LookupIPAddr` 在**检查时刻**解析并判私网（`utils/proxy.go:75ff`）。随后 `CheckProxy`/`FindBestGhProxy` 另起 `http.Transport` 拨号目标主机名，**没有 dial-time 的 guardDialer 复核**（全仓 rebinding 安全的守卫在 `proxy/fetch.go` 的拉取链，本两条探测链未接入）。
  - `checkGhProxyAvailable` 的 client 未设置 `CheckRedirect`，默认跟随至多 10 次重定向；重定向目标不经任何本地检查（Go 只剥跨域 Authorization 头，GET 本身照常发出）。
  - 两端点均在 `/api` 组、认 api-key。注释（`server.go:1460-1463`）仍按「api-key 明文在订阅产物里、人人持有」论证必要性——该前提已随 §38 订阅/管理凭据拆分失效（订阅产物只含 subscription-key），但端点按低信任面设计的纵深价值仍成立，且这正是 §30 修 proxy/check 时的定位。
- 可达路径与消费方：持 api-key 者 POST `/api/proxy/check {"proxy":"http://attacker-domain:port"}`，域名 TTL=0、首次解析返回公网 IP 通过检查、拨号时返回内网 IP（如 `192.168.x.x`、`169.254.169.254`），响应只回 OK/延迟/错误二值，错误与超时差异构成内网端口存活探测面；check-github 同理（含重定向直达）。
- 触发条件：持有 api-key（脚本凭据，历史上被当作半公开凭据分发）+ 控制一个可改 DNS 应答的域名（或可控的公网代理做 302）。
- 建议修法：两条探测链的 Transport 挂与拉取链同一 `guardDialer`（连接时拿已解析 IP 判定），或在 `CheckRedirect` 里对每个跳转目标重跑 `rejectLocalTarget` 并限 3 次。修在拨号层，不要在检查层加更多解析。
- 置信度：中高（check 时解析、拨号不复核为代码事实；rebinding 需攻击者控 DNS，属标准利用条件）。

## APPWEB-3 [P2 · 真缺陷] 加密分享全局密码无强度下限且按 60 次/分钟/IP 固定窗口可续杯猜解；分享页另有无限量码有效性探测口

- 位置：`app/share_utils.go:254,324`（两处 `allowRequest(..., "sub-verify")`）、`app/share_handler.go:59,104-139`（固定窗口 60/min）；密码字段 `config/config.go:247`（`share-password` 无长度/强度校验，`app` 内 grep 无任何写入侧校验点）
- 证据：
  - 限流是固定分钟窗口：窗口过期原地重置计数（`share_handler.go:116-119`），不存在累计封禁或退避，单 IP 可 60/min 永久持续猜解（≈3600/小时、6 万/天）；分布式来源按 IP 独立计数，无总量闸。
  - `share-password` 在配置保存（`updateConfig` 五道闸）、启动凭据流程里均无最短长度要求，运维可设 4 位数字口令，60/min 下数天可穷举。
  - 附带：`GET /share/:code` 页路由（`share_handler.go:633-689`）无任何限流，回 200/403 直接区分码是否存在且启用；文件路由的限流又在「路径码与 ?code= 一致」之后才执行（`:698` 先于 `:705`），猜码本身不受该桶约束。12 字符 base62 码空间（62^12）使纯猜测不可行，故此点单独不升级，仅记录探测口。
- 可达路径与消费方：匿名 POST `/sub/verify` 或 GET `/sub/<猜测>/...`（`share_utils.go:237,296`），两入口共用同一桶（已做对，注释 :321-322），但桶参数本身太宽松；成功后种 `scp_sub_share` Cookie 并可读 `output/sub/` 下全部文件。
- 触发条件：匿名可达 + 分享密码较弱（无下限保证）。
- 建议修法：sub-verify 桶单独收紧（如 5/min 且复用 login_throttle 的失败窗口+冷却语义）；`share-password` 在 `updateConfig` 校验与启动时给出最短长度（建议 ≥12）或至少 Warn，与管理密码口径对齐。
- 置信度：高（无校验点与固定窗口均为代码事实）。

## APPWEB-4 [P2 · 潜伏] 未配 public-url 时 canonical 基址无条件采信 X-Forwarded-Host/Proto 与 Host，mihomo 产物里的订阅 token 可被注入到任意主机名

- 位置：`app/gateway.go:254-272`（`GetCanonicalBaseURL`）、`app/gateway.go:201-207`（`renderMihomoForClient` 注入点）、`app/export_api.go:22-27`（`exportBaseURL` 同源）
- 证据：`public-url` 为空时，`proto` 由可伪造的 `X-Forwarded-Proto` 决定，`host` 优先取可伪造的 `X-Forwarded-Host`、其次 `Host` 头；随后 `rewriteOwnProviderTokens(content, baseURL+"/group/", token)` 把**当前订阅凭据**写进指向该基址的 provider 行（`gateway.go:206-207`）。代码注释 `gateway.go:258-260` 自认此为 appweb-12「fix-later，部署前提」：直连/自有反代部署下客户端可伪造 Host 污染拼出的订阅直链。
- 可达路径与消费方：持订阅 token 者请求 `GET /group/<g>/mihomo.yaml` 时带 `X-Forwarded-Host: evil.example`，返回的配置中本组 provider 直链变成 `https://evil.example/group/<g>/all.yaml?token=<订阅凭据>`；`/api/export` 附件下载与 preview 渲染共用同一出口（`export_api.go:113-116`、`group_preview_api.go:94`）。若该份被污染配置被他人导入客户端，token 随客户端拉取发往攻击者域名。
- 触发条件：`public-url` 留空（部署形态）+ 攻击者能让受害者以其伪造头取回并采用该份配置（自伤为主，直接危害有限；但同一分支也决定导出链接与 preview 字节）。
- 建议修法：XFF/XFH 只在来源命中 `trusted-proxy-ips`（或既有回环回源判据）时采信，与 `getClientIP` 同口径；直连来源一律用 `Host` 并在无 public-url 时对 host 做字符集校验。
- 置信度：中高（代码事实确定；实际利用依赖部署形态与配置传播链）。

## APPWEB-5 [P2 · 潜伏] provider token 注入以「行内含 marker」定位、却给行内**第一个** URL 注入，自定义模板下可能把订阅凭据写进第三方 URL

- 位置：`app/gateway.go:220-248`（`rewriteOwnProviderTokens`）、`app/gateway.go:190`（`providerURLPattern`）
- 证据：逐行处理时只判 `strings.Contains(line, marker)`（:223），取 URL 用 `FindStringSubmatch` 取行内**第一个** `https?://...`（:226），并不校验该 URL 本身以 marker 开头。行内若先出现第三方 URL、marker 仅出现在其后（如注释、或第三方 URL 的查询参数里嵌套了本组路径），就会对第三方 URL 执行 `q.Set("token", token)`（:246）并回写该行——订阅凭据随该行外发给第三方 provider 域名。
- 可达路径与消费方：盘上 `mihomo.yaml` 出自 custom 预设/用户放入 `output/` 的 126 模板（`share_handler.go:446-455` 注释自认此来源不受控）。触发行形如 `url: https://third.example/feed?next=<marker...>` 或行尾注释含本组直链的第三方 provider 行。正常内置预设行只有一条本组 URL，不触发。
- 触发条件：自定义模板含上述行形态 + 客户端实际拉取该第三方 provider。
- 建议修法：注入前断言 `strings.HasPrefix(rawURL, marker)`（或解析后比对 scheme+host+path 前缀），不满足就保留原行；与注释「不会误伤第三方 URL」（:217-218）声称的保证对齐——现实现并未兑现该断言。
- 置信度：中（逻辑缺口为代码事实；触发依赖不受控模板文件，内置模板不中招）。

## APPWEB-6 [P3 · 潜伏] 会话型写接口无 Origin/Referer 校验，CSRF 防线只剩 SameSite=Lax；同站子域可发 text/plain 简单请求

- 位置：`app/server.go:719-766`（`authMiddleware` 认 Cookie 的分支）、`app/auth_api.go:251,337`（setup/change-password 仅验会话）、`registerAuthRoutes`（`server.go:1970-1980`）
- 证据：所有状态变更 POST（`/api/config`、`/api/groups`、`/api/auth/setup`、`change-password`、分享管理等）对会话凭据不校验 `Origin`/`Referer`，仅靠 Cookie 的 `SameSite=Lax`（`auth_api.go:225`）。Lax 能挡跨站 POST 携带 Cookie，但**同站**（部署域名的任意子域）请求仍带 Cookie；且 gin 的 `ShouldBindJSON` 不要求 `Content-Type: application/json`，攻击者子域可用 `text/plain` 简单请求（无预检）伪造 JSON 体。api-key 头路径不受影响（自定义头触发预检且无 CORS 放行）。
- 可达路径与消费方：管理员浏览器访问恶意同站子域页面 → 表单 POST → 浏览器带 `scp_session` → `authMiddleware` 凭 Cookie 放行 → 改配置/改密（改密另需旧密码，配置写入不需要）。
- 触发条件：存在攻击者可控的同站子域（接管子域、子域应用漏洞等），非默认部署形态。
- 建议修法：会话认证的 POST 中间件统一校验 `Origin`（有则必须同源，无 Origin 且有 Cookie 时拒绝或要求自定义头）；成本低且不影响脚本（脚本走 api-key 头）。
- 置信度：中（依赖同站子域这个前提；跨站主场景已被 Lax 覆盖，故 P3）。

## APPWEB-7 [P3 · 潜伏] 全部文件出口的路径穿越校验均为词法判定，无符号链接解析；share 出口另有一处已知脆弱的 HasPrefix 判据

- 位置：`app/gateway.go:155-163`、`app/share_utils.go:400-410,449-456`、`app/share_handler.go:427-432`、`app/export_api.go:96`；全仓 `app/` 内 `EvalSymlinks` 零命中
- 证据：四处均以 `filepath.Join`+`filepath.Rel`（词法）判界，`os.Stat`/`c.File`/`os.ReadFile` 跟随符号链接。若 `output/groups/<g>/all.yaml` 本身（或其所在子目录）是符号链接，词法校验通过后实际读出链接目标（可指向 `config/` 下文件等组目录外路径）。`share_handler.go:429` 还残留 `strings.HasPrefix(absPath, groupDir)` 前缀判定——当前因 `fileName` 必过白名单（:395）而不可利用，但与同仓其余三处（`filepath.Rel`）口径不一致，是注释里明确点名过的反模式（`share_utils.go:401-404`）。
- 可达路径与消费方：订阅 token 经 `/group/<g>/all.yaml`、分享码经 `/share/<code>/all.yaml`、管理员经 `/api/export/...`。创建符号链接需要对 `output/` 的写原语（本地账号、被攻陷的其他本地进程、共享挂载卷），故定潜伏。
- 触发条件：输出目录内存在指向界外的符号链接，攻击者掌握对应出口凭据。
- 建议修法：读文件前对目标做 `EvalSymlinks` 后再 Rel 判界（或拒绝符号链接文件）；`share_handler.go:429` 同步换成 Rel 判据，与另三处统一。
- 置信度：中（词法校验无链接解析为代码事实；利用前提是本地写原语）。

## APPWEB-8 [P3 · 潜伏] `RegisterGroupRoutes` 对 nil 鉴权中间件 fail-open

- 位置：`app/gateway.go:115-119`；唯一生产调用点在 `app/server.go:203`（传 `UnifiedAuthMiddleware()`，正确）
- 证据：`if authMiddleware != nil { groupRoute.Use(...) }`——传入 nil 时 `/group/:name/*filepath` 整组**无鉴权**注册且无任何告警。当前调用点无误，但该签名把「漏传鉴权」变成沉默全开，与本仓其余入口「未配置即 503 失败关闭」（`gateway.go:72-77`）的口径相反。
- 可达路径与消费方：未来新增调用点/测试装配误传 nil → 订阅端点匿名开放（含 mihomo 动态注入订阅凭据，注入本身取 `SubscriptionToken()` 不依赖请求凭据，见 `gateway.go:206`，即绕过后仍会下发有效 token 的直链）。
- 触发条件：代码变动引入 nil 调用，现行生产路径不触发。
- 建议修法：参数删除（函数内部固定 `UnifiedAuthMiddleware()`），或 nil 时直接以 503 中间件拒绝并 panic 以暴露误配。
- 置信度：高（代码事实是 fail-open；定 P3 因当前调用点正确）。

## APPWEB-9 [P3 · 潜伏] 加密分享目录与公开分享目录无文件白名单，与其余出口的白名单原则不一致

- 位置：`app/share_utils.go:296-424`（`handleEncryptedShare`，:392 列表页经 `readDirFiles` 列**全部**文件，:400-424 任意子路径直接回文件）、`app/share_utils.go:429-470`（`handleFileShare` 公开 `/more/*` 同样任意文件/子目录）
- 证据：`/group`（`gateway.go:32-46`）、分享码出口（`share_handler.go:46-56,395`）、导出（`export_api.go:60-69`）三处都有文件名白名单且明确拒绝 `history.yaml`；唯独 `/sub/`（凭全局分享密码）与 `/more/`（完全公开）两个历史目录只做穿越校验。往 `output/sub/` 或 `output/more/` 里放入的文件（运维为「分享目录」语义手工放置）不经任何类型筛查，包括 `.html`（虽有 `text/plain`+`nosniff` 兜底不执行）、备份文件、误放产物等。`/more/` 更是零鉴权。
- 可达路径与消费方：知道全局分享密码者（含链接被转手者）枚举并下载 `output/sub/**`；任何人枚举 `/more/**` 的猜测文件名。
- 触发条件：运维向两目录放入敏感或非预期文件（设计上即「放什么分享什么」，故定潜伏而非真缺陷）；严重性在于与本仓「每个对外出口守白名单」的成文原则不一致，易被误放文件击穿。
- 建议修法：两目录补与 `shareAllowedFiles` 同口径的扩展名/文件名白名单（或至少拒绝 `history.yaml`、`nodes-view.json`、隐藏文件）；列表页 `readDirFiles` 同步过滤。
- 置信度：中高（无白名单为代码事实；触发取决于运维放置行为）。

## APPWEB-10 [P3 · 风格] 错误响应回显原文不一致：多处把 `err.Error()` 与用户 URL 原样进 JSON，只有 preview 做了脱敏

- 位置（节选）：`app/server.go:817`（读配置失败拼 `err.Error()`，且无分隔符）、`:1030`（`updateConfig` 拒绝原因含原始订阅 URL 全文）、`:1064-1072`、`:1469,1567`（proxy 两端点回解析错误原文）、`:1669,1711-1712`（`saveGroupsHandler` 拒绝时原样回显用户提交的 URL，含其 query 中的 token）、`:1821`；`app/shares_api.go:123,153,172,204`；对照正确范式 `app/group_preview_api.go:19-35,50,57,87`（`redactPreviewURL`/`redactPreviewErrText`）
- 证据：这些端点均在鉴权组内（会话或 api-key），回显对象多为调用者自己的输入或本机错误（文件路径、解析细节），不构成未授权泄漏面；但口径分裂使「URL 含 token 时完整进响应体/日志」在多条路径成立（保存口径的拒绝信息尤其直接），且与 preview 已落地的脱敏范式不一致。
- 可达路径与消费方：持凭据调用方自身、以及会把错误响应贴进 issue/聊天转述的排障链路。
- 触发条件：请求本身非法/坏在解析步；能拿到更完整的本地路径与原文 URL。
- 建议修法：抽 `redactErrText` 共用（现 preview 的实现可上提），`saveGroupsHandler`/`updateConfig` 的 URL 回显走 `redactPreviewURL` 等价物；纯内部错误（读盘/写盘）只回通用文案 + 服务端日志留原文。
- 置信度：高（多处字面回显为代码事实）；影响限于鉴权后，故 P3。

## APPWEB-11 [P3 · 潜伏] 敏感配置键脱敏靠人工维护清单，历史已漏登多次，仍无防漂移测试

- 位置：`app/server.go:852-863`（`sensitiveConfigKeys`）、`:872-888`（`redactConfigSecrets`）；注释自认此前漏登 `s3-access-id`、`worker-token`、`mihomo-api-secret`、4 个 ISP key
- 证据：清单靠注释提醒人工同步（:847「必须与 config yaml 标签逐字一致」），无测试断言「config 中所有含 password/token/secret/key 的字段必在清单内」。任何新凭据字段漏登即以明文经 `GET /api/config` 下发（`server.go:825-827`）给全部 api-key/会话持有者，且前端保存还原链路（:906-937）同样依赖该清单。
- 可达路径与消费方：`GET /api/config`（`authMiddleware` 组）；泄漏对象为配置中任意后来新增的凭据字段。
- 触发条件：未来新增凭据类配置项而忘记登记（历史上注释自列至少 7 个键属事后补登）。
- 建议修法：加一条反射测试——枚举 `config.Config`/`GroupConfig` 的 yaml 标签，含 `password|token|secret|access|api-key` 者必须出现在 `sensitiveConfigKeys` 或显式豁免名单；这正是为该注释里的反复事故补的机械闸门。
- 置信度：中高（清单手工维护为代码事实；本轮所列键判断齐全，问题在未来漂移）。

## APPWEB-12 [P3 · 真缺陷，低影响] 访问日志行未净化 URL 路径中的换行，可伪造日志行

- 位置：`app/server.go:409-424`（`formatAccessLog`，:421-423 以 `%s` 原样拼 `path`）
- 证据：`redactAccessLogPath` 只替换 `/share/`、`/sub/` 首段，`formatAccessLog` 对 `URL.Path`（gin 已做百分号解码路径）不做控制字符净化。请求 `/%0a[GIN]%20...` 之类路径时，解码出的 `\n` 进入日志行，可注入伪造条目、截断真实条目，影响管理员用 `/api/logs` 的取证可信度。query 参数里的 token 等敏感键确已打码（:411-419），此点仅路径段。
- 可达路径与消费方：匿名任意请求；消费方 `/api/logs` 阅读者。
- 触发条件：匿名可达，无需凭据。
- 建议修法：路径写入日志前将 `\r`/`\n` 及其他控制字符替换为 `\xNN` 或 `?`（可复用 `strconv.QuoteToASCII` 的思路）。
- 置信度：高（拼接方式为代码事实；影响止于日志完整性，故 P3）。

## APPWEB-13 [P3 · 潜伏] 多处对 `config.GlobalConfig` 裸解引用，测试/早期/异常装配下 panic（gin Recovery 兜 500）

- 位置（节选）：`app/server.go:1287`（`getNodesView` 合并遍历 `config.GlobalConfig.Groups`）、`app/server.go:1585-1586`（`getGroupsHandler`）、`app/gateway.go:270`（nil 时 `PublicURL` 已判空、兜底行却直读 `GlobalConfig.ListenPort`）、`app/sub_info.go:154,160`、`app/shares_api.go:60,82,98`、`app/share_handler.go:588`（分享页文件条目取 `PublicURL`）、`app/group_preview_api.go:71`（`*config.GlobalConfig`）
- 证据：生产路径在 Initialize 加载配置后才监听（`server.go:157-203` 装配顺序），正常请求不触发；但 `buildRouterForTest`（:2030-2034）及任何局部装配、配置重载窗口之外构造 `App` 直挂 handler 的场景下均可空指针。部分位置已有 nil 守卫（如 `handleExportLinks:37`）证明口径未统一。
- 建议修法：在各 handler 入口统一 `if config.GlobalConfig == nil → 503`（或提供 `cfg()` 助手返回只读快照），与 `handleExportLinks` 对齐。
- 置信度：中（代码事实确凿；可达限于非生产装配与测试，故 P3）。

## APPWEB-14 [P3 · 真缺陷，低影响] saveGroups 校验用修剪后组名、落盘却用未修剪原值

- 位置：`app/server.go:1683-1696`（循环内 `trimmed := strings.TrimSpace(g.Name)` 仅用于校验与查重，`g` 为 range 值拷贝且从不写回 `req.Groups[i].Name`）；`app/server.go:1813-1818`（分享联动却用 TrimSpace 后的名字取集）
- 证据：提交组名 `" mtf "` 可通过字符集校验（修剪后合法），但 `marshalGroupsBlock(req.Groups)` 按原值落盘，磁盘上的组名含空格：后续 `/group/<name>` 路由（按模式匹配原始名）、产物目录名、分享同步（用修剪集）三处口径互相错位，表现为「保存成功但链接 403、默认分享挂错名」。管理员自伤类功能缺陷，非安全问题。
- 建议修法：循环内写回 `req.Groups[i].Name = trimmed`（与 toggle 的精确名匹配 `server.go:1875` 一并考虑：toggle 入参亦建议先 TrimSpace 再比）。
- 置信度：高（值拷贝未写回为代码事实）。

## APPWEB-15 [P3 · 潜伏] `/sub-info` 匿名暴露运行元信息且归零窗口每次请求整报告读盘解析；分享文件响应亦携带同一信息头

- 位置：`app/sub_info.go:34-46`（无鉴权注册）、`:58-70`（计数器归零或结束时间零值时走 `loadReportFallback`）、`:202-224`（每次完整读+解析 `subs-analysis.yaml`）；`app/share_utils.go:145-155`（`serveFileNoCache` 每个加密/公开分享文件都附 `subscription-userinfo` 头）
- 证据：匿名 GET `/sub-info` 即得流量总量、上次检测时间、下次重置时间（运营元信息）；重启后与结束时间为空期间，**每次**请求都读盘解析整份分析报告且无缓存/并发合并/限流，匿名循环请求即放大为持续读 IO（报告文件大小有限，故只定 P3）。信息本身对「客户端要显示订阅信息」是设计需要，但应收在带凭据的订阅响应上而非独立匿名端点。
- 可达路径与消费方：匿名直达；`/sub`、`/more` 文件响应头同源。
- 触发条件：匿名可达即可触发读盘放大（需计数字段为零的窗口）；元信息泄漏无条件成立。
- 建议修法：报告兜底读取加 30~60s TTL 缓存（或只在计数归零时读一次并复用快照）；`handleSubscriptionInfo` 补 `Cache-Control: no-store`；长期可考虑把信息头只发在需凭据的出口。
- 置信度：中高（读盘路径与匿名注册为代码事实；放大程度受报告文件大小约束）。

## APPWEB-16 [P3 · 潜伏] 凭据卫生三项：初始用户名仅 16 位熵、管理员密码下限仅 8 位、管理凭据的在线猜测无任何尝试节流

- 位置：`app/auth.go:154-160`（`randomUsername` 只取 2 随机字节）、`app/auth.go:359-376`（`MinPasswordLength = 8` 且再无复杂度要求）、`app/server.go:719-766`（`authMiddleware` 对 api-key 失败无计数/退避；`app/gateway.go:63-107` 订阅端逐次比对同样无限流）
- 证据：初始用户名 `user-XXXX`（65536 空间）等于可枚举——所幸认证状态接口把用户名下发放在验会话之后（`auth_api.go:199-203`）、登录失败统一文案+虚拟 bcrypt（`auth_api.go:66-70`），故用户名保密不是真实防线，密码 16 位随机字母数字才是；风险在运维误把用户名当秘密。管理密码只要 8 位（可全数字）且 bcrypt cost 12 只防离线成本。api-key 自动生成为 10 位字母数字（约 59 bit，`utils.GenerateRandomString(10)`，调用见 `server.go:300`）、订阅凭据 16 位（约 95 bit，`server.go:325`），两者在线均无失败计数：59 bit 在线爆破仍不可行，但缺少纵深退避，且与 APPWEB-1 叠加后猜测过程对管理员完全不可见。
- 可达路径与消费方：匿名对 `/api/*` 试 X-API-Key/Bearer，对 `/group/*` 试 token；`auth.json` 被读（0600 文件）时走离线字典，8 位下限放大该路径。
- 触发条件：匿名可达（猜测无节流）；离线场景需先拿到 `auth.json` 或 `config.yaml`。
- 建议修法：`authMiddleware` 与 `UnifiedAuthMiddleware` 对失败尝试按 `getClientIP` 做与登录同款的失败窗口（或全局慢响应）；`MinPasswordLength` 提到 12 并在启动向导提示；初始用户名熵提到 4 字节。优先级低，做最低成本项（失败节流）即可。
- 置信度：中（数值与无节流为代码事实；实际可利用性受键长保护，故 P3）。

## APPWEB-17 [P3 · 风格] 死常量与日志掩码尺度

- 位置：`app/server.go:52-55`（`defaultAPIKeyLiteral = "wenxi-admin"`，全仓 grep 无任何消费点，唯一引用是定义本身）、`app/server.go:831-842`（`maskSecret` 对 >12 字符密钥保留首尾各 2 位）
- 证据：死常量保留了一个历史默认凭据字面量在源码里，只增加读者误判成本，应删（grep 已证明当前无消费）。订阅凭据（16 字符）在启动日志中经 `maskSecret` 显示为「前2+***+后2」，日志本身由更高权限凭据保护（`/api/logs`），4/16 字符已知不改变可行性，仅密码学卫生上对 ≤20 字符做全掩更稳。
- 建议修法：删 `defaultAPIKeyLiteral`；`maskSecret` 阈值从 12 提到 20（自动生成的两把凭据皆 ≤16，全掩）。
- 置信度：高（grep 零消费为事实）；纯风格，不单独排期。

## APPWEB-18 [P3 · 潜伏，数据正确性] 脱敏还原按「出现顺序成对」对齐，用户删增敏感条目时错位静默改写

- 位置：`app/server.go:906-937`（`restoreRedactedSecrets`）、`:940-959`（`collectScalarValues`）
- 证据：现实现已修掉原「只取首值套所有占位符」的坑，改为磁盘值与提交值按序配对；但配对键是**顺序**而非身份：同一敏感键出现多次（典型：多组各自 `share-password`）且用户在前端删掉/新增其一后，其余条目的占位符被依次错配恢复为邻条的真实值，UI 仍显示保存成功。结果是数据被静默改写（凭据类错误很难自查），需多组同名敏感键 + 增删条目才触发，故定 P3 潜伏。
- 建议修法：按块/组定位敏感键（组级键带组名上下文配对），或在数量不一致时对多出的占位符显式拒绝并点名条目——现 `:928-930` 对「磁盘值不够」已留占位符等预检拒绝，可把「数量相等但顺序来源不明」也做成显式失败。
- 置信度：中（配对机制为代码事实；触发需特定增删操作）。

## APPWEB-19 [P3 · 潜伏] ShareStore 全局单例懒加载无同步，并发首调存在双实例化竞态窗口

- 位置：`app/share_store.go:81-89`（`shareStore` 包级变量 + 无锁判空赋值）
- 证据：`GetShareStore()` 非 `sync.Once`/非原子。生产启动路径 `app/app.go:203` 与 `:295,846`（Flush 定时/退出）、路由 handler 均可先调；若在单例尚未由启动路径建立前两个 goroutine 并发首调，可各 `NewShareStore()` 一份、后写者覆盖全局指针，先行者捕获的旧实例上的新建分享只落盘（`share_store.go:596ff` 的 save 按各自实例的 map 写同一文件）出现丢更新。正常装配顺序下实例在对外监听前已建立，窗口极小，故 P3。
- 建议修法：`sync.Once` 或 `atomic.Pointer[ShareStore]`；同时 `NewShareStore` 已有锁内语义，改动是局部的。
- 置信度：中（代码事实确凿；可达窗口取决于启动时序）。

---

## 已核实无问题 / 刻意设计（避免后续重复上报）

1. **订阅凭据与管理凭据已真正分离**：`SubscriptionToken()` 不再回退 api-key、留空 503 失败关闭、启动自动生成并落盘、`authMiddleware` 显式拒订阅钥、产物写入侧不含 token 且网关下载期以 `SubscriptionToken()` 注入（`gateway.go:63-107,201-248`、`server.go:275-330,748-762`）。历史「拿订阅链接 = 管理员钥匙」链条本轮未复现。
2. **`?api_key=` 查询别名保留**属 §31.5 刻意决定（兼容脚本），访问日志对其打码（`server.go:406,431-445`）。
3. **组名字符集 + Windows 保留名**多处一致（`gateway.go:124`、`server.go:1646-1657`、`shares_api.go:260`），组文件白名单（`gateway.go:32-46`）、分享白名单（`share_handler.go:46-56`）、导出白名单（`export_api.go:60-69`）三出口均显式拒绝 `history.yaml`/`nodes-view.json`。
4. **登录限流**：`login_throttle.go` 的 allow 先于 bcrypt、pending 预占防并发绕过、表满失败关闭、gc 不整体重置，复核无误伤；`handleLogin`/`handleChangePassword` 均以 `getClientIP` 为源（无 `c.ClientIP()` 残留）。
5. **XFF 判据**：`resolveClientIP`（`share_handler.go:177-197`）直连忽略 XFF、仅可信代理/回环采信且从右跳可信 hop，方向正确；残留回环采信是隧道部署前提（代码已以 appweb-5 标注 fix-later）——本轮仅提示其安全边界见 APPWEB-4 的同类问题。
6. **登出/改密/初始化的状态机**：登出先验会话才轮换密钥（`auth_api.go:121-177`），setup 锁内复检 `Initialized`（:295-304），change-password 锁内验旧密码并复用登录节流（:365-418），并发丢更新已用「副本构造→落盘→整替」规避。
7. **登录回跳防开放重定向在前端兑现**：`pageAuthMiddleware` 只拼站内路径（`server.go:627-635`），前端 `safeRedirect` 再校验同源（`LoginPage.tsx:21-33`）。
8. **preview 链路的 SSRF/脱敏**：远端复用 `FetchSubsDataWithProxy` 策略链（guardDialer+重定向策略不变），响应 URL 经 `stripQuery`、错误经双层脱敏（`group_preview_api.go:19-35` + proxy 层 `redactErrURL`）。
9. **错误吞没复核**：`saveGroupsHandler`/`toggleGroupHandler`/`updateConfig` 均已显式回 500 且带阶段（`server.go:1776-1797,1909-1918`），无「静默假成功」残留；`getLogs` 读失败不再删日志文件（:1213-1228）。
10. **请求体上限覆盖面**：`/api` 组 4MB（`server.go:672,93-103`）、login 与 sess 组 1KB（`auth_api.go:43`、`server.go:1976`）、sub-verify 4KB（`share_utils.go:258`）、updateConfig 1MB（`server.go:973`）；`/api/groups/preview` 单独小分组同等两件套补齐（:704-708）。
11. **静默日志属性能取舍**：订阅端请求仍进访问日志、仅内部自拉静默这一取舍（`server.go:383-385` 注释）本身合理；问题仅在 APPWEB-1 的凭据判据过宽。
12. **HTTP 服务器基础超时**（ReadHeader 10s/Read 60s/Idle 90s/MaxHeaderBytes 1MB）与全站 CSP/frame/nosniff 头（`server.go:137-143,226-229`）在位；无 WriteTimeout 是已论证取舍（长响应下载）。

## 范围内未发现的问题点（抽查声明）

- 未发现硬编码真实凭据（`defaultAPIKeyLiteral` 已计为 APPWEB-17 风格项，其值在全仓无消费点）。
- 未发现 token 校验中的普通字符串相等比较（`gateway.go:92`、`server.go:742-743` 均 `subtle.ConstantTimeCompare`；`equalConstantTime` 同）。
- 未发现直接以 `os.WriteFile` 写凭据文件的残留（`auth.json`、初始密码文件、shares 之上均走原子写）。
- `triggerGroupCheckHandler`（`app/group_check_api.go`，属本轮追踪的消费方）的 checking 竞态由 `triggerGroupCheck` 的 CAS 兜底（`app/app.go:572-576`），handler 可能先回 200 后由 CAS 拒绝而静默不启：仅语义小瑕，未单列编号。

---
（本报告只写入本文件，未改任何源码，未 commit。）

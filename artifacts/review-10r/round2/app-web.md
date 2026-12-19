# R2 对抗复核 · app-web（网络层）

- 复核人：r2-app-web（只审不修，证伪优先）
- 对象：`artifacts/review-10r/round1/app-web.md` 全部 19 条（P2×5、P3×14）
- 方法：逐条回当前工作区原文核证据真实性、`grep` 消费方/可达路径、触发可构造性、严重度
- 统计：confirmed 14（APPWEB-1、3、6–17）· downgrade 4（APPWEB-2、4、5、19）· refuted 1（APPWEB-18）· upgrade 0 · **P1：0 条**

---

## P2 五条（重点）

### APPWEB-1 [原 P2] 静默日志试探凭据 — verdict=confirmed（维持 P2）

- 证据真实：`app/server.go:134` 全站 `router.Use(silentLoggerMiddleware())`；`app/server.go:386-392` 命中 `marked && hasValidInternalCredential` 即 `c.Next(); return` 跳过日志；`app/server.go:466-482` 三候选（`X-API-Key`/Bearer/`?token=`）any-match（:476-480），期望值=`config.SubscriptionToken()`（`config/group.go:63-68`，仅 subscription-key、永不回退 api-key）。
- 路径可构造：`GET /api/x?token=<订阅凭据>&from_subs_check_pro=true` + 头 `X-API-Key: <猜测>`。静默中间件先于组鉴权执行；`authMiddleware`（`app/server.go:719-766`，:742-746 只认头里的 api-key、拒绝订阅钥）对猜测失败无任何计数/退避/日志（日志已被静默吞掉），`?token=` 不被管理端接受、恰好只供静默判据用完即弃。内部自拉同款组合存在（`proxy/fetch.go:1004-1012` 注入 `X-API-Key: SubscriptionToken()` + `X-From-Subs-Check-pro` 头）。
- 保留 P2 的限定：订阅凭据按设计分发给每个订阅使用者，前置条件≈无门槛；后果是审计链整段缺席 + 可静默在线猜测。自动生成 api-key 为 10 位字母数字（≈59 bit），纯在线爆破成功率仍可忽略——缺陷本质是「取证盲区」，不是鉴权绕过；若管理员自设弱 api-key 则盲区直接变成功路径。维持 P2，不升级（无绕过、无数据泄漏本身）。

### APPWEB-2 [原 P2] proxy/check、check-github 检查时解析/拨号不复核 — verdict=downgrade（P2→P3）

- 机制真实：`app/server.go:1485-1501` `rejectLocalTarget` 调 `utils.IsLocalURL`，其域名分支检查时刻 `LookupIPAddr`（`utils/proxy.go:102-109`）；拨号侧 `utils/proxy.go:566-575`（`isSysProxyAvailable` 的 Transport 无 DialContext 守卫、Client 无 `CheckRedirect`）、`utils/proxy.go:501-507`（`checkGhProxyAvailable` 同样无守卫/无重定向限制），与拉取链 `guardDialer` 未接线。
- 降级理由（可达性/后果链）：① 两端点在 `/api` 组（`app/server.go:671,685-686`），须会话或 **api-key**（`app/server.go:742-746`），§38 后订阅钥被显式拒绝——R1 自认旧注释前提（api-key 明文在产物里）已失效，攻击者须先持有管理凭据，此时内网探测只是管理员已有全权之上的边际增益；② 可观测面被收窄：`checkGhProxyAvailable` 须 200+≥50KB+sha256 命中（`utils/proxy.go:529-550`）才回真，重定向到内网服务几乎必然假，失败诸分支对调用方同形（仅 bool+耗时），非通用端口扫描 oracle；`CheckProxy` 回显亦只有 OK/延迟/通用错误（`utils/proxy.go:702-711`）。rebinding 需攻击者控 DNS 且 TTL=0。机制成立、纵深值得补，但够不上 P2 的「可达+实质后果」门槛 → P3 潜伏。

### APPWEB-3 [原 P2] 加密分享 60/min 固定窗口 + 密码无下限 — verdict=confirmed（维持 P2）

- 证据真实：`app/share_handler.go:59` `rateLimitPerMin=60`；`:104-139` 固定分钟窗口、`:116-119` 窗口过期原地重置、无累计封禁；两入口共用桶 `app/share_utils.go:254`（POST /sub/verify）、`:324`（URL 直带码），匿名可达。`share-password` 仅字段定义（`config/config.go:247`），`app/` 内 grep 无长度/强度校验（`updateConfig` 五道闸 `app/server.go:1026-1045` 只验 URL/本地内容/预设）。
- 附带点亦成立：`GET /share/:code` 页路由无任何限流（`app/share_handler.go:633-689`）直接区分码有效/无效；文件路由限流在码一致校验之后（`:698` 先于 `:705`）。12 字符码空间使纯猜测不可行，单列不升格——与 R1 定性一致。
- 触发：匿名 + 密码未开启时功能关闭（`app/share_utils.go:239-242`），开启后 3600/小时/IP 永久续杯猜解、分布式按 IP 各自计数；密码可为 4 位数字（无下限保证），成功即读 `output/sub/` 全部。对比管理登录 5 次失败+冷却（同仓既有口径），此桶明显宽松。维持 P2。

### APPWEB-4 [原 P2] 未配 public-url 时 XFH/XFP 污染订阅 token 目标主机 — verdict=downgrade（P2→P3）

- 代码事实成立：`app/gateway.go:254-272` public-url 为空时 proto 取 `X-Forwarded-Proto`（:262）、host 取 `X-Forwarded-Host` 优先（:265-268），无可信代理判定、无字符集校验；`app/gateway.go:201-207` 据此把当前订阅凭据注入 provider 行；同源出口 `app/export_api.go:22-27`、`app/group_preview_api.go:94`。注释 `app/gateway.go:258-260` 自认 fix-later 部署前提。
- 降级理由：触发须先过 `/group` 订阅鉴权（`app/gateway.go:71-92` 只认订阅钥）——能带伪造头取回污染配置的正是凭据持有者本人；污染配置要害需第二步「他人导入该份文件」，客户端自身拉取不会带攻击者可控的伪造头（头由客户端发）。即自伤为主、传播靠交文件，R1 亦自认此点。机制与出口同源性真实，但直接危害链断在「受害采用」一步；且现网隧道形态配 public-url 时不走此分支（`app/gateway.go:255-257`）。P2→P3 潜伏。

### APPWEB-5 [原 P2] token 注入取行内第一个 URL — verdict=downgrade（P2→P3）

- 逻辑缺口真实：`app/gateway.go:220-248` 只判行内含 marker（:223），URL 取行内第一个匹配（:226，`providerURLPattern` 在 :190），随后 `q.Set("token",…)`（:246）并回写（:248），全程无 `HasPrefix(rawURL, marker)` 断言；注释 :217-218「不会误伤第三方 URL」未被实现兑现。
- 降级理由（触发可构造性）：要求盘上 mihomo.yaml 存在「第三方 URL 在前、本组 marker 在后（含嵌进查询参数/尾随注释）」的行——正常内置预设行只有一条本组 URL 不触发（R1 自认），需 custom 预设/运维手工放入 `output/` 的不受控模板（来源不受控在 `app/share_handler.go:449-450` 有自认），且客户端须真实拉取该第三方 provider。凭据外泄对象仅低权限订阅钥、且外泄方向完全由模板文件决定者控制。属真实注入面但触发前提重 → P3 潜伏；修法（一行前缀断言）不变。

---

## P3 十四条

### APPWEB-6 CSRF 无 Origin 校验 — verdict=confirmed（P3）
`authMiddleware` 会话分支只验 Cookie（`app/server.go:721-728`），无 Origin/Referer 校验（app/ 内 Origin 命中仅 CORS 的 wails.localhost 判定，`app/server.go:529-546`）；Cookie `SameSite=Lax`（`app/auth_api.go:225`）挡跨站 POST、挡不住同站子域；setup/change-password 仅验会话（`app/auth_api.go:251,337`）。依赖可控同站子域前提，P3 恰当。confirmed。

### APPWEB-7 路径校验词法判定、无 EvalSymlinks — verdict=confirmed（P3 潜伏）
四处均 `Join+Rel` 词法判界（`app/gateway.go:155-163`、`app/share_utils.go:400-410,449-456`、`app/export_api.go:96`），`app/` 内 grep `EvalSymlinks` 零命中，Stat/File/ReadFile 跟随符号链接；`app/share_handler.go:429` 残留 `HasPrefix` 前缀判定（当前因白名单 :395 不可利用）。利用需对 `output/` 的本地写原语造链接。confirmed。

### APPWEB-8 RegisterGroupRoutes 对 nil 中间件 fail-open — verdict=confirmed（P3 潜伏）
`app/gateway.go:115-119` nil 时整组无鉴权注册且无告警；唯一生产调用点正确（`app/server.go:203` 传 `UnifiedAuthMiddleware()`），测试装配确有传 nil 者（`app/http_auth_share_regression_test.go:129`）。与同文件「未配置即 503」（`app/gateway.go:72-77`）口径相反。confirmed。

### APPWEB-9 /sub 与 /more 无文件白名单 — verdict=confirmed（P3 潜伏）
加密分享列表页经 `readDirFiles` 列全部文件（`app/share_utils.go:392`）、任意子路径直接回文件（`:400-424`）；公开 `/more/*` 同样任意文件（`:429-470`）。对照三出口均有白名单且拒 history.yaml（`app/gateway.go:32-46`、`app/share_handler.go:46-56,395`、`app/export_api.go:60-69`）。「放什么分享什么」是该两目录的既有语义，故潜伏而非真缺陷。confirmed。

### APPWEB-10 错误响应回显原文不一致 — verdict=confirmed（P3 风格）
多处字面回显属实：`app/server.go:817`（读配置拼 `err.Error()` 无分隔符）、`:1030`（拒绝原因含原始订阅 URL）、`:1469,1567` 两探测端点回解析错误、`:1669,:1711-1712,:1821` 保存链回显 URL 与错误原文；对照正范式 `app/group_preview_api.go:19-35,50,57,87`（`redactPreviewURL/ErrText`）。均在鉴权组内、无未授权面。confirmed。

### APPWEB-11 敏感键清单人工维护、无防漂移测试 — verdict=confirmed（P3 潜伏）
`app/server.go:852-863` 清单 + `:847-851` 注释自认此前漏登 s3-access-id/worker-token/mihomo-api-secret 与 4 个 ISP key；`sensitiveConfigKeys` 全仓仅定义与两处使用（`app/server.go:874,908`、`app/config_redact_list.go:13` 提及），无任何反射枚举测试锁漂移。本轮所列键判断齐全，问题在未来新增字段。confirmed。

### APPWEB-12 访问日志路径换行注入 — verdict=confirmed（P3 低影响）
`app/server.go:409-424` `formatAccessLog` 对 `URL.Path` 以 `%s` 原样拼接（:421-423），`redactAccessLogPath`（:438-460）只打码 /share/、/sub/ 首段，不净化控制字符；gin 解码后的 `%0a` 可进日志行伪造条目。匿名可达、影响止于取证可信度。confirmed。

### APPWEB-13 GlobalConfig 裸解引用 — verdict=confirmed（P3 潜伏）
多处无 nil 守卫直读属实：`app/server.go:1585-1586`、`app/gateway.go:270`（:255 判空读 PublicURL、兜底却直读 ListenPort）、`app/sub_info.go:154,160`、`app/shares_api.go:60,82,98`、`app/share_handler.go:588`、`app/group_preview_api.go:71`（`*config.GlobalConfig`）；对照 `app/export_api.go:37-40` 已有 503 守卫，口径确未统一。生产装配先加载配置后监听，仅测试/早期装配可触发。confirmed。

### APPWEB-14 saveGroups 校验修剪名、落盘原值 — verdict=confirmed（P3 真缺陷）
`app/server.go:1684-1696` 循环内 `trimmed` 仅用于校验查重（`for _, g := range` 值拷贝，从不写回 `req.Groups[i].Name`）；落盘走 `marshalGroupsBlock(req.Groups)`（:1751）按原值序列化（`app/config_migrate.go:1159-1177`）；分享联动却用修剪后名字取集（`app/server.go:1813-1818`），toggle 又是精确名匹配（:1875）。提交 `" mtf "` 可过校验却落盘带空格：三处口径错位。管理员自伤类，触发可构造。confirmed。

### APPWEB-15 /sub-info 匿名暴露 + 归零窗口整报告读盘 — verdict=confirmed（P3 潜伏）
无鉴权注册（`app/sub_info.go:34-46`）；计数为零或结束时间零值时每次请求走 `loadReportFallback`（:68-70），整文件读盘+解析无缓存（:208,:222）；同一信息头亦附在分享文件响应上（`app/share_utils.go:145-155`）。流量总量为固定值（:28,108）不构成泄漏增量，放大受报告体积约束。confirmed。

### APPWEB-16 凭据卫生三项 — verdict=confirmed（P3 潜伏）
数值属实：`randomUsername` 只取 2 随机字节（`app/auth.go:154-160`）；`MinPasswordLength=8`（`app/auth.go:359-360,374-375`）；`authMiddleware`（`app/server.go:719-766`）与订阅端（`app/gateway.go:63-107`）对失败尝试均无计数/退避。用户名仅在会话验证后下发（`app/auth_api.go:199-203`）、登录失败统一文案+虚拟 bcrypt，用户名保密本非真实防线——R1 对此限定的自述与代码一致。confirmed。

### APPWEB-17 死常量与掩码尺度 — verdict=confirmed（P3 风格）
`defaultAPIKeyLiteral`（`app/server.go:52-55`）在源码内零消费（全仓 grep 仅定义本身与历史审查产物）；`maskSecret`（`app/server.go:831-842`）>12 字符保留首尾各 2 位，16 字符订阅凭据下发日志时已知 4/16。纯卫生项。confirmed。

### APPWEB-18 脱敏还原按序配对错位改写 — verdict=refuted

机制在文本函数层面存在（`app/server.go:906-937` 按序配对、`:940-959` 收集），但**消费方缺失、触发后零运行时后果**：① `config.GroupConfig` 内 grep `share-password` 与全部敏感键均零命中——多组各自的组级敏感键在 typed schema 中不存在，goccy 解析后即丢弃；② 真实敏感键均为全局单例（`config/config.go:235,246,247` 一类），正常 UI 文本编辑（`updateConfig` 写回整份文本链路 `app/server.go:1015,1053`）不会产生第二处同名合法条目，可构造形态仅剩手工 duplicate-key 畸形配置，解析本就是 last-wins 歧义；③ 被错配改写的对象只剩解析即丢弃的未知键文本，无任何运行行为改变其值。本条与上一轮 verify1/verify2 对同一机制的 drop 结论同因，R1 重提时未处理消费方缺失。**推翻。**

### APPWEB-19 ShareStore 懒加载无同步 — verdict=downgrade（P3→P4 潜伏记账）

代码事实成立：`app/share_store.go:81-89` 包级变量 + 无锁判空赋值，无 `sync.Once`/原子。但生产装配下首调在监听前由初始化路径单线程建立（`app/app.go:203`，在其后才补默认分享并对外服务），handler 侧调用（`app/share_handler.go:382,517,639` 等）均发生在服务已监听之后，并发首调窗口在生产形态下不可构造；仅测试装配直接赋值单例（`app/share_default_test.go:42-43`）。保留为潜伏记账，严重度降出 P3。

---

## 汇总

| 裁定 | 条数 | 编号 |
|---|---|---|
| confirmed | 14 | APPWEB-1、3、6、7、8、9、10、11、12、13、14、15、16、17 |
| downgrade | 4 | APPWEB-2（P2→P3）、APPWEB-4（P2→P3）、APPWEB-5（P2→P3）、APPWEB-19（P3→P4） |
| refuted | 1 | APPWEB-18（消费方缺失，机制无运行时后果） |
| upgrade | 0 | — |

**P1 清单：无。**（原 5 条 P2 复核后维持 2 条：APPWEB-1、APPWEB-3；其余 3 条降 P3。）

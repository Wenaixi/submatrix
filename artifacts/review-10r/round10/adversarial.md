# R10 终局对抗审计（破坏轴，只审不修）

- 对象：round6 六份复审、round7 三份核实、round8 四份修复报告所列已修条目。方法：逐条构造反例输入或追踪绕过路径；探针均为临时 `zz_r10_*_test.go`（仓库外目录 + 包内临时文件两种形态），跑完即删，`git status` 无探针残留；未改任何源码、未 commit。定向回归复跑全绿（config/app/proxy/proxy-parse/save/check/check-platform/utils 八包定向 `-run`，EXIT 0），故下述 broken 均为「现有测试绿但反例成立」，非既有红灯。
- 统计：**holds 10 / broken 6**（共 16 项；PROXY-4 保存层 fragment 缺口系 round8 明记未修，不计入 broken）。

## ① 命名三态（nil / 显式 [] / 自定义）保存+重启+迁移二次往返

| 项 | verdict | 证据 |
|---|---|---|
| 主程序写路径（`marshalGroupsBlock`，save+toggle 共用） | holds | 临时探针构造 nil/显式空/自定义三组：`marshalGroupsBlock` 输出 `name-blocks:` 仅 2 处；回读 nil 组 `NameBlocks==nil` 且 `EffectiveNameBlocks` 7 块、显式空非 nil 且 eff 为 nil、自定义 1 块原样；二次往返输出逐字相等（`BLOCK2 equal=true`）；含 `a # b: c` 备注与带 `?x=1&y=2#f` URL 的 map 重序列化保真（回读逐字一致）；嵌套指针三态（check-alive/node-prefix）未串位；`migrateLegacyNameFields` 二次运行 `changed=false` 幂等。落点 `app/config_migrate.go:1165-1216`。 |
| **整条三态修复** | **broken** | **第二写盘入口绕过 dropNil**：`cmd/subctl/main.go:100-101` `saveConfig` 对整份 `*config.Config` 直接 `yaml.Marshal` 写回，无 `dropNilNameBlocksKeys`；`config/group.go:242` tag 无 omitempty，goccy 把 nil 组写成 `name-blocks: []`。探针实测（config 包临时测试，`OriginDefaultConfig` 打底→Unmarshal→Marshal→回读，与 subctl load/save 同口径）：组无键时 BEFORE `groupNil=true effLen=7`，Marshal 含组级 `name-blocks: []`，AFTER `groupNil=false effLen=0`（全局 7 块仍在），二次往返稳定停在错误态；显式空与自定义两态不坏。触发形态：配置文件组无 `name-blocks` 键 + 任意一次 `subctl set` 或 `subctl groups toggle`。round8/naming.md 自认「若将来出现新的 groups 写盘入口须走 marshalGroupsBlock」，subctl 是现行入口而非将来式，修复未覆盖。 |

## ② 平台判据边界响应形态

| 项 | verdict | 证据 |
|---|---|---|
| PLATFORM-1 OpenAI（cookies/client 双判据+状态码闸） | holds | 探针喂挑战页 HTML、429、403、`{"status":"normal","blocked":true}`、大写键 `STATUS`、字符串型 `cookie_consent_required:"false"`：前四类 fail-closed（false 或可重试哨兵），大小写键与字符串值均判 false 而非误放行。`check/platform/openai.go:78,125,155-201`。仅剩合成样本证据缺口（round8 已记 P4 未修），无假阳性反例。 |
| PLATFORM-2 重试合并（`mergeRetryBool`） | holds | err 轮单调保留正向证据、确定性轮覆盖，`check/check.go:2462-2469`；X/OpenAI/Copilot 三闭包共用（`:1489,1503-1504,1519-1520`）。边界：Netflix/YouTube/Gemini 分支为整轮覆盖赋值（`ok, e =`），429 首轮假阳性会被次轮确定性结论覆盖，方向安全。 |
| PLATFORM-5 Gemini 未知码 | holds（附潜伏，见「最接近」） | 主路径未知 a3（XXX/ZZZ）→ `Region:""` 空结论；`CheckGeminiByCountry("")/("XXX")` 均空。`check/platform/gemini.go:179-196`。 |
| **PLATFORM-6 X** | **broken** | `check/platform/x.go:59` 只判 `payload.GuestToken == ""`，不 TrimSpace：探针 `200 {"guest_token":"  "}` → `got=true`。挑战/劫持页回空白 token 即假阳性（与注释「必须读到非空 guest_token」的口径差一格）。200 空 JSON、403、429 三形态本身成立（false/确定性 false/可重试哨兵）。真实端点实测仍无留证（round8 已认领未做，不重复计）。 |
| **Netflix** | **broken** | 判据为「200 + 落地路径含片名 + 正文不含两条固定英文封锁语」= 缺证据即解锁。探针：`200` 片名路径空正文 → `got=true`；正文 `Your country does not support`（封锁语变体）→ `got=true`；429 与重定向到登录页两形态成立（false/可重试）。`check/platform/netflix.go:55-70`，且消费侧 `mediaClient` 默认跟随重定向（`check/check.go:1418-1421` 无 CheckRedirect），与 OpenAI 侧「要求正向证据」口径不一致。 |
| YouTube | holds | 429/403 带残留地区正文 → 空结论/可重试，不产生地区；小写 `us` → 空（fail-closed）；301/302 到 google.cn/sorry → CN；307/308 同形态 → 空结论（无消费侧标签，方向安全）。`check/platform/youtube.go:51-90`。 |

## ③ 拉取层 `_state` 清洗覆盖 FetchGroupProxies 全部返回路径

| 项 | verdict | 证据 |
|---|---|---|
| `_state/_state_reason/skipped` 入口清洗 | holds | 远程路（`proxy/group_fetch.go:272-285`）与本地路（`:343-355`）均在 `MatchesProtocol` 判定前无条件 delete 三键、命中才按本程序口径重写；`NormalizeNode` 不回写三键；成功返回（去重后同 map）、全部失败返回 `nil`、无节点返回 `nil` 三条返回路径均无残留面；`ProbeGroupSources` 虽直调未清洗的 `fetchGroupSubscriptionWithFail`（`:72,81`），但只取 `len(nodes)` 计数、节点不外传。下游 `sanitizeInboundState`（`check/check.go:1317-1326`）总闸仍在，纵深一致。大小写变体键（`_State`）在全部消费点（`isAliveResult`、`save` 分类）均按精确小写读取，惰性不构成绕过。 |

## ④ token 剥离 / Referer / 凭据隔离新编码形态

| 项 | verdict | 证据 |
|---|---|---|
| PROXY-1 跨主机 Referer/凭据剥离、https→http 拒绝、3 次上限 | holds | `proxy/fetch.go:916-940`：跨主机（与首跳比）删 Referer/Authorization/X-API-Key，降级拒绝，超 3 跳 `ErrUseLastResponse`；Referer 由标准库在回调前写入全文、回调随后删之，编码形态不影响整头删除。 |
| PROXY-2 回环纯文本判定 / EnsureScheme / SAVE-10 模板分支 | holds | `proxy/parse/url_utils.go:12-14` 已改整串 `loopbackHostLiteral(s)`，`[::1]:8199/x` 短路命中（round8 补测断言回环命中本身，复跑 PASS）；公网 `.invalid` 判非回环。裸 `::1` 无方括号形态经 url.Parse 亦非合法 URL 写法，round8 已言明超出范围，不计。 |
| **SAVE-01 落盘剥离（save 层 + 分享出口）** | **broken** | 正则 `(?i)(?&) (token|api_key)=...`（`save/save.go:563`、`app/share_handler.go:472` 两处同形态）不认百分号编码键名。探针：`?%74oken=secret` → 原样保留、`changed=false`（两层同结果）。而网关鉴权 `c.Query("token")` 解码后即命中该键（探针 `ParseQuery("%74oken=SECRET")` → `token="SECRET"`），故编码形态是活凭据：经 `/share` 出口（无网关重写层）可分发带 token 的产物。大小写（Token/API_KEY）、双 token、api_key 别名、引号三形态、片段保留均成立，故仅编码键名一格漏网。 |
| **网关 token 重写（rewriteOwnProviderTokens）** | **broken** | 结构化注入只删大小写不敏感的 `api_key` 别名（`app/gateway.go:242-243` EqualFold），随后 `q.Set("token", ...)` 只替换精确小写键，大小写变体键残留。探针：盘上 `?Token=OLD` → 出口 `?Token=OLD&token=NEWTOKEN` 双凭据并存，与代码注释「出口只剩当前凭据一种形态」不符；旧值虽不被大小写敏感的鉴权读取，但明文进客户端文件、且任何大小写不敏感取参的客户端会先命中旧值 401。编码键（`%74oken`）、双小写 token、api_key 任意大小写三形态均正确收敛为单个新 token。 |
| 凭据隔离双头顺序等（订阅键独立、失败关闭） | holds | 本轮未构造出反例：`UnifiedAuthMiddleware` 只认 `SubscriptionToken()`、空则 503（`app/gateway.go:71-92`），与 round7/9 核实一致。 |

## ⑤ 其余 round8 已修条目

| 项 | verdict | 证据 |
|---|---|---|
| NEW-1 share throttle release 兜底 | holds | 两 handler 均 `defer release(src)`（`app/share_utils.go:263,340`），panic/早退经 defer 结算，fail/success 后为 no-op。 |
| NEW-2 单 deadline 关闭 + 删裸 `c.Stop()` | holds | `context.WithDeadline(..., shutdownDeadline)`（`app/app.go:927` 一带），解析失败分支不再裸停；`stopCronAndWait` 内 `c.Stop()` 为助手本体，性质不同。 |
| NEW-3 死代码删除 / NEW-4 注释对齐 | holds | `newDirectGitHubClient`/`directTransport` 定义已删（仅余说明注释与测试锚点）；`sleep`/交接注释三处已对齐新语义，纯注释无行为面。 |
| CHECK-04 真实查询失败 + TEST-3 纯函数抽取 / CHECK-06+TEST-5 DNS / TEST-1 模板分支 / TEST-2 notify 送达 | holds | 定向复跑全绿；`applyLocVerdict` 三态、真实 Transport 失败驱动、DNS 先置 nil、`fetchMihomoTemplate` 真驱动、capturer 送达断言均能红于对应旧形态。 |
| **TEST-4 tryUpdateOnce 顺序锚点** | **broken（次要）** | 升级后限定函数体内断言 `snapIdx < deferIdx < unsetIdx`（`app/fixes_r4_appcore_test.go:181-210`），但把三行整体包进恒假条件（如 `if false { ... }`）顺序断言仍绿，行为本身仍未被驱动（作者注释自认 Release 不可构造）。可红面窄于 round8「先红推导」所述，仅剩测试强度问题。 |
| GLUE-2 .dockerignore 收紧 / GLUE-3 孤儿 chunks prune / HYG 行尾 | holds | `.dockerignore` 否定行已去重为单条末尾 `!**/.env.example`、`**/*.tmp-*` 收窄；prune 脚本对当前 dist 引用集正确（活分片互引的 ErrorBoundary/auth 均被入口引用，判孤儿的三份仅被死分片自引），但脚本只扫入口不扫分片互引，未来分片链形态变化有误删风险，记潜伏不计 broken；`check/mihomo.go` 与 `app/config_scheme_test.go` CR 均已归 0（亲测）。 |

## 未修项（不计 broken，维持 round8 记账）

- PROXY-4 保存层相对 fragment/query：`app/server.go:1641` 正则无 `[?#].*` 后缀，与运行时 `config.ValidateSubURL` 口径不一致（能拉却存不进），round8 明记禁碰未改，本轮复核仍在。
- PLATFORM-1 合成样本、PLATFORM-6 真实端点实测：证据缺口，方向 fail-closed。

## broken 清单（6）

1. 命名三态：`cmd/subctl/main.go:100-101` 整份 Marshal 绕过 dropNil，`config/group.go:242` 无 omitempty → 未配组经任意 subctl set/toggle 写成显式 `[]`，继承默认七块静默丢失（effLen 7→0）。
2. PLATFORM-6 X：`check/platform/x.go:59` guest_token 只判空串不 TrimSpace → `200 {"guest_token":"  "}` 假阳性 true。
3. Netflix：`check/platform/netflix.go:55-70` 只查落地路径+两条封锁语 → 200 空正文/封锁语变体假阳性 true。
4. SAVE-01：`save/save.go:563` 与 `app/share_handler.go:472` 正则漏百分号编码键名 → `?%74oken=secret` 经落盘/分享出口原样分发（网关解码后为活凭据）。
5. 网关重写：`app/gateway.go:242-246` 只删 api_key 变体、`Set("token")` 只覆盖小写精确键 → `?Token=OLD` 与新 token 双留。
6. TEST-4：`app/fixes_r4_appcore_test.go:181-210` 函数体内顺序锚点可被恒假条件包裹绕过，`tryUpdateOnce` 行为仍零驱动。

## 最接近被推翻的一条

PLATFORM-5 Gemini 降级判据：探针实测 `CheckGeminiByCountry("XX")` 返回 `{Region:XX, Access:Normal}`、`toAlpha2("XX")` 返回 `"None"` —— `countries.ByName` 接受非 ISO 串且不判 Unknown，任意两字母垃圾串直调即假解锁。之所以判 holds：现行可达图里其唯一喂入源 `GetGoogleCountry`（`check/platform/google_loc.go:51-55`）只返回真实 alpha-2 或整段未知 alpha-3（alpha-3 喂入 ByCountry 必 Unknown → 空），垃圾两字母形态不可达。任一未来调用方改传原始地区串即当场翻车，是本轮离 broken 最近的 holds。

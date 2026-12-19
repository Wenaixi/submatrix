# SAVE 对抗复核（R2，只审不修）

方法：逐条回原文核实，SAVE-01 构造 12 种输入实跑正则对照（Node 等价正则，与 Go RE2 字面一致），并对照实际落盘格式（`mergeMihomoTemplate` 先 Unmarshal 再 Marshal，`save/save.go:41-50`）与三处凭据出口（save 落盘剥离、gateway 下载注入、share 出口剥离）。

## SAVE-01 [P1→P2] downgrade — 引号/#形态证伪，api_key/大小写真漏剥但后果链被出口兜底

构造输入实测（save 正则 `(\?|&)token=[^&"'\s#]*`，`save/save.go:562`）：

| 输入形态 | save 剥离 | share 出口 (`app/share_handler.go:472`，`(?i)(token|api_key)`) |
|---|---|---|
| `?token=secret`（双引号/单引号/无引号） | stripped | stripped |
| `?foo=1&token=secret#g` | stripped（# 片段保留，正确） | stripped |
| `?api_key=secret` | **LEAK** | stripped |
| `?Token=secret` | **LEAK**（另：快速排除 `strings.Contains(content,"token=")` 大小写敏感，`save/save.go:583`，纯 Token= 输入直接短路跳过） | stripped |
| `?%74oken=secret` | **LEAK** | LEAK |
| `?foo=1%26token%3Dsecret` | **LEAK**（但 url.Parse 后只是 foo 的值，网关/客户端不认作 token 参数，无凭据效力） | LEAK（同上） |
| `?token =secret`（空格）/`;token=` | **LEAK**（非合法查询串，客户端不会按 token 发送） | LEAK |

证伪部分：R1 称「引号形态漏剥、引号内 # 截断不全」不成立——引号三形态全剥，# 终止正是期望行为（值边界）。且实际落盘经 goccy Marshal 后 URL 无引号（`app/gateway.go:188-190` 注释为证），引号形态在落盘点不存在。

成立部分：`api_key=` 与大小写 `Token=` 在 save 层漏剥，且与 gateway 的结构化注入口径分叉（后者 `EqualFold` 删 api_key 别名，`app/gateway.go:241-246`；share 出口 2026-12-13 已补 api_key+不敏感）。但触发需管理员在自建/custom 模板（`save/save.go:369-381,420-425`）手写非标准参数名；我方直链恒无 token（`save/save.go:618-642`），常规 `?token=` 全剥。盘上残留须经 share 出口才外发，而该出口已兜住 api_key/Token 两种真漏形态。降 P2（纵深不一致），修法：save 正则与 share 对齐 `(?i)(token|api_key)` 即可，不需 R1 的全结构化重写。

## SAVE-02 [P1→P3] downgrade — /group 与 share 双出口均已关闭，query token 写入前已剥

- R1 称 history.yaml 「仍是 `/group/<name>/history.yaml` 可达」：**证伪**。`groupFileAllowed` 白名单不含 history（`app/gateway.go:32-46`），路由 145-148 行直接 403；share 白名单同样排除（`app/share_handler.go:46-56,395`）。
- R1 称 sub_url 含上游 token：写入点已净化。`node["sub_url"] = stripQuery(fetchURL)`（`proxy/group_fetch.go:284`），`stripQuery` 清 RawQuery 并置空 User（`proxy/group_fetch.go:585-598`），`?token=` 与 `user:pass@`、`token@host` 三形态在进节点 map 前已除。注释里举的 `/s/<路径token>` 形态属路径内凭据，stripQuery 不剥——这是仅存残余（磁盘文件，`save/save.go:889,901`）。
- 唯一消费方是进程内回灌 `loadGroupHistory` 直读磁盘（`check/history_load.go:33`），非 HTTP 出口，属设计内复用。
- 结论：P1 外泄链两端皆断，仅剩「路径型 token 落盘」防深度问题，降 P3。

## SAVE-03 [P2→P3] downgrade — 分叉属实但为明示设计，仅缺版本标记

`skipPrimaryArtifacts`（`save/save.go:725,832`）跳过 all/mihomo，all-raw/nodes-view/history 照常写（854-902），多格式因 `len(proxiesList)>0` 跳过（908-910），旧六格式留存——与 R1 描述一致。但 701-724、844-852 注释明示这是有意分层（保可用订阅 vs 反映本轮状态），且与 §37「零节点删旧文件」在多格式层确有口径差（`save/multiformat.go:43-45` 早退使删除逻辑走不到）。属可观测性缺口而非正确性 bug，降 P3；建议 meta 标记不进 P2。

## SAVE-04 [P2→P3] downgrade — 边界形态属实，默认块序不触发

键取左侧属实（`save/save.go:265-266`），`seq==""` 分支只 TrimPrefix/TrimSuffix 一次（291-292）：index 块自成第一段时 `|<idx>|x` 删占位符后剩 `||x`，TrimPrefix 只去一个，残留首分隔符，实测推演成立。country 为空时左侧为空串、全体共用计数器亦成立。但默认块序 country→countryTag→index 左侧恒含国家（未知地区亦有海盗旗占位），触发需自定义块序把 index 前置/中置，属配置边界。降 P3。

## SAVE-05 [P2→P3] downgrade — 跳过属实，但「跳过整条」是正确语义而非缺陷

`lineSkipReason` 对 hysteria2+obfs 返回跳过（`converter/producer/producer.go:266-268`），251-258 注释说明理由：写无混淆行必连不上，跳过并计数告警、旧文件删除（`save/multiformat.go:75-82`）。sing-box/URI 支持 obfs 而行式客户端无对应字段，是客户端能力差，非本仓漏写。矩阵表欠账属实（§37.6 已记），但当前行为已是诚实失败，降 P3。

## SAVE-06 [P2] refuted — surge/qx 是 key=value 参数，无位置错位

- 「type 大写透传产非法行」证伪：surge 分支是 `case "http","socks5"` 精确匹配（`converter/producer/surge.go:138`），大写/别名 `socks` 直接落 default 跳过，不产行。
- 「仅密码无用户名错位」证伪：surge（141-146）与 qx（`converter/producer/qx.go:133-138`）均为 `username=`/`password=` 键值参数，缺谁都不影响谁；唯 Loon 是位置参数语言，已成对占位（`converter/producer/loon.go:148-153`，注释明确）。三者输出差异符合各格式语法本身。

## SAVE-07 [P2→P3] downgrade（latent）— 机制属实，parser 生产零引用

`splitHostPort` Atoi 后不查 1-65535（`converter/parser/uri.go:648,662`，负数可过）、parseSSR 丢 err（234）、parser 版 atoiSafe 错误返 0（711-717）均属实。但 save 仅 import model+producer（`save/multiformat.go:9-10`），parser 非测试引用仅未接线 script（`converter/script/proxyutils.go:18`），导入预检走 proxy/parse。潜伏，接线时收口。

## SAVE-08 [P2→P3] downgrade — 静默 0 路径属实，触发输入不现实

uint64 超界返 0（`converter/model/proxy.go:119-121`）、float 截断（123-126）、字符串负号返 0（145-151）、Normalize 拼 `host:0`（31）均属实；经 multiformat 生产可达（`save/multiformat.go:52`）。但 goccy 正常端口永不超 MaxInt，浮点端口 `443.9` 无真实来源。降 P3，与 SAVE-07 合并接线时做范围校验。

## SAVE-09 [P2→P3] downgrade（latent）— 无别名守卫属实，同 SAVE-07 不可达

`parseClashYAML` 三处直通 Unmarshal（`converter/parser/clashyaml.go:17,38,45`），无 `hasYamlAlias`（对照 `proxy/parse/yamlchunk.go:90` 及多处调用）。但 parser 零生产引用同 SAVE-07。潜伏，接线前与 proxy/parse 共用守卫。

## SAVE-10 [P2→P3] downgrade — 机制属实，R1 触发路径写错

`utils.IsLocalURL` DNS 失败保守返 true（`utils/proxy.go:111-114`），`save/save.go:89` 命中后误走本地分支并直接报错（93），属实。但 custom 预设不经此路：`fetchTemplateByPreset` custom 分支直接 `fetchAny` 拉取 overwrite URL（`save/save.go:370-380`），不调 IsLocalURL。受影响仅全局 `mihomo-overwrite-url` 且仅在 output/assets/embed 全miss 的兜底（441）才走到。R1「custom+公网URL」触发条件不成立，窄化后降 P3。

## SAVE-11 [P3] confirmed

两处 validateInput 确只查 `filepath.Base==filename`（`save/method/local.go:109`、`save/method/stats.go:107`），Windows 盘符相对形态 `C:foo` 的 Base 在 Windows 上即 `foo`≠`C:foo` 可拦，保留名/尾随点空格不拦，属实。调用方均为内部固定名，P3 维持。

## SAVE-12 [P3] confirmed

`sanitizeYAMLValue` switch 三型属实（`save/save.go:329-349`），`map[any]any` 直通。goccy 解码常规产 `map[string]any`，可达性低，R1 自述准确，P3 维持（latent）。

## SAVE-13 [P3→latent] downgrade — IPv6 裸拼属实，URI 产物不在生产目标表

server 原样拼接与 vless uuid 未转义属实（`converter/producer/uri.go:75,199`，对比 trojan 218、tuic 247-249 已 PathEscape），`::1` 裸拼必歧义。但多格式目标仅六种无 URI（`save/multiformat.go:20-31`），URI 只经未接线 script。降为潜伏项，接线时用 JoinHostPort 收口。

## SAVE-14 [P3→latent] downgrade — 组合语义属实，唯一生产调用传参正确

`!Internal || DeleteUnderscoreFields`（`converter/producer/singbox.go:46`，`mihomo.go:56` 同）使 Internal=true∧Delete=false 保留 _ 字段，属实。生产调用 multiformat 传 Delete=true（`save/multiformat.go:58-62`）且 Internal 默认 false，双保险。仅文档/防误传价值，降潜伏。

## 统计

| verdict | 条目 |
|---|---|
| confirmed | SAVE-11、SAVE-12（均 P3 latent 维持） |
| downgrade | SAVE-01（P1→P2）、SAVE-02（P1→P3）、SAVE-03/04/05/07/08/09/10（P2→P3）、SAVE-13/14（P3→latent） |
| refuted | SAVE-06 |
| upgrade | 无 |

P1 终裁清单：**空**（SAVE-01 降 P2、SAVE-02 降 P3）。

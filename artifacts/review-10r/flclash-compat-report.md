# FlClash 兼容性深度分析报告

- 日期：2026-12-19
- 分析对象：本仓 `output/groups/<组>/` 下的 10 类产物（5 个组：all-in-one / free-a / free-b / hneko / mtf）
- 定性：只读分析，未改动仓库源码；本报告写入 `artifacts/review-10r/`
- 判定口径：`pass` = 解析层可被 FlClash 接受；`fail` = 解析层拒绝或必然丢关键字段；`不适用` = FlClash 本身不消费该格式
- 结论标记：`confirmed` = 源码逐行可证；`uncertain` = 需要运行期实测才能定论

## 0. 结论摘要

1. 在 FlClash 当前 main 分支（0.9.6+2026110401）上，本仓 5 个组的 `mihomo.yaml`、`all.yaml`、`all-raw.yaml`、`stash.yaml` 在解析层**没有发现任何确认的拒绝点**；`surge.conf`、`loon.conf`、`qx.conf`、`singbox.json`、`egern.yaml`、`history.yaml` 判为不适用。
2. 统计：50 个判定项（10 类产物 x 5 组）= pass 20、fail 0、不适用 30。
3. 重要前提修正：FlClash 当前 main 的内核已不是直接内嵌的 mihomo（Go），而是 Rust 内核 Concord，配置语义以 mihomo 为基准对齐。因此本报告的证据分两层：Dart 层（FlClash `lib/`）与内核层（`concord` 仓库 `crates/`）。
4. 没有因网络受阻：本机无 FlClash 副本，git clone 走 HTTPS 被 schannel 中断、SSH 传输 early EOF，最终用系统 curl 从 codeload 下载源码包成功。

## 1. 源码获取与版本

### 1.1 本机搜索（未命中）

任务要求先找本地副本。`D:\newC` 与 `C:\Users\Administrator` 两个大目录用 glob 全量搜 `pubspec.yaml` 均在 30 秒超时，改用有限深度的定向查找：

- `find /d/newC/work /d/newC/game -maxdepth 5 -iname '*flclash*'`：无命中
- 同范围 `-name pubspec.yaml`：无命中
- `C:\Users\Administrator` 下 Downloads / profiles / go / sdk 等常见目录：无命中

结论：本机没有可用的 FlClash 源码副本。CLAUDE.md 第 39 节提到曾对齐 FlClash `lib/common/ip_quality.dart`，本次上游源码里确实存在该文件（`lib/common/ip_quality.dart`），但那是历史上在别处完成的对照，本机没有留下副本。

### 1.2 网络获取

| 通道 | 结果 |
|:---|:---|
| `git clone https://github.com/chen08209/FlClash` | 失败：`schannel: server closed abruptly (missing close_notify)` |
| 带本地代理（127.0.0.1:10801）重试 | 失败：代理端口未开放 |
| SSH `git@github.com` | 认证成功（GitHub 识别为 Wenaixi），但两次 clone 均在传输中断开（`early EOF` / `your current branch appears to be broken`） |
| 系统 `curl.exe` 下载 codeload tar.gz | 成功 |

最终使用的源码快照：

| 项目 | 版本/提交 | 获取方式 |
|:---|:---|:---|
| FlClash | main 分支快照，commit `75e06dad8d33cb9967868e1c9e45e313b7fc7b99`（2026-12-17），`pubspec.yaml` 版本 `0.9.6+2026110401` | `https://codeload.github.com/chen08209/FlClash/tar.gz/refs/heads/main` |
| Concord（内核） | main 分支快照，commit `3eb1c48768551095ed85057169bfd1ab760c0261`（2026-12-17），workspace 版本 0.1.0；`schema/mihomo-keys.json:2` 钉住对标的 mihomo 提交 `3c0d10a5` | `https://codeload.github.com/concord-net/concord/tar.gz/refs/heads/main` |

说明：codeload tar 包不含 git 元数据，提交号是用 GitHub API 对同一 main 分支查询得到的。

## 2. 订阅/配置解析链

### 2.1 证据分层

- **Dart 层**（FlClash `lib/`）：负责下载订阅、读响应头、保存字节、读写 profile YAML、合并 FlClash 自己的覆盖项、重写 provider 路径。
- **内核层**（Concord `crates/`）：负责真正的配置解析与校验（YAML 语义、节点、策略组、规则、provider、运行时能力）。FlClash 的 `_core.validateProfile` 最终落到这里。
- 当前 main 的内核是 Concord（`pubspec.yaml:2` 描述 "based on the Concord core"；`.agents/architecture.md:5` 明说 Core 是 `concord/` 子模块）。Concord 是 mihomo 兼容实现，`schema/mihomo-keys.json` 与 `schema/config-schema.json` 均以 mihomo 的键和默认值为基准。

### 2.2 Dart 层关键路径

| 环节 | 证据 | 事实 |
|:---|:---|:---|
| 订阅下载 | `lib/common/request.dart:69-96` | 一律按字节流下载，**没有任何 content-type 分支**；不按响应类型切换解析器 |
| UA | `lib/common/request.dart:54-57`、`lib/main.dart:50` | 请求 UA 来自设置里的全局 UA（`globalState.ua`），可配置；`global-ua` 默认 `clash.meta/1.10.0`（Concord `schema/config-schema.json`） |
| 压缩 | `lib/common/request.dart:376-395` | 服务端没声明 Content-Encoding 时，按魔数嗅探 gzip/zlib 并解压，带解压体积上限 |
| URL 内嵌凭据 | `lib/common/request.dart:400-414` | URL 的 userinfo 转成 Basic 认证头 |
| 保存与校验 | `lib/models/profile.dart:170-195` | 只读 `content-disposition`（文件名）与 `subscription-userinfo`（流量/到期展示）；字节落盘后交给内核校验 |
| 校验委托 | `lib/providers/actions/profiles.dart:7-8` | `_validateProfile` 直接调用 `_core.validateProfile`，Dart 不做结构解析 |
| 配置组装 | `lib/common/task.dart:515-530` | `_makeRealProfileTask` 读入 profile YAML、合并覆盖项、重编码 YAML |
| provider 路径重写 | `lib/common/task.dart:341-410` | 对每个非 inline 的 proxy-provider / rule-provider 改写 `path` 到 FlClash 私有目录（按 `名称@URL` 的 md5），**保留 `url`、`header`、`interval` 等字段** |
| YAML 重编码 | `lib/common/yaml_writer.dart:1-9` | 所有字符串值双引号包裹；键名仅在 YAML 1.1/1.2 都能安全解析时保持裸写 |
| YAML 合并键 | `lib/common/yaml.dart:24-48` | 按 mihomo 语义展开 `<<` 合并键 |

### 2.3 内核层关键路径

| 环节 | 证据 | 事实 |
|:---|:---|:---|
| 校验入口 | `crates/engine/src/ops.rs:94-110` | `validate_config` = YAML 解析 + 完整装载（与真正应用同一路径） |
| 顶层装载 | `crates/config/src/profile.rs:518-700` | 节点、provider、策略组、规则依次解析并交叉校验 |
| 节点类型分层 | `crates/config/src/proxy/parse.rs:28-57` | T0：direct/reject/ss/vmess/vless/trojan/hysteria2/tuic/anytls/socks5/http；T1：wireguard/masque/openvpn/hysteria/ssr/snell/mieru/ssh/shadowquic/dns/rematch/gost-relay/naive/easytier；T2：tailscale/zerotier/sudoku/trusttunnel |
| 节点解析 | `crates/config/src/proxy/parse.rs:126-232` | 缺 `type`/`name` 或必填字段 = 整份失败；T2 或未知类型 = 隔离（quarantine）而非整份失败 |
| 宽松字段 | `crates/config/src/lenient.rs:622-632` | 未知键只记 info 日志，不拒绝 |
| 策略组字段 | `crates/config/src/group.rs:182-260` | `use`(212)、`url`(208)、`interval`(215)、`timeout`、`tolerance`(249)、`lazy`、`include-all`(194)、`include-all-proxies/providers`、`expected-status`、`max-failed-times` 等 |
| 组类型 | `crates/config/src/group.rs:231-260` | select/url-test/fallback/load-balance/smart 支持；`relay` 已移除并报错；未知类型整份失败 |
| 组引用校验 | `crates/config/src/profile.rs:353-470` | `use` 指向不存在的 provider、组成员不存在、空组无 `use`、组名与节点重名、组间循环 = 整份失败 |
| 规则类型 | `crates/config/src/rule.rs:274-320` | `PROCESS-NAME`、`RULE-SET`、`GEOIP`、`MATCH` 等均在 T0 |
| 规则引用校验 | `crates/config/src/profile/rules.rs:140-175` | 规则目标不存在、RULE-SET 的 provider 未定义 = 整份失败 |
| proxy-provider | `crates/config/src/provider.rs:241-330` | `type: http/file/inline`，`url/path/proxy/header/size-limit`，`interval`，`health-check`（enable/url/interval/timeout/lazy/expected-status），`filter/exclude-filter/exclude-type`，`override` 等 |
| rule-provider | `crates/config/src/provider.rs:464-540` | `behavior: domain/ipcidr/classical`、`format: yaml/text/mrs/domain-set`、`type: http/file/inline`、`interval`、`payload` 兜底 |
| provider 内容识别 | `crates/config/src/provider.rs:566-600` | 纯字节输入：先当 YAML 读 `proxies`，失败再走 base64/URI 订阅解码；**不看 content-type** |
| URI 列表解码 | `crates/config/src/share_link/decode.rs:12-45` | 支持 ss/ssr/vmess/vless/trojan/hysteria/hysteria2(+realm)/tuic/anytls/socks/http/naive/mieru 等 scheme 的 base64 或明文列表 |
| 运行能力 | `crates/engine/src/apply.rs:438-446` | `Capabilities::full()`（仅按平台去掉 UID 规则），即 T0+T1 协议全部可用 |
| 节点重名 | `crates/config/src/profile.rs:546-558` | 同一配置文件内节点重名 = 整份失败 |
| 默认测速地址 | `crates/common/src/options.rs:3`、`crates/group/src/outbounds/build.rs:188` | 组没写 `url` 时回退 `https://www.gstatic.com/generate_204` |
| 组 interval 默认 | `crates/config/src/profile.rs:35`、`489-491` | 非 select 组且 interval 为 0 时补 300 秒 |

## 3. 逐项兼容判定

### 3.1 `output/groups/<组>/mihomo.yaml`

本仓证据（以 mtf 为例，其余组同构）：

- `output/groups/mtf/mihomo.yaml:1` `proxies:`
- `output/groups/mtf/mihomo.yaml:136` `proxy-groups:`（含 110 个 select、35 个 url-test，跨组合计）
- `output/groups/mtf/mihomo.yaml:149-156` `include-all: true` 的 select 组与 `interval: 300`、`tolerance: 50` 的 url-test 组
- `output/groups/mtf/mihomo.yaml:394-411` `rule-providers:`，`behavior: classical`、`format: text`、`interval: 86400`、`type: http`
- `output/groups/mtf/mihomo.yaml:612-646` `rules:`，含 `PROCESS-NAME`、`RULE-SET`、`GEOIP`、`MATCH`

| 判定维度 | FlClash 证据 | 结论 | 影响 | 最小修复建议 |
|:---|:---|:---|:---|:---|
| 能否解析 | 内核 `profile.rs:518-700`；`proxy-groups` 类型 `group.rs:231-260`；规则类型 `rule.rs:274-320` | **pass / confirmed（源码判定）** | 无 | 无 |
| proxies 字段 | `proxy/parse.rs:126-232` 及逐协议解析 | **pass / confirmed**：本仓出现的 10 种协议全部有解析器；必填字段已逐节点核验齐全 | 无 | 无 |
| proxy-groups | `group.rs:182-260` | **pass / confirmed**：select/url-test、`include-all`、`interval`、`tolerance` 均被读取 | 无 | 无 |
| proxy-groups 的 `url` 缺省 | `crates/common/src/options.rs:3`、`group/outbounds/build.rs:188` | **pass / confirmed**：自动选择组没有 `url` 时用默认测速地址 | 无 | 可选：显式写 `url` 以减少跨客户端差异 |
| `use:` / proxy-providers | 当前产物 grep 为 0 处；126 模板 `assets/Mihomo-Rules-126.yaml:1-31` 有 proxy-providers、`:559+` 有 `use:`；内核 `provider.rs:241-330`、`group.rs:212` | **当前不适用；启用 126 预设时 pass / confirmed** | 无 | 无 |
| `health-check` | `provider.rs:249-263` | 当前产物无此字段；若模板加 `health-check`，内核支持 enable/url/interval/timeout/lazy/expected-status，启用且 interval=0 时补 300 | 无 | 无 |
| rule-providers | `provider.rs:464-540` | **pass / confirmed**：classical + text 合法；interval 为 u32 | 无 | 无 |
| rules | `profile/rules.rs:140-175` | **pass / confirmed**：已逐组核验所有 RULE-SET 与目标名都有定义 | 无 | 无 |
| GEOIP 运行期 | 规则仅存文本；地理库由 geox-url 在应用期下载 | **uncertain（运行期）**：无地理库时该规则可能不生效 | 分流精度，不是解析失败 | 保持默认 geox-url |
| PROCESS-NAME 运行期 | 规则类型 T0，但进程名匹配依赖平台 | **uncertain（运行期）**：Android 上进程可见性有限 | 首两条直连规则可能不命中 | 可按平台去掉该规则 |
| 字段被 FlClash 覆盖 | `task.dart:260-330`（controller/inbound 清理）、`:341-410`（provider path 重写）、`:417`（`profile.store-selected=false`）、`:433-500`（DNS/NTP/sniffer/mitm 覆盖） | **confirmed**：这些段按 FlClash 设计被覆盖，节点/组/规则主体保留 | 用户自带的 DNS/TUN/controller 设置不会生效 | 无（这是 FlClash 的既定行为，需在文档说明） |
| 特殊字符命名 | 见 3.5 | **pass / confirmed**（当前产物） | 无 | 避免逗号/换行 |

### 3.2 `all.yaml` / `all-raw.yaml`

本仓证据：`output/groups/mtf/all.yaml:1-19`（vless + reality）、`:20-30`（hysteria2 + `ports` 端口跳跃）；全部文件仅一个顶层 `proxies:` 键。

| 判定维度 | FlClash 证据 | 结论 | 影响 | 最小修复建议 |
|:---|:---|:---|:---|:---|
| 作为 proxy-provider 内容 | `provider.rs:566-600` 要求有 `proxies` 字段 | **pass / confirmed** | 无 | 无 |
| 作为 file profile 导入 | `profile.rs:518-700`；无组时自动补 GLOBAL 组 `profile.rs:626` | **pass / confirmed（解析）** | 没有策略组与分流规则，导入后所有流量只有一个 GLOBAL 选择器，功能性受限 | 文档注明：这两个文件更适合作为 provider 内容，而不是独立 profile |
| 节点唯一性 | `profile.rs:546-558` 重名即失败 | **pass / confirmed**：逐文件 `sort | uniq -d` 为空 | 无 | 无 |
| all-raw 的额外节点 | - | **pass / confirmed**：协议集合与 all.yaml 相同，无 `_state`/`skipped` 内部字段残留（grep 0）；它按设计包含 slow/skipped 节点 | 客户端会看到未质检节点 | 无（这就是 all-raw 的语义） |
| 必填字段 | 逐协议解析器 | **pass / confirmed**：逐节点核验 server/port/凭据齐全 | 无 | 无 |

### 3.3 `history.yaml`

本仓证据：`output/groups/mtf/history.yaml:17` 含 `sub_url`（上游机场完整订阅地址与 token）。

| 判定维度 | 证据 | 结论 | 影响 | 最小修复建议 |
|:---|:---|:---|:---|:---|
| FlClash 是否消费 | 客户端只按用户给的 URL 拉取；本文件不在任何订阅/分享/导出白名单里 | **不适用**：内部评分池，客户端本不消费 | 无 | 无 |
| 是否误暴露 | `app/gateway.go:33-47`（/group 白名单拒绝）、`app/share_handler.go:46-56`（分享白名单拒绝）、`app/export_api.go:55-67`（导出白名单拒绝） | **confirmed：未暴露** | 若暴露会泄漏比订阅 token 更值钱的上游凭据 | 保持现状；任何新增出口都必须继续拒绝 |

### 3.4 六种转换格式

| 格式 | 本仓证据 | FlClash 证据 | 结论 |
|:---|:---|:---|:---|
| `stash.yaml` | `output/groups/mtf/stash.yaml:1`，与 all.yaml 同构（仅少了 `flow: null` 行） | 内核支持 Clash YAML：`profile.rs:518-700`；FlClash 对 file profile 一律走内核校验 | **pass / confirmed（解析）**：本质是 proxies-only 的 Clash YAML，可作 file profile 或 provider 内容；无组/规则的功能限制同 3.2 |
| `surge.conf` | `output/groups/mtf/surge.conf:1`（行式 `名称 = 协议, ...`） | FlClash/Concord 无 Surge 代理行解析器（`lib/` 内 Surge 字样只出现在 MITM 模块，`mitm_module_file.dart:127`） | **不适用** |
| `loon.conf` | `output/groups/mtf/loon.conf:1` | 同上，无 Loon 代理行解析器 | **不适用** |
| `qx.conf` | `output/groups/mtf/qx.conf:1` | 同上，无 Quantumult X 代理行解析器（`lib/models/common.dart:1024` 只涉及图标画廊格式） | **不适用** |
| `singbox.json` | `output/groups/mtf/singbox.json:1-20`（`outbounds` 结构） | FlClash/Concord 不读 sing-box 配置；`sing-box` 在 Concord 只作为性能对照出现在 README | **不适用** |
| `egern.yaml` | `output/groups/mtf/egern.yaml:1` | 无 Egern 解析器 | **不适用** |

### 3.5 命名中的特殊字符

| 字符 | 本仓现状 | FlClash/内核处理 | 结论 |
|:---|:---|:---|:---|
| `|`（竖线） | 大量存在，如各组节点名后缀 `...|MTF`/`...|免费A`（`output/groups/mtf/all.yaml:7`、`output/groups/free-a/all.yaml:26`） | YAML 中作为普通标量字符；Dart 重编码时字符串值一律加引号（`yaml_writer.dart:1-9`）；内核无名字字符集限制 | **pass / confirmed** |
| emoji 旗帜、上标 `²` | 大量存在（同上行） | UTF-8 标量；组/节点引用按精确字符串匹配 | **pass / confirmed** |
| `#` | 当前产物无 | 若出现，裸标量里的 `#` 会被当注释截断；两个写入器都会按需加引号（goccy 与 `yaml_writer.dart`），双引号形式内核可解析 | **uncertain（未出现，理论安全）** |
| 单/双引号 | 当前产物无 | `yaml_writer.dart` 做双引号转义；内核 YAML 解析器支持引号标量 | **uncertain（未出现，理论安全）** |
| 逗号 | 当前产物无 | 节点列表本身不受影响，但**规则行按逗号切分**（`rule.rs` 的 `split_rule`），目标名含逗号会让规则失效 | **uncertain，建议禁止出现在节点名** |
| 换行 | 当前产物无 | Dart 写入器会转成多行字面量块（`yaml_writer.dart` 的 literal 分支），内核是否接受需实测 | **uncertain，建议禁止** |
| 重名 | 已核验无重名 | 内核 `profile.rs:546-558` 整份失败 | **pass / confirmed** |

### 3.6 协议与端口覆盖

本仓出现（跨 5 组 all.yaml，合计 297 节点）：vless 117、http 54、ss 43、hysteria2 21、anytls 18、socks5 16、wireguard 14、hysteria 10、vmess 2、trojan 2。

| 协议 | 本仓样本 | 内核层级（`proxy/parse.rs:28-57`） | 结论 |
|:---|:---|:---|:---|
| vless（含 reality、ws、flow） | `output/groups/free-a/all.yaml:26` | T0 | **pass / confirmed** |
| http | `output/groups/free-a/all.yaml:8` | T0 | **pass / confirmed** |
| ss | `output/groups/free-a/all.yaml:122` | T0 | **pass / confirmed** |
| hysteria2（含 `ports` 端口跳跃、hop-interval） | `output/groups/free-a/all.yaml:167` | T0 | **pass / confirmed** |
| anytls | `output/groups/free-a/all.yaml:103` | T0 | **pass / confirmed** |
| socks5 | `output/groups/free-a/all.yaml:88` | T0 | **pass / confirmed** |
| wireguard（server 形态） | `output/groups/free-a/all.yaml:65` | T1 | **pass / confirmed**：`Capabilities::full` 包含 T1（`engine/src/apply.rs:438-446`） |
| hysteria（v1，up/down 必填） | `output/groups/free-a/all.yaml:328` | T1 | **pass / confirmed**：up/down 均存在 |
| vmess | `output/groups/all-in-one/all.yaml:75` | T0 | **pass / confirmed** |
| trojan（含 ws） | `output/groups/free-a/all.yaml:811` | T0 | **pass / confirmed** |
| tuic / ssr | 当前产物无 | 分别为 T0 / T1 | 不适用（有解析器） |

端口：全部为合法 u16；`ports: 20000-30000` 是字符串形式的端口跳跃范围，hysteria2/hysteria 解析器接受。

### 3.7 会拒整份配置的写法清单（对照本仓）

| 拒绝条件（内核证据） | 本仓是否命中 |
|:---|:---|
| YAML 语法错误 / 根不是映射 | 否 |
| 节点缺 `type`/`name` 或必填字段（`parse.rs:126-155`） | 否（逐节点核验） |
| 节点重名（`profile.rs:546-558`） | 否 |
| 组类型未知或 `relay`（`group.rs:231-260`） | 否（只有 select/url-test） |
| 组成员/`use`/`default`/`empty-fallback` 悬空（`profile.rs:353-470`） | 否（逐组核验） |
| 组间循环（`profile.rs:399-410`） | 否 |
| 规则目标/RULE-SET provider 不存在（`profile/rules.rs:140-175`） | 否（逐组核验） |
| rule-provider `behavior`/`format` 非法（`provider.rs:468-530`） | 否（classical/text） |
| proxy-provider 命名为保留字 `default`（`profile.rs:584`） | 否 |
| hysteria2 同时缺 `port` 与 `ports`、hysteria 缺 `up`/`down` | 否 |

## 4. 统计

每个产物在 5 个组上各判一次，共 50 项。

| 产物 | pass | fail | 不适用 |
|:---|---:|---:|---:|
| mihomo.yaml | 5 | 0 | 0 |
| all.yaml | 5 | 0 | 0 |
| all-raw.yaml | 5 | 0 | 0 |
| history.yaml | 0 | 0 | 5 |
| stash.yaml | 5 | 0 | 0 |
| surge.conf | 0 | 0 | 5 |
| loon.conf | 0 | 0 | 5 |
| qx.conf | 0 | 0 | 5 |
| singbox.json | 0 | 0 | 5 |
| egern.yaml | 0 | 0 | 5 |
| **合计** | **20** | **0** | **30** |

说明：`pass` 只表示「解析层可接受」。all.yaml/all-raw/stash 解析通过但缺分流规则，功能上与 mihomo.yaml 不等价。

## 5. 最严重的五条（按影响排序）

均为「需要注意的确认项」，不是解析失败：

1. **provider 直链凭据在不同出口语义不同**（confirmed）。网关下载 `mihomo.yaml` 时会按当前订阅凭据重写本组 provider 行（CLAUDE.md 第 41 节），但分享链接 `/share/<code>` 故意不再注入 token（`app/share_handler.go:30-45` 注释明说是安全设计）。内核的 provider 刷新就是普通 HTTP GET（`group/src/provider/mod.rs:215-235`、`engine/src/resources/rule_providers.rs:493-520`），没有 token 就 401。当前产物没有 `proxy-providers`，只在启用 126 预设时出现。影响：通过分享码拿到的 mihomo.yaml 里的 provider 刷新会失败（首次内联节点仍可用）。最小修复：在订阅/分享说明里写清「要用 provider 刷新请走 /group 订阅链接」。
2. **all.yaml / all-raw.yaml / stash.yaml 导入成 profile 后没有策略组与规则**（confirmed，`profile.rs:626` 会自动补 GLOBAL 组）。解析没问题，但用户会以为「订阅能用」却没有分流。最小修复：文档注明这三个文件应作为 provider 内容或配合规则使用。
3. **FlClash 会覆盖配置里的若干段**（confirmed）：controller/secret、外部 UI、监听 inbounds（除非信任）、DNS/NTP/sniffer/TUN/MITM 覆盖、`profile.store-selected=false`、provider path 重写。`mihomo.yaml` 里这些值不会按原样生效，但节点、策略组、规则主体保留。最小修复：无（属 FlClash 设计），在兼容性文档里说明即可。
4. **T1 协议依赖发行版的 capabilities**（uncertain）：wireguard、hysteria(v1) 属 T1；main 构建用 `Capabilities::full()` 全部支持，但若某个发行版裁剪能力，节点会被隔离（有 warn 日志，见 `parse.rs:158-170`），表现为「节点静默变少」而不是报错。最小修复：保持 main/full 能力，或在客户端侧查看 load report。
5. **运行期依赖项**（uncertain）：`GEOIP,CN` 依赖地理库下载，`PROCESS-NAME` 依赖平台进程可见性；两者解析层都通过（`rule.rs:274-320`），但运行期行为无法从源码静态确定。最小修复：不需要；若发现分流异常，先查地理库与平台限制。

## 6. 网络是否受阻

部分受阻，但最终未影响分析：git clone（HTTPS 与 SSH）都失败，改用系统 curl 从 codeload 下载成功；两个仓库的 main 快照均已取得。若当时 curl 也失败，本报告只能退回「本仓既有证据 + 声明无法获取源码」的有限分析。

## 7. 方法与限制

- 本机没有 Rust 工具链（`cargo`/`rustc` 均不存在），无法编译 Concord 或运行其测试；所有结论来自源码逐行阅读，标注为 confirmed 的条目在代码路径上无歧义，涉及运行期行为的标为 uncertain。
- 本仓产物的必填字段、重名、引用完整性是用脚本逐节点/逐组核验的，不是抽样。
- FlClash 的插件系统、UI 层与本次兼容性无关，未展开。
- 本报告不涉及对 FlClash 或 Concord 的功能评价，只回答「我们的产物能否被它吃下、哪些会丢/拒」。

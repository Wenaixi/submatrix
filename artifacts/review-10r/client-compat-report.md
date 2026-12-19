# 多客户端解析兼容性深审报告（Review-10R）

- 仓库：`D:\newC\work\submatrix`（工作树，含审查期既有未提交改动；本报告全程只读源码）
- 日期：2026-12-19
- 范围：每组六个已分发格式（`surge.conf` / `loon.conf` / `qx.conf` / `singbox.json` / `stash.yaml` / `egern.yaml`）+ 主产物 `mihomo.yaml` / `all.yaml` + Shadowrocket 路径。FlClash 由另一分析员负责，本报告不涉及。
- 数据样本：
  - `converter/parser/testdata/real_free_nodes.yaml`（340 节点 / 10 协议）
  - `output/groups/{all-in-one,free-a,free-b,hneko,mtf}/all.yaml`（真实分组，共 297 节点；磁盘产物 mtime 2026-12-06，已落后于当前代码，因此统计一律用**当前 producer 代码**重新生成后计算，旧文件只用于字段形态举例）

## 0. 结论总览

| 格式 | 目标客户端 | 结构形态 | 结论 | 证据等级 |
|---|---|---|---|---|
| `mihomo.yaml` / `all.yaml` | mihomo / Clash.Meta | YAML `proxies:` | **PASS** | A（源码 + 逐条实测） |
| `stash.yaml` | Stash | YAML `proxies:` | **FAIL（字段映射）** | C（官方 producer）+ 结构实测 |
| `singbox.json` | sing-box | JSON `{outbounds:[...]}` | **PASS（当前 5 组）/ FAIL（边界数据）** | A（源码 + 实编译二进制实测） |
| `surge.conf` | Surge | 行式片段，无 `[Proxy]` | **FAIL** | A（官方手册） |
| `loon.conf` | Loon | 行式片段 | **FAIL（字段）** / 片段语义待验证 | C（官方 producer） |
| `qx.conf` | Quantumult X | 行式片段 | **FAIL（字段）** / 片段形态 OK | B（官方示例配置） |
| `egern.yaml` | Egern | 行式文本塞进 `.yaml` | **FAIL（格式错误）** | C（官方 producer）+ YAML 实测 |
| Shadowrocket（分享路径 base64） | Shadowrocket | base64(URI 列表) | **UNCERTAIN（覆盖不足）** | D（无本机文档） |

统计：**PASS 1、条件 PASS 1、FAIL 5、UNCERTAIN 1**。

## 1. 方法与证据来源

### 1.1 已做到的实测

1. **mihomo**：本机 Go 模块缓存内有 `github.com/metacubex/mihomo@v1.19.34` 源码。用其 `adapter.ParseProxy`（`adapter/parser.go:11`，`WeaklyTypedInput: true`）逐条解析本仓产物：
   - 夹具 340 条：`ok=340 fail=0`
   - 真实分组 `all.yaml` 共 297 条：`ok=297 fail=0`
2. **sing-box**：经 `goproxy.cn` 取得 `github.com/sagernet/sing-box@v1.14.10` 源码，用 `-tags "with_quic with_utls"` 实际编译出 `sing-box.exe`，对每份产物跑 `sing-box check -c <file>`。下文所有 sing-box 报错都是这个真实二进制的原文。
3. **Surge**：`https://manual.nssurge.com` 可达，已逐页抓取 `profile/format`、`policies/{overview,shadowsocks,vmess,vless,trojan,hysteria2,http,socks5}`。
4. **Quantumult X**：`quantumult.app` 仅落地页；官方示例配置经 jsDelivr 从 `crossutility/Quantumult-X` 取得（`sample.conf`、`server.snippet`、`server-complete.snippet`）。
5. **YAML 合法性**：用本仓同款 `goccy/go-yaml` 对生成的 `stash.yaml` / `mihomo.yaml` / `egern.yaml` 逐一 `Unmarshal`。

### 1.2 受环境限制、只能降级取证

- GitHub 直连不可用（`github.com` 000，`raw.githubusercontent.com` 间歇 000）；`goproxy.cn`、`jsdelivr`、`manual.nssurge.com`、`quantumult.app` 可用。
- **Stash、Loon、Egern 的官方文档站均不可达**（`stash.wiki`、`docs.stash.ws`、`loon.fun`、`help.loon.fun`、`egernapp.com` 全部连接失败）。这三个客户端的结论改用本机保存的 **Sub-Store 上游官方 producer 源码**（`D:/newC/work/fuwuq/.claude/worktrees/feat+substore-go/_ref/substore/backend/src/core/proxy-utils/`）作为主要证据，并明确标注为 C 级。
- **没有可运行的真实客户端**（Surge/Loon/QX/Stash/Egern/Shadowrocket 都是闭源商业 App），无法做端到端导入实测。
- mihomo 完整配置 `config.Parse` 在本机 Go 1.27 下链接失败（`relocation target ... temporaryUpdateGeneral not defined`，是 mihomo 内部 `//go:linkname` 与工具链的问题，非本仓代码），因此 `mihomo.yaml` 只验证了 proxies，模板/规则结构未做全量解析；该点与本次审查范围（客户端解析兼容性）边缘相关，记录在此。

### 1.3 证据等级定义

| 级 | 含义 |
|---|---|
| A | 客户端官方文档/源码，或真实客户端二进制实测 |
| B | 客户端官方示例配置（官方仓库） |
| C | Sub-Store 上游官方 producer 实现（久经使用，但不是客户端本体） |
| D | 推断/待验证 |

## 2. 能力矩阵：本仓 producer 实际输出什么

来源：`converter/producer/*.go`。`●`=有专门分支，`○`=靠通用透传（YAML 类），`-`=白名单/switch 不含（静默丢弃）。

| 协议 | mihomo | stash | sing-box | surge | loon | qx | egern | Shadowrocket(URI) |
|---|---|---|---|---|---|---|---|---|
| ss | ● | ● | ● | ● | ● | ● | ● | ● |
| ssr | ○ | ● | - | - | ● | ● | - | - |
| vmess | ● | ● | ● | ● | ● | ● | ● | ● |
| vless | ● | ● | ● | ● | ● | ● | ● | ● |
| trojan | ● | ● | ● | ● | ● | ● | ● | ● |
| hysteria(v1) | ● | ● | - | - | - | - | - | - |
| hysteria2 | ● | ● | ● | ● | ● | ● | ● | ● |
| tuic | ● | ● | ● | - | - | - | - | ● |
| anytls | ● | ● | ● | - | - | ● | - | - |
| http/https | ● | ● | ● | ● | ● | ● | ● | - |
| socks5 | ● | ● | ● | ● | ● | ● | ● | - |
| wireguard | ● | ● | - | - | - | - | - | - |

关键代码位置：

- 六格式清单：`save/multiformat.go:20-31`；生产参数只有 `DeleteUnderscoreFields: true`（`save/multiformat.go:77-81`）。
- 行式公共跳过规则：`converter/producer/producer.go:608-625`（`lineSkipReason`：server 空、端口非法、REALITY、ss 插件不可表达、hysteria2 混淆）。
- 行式转义：`converter/producer/producer.go:138-191`（名称与值）。
- Egern 复用 Surge 行生成：`converter/producer/egern.go:14-49`。

## 3. 逐格式详细结论

### 3.1 mihomo / Clash（`mihomo.yaml`、`all.yaml`）—— PASS

**结论**：本仓产出的 proxies 全部能被 mihomo v1.19.34 接受。

**证据**：
- mihomo 用 `common/structure` 解码，`WeaklyTypedInput: true`，未知字段被忽略而不是报错（`adapter/parser.go:11-27`）。
- 实测：夹具 340/340、真实分组 297/297 全部 `ParseProxy` 成功。
- REALITY 节点（如 `mtf/all.yaml` 的 `🇸🇬SG²_1|MTF`，`short-id: 77a925f36d18c642`）同样通过。

**保留意见**：
- 「解析成功」不等于「字段生效」。mihomo 会静默忽略它不认识的字段，例如 vmess/vless 只认 `servername` 不认 `sni`（`adapter/outbound/vmess.go:53-88`、`vless.go:58-90`）。当前真实数据里 vless 的 `sni` 都同时带 `servername`，未造成实际损失，但上游只给 `sni` 时会静默丢 SNI。
- `mihomo.yaml` 的模板/规则部分未做整份解析（见 1.2 的链接失败）。

### 3.2 Stash（`stash.yaml`）—— FAIL（字段映射）

**结论**：YAML 结构合法（`proxies:` 列表，mihomo 也能解析），但字段名按 mihomo 口径输出，与 Stash 的字段约定有多处不一致。

**证据（客户端侧）**：Sub-Store 官方 `stash.js`（C 级）专门做了以下字段转换，说明 Stash 认的是转换后的名字：

| 差异 | 官方 stash.js | 本仓行为 |
|---|---|---|
| hysteria2 密码字段 | `password` → `auth`（`stash.js:181`） | 保留 `password`（`converter/producer/stash.go:39-41` 复用 mihomo 清洗） |
| vmess SNI | `sni` → `servername`（`stash.js:106`） | 原样保留 |
| vless SNI | `sni` → `servername`（`stash.js:224`） | 原样保留 |
| tuic 版本 | 无 token 时补 `version: 5` | 不补 |
| tls-implied 协议 | trojan/tuic/hysteria/hysteria2/anytls 删除 `tls` 字段 | 保留 |
| ss 加密 | 白名单过滤（`stash.js:33-50`） | 不过滤 |
| vless REALITY | 只允许 tcp 传输（`stash.js:70-80`） | 不限制 |
| anytls | 不允许 REALITY、只允许 tcp | 不限制 |
| ws 路径 | 空路径补 `/` | 不补 |

**本仓数据实测**（当前代码对 5 组 `all.yaml`）：
- `hysteria2` 用 `password` 而非 `auth`：free-a 6 条、hneko 5 条、mtf 3 条、all-in-one 6 条、free-b 1 条 —— 几乎所有 hysteria2 节点。
- vless `sni` 字段 11 条（free-a / all-in-one）。
- ss 加密不在 Stash 白名单：3 条（free-a / all-in-one）。
- 官方过滤逻辑还会额外丢 8 条（all-in-one）/ 6 条（free-a）REALITY+非 tcp 或 xhttp 节点。

**影响**：单节点被 Stash 拒绝或字段失效；若 Stash 对未知字段严格，可能整份配置拒绝。**严重度 P2**（无法在本机证实整份拒绝）。

**最小修复**：给 `produceStash` 加一层 Stash 专用清洗（照抄 `stash.js` 的字段改名与过滤），至少：`password→auth`（hysteria2）、`sni→servername`（vmess/vless）、tuic 补 `version: 5`、删除 tls-implied 协议的 `tls`、ss cipher 白名单、reality 传输限制。

### 3.3 sing-box（`singbox.json`）—— 当前真实数据 PASS，边界数据 FAIL

**结论**：`{outbounds:[...]}` 这一顶层结构被 sing-box 核心接受（5 个真实分组的当前产物 `sing-box check` 全部 exit 0，空 inbounds/route 也不报错）。但 producer 会把若干真实节点形态写成 sing-box **加载即失败**的配置。

**实测矩阵**（sing-box v1.14.10，`-tags "with_quic with_utls"`）：

| 构造的节点 | 本仓输出位置 | `sing-box check` 结果 |
|---|---|---|
| `client-fingerprint: unsafe`（夹具里真实存在） | `singbox.go` 只做透传（`buildSingBoxTLS` 228） | **FATAL** `initialize outbound[81]: unknown uTLS fingerprint: unsafe` |
| `client-fingerprint: chrome120`（mihomo 合法值） | 同上 | **FATAL** `unknown uTLS fingerprint: chrome120` |
| REALITY 但无 `client-fingerprint` | 只写 `reality`，不写 `utls`（`singbox.go:235-248`） | **FATAL** `uTLS is required by reality client` |
| REALITY 带 `spider-x` | 写出 `reality.spider_x`（`singbox.go:243-246`） | **FATAL** `decode config ... unknown field "spider_x"` |
| hysteria2 obfs 类型非 salamander/gecko | 原样写 `obfs.type`（`singbox.go:176-182`） | **FATAL** `unknown obfs type: wechat-video` |
| TUIC v4（只有 token，无 uuid/password） | 仍写 `uuid: ""`、`password: ""`（`singbox.go:183-186`） | **FATAL** `invalid uuid: incorrect UUID length` |
| 上述 `unsafe` 节点剔除后，其余 339 条 | — | **PASS** |

**客户端侧依据（A 级）**：
- sing-box 源码 `option/tls.go:247-256`（utls/fingerprint、reality 字段）、`common/tls/utls_client.go:390-420`（fingerprint 只接受固定集合，未知值直接报错）、`common/tls/reality_client.go:57-59`（`uTLS is required by reality client`）、`option/hysteria2.go:207-232`（obfs type 枚举）。
- 官方 Sub-Store `sing-box.js:303-319` 正是先做 fingerprint 白名单；`:384-392` 对 REALITY 无条件设 `utls.enabled=true`；`:1645-1650` 对 TUIC v4 直接拒绝；hysteria2 只接受 salamander/gecko。

**另一类「语法合法但语义丢失」**：
- `network: xhttp` 在 `buildSingBoxTransport`（`singbox.go:252-292`）落到 `default: return nil`，节点被降级成裸 TCP。夹具里 8 条 xhttp vless 全部如此。sing-box 核心本身不接受 xhttp（无该 transport 类型），正确做法是整条跳过并计数，而不是静默降级。
- `hysteria(v1)` 与 `wireguard` 被 `toSingBoxOutbound` 跳过，但 sing-box v1.14 实际支持（`option/hysteria.go`、`option/endpoint.go`）。夹具 340 条里因此丢 12 条。

**严重度 P1**（前六条会让整份配置加载失败）。
**最小修复**：fingerprint 白名单（未知值不写 utls.fingerprint，或按官方回退 chrome）；REALITY 恒写 `utls.enabled=true`；删 `spider_x`；obfs 类型校验；TUIC 无 uuid 时整条跳过；xhttp 等未知传输整条跳过。

### 3.4 Surge（`surge.conf`）—— FAIL

#### 3.4.1 结构：没有 `[Proxy]` 分节

Surge 官方手册 `profile/format`：profile 是 INI-like，内容按 `[General]`、`[Proxy]`、`[Proxy Group]`、`[Rule]` 等分节；`[Proxy]` 是「Proxy policies」的唯一容器，`#!include` 引用的文件也必须含对应分节声明。

本仓 `surge.conf` 只有裸行（实测 5 组均无任何 `^[` 行），例如：

```
🇸🇬SG²_1|MTF = vless, tw4.mtf.llc, 443, username=..., tls=true, sni=www.cht.com.tw, flow=xtls-rprx-vision
```

这些行不在任何分节内。作为订阅/配置直接导入时，Surge 没有 `[Proxy]` 可放置它们；只有用户手工粘进自己的 profile 才可用。
**严重度 P1**（文档级确定；未在真机验证行外内容的处理）。
**最小修复**：输出 `[Proxy]` 分节头（如需完整订阅，再补最小 `[Proxy Group]` / `[Rule]`），或明确把该文件定位为片段并在 UI 文案中说明「需粘入 [Proxy]」。

#### 3.4.2 字段级问题

| # | 问题 | 本仓位置 | Surge 依据 | 严重度 |
|---|---|---|---|---|
| S1 | REALITY 节点被整条跳过，但 Surge 支持 REALITY（`reality-public-key` / `reality-short-id`） | `producer.go:615-617` | `policies/vless`：RAW+REALITY+Vision 示例、字段说明 | P2 |
| S2 | gRPC / XHTTP / HTTP/2 传输不输出，节点降级为裸 TCP | `surge.go:98-128` 只处理 ws | `policies/vless`：`grpc=true, grpc-service-name=...`、`xhttp=true, xhttp-path=...` | P2 |
| S3 | hysteria2 的 salamander 混淆被跳过，但 Surge 支持 `salamander-password` | `producer.go:621-623` | `policies/hysteria2` | P2 |
| S4 | vmess/vless/hysteria2 的 `skip-cert-verify` 不输出（只有 ss/trojan 输出） | `surge.go:65-170` | `policies/overview` 通用 TLS 参数 | P2 |
| S5 | 值含逗号时用 `%2C` 转义而非官方要求的引号 | `producer.go:178-191` | `policies/overview`：“Quote a value if it contains commas.” | P2 |
| S6 | 名称含 `" #"`（夹具 113/340 条）可能触发行内注释 | `sanitizeLineName` 不处理 `#`（`producer.go:138-152`） | `profile/format`：行内注释需空格分隔 | P2（待真机验证） |
| S7 | `ws-headers=Host:x` 的 `|` 未转义，可注入额外 header | `surge.go:104/126` | `policies/vmess`：`ws-headers=Host:example.com|X-Token:abc` | P3 |
| S8 | http/socks5 的 `type` 原样透传（可能大写），且用户名/密码未加引号 | `surge.go:138-147` | `policies/http`、`policies/socks5` | P3 |
| S9 | `udp-relay` / `tfo` 只对 ss 输出 | `appendCommonSurge` 只被 ss 调用（`surge.go:74,154-170`） | `policies/overview` 通用参数 | P3 |
| S10 | http+TLS 仍写 `http`（应为 `https`）、socks5+TLS 仍写 `socks5`（应为 `socks5-tls`），TLS 整体丢失 | `surge.go:138-147` | `policies/http`、`policies/socks5`；官方 `surge.js:910-915,1011-1016` | P1（夹具 http 节点 65/71 为 TLS） |

### 3.5 Loon（`loon.conf`）—— FAIL（字段）

**片段形态**：Loon 官方文档不可达，无法确认裸行列表能否直接作为订阅。上游 Sub-Store 的 Loon producer 同样输出裸行，因此形态「可能」可用（D 级）。

**字段级问题（C 级证据：官方 `loon.js` + 其 peggy 语法 `parsers/peggy/loon.js`）**：

| # | 问题 | 本仓位置 | 官方 Loon producer / 语法 | 严重度 |
|---|---|---|---|---|
| L1 | ss 的 simple-obfs 键名写成 `obfs=` / `obfs-host=`；Loon 只认 `obfs-name=` 或位置式 `,<http\|tls>,<host>`，`obfs=` 不被识别 | `loon.go:63-64` → `producer.go:587-596` | `loon.js:248-254`；语法 `obfs_ss = comma "obfs-name" ...`、`obfs_typev = comma type:("http"/"tls")` | P2 |
| L2 | vmess 不输出 `alterId`（官方恒输出，缺省 0） | `loon.go:90-107` | `loon.js:593-599` | P3 |
| L3 | REALITY 节点被跳过，但 Loon 支持 `public-key` / `short-id` | `producer.go:615-617` | `loon.js:158-168` | P2 |
| L4 | anytls 被白名单排除，但 Loon 支持 | `loon.go:21-24` | README Loon 列表、`loon.js:124` 语法 | P2 |
| L5 | hysteria2 混淆被跳过，但 Loon 支持 `salamander-password` | `producer.go:621-623` | `loon.js` hysteria2 分支 | P2 |
| L6 | 非 ws 传输不输出（http/xhttp/grpc 均降级为 TCP） | `loon.go:98-126` | `loon.js` 的 `transport=http/xhttp` 分支 | P2 |
| L7 | `skip-cert-verify` 只有 trojan 输出 | `loon.go` 各分支 | 官方各协议分支 | P2 |
| L8 | 密码不引号，含逗号时用 `%2C` | `sanitizeLineValue` | Loon 语法 `option_value = quoted_value / ...`；官方 `loon.js:213` 用 `"${password}"` | P2 |
| L9 | http+TLS 仍写 `HTTP`（应为 `https`），TLS 丢失 | `loon.go:139-154` | 官方 `loon.js:728-733`（`proxy.tls ? 'https' : 'http'`） | P1（夹具 65 条） |

### 3.6 Quantumult X（`qx.conf`）—— FAIL（字段）；片段形态 OK

**片段形态**：QX 官方示例 `sample.conf` 的 `[server_remote]` 指向 `server.snippet` / `server-complete.snippet`，实测这两个文件就是裸 server 行列表。因此本仓 `qx.conf` 作为 QX 的远程 server 资源是**合法形态**（B 级）。

**字段级问题（B 级证据：官方 `sample.conf`）**：

| # | 问题 | 本仓位置 | QX 官方示例/语法 | 严重度 |
|---|---|---|---|---|
| Q1 | VLESS 的 flow 参数写成 `flow=`，QX 认 `vless-flow=` | `qx.go:116-121` | `sample.conf:233`；peggy `qx.js:289` `vless_flow = comma "vless-flow"` | P1（vision 节点全部失效） |
| Q2 | trojan 缺 `over-tls=true`（非 ws 时） | `qx.go:103-110` | `sample.conf:251-258`；`qx.js:325` | P1/P2 |
| Q3 | anytls 缺 `over-tls=true` | `qx.go:142-146` | `sample.conf:264-265`；`qx.js:583` | P2 |
| Q4 | vmess 的 `method` 直接写源值（常见 `auto`），QX 只认 `none` / `chacha20-poly1305` | `qx.go:112-114` | 官方 `vmess-security.js:61-65` 做映射 | P2 |
| Q5 | vmess 不输出 `aead`（`alterId>0` 时必错） | `qx.go:112-114` | 官方 `qx.js:445-450`；`sample.conf:206-208` | P3（当前数据 alterId 全 0） |
| Q6 | 非 ws 传输不处理：grpc/xhttp 被写成 TCP，http(h2) 未写 `obfs=http` | `qx.go:54-76` | `qx.js` 对 grpc/xhttp 直接抛错；http 走 `getQxHttpObfs` | P2 |
| Q7 | REALITY 被跳过，但 QX 支持 `reality-base64-pubkey` / `reality-hex-shortid` | `producer.go:615-617` | `sample.conf:174,191,233,277` | P2 |
| Q8 | hysteria2 的 salamander 混淆被跳过，但 QX 支持 `salamander-password` | `producer.go:621-623` | `sample.conf:283` | P2 |
| Q9 | ss cipher 无白名单 | `qx.go:87-90` | 官方 `qx.js:115-160` 有白名单 | P3 |
| Q10 | `tag=` 里的 `%2C`/`%25` 在 QX 侧没有已文档化的解码语义，名称显示被改 | `qx.go:156` | 官方示例与 producer 均直接写原始名称，未见百分号编码 | P3 |
| Q11 | http/socks5 的 TLS 未写 `over-tls=true` + `tls-host=` | `qx.go:129-140` | 官方 `qx.js` http/socks5 分支；语法 `over_tls` | P2 |
| Q12 | SSR 的协议参数写成 `protocol=`，QX 认 `ssr-protocol=`（param 同理），obfs 参数也未写 `obfs-host=` | `qx.go:92-101` | `sample.conf:199`；`qx.js:279-280` | P2 |

实测样例（`output/groups/mtf/qx.conf:1`，当前代码同样输出）：
`vless=tw4.mtf.llc:443, method=none, password=..., obfs=over-tls, tls-host=www.cht.com.tw, flow=xtls-rprx-vision, tag=...`
→ 应为 `vless-flow=xtls-rprx-vision`。

### 3.7 Egern（`egern.yaml`）—— FAIL（格式错误，最严重）

**结论**：本仓把 Surge 行式文本写进了 `.yaml`。这不是 Egern 的配置格式。

**客户端侧依据（C 级）**：官方 `egern.js` 构造的是**带类型的对象**，最终由 `produceProxyListOutput`（`utils.js:217-237`）输出：

```yaml
proxies:
  - {"vmess": {"name": "...", "server": "...", "port": 443, ...}}
  # 即每个列表项是以协议名为键的 map；字段名是 Egern 自己的（如 skip_tls_verify / udp_relay）
```

`egern.js:701` 是唯一的返回点；`egern.js:140-200` 显示 `http`/`https`/`socks5` 等都被重构成对象。代码里还标注了官方文档地址 `https://egernapp.com/zh-CN/docs/configuration/proxies`（文档站不可达）。

**本仓实测**：
- `converter/producer/egern.go:38` 直接 `surgeLine(p)`，输出 `name = vmess, host, port, username=...`。
- 用 goccy 解析：真实分组产物是**一个多行字符串标量**（`type=string`），根本没有 `proxies` 键；夹具产物在名称以 `@` 开头时直接 `YAML INVALID: '@' is a reserved character`。
- 因此 Egern 拿到的不是「部分字段错误」，而是**没有任何可用节点**。

**为什么测试没发现**：`converter/producer/egern_test.go:16-21` 断言“Egmore 与 Surge 同源，行式格式”，把错误行为固化了。`CLAUDE.md §26.4` 的「Egern 与 Surge 同源」也是错误认知，需要一并更正。

**严重度 P1**（产品完全不可用）。
**最小修复**：重写 `produceEgern` 为 YAML 对象输出（可按官方 `egern.js` 的类型映射），至少输出 `proxies:` + `- <type>: {...}`；同步重写 `egern_test.go` 与记忆库条目。

### 3.8 Shadowrocket（分享路径）—— UNCERTAIN

**实际链路**：Shadowrocket UA 走 `runtimeEncodedTargets`（`app/subscription_target.go:71-84`），由 `serveShareBase64`（`app/share_handler.go:582-635`）读取 `all.yaml` → `producer.Produce(ps, "uri")` → 整体 base64。`produceShadowrocket`（`converter/producer/shadowrocket.go:25-27`）**不在生产链路上**。

**结论**：
- base64(URI 列表) 是 Shadowrocket 的经典订阅形态，但本机无官方文档，无法确认。
- URI producer 只支持 ss / vmess / vless / trojan / hysteria2 / tuic（`uri.go:47-69`），夹具 340 条只输出 258 条，丢 82 条（http 71、anytls 2、hysteria 1、wireguard 3、socks5 5）。其中 HTTP/SOCKS5 是 Shadowrocket 明确支持的。
- vmess JSON 的 `aid` 写成字符串 `"0"`、vless URI 不含 `encryption=none`，各客户端容忍度不同，未实测。

**严重度 P3**（不影响六格式，但会让 Shadowrocket 用户少节点）。
**最小修复**：给 URI producer 补 http/socks5/anytls/ssr（官方 Shadowrocket producer 支持更多协议），或对 Shadowrocket 单独走更完整的 producer。

## 4. 横切问题（跨格式）

### 4.1 传输层降级：19/340 条节点被静默写坏

夹具中非 tcp/ws 传输：grpc 9、http 2、xhttp 8（均为 vless/vmess）。六格式与 URI 产物对它们的行为：

| 传输 | Surge | Loon | QX | sing-box | Egern |
|---|---|---|---|---|---|
| grpc 9 | 不写 `grpc=` | 不写（官方 Loon 也抛错） | 写成 TCP（官方 QX 抛错） | 正确写 `transport.grpc` | 不写 |
| http/h2 2 | 不写 | 不写（官方写 `transport=http`） | 不写（官方写 `obfs=http`） | 正确写 `transport.http` | 不写 |
| xhttp 8 | 不写（Surge 支持 `xhttp=true`） | 不写（官方写 xhttp 参数） | 写成 TCP（官方 QX 抛错） | 不写（sing-box 不支持，应跳过） | 不写 |

后果：客户端拿到「语法完全合法」的 TCP+TLS 行，连接必然失败，且日志里没有任何线索。
**严重度 P2**。**最小修复**：producer 遇到无法表达的传输时整条跳过并计数（与 reality 同一口径），能表达的按客户端语法写出。

### 4.2 REALITY：从「写坏」变成「过度跳过」

历史修复（§37 的 ver2-new-01）把行式 REALITY 一律跳过，方向正确但过头：

| 客户端 | 是否支持 REALITY | 证据 |
|---|---|---|
| Surge | 是（vless RAW/REALITY/Vision、XHTTP+REALITY） | 官方手册 `policies/vless` |
| Loon | 是（`public-key` / `short-id`） | 官方 `loon.js:158-168` |
| Quantumult X | 是（`reality-base64-pubkey` / `reality-hex-shortid`） | 官方 `sample.conf:174,191,233` |
| Egern | 是（`getReality()`） | 官方 `egern.js:729+` |
| Stash | 部分（vless 仅 tcp；anytls 不允许） | 官方 `stash.js:70-80` |

**实测损失**：真实分组里 REALITY 节点 hneko 3/8、mtf 2/8、free-a 30/118、free-b 10/32、all-in-one 35/131。Surge/Egern 产物因此各丢 35 条（all-in-one）。

另一侧：sing-box 对 REALITY 没有无条件启用 uTLS（见 3.3），会被客户端硬拒。两条方向相反，需分别修。

**严重度 P2**。**最小修复**：按客户端能力表输出 REALITY；sing-box 恒写 utls。

### 4.3 hysteria2 混淆（obfs）

- 行式格式一律跳过（`producer.go:621-623`），但 Surge（`salamander-password`）、Loon、QX（`salamander-password`）都支持。夹具 19 条、真实分组若干。
- sing-box 原样透传 obfs 类型，非 salamander/gecko 即整份配置加载失败。
- 官方 Line producer 对不支持的平台是明确丢弃并发警告，我们目前只有一条数量 Warn，客户端侧看不到「为什么少了节点」。

**严重度 P2**。

### 4.4 skip-cert-verify

夹具 119/340 节点为 `true`。行式产物只在 trojan 分支输出（QX 还映射成 `tls-verification=false`）；vmess/vless/hysteria2/anytls 等全部丢失。自签证书服务器会握手失败。
**严重度 P2**。**最小修复**：在每个 TLS 分支统一映射（Surge/Loon `skip-cert-verify=true`，QX `tls-verification=false`）。

### 4.5 转义/引号

- 已修好的部分：换行、逗号、`=`（名称）、`%`、tab（值）都已处理；实测全部行式产物**重复键 0 条**。
- 残留：
  1. **`%2C` 不是通用解码语义**。Surge 手册要求「值含逗号时用双引号」；Loon 语法支持 quoted value；官方 producer 也是加引号。我们统一改成 `%2C`，客户端多半按字面使用 → 密码/SNI 被改。P2。
  2. **`#` 行内注释**：Surge 手册明说支持行内注释（分隔符前至少一个空格），而 113/340 个节点名含 `" #"`。如果 `[Proxy]` 行也走同一注释剥离，这些行会整条损坏。未在真机验证，P2 待验证。
  3. **`|`**：Surge `ws-headers` 用 `|` 分隔多个 header，未转义。P3。
  4. **tab**：`sanitizeLineName` 不处理 tab（值处理了）。P3。

### 4.6 其他字段覆盖

- `udp`：夹具 121/340 为 true；行式只在 ss（Surge/Loon）等少数分支输出。
- `tfo`、`alpn`、`client-fingerprint`：行式基本不输出。
- 这些多为 P3，但会让「能用」的节点在特定应用（QUIC/DNS/UDP）下异常。

### 4.7 不支持协议被静默丢弃

行式 producer 对白名单外的协议直接 `continue`，既不计数也不日志（与 `lineSkipReason` 的计数路径不同）。用户无法从日志判断「这组为什么少了 56 个节点」。
**严重度 P3**。**最小修复**：统一计数并打一条按协议汇总的 Warn。

## 5. 节点丢失统计（当前 producer 代码）

夹具 340 条 / 各真实分组：

| 输入 | 总数 | Surge | Loon | QX | Egern | sing-box | Shadowrocket | mihomo |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 夹具 | 340 | 315 (-25) | 315 (-25) | 317 (-23) | 315 (-25) | 336 (-4) | 258 (-82) | 340 (0) |
| all-in-one | 131 | 75 (-56) | 75 (-56) | 84 (-47) | 75 (-56) | 119 (-12) | 75 (-56) | 131 (0) |
| free-a | 118 | 70 (-48) | 70 (-48) | 76 (-42) | 70 (-48) | 106 (-12) | 65 (-53) | 118 (0) |
| free-b | 32 | 19 (-13) | 19 (-13) | 22 (-10) | 19 (-13) | 32 (0) | 29 (-3) | 32 (0) |
| hneko | 8 | 5 (-3) | 5 (-3) | 5 (-3) | 5 (-3) | 8 (0) | 8 (0) | 8 (0) |
| mtf | 8 | 6 (-2) | 6 (-2) | 6 (-2) | 6 (-2) | 8 (0) | 8 (0) | 8 (0) |

**Surge/Egern 损失分解**（以 all-in-one 为例，56 条）：
- 35 条 REALITY（Surge 实际支持）
- 21 条协议不在本仓白名单：anytls 9、hysteria v1 5、wireguard 7（其中 anytls/wireguard Surge 实际支持）
→ 真正「客户端不支持」的只有 hysteria v1 的 5 条。

**QX 损失分解**（47 条）：35 REALITY + hysteria 5 + wireguard 7。
**sing-box 损失分解**（12 条）：hysteria 5 + wireguard 7，两者 sing-box 都支持。
**Shadowrocket 损失**：全部为 URI producer 未实现的协议（http 27、anytls 9、socks5 8、hysteria 5、wireguard 7）。

> 结论：绝大多数丢失不是客户端能力所限，而是本仓 producer 白名单/跳过规则过窄，或字段没写。

## 6. 严重度排序与最小修复清单

| 优先 | 问题 | 位置 | 最小修复 |
|---|---|---|---|
| **P1** | Egern 产物不是 Egern 格式（行式文本进 YAML） | `converter/producer/egern.go:14-49`、`egern_test.go` | 改成 `proxies:` + 按类型键控的 YAML 对象；更新测试与 CLAUDE.md §26.4 |
| **P1** | Surge 产物无 `[Proxy]` 分节 | `converter/producer/surge.go` | 加分节头（或明示为片段） |
| **P1** | sing-box 硬拒：未知指纹、REALITY 无 utls、`spider_x`、坏 obfs、TUIC v4 | `converter/producer/singbox.go:176-186,206-250` | 白名单/恒 utls/删 spider_x/校验/跳过 |
| **P1** | QX vless 用 `flow=`（应 `vless-flow=`） | `converter/producer/qx.go:116-121` | 改键名 |
| **P1/P2** | QX trojan/anytls 缺 `over-tls=true` | `qx.go:103-110,142-146` | 补字段 |
| **P1** | http/socks5 的 TLS 丢失（Surge 应 `https`/`socks5-tls`，Loon 应 `https`，QX 应 `over-tls=true`） | `surge.go:138-147`、`loon.go:139-154`、`qx.go:129-140` | 按客户端类型名/参数映射 |
| **P2** | REALITY 过度跳过（四个行式格式） | `producer.go:608-625` | 按客户端能力输出 |
| **P2** | 非 ws 传输静默降级 | `surge.go`、`loon.go`、`qx.go`、`egern.go`、`singbox.go` | 能表达就写，不能表达就跳过并计数 |
| **P2** | `skip-cert-verify` 只在 trojan 输出 | 四个行式 + sing-box | 每个 TLS 分支统一映射 |
| **P2** | Loon ss obfs 键名（`obfs=` → `obfs-name=`） | `loon.go:63-64` | 按 Loon 语法输出 |
| **P2** | Stash 字段口径（hysteria2 auth、sni→servername 等） | `stash.go:18-48` | 加 Stash 专用清洗层 |
| **P2** | QX vmess method 映射 + aead | `qx.go:112-114` | 复用 `formatQXVmessMethod` 的映射 |
| **P2** | 值含逗号用引号而非 `%2C` | `producer.go:178-191` | Surge/Loon 改双引号并转义引号/反斜杠 |
| **P2** | hysteria2 obfs 在支持的平台被跳过 | `producer.go:621-623` | 按平台补字段 |
| **P2** | sing-box xhttp 静默降级 | `singbox.go:252-292` | 整条跳过并计数 |
| **P3** | `#` 行内注释风险 | `producer.go:138-152` | 名称中的 `#` 转义或真机验证后加测试 |
| **P3** | udp/tfo/alpn 不输出、协议丢弃无日志 | 各 producer | 统一能力表与计数日志 |
| **P3** | Shadowrocket URI 覆盖不足 | `uri.go:47-69` | 补协议或改走完整 producer |

## 7. 已确认没问题 / 不要重复上报

- `mihomo.yaml` / `all.yaml` 的 proxies：mihomo 340/340、297/297 全部解析成功。
- 行式产物的**重复键**：当前夹具输出 0 条（QX 的 `obfs=` 重复已在 `appendQXWS` 修好）。
- 换行/逗号/`%`/`=` 造成的**行注入**：`sanitizeLineName` / `sanitizeLineValue` 已覆盖，实测无伪造代理行。
- YAML 侧的引号：goccy 会对含 `# `、`: ` 等名称自动加引号（实测 `name: "防范境外势力渗透 #1"`）。
- QX 片段形态：官方 `server.snippet` 证明裸 server 行是合法的远程资源内容。
- sing-box 顶层只有 `outbounds`：`sing-box check` 接受，不要求 inbounds/route。

## 8. 受限与未验证项

1. Stash / Loon / Egern 官方文档站不可达，结论主要依据 Sub-Store 官方 producer（C 级）。
2. 无真实客户端，所有「客户端是否会拒绝」的最终判定只能是文档/源码级。
3. Surge 裸行文件在真机上的行为、`#` 行内注释是否作用于 `[Proxy]`：均需真机验证。
4. Shadowrocket 的订阅格式没有可取得的官方文档。
5. mihomo 整份配置解析因工具链链接问题未能运行（proxies 已逐条验证）。
6. sing-box 的「App 能否导入 outbounds-only JSON」属应用层，未验证；核心层已验证。

## 9. 证据索引

### 客户端官方资料（A/B）
- Surge Manual：`https://manual.nssurge.com/profile/format.html`、`.../policies/{overview,shadowsocks,vmess,vless,trojan,hysteria2,http,socks5}.html`
- Quantumult X 官方示例：`https://cdn.jsdelivr.net/gh/crossutility/Quantumult-X@master/sample.conf`（`[server_local]` 179 行起；`vless-flow` 233；trojan over-tls 251；anytls over-tls 264；salamander 283）、`server.snippet`、`server-complete.snippet`
- sing-box v1.14.10 源码：`option/tls.go:247-256`、`common/tls/utls_client.go:390-420`、`common/tls/reality_client.go:57-59`、`option/hysteria2.go:207-232`、`option/v2ray_transport.go:85-115`
- mihomo v1.19.34：`adapter/parser.go:11`、`adapter/outbound/{vmess,vless,hysteria2}.go`

### 上游 Sub-Store producer（C）
路径前缀 `D:/newC/work/fuwuq/.claude/worktrees/feat+substore-go/_ref/substore/backend/src/core/proxy-utils/`
- `producers/egern.js:701`、`producers/utils.js:217-237`
- `producers/loon.js:158-168,248-254,593-599,731-733,918+`
- `producers/qx.js:325,547,583`、`producers/vmess-security.js:61-65`
- `producers/stash.js:33-50,70-80,106,181,224`
- `producers/sing-box.js:303-319,384-392,1059+,1645-1650`
- `parsers/peggy/{loon,qx}.js`

### 本仓代码（行号）
- `converter/producer/producer.go:138-191`（转义）、`:608-625`（行式跳过）
- `converter/producer/surge.go:56-170`
- `converter/producer/loon.go:52-174`
- `converter/producer/qx.go:54-158`
- `converter/producer/singbox.go:170-292`
- `converter/producer/stash.go:18-49`
- `converter/producer/egern.go:14-49`
- `save/multiformat.go:20-31,77-81`
- `app/subscription_target.go:23-44,71-84`
- `app/share_handler.go:582-635`

### 实测命令摘要
- mihomo：临时模块调用 `adapter.ParseProxy` 于 340 条夹具 + 297 条真实分组节点 → 0 失败。
- sing-box：`go build -tags "with_quic with_utls" github.com/sagernet/sing-box/cmd/sing-box`；`sing-box check -c <每份产物>` → 5 组真实产物全 0；构造样本的错误原文见 3.3。
- YAML：goccy `Unmarshal` → `stash.yaml`/`mihomo.yaml` 合法；`egern.yaml` 为字符串标量或直接非法。
- 行式扫描：5 组产物重复键 0、伪造行 0。

# 规则模板与预设

本页说明 `mihomo.yaml` 里的分流规则从哪里来、八种预设各加载什么、如何覆盖，以及出错时会发生什么。

## 预设从哪选

组配置的 `rule-preset` 决定模板，默认 `mrs`：

| 预设 | 加载的模板 | 说明 |
| --- | --- | --- |
| `pro_full` | `Mihomo-Rules-126.yaml` | 完整模板，126 策略组，含流媒体与 AI 分流 |
| `pro_lite` | `Mihomo-Rules-Lite-CDN.yaml` | 精简策略组 |
| `acl4ssr` | `ACL4SSR_Online_Full.yaml` | 经典 ACL4SSR 在线全量规则集（旧默认，见下方注意） |
| `direct_pure` | 无 | 纯节点直通，不注入任何策略组 |
| `custom` | `overwrite-url` 指定的模板；未填则 `Mihomo-Rules-CDN.yaml` | 自定义模板 |
| `mrs` | `Mihomo-Base.yaml` 骨架 + `RulePack-MRS.yaml` | **默认**。MetaCubeX 官方 MRS 规则包，加载最快 |
| `sukka` | 骨架 + `RulePack-Sukka.yaml` | SukkA 自家规则集，另补少量 MetaCubeX 的 mrs 分类（`ai_global`、`google-gemini`、`steam_cn`、`games_cn`、`dev_cn`、`finance_cn`、动画四类等）。SukkA 自身无 `@cn` 概念，故这些子集直接引 MetaCubeX 同源数据 |
| `minimal` | 骨架 + `RulePack-Minimal.yaml` | 零第三方依赖，只用内置 GEOIP/GEOSITE |

取值大小写与首尾空白不敏感，空值回落默认。保存配置时写入未知预设会直接返回 400，并列出上面八个合法值；运行期不会再静默落回 126 模板。

## 三套自组装预设该选哪个

`mrs` / `sukka` / `minimal` 共用同一份骨架，差别只在规则来源与是否联网下载。实际选择看三件事：

| 你的情况 | 建议 | 理由 |
| --- | --- | --- |
| 一般使用、想少操心 | **`mrs`**（默认） | 规则来自 MetaCubeX 官方仓库，日更、体积小、用二进制格式加载最快；类目覆盖最全 |
| 机场/网络常年不稳、下载规则常失败 | `sukka` | 主体规则来自 `ruleset.skk.moe`，另补少量 MetaCubeX 分类；源不同可绕开某一家抽风 |
| 设备存储紧张、或不想让客户端联网抓规则 | `minimal` | **零外部下载**，全部用客户端内置的 `geosite.dat` / `geoip.metadb`；代价是类目粒度比另两套粗 |
| 想要某个旧模板的组名习惯 | `pro_full` / `pro_lite` / `acl4ssr` | 保留可选，但 `acl4ssr` 的 AI 规则顺序有已知缺陷（见下） |

三套都需要客户端能拉到 `geosite` / `geoip` 数据（骨架里 `geo-auto-update: true` 会自动下载），
`minimal` 相对只是不下载**规则包**。

## `mrs` 的完整规则顺序

排错时按这张表对照：mihomo 严格「首条命中即终止」，位置错一条就会静默影响后续全部流量。

| # | 规则 | 目标 | 为什么在这个位置 |
| --- | --- | --- | --- |
| 1 | `ads` | 🚫 广告拦截 | 广告域名宜最先拒掉，避免先被别的组收走 |
| 2 | `bilibili` | DIRECT | 国内视频，直连更快 |
| 3 | `httpdns_cn` | DIRECT | HTTPDNS 绕过系统 DNS 直请 IP，判给代理会让视频与微信异常 |
| 4 | `tracker` | DIRECT | BT 站点，走代理会被机场判滥用 |
| 5-8 | `ai-providers` / `google-gemini` / `ai_global` / `openai` | 🤖 AI服务 | 必须早于通用 `google` 与 `cn` 直连，否则 gstatic 被直连抢走 |
| 9-13 | `steam_cn` / `microsoft_cn` / `games_cn` / `dev_cn` / `finance_cn` | DIRECT（`games_cn` 归 🎮 游戏） | 国内可直连子集，必须早于对应的泛集 |
| 14 | `google` | 🔍 谷歌 | 通用 Google 服务 |
| 15-18 | `youtube` / `netflix` / `spotify` / `tiktok` | 🎬 流媒体 | 流媒体要看出口地区 |
| 19 | `twitter` | 节点选择 | — |
| 20-21 | `telegram` / `communication` | 📲 电报 | `communication` 在 `telegram` 之后：它自身含电报域名 |
| 22-23 | `scholar` / `crypto` | 节点选择 | 纯海外资源，国内无可用镜像 |
| 24-27 | `bahamut` / `pixiv` / `abema` / `ehentai` | 🎬 流媒体 | 动画类站点 |
| 28-29 | `github` / `steam` | GitHub / Steam | 独立品牌组，不被合并组收走 |
| 30-32 | `apple` / `microsoft` / `onedrive` | 🍎 苹果 / 🪟 微软 | — |
| 33 | `cn` | DIRECT | 国内域名直连，排在所有专项之后 |
| 34-36 | `private_ip` / `cnip` / `GEOIP,CN` | DIRECT | IP 类规则，一律带 `no-resolve` |
| 37 | `MATCH` | 节点选择 | 兜底，必须是最后一条 |

`MATCH` 之后写任何规则都不会生效，且不报错 —— 这是最容易犯的静默错误。

## 三套自组装预设的共同行为

`mrs` / `sukka` / `minimal` 共用同一份 `Mihomo-Base.yaml` 骨架，只替换 `rule-providers` 与 `rules` 两段，因此三者行为一致的部分如下：

**AI 专项排在通用 google 与直连之前。** `mrs` 的顺序是 `ai-providers` → `google-gemini` → `ai_global` → `openai`
→ 通用 `google` → 直连 `cn`；`sukka` 是 `ai_global` → `google-gemini` → `sukkA_ai`；
`minimal` 是 `openai` → `category-ai-!cn` → `google-gemini`。三者都排在 `cn` 直连之前。这条顺序是修 AI Studio 的关键：
`acl4ssr` 把 `GoogleCN`（直连清单）排在 AI 规则之前，而该清单含 `www.gstatic.com`、`fonts.gstatic.com`、`update.googleapis.com`，
于是 AI Studio 的静态资源与接口被提前直连，表现为「页面框架出来了、内容加载不全」。自组装预设把 AI 专项抢在前面，并用 `google-gemini`
覆盖 `aistudio.google.com`、`antigravity.google`、`antigravity*.googleapis.com`、`cloudcode-pa.googleapis.com`。

`ai_global`（MetaCubeX 的 `category-ai-!cn`，253 条）覆盖 Claude、Perplexity、Copilot、Grok、Midjourney 等。
只有 `google-gemini` 与 `openai` 时这些服务没有专属规则，会掉进 `MATCH` 兜底，被当成普通流量走默认节点。

**国内可直连的子集（`@cn`）排在对应泛集之前。** `steam@cn`、`microsoft@cn`、`category-dev@cn`、
`category-finance@cn` 指向 `DIRECT`，`category-games@cn` 指向 `🎮 游戏`。`mrs` 与 `minimal` 五类都有；
`sukka` 只补 `steam_cn`、`games_cn`、`dev_cn`、`finance_cn`，没有 `microsoft_cn`。
若排在泛集之后，先被 `steam` / `microsoft` / `category-dev` 收走就会绕一趟代理。
**不要抄 `GEOSITE,geolocation-!cn@cn`**：该分组只在原版 v2fly 存在，MetaCubeX（Loyalsoldier 分支）返回 404，
必须像上面这样逐个子集写，否则是一条静默失效的规则。

**BT 与 HTTPDNS 排在最前，只给 `DIRECT`。** `category-public-tracker`（BT 站，走代理会被机场判滥用封号）
与 `category-httpdns-cn`（百度/微信/阿里/爱奇艺的 HTTPDNS，绕过系统 DNS 直请 IP）若排在代理规则之后会被截走，
表现为视频与微信异常。

**`communication` 必须排在 `telegram` 之后。** 该分类自身含 `telegram.org` / `t.me` / `tdesktop.com`，
排前面会先收走电报流量；两者目标组相同，但 `telegram` 专用集更精确。

**GitHub 与 Steam 是独立品牌组。** 它们不再被「代码托管」「游戏」「微软」等中文合并组收走。骨架的 `GitHub` 组默认给 `节点选择` 与 `DIRECT`，
`Steam` 组默认 `DIRECT` 优先（商店与下载在国内直连通常更快，社区与创意工坊再手动切代理）。

`mrs` / `sukka` / `minimal` 走「骨架 + 规则包」：骨架不含 `proxy-providers`，节点以 `proxies` 内联写入，策略组用 `include-all` 匹配，产物里不会出现带凭据的远端直链。其余预设是整份模板；仅 `pro_full` 的 126 模板通过 `{{ProviderURL}}` 引用本组产物，`pro_lite`、`acl4ssr` 与 `custom` 默认回退的 CDN 模板不含 provider 直链，节点由保存层内联写入。

骨架的 `tun` 段对三者共同生效，两处默认值不是随手填的：

- `stack: mips`。官方文档明确「打开了防火墙时无法使用 `system` 与 `mixed` 协议栈」，而 `mixed` 是 TCP 走 `system`、
  UDP 走 `gvisor`，TCP 侧仍依赖内核栈——用户开着 Windows 防火墙时 TUN 会直接失效。`mips` 是 mihomo 自研 IP 协议栈，
  不依赖内核栈。这份骨架定位是「发给别人用的客户端配置」（`allow-lan: false`、面板只监听回环），
  不该要求接收方先去改防火墙。
- `dns-mode: hijack`。留空时官方行为随平台而异：Windows/Linux 在启用 `auto-route` 时默认 `hijack`，macOS 默认 `disabled`。
  于是同一份配置在 macOS 上不会把 tun 地址设为系统 DNS，表现为「TUN 开了但部分应用不走代理」。

## 地区节点组的匹配规则

13 个地区组用 `filter` 正则从全量节点名里挑节点，`其他节点` 用对应的 `exclude-filter` 收剩下的。
国家码一律写成 `\bxx\b`，不能写裸 `us` / `de` / `ca` 这类两字母码：

```
Russia     含 us（词尾）  → 被收进美国组
Australia  含 us（词中）  → 被收进美国组
Belarus    含 us（词尾）  → 被收进美国组
Denmark    含 de          → 被收进德国组
```

后果是 url-test 在错误的池里挑「最快」，用户选「美国节点」实际可能走俄罗斯；
同时 `其他节点` 的 `exclude-filter` 用同一套裸码，会把这类节点从正确的地区组排除。

命中形态包括两字母码独立成词（`US²_5`、`US-01`、`us-node`）、国旗 emoji、中文国家名（`美国`）；
部分地区组还带英文国名或别名（如 `united states`、`japan`、`hong`）。`USnode` 这类粘连写法不会命中。

## 模板来源的优先级

整份模板预设（`pro_full`、`pro_lite`、`acl4ssr`，以及未填 `overwrite-url` 的 `custom`）可能来自多个位置，取用顺序如下：

1. 全局 `mihomo-overwrite-url`（若配置且可拉取）；
2. `output/` 下的同名模板文件（会遮蔽内置版本，日志会给出警告）；
3. 程序内嵌的 `assets/` 模板（容器镜像里也一定有）；
4. 以上都失败时的 HTTP 自拉兜底。

`mrs`、`sukka`、`minimal` 固定使用编译期嵌入的骨架与规则包，不读取 `mihomo-overwrite-url` 或 `output/` 同名文件；`custom` 填了 `overwrite-url` 时直接拉取该地址（只接受 `http` / `https`）。整份模板清单见仓库 `assets/` 目录；复制模板到 `output/` 只对上面列出优先级的整份模板预设生效，下次检测生效，无需重启。

## 占位符与凭据

- 整份模板里的 `{{ProviderURL}}` 会被替换为本组产物的直链。
- 替换后若仍残留任何 `{{...}}`，本次 `mihomo.yaml` 会降级为本轮的纯节点列表（与新的 `all.yaml` 同代），日志给出错误；上一版保留为 `mihomo.yaml.prev`。
- 模板含 `{{ProviderURL}}` 而 `public-url` 不合规（或无法推导出可用地址）时，渲染直接失败，不会写出半截配置。
- 落盘的 `mihomo.yaml` **不含订阅凭据**：写盘后会剥离 provider 直链里的 token。客户端下载时，网关按当前 `subscription-key` 重新注入，并优先使用 `public-url`；未配置时按可信反代头、协议与请求 Host 自适应。因此 `mihomo.yaml` 可以安全地经分享码分发。

## 覆盖：rule-overrides

组配置的 `rule-overrides`（WebUI 抽屉「分流模板」分区）可以微调预设：

```yaml
rule-overrides:
  providers:
    google:            # provider 名；只合并写出的字段
      interval: 3600
  rules:               # 非空时整段替换预设 rules
    - DOMAIN-SUFFIX,example.com,DIRECT
    - MATCH,节点选择
```

- `providers` 按名浅合并，只允许 `type` / `behavior` / `format` / `url` / `interval` / `proxy` / `path` / `header` 字段；未知字段在装配期报错，不会静默写进产物。
- `rules` 非空即整段替换预设的 `rules`。

## 落盘前的校验

模板合并后、写盘前会做一次结构校验，失败时：

- `mihomo.yaml` 降级为本轮的纯节点列表（与新的 `all.yaml` 同代），日志报错；
- 上一版 `mihomo.yaml` 保留为 `mihomo.yaml.prev`（再上一版为 `.prev2`）。

刻意不保留旧 `mihomo.yaml`：它属于上一代产物，与新写出的 `all.yaml` 混用会出现
策略组引用旧节点、provider 直链跨代的矛盾。要么同代，要么留备份，不做跨代拼接。

校验项包括：占位符残留、`RULE-SET` 引用了不存在的 rule-provider、策略组引用不存在的 provider 或节点、`MATCH` / `RULE-SET` 的目标组不存在。错误信息会指名具体条目。

三套自组装规则包另有几条写进测试的顺序约束，改动规则时会直接被拦下：

- `MATCH` 必须是最后一条。mihomo 严格首条命中即终止，`MATCH` 无条件匹配所有剩余流量，
  **写在它后面的任何规则永远失效，且不报任何错误**。
- 域名类规则先于 IP 类规则。域名命中即可判给代理、无需解析；`GEOIP` 必须先拿到真实 IP。
  局域网段（`IP-CIDR,127.0.0.0/8`）按设计就该最前，不受此约束。
- `RULE-SET` 形式的 IP 规则一律带 `no-resolve`。fake-ip 下不带 `no-resolve` 会白等一次本地解析，
  若判给代理则节点侧再解析一次，同一域名被解析两次。

## 备份

组产物内容变化时，任一被改写的组文件都会保留上一版 `.prev` 与再上一版 `.prev2`（最近两版）。这是产物备份，与配置文件的 `.bak` 是两套语义。

## 自定义模板

1. 组配置 `rule-preset: custom`；
2. 在 `overwrite-url` 填模板地址（只接受 `http://` / `https://`）。

也可以不填 `overwrite-url`，此时使用内置的 `Mihomo-Rules-CDN.yaml`。模板写好后建议先在抽屉里用「测试导入」预检，渲染错误会直接显示，不必等整轮检测。

## 无头修改

```bash
subctl set groups.0.rule-preset mrs
subctl presets
```

`presets` 会列出八个预设与每组当前生效的预设。详见 [subctl 无头运维](subctl)。

# CLAUDE.md — SubMatrix 工程记忆库

仓库 `github.com/Wenaixi/submatrix`，镜像 `wenxiloveyou/submatrix:latest`。
高性能订阅拓扑矩阵与节点检测筛选工具，Go 1.24+
（`go.mod` 声明 1.27 走 `GOTOOLCHAIN=auto`）加 React 18 SPA，单二进制部署。

本文按主题组织，不按日期堆叠。每节记录的是「现状是什么、为什么是这样、以后改这块别踩什么」。

---

# 一、架构与核心机制

## 1.1 模块划分

| 包 | 职责 |
|---|---|
| `config` | 配置定义、组解析、字段迁移 |
| `check` | 测活、测速、媒体检测、重命名、统计 |
| `save` | 产物落盘（YAML 与六种格式） |
| `proxy` | 订阅拉取、解析、去重、代理策略 |
| `app` | HTTP 服务、鉴权、定时调度、分享 |
| `converter` | 本地格式转换内核（`model`/`parser`/`producer`/`processor`/`script`） |
| `webui` | 内嵌前端与模板 |
| `utils` | 共用工具 |

## 1.2 按组独立检测 + priority 串行

`app.checkProxies` 的组循环：`ResolveAllGroups` → 按 priority 排序 → 逐个
`check.CheckGroup(grp)` → `save.SaveGroup(grp, results, historyPool)`。

- `CheckGroup` 用 `proxy.FetchGroupProxies` 拉本组 URLs，不再走全局 GetProxies
- 相对路径 URL（`/group/x/all.yaml`）由 `expandGroupRelativeURL` 拼接成
  `基准地址 + token`：基准优先 `public-url`，为空回退 `http://127.0.0.1:<listen-port>`
- 组内跨 URL 按 `GenerateProxyKey` 去重，同 IP 不同账号保留

早期 commit `0343058` 曾实现「按组独立流水线」，同日的 `f2109d6` 重构时整段删除，
`SaveGroupConfig` 一度成为孤儿函数。现在的形态是「全局检测一次 + 按组切分落盘」被
「按组独立检测」取代的第三版，以本段为准。

## 1.3 过滤双轨制

`FetchGroupProxies` 不丢弃被 `filter-protocols` 过滤的节点，而是打 `skipped: true` 标记。
`distributeJobs` 遇到 `skipped` 直接放行（不测活不测速），与免检直通同一条路径。

落盘分层：

| 文件 | 内容 | 零可用时 |
|---|---|---|
| `all.yaml` | 已检测存活节点，客户端直用 | 已有文件不覆盖，不存在则写空列表 |
| `all-raw.yaml` | 全量原始，含 skipped | 照常写 |
| `mihomo.yaml` | 融合规则，只含已检测 | 同 `all.yaml` |
| `history.yaml` | 历史评分池 | 照常写 |
| `nodes-view.json` | 前端明细，含 state 与 reason，不含凭据 | 照常写 |

`filter-protocols` 置空就是全部节点都检测落盘。

## 1.4 三种节点状态

| 状态 | 含义 | 进 all.yaml | 能否恢复 |
|---|---|---|---|
| `alive` | 测活通过、速度达标、协议允许 | 是 | — |
| `skipped` | 协议命中 `filter-protocols` | 否 | 改 filter-protocols 重跑 |
| `slow` | 速度低于 `min-speed` | 否 | 改 min-speed 重跑 |
| 死亡 | 测活失败 | 否 | 硬删除，永久消失 |

死节点在 `check/check.go` 的 `alive_fail` 分支 `job.Close() + continue` 之后就不存在了，
它从不进 `resultChan`，因此在任何产物与接口里都看不到。这是「存活过滤等于硬删除」的实现方式。

`save.go` 判状态时 `_state` 优先，缺失则回退看旧的 `skipped: bool`。两套标记并存是因为
`_state` 是后来加的（带可读原因），历史产物与部分测试只带 `skipped`。只认 `_state`
会让这些节点被误判成 alive（`TestSaveGroupAllSkipped` 就是因此失败的）。

`_state` / `_state_reason` 是内部标记，`stripInternalState` 在写 `all.yaml` / `all-raw.yaml`
前剥离。这两个文件经 `share_handler.go` 可对外分享，不能泄漏内部字段。

## 1.5 命名链路

三个子项独立生效，没有总开关，优先级 `unify-name > enhanced-tag > node-prefix`：

| 键 | 默认 | 行为 |
|---|---|---|
| `unify-name` | false | 基础名 = `node-prefix` 或 `name`，序号由 `RenameDuplicateNodes` 补 `-N`；开启时跳过后缀 |
| `enhanced-tag` | false | 国旗加国家角标加 `_N`，唯一消费位置码的分支 |
| `node-prefix` | 空 | 加在最终名字最前 |
| `suffix` | 空 | 追加 `\|后缀`，只影响节点名，不写 `sub_tag`，不参与组匹配 |

全关就保持机场原始名。标签顺序：速度 → 平台 → 后缀 → ISP。

```
原始名 raw_name（updateProxyName 开头先保存）
   ↓
switch：
   ├─ UnifyName    → node-prefix || name
   ├─ EnhancedTag  → 国旗 + 角标 + _N
   ├─ NodePrefix   → node-prefix + 原始名
   └─ 全关         → 原始名
   ↓
追加标签：速度 / 平台 / 后缀（UnifyName 时跳过）/ ISP
   ↓
save 层 RenameDuplicateNodes 补序号
```

三条容易踩的实现细节：

1. `RenameDuplicateNodes` 必须作用于主产物。它原先只在历史池用，主产物 `proxiesList`
   从不做名称唯一化。统一命名一开，同组节点基础名全同，不补这步就出现一堆无法区分的同名节点。
   位置在 `SuccessLimit` 截取**之前**。
2. `raw_name` 在重命名之前捕获，否则覆盖后拿不到机场原名。`raw_name` 已在
   `sanitizeProxyForYAML` 的字符串白名单内。
3. 节点明细在「节点分组」页，不是「节点统计」页。每个组卡片下方就地展开（复用
   `/api/nodes-view`），改完组配置能立刻对比。

`needLocInfo` 触发条件（`check.go:1339`）：`ISPCheck || MediaCheck || (EnhancedTag && !UnifyName)`。
UnifyName 与 NodePrefix 纯拼串，不需要位置查询，省一次网络往返。

`AppendOriginalName` 已删除。后端从无消费点，历史只剩注释说明「国旗加原名滚雪球」的叠字 bug，
`raw_name` 字段承担溯源。

## 1.6 组名模型

| 字段 | 语义 | 约束 |
|---|---|---|
| `name` | 唯一标识：目录 `output/groups/<name>/`、端点 `/group/<name>/all.yaml`、provider 直链 | `^[A-Za-z0-9_-]+$`，唯一非空 |
| `remark` | 中文备注，纯展示 | 任意字符，可空，不参与任何兜底 |

`display-name` 已删除，值迁入 `remark`。现有 5 个 slug（hneko / mtf / free-a / free-b / all-in-one）
全部不变，因此客户端订阅链接与组间聚合引用都不受影响。

改名会断链：`name` 一旦被客户端引用，修改会让 `/group/<name>/` 全部 404，改前确认无外部引用。

## 1.7 报告统计口径

地区分布与协议分布的权威不变式（改任何统计口径后都要跑）：

```
sum(geography_distribution) == alive_count
sum(protocol_distribution)  == alive_count
```

两条都过，才证明每个节点恰好被计入一次地区、一次协议。这是发现「静默丢节点或重复计数」
最便宜的手段。

去重语义：

- 同一物理节点被多个组引用只算一次（free-a / free-b / all-in-one 共享源，重复率约 47%）
- 同 IP 不同凭据保留为不同节点。`GenerateProxyKey` 含密码或 UUID，这是刻意的：
  不同账号限速限流量独立，合并会少算真实可用节点

`per_group_geography` 是另一个口径：每组内部各自去重、组间不去重，所以
`各组 alive 之和 > 全局去重 alive_count`。实测 5 组之和 647 对全局去重 338，差值 309 是共享节点。
若哪天各组之和等于全局数，反而说明组归属记录失效，要查 `Groups` 有没有写进去。

`sub_url` 与 `SubStats` 的键是两个不相交的集合，混用会让所有源掉进 `subs_ranking_bad`：

- `SubStats` 的键 = 本组拉取过哪些 URL（聚合组拉的是前组产物地址）
- 节点的 `sub_url` = 该节点来自哪个原始订阅源

正确做法：`subs_ranking` 用各组算好的 `subAnalysis` 累积（`mergeSubAnalysis`，同 URL 取较大者），
只有 `global_analysis`（地区、协议、解锁）才用全局去重节点重建。边界：
地区分布必须去重，订阅源排行不能去重（每个源要独立评估，聚合源贡献不能被抹掉）。

---

# 二、检测与产物

## 2.1 测速地址为空导致节点全灭（2026-11-14，commit dae862b）

症状：`check-speed: true` 的组恒 0 可用，`false` 的组有一批。日志关键行
`随机选择的测速URL  url=""`。

根因：`config.yaml.example` 写着「speed-test-url 留空关闭测速」，但 `CheckSpeed`
没实现该语义，空值时仍发 `GET ""`，请求发出后必然失败，节点判 `speed_fail` 后丢弃。
叠加因素：`fastSpeedTestURLs` 可能为空数组，`init()` 里 `testURLs` 保持 nil，`random` 也失效。

三层修复：

1. `CheckSpeed` 入口：URL 为空直接返回 `(0,0,nil)`
2. `speed.go` 的 `init()`：`fastSpeedTestURLs` 为空时回退静态 `SpeedTestURLs`（69 条）
3. `ResolveGroup`：`SpeedTestURL` 为空时强制 `CheckSpeed = false`，放在所有组级覆盖之后，
   前端点开也被兜住，`min-speed > 0` 时同样安全

附带修复（测试会污染生产代码）：`TestAggregateSpeedResults` 直接写
`check/platform/speed_var.go`，网络受限时聚合结果为空会把 24 条精选 URL 覆盖成空数组
（该文件头写着 DO NOT EDIT，测试自己在 EDIT 它）。已加三道保护：`GENERATE_SPEED_URLS=1`
环境变量门控、聚合结果不足现有列表一半拒绝覆盖、写临时文件后原子 rename。
验证方式：跑测试前后 `md5sum check/platform/speed_var.go` 应一致。

端到端：hneko 组（`check-speed: true` 加空 `speed-test-url`）修复前 0 可用，修复后 6 可用。

`ensureSpeedTestURL` 迁移：配置里完全没有该键、或键存在但值为空时补 `random`
（内置 69 条地址随机挑），启动即落盘，页面打开就是已保存状态。用户显式写成 `''`
或具体地址视为有意选择，不覆盖。

## 2.2 报告 YAML 手工拼接被引号截断，前端统计全 0（2026-11-16）

症状：WebUI 分析页所有卡片 0，顶部「上次检测时间」却正确。

判据：「时间对、其它全 0」等于接口通了但 `report_data` 缺失，不是检测失败。
直接 curl `/api/analysis-report` 看有没有 `report_data` 键即可确诊。

两层根因：

1. `stats/subs-analysis.yaml` 的 `error:` 字段手工拼引号
   （`WriteString("    error: \"") + ErrMsg + WriteString("\"")`），而 `ErrMsg`
   常是 Go 标准库错误文本，形如 `Get "https://...": EOF`，自带双引号。YAML 读到内层
   第二个 `"` 就认为字符串结束，后面成非法结构，整份文件解析失败
2. `getAnalysisReport` 解析失败走兜底只返回 `{"report": 原文}`，前端只认 `report_data`，
   于是卡片空白

修法：YAML 里所有用户或系统来源的字符串一律 `strconv.Quote`，不要手工包引号。
`url:` 字段尤其要注意，URL 里的 `#` 在 YAML 中是注释起始符，组间引用的
`/group/x/all.yaml#tag` 不 Quote 会被截断。`buildRemoteSubsYAML` 早就正确用了
`strconv.Quote`，只是 `saveDetailedAnalysis` 里漏改。

改完统计输出不能只看文件像不像（肉眼看是合法 YAML 也可能解析失败），
必须真跑 `goccy/go-yaml` 的 `Unmarshal`，或 curl 接口确认返回体含 `report_data`。

## 2.3 复合角标导致地区重复计数（2026-11-17）

症状：每轮日志都有 `地区统计不一致 total=X countries_sum=X+2 diff=2`，稳定 2 不是竞态。

定位靠一条「只在总和确实不一致时才跑」的逐节点自检（正常零开销，异常打印每个不合格节点），
一次端到端检测就打出元凶：

```
单个节点地区计数不对称 name=🇺🇸US¹-US⁰_1|免费A type=http total=1 countries_sum=2
```

根因：机场用复合标注表达「主状态 + 附加状态」，`🇺🇸US¹-US⁰` 表示「CF 一致（¹）
但 IP 不一致（⁰）」。四条角标正则各自独立匹配，`US¹` 命中 `reCFConsistent`、
`US⁰` 命中 `reCFInconsistent`，同一节点给 `Countries` 加了两次。

修法：抽 `classifyByTag(name)`，四类互斥只取第一个命中，按信号强度排序
`block(⁻¹) > incon(⁰) > consistent(¹⁺) > nonCF(²)`。

此前穷举测试没抓到的原因：只用了单角标命名（`US⁰`、`SG¹⁺`、`TW²`），从没构造
`XX¹-XX⁰` 这种双段复合格式。解析类测试要覆盖格式的组合与嵌套，不只是单一形态枚举。

同轮用「和 == Total」校验还抓出两个静默错误：

1. **海盗旗节点静默消失**（差 12）。`🏴‍☠️` 是多码点组合 emoji，`reFlag` 只匹配
   两个区域指示符，海盗旗不在范围，`Total` 加了 `Countries` 没加。修法：无角标也无国旗时
   显式记入 `Countries["Unknown"]`
2. **`⁰` 节点重复计地区**。`reCFConsistent` 的范围 `[\x{00B9}\x{00B3}-\x{2079}\x{207A}]`
   里，U+2070（⁰）正好落在 `\x{00B3}-\x{2079}` 内，被两条正则各加一次。
   修法：范围拆成 `[\x{00B9}\x{00B3}-\x{206F}]|[\x{2071}-\x{2079}]|[\x{207A}]`，排除 U+2070

## 2.4 地区分布按组筛选（2026-11-17）

`globalAliveNode` 加了 `Groups []string`，记录该物理节点被哪些组引用。
`CollectGroupAliveNodes(results, groupName)` 在节点已存在时只追加组名、不重复计数。
这是必需前提，原结构只有 `{Name, Type, Speed}`，拿不到组归属。
`WriteGlobalAnalysisReport` 累加全局统计的同时按 `Groups` 为每组各算一份 `AnalysisStats`，
写进 `per_group_geography`。前端 `AnalysisView` 顶部下拉切换，4 维指标、地图、地区列表、
协议分布全部跟着切。

## 2.5 全量检测基线（2026-12-05 实测 324 可用）

容器启动参数缺一不可：

```powershell
docker run -d --name submatrix-test --restart unless-stopped -p 8199:8199 `
  --dns 223.5.5.5 --dns 119.29.29.29 `
  --add-host host.docker.internal:host-gateway `
  -e TZ=Asia/Shanghai -e RUNNING_IN_DOCKER=true `
  -e HTTP_PROXY= -e HTTPS_PROXY= -e http_proxy= -e https_proxy= -e ALL_PROXY= -e all_proxy= `
  -v "D:/newC/CCC/fuwuq/artifacts/submatrix/config:/app/config" `
  -v "D:/newC/CCC/fuwuq/artifacts/submatrix/output:/app/output" `
  submatrix:latest
```

`--dns` 的主因不是 ECH 记录（那是次要的一层），而是宿主 Clash Verge（`verge-mihomo`
占 10801）在做 fake-ip 劫持，把正常公网域名解析成 `127.0.0.1` / `::1`。容器沿用
Docker Desktop 的 `192.168.65.7` 转发宿主 DNS，拿到被污染的答案，
`check/dialguard.go` 的 `isForbiddenDialTarget` 按「解析到内网」拒掉，日志刷
`拒绝检测指向本机/内网的节点`。防护没写错，是输入脏了。

实测同域名：宿主默认 DNS 得 `127.0.0.1`，`223.5.5.5` 或 `1.1.1.1` 得 `66.163.117.65`。
修复前后同一套检测：252 → 324 可用（+28.6%），拒绝日志 542 → 60 条；
未受污染的 hneko(8)、mtf(7) 完全不变，构成对照。

`--add-host ...:host-gateway` 不能省：一旦指定 `--dns`，Docker Desktop 就不再注入
`host.docker.internal` 的解析（实测 `nslookup` 返回 NXDOMAIN），四个组的
`fetch-proxy: http://host.docker.internal:10801` 会全线失败。用 `host-gateway` 由 Docker
自动填当前网关，替代 2026-11-15 的「写死 WLAN IP」做法，那个做法换网络就失效
（`192.168.2.13` → `192.168.1.141` 已踩过两次）。

`-e *PROXY=`：Docker Desktop 会注入 `127.0.0.1:10801`，容器内那是自己，必然 connection refused。
Docker Desktop 的 `~/.docker/config.json` 的 `proxies` 段优先级最高，重建前先确认已移除。
该段同时以 build-arg 形式注入构建容器，`docker build` 必须显式传 6 个空 build-arg
（`HTTP_PROXY= HTTPS_PROXY= http_proxy= https_proxy= ALL_PROXY= all_proxy=`），
否则 `go mod download` 会去连一个构建沙箱内不存在的代理。

五组现状：

| 组 | 说明 |
|---|---|
| free-a | 公网免费源，量大可用率低 |
| free-b | 公网免费源 |
| all-in-one | 聚合前两组产物 |
| hneko | 付费机场（sub-yes 与 study 两个域名） |
| mtf | 付费机场，可用率最高 |

关键配置：`check-speed: false`（全部组，省流量并规避空 speed-test-url 的历史坑）、
`fetch-proxy: http://host.docker.internal:10801`（除聚合组，GitHub raw 与境外源必需）、
`rule-preset: acl4ssr`、`timeout: 20000`（免费节点握手慢，5 秒不够）。

Debian 订阅迁移结论：首尔 `subs-check` 的 token `d6ac01e7...` 已失效（403），
但域名 `study.small1999.sbs` 仍可用，用本机有效 token 能拿完整订阅，已加入 hneko 组。

## 2.6 节点名实时预览（2026-11-28）

抽屉「命名与打标」分区底部有实时预览卡片，改四项任意一项三个示例节点名字立刻变。

为什么纯前端复刻而不是后端接口：后端 `updateProxyName` 是纯字符串拼接，无网络无状态，
复刻成本极低。代价是可能漂移，用双向注释守：`check/check.go` switch 上方写「改命名规则
必须同步前端预览」，`namingPreviewCore.js` 上方写「必须同步后端 updateProxyName」。

三文件分层，别合并：

| 文件 | 职责 | 为什么分开 |
|---|---|---|
| `namingPreviewCore.js` | 纯 JS，无类型无依赖 | 断言脚本可直接 import 真实代码 |
| `namingPreviewCore.d.ts` | 类型声明 | `allowJs` 未开启且 `strict: true`，缺声明会 TS7016 |
| `namingPreview.ts` | 类型包装加适配 | 组件 import 它，双键兜底逻辑收在此 |

试过的错误方案（勿重蹈）：把逻辑写在 `.ts` 里，断言脚本用正则剥类型后求值。
剥三次仍失败（`): { name; branch }`、`new Map<string, number>()`、返回值注解），
每次补正则像打地鼠。改成纯 `.js` 核心后零剥离零猜测。

预览刻意不展示的（诚实边界）：序号只展示形态不展示真值（真实序号来自检测时全局计数器，
每组开始前 `ResetRenameCounter`，预览假定从 1 起算）；不展示速度、平台、ISP 标签，
那是探测结果，假装知道比不展示更糟。

验证：`cd frontend && node scripts/check-naming-preview.mjs`，23 条断言覆盖四个分支
加后缀被 UnifyName 吞掉加序号连续推进加 count 上下限加未登记国家退回海盗旗。
被测对象是真实代码，不是第二份等价实现。

---

# 三、网络、代理与 DNS

## 3.1 拉取代理与检测代理分离

两个字段语义不同，勿混用：

- `proxy`（yaml `proxy`）：检测代理，只作用于该组节点的测活与测速
  （消费点 `check/check.go` 的 `pc.grp.Proxy` → `mapping["group_proxy"]`）
- `fetch-proxy`（yaml `fetch-proxy`）：拉取代理，只作用于下载订阅列表
  （消费点 `proxy/group_fetch.go` 的 `FetchSubsDataWithProxy(fetchURL, grp.FetchProxy)`）

未配 `fetch-proxy` 时回退全局 `system-proxy`；配了则只用它，不再混入 ghproxy 改写与直连策略。

## 3.2 订阅站的 UA 白名单陷阱

实测某订阅站（sub-yes.small1999.sbs）：UA `clash-verge/v1.6.0` 返回 40 个真实节点，
`Clash/v1.18.0` 返回 `proxies: []` 空壳，`Mihomo` 返回无 proxies 段，curl 默认 UA 直接 403。
空壳响应不报错，程序以为拉取成功但拿到 0 节点，比 403 更隐蔽。

UA 池统一为 `clash-verge/v1.6.0`（`proxy/fetch.go` 的 `uaList`），GitHub 域名仍走浏览器 UA 分支。
`fetchOnce` 的 UA 兜底由 `len(ua) <= 1` 改为空值判断，避免误替换短 UA。

## 3.3 `system-proxy` 在按组架构下永不生效

唯一设置 `IsSysProxyAvailable` 的 `initEnvironment` 只被零调用的 `GetProxies` 调用。
这是既有的死链，记录在案，不要指望它。

## 3.4 容器内访问宿主机代理

必须写 `http://host.docker.internal:10801`，不能用 `127.0.0.1:10801`（那是容器自己）。
容器内测端口用 `nc -z host.docker.internal 10801`。容器没有 curl，也没有 bash 的
`/dev/tcp`，用 `sh -c 'echo > /dev/tcp/...'` 会得到 `nonexistent directory` 的假阴性。

容器重建必须带齐 6 个空代理变量，之后用
`docker inspect <容器> --format '{{range .Config.Env}}{{println .}}{{end}}' | Select-String PROXY`
复核。本次实测后果曾让 15186 个节点在 3 分 38 秒内全军覆没。

## 3.5 无自定义 DNS 时不要重建 mihomo 解析器（重要）

`SetupMihomoDNS` 在配置里没有 `nameserver` 时，曾加过「用 `dns.NewResolver(cfg)`
重建兜底解析器」的分支。该分支实测把检测打到全线 0 可用：hneko 与 mtf 两组 0 可用，
日志显示「开始检测节点」到「可用节点 0」在同一秒内，检测根本没发起连接就全判失败。

根因：mihomo 的 `dns` 包在 `init()` 里构造了带 `systemClient` 的 `resolver.SystemResolver`，
那才是系统 DNS 的正确实现。用 `dns.NewResolver()` 覆盖它会替换这个实现，在受限网络下
导致所有解析秒级失败。

正确认知：`cleanupMihomo` 只把 `DefaultResolver` 置 nil，`SystemResolver` 由 mihomo 的
`init()` 保证非 nil，`resolver` 各 `Lookup*` / `Resolve*` 入口在 `DefaultResolver` 为 nil 时
自动回退到 `SystemResolver`。因此无自定义 DNS 时不需要任何重建动作，直接 return。

识别特征：某组「节点全部 0 可用」加「检测耗时不到 1 秒」等于 DNS 解析全线失败，
先查解析器状态，不要先查节点本身。

## 3.6 测活失败的已知成因（按出现频率）

- `dns resolve failed: couldn't find ip`：IPv6 节点但配置 `ipv6=false`
- `failed to dial WebSocket: EOF`：节点自身已失效
- `REALITY authentication failed`：凭证或时间不同步

排查手法：开 `-e LOG_LEVEL=debug` 后 `check/platform/google.go` 的 `slog.Debug(err.Error())`
打印真实原因。`checkAlive` 里那条 `slog.Debug("测活出错", "error", err)` 因
`CheckAliveWithFallback` 吞掉错误而恒为 `<nil>`，不要被它误导。

## 3.7 配置热重载

`app/config.go` 用 fsnotify 加轮询双保险（`initConfigWatcher`，commit `f9e8664`），
本机直跑二进制可靠。Docker Desktop 加 Windows 挂载目录下宿主机文件事件不一定传进容器，
轮询是唯一响应路径，间隔 3s。模板加载有三层兜底（`output/<名>` → `assets/<名>` → `go:embed`
内嵌副本 → HTTP 自拉），模板合并失败不再静默，`err != nil` 与模板为空两种情况都 `slog.Warn`
并降级保存纯节点列表。规则模板热重载天然支持：`fetchLocalOrAssetTemplate` 每次调用都
`os.ReadFile`，无任何缓存。

语义已收紧：检测进行中收到的配置变更不立即应用，而是记 `pendingReload`，等本轮检测
彻底结束（含 `releaseMemory` 的内存回收）后由 `applyPendingReload` 统一应用。
原因是 `loadConfig` 用 `*config.GlobalConfig = newConfig` 逐字段整结构覆盖且无锁，
检测中途重载会让正在跑的这轮读到「一半新一半旧」的配置。发现「改完配置要等一轮检测结束
才生效」是设计行为，不是故障。

## 3.8 静默日志判据：来源改为凭据（2026-12-01）

`silentLoggerMiddleware` 原本要求 `marked && isInternalSource(RemoteAddr)`。
注释解释为可靠性约束，但它只在直连部署下成立。本项目生产形态是 Cloudflare Tunnel，
cloudflared 在宿主机回源，所以每个外部访客的 `RemoteAddr` 都是 127.0.0.1，
`isInternalSource` 恒为真，判据退化成「只要带标记就静默」。任何匿名者加一个
`?from_subs_check_pro=true`，自己的扫描、爆破、配置写入探测就完全不进访问日志，
审计与取证链被整体切断。

修法：判据改为「标记 + 有效订阅凭据」（commit `2ccdb92`）。内部自拉一定注入 `X-API-Key`
（`proxy/fetch.go:877`，值是 `config.SubscriptionToken()`），外部伪造者没有凭据。
这样判据不再依赖部署形态，直连与隧道下都成立。

三个必须记住的点：

1. 必须用 `config.SubscriptionToken()` 而不是 `GlobalConfig.APIKey`。配了 `subscription-key`
   的部署里内部自拉注入的是前者，拿后者比对会让所有内部请求升级后被记进日志刷屏，
   更糟的是把高权限管理凭据当成静默凭证
2. `expected == ""` 时必须返回 false（失败关闭）。否则空期望匹配空请求值，任何不带凭据的
   请求都静默，等于把审计链整体关掉
3. `isInternalSource` 已删除（零调用者）

测试 `app/silent_logger_test.go` 8 条，正向与反向必须成对：只测「匿名被记日志」的话
把静默功能整个删掉也能过；只测「内部静默」，改回按来源判断也能过。已做变异验证，
把判据改回 `if marked {`，4 条立刻变红。

观察手法：`gin.Logger()` 在每次请求时才读 `gin.DefaultWriter`，测试里按用例接管 writer
即可判断这轮有没有写日志，不需要 `TestMain`。

## 3.9 回环判定的两个函数职责不同（勿合并）

- `isLocalRequest`：服务于「是否注入订阅凭据」，要求端口等于监听端口且路径像本程序产物，
  口径必须严。纯文本判定 `localhost` / `127.0.0.1` / `::1` / `0.0.0.0` 加端口匹配
- `isLoopbackLiteral`：策略选择只需要回答「是不是回环字面量」

不要用 `utils.IsLocalURL` 做安全判据。该函数在 DNS 解析失败时**保守返回 true**
（`utils/proxy.go:93`），无 DNS 环境下所有公网 URL 都被判成本机，方向正好相反。
这是修 C-32 时用错函数换来的教训：修安全缺陷时不要复用带「保守失败」语义的既有函数。

---

# 四、Sub-Store 的完整演进（已终结）

## 4.1 结论文先：不需要重写，也不需要它了

2026-11-23 曾验证「submatrix 跑的就是 Sub-Store 官方原版」，`substore/update_substore_assets.go:225`
明确从官方 Releases 下载，配合 quickjs 执行加 Loon 环境模拟，没改官方一行逻辑。
当时判断「用 Go 重写官方 65,309 行是死路，官方每几天一版，重写永远追不上」。

2026-11-25 改变决定：Sub-Store 在本项目里唯一职责是「把节点转成别的客户端格式」，
但它带来三份成本（内嵌 1.38 MB 官方 JS、3.82 MB 前端资源、3,937 行 quickjs 与 Loon 模拟层），
还要跟进官方发布节奏。于是整体删除，改由本地 `converter` 包做格式转换。
这不是重写官方 Sub-Store，只移植它里面纯函数式的格式转换内核，无 API、无存储、无脚本调度。

## 4.2 移植了哪些

从归档的 `substore-go` 移入 `converter/`，五个子包共 53 个文件：

| 子包 | 职责 |
|---|---|
| `model` | 规范化节点，map 底存，未知字段透传 |
| `parser` | 输入识别与解析：URI / ClashYAML / ClashJSON / PairList / Base64 |
| `producer` | 14 个输出 target 别名 |
| `processor` | 算子管线：正则筛选排序、重命名、DNS 解析、节点裂变 |
| `script` | goja 脚本引擎，官方脚本算子契约 |

外部依赖只有两个：`github.com/dop251/goja`（纯 Go JS 引擎，无 CGO）与 `goccy/go-yaml`。

## 4.3 移植踩坑：YAML 库不兼容导致整数静默变 0

本项目用 `goccy/go-yaml`，归档项目用 `gopkg.in/yaml.v3`。两者对 YAML 整数的解码类型不同：
前者产出 `uint64`，后者产出 `int`。`model.Proxy.int()` 原先只认 `int` / `int64` / `float64`，
换库后节点 `port` 静默变成 0，不报任何错误，下游会生成非法配置。

修复：`int()` 补全 int8/16/32/64、uint/8/16/32/64、float32/64 全部分支。
教训：跨库移植后必须跑真实数据测试，手写样本容易漏掉这类类型差异。
`Marshal` / `Unmarshal` 的 API 两边兼容，只改 import 路径即可。

## 4.4 产物：每组六种格式

`SaveGroup` 落盘原有 YAML 之后追加 `writeGroupMultiFormat`（`save/multiformat.go`），
同组目录下额外产出 `surge.conf`、`loon.conf`、`qx.conf`、`singbox.json`、`stash.yaml`、`egern.yaml`。

`egern.yaml` 与 `surge.conf` 字节数相同不是 bug：官方设计里 Egern 与 Surge 同源，
`produceEgern` 复用 `surgeLine`，只换协议白名单。

## 4.5 删掉了什么

| 项 | 规模 |
|---|---|
| `substore/` 整个包 | 3,937 行 / 11 文件 |
| `assets/sub-store.min.js` | 1,382,247 字节 |
| `assets/frontend/` | 3,818,109 字节 |
| `assets/backend.version` | 版本记录文件 |

主程序侧连带清理：`app.go` 的服务启停、`config.go` 的生命周期与端口校验、
`cron.go` 的资产更新任务、`server.go` 的同步调用与 `/sub-store` 反代、
`gateway.go` 的面板路由与 Cookie 鉴权。

`config.go` 里 8 个 `sub-store-*` 字段保留定义但不产生任何行为，默认 `SubStorePort`
改为空串。理由：用户现有配置里仍写着这些键，删字段不影响解析（未知键被忽略），
保留并标注废弃更不容易让人困惑。新配置不需要写它们。

`proxy/proxies.go` 的 `identifyLocalSubType` 仍接收 `storePort` 参数，现在恒为空串，
只影响「用户把 Sub-Store 订阅地址填进 subs-urls」的场景，该场景已不再存在。

冷备在 `D:\newC\CCC\ref\submatrix-before-substore-removal-20261125-002450`（5.28 MB）。

## 4.6 移除前的三条历史认知（作为背景保留）

**停更 16 天的三重根因**：cron 周期太长（每周五 12:00）、撞上检测锁即跳过、启动时不检查资产。
2026-11-22 那次失败的直接原因是容器内直连 GitHub 超时，属网络抖动。

**面板为什么曾挂在根路径而不是 `/sub-store/` 子路径**：面板前端是 Vue Router 的 web history
且不设 base，内部跳转全是根绝对路径，挂子路径时路由匹配不到直接 404，
且路径藏在压缩 JS 字符串里，改写文本每次升级都会失配。

**Loon 引擎的兼容性实测**：用本仓自己的 `NewLoonEngine()` 驱动两版 JS 跑真实 HTTP 请求，
旧版 2.44.5 与新版 2.44.24 都是 status 200 合法信封，耗时 112ms 对 121ms，
Loon API 使用次数逐项一致（仅 require 58→60）。升级不需要改任何代码。
这段结论随包删除已失效，只作为当时验证方法的记录。

---

# 五、前端

## 5.1 前端产物必须重建才生效（最容易踩）

`webui/embed.go` 用 `//go:embed static/*` 把 `webui/static/dist/` 打进二进制，
而 `Dockerfile` 只跑 `go build`，不构建前端。

后果：只改 `frontend/src/` 而不 `cd frontend && npm run build`，容器里跑的永远是旧产物。
必做顺序：

```bash
cd frontend && npx vite build
cd ..
docker build -f Dockerfile -t submatrix:xxx .
docker rm -f submatrix-test && docker run ... submatrix:xxx
```

排障：确认镜像里到底是哪个版本：

```bash
curl -s http://127.0.0.1:8199/static/dist/app.js | grep -c "<新功能的某个中文字串>"
# 返回 1 = 已更新；0 = 镜像里是旧版
```

浏览器端还需 `Network.clearBrowserCache` 加 `Page.reload(ignoreCache=True)`，普通 reload
会用缓存旧 JS。

验证时注意字码正确。曾把「看」写成 `0x7709`（那是「眉」），误判功能没生效。
正确：查 0x67e5 / 看 0x770b / 节 0x8282 / 点 0x70b9。

## 5.2 登录凭证两套命名的断链（2026-11-14）

登录页 `login.js` 写 `scp_api_key`（sessionStorage 加 localStorage 加 cookie），
React `client.ts` 只读 `submatrix_api_key` / `apiKey`，两套永不交汇，导致登录后二次弹窗。

修法：`getApiKey()` 读取链补上 `scp_api_key`，`setApiKey()` 归一化回写三个键。
附带断链：`apiRequest` 曾无条件下发空 `X-API-Key`，使服务端 `authMiddleware` 判定
「header 已提供」而跳过 cookie 兜底分支。现改为 token 非空才下发 header 与 `?token=`。

2026-11-26 这套 localStorage 回退链整体删除，401 改为跳 `/login`，见 7.1。

## 5.3 CRLF 配置读取陷阱（2026-11-14）

配置 `config/config.yaml` 在 Windows 下是 CRLF（`config.yaml.example` 经 go:embed
生成时同样）。前端 `ConfigView` 的 `readYamlValue` 原用 `(.*)$` 匹配，JS 正则的 `.`
不匹配 `\r`，`$` 无法在行尾成立，整行匹配失败返回空串。

后果不是单项失效，而是设置页所有输入框都为空、所有开关都显示「已关闭」，而 config.yaml
里的真实值一直在生效，表现为「WebUI 显示已关闭却仍能访问」。

修复：正则改 `(.*?)\s*\r?$`；`writeYamlValue` 改写行时保留原 `\r`，`writeYamlValue`
追加缺失键时要跟随文件既有行尾（CRLF 文件补 `\r`），否则一行 LF 混进 CRLF 文件。

`enable-web-ui` 默认值本就是 `true`（`config.yaml.example:204`）。

## 5.4 敏感值脱敏与还原必须成对（2026-11-21）

`getConfig` 用 `redactConfigSecrets` 把 10 个敏感键（`sensitiveConfigKeys`，
含 api-key / github-token / 各类密码 / `subscription-key` / `recipient-url` 列表）
替换为 `***REDACTED***` 再下发；前端保存时原样带回整份文本，`updateConfig` 必须先调用
`restoreRedactedSecrets` 把占位符换回磁盘真值，再做 YAML 解析与写盘。

漏掉这一步的后果是保存直接 400（`***REDACTED***` 不是合法标量），即使用户只改了监听端口
也存不进去。用户显式改成空串时尊重用户意图，不强行还原。

`restoreRedactedSecrets` 对重复敏感键只取第一处磁盘值（`app/server.go:605` 用
`re.FindStringSubmatch(onDisk)` 只取第一个匹配），L612 却把所有占位符换成这一个值。
若同一敏感键出现多次且值不同（多个组的 `share-password`、两套 `s3-access-key`），
后几处会被静默改成第一处的值。修法：按出现顺序成对还原。

引号隐性缺陷：比较占位符时不去引号，`'***REDACTED***'`（带引号）永远匹配不上裸占位符。
在「脱敏输出不带引号」的自产自销链路里看不出来，只有用户手写带引号才暴露。

`api-key` 的正则 `^(\s*api-key\s*:\s*)(.+)$` 带行首锚定，不会误伤 `subscription-key:` 行
（已用测试固化）。

## 5.5 设置界面与检测调度

ConfigView 是常用设置表单（4 区 16 项）加进阶 YAML 折叠编辑器，表单项读写 YAML 文本
（行级精确替换），单一数据源。每个常用参数带 `InfoTooltip`（`text` 一句说明加可选
`hint` 一句建议），不用常驻小字。

检测调度用控件而非表达式：`ConfigView.parseSchedule` / `toCron` 把 `cron-expression` 与
`check-interval` 合成一套 UI（每天 / 每周某天 / 每月某号 / 固定间隔 / 自定义）。
时刻类写 cron（清空间隔），间隔类清空 cron 只写间隔。

只认单一时刻的 5 字段表达式（`0 2 * * *` 形态）才还原成控件，其余（`*/2`、带秒 6 字段）
一律落到「自定义表达式」原样保留，绝不丢用户写过的内容。

间隔下限 60 分钟是服务端硬约束（`app/app.go` 的 interval 计算 `<=60 → 60`），控件直接标明。

自定义模式只换视图、不写 YAML：切到「自定义表达式」时若立即写回，此刻 `expr` 还是空串，
会把已配好的 cron 清成 `""`。该按钮只设 `pinnedMode`。同理 `pinnedMode` 用于压住
YAML 反推（同一串 cron 既可能是「每天」也可能是「自定义」），重载配置时才清空。

检测调度后端：`app/app.go` 的 cron 解析器用 `SecondOptional`，与 `app/sub_info.go` 的
`nextCronTime` 对齐，5 字段与 6 字段都能调度。「下次检测时间」统一走 `App.nextRunTime(now)`
按当前时刻重算，不用 `cron.Entry.Next`（那个值在检测跑超一个周期时已经过去，
会把「过去」报成「下次」）。

`@every` / `@daily` 这类描述符：调度器能跑，但 `nextCronTime` 只切 5/6 字段，
描述符返回 false，日志与 `/sub-info` 的 expire 全按 CheckInterval 算。这是 C-40 修复前的状态。

## 5.6 分组界面表格化重构（2026-11-21，commit 930a8c4）

起因：原 `GroupsView.tsx` 是 972 行单文件，卡片网格把所有字段平铺在卡面，改一个开关
要在满屏输入框里找，且组名输入框暴露在卡面（误改会让目录与订阅端点同时失效）。
参照 New-API rc.48 渠道列表范式：列表行只放单值即时落库的轻量控件，复杂配置点
「详细编辑」进详情面板。

现在的结构（`frontend/src/views/groups/`）：

| 文件 | 职责 |
|---|---|
| `index.ts` | 只导出 `GroupsView`；`App.tsx` 导入路径为 `'./views/groups'` |
| `GroupsView.tsx` | 容器：顶栏、批量启停、增删、保存、未保存标记、编排表格与抽屉 |
| `GroupsTable.tsx` | 八列表格加行内启用 Switch 与优先级 NumericSpinner 加拖拽重排 |
| `GroupDetailDrawer.tsx` | 右侧抽屉（`min(560px,100vw)`），六分区 |
| `GroupNodesPanel.tsx` | 节点明细面板 |
| `NumericSpinner.tsx` | 受控数字微调器，无副作用 |
| `model.ts` | 双键归一写入、摘要推导、组名校验、模板生成 |

表格八列：组名（只读）/ 备注（只读）/ 启用 / 优先级 / 测活总控 / 摘要徽章 / 源数 / 操作（详情·节点·删除）。
抽屉六分区：基本 / 探测与质检 / 命名与打标 / 分流模板 / 订阅源与代理 / 危险区。

关键约定（改代码前必读）：

- **双键写入唯一出口**：所有字段更新只经 `patchGroup(list, idx, patch)`。后端
  `config.GroupConfig` 的 JSON tag 是下划线风格，Pascal 键会被 `ShouldBindJSON` 丢弃，
  `patchGroup` 内部按映射表把 snake / Pascal / camel 三种键一次性写齐，未登记字段直接抛错。
  映射表覆盖 `GroupItem` 全部 61 个字段，已实测
- **优先级与拖拽统一出口**：两者都不即时落库，只标记未保存，统一随「保存配置」提交。
  同一次未保存会话内先改数字后又拖拽，以拖拽为重（拖拽会把全部 priority 重编号为连续整数）。
  不新增单字段优先级接口的理由：优先级决定各组检测执行顺序，属结构性改动，应有一次显式确认；
  且可避免与既有 toggle 形成双写竞争
- **例外**：行内「启用」开关走 `POST /api/groups/toggle` 单字段即时落库，失败回滚本地状态
- **保存前预校验三项**：组名匹配 `^[A-Za-z0-9_-]+$`、组名不重名、每组 `urls` 至少一条。
  任一不满足本地拦截并 toast，不发请求，避免必然的 400
- **三态继承不可压平**：`min_speed` 留空发 `null`（继承全局）、填 `0`（不过滤）；
  `timeout` 填 `0` 或留空取默认 8000ms（2026-11-21 起不再继承全局 `timeout`，该全局项已废弃）。
  用 `??` 不 `||`，否则 0 会被误判成空
- **`check_alive` 关闭时折叠质检项**：免检模式下测速、流媒体、ISP、最低速度等不生效，
  抽屉内整块折叠为一行说明，但「连通测活总控」开关本身保留（否则关不掉）
- **组名实时校验**：抽屉内 `name` 变化即算 `validateGroupName`，不合法显示错误并禁用「保存本组」

免检模式（关闭连通测活）下 GroupsView 只显示基础字段与一行说明文字，隐藏以下全部：
统一命名、增强位置角标、节点名前缀、ISP 检测、流媒体 AI 检测、测活超时、测速相关、丢弃相关。

## 5.7 后端保存缺陷修复（同 930a8c4）

两个 handler 原有「静默假成功」缺陷：

- `saveGroupsHandler`：`yaml.Unmarshal` / `yaml.Marshal` 失败时原静默跳过写盘并返回 200，
  用户看到「已保存」而配置未变。现改为各自显式 500 带错误文本
- `toggleGroupHandler`：读、解析、序列化、写盘四步原全部吞错误（`_ = os.WriteFile`），
  恒返回 200。现改为四步各自显式 500

失败分支的 `_ = app.loadConfig()` 是必要的回滚，不是静默丢错：`LoadConfig` 会整份替换
`*config.GlobalConfig`，`toggleGroupHandler` 在落盘前已改写内存 `Enabled`，失败时必须重读
磁盘对齐，否则 GET `/api/groups` 会读到「已翻转但未落盘」的脏值。每处失败分支旁配一条
`slog.Error`。

回归 `app/groups_handler_test.go`：用「内容非法 YAML」构造解析失败（而非 chmod 只读文件，
规避 Windows 无法阻止写入的平台差异），断言 500 且 body 含 `error`。

## 5.8 无障碍与平台能力改造（2026-11-21）

规范来源 `modern-web-guidance`（skill version `2026_11_10-47b4c80e`），实际采纳的 guide：
`dialog`、`prevent-page-scroll-under-modal-dialog`、`forms`、`accessibility`、
`responsive-table`、`form-factor-adaptation`、`validate-input-after-interaction`。
后续前端交互改动都应先检索该规范，不得凭记忆自造遮罩、焦点陷阱或表单语义。

三条硬性约束：

1. **不用手写模态**：一律原生 `<dialog>` 加 `showModal()`。浏览器已提供背景 inert、
   焦点限制、顶层渲染与 Esc 关闭；再加 `role="dialog"`、`aria-modal`、手动焦点陷阱
   或 `inert` 切换属反模式
2. 不用 `overflow:hidden` 或 `position:fixed` 锁 `html` / `body`。滚动隔离靠
   `dialog:modal { overscroll-behavior: contain }` 加 `dialog::backdrop { overflow:hidden; overscroll-behavior: contain }`
3. 不得 `outline: none` 而无替代。全局 `:where(...):focus-visible { outline: 3px solid var(--text-primary) }`
   是唯一焦点指示来源，输入框不再单独覆盖 outline

原生 dialog 的两个已验证陷阱：

- **关闭时不能卸载组件**。`if (!open) return null` 会让 `dialogRef.current` 变 null，
  effect 里的 `d.close()` 无处调用，模态遮罩永久残留。正确做法是始终挂载，用
  `showModal()` / `close()` 控制显隐，未打开时内联 `display: none`
- **`content` 不接受字符串拼接**。`content: var(--x) ": "` 是无效值，必须把「列名加分隔符」
  整体作为带引号的 CSS 字符串放进变量：`--stack-label: "'备注：'"`

关键实现位置：

- `frontend/src/styles/index.css` 末尾「无障碍与平台能力基线」区块：焦点环、触控目标、
  `.visually-hidden`、`.skip-link`、原生 dialog 模态、`.table-wrapper` 堆叠、减弱动效、排印
- `views/groups/GroupDetailDrawer.tsx`：原生 dialog、`cancel` 拦截未保存、`Field` 自动生成
  id 并关联 `<label for>`、`aria-invalid`、blur 报错 input 清错
- `views/groups/GroupsTable.tsx`：`role=region` 加 `caption` 加 `tabIndex=0`、列 `scope=col`
  行 `scope=row`、图标按钮消歧 `aria-label`、键盘上移下移（与拖拽共用重编号出口）
- `components/Toast.tsx`：常驻 `role=status`(polite) 与 `role=alert`(assertive) live region，
  视觉 toast 标 `aria-hidden` 避免重复播报
- `App.tsx`：跳转链接、`nav aria-label`、`aria-current`、`main tabIndex=-1`、密钥弹窗改原生 dialog

顺带修复的真实缺陷（非本次引入）：`App.tsx` 的 `openKeyModal` 内部调用自身，点击
「API 密钥」无限递归栈溢出；抽屉保存后遮罩残留（卸载式渲染与原生 dialog 生命周期冲突）；
表格堆叠布局列名不显示（`content` 拼接语法无效）。

验收基准（2026-11-21 浏览器实测）：结构审计 128 个可交互元素，可访问名缺失 0、
装饰 svg 暴露 0、标题跳级 0、表格缺 caption 0；抽屉 `matches(':modal')` 为 true，
dirty 时 Esc 被拦截并显示占位警示，保存后 `open=false` `display:none`，关闭后焦点回到
触发的铅笔按钮；跳转链接首次 Tab 即显现；深色下焦点环为纯白；窗口 <720px 时 `thead`
隐藏、行单元格变块级、`::before` 注入列名；键盘下移后顺序变化并出现未保存标记。

## 5.9 分享面板与默认分享

**分享链接并入组行面板（2026-11-26）**：侧栏「分享管理」独立页删除，改为分组表格每行
操作列的 `Link2` 图标，点开 `GroupSharesPanel` 原生 dialog 面板管理该组全部分享。
后端 `/api/shares` 零改动，本就一次返回全部分享，前端 `getShares()` 后按 `s.group === groupName`
过滤即可。

面板始终挂载，`GroupsView` 用 `sharesIdx: number | null` 控制 `open`，面板内部用
`showModal()` / `close()` 驱动显隐。卸载式渲染会让 `dialogRef.current` 变 null，遮罩永久残留。
关闭时传空组名，防止组被删除后下标悬空显示陈旧名字。

`expires_at` 必须转 RFC3339（修掉的真实缺陷）：`<input type="datetime-local">` 的值形如
`2026-11-26T18:30`（无秒无时区），后端 `ExpiresAt time.Time` 只认 RFC3339，原样提交会让
整个创建请求 400。前端用 `new Date(v).toISOString()` 补齐，空值分支用
`newExpires ? ... : undefined` 守住（`new Date('')` 是 `Invalid Date`）。
这个坑在旧 `SharesView` 里就存在，属迁移时顺带修掉。

`frontend/src/views/SharesView.tsx` 整文件删除，`parseTab` 不再识别 `#shares`
（旧书签访问落到「节点分组」，不报错不白屏）。

**每组默认永久分享（2026-11-28）**：每组建恰好一条默认分享，永不过期（`ExpiresAt` 零值）、
全文件（`Files` 空）、只能停用不能删除。数据模型只加了一个 `Default bool` 字段，
现有语义已覆盖。

三个挂载时机与顺序不可换：

| 时机 | 位置 | 动作 |
|---|---|---|
| 启动 | `App.Initialize()` 里 `ensureAuth` 之后 | `EnsureDefaultShares(groupNames())` |
| 保存组配置 | `saveGroupsHandler` 落盘并重载之后 | `SyncSharesWithGroups(组列表, renames)` |
| 删除组 | 同上（组不在新列表里则 PruneDefaults 清理） | — |

`SyncSharesWithGroups` 内部顺序必须是「改名迁移 → 剔除已删组的默认分享 → 为新增组补齐」，
颠倒会把一次改名拆成「删旧默认 + 建新默认」，分享码换了，老链接死掉。

改名同步必须是显式清单，不能推断：前端 `GroupsView` 在抽屉确认改名那一刻记下
`旧名 → 新名`（`pendingRenames` ref），保存时作为 `renames` 数组提交，后端只按清单执行
`MigrateGroupName`。为什么不靠比对前后列表推断：删掉 A、加上 B 在数据上与「A 改名为 B」
完全同形，猜错就是把 A 的默认分享改挂到无关的 B 上，已发出去的链接指向错误的组。

细节：用旧组名做 key 而非下标（删组会让下标移位）；链式改名 A→B→C 收敛成 A→C；
目标组已不存在（改完又删）的条目在提交时丢弃；保存失败时不清 `pendingRenames` 与 `dirty`。

前后端双重守住「只能停用不能删」：`deleteShareHandler` 检查 `sh.Default` 直接 400 带明确文案
「默认分享不能删除，请使用停用开关」；`GroupSharesPanel` 的删除按钮对该项 `disabled` 加 tooltip。
`EnsureDefaultShares` 不会把用户停用的默认分享重新启用，停用是用户表达「我不想分享这个组」
的唯一手段，擅自重启等于剥夺这个手段。

手动分享不受影响：改名迁移只动 `Default` 项，手动分享不跟随；`PruneDefaults` 只删 `Default` 项，
组没了用户的手动分享仍保留。

测试基础设施的坑：`NewShareStore()` 会读真实 `output/shares.json`，用它写测试有双重问题
（测试间共享磁盘状态、会往仓库 output 目录写数据）。`app/share_default_test.go` 用
`newMemStore(t)` 构造隔离 store（`t.TempDir()` 作落盘位置），handler 类测试再用
`useTestStore(t, s)` 把全局单例临时指过去并 `t.Cleanup` 还原。踩过的实例：第一版测试用
`NewShareStore()`，`TestPruneDefaults` 断言「只删 1 条」实际删了 5 条，全是前几个测试留下的。

**伪造 renames 劫持别的组的默认分享（2026-11-29，跨组数据泄漏）**：`{Old: "B", New: "A"}`
谎称「B 改名为 A」而 B 明明还在配置里，旧实现照办把 B 正在用的默认分享改挂到 A，
于是 B 的老链接开始返回 A 的节点（跨组内容泄漏），B 被 Ensure 补建新默认分享码变了、
老链接彻底失效。

修法 `validRename` 在迁移前校验两条判据，任一不满足就拒绝并打警告：
旧组必须已从配置消失（否则不是改名是劫持），新组必须真的在配置里（否则分享变孤儿）。

并发一致性（实测通过）：`SyncSharesWithGroups` 由三个独立加锁的方法组成，中间有瞬时状态。
构造 200 轮「改名 + 删组 + 补齐」与两个并发读者检查「同一组不能出现两条默认分享」，
全程无违规。测试结构本身也踩过坑：先 `close(stop)` 再等写者会让读者立刻退出等于没测，
正确顺序是写者 wait → close(stop) → 读者 wait。

## 5.10 死资产清理与语言构成审计（2026-11-26）

主控台全 TS，全仓不是全 TS：

| 区域 | 构成 | 是否 TS |
|---|---|---|
| `frontend/src/` | 16 `.tsx` 加 3 `.ts` 加 1 JSON 加 1 CSS，4,353 行 | 100% TS |
| `docs-site/` | 4 个 `.ts`/`.tsx` | 100% TS |
| `webui/static/js/login.js` | 289 行裸 JS，登录页与初始化页实际加载 | 否（活的） |
| `webui/templates/share.html:460-572` | 113 行内联 JS（主题切换加复制链接） | 否（活的） |
| `doc/cloudflare/worker.js` | Cloudflare 边缘脚本，独立部署物 | 边界外 |
| `webui/static/dist/app.js` | TS 构建产物（故意入库） | 产物非手写 |

`frontend/` 在物理上拒绝 JS，三重证据：`tsconfig.json` 无 `allowJs` / `checkJs` 且
`include: ["src"]`；`package.json` 的 build 是 `tsc && vite build`；`strict: true`。

`login.js` 与 share 内联脚本不并入 React 的理由：登录页与初始化页处于未认证状态，
拉入 326 KB 主包会让首屏变慢；分享页面向外部访客是独立页面。若要 TS 化，正确做法是在
`vite.config.ts` 增加第二个 entry 产出 `dist/login.js`（需把 `entryFileNames` 从固定
`'app.js'` 改为函数形式），而非并入主 SPA。

本次清理（三个提交，已端到端验证）：

| 提交 | 内容 |
|---|---|
| `095be2f` | 删 9 个零引用 JS（`admin.js`、`analysis.js`、`config-form.js`、`cfg-quickpreview.js`、`icons.js`、`reg-sw.js`、`sw.js`、`libs/codemirror.bundle.js`、`libs/yaml.bundle.js`） |
| `39b17dd` | 删 2 个零引用 CSS（`admin-cfg-form.css`、`analysis.css`，保留 `admin.css`，`share.html:11` 在用） |
| `1d98ea4` | 删孤儿包 `utils/script/`（`go:embed` 两个 JS 但零 import、变量零消费）与 `webui/{codemirror,yaml}-build/` 脚手架 |

体积实测：130,774,016 → 127,757,312 字节，减少 2.88 MB（2.31%）。比静态资产本身
（约 1.24 MB）更多，因 `//go:embed` 内嵌还有对齐与索引开销。

`webui/static/js/` 当前只有 `login.js` 与 `share.js` 两个文件。此处曾写「只剩 login.js」，
2026-12-04 核实为错误记载，`share.js` 仍被 `share.html` 加载。两者都是「未认证页面用独立
小脚本」的分层结果，不是遗漏。

删除前必须六条 grep 门禁全空：`admin.js|analysis.js|config-form.js|cfg-quickpreview.js|icons.js`、
`codemirror|yaml.bundle|reg-sw|serviceWorker`、`admin-cfg-form|analysis.css`、`utils/script`（Go import）、
`EmbeddedSubInfoJS|EmbeddedNodeSplitScript`（需 `-E`，否则 `|` 是字面量假通过）、
`static/js` 在 `*_test.go`。

遗留线索（未动，属更大议题）：`config.SubProcessConfig`（含 `NodeSplit` / `SubInfo` /
`RegexFilter` / `RegexSort` / `ResolveDomain`）整个结构体无运行时消费点，仅
`app/config_migrate.go` 读取 `ResolveDomain` 原始 YAML 值做迁移。`converter/processor`
里的同名能力是另一套独立实现，不读这份配置。

## 5.11 死代码备忘

- `App.tsx` 的 `if (gRes.apiKey) setKey(...)`：后端 `getGroupsHandler` 从不返回该字段（未清理）
- 已删除的全局产物路由（勿再在 UI 暴露）：`/mihomo.yaml`、`/base64.txt`、`/all.yaml`、
  `/history.yaml` 四条均为旧全局架构遗留，实测全部 404。按组架构只提供
  `/group/<组名>/{all,all-raw,mihomo,history}.yaml`。`save` 包内无任何 base64 生成代码，
  `/group/<组名>/base64.txt` 同样恒 404
- `admin.css` 必须保留：`share.html:11` 仍以 `?v20260324` 引用它渲染分享页
- `save-method` 零消费死代码、`unique_ips` 重启后退化、sing-box 忽略 `IncludeUnsupportedProxy`：
  已知技术债，理由见审查记录

`.gitignore` 的 `dist/` 规则会匹配任意层级的 `dist` 目录，包括 `webui/static/dist/`。
已补 `!webui/static/dist/` 否定规则。验证：`git check-ignore -v webui/static/dist/app.js`
应无输出，而 `frontend/dist/test.js` 仍被忽略。已跟踪文件不受忽略规则影响，但合并冲突后
文件状态会变复杂，`git add` 可能被挡，需要 `git add -f`。

---

# 六、认证、凭据与安全

## 6.1 账号密码鉴权与凭据职责分离（2026-11-26）

改造前 `api-key` 一个值同时管网页登录、API 调用、订阅 token。最严重的耦合是
`save/save.go:340` 把 api-key 明文拼进 `mihomo.yaml` 的 `?token=`，任何拿到该文件的人
同时获得管理面板的钥匙。

改造后两套凭据职责不重叠（见 README 表格）。`api-key` 无法登录网页。用户已明确否决兜底方案，
`auth.json` 丢失时唯一恢复方式是删除该文件后重启，会重新生成随机初始账号并写入
`auth-initial-password.txt`。

## 6.2 会话机制

`scp_session` Cookie，HMAC-SHA256 签名，7 天有效，无服务端会话表。
改密码或改用户名会轮换 `session_secret`，令全部历史会话立即失效，这正是「初始化后必须重新登录」
的机制来源。

Cookie 的 `Secure` 属性按请求实际协议动态决定（`TLS != nil || X-Forwarded-Proto == https`），
不写死。本项目默认监听 `:8199`，多数自托管部署走明文 HTTP，写死 `Secure: true`
会让浏览器拒收 Cookie，表现为登录成功后立刻掉线。

## 6.3 订阅凭据与管理凭据分离（2026-11-27）

新增配置项 `subscription-key`：

| 配置状态 | 订阅端认谁 | 产物写谁 | `/api` 认谁 |
|---|---|---|---|
| 留空 | `api-key` | `api-key` | `api-key` |
| 已填 | 只有 `subscription-key` | `subscription-key` | `api-key`（订阅钥被显式拒绝） |

留空时行为与改造前完全一致，因此未主动配置的部署升级后无需更换任何订阅链接。

实现要点（改这块必看）：

1. **`config.SubscriptionToken()` 是下发 token 的唯一出口**。五处必须走它，任何一处退回
   直接读 `APIKey` 都会重新制造分叉：`save/save.go` 的 `groupProviderURL`、
   `app/export_api.go` 的 `handleExportLinks`、`app/gateway.go` 的 `UnifiedAuthMiddleware`
   （`/group/*` 鉴权）、`proxy/group_fetch.go` 的 `expandGroupRelativeURL`、
   `proxy/fetch.go` 本机请求注入的 `X-API-Key`
2. **`app/gateway.go` 替换产物内 token 时用 `config.SubscriptionToken()`，不用请求者带来的
   token**。纵深防御：即便上游鉴权哪天被绕过放行了 api-key，落进客户端配置里的也只会是低权限值
3. **`app/server.go` 的 `authMiddleware` 显式拒绝订阅凭据**，且该分支放在「api-key 比对失败
   之后」，不会误伤正常的 api-key 调用
4. **两者被设成同一个值时隔离不生效**（`IsSubscriptionOnlyKey` 返回 false）。这是允许的用户
   选择，但 `ensureAPIKey` 会在启动日志里明确警告，否则用户会误以为已经安全
5. **必须加进 `sensitiveConfigKeys`**，否则它会以明文经 `/api/config` 下发给前端。脱敏与还原
   必须成对，回归见 `app/redact_test.go` 的 `TestRedactSubscriptionKey` / `TestRestoreSubscriptionKey`
6. **`cmd/subctl validate` 不再打印明文 api-key**（输出常被贴进 issue 或聊天）

## 6.4 登录失败按来源退避（2026-11-27）

bcrypt cost 12 单次约 200-400ms（这是防离线爆破的正确设计），但它同时让登录接口成为廉价
DoS 开关，并发打几千次错误密码即可吃满 CPU。

实现（`app/login_throttle.go`）：

| 参数 | 值 | 理由 |
|---|---|---|
| `loginThrottleMaxFailures` | 5 | 正常人手滑两三次不触发，脚本爆破立刻被拦 |
| `loginThrottleWindow` | 10 分钟 | 滑动窗口 |
| `loginThrottleCooldown` | 5 分钟 | 冷却期 |
| `loginThrottleMaxEntries` | 4096 | 记录表上限 |

四条容易做错的地方：

1. **限流判定必须在 bcrypt 之前**。先跑完 bcrypt 再拒绝，限流就失去保护 CPU 的意义
2. **来源必须用 `getClientIP(c)`，不能用 `c.ClientIP()`**。后者无条件采信 `X-Forwarded-For`，
   攻击者每次换伪造值就能让计数各自归零，更能反过来把别人的 IP 打进封禁名单。
   `getClientIP` 默认只认 TCP 真实来源，仅在 `trusted-proxy-ips` 命中时才信 XFF
3. **表满时必须失败关闭，不能整体重置**。原实现的「清不出空间就整表重置」给了攻击者一条
   解封路径：用 4096 个不同来源灌满表触发重置，自己原本的封禁记录一并消失。
   回归见 `TestLoginThrottleNoResetBypass`
4. **冷却到期必须自动恢复**，否则一次误操作会把管理员永久锁在门外

成功登录清零计数；限流拒绝返回 429 且不执行 bcrypt。

部署影响：登录失败 5 次封 5 分钟。挂在 Cloudflare 后面必须在 `trusted-proxy-ips` 填 CF
边缘 IP 段，否则所有用户会共用同一个来源（反代 IP），容易被一起限流。
`warnTrustedProxyMissing` 在启动时检测并告警。

## 6.5 登录限流窗口的一个误报（记下来防再犯）

审查报告称 `loginThrottle.allow()` 窗口到期清零计数导致限流失效，可无限续杯。
实测读代码不成立：`allow()` L66 先判 `now.Before(st.blockedUntil)` 直接拒，封禁是独立于
计数的第二道闸，不随 `firstFailure` 过期而解除。`fail()` L100-107 在 `failures >= 5` 时设
`blockedUntil = now+5min`。攻击者按「每次送 4 次、等 10 分钟」永远触发不了封禁。
把窗口滑动误读成封禁被清除，是这类误报的典型形态。

## 6.6 全栈黑白盒安全测试（2026-11-26，commit c8b9f54）

方法：白盒 5 路并行审查（鉴权与凭据、外部输入攻击面、并发与资源、配置迁移、测试质量）
加 2 路交叉核实与黑盒发现复核；黑盒用当前源码构建独立镜像在独立端口与卷上跑 100+ 条
真实 HTTP 请求（路径穿越 10 种编码变体、鉴权绕过、SSRF、状态机、并发压测、巨型畸形输入、注入）；
端到端造上游组产物、消费组引用它、触发检测、校验 11 个产物内容与凭据剥离。

最严重的三条：

1. **一条请求即可让服务永久瘫痪**。`POST /api/config` 无大小限制、无内容校验、无备份、
   缺字段也写；而启动时 `yaml.Unmarshal` 失败直接 `os.Exit(1)`，没有任何自动回滚。
   实测容器 `Exited (1)`，唯一出路是手工修文件。附带发现：提交 `api-key: 'x'` 后热重载
   立刻生效，操作者自己也被锁在门外
2. **订阅 token 就是管理凭据**（安全审查员认定为本轮唯一 HIGH 级提权路径）。
   `save/save.go` 把 api-key 明文写进每份 `mihomo.yaml` 发给所有订阅客户端，而 `/api`
   中间件接受同一个 `X-API-Key`，于是「拿到任意一条订阅链接 → 拿到 api-key → 重写整份
   服务器配置」。本条在 2026-11-27 由 §6.3 的 `subscription-key` 解决
3. **初始化完成后仍可改账号密码**。`handleSetup` 只校验会话不检查 `a.Initialized`。
   实测持有效会话改成 `hacker/NewPass12345`，新账号登录成功原密码立刻 401。
   修法：检查 `Initialized`（409）加新增 `change-password`（要求旧密码）

SSRF 防护只做了一半：项目对「拉取」有防护（`proxy/fetch.go` 的 `guardDialer`），对「连接」
没有，而连接离外部数据更近。三条 HIGH 全在出站边界：

| 位置 | 缺陷 | 后果 |
|---|---|---|
| `check/check.go` DialContext | 节点 `server` 直接决定拨号目标，零校验 | 恶意源可做内网端口扫描 |
| `proxy/fetch.go` 白名单 | 按裸 IP 放行全部端口加对该本机请求注入真实 `X-API-Key` | 302 到任意本机端口即送管理密钥 |
| `proxy/parse/yamlchunk.go` | 检测到 YAML 别名退回整体解析 | 385 字节别名词典可展开出百万级对象 |

第三条的关键认知：goccy 的 `maxDecodeDepth=10000` 只限制嵌套深度，别名是横向指数膨胀、
深度只加 1，那条限制完全不奏效。实测 goccy v1.19.2 真的会展开别名。

值得保留的正确设计（不要误改）：

- 路径穿越五处重复校验（`save.go:363`、`writeGroupYAML:611`、`gateway.go:79`、
  `share_handler.go:250`、`nodes-view:771`），判据用 `filepath.Rel` 而非前缀比较
- `utils.IsLocalURL` 做真实 DNS 解析查私网与回环，是防 `nip.io` 绕过的正解（但它不能当
  安全判据用，见 §3.9）
- YAML 序列化注入不存在：goccy 的 `IsNeedQuoted` 会自动给含 `: `、`#`、`*` 或首字符 `-`
  的值加引号，实测恶意节点名反向解析结构完好
- 前端零 `dangerouslySetInnerHTML`；`/api/logs` 走 `c.JSON`
- `ensureAuth` 的失败顺序（先写密码文件、后落盘 auth.json，失败则回滚密码文件）考虑到了
  「用户被永久锁在门外」这一最坏结局

测试质量：9 条假绿。最典型三条：`check/decay_test.go` 整个文件是打印程序，
`else { t.Log("测试通过") }` 把「没触发上界」自我宣告为通过；`utils/notify_test.go`
三个测试零断言且 `TestURLs` 全被注释成空切片；`app/share_store_test.go` 的 `TestShareExpiry`
只验证「我设的时间是过去的」，真正该验的「过期分享被拒绝」零覆盖。
另有 3 条未门控的真实外网测试（`TestCheckGemini`、`TestCheckCopilot_Success`、
`TestCheckSpeedConcurrently` 下载 93 个外网地址、`utils/proxy_test.go` 扫 280 个域名），
无网络环境下必然失败或空跑。

修复清单（24 文件 +1262/-103）：

新增 `app/atomicfile.go`（`writeFileAtomic` 临时文件加 rename、`backupConfigFile`）、
`check/dialguard.go`（`isForbiddenDialTarget` 字面 IP 加 DNS 解析后判定）、
`app/fixes_regression_test.go`（8 条回归）。

关键改动：`updateConfig` 五道闸（1MB 上限 / 空内容拒绝 / YAML 预检 / 写前备份 / 原子替换
加显式重载）；`loadConfig` 从 `.bak` 自愈，损坏现场留 `.corrupt.<时间戳>`；`handleLogout`
轮换 `session_secret`；`WithNewCredentials` / `RotateSessionSecret` 产出副本，Save 成功后
整体替换；`auth.json` 原子写；加密分享改用 HttpOnly Cookie（`Path=/sub`，值 = sha256 摘要），
模板与 URL 不再带密码；拉取白名单收窄到 `host:port` 加 `CheckRedirect`（限 3 次加跨主机
剥凭据头）；测活加私网拦截加 `allow-private-targets` 开关；含 YAML 别名的订阅跳过整体解析；
`InitMemory` 导出并在 `checkProxies` 入口调用一次；组名加 Windows 保留名黑名单；
`/api/proxy/check` 拦内网；`/admin/theme` 写接口加鉴权；`UnifiedAuthMiddleware` 空 key 改 503。

部署影响（升级必读）：

1. **`allow-private-targets` 默认 false**：若订阅的是自建内网中转节点（局域网里的 hysteria 等），
   升级后需显式置 `true`
2. **加密分享 `/sub/<密码>` 仍可用**，但验证通过后改由 Cookie 承载，页面上的「复制订阅链接」
   现在复制的是 `/sub/<文件名>`，同一浏览器需先验证过
3. **`POST /admin/theme` 需凭据**：Web 前端未调用该接口（那是 Wails 桌面版用的），不受影响
4. **`/api/config` 拒绝空内容**
5. **配置文件损坏时自动回滚到 `.bak`**，日志会打印「已从备份恢复」与损坏文件路径

## 6.7 `auth.json` 持久化与 api-key 落盘

**api-key 随机生成只写内存不落盘（CAND-21，升为 P1）**：`config.yaml.example` 默认
`api-key: ''`，首次部署即走随机分支；重启后磁盘仍为空，再生成新 key。而 `subscription-key`
留空时 `SubscriptionToken()` 回退到 `api-key`，每次重启所有订阅链接集体失效。
日志又 `maskSecret` 打码，用户拿不到新值。

修法：`config_migrate.go:531` 加 `server.go:235` 的 `ensureAPIKey` 在生成后落盘。

## 6.8 加密分享下载的 301 坑（FIX-02，commit `bcc63b1`）

根因是 gin catch-all 的 301：`/sub/all.yaml` 被重定向成 `/sub/all.yaml/`，`relPath="/"` 漏判。
台账原方案「改 URL 形态加向后兼容」是多余设计，真正根因是一行条件，已发链接全部继续有效。

同批 `bcc63b1` 修正 CAND-07 的可信代理注释口径并实现 `warnTrustedProxyMissing` 启动警告；
`d812a38`（FIX-05）端点加固四项：体积上限挂路由组而非逐个 handler、`recipient-url` 列表脱敏
（新增 `config_redact_list.go`）、重复键按序还原；`b0deb41`（FIX-07）见 §7.5；
`d4c5893`（FIX-08）顺手修六项，`check/platform` 由必红变必绿。

---

# 七、Git、分支与运维

## 7.1 分支模型

- **`master`**：稳定可发布分支。CI（`.github/workflows/docker.yml`）只在此分支推送时
  自动构建镜像
- **`dev`**：日常开发分支，功能完成后合入 master
- **当前工作分支**：`fix/deep-review-20261201`，领先 master 153 个提交（2026-12-05 实测）

已删除的 `main` 分支：曾有 77 个提交与 master 的 41 个旧提交分叉，11-04 后 master 停止更新，
全部工作都在 main 上。11-14 将 main 内容接管为 master 并强推，旧 master 的提交已丢弃
（其中 `check/group_check_test.go` 引用的三个函数在 main 上已不存在，属过时死测试）。

本地 `master` 的 upstream 需手动指向 `origin/master`（重命名后会残留 `origin/main` 的追踪，
用 `git branch --unset-upstream` 后重新 `-u`）。

2026-12-05 清理记录：删除 `feat/astryx-ui`（Astryx 设计系统接入，4 个提交，44 文件 +6783 行，
确认放弃该方案）与三个 `t3/*` 自动快照分支（内容与 `dev` 完全相同的 tree `b8c214be`，
独有提交 0）。删除前对应的四个 worktree 已移除，其中两个含未提交改动，核实后确认都是
被后续提交取代的过时副本（`save.go` 守卫已进 HEAD，`stripQuery` 用 `u.User = nil` 比
worktree 的 `neturl.User("xxxxx")` 更正确，裸 `%m`/`%d` 走 `bareCodeRegexes` 比直接移除更正确）。
`feat/astryx-ui` 的 SHA 记录：`6795731` `491b2dc` `da5310f` `caf729b`，reflog 可恢复。

`backup/pre-redact-scrub-20261128-152741` 已被当前分支包含，是安全的历史备份，保留。

两个 stash：`stash@{0}` 是 `feat/astryx-ui-rewrite` 上的 ExportDialog 改动，
`stash@{1}` 是 `feat/groups-ui-table` 上的 `.gitignore` 两行改动，均为陈旧 WIP。

## 7.2 本机构建环境

- 本机原本 `CGO_ENABLED=0` 且无 C 编译器，`app` / `substore` 包（依赖 quickjs）无法编译。
  2026-11-25 Sub-Store 移除后 quickjs 一并删除，现全仓无 `import "C"` 也无 `#cgo` 指令，
  **`CGO_ENABLED=0 go build` 实测可构建**（2026-12-05 验证，退出码 0，二进制能启动）。
  Dockerfile 里的 `CGO_ENABLED=1` 是 quickjs 时代的历史遗留，不是必需
- 若仍需本地跑测试且遇到 CGO 相关包：MSYS2 装 `mingw-w64-ucrt-x86_64-gcc`（GCC 16.2.0），
  路径 `E:\DevTools\msys64`（`C:\msys64` 是符号链接；MSYS2 安装锁文件残留时先删
  `var/lib/pacman/db.lck`）。三要素缺一不可：`CGO_ENABLED=1`、
  `CC=C:/msys64/ucrt64/bin/gcc.exe`、`PATH` 必须以 Windows 分号风格把
  `E:\DevTools\msys64\ucrt64\bin` 放在最前。用 POSIX 冒号风格 PATH 会让 `cc1.exe` 找不到
  同目录 DLL，报 `0xC0000135`，而 Go 只显示 `cgo.exe: exit status 2` 不打印真实原因，
  极易误判为编译器损坏
- 命令模板：
  ```
  CGO_ENABLED=1 CC=C:/msys64/ucrt64/bin/gcc.exe CXX=C:/msys64/ucrt64/bin/g++.exe \
    PATH="E:\DevTools\msys64\ucrt64\bin;%PATH%" go test ./config/ ./proxy/ ./check/ ./save/ ./utils/ ./app/
  ```

## 7.3 Windows 上跑全量 app 包会超时

`go test ./app/` 全量在本机跑不完：`TestLoginSuccessResetsCounter`（`app/login_throttle_test.go`）
要多次跑 bcrypt cost 12，单条就吃掉大量时间，整包 600 秒以上仍不结束。这是既有测试的固有成本。
验证特定功能时**必须用 `-run` 精确筛选**，否则会被无关的慢测试拖到超时，
看到 `FAIL ... 627.211s` 会误判成自己的改动有问题。

既有红灯 `TestShareAllowedFiles` 已于 2026-11-26 修正：mihomo.yaml / history.yaml 移入
「必须拒绝」列表，固化「分享码不等于管理员钥匙」。`share_handler.go:22` 出于安全考虑
只剩 `all.yaml` / `all-raw.yaml`（mihomo.yaml 内嵌真实 api-key，history.yaml 保留上游
订阅原始 URL，仅凭分享码即可拉取等于管理员钥匙，CRITICAL）。修测试会让安全倒退，
正确做法是更新测试断言而不是把文件加回白名单。

## 7.4 配置写与迁移的安全闸

**迁移写出重复键毁配置（C-30 与 C-41）**：`rewriteRenameNode` 只向后扫、无块边界，
一个函数两个 bug：前面有 `enhanced-tag` 就写重复键（服务起不来），扫到文件末尾就删掉
后续所有组的 `enhanced-tag`。真正让它能发生的根因是 `migrateConfig` 写前不校验输出，
已补 `yaml.Unmarshal` 预检加 `writeFileAtomic`。

修复过程连错两次：第一版块边界用 `<=`，但同缩进的兄弟键属同一个块（`hasKeyAtIndent:792`
用 `< indent`），用 `<=` 会让块内只剩目标键自己，去重永远不命中；另一处是变量名 `url`
遮蔽了 `net/url` 包名，`url.QueryEscape` 报 `undefined (type string has no field or method)`。

`renameKeyLine(content, oldKey, newKey)` 按行只改键名，保留缩进、值、行尾注释与 `\r`，
返回 `(新内容, 是否改动)`。`hasKeyAtIndent(lines, idx, key, indent)` 判重必须限定在同一
YAML 块内，按整文件搜索会误删第二个组的 `display-name`（每组缩进相同）。`dropKeyLine(content, key)`
只删「key 行加紧邻上方连续注释」，不碰空行，不碰键行之后的注释。迁移幂等，二次运行 `changed=false`。
单测 `app/config_migrate_test.go` 固化 8 条契约（含 CRLF 保留与块内判重）。

**`updateConfig` 是无锁的读-改-写（P2，未修）**：从读盘到原子写全程无 mutex，
`app/atomicfile.go:24` 的临时文件名固定为 `base+".tmp"`，两条并发 `POST /api/config`
会在同一临时文件上互覆。根因不是 `.tmp` 而是缺 CAS，即便文件名唯一后写者仍会静默覆盖先写者。
实际触发需要两个管理员同时保存，单管理员模型下概率低。

**`updateConfig` 五道闸**（见 §6.6）：1MB 上限、空内容拒绝、YAML 预检、写前备份、
原子替换加显式重载。

## 7.5 数据竞争与生命周期

**ticker/interval 数据竞争（C-38）**：`if ticker != nil` 与 `.Reset()` 之间 `setTimer`
可置 nil，nil panic，race detector 实锤。加 `timerMu`，所有临界区短且无嵌套
（`setTimer` 解锁后才可能调 `useIntervalTimer`）。

**FIX-07 生命周期**：`sync.Once` 不可行（`setTimer` 每次热重载都要关闭旧 `done` 并重建
新通道，`sync.Once` 只能关一次），正确修法是让 `Shutdown` 与 `setTimer` 共用一把锁、
一段逻辑（`stopTimerLocked`）。

**`Shutdown` / `Run` 的 defer 无锁读 `ticker` / `cron`**：与 C-38 同型，`setTimer` 在热重载
goroutine 里会把它们置 nil。

**包级 lastNotify / isSysProxy / latestVersion 无锁（C-39）**：启动探测与定时任务并发读写，
`/api/version` 无锁读。`lastNotify` 加 mu、`isSysProxy` 改 `atomic.Bool`、`latestVersion`
改 `atomic.Value`。

**`configureTrustedProxies` 无锁重建包级 map（自引入，修正后）**：加进 `onConfigChange`
之后有了并发，保存配置的 goroutine 正在 make 新 map 并逐条插入，同时到达的请求在
`isTrustedProxy` 里读同一个 map，Go 运行时 `fatal error: concurrent map read and map write`，
进程直接退出无法 recover。修复前它只在启动写一次，所以是修复引入的。改用 `atomic.Value`
不可变快照。

**`*config.GlobalConfig = newConfig` 整结构逐字段覆盖完全无锁（架构级，刻意不修）**：
检测 goroutine 并发读其中的 `NameServer` 切片与 `ProxyNameserverPolicy` map 同样可能触发
运行时 fatal。修它要把全局配置改成 `atomic.Pointer[Config]` 或加 RWMutex，动到几十处
`config.GlobalConfig.X` 读取点，风险远高于收益。这是架构级既有设计，要修应单独开一轮。

**`Fetching` 标志提前返回未复位（B-04，commit 6175aef）**。

## 7.6 `ensureAuth` 从未被生产代码调用（最严重的一次缺陷）

`ensureAuth` 只存在于测试里，`App.Initialize()` 的调用链上完全没有它。真实进程启动后
`app.auth` 永远是 nil，所有鉴权接口返回 503「凭据未加载」，登录页永远点不进去。
计划文档从头到尾都没有「在 Initialize 里调用 ensureAuth」这一步，是端到端验收（启动真实进程）
才暴露的。现已在 `Initialize()` 的 `InitConfigLoad()` 之后、开监听之前调用。

同批修复的既有缺陷：

- 初始密码曾明文进日志（`ensureAuth` 把账号密码打 `slog.Warn`，而 `/api/logs` 只需 api-key
  即可读该日志，api-key 又明文进入订阅产物）。现改为写入 `auth-initial-password.txt`（0600），
  初始化成功后自动删除
- `authMiddleware` 在配置未加载时 panic（直接访问 `config.GlobalConfig.APIKey`）。现加 nil 保护
- api-key 曾被明文写入启动日志（WebUI 禁用时 `slog.Info(..., "api-key", GlobalConfig.APIKey)`）。
  现只保留「仍可通过已配置的 api-key 访问订阅文件」的文案，不再打印值本身
- 导出接口鉴权口径不一致（`/api/export` 挂只认会话的 `requireSessionMiddleware`，
  脚本用 `X-API-Key` 调导出得 401）。现改用 `authMiddleware`（会话或 X-API-Key），与其余接口统一

## 7.7 端到端验收表（2026-11-26 实测）

启动真实进程（临时目录、`:18199`、独立 api-key）逐项验证：

| 验收项 | 结果 |
|---|---|
| 首次启动生成凭据 | `auth.json`(320B) 加 `auth-initial-password.txt`(224B) 均生成 |
| 日志不含明文密码 | 用密码文件里的真实密码串 grep 日志，0 命中 |
| api-key 不能登录网页 | `Cookie: scp_api_key=...` 或 `?token=...` → `/admin` 均 302 |
| 无凭据访问面板与导出 | `/admin` 302，`/api/export/links` 401 |
| api-key 访问导出 | `X-API-Key` → 200；拉订阅 404（产物未生成，非 401） |
| 初始密码登录 | `{"needSetup":true,"ok":true}`，响应头带 `#HttpOnly_...scp_session=eyJ1Ijoi...` |
| 会话访问面板与导出 | Cookie → 均 200；`/api/auth/status` authenticated true |
| 初始化改账号 | `{"ok":true}`，初始密码文件删除，`auth.json` 用户名变 `myadmin` 且 `initialized:true` |
| 旧会话失效 | 旧 Cookie → `/admin` 302（`session_secret` 已轮换） |
| 新密码登录 | `{"needSetup":false,"ok":true}`，新会话可用，错误密码 401 加统一文案 |

## 7.8 升级部署注意

1. 首次启动后必须立即登录并完成初始化，否则 `auth-initial-password.txt` 会一直留在磁盘
2. 升级后旧日志仍可能含历史明文密码（lumberjack 保留 `MaxBackups 3` / `MaxAge 7` 天），应清一次
3. api-key 依然会明文写进订阅产物，这是订阅协议决定的。它是机器凭据，不能登录网页
4. HTTP 部署下 Cookie 不带 `Secure`（按协议动态判定）。公网部署应通过反代提供 HTTPS 并设置
   `X-Forwarded-Proto: https`，否则会话明文传输

---

# 八、审查方法论与历史账目

> 这部分记录的是「怎么查出问题、怎么避免误判」，比单条结论更值得保留。

## 8.1 委派通道的可用性

2026-11-29 在 T3 Code 环境下派子代理，`claudeAgent` 的三个高端模型全部不可用：

| provider | 模型 | 结果 |
|---|---|---|
| `claudeAgent` | `claude-opus-5-5` | 400「requires adaptive thinking」，传不传 `effort` 都一样 |
| `claudeAgent` | `claude-sonnet-5-5` | 503「No available channel」 |
| `claudeAgent` | `claude-fable-5-2` | 503「No available channel」 |
| `antigravity` | `claude-sonnet-4-6` | 可用，但个人配额极易耗尽（6 路跑一半即 quota reached，重置需 5 小时） |
| `codex` | `gpt-5.6-sol` | 503，被映射到 `muse-spark-1.2-contributor-max`，渠道池空 |
| `opencode` | `opencode/beam-free` | 可用，实测可并行 4 路，当时首选 |

根因：`claudeAgent` 与 `codex` 最终都打到同一个 NewAPI 网关（`http://127.0.0.1:15726/v1/responses`
→ `api.wenxi.dev`），网关里这些模型的渠道池是空的。换 provider 常常只是换了个名字。

识别特征：整批代理几乎同时 `failed`，且每条末句完全相同，这是通道问题不是任务书写错，
不要为此改写任务内容重试。

2026-12-01 起改用原生 Claude Code 子代理，不再用 opencode（地区封锁 / TLS 失败率高）。
原生通道是干净的。

## 8.2 三轮委派协议

分区审 → 对抗验证专去证伪 → 复核判断，禁止自证。

**总控自己的结论同样要复核**。§35 那轮我采信了子代理的错误前提「`PathEscape` 不转义逗号」，
实测 `url.PathEscape(",") == "%2C"` 确实转义。误报率接近一半（5/11 条在复核后被推翻），
这个数字证明「代理报的必须复核」不是谨慎是必需。

## 8.3 误报的四类形态（识别方法）

| 类型 | 实例 |
|---|---|
| 设计选择当缺陷 | `enable-web-ui:false` 仍开 `/api`（文档明写「仅启动订阅服务相关接口」） |
| 正确实现当缺陷 | `WithNewCredentials` 值拷贝加整体替换（这是正确的不可变模式） |
| 风格偏好当缺陷 | `key={idx}`（改用组名在编辑期间临时重名时反而产生重复 key） |
| 夸大影响面 | `fetching` 泄漏但前端全程不读；`check_success_limit` 前端不渲染 |

## 8.4 我自己犯过的错（按类型归档）

**递归怀疑必须先看终止条件**：怀疑 `config.go:56` 的 `return app.loadConfig()` 无限递归到栈溢出，
读 `tryRecoverFromBackup` 后证伪，L92-97 先验证备份自身能否解析，不能解析就 `return false, ""`，
坏备份不触发恢复，递归最多 2 层。

**写注释声称做了某事时，必须回代码确认它真的做了**：C-41 注释里写「已做过 YAML 校验」，
核实后发现并没有；C-44 注释说「走 requestClose」而该函数不存在（grep 零命中）；
CAND-07 注释里写「见 warnTrustedProxyMissing」而该函数不存在，后改为真正实现它。

**测试复刻结构而非调真实代码**：第一版 scheme 测试自己复刻了一份校验逻辑
（`containsBadScheme`），变异验证把 handler 里的校验关掉测试仍是绿的。重写为真实走
`updateConfig` handler 后才抓到（响应 200 对 400 加文件是否真被写入）。

**写「不应该发生」类断言时，先想清楚什么形态才算真的发生**：第一版断言
`!strings.Contains(body, "evil=true")`，但 `evil=true` 作为已转义字段值的一部分出现
（`1.2.3.4%2Cevil=true`）是完全正确的，正确判据是按结构字符 `,` 与 `=` 切分后不该出现
独立键。另一处是 8 条静默日志断言方向整体写反（匿名用例本期望「被记日志」却写成「记了就报错」）。

**拆分正则表时先确认哪些变体属同一语义**：把裸码从 `dateRegexes` 拆到 `bareCodeRegexes` 时
连带删掉了 `{mm}` / `${mm}` / `[mm]` 花括号变体，`TestDynamicDateEngine` 立刻变红。
另一个更隐蔽：单码逐个替换时 `%m%d` 的第二个匹配尾随字符正好是下一个占位符的 `%`，
随 `$2` 原样保留，结果变成 `12%04` 而不是 `1204`。修法：捕获组写成 `(?:%[ymd])+`
整段序列一次匹配逐码拼接。

**`go build` 报未定义 X 时，先确认 X 所在的文件在不在磁盘上**。某通道报「converter/script 包
不编译」（P0），实测 `go build ./converter/script/` = 0，该通道是在工作树被清空的窗口期跑的编译。

## 8.5 第五至七轮的可达性分级（校准审查成本）

三条并行的真实缺陷（commit `0f0ef72`）：

| 编号 | 缺陷 | 关键点 |
|---|---|---|
| C-42 | `hasDatePlaceholder` 裸子串匹配 | 对整个 URL 扫 `"mm"/"dd"/"yy"/"day"/"month"`，而 `dateRegexes` 才是权威定义（占位符必须带 `${ymd}`/`%Y%m%d` 这类标记）。实测 5 个真实订阅里 4 个被误判：fatal 短路失效导致 404 仍对所有代理策略重试白等超时；全部失败返回 `ErrIgnore` 把真实网络错误记成「日期占位符不可用」 |
| C-43 | `ExtractAndParseProxies` scanner 无 Buffer | 同文件另三处都有 2~4MB Buffer，只这里漏。默认 64KB 上限，base64 长行一超，后续所有 `proxies:` 块静默消失且零日志（从不检查 `scanner.Err()`） |
| C-44 | 抽屉「放弃改动」永不关闭 | `if (d && dirty) { setWarn(true); return; }` 而注释说的 `requestClose` 不存在。叠加 Esc 被 preventDefault 拦截、遮罩有 `!dirty` 守卫，用户被困在抽屉里只能保存或删组 |

三条共性是「注释描述了一个正确的意图，代码没跟上」。

审查报告把大量缺陷标成 P2/P3 而未区分「生产可达」与「零引用」：

| 包 | 生产可达 | 依据 |
|---|---|---|
| `converter/producer` | 是 | `save/multiformat.go` 直接 import，六格式落盘 |
| `converter/model` | 是 | 同上 |
| `converter/parser` | 否（仅测试与 script 引用） | 生产路径不解析，节点已在 check 层结构化 |
| `converter/processor` | 否（仅 script 引用） | 同上 |
| `converter/script` | 否，但「上膛」 | 零生产 import，但 `init()` 注册 `processor.ScriptHandler` / `InputHandler`，任何未来 import 即启用 |

判据只有一条：`grep -rn "<包路径>" --include=*.go save/ app/ check/ proxy/ | grep -v _test` 空即不可达。
这一步应在动手前做。某轮报告的 13 条发现里 8 条落在零生产引用的包，若照单全修会花掉大半时间
改不影响任何用户的代码。

**接入 script/processor 前必须补的**：`RunString` 超时与 Interrupt、`ProxyUtils.download` 的
SSRF 防护、`isIPv4`/`isIPv6` 换 `net.ParseIP`（现用 `strings.Count(s, ".") == 3` 与
`strings.Contains(s, ":")`，`"host:port"` 与 `"http://x"` 都会被判成 IPv6）、`artifactProvider` 加同步。

## 8.6 已修条目索引（按簇）

**save 簇（DO-01 ~ DO-04）**

- DO-01 `skipPrimaryArtifacts` 残留 `&& len(historyPool) == 0`：`8e76f4f` 把判据改成 countAlive
  但只改一半。组只要引用过自己的 `history.yaml` 历史池就长期非空，守卫永不触发，恰好是
  长期运行的组完全失去保护。已实测复现：第一轮 1 alive，第二轮零可用且池非空，`all.yaml`
  变 `proxies: []`。残留条件由 `57c5074` 修掉，语义分层表见 §1.3
- DO-03 多格式产物用 `os.WriteFile` 直写（主产物早已原子写），写一半被杀留下半截 `surge.conf`。
  已改原子写（`0d9b86b`）
- DO-02 `writeGroupFile` 临时名加随机后缀；DO-04 `all-raw` / `nodes-view` 空结果时显式写空列表
  （`0d9b86b` 一并修，含 `isPrivateIP` 统一到 `utils.IsInternalIP` 补 CGNAT 判定 `3be8396`）

**converter producer 簇（EO-01 ~ EO-02，CAND-05/06/28/29/30，commit `c856336` + `f7fe361`）**

行式格式（surge/loon/qx/egern）的注入清理，在 18 处拼接点逐个 `sanitizeLineValue`，
不在取值函数内部清理（`pathOf` / `hostOf` 还被 `uri.go` 与 `singbox.go` 使用，在内部清理
会污染 URL 编码与 JSON 输出这两条正确路径）。

覆盖字段：`username`（Loon http/socks5 位置参数，逗号让密码错位）、`sni`、`ws-path`、`ws-host`、
`server`（URI 的 host 段允许逗号）、`cipher`、`flow`。`sanitizeLineName` 补 `%`→`%25` 再 `,`→`%2C`，
与 `sanitizeLineValue` 同序同口径（名字侧的逗号照样切断结构，实测产出
`1.2.3.4,evil＝true:8388 = ss, ...`）。

sing-box 四项：`buildSingBoxTLS` 对 hysteria2/tuic/anytls 等协议本身强制 TLS 的必须给
`tls: true`（解析层不写该字段，原产出无 tls 的 outbound 客户端拒绝连接）；hysteria2 的
平铺 `obfs` / `obfs-password` 需重排成 `obfs: {type, password}`；`httpupgrade` 原落进 default
返回 nil（节点被静默降级成裸 TCP）；reality 的 `reality-opts` 映射到 `tls.reality {public_key, short_id}`。

**proxy 簇（CAND-21 ~ CAND-26）**

| 编号 | 缺陷 | 关键点 |
|---|---|---|
| CAND-21 | `ensureAPIKey` 随机 key 只写内存不落盘 | 升 P1，见 §6.7 |
| CAND-22 | 裸 `%d`/`%m` 正则撞 percent-encoding | 实测 `%d0%bf%d1%81` 变 `040%bf041%81`，URL 彻底损坏 |
| CAND-23 | `url.Redacted()` 不遮 userinfo 用户名位 token | 见下方实测行为 |
| CAND-24 | 策略链用 `utils.IsLocalURL` 判本机 | 见 §3.9 |
| CAND-26 | `RenameDuplicateNodes` 两次独立编号 | rawList 是全集、proxiesList 是 alive 子集，编号空间不同，同一节点在 `all.yaml` 与 `nodes-view` 名字不一致 |
| CAND-25 | `history.yaml` 落盘未剥离 `_state` | 降 P3：全仓 grep 确认 `history.yaml` 从未被读回 `historyPool`，且 `groupFileAllowed` 白名单不含它 |

**实测 Go 标准库行为（勿凭记忆）**：

```
url.Redacted():  https://user:pass@host/s     → https://user:xxxxx@host/s
                 https://token@host/s         → https://token@host/s   ← 原样！
                 https://host/s?token=abc     → 不变（查询串需自己清）
```

`stripQuery` 显式 `u.User = nil` 再 `Redacted()`，不依赖 Redacted 处理用户名位凭据。

**CAND-22 与 %y**：台账写「移除裸 `%y/%m/%d`」，实际不能移除裸 `%y`，`(?i)` 下它本来就被
四位年份的 `%Y` 先匹配，移除会改变既有语义（`%y` 目前产出四位年份）。只移除裸 `%m` / `%d`。
捕获组用 `(?:%[ymd])+` 整段匹配。

**CAND-23**：台账写 `u.User = url.User("xxxxx")`，实际 `Redacted()` 对 `https://token@host/`
原样返回，而 `url.User("xxxxx")` 只把 token 换成占位符仍保留 userinfo 结构。要真正去掉必须
`u.User = nil`。

## 8.7 修复的边界与刻意不修

**不修理由**：`save-method` 零消费死代码、`unique_ips` 重启后退化、`updateConfig` 无锁读改写
（单管理员模型概率极低）、`*config.GlobalConfig` 整结构覆盖（架构级，见 §7.5）、
`converter/parser|processor|script` 三包的潜伏缺陷（零生产引用）、sing-box 忽略
`IncludeUnsupportedProxy`。

**台账不是规格**：FIX-PLAN 的「待修」标记不等于「未修」。五项里近一半条目在核实后
发现早已完成：CAND-08 静默日志（2026-12-01 已完成，8 条测试在）、CAND-90 isPrivateIP
（已改为 `utils.IsInternalIP`）、CAND-21 api-key 落盘（已在）、F-07 `.dockerignore`
（L92 已有 `blackbox/`）、A1-03 的 `access-token`（误报，全仓零命中）。
不核实就照单动手，轻则重复劳动，重则把已正确的代码改坏。

## 8.8 静默失效类缺陷的共同形态

三轮审查里反复出现的同一个模式：**安全判据或防护依赖了一个在真实部署形态下恒定成立的属性**。

- C-32 的 `isLocalRequest` 把裸主机名传给 `IsLocalURL`，`url.Parse("evil.example.com")`
  的 `Host=""` 主机名在 `Path` 里，`Hostname()` 返回空串命中 `host==""` 分支恒 true
- §3.8 的静默日志依赖 `isInternalSource(RemoteAddr)`，而隧道部署下每个访客 `RemoteAddr`
  都是 127.0.0.1
- C-28 的私网拦截拦的是「请求目标」而非「节点 server」，`DialContext` 收到的 `addr` 恒为
  `gstatic.com:443`（`CheckAliveWithFallback` 的固定目标），节点 server 由 mihomo 内部拨，
  `allow-private-targets` 自加入以来从未生效

识别方法：问「这个判据依赖的属性，在生产部署形态下是否仍然有区分度」。

---

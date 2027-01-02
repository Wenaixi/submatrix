# SubMatrix

按组独立检测的订阅管理工具。每个组配自己的订阅源、检测参数和分流模板，组之间按优先级串行执行，产物各自落盘、各自分发。内置 WebUI 与无头 CLI。

Go 后端加 React 前端，打包成单个二进制。云端、路由器、桌面环境都能跑；纯 Go 实现，不依赖 CGO。

## 特性

- 按组独立检测：每组自己的订阅源、检测参数、规则预设，组间按 `priority` 串行
- 组间优先级：`priority` 小的先跑，相同时按配置里的声明顺序
- 过滤双轨制：命中 `filter-protocols` 的节点计入 `skipped`，不进入 `all.yaml` 或 `mihomo.yaml`，但会保留在 `all-raw.yaml`；清空过滤并重新检测后可恢复检测
- 凭证指纹去重：`type + server + port + 凭证 + TLS`（含 SNI/Host）全字段指纹，同 IP 不同账号的节点都保留
- 组间引用：组 URL 可以写相对路径（`/group/<name>/all.yaml`），系统自动展开成带订阅凭据的完整地址
- 规则预设八档，默认 `mrs`（三套自组装的骨架加规则包）；内置模板策略组名以中文为主
- 每组落盘 `all.yaml`（已检测）、`all-raw.yaml`（全量原始）、`mihomo.yaml`（融合规则）、`history.yaml`（历史评分），另加 6 种客户端格式
- WebUI：设置表单、分组拖拽排序、检测报告、节点明细、日志查看；提供手机、平板、桌面与超宽屏布局，触屏支持长按排序、下滑关闭面板
- 无头 CLI `subctl`，容器和服务器上精确读写配置
- 位置角标 `HK²`（非 CF 直连）、`HK¹⁺`（CF 同区）、`HK¹-US⁰`（CF 跨区）

## 快速开始

### Docker

```bash
docker run -d \
  --name submatrix \
  -p 8199:8199 \
  -v ./config:/app/config \
  -v ./output:/app/output \
  --restart unless-stopped \
  wenxiloveyou/submatrix:latest
```

`config/` 与 `output/` 是唯一需要持久化的两个目录：前者存配置、`auth.json` 与日志，后者存全部检测产物。容器内工作目录是 `/app`，默认监听 `:8199`。

镜像以非 root 用户（UID 10001）运行。Linux 宿主机上先 `chown -R 10001:10001 ./config ./output`，否则容器写不了配置与产物；Windows / macOS 的 Docker Desktop 挂载可跳过。

首次运行先写出默认配置并退出；随后的成功启动才生成 `auth.json` 和初始账号密码文件 `auth-initial-password.txt`。使用 `--restart` 的 Docker 会自动完成第二次启动。浏览器打开 `http://localhost:8199/login` 用该文件里的初始账号登录，按提示完成初始化（改账号密码），密码文件随后自动删除。

国内网络或受限网络下重建容器时的额外参数（清空代理变量、指定 DNS）见[部署注意](#部署注意)。

### 二进制

当前自动发布只提供 Docker Hub 多架构镜像，GitHub Releases 不含预编译二进制或压缩包。需要直接运行可执行文件时，从源码构建：

```bash
CGO_ENABLED=0 go build -o submatrix .
./submatrix -f ./config/config.yaml
```

（Windows 下产物名为 `submatrix.exe`。）`-f` 指定配置文件路径，留空取默认位置。首次运行只生成默认配置并退出；再次运行才启动服务，并生成 `auth.json` 与初始账号密码文件 `config/auth-initial-password.txt`（权限 0600，不进日志），完成初始化后自动删除。Go 与 goja 都是纯 Go 实现，不需要 CGO 和 C 编译器。

## 登录与凭据

两套凭据，职责不重叠：

| 凭据 | 用途 | 存在哪 |
|---|---|---|
| 用户名 + 密码 | 只用来登录网页 | `config/auth.json`（权限 0600，已 gitignore） |
| `api-key` | 只服务程序化 API（订阅端点只认 `subscription-key`） | `config/config.yaml` |
| `subscription-key` | 只服务订阅下载 | `config/config.yaml`，留空时启动自动生成 |

`api-key` 登录不了网页。`auth.json` 丢了就删掉它重启，会重新生成随机初始账号并写入 `auth-initial-password.txt`。

`subscription-key` 是订阅专用凭据：留空或与 `api-key` 相同时，会自动生成一个独立的 16 位随机值并落盘；订阅端点只认它，`api-key` 拉不到订阅，这是刻意的边界。轮换它之后旧订阅链接需重新分发。

## 核心概念

### 组

组是执行单元：一组订阅源加一组检测参数加一个规则预设。写在 `config.yaml` 的 `groups` 段：

```yaml
groups:
  - name: free-a
    remark: 公网免费 A 组      # 中文备注，纯展示
    priority: 10               # 越小越先执行
    check-speed: true
    min-speed: 0               # KB/s，0 不限制；WebUI 默认自动填 0，清空或非法输入回落 0
    rule-preset: pro_full
    filter-protocols: [http]   # 不检测但保留
    urls:
      - https://example.com/sub.yaml
    # local-content: 也可直接粘贴节点文本（URI / Base64 / 整份 YAML，上限 8 MB）
  - name: all-in-one
    remark: 全量聚合
    priority: 900              # 聚合组放最后
    filter-protocols: []
    urls:
      - /group/free-a/all.yaml # 相对路径引用别的组
      - /group/free-b/all.yaml
```

`name` 是唯一标识，只能用 `[A-Za-z0-9_-]`，它决定目录 `output/groups/<name>/` 和订阅端点 `/group/<name>/`。改名会让客户端手里那些链接全部 404。

只写 `sub-urls`、没有 `groups` 的旧配置会合成只读 `default` 组。分组页显示这一状态，并禁用「新增分组」与「保存配置」，避免整份保存空或不完整的列表时清掉默认分享。迁移不会自动发生。

点击「迁移为显式分组」并确认后，才会写入仅含 `name`、`remark`、`urls` 的三个键；其余参数沿用既有继承与内置默认。旧 `sub-urls` 保留但不再作为分组来源，原有默认分享及分享码不变，`sub-urls-remote` 不参与迁移。若本轮检测仍在进行，提交后提示待生效，需要在本轮检测结束后手动刷新页面。详见[功能与配置详情](docs-site/docs/Features-Details.md)第 12 节。

### 组级配置的生效口径

组级字段的默认来源分两类：`min-speed`、`media-check`、`success-limit` 与命名、ISP 相关字段先继承全局值，再被组级显式值覆盖；`timeout`、`download-timeout`、`media-check-timeout`、`download-mb`、`use-history-result` 等直接使用组级值或内置默认，不继承顶层同名项。全局 `timeout` 已废弃，不参与任何计算。

| 配置项 | 组里不写时 | 说明 |
|---|---|---|
| `timeout` | 8000 毫秒 | 单节点连接超时；填 0 或负数同样取默认 |
| `download-timeout` | 10 秒 | 测速下载超时；填 0 或负数同样取默认 |
| `media-check-timeout` | 10 秒 | 流媒体检测超时 |
| `download-mb` | 0（不限制） | 单节点测速流量上限；**0 是有效值**，表示不限制 |
| `min-speed` | 继承全局（示例配置为 128 KB/s，内置缺省为 0） | 0 表示不按速度过滤；新建组在 WebUI 里显式写 0 |
| `check-speed` | 按全局 `speed-test-url` 是否非空决定；组级显式值可覆盖，但全局值为空时仍强制关闭测速 | 启动时删除该键、留空值或写 `null`/`~` 会补成 `random`；只有显式带引号的空串 `''`/`""` 或具体地址能保留，前两种引号空串用于关闭测速 |
| `check-alive` | 开 | 关闭后不测活，也不执行测速、媒体和位置探测，不因位置查询添加角标或执行地区过滤。显式命名块、前缀或后缀等本地命名仍生效。`filter-protocols`、`node-type` 拉取过滤与落盘端口校验仍生效，命中或端口非法的节点计入 `skipped`，只留在 `all-raw.yaml` |
| `media-check` | 继承全局 | 是否检测媒体解锁 |
| `isp-check` | 继承全局 | 是否检测出口 ISP 类型（机房、住宅、移动等） |
| `isp-mode` | 继承全局 | `auto` / `local` / `off`；未知值保存时拒绝 |
| `filter-protocols` | `[http]` | 命中协议不检测，但仍进 `all-raw.yaml` |
| `use-history-result` | 开 | 是否把上一轮 `history.yaml` 的节点并入本轮复检 |
| `success-limit` | 继承全局 | 0 表示不限制 |
| `rule-preset` | `mrs` | 八档之一；未知值保存时直接拒绝 |
| `name-blocks` | 继承全局默认块序 | 显式写 `[]` 表示本组不用块，回退旧散装字段 |

超时配置只在组级值大于 0 时采用；未填、填 0 或负数都回退内置默认（测活 8000 毫秒，下载和媒体探测各 10 秒）。流量上限的 0 是有效的「不限制」值。

### 组间引用与公网地址

组 URL 两种写法：

- 绝对地址 `https://example.com/sub.yaml`，直接拉取。指向本机回环的地址会被拒绝
- 相对路径 `/group/<name>/all.yaml`，系统内引用，自动展开成 `<基准地址>/group/<name>/all.yaml?token=<订阅凭据>`

相对引用只接受本程序产物形态 `/group/<组名>/(all|all-raw|mihomo).yaml`；`history.yaml` 不在其列，它含上游订阅地址。

基准地址优先取 `public-url`，留空时回退 `http://127.0.0.1:<listen-port>` 让服务端自拉自己的产物。保存入口只做语法校验，`public-url` 显式配成本机回环地址不会被拒绝；运行期会把它当成未配置，打警告并回退本机自拉。`public-url` 只允许协议加主机加端口，带路径前缀会在保存时被拒绝。

浏览器下载订阅不用填 `public-url`，`/group` 出口会按当前请求域名更新本组 provider 直链。`/api/export` 复用这套下发逻辑，组分享 `/share` 和旧 `/sub` 加密分享是独立出口，不合并到这套凭据注入中间件。

### 过滤双轨制

`filter-protocols` 决定哪些协议不参与检测，默认过滤 `http` 明文：

- 命中的节点不测活、不执行测速和媒体探测，仍可在 `all-raw.yaml` 中保留供复检
- `all.yaml` 和 `mihomo.yaml` 只含已检测节点
- 清空 `filter-protocols` 就恢复全部节点的检测

### 检测流程

```text
ResolveAllGroups → 按 priority 排序 → 逐组串行：
  FetchGroupProxies（拉取来源并并入历史池 → 凭证指纹去重 → 协议过滤）
    → CheckGroup（测活 → 测速 → 媒体检测 → 重命名）
      → SaveGroup（落盘全部产物）
```

组间失败互不影响，`ForceClose` 能随时中断剩下的组。

## 订阅端点

客户端订阅走 `/group/<组名>/<文件名>`，只接受以下九种产物：

```text
all.yaml  all-raw.yaml  mihomo.yaml
surge.conf  loon.conf  qx.conf  singbox.json  stash.yaml  egern.yaml
```

明确拒绝 `history.yaml`（保留上游订阅地址与 token）与 `nodes-view.json`（前端内部视图载荷）。

鉴权只认订阅凭据，可用 `?token=<subscription-key>` 或兼容查询参数 `?api_key=`、`X-API-Key` 头、`Authorization: Bearer`。不接受网页会话 Cookie；`api-key` 不能拉订阅（启动时若发现它与 `subscription-key` 相同，会自动重新生成独立的 `subscription-key`，旧订阅链接需重新分发）。

另外几类对外入口：`/sub/*` 是需 `share-password` 验证后由 Cookie 访问的加密分享（Cookie 仅作用 `/sub`）；`/share/<分享码>` 是分享码分享，`/share/` 根路径另需 `share-password`；`/more/*` 读取 `output/more/` 下的公开文件。`/login` 公开；`/setup`、`/admin`、`/analysis` 需要已登录会话。

`share-password` 非空时至少 12 个字符。短于 12 位的已存密码在启动时只记警告，但下一次通过 WebUI 保存配置会被拒绝，需要先改到 12 位以上。

## 规则预设

| 预设 | 说明 |
|---|---|
| `pro_full` | 126 个策略组，含流媒体、AI、各厂全家桶、去广告与隐私拦截 |
| `pro_lite` | 精简策略组（Lite-CDN 模板） |
| `acl4ssr` | 经典 ACL4SSR 在线全量规则集（旧默认；AI 规则顺序有已知缺陷） |
| `direct_pure` | 纯节点直通，只有节点列表 |
| `custom` | 自定义外部模板，配 `overwrite-url`；未填地址时回落内置 CDN 模板 |
| `mrs`（默认） | 骨架加规则包，以 MetaCubeX MRS 为主，含 VPSDance classical AI provider |
| `sukka` | 骨架加 SukkA 规则包，另补少量 MetaCubeX 分类 |
| `minimal` | 骨架加极简规则包，零外部下载，只用内置 GEOSITE/GEOIP |

内置模板的策略组名以中文为主，品牌名采用中文圈通行译法（奈飞视频、油管视频、谷歌服务等）。

`pro_full` 模板共 31 个 provider：5 个 proxy-providers（指向本组产物）与 26 个 rule-providers（blackmatrix7 系列 24 个，含 Privacy，加 AdRules 去广告与 BlockPCDN）。rules 头三条是 `RULE-SET,BlockPCDN,REJECT`、`RULE-SET,AdRules,REJECT`、`RULE-SET,Privacy,REJECT`，先拦 PCDN、广告和追踪。

每组可用 `rule-overrides` 微调：`providers` 按名浅合并进预设，`rules` 非空时整段替换预设。渲染后检查占位符残留及已知字段、可识别列表中的目标和 provider 引用，例如 `RULE-SET` 对应的 provider、策略组成员的 `use` 引用；这不是对所有 mihomo 字段或规则目标的完整校验。校验失败由保存流程降级为纯节点配置，是否保留旧主产物取决于实际写入分支，见[零可用时的产物保留](#零可用时的产物保留)。

## 产物

每组产物在 `output/groups/<name>/`：

| 文件 | 内容 |
|---|---|
| `all.yaml` | 已检测通过的节点列表，客户端直接用 |
| `all-raw.yaml` | 原始层，保留 `skipped`、`slow` 等软禁用节点，也包含 `alive` |
| `mihomo.yaml` | 按规则预设融合后的完整 Mihomo 配置 |
| `history.yaml` | 本组历史评分池，包含仍有正分的旧历史节点，供下次检测复用 |
| `nodes-view.json` | 节点明细，带状态和原因，不含任何凭据 |
| `surge.conf` / `loon.conf` / `qx.conf` | Surge、Loon、Quantumult X 格式 |
| `singbox.json` / `stash.yaml` / `egern.yaml` | sing-box、Stash、Egern 格式 |

订阅直链 `<基准地址>/group/<name>/all.yaml?token=<凭据>`，Mihomo 配置在 `/group/<name>/mihomo.yaml`。九个可下载文件见[订阅端点](#订阅端点)。

多格式产物由本地 `converter` 包生成，不需要外部转换服务。节点状态只有 `alive`、`skipped` 与 `slow`。`skipped` 包括协议过滤、地区过滤、端口非法等跳过情况，统计与节点明细会区分 `protocol_filter`、`region_filter`、`port_invalid`、`unknown` 四类原因；`slow` 表示速度低于 `min-speed`。

`all.yaml` 与 `mihomo.yaml` 的当前可用集取自 `alive`，保存时仍做端口校验，并按 `success-limit` 截取。`all-raw.yaml` 是原始层，用于保留 `skipped`、`slow` 等软禁用节点；具体内容仍受保存阶段的端口校验、截取与写入降级影响。六种客户端格式按写盘流程从通过相应校验的可用节点生成，具体受端口校验、转换结果和写入阶段影响，单格式失败只影响该目标。

新抓取且测活失败的节点不进入当前主产物与六种客户端格式；历史池节点失败会扣分，分数仍为正时保留在 `history.yaml` 供下轮复检。写盘失败时的保留边界见[零可用时的产物保留](#零可用时的产物保留)。

### 检测诊断

分组表格、抽屉与节点面板会区分本轮检测尝试（`run`）和上次成功完成（`completed`）。`run` 有 `running`、`completed`、`failed`、`aborted` 四种状态；`completed` 记录最近一次成功完成且摘要可读取的轮次与时间。本次尝试失败、中止或摘要写入、读取失败时，上次完成的数字和跳过原因继续保留，不会被本次失败清空。

运行快照只保存在进程内存中，重启后丢失。重新检测前没有可对应的本轮快照时，已有落盘数字会标明来自旧产物或上次完成，不会当成本轮完成。旧产物缺少原因码，或原因码不在上述四类中时，界面按「原因未记录」展示。界面和接口不从总数差额推算或展示死亡数量，来源错误的独立口径见[功能与配置详情](docs-site/docs/Features-Details.md)第 11 节。

### 零可用时的产物保留

以下保护针对检测结果为 `alive=0` 的常规保存路径。检测结果有可用节点、但端口等后续过滤后主产物为空时，仍可能沿用空的主产物并清理六格式。

| 检测结果 `alive=0` 时磁盘已有的主产物 | 写盘结果 |
|---|---|
| `all.yaml` 与 `mihomo.yaml` | 保留两件主产物与六格式的上一代磁盘现状 |
| 只有 `mihomo.yaml` | 从其中的内联节点补建 `all.yaml`，后续转换按该节点集执行，保留原有 `mihomo.yaml` |
| 只有存有节点集的 `all.yaml`，或缺 `mihomo.yaml` 的其余旧状态 | 从旧 `all.yaml` 补建 `mihomo.yaml`，并按该节点集转换六格式；仅存空 `all.yaml` 时按空集补建并清理六格式，不可解析的数据保留现状 |
| 新组，或两件主产物都不存在 | 按空集写出两件主产物，并逐目标清理六格式 |

主产物成对写入正常成功后才继续生成六格式。部分回滚、重试后失败时，旧主产物与六格式可能跨代，不能保证六格式保持上一代；回滚失败后重试写 `mihomo.yaml` 成功时，流程仍会按新代更新六格式。

单个格式的转换失败、空输出或写入失败只针对该目标删除旧文件；删除失败时保留该文件并告警，其它目标仍各自处理。

## 命名

节点名默认由有序的 `name-blocks` 块列表拼出：块放在哪，它的输出就落在名的哪个位置，序号也一样。内置存储的规范列表有六项：`country → index → speed → platform → isp → custom`，分隔符默认 `|`，组级可以覆盖块列表与 `separator`。

组级省略 `name-blocks` 时继承全局配置；全局未配置时使用内置默认六块。只有显式写成 `name-blocks: []` 才表示本组不用块、回退旧版散装字段。块模式下，`enhanced-tag` 仍控制 `country` 块是否带 `HK²` 这类位置角标，`unify-name`、`node-prefix`、`suffix` 不参与命名。`countryTag` 是旧兼容块，解析时会启用 `enhanced-tag` 并从块列表移除，新配置不要再写它。

常用块类型有 `country`（国旗与中文地区名，`enhanced-tag` 开启时带位置角标）、`groupName`、`rawName`、`speed`、`isp`、`index`、`custom`（配 `text`），以及平台块。厂商块可写 `platform-openai`、`platform-gemini`、`platform-youtube`、`platform-netflix`、`platform-disney`、`platform-copilot`、`platform-tiktok`、`platform-x`、`platform-iprisk`。

内置列表里的 `platform` 是旧聚合块，承载全局已选厂商；代码默认例如 `iprisk/openai/gemini/youtube`。编辑器会把旧聚合块展开成上述各个 `platform-<厂商>` 块并移除旧聚合块；显式保留 `platform` 属于兼容写法。

`platform-<厂商>` 块同时决定该组实际检测的平台：有厂商块时，只检测块里列出的厂商。非空块列表中既没有 `platform` 又没有 `platform-<厂商>` 时，本轮不检测平台。旧聚合 `platform` 单独存在时，按全局 `platforms` 输出与检测。

`name-blocks: []`（需为显式空列表）时回退旧版散装字段：`unify-name`、`enhanced-tag`、`node-prefix` 独立生效，优先级 `unify-name > enhanced-tag > node-prefix`。三个都关闭时保留机场原名，再按需追加 `suffix`；`unify-name` 开启时会跳过后缀，块模式也不使用它。

| 旧字段 | 效果 |
|---|---|
| `unify-name` | 基础名 = `node-prefix` 或 `name`，自动补序号 `-N`，开启时跳过后缀 |
| `enhanced-tag` | 国旗加国家角标加序号，如 `🇭🇰HK²_1` |
| `node-prefix` | 只在原始名前加前缀，不改名也不查位置 |

WebUI 分组抽屉里有实时预览，改一项名字立刻变；速度、平台、ISP 使用示例值，序号由实际检测顺序决定。

## 无头 CLI

`subctl` 位于 `cmd/subctl`（用 `go build ./cmd/subctl` 构建），容器和服务器场景下精确读写配置：

```bash
subctl validate                         # 校验配置语法与关键字段
subctl get groups.0.name                # 点号路径 + 下标
subctl set public-url "https://sub.example.com"
subctl groups list                      # 列出分组含优先级
subctl groups toggle free-b true        # 启停分组
subctl set groups.0.priority 10          # 改优先级
subctl presets                          # 查看预设目录
```

`set` 支持 bool、int、字符串和逗号分隔数组。`get` 默认脱敏；`--raw` 对无参查询、`groups`、`groups.N` 以及所有末段为目录数字下标的路径生效，不要求路径以 `groups` 开头。例如 `recipient-url.0` 会明文输出；`platforms.0` 虽只有一个标量，也会明文；非数字末段才继续脱敏。无参查询与 `groups` 相关命令只覆盖显式 `groups`，旧 `sub-urls` 合成的 `default` 组需经 WebUI 迁移后才会出现；`get` 是通用读命令，`validate` 的组计数也只列出显式组。`validate` 发现问题时返回非零退出码，可直接当部署前的配置闸门。

## API

`/api` 鉴权接受会话 Cookie、`X-API-Key` 头或 `Authorization: Bearer`；订阅端点（`/group/*`）只认订阅凭据，可用 `?token=` 查询参数、`X-API-Key` 或 Bearer，不接受会话 Cookie：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET/POST | `/api/config` | 读取 / 保存配置 |
| GET/POST | `/api/groups` | 组列表 / 整表保存（拖拽排序走这个）；GET 响应含 `legacyDefault{present,name,source}` |
| POST | `/api/groups/migrate-legacy` | 确认迁移旧全局 `sub-urls` 的 `default` 组（仅旧状态） |
| GET | `/api/groups/stats` | 各组节点统计；含 `skipReasons`、`run` 与 `completed` |
| POST | `/api/groups/:name/check` | 触发单个组的检测 |
| POST | `/api/groups/toggle` | 单组启停 |
| POST | `/api/groups/preview` | 导入预检与规则渲染预览 |
| GET | `/api/status` | 检测状态 |
| POST | `/api/trigger-check` | 手动触发检测 |
| POST | `/api/force-close` | 强制中断 |
| GET | `/api/version` / `/api/singbox-versions` | 版本信息 |
| GET | `/api/logs` / POST `/api/logs/clear` | 日志读取 / 清理 |
| GET | `/api/analysis-report` | 检测分析报告 |
| GET | `/api/nodes-view` | 节点明细 |
| POST | `/api/proxy/check` / `/api/proxy/check-github` | 代理 / GitHub 代理连通性测试 |
| POST | `/api/notify/test` | 测试通知渠道 |
| GET/POST | `/api/shares` | 分享链接列表 / 新建分享 |
| POST | `/api/shares/toggle`、`/api/shares/delete` | 分享启停 / 删除 |
| GET | `/api/shares/stats` | 分享统计 |
| POST | `/api/auth/login` / `logout` / `setup` / `change-password`，GET `status` | 登录与会话 |
| GET | `/api/export/links`、`/api/export/:name/:file` | 订阅导出链接与文件下载 |

## 配置速查

常用项见 `config/config.yaml.example`，文件内按主题附有说明；未列出的组级键可参考源码或文档站：

```yaml
public-url: ""            # 公网地址，可留空；显式回环地址通过保存校验，运行期视为未配置并告警回退
api-key: ""               # API 凭据，留空则自动生成并落盘；订阅凭据是自动生成的 subscription-key
subscription-key: ""      # 订阅专用凭据；留空或与 api-key 相同会自动生成并落盘，订阅端点只认它；升级时若因此轮换凭据需重新分发旧链接
listen-port: ":8199"
min-speed: 128            # 全局最低测速门槛示例值 KB/s（内置缺省 0）；组级显式 min-speed 覆盖它，新建组默认显式 0
enhanced-tag: false       # 增强位置角标
cron-expression: "0 2 * * *"  # 定时检测，填了就忽略 check-interval
check-interval: 2880      # 间隔分钟，cron 留空时才生效（服务端下限 60）
speed-test-url: "random"  # 删除键、留空值或写 null/~ 会在启动时补 random；显式带引号的空串（''/""）保持关闭
allow-private-targets: false # 默认在节点测活建连时拒绝内网地址；免检不走此校验，不覆盖所有网络出口
```

登录失败按来源退避：同一来源 5 次错误密码封 5 分钟。挂在 Cloudflare 后面时记得配 `trusted-proxy-ips`，否则所有访客会被算成同一个来源。

## 部署注意

**容器代理变量。** Docker Desktop 会把 `daemon.json` 里的代理注入每个新容器（典型值 `http://127.0.0.1:10801`）。容器里的 `127.0.0.1` 是容器自己，那上面没有代理，检测流量会全部 connection refused。重建容器时清空：

```bash
-e HTTP_PROXY= -e HTTPS_PROXY= -e http_proxy= -e https_proxy= -e ALL_PROXY= -e all_proxy=
```

需要访问宿主机上的代理时，写 `http://host.docker.internal:<端口>`，不要写 `127.0.0.1`。推荐用 `system-proxy` 作全局代理入口；组级 `fetch-proxy` 可覆盖拉取代理，显式空串强制该组直连，`proxy` 是检测代理。`/group` 转发和凭据注入仅适用于 `/group` 路由，分享出口不全部经过它；`allow-private-targets` 约束的是节点测活建连，免检不走此校验。用 `--add-host` 写死的宿主机 IP 会随网络切换失效，换网络后要重新确认。

**DNS。** Docker Desktop 默认注入的容器 DNS 不返回 HTTPS(type 65) 记录，带 ECH 的节点会全部测活失败。重建容器时显式指定公共解析器：

```bash
--dns 223.5.5.5 --dns 119.29.29.29
```

**反向代理。** 挂在 Cloudflare Tunnel 或其它反代后面时，把实际使用的回环地址（IPv4 或 IPv6）与反代网段写进 `trusted-proxy-ips`，否则所有访客共用一个来源 IP，一人输错密码会让全体被限流；`public-url` 有公网域名而该项为空时，来源也会全部塌缩成同一个。

**跨平台。** 项目纯 Go，无 CGO，按 `GOOS/GOARCH` 交叉编译即可（Makefile 有 `linux-arm` 目标，适合路由器）。Android 上没有本项目的 APK；独立项目 Subs Free 提供 Android APP，SubMatrix 在 Android 上可用 Termux 运行，见 [Android 教程](docs-site/docs/android.md)。Docker 官方镜像按多架构构建。

**数据目录。** 配置、`auth.json`、日志都在 `config/`；全部检测产物在 `output/`。只备份这两个目录就能完整迁移。配置文件损坏时会自动回滚到 `.bak`，日志会打印恢复情况。

更多细节见 docs-site 的[安装与部署](docs-site/docs/Deployment.md)、[功能与配置详情](docs-site/docs/Features-Details.md)（第 11 节统计诊断、第 12 节旧默认组迁移）、[规则模板与预设](docs-site/docs/Rules.md)、[安全说明](docs-site/docs/Security.md)、[订阅使用方法](docs-site/docs/Subscriptions.md)、[系统代理](docs-site/docs/System-Proxy.md)、[Cloudflare Tunnel](docs-site/docs/Cloudflare-Tunnel.md)、[通知渠道](docs-site/docs/Notifications.md)、[保存方法](docs-site/docs/Storage.md)与[自建测速地址](docs-site/docs/Speedtest.md)。

## 开发

```bash
# 本机 Go 不在默认 PATH，先显式加上（按实际安装位置调整）
export PATH="/c/Users/Administrator/sdk/go1.26.5/bin:$PATH"

# 后端，不需要 CGO
go build ./...
go vet ./...
go test ./... -count=1

# 前端，产物落到 webui/static/dist/
cd frontend; npm ci; npm run build; cd ..; node frontend/scripts/run-checks.mjs

# Docker，国内网络要清掉代理 build-arg
docker build \
  --build-arg NPM_PROXY= --build-arg NPM_NO_PROXY= \
  --build-arg GO_HTTP_PROXY= --build-arg GO_NO_PROXY= \
  -t wenxiloveyou/submatrix:latest .
```

`node frontend/scripts/run-checks.mjs` 需要 Node 22.18+。检查脚本本身不依赖 npm 包，但必须先构建产物；CI 的 `frontend` job 与 Docker 的 `verify` job 使用同一入口，Node 必需清单在 `frontend/scripts/checks.json`，不包含 docs-site 构建。文档站源码在 `docs-site/`，可在本地用 `pnpm --dir docs-site start` 预览；该配置是本地构建默认，部署时再配置真实站点地址。race、跨平台矩阵与真实浏览器审计仍各自归属独立任务。

`go.mod` 声明的 Go 版本较新，本机工具链版本偏低时由 `GOTOOLCHAIN=auto` 自动拉取。`-race` 需要 cgo 的 race runtime（gcc），本机没有编译器时交给 CI。CI（`.github/workflows/ci.yml`）跑 build、vet、`go test ./...`、race、跨平台编译与文档站类型检查/构建；镜像只在 `master` 推送和 `v*` 标签时构建（`.github/workflows/docker.yml`）。

构建期代理只认 `NPM_PROXY` / `NPM_NO_PROXY`（前端）与 `GO_HTTP_PROXY` / `GO_NO_PROXY`（Go）；`HTTP_PROXY` 等预定义变量会被 BuildKit 自动注入，不能当作透传入口。容器**运行时**清代理仍是 `-e HTTP_PROXY=` 等，两者语义不同。

Dockerfile 已多阶段构建前端（镜像内会现场构建）；本地修改前端仍需 `cd frontend && npm run build` 并提交 `webui/static/dist/`，CI 会校验 dist 与源码同步。

## 版本

版本号遵循语义化版本；正式发布版本以 Git tag / GitHub Releases 为准。

预发布版在容器仓库里**不会打 `latest` 标签**，需要稳定版请等正式版。拉取时请使用发布页给出的明确版本标签（示例：`wenxiloveyou/submatrix:<版本号>`，不要省略连字符）。

版本号写作 `0.1.0-beta.1` 而不是 `0.1.0beta1`，这是硬性要求：程序用 semver 库解析版本号，缺少连字符的写法会被直接判为非法，自动更新检查随之失效。

每个版本的改动见 [CHANGELOG.md](CHANGELOG.md)。

## License

MIT。上游参考 subs-check-pro（sinspired）与 subs-check（beck-8），本项目在其基础上重构。

# 功能与性能详情

## 1. 测活-测速-媒体检测，分阶段流水线，自适应高并发

测活阶段并发数可以很高（主要受设备 CPU 与路由器性能限制，几乎不占带宽），测速阶段保持较低并发以减轻带宽竞争，从而缩短整体检测时间并让测速更准确。

```yaml
alive-concurrent: 200  # 测活并发数
speed-concurrent: 16   # 测速并发数
media-concurrent: 100  # 流媒体检测并发数
concurrent: 10        # 通用并发上限
```

以上是配置文件示例里的取值；`check-alive` / `check-speed` / `media-check` 可按组覆盖默认行为。`check-alive: false` 使该组不执行测活和后续测速、媒体探测，媒体检测开关不会重新启用它们；本地命名仍生效。

## 2. 位置角标

国家段后面可以带一个上标角标，表示 Cloudflare 与真实落地的关系：

| 角标 | 含义 |
| --- | --- |
| `HK⁻¹` | 无法访问 Cloudflare 的节点（block） |
| `HK⁰` | 实际位置与 CDN 位置不一致（inconsistent） |
| `HK¹⁺` | 实际位置与 CDN 位置一致（consistent） |
| `HK²` | 未使用 Cloudflare 加速（non-CF） |

角标紧跟 `country` 块输出；国家取不到值时角标也不会孤立出现。旧的 `countryTag` 块在解析时会被并入 `enhanced-tag` 开关。

```yaml
drop-bad-cf-nodes: false  # 是否丢弃低质量的 CF 节点
enhanced-tag: false      # 是否输出位置角标
maxmind-db-path: ""      # 指定位置数据库
```

## 3. 内存优化

检测期间与结束后都会主动归还内存，具体幅度随订阅规模与版本而异。内存敏感环境可自行交叉编译 i386 版本，不敏感可用 x64（性能略高、CPU 占用更低）。

主要手段：去重后释放原数据、检测结束手动释放节点缓存、每个检测任务结束关闭空闲 TCP 连接。

```yaml
memory-limit-mb: 0  # Go 软内存上限；0 = 按容器 cgroup 限制或物理内存自动推算
gc-percent: 0      # GOGC；0 时使用程序内置默认 70（Go 默认 100）
gc-threshold: 20000
```

## 4. 智能节点乱序，减少节点被测速“测死”的概率

```yaml
# 相似度阈值大致对应网段：
# 1.00 /32（完全相同 IP）
# 0.75 /24（前三段相同）
# 0.50 /16（前两段相同）
# 0.25 /8（第一段相同）
# 只能降低概率，无法避免被“反代机房”中断节点
threshold: 0.75
```

## 5. 历次检测评分节点（history.yaml）

每轮检测后，评分大于 0 的节点（本轮可用节点与仍有分数的旧历史节点）会按分数保存到各组产物目录下的 `history.yaml`（历史评分池）。组级配置 `use-history-result`（默认开启）决定下一轮是否把它并入候选池，可缓解网络抖动导致的问题。

```yaml
groups:
  - name: free-a
    use-history-result: false  # 只想关闭某个组的继承时写在这里
```

顶层的 `use-last-result` / `use-history-result` 已废弃、不再生效，可直接删除。

## 6. 检查更新与自更新

- `update: false`（默认）：启动与定时任务只探测最新版本并提示，不下载、不重启。
- `update: true`：非 Docker 部署会尝试下载 GitHub Release 的二进制与 checksum 文件，校验通过后替换并重启；Docker 容器内不执行主程序自更新。

以下列出相关配置字段，其中 `cron-check-update` 写的是结构体内置默认值 `0 0,9,21 * * *`：

```yaml
update: false
update-on-startup: true
cron-check-update: "0 0,9,21 * * *"
prerelease: false
update-timeout: 10
```

首次启动生成的 `config.yaml` 来自 `config/config.yaml.example`，其中 `cron-check-update` 当前为 `0 9-23/1,0,2-7/3 * * *`，新部署实际使用示例文件里的这个值。

当前仓库的自动发布只提供 Docker Hub 镜像，GitHub Release 没有预编译二进制与 `submatrix_<版本号>_checksums.txt`，因此 `update: true` 目前无法完成自更新，请保持 `false`，通过更新镜像或重新构建二进制来升级。等发布流水线补齐对应资产后再开启。

## 7. 订阅统计与分析报告

每轮检测完成后在 `output/stats/` 生成统计文件：

```text
output/
└── stats/
    ├── subs-filter.yaml    # 订阅质量统计，含达标/未达标/零成功率三档 sub-urls
    └── subs-analysis.yaml  # 订阅节点质量分析报告，WebUI 检测报告页同源展示
```

没有单独的统计开关：检测收尾时自动写入，报告经 `/api/analysis-report` 下发。

## 8. 按组配置与命名块

每个组在 `groups` 列表里独立配置、独立检测，按 `priority` 从小到大串行执行，产物写到 `output/groups/<组名>/`。

```yaml
groups:
  - name: free-a
    remark: 公网免费 A 组
    enabled: true
    priority: 10
    rule-preset: mrs           # 8 种预设，默认 mrs（其中三套是骨架+规则包）
    isp-check: false          # 出口 ISP 类型检测
    isp-mode: auto            # auto / local / off
    # name-blocks:            # 精确控制节点名顺序；显式 [] 回退旧字段
    #   - { type: country }
    #   - { type: index }
    # separator: "|"
    # local-content: |       # 本地导入文本，与 urls 至少填一项，上限 8MB
    urls:
      - https://example.com/subscription/clash.yaml
```

`isp-mode` 的 `local` 是兼容旧配置的别名，当前与 `auto` 等价。

`name-blocks` 的块类型：`country`、`groupName`、`rawName`、`speed`、`platform`、`isp`、`index`、`custom`，以及按厂商拆分的 `platform-<厂商>`（厂商取 `openai`、`gemini`、`youtube`、`netflix`、`disney`、`copilot`、`tiktok`、`x`、`iprisk`）。

- 内置存储的规范列表是 `country → index → speed → platform → isp → custom`（见 `config.OriginDefaultConfig`），默认分隔符 `|`。不写 `name-blocks` 时默认就用块模式，组级继承全局。
- 旧聚合 `platform` 承载全局已选厂商（当前代码默认例如 `iprisk/openai/gemini/youtube`）。编辑器把它展开为各 `platform-<厂商>` 块并移除旧聚合块；显式保留 `platform` 是兼容写法。有厂商块时只检测这些厂商；非空块列表既无 `platform` 又无任何 `platform-<厂商>` 时，本轮不检测平台；旧聚合单独存在时按全局 `platforms` 输出与检测。
- 组级 `name-blocks: []` 显式清空，才会回退到旧的 `unify-name` / `enhanced-tag` / `node-prefix` / `suffix` 四字段命名。
- `countryTag` 为兼容旧配置保留，解析时并入 `enhanced-tag` 并从块列表移除。
- `index` 块按它在列表中的位置输出序号（如 `mtf-1|免费A`），不是固定追加到末尾。
- `isp` 块输出 ISP 类型标签；未开启 `isp-check` 或未取到类型时，该段为空、不输出。WebUI 中该块的增删由开关联动。
- `local-content` 支持节点 URI、Base64、整份 YAML 混写，与远程 `urls` 可同时存在。
- `rule-preset` 合法值：`pro_full`、`pro_lite`、`acl4ssr`、`direct_pure`、`custom`、`mrs`、`sukka`、`minimal`；`rule-overrides` 可浅合并 providers、整段替换 rules。详见 [规则模板与预设](Rules)。

抽屉底部的「命名结果预览」会随命名草稿变化展示示例节点名，用于查看块顺序、分隔符与标签形态；速度、平台、ISP 为示例值，序号按实际检测顺序决定，不预测真实检测结果。

## 9. 组级探测参数与内置默认值

`timeout`、`download-timeout`、`media-check-timeout` 与 `download-mb` 只有两层：组级配置值 + 内置默认值，不读取顶层同名项。

| 参数 | 内置默认 | 语义 |
| --- | --- | --- |
| `timeout`（测活连接超时） | 8000 毫秒 | 组级填大于 0 的值才采用；未填或 ≤0 用 8000 毫秒，不读取全局 `timeout` |
| `download-timeout` | 10 秒 | 测速下载超时；填 0、负数或留空都落回默认 |
| `media-check-timeout` | 10 秒 | 流媒体检测超时；同上 |
| `download-mb` | 0 | 单节点测速流量上限，0 表示不限制（显式 0 是有效值） |

超时只在大于 0 时采用；0 或负值强制回退内置默认 8000/10 秒，避免启用会立即失败的零超时。流量上限 0 是有效的不限制值，写入后即采用。

## 10. 全设备 WebUI 与触屏操作

以下是最新相关依赖支持的浏览器上的设计范围。280px 的折叠屏外屏到 32:9 超宽屏、横竖屏与浏览器 200% 缩放用于布局验收；旧浏览器内核的兼容边界以仓库说明和实测为准。

- **导航三形态**：手机（宽度小于 640px）底部四项标签栏，拇指可达；平板（640-1023px）图标侧栏；桌面（宽度不低于 1024px）完整侧栏。切换标签会记住各页的滚动位置。
- **分组表格**：窄屏每行变成卡片，七个操作按钮排成 44px 网格；组名过长自动省略，完整名字保留在提示里。
- **拖拽排序**：鼠标直接拖，触屏长按 250ms 后拖；靠近屏幕边缘会自动滚动；Esc 或失去指针捕获即取消。键盘用户与触屏都保留上移/下移按钮，拖拽只是增强。
- **弹层**：手机上分组详情是全屏面板，分享与导出是底部面板；下拉把手可关闭，关闭动作与 Esc、关闭按钮、点击遮罩共用同一套未保存拦截。
- **触屏细节**：可点区域不小于 44px 且相互留 8px 间距；避开刘海与手势条；软键盘弹出时页面高度随可视区收缩；输入框字号不低于 16px（iOS 不会自动放大页面）；去掉 300ms 点击延迟；悬停效果只在有鼠标的设备上生效；尊重系统的减弱动效设置。

## 11. 节点统计诊断与轮次来源

分组表格、组详情抽屉与节点面板共用同一份诊断口径：只依据结构化事实说明「没有结果」或「结果偏少」的原因；界面与接口不计算、也不展示死亡数。

### 状态与跳过原因

节点状态只有 `alive`、`skipped`、`slow` 三种。`all.yaml`、`mihomo.yaml` 的当前可用集取自 `alive`，保存时仍做端口校验与截取；`all-raw.yaml` 是用于保留 `skipped`（排除协议、地区过滤或端口非法）与 `slow`（低于速度门槛）的原始层，也包含 `alive`，其实际内容仍受端口校验、截取、保存阶段降级与写入失败影响。六种客户端格式按写盘流程从通过相应校验的可用节点生成，受端口校验、转换结果与写入阶段影响，单格式失败只影响该目标。三种状态都记录在 `nodes-view.json`，供前端明细与统计使用；死亡节点在检测阶段硬删除，不保留死亡明细，因此真实视图满足 `total = alive + skipped + slow`。

跳过原因按四个固定原因码汇总为 `skipReasons`：

| 原因码 | 含义 |
| --- | --- |
| `protocol_filter` | 命中「排除协议」过滤 |
| `region_filter` | 命中地区过滤 |
| `port_invalid` | 端口非法 |
| `unknown` | 原因未记录 |

原因码只说明跳过原因，不改变 `alive`、`skipped`、`slow` 三态，也不表示节点死亡。统计接口只汇总带 `source` 的节点：旧版 `nodes-view.json` 缺少 `reason_code`、或 `reason_code` 的值不在上述四个码内时，该节点的原因归入 `unknown`；若旧载荷连 `source` 也没有，接口的 `skipReasons` 可能保持全零。界面会把 `skipped` 与已记录原因总数的差额按「原因未记录」展示，因此 `skipReasons` 加总不保证等于 `skipped`。统计与诊断不解析中文 `reason`；界面在「原因未记录」时只说明无法判断具体原因，不会推断为协议过滤。

### 零可用与旧产物保留

检测结果为 `alive=0` 时，常规保存路径才按下列规则保护已有主产物。若检测结果有可用节点，后续端口等过滤使主产物为空，仍可能写出空主产物并清理六格式。

- `all.yaml` 与 `mihomo.yaml` 都存在时，两件主产物和六种格式保留上一代磁盘现状，不用本轮空集覆盖。
- 只有 `mihomo.yaml` 时，从其中的内联节点补建 `all.yaml`，后续六格式按该节点集转换，原 `mihomo.yaml` 保留。
- 只有存有节点集的 `all.yaml`、缺少 `mihomo.yaml` 时，以它的节点集补建并转换六格式。仅存空 `all.yaml` 时按空集补建 `mihomo.yaml` 并清理六格式；不可解析的旧状态未被该分支覆盖，保留磁盘现状。
- 新组，或两件主产物都不存在时，写出空的两件主产物，并逐目标清理 `surge.conf`、`loon.conf`、`qx.conf`、`singbox.json`、`stash.yaml`、`egern.yaml`。

主产物成对写入正常成功后才继续六格式。部分回滚、重试后失败时，不能保证六格式仍为上一代；回滚失败后重试写 `mihomo.yaml` 成功时，六格式仍会按新代更新。单个目标的转换失败、输出为空或写入失败只处理该目标的旧文件；删除失败时保留该文件并告警，其它五个目标仍各自处理。

原始层 `all-raw.yaml` 与节点视图 `nodes-view.json` 在各自写盘步骤按当前结果序列化并尝试写入，是否落盘成功取决于各自的序列化与文件写入结果。`history.yaml` 是历史评分池，正常保存时按本轮评分与回收得到的正分条目写出，不使用空集来替代旧历史；未成功写盘时，磁盘上的旧文件可能保留。

### 本次尝试与上次完成

分组统计接口同时返回两份只保存在进程内存里的组级运行事实：

- `run`：最近一次检测尝试，状态为 `running`、`completed`、`failed` 或 `aborted`，含轮次、起止时间、错误、候选数与本次各来源的拉取结果。
- `completed`：最近一次成功完成的轮次元数据（轮次与完成时间）；对应的节点摘要只在节点视图确实写入成功且摘要读取成功时才更新。

这些快照只在当前进程的内存中，不写入磁盘；重启后没有 `run` 与 `completed`，界面按未知处理。

只有 `run.state` 为 `completed` 且 `completed.round` 与 `run.round` 相同，界面才把数字当作本轮结果。运行状态与完成轮次不一致或尚无可读摘要时，用「旧产物/上次完成」标明数字来源，并显示当前尝试状态（若存在）：

- 本次尝试失败、中止或节点视图写入/读取失败时，上次完成的数字、跳过原因与来源错误继续保留，不被本次失败覆盖。
- 来源错误按组、按来源显示：`本轮拉取失败：…` 来自本次尝试的 `run.sources[].error`，`上次完成拉取失败：…` 来自已完成快照的 `stat.error`。对应来源存在且本轮或上次错误非空时才显示；来源节点数不为零也可显示。完整且已真正写盘的完成快照决定「上次完成」标签，写失败或缺失时不冒充成功完成。
- 全量检测收尾清空全局拉取统计后，已冻结的完成快照仍保留来源错误；每组只保存自己的来源结果，不会串用其它组的错误。
- 升级后或重启后没有 `run` 与 `completed` 快照（例如只有旧版 `nodes-view.json`）时，已有落盘数字仍会显示，但运行状态标为未知（旧产物/上次完成），不会被当成本轮完成。
- 没有可读的落盘结果时：若当前尝试（`run`）为 `failed`、`aborted`、`completed` 或 `running`，界面会分别说明本轮失败或已中止、本轮完成但尚未读到结果（完成状态未知）、正在检测新一轮；没有运行快照时显示「尚无检测结果，运行状态未知」。

`total=0` 且本轮确实完成时：

- 候选数大于 0，只说明候选可能在测活、CF 淘汰、建连或客户端创建等前置判定中未留下，无法给出失败数；
- 候选数为 0，说明本次没有可检测的对象；
- 候选数未知，说明完成状态未知。

有总节点但可用为 0、且跳过与慢速数量均为 0 时，界面会说明「没有记录跳过或慢速原因」。

## 12. 旧 `sub-urls` 默认组的只读展示与迁移

旧版本可能只在配置顶层写 `sub-urls`、没有 `groups` 列表。此时检测仍会合成一个名为 `default` 的分组，但分组页不会把它当作可编辑行。为避免首次保存静默清掉 `default` 的默认分享，页面提供只读提示与用户确认后的迁移入口。

### 何时显示只读提示

仅当没有显式 `groups`、且 `sub-urls` 至少有一条非空白来源时，分组页显示只读提示，说明系统正以旧 `sub-urls` 合成只读的 `default` 分组（来源 `sub-urls`，组名 `default`）。该组不出现在分组表中，不能在表中编辑或启停。

以下情况不显示只读提示：已有显式 `groups`（即使组名恰好是 `default`）、没有可用的分组来源，或 `sub-urls` 全为空白。

接口上，`GET /api/groups` 始终返回 `legacyDefault{present,name,source}`：在上述旧配置场景下 `present` 为 `true`、`name` 为解析出的组名（`default`）、`source` 为 `sub-urls`；其余情况下 `present` 为 `false`，`name` 与 `source` 为空或省略。

### 旧状态下禁用的操作

- 「新增分组」与「保存配置」被禁用，函数入口也会拒绝：避免把空或不完整的显式组列表整份保存后清掉 `default` 的默认分享（分享码随机生成，删掉后不可恢复）。
- 不会自动迁移，也不会自动把只读默认组写回 `groups`。

### 确认迁移会做什么

用户点击「迁移为显式分组」，在确认框中确认后页面才调用 `POST /api/groups/migrate-legacy`；取消不会发送请求。该接口与 `/api/groups` 的保存入口使用同一鉴权（登录会话或 `api-key`）。

- 只为 `default` 创建一条显式组配置，且只写 `name`、`remark`、`urls` 三个键（组名 `default`，备注为默认的「默认组」，`urls` 来自原 `sub-urls` 解析结果）。
- 其它组级参数不写入：检测开关、命名等未显式配置的项沿用全局配置与既有继承规则；`rule-preset` 省略时回落内置默认 `mrs`，与迁移前隐式 `default` 组的生效值一致。
- 配置里的旧 `sub-urls` 保留，不删除；但存在显式 `groups` 后，程序不再读取旧 `sub-urls` 作为分组来源。`sub-urls-remote` 不参与迁移。
- 未改动的其它顶层内容与常规文件行尾风格（纯 LF 或 CRLF）保留。旧 `groups` 段会重新序列化，不保证该段内注释、`groups: []` 行尾注释、混合行尾或无尾换行按原字面保留。写前尽力备份（备份失败只告警并继续写入）、原子写入并做解析预检。写后重新加载失败时，若磁盘仍是本次迁移写入的内容，会按原字节恢复为迁移前的原文并报错；若已被并发修改则不覆盖。恢复也失败时会提示人工检查（有备份时日志附带备份路径）。失败时只提示错误，迁移按钮恢复可用，可重试。
- 「迁移为显式分组」在迁移中、已提交待生效、正在保存配置或有未保存改动（dirty 大于 0）时禁用；有未保存改动时先保存或放弃再迁移。

### 迁移后的刷新与不变更的部分

- 成功后页面会刷新配置。若接口返回待生效（本轮检测进行中），提示会写明已提交，本轮检测结束后需手动刷新页面查看，页面不会自动刷新；旧状态从接口消失后，迁移按钮才解除待生效锁定。成功后刷新页面即可在分组表中看到可编辑的 `default` 组。
- 迁移不调用分享的同步、补齐或清理，不改组名。既有的 `default` 默认分享及其分享码保持不变；`/group/default/*` 的订阅地址也不变。默认分享仍启用、请求文件在分享白名单内，且该组已有实际产物时，旧链接继续可用；否则按原有的拒绝或缺失行为处理。

### 写盘范围

「打开页面不写配置」只适用于初始化完成之后的页面访问：仅查看分组页、轮询统计与同步主题偏好（只改内存）不会改写 `config.yaml` 或 `shares.json`。启动时补齐缺失的默认分享（写 `shares.json`）、生成缺失的凭据或把与 `api-key` 相同的订阅凭据拆开（写 `config.yaml`），以及旧字段配置归一（例如旧命名字段、补齐 `speed-test-url`，可能写回 `config.yaml`），仍可能写盘，不在这条承诺范围内。

旧 `sub-urls` 默认组不会在启动时自动迁移为 `groups`；只有用户在页面确认并调用 `POST /api/groups/migrate-legacy` 时，才会把迁移结果写回 `config.yaml`。

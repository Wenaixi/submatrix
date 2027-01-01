# 新增功能与性能优化详情

## 1. 测活-测速-媒体检测，分阶段流水线，自适应高并发

测活阶段并发数可以很高（主要受设备 CPU 与路由器性能限制，几乎不占带宽），测速阶段保持较低并发以减轻带宽竞争，从而缩短整体检测时间并让测速更准确。

```yaml
alive-concurrent: 200  # 测活并发数
speed-concurrent: 16   # 测速并发数
media-concurrent: 100  # 流媒体检测并发数
concurrent: 10        # 通用并发上限
```

以上是配置文件示例里的取值；组级开关（`check-alive` / `check-speed` / `media-check`）可以逐组覆盖。

## 2. 位置角标

国家段后面可以带一个上标角标，表示 Cloudflare 与真实落地的关系：

| 角标 | 含义 |
| --- | --- |
| `HK⁻¹` | 无法访问 Cloudflare 的节点（block） |
| `HK⁰` | 实际位置与 CDN 位置不一致（inconsistent） |
| `HK¹⁺` | 实际位置与 CDN 位置一致（consistent） |
| `HK²` | 未使用 Cloudflare 加速（non-CF） |

角标现在紧跟 `country` 块输出，不再是独立块；国家取不到值时角标也不会孤立出现。旧的 `countryTag` 块在解析时会被并入 `enhanced-tag` 开关。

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

示例（其中 `cron-check-update` 是程序内置默认值）：

```yaml
update: false
update-on-startup: true
cron-check-update: "0 0,9,21 * * *"
prerelease: false
update-timeout: 10
```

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

- 全局默认块顺序是 `country → index → speed → platform → isp → custom`（见 `config.OriginDefaultConfig`），默认分隔符 `|`。也就是说**不写 `name-blocks` 时默认就用块模式**。
- 组级 `name-blocks: []` 显式清空，才会回退到旧的 `unify-name` / `enhanced-tag` / `node-prefix` / `suffix` 四字段命名。
- `countryTag` 为兼容旧配置保留，解析时并入 `enhanced-tag` 并从块列表移除。
- `index` 块按它在列表中的位置输出序号（如 `mtf-1|免费A`），不是固定追加到末尾。
- `isp` 块输出 ISP 类型标签；未开启 `isp-check` 或未取到类型时，该段为空、不输出。WebUI 中该块的增删由开关联动。
- `local-content` 支持节点 URI、Base64、整份 YAML 混写，与远程 `urls` 可同时存在。
- `rule-preset` 合法值：`pro_full`、`pro_lite`、`acl4ssr`、`direct_pure`、`custom`、`mrs`、`sukka`、`minimal`；`rule-overrides` 可浅合并 providers、整段替换 rules。详见 [规则模板与预设](Rules)。

## 9. 组级探测参数与内置默认值

`download-timeout`、`media-check-timeout`、`download-mb` 只有两层：组级配置值 + 内置默认值，不再从顶层同名配置继承。

| 参数 | 内置默认 | 语义 |
| --- | --- | --- |
| `timeout`（测活连接超时） | 8000 毫秒 | 组级大于 0 才生效 |
| `download-timeout` | 10 秒 | 测速下载超时；填 0、负数或留空都落回默认 |
| `media-check-timeout` | 10 秒 | 流媒体检测超时；同上 |
| `download-mb` | 0 | 单节点测速流量上限，0 表示不限制（显式 0 是有效值） |

超时与流量上限的回退判据不同：超时的 0 会立刻超时把所有节点判失败，因此只在大于 0 时采纳；流量上限的 0 是「不限制」，只要显式写了就采纳。

## 10. 全设备 WebUI 与触屏操作

WebUI 不假设屏幕宽度：280px 的折叠屏外屏到 32:9 超宽屏都能完整操作，横屏、竖屏与浏览器 200% 缩放同样覆盖。

- **导航三形态**：手机（宽度小于 640px）底部四项标签栏，拇指可达；平板（640-1023px）图标侧栏；桌面（宽度不低于 1024px）完整侧栏。切换标签会记住各页的滚动位置。
- **分组表格**：窄屏每行变成卡片，七个操作按钮排成 44px 网格；组名过长自动省略，完整名字保留在提示里。
- **拖拽排序**：鼠标直接拖，触屏长按 250ms 后拖；靠近屏幕边缘会自动滚动；Esc 或失去指针捕获即取消。键盘用户与触屏都保留上移/下移按钮，拖拽只是增强。
- **弹层**：手机上分组详情是全屏面板，分享与导出是底部面板；下拉把手可关闭，关闭动作与 Esc、关闭按钮、点击遮罩共用同一套未保存拦截。
- **触屏细节**：可点区域不小于 44px 且相互留 8px 间距；避开刘海与手势条；软键盘弹出时页面高度随可视区收缩；输入框字号不低于 16px（iOS 不会自动放大页面）；去掉 300ms 点击延迟；悬停效果只在有鼠标的设备上生效；尊重系统的减弱动效设置。

## 11. 节点统计诊断与轮次来源

分组表格、组详情抽屉与节点面板共用同一份诊断口径：只依据结构化事实说明「没有结果」或「结果偏少」的原因，不从总数差额推算死亡数。

### 状态与跳过原因

节点状态仍然只有 `alive`、`skipped`、`slow` 三种：`alive` 进入 `all.yaml` 与 `all-raw.yaml`；在客户端产物中，`skipped` 与 `slow`（速度低于门槛）只保留在 `all-raw.yaml` 而不进 `all.yaml`；三种状态都会写入 `nodes-view.json`，供前端明细与统计使用。死亡节点仍在检测阶段硬删除，不保留死亡明细，因此任何真实视图都满足 `total = alive + skipped + slow`。

跳过原因按四个固定原因码汇总为 `skipReasons`：

| 原因码 | 含义 |
| --- | --- |
| `protocol_filter` | 命中「排除协议」过滤 |
| `region_filter` | 命中地区过滤 |
| `port_invalid` | 端口非法 |
| `unknown` | 原因未记录 |

原因码只描述节点为什么被跳过，不是新的节点状态，也不代表节点死亡。旧版 `nodes-view.json` 缺少 `reason_code`、或 `reason_code` 的值不在上述四个码内时，统计仍按跳过计入，原因归入 `unknown`。界面在「原因未记录」时只说明无法判断具体原因，不会猜成协议过滤；统计也不解析中文 `reason`。

### 本次尝试与上次完成

分组统计接口同时返回两份只保存在进程内存里的组级运行事实：

- `run`：最近一次检测尝试，状态为 `running`、`completed`、`failed` 或 `aborted`，含轮次、起止时间、错误、候选数与本次各来源的拉取结果。
- `completed`：最近一次成功完成的轮次元数据（轮次与完成时间）；对应的节点摘要只在节点视图确实写入成功且摘要读取成功时才更新。

只有 `run.state` 为 `completed` 且 `completed.round` 与 `run.round` 相同，界面才把数字当作本轮结果。其他情况会先说明数字来自上次完成或旧产物，再注明当前尝试的状态：

- 本次尝试失败、中止或节点视图写入/读取失败时，上次完成的数字、跳过原因与来源错误继续保留，不被本次失败覆盖。
- 来源错误分两类显示：`本轮拉取失败：…` 来自本次尝试，`上次完成拉取失败：…` 来自已完成快照；两者都可以与节点数同时出现，不再只在总节点为 0 时显示。
- 全量检测收尾清空全局拉取统计后，已冻结的完成快照仍保留来源错误；每组只保存自己的来源结果，不会串用其它组的错误。
- 升级后或重启后没有 `run` 与 `completed` 快照（例如只有旧版 `nodes-view.json`）时，已有落盘数字仍会显示，但运行状态标为未知（旧产物/上次完成），不会被当成本轮完成。
- 没有可读的落盘结果时：若当前尝试（`run`）为 `failed`、`aborted`、`completed` 或 `running`，界面会分别说明本轮失败或已中止、本轮完成但尚未读到结果（完成状态未知）、正在检测新一轮；没有运行快照时显示「尚无检测结果，运行状态未知」。

界面与接口不提供「死亡数」。`total=0` 且本轮确实完成时：

- 候选数大于 0，只说明候选可能在测活、CF 淘汰、建连或客户端创建等前置判定中未留下，无法给出失败数；
- 候选数为 0，说明本次没有可检测的对象；
- 候选数未知，说明完成状态未知。

有总节点但可用为 0、且跳过与慢速数量均为 0 时，界面会说明「没有记录跳过或慢速原因」，同样不按差额推算死亡数。

## 12. 旧 `sub-urls` 默认组的只读展示与迁移

旧版本可能只在配置顶层写 `sub-urls`、没有 `groups` 列表。此时检测仍会合成一个名为 `default` 的分组，但分组页不会把它当作可编辑行。为避免首次保存静默清掉 `default` 的默认分享，页面提供只读提示与用户确认后的迁移入口。

### 何时显示只读提示

仅当没有显式 `groups`、且 `sub-urls` 至少有一条非空白来源时，分组页显示只读提示，说明系统正以旧 `sub-urls` 合成只读的 `default` 分组（来源 `sub-urls`，组名 `default`）。该组不出现在分组表中，不能在表中编辑或启停。

以下情况不显示只读提示：已有显式 `groups`（即使组名恰好是 `default`）、没有可用的分组来源，或 `sub-urls` 全为空白。

### 旧状态下禁用的操作

- 「新增分组」与「保存配置」被禁用，函数入口也会拒绝：避免把空或不完整的显式组列表整份保存后清掉 `default` 的默认分享（分享码随机生成，删掉后不可恢复）。
- 不会自动迁移，也不会自动把只读默认组写回 `groups`。

### 确认迁移会做什么

用户点击「迁移为显式分组」，在确认框中确认后才会发出迁移请求；取消不会发送请求。

- 只为 `default` 创建一条显式组配置，且只写 `name`、`remark`、`urls` 三个键（组名 `default`，备注为默认的「默认组」，`urls` 来自原 `sub-urls` 解析结果）。
- 其它组级参数不写入、不填零值：检测开关、命名等未显式配置的项继续按全局配置与既有继承规则解析；`rule-preset` 只有组级配置，省略时回落内置默认 `mrs`，与迁移前隐式 `default` 组的生效值一致。
- 配置里的旧 `sub-urls` 保留，不删除；但存在显式 `groups` 后，程序不再读取旧 `sub-urls` 作为分组来源。`sub-urls-remote` 不参与迁移。
- 配置的其它顶层内容、注释与行尾保留；写前尽力备份（备份失败只告警并继续写入）、原子写入并做解析预检。写后重新加载失败时，若磁盘仍是本次迁移写入的内容，会按原字节恢复为迁移前的原文并报错；若已被并发修改则不覆盖。恢复也失败时会提示人工检查（有备份时日志附带备份路径）。失败后迁移按钮可重试。
- 「迁移为显式分组」在迁移中、已提交待生效、正在保存配置或有未保存改动（dirty 大于 0）时禁用；有未保存改动时先保存或放弃再迁移。

### 迁移后的刷新与不变更的部分

- 成功后页面会刷新配置。若接口返回待生效（本轮检测进行中），提示会写明已提交、本轮检测结束后需刷新页面查看，不承诺自动刷新；旧状态从接口消失后，迁移按钮才解除待生效锁定。成功后刷新页面即可在分组表中看到可编辑的 `default` 组。
- 迁移不调用分享的同步、补齐或清理，不改组名。既有的 `default` 默认分享及其分享码保持不变；`/group/default/*` 的订阅地址也不变。旧链接在默认分享仍启用、文件在允许下发的范围内、该组存在实际产物且相关规则/产物条件满足时继续可用。

### 写盘范围

「打开页面不写配置」只适用于初始化完成之后的页面访问：仅打开或查看分组页、轮询统计与同步主题偏好（只改内存）不会改写 `config.yaml` 或 `shares.json`。启动阶段补齐缺失的默认分享（写 `shares.json`）、凭据缺失或与 `api-key` 等值时生成并写回（写 `config.yaml`）、以及旧配置迁移（可能写回 `config.yaml`）属于既有的启动写入，不在这条承诺范围内。用户确认执行迁移时会写回 `config.yaml`。

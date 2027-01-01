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

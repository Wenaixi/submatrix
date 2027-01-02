# 订阅使用方法

检测完成后，每组的产物在 `output/groups/<组名>/`，经 `:8199` 的订阅端点分发。WebUI「节点分组」页每行的导出按钮可复制完整链接。

## 订阅端点

```
http://<地址>/group/<组名>/<文件名>?token=<subscription-key>
```

- `<组名>`：组的英文标识，只允许字母、数字、下划线、连字符。
- `token`：配置里的 `subscription-key`（首次成功启动服务时自动生成并写入配置）。它与 `api-key` 相互独立；`api-key` 只用于 `/api` 与 `/api/export`。
- 鉴权也接受 `?api_key=`、`X-API-Key` 头或 `Authorization: Bearer`，但都必须是 `subscription-key` 的值。
- `subscription-key` 为空时订阅端点返回 503（失败关闭）。
- 同一来源反复输错凭据会被按来源退避，返回 429。
- 链接末尾的 `#<组名>` 是订阅显示名，碎片段不会发送到服务器。

可分发的文件（白名单之外一律 403）：

| 文件 | 说明 |
| --- | --- |
| `mihomo.yaml` | 规则 + 节点（Clash / Mihomo，导出面板默认项） |
| `all.yaml` | 仅可用节点，不含规则 |
| `all-raw.yaml` | 全量候选节点（`alive` + `skipped` + `slow`）；`skipped` 包含协议过滤、地区过滤、端口非法等软禁用，`slow` 为速度低于门槛的节点 |
| `surge.conf` / `loon.conf` / `qx.conf` | Surge / Loon / Quantumult X |
| `singbox.json` | sing-box |
| `stash.yaml` / `egern.yaml` | Stash / Egern |

`history.yaml`（历史评分池，含上游订阅地址）与 `nodes-view.json`（内部视图载荷）不对外分发。

经 `/group` 拉取 `mihomo.yaml` 时，网关会按**当前** `subscription-key` 重写本组 provider 直链的 token，并优先使用 `public-url`；未配置时按可信反代头、协议与请求 Host 自适应。磁盘上的 `mihomo.yaml` 不含订阅凭据（落盘时已剥离），订阅凭据只在 `/group` 下载期注入。其余文件按落盘内容原样返回。

组分享文件走独立的 `/share/:code` 路由和 `serveShareFile`，不使用 `/group` 的 `UnifiedAuthMiddleware` 或订阅凭据注入。分享中的本组 provider 直链会改写为分享地址，文件出口还会剥离凭据查询参数；限速和文件范围由分享路由处理。这只是组分享出口的行为，不代表所有代理或静态分发入口具备同样的认证与凭据处理保证。

## 分享链接

- 组分享：`/share/<分享码>` 是分享页，页面上给出文件直链 `/share/<分享码>/<文件名>?code=<分享码>` 与通用链接 `/share/<分享码>/auto?code=<分享码>`。
  - 通用链接按客户端 User-Agent 自动挑格式；Base64 节点列表是运行时从 `all.yaml` 生成的，没有落盘产物。
  - 文件直链也可用 `X-Share-Code` 头代替查询参数。
  - 显式 `groups` 中的每个组默认有一条永久分享（全文件、永不过期），只能停用不能删除，在「节点分组」表格行内的分享图标里管理；旧配置的隐式 `default` 组也会生成默认分享，但不在分组表格中。旧配置下「节点分组」页会显示只读提示，「新增分组」与「保存配置」被禁用；用户需在确认弹窗中执行「迁移为显式分组」。迁移需用户确认，不会自动执行，只写 `name`、`remark`、`urls` 三个键，保留 `default` 的默认分享；说明见 [Features-Details](Features-Details) 第 12 节。停用后分享页与文件直链都返回 403。
  - 分享页和文件直链同样有按来源限速：每分钟每 IP 60 次，所有分享合计（同一 IP 拉不同分享共用这一份额度）。
- 加密分享：`/sub` 与 `/share` 根路径展示 `output/sub/` 目录，需要配置 `share-password`。验证通过后设置 HttpOnly Cookie（`Path=/sub`）：`/sub` 后续免重输，`/share` 根路径每次需重新验证；页面生成的链接不包含密码；`/sub/<分享码>/...` 兼容直连入口仍存在。
- 公开分享：`/more/*` 对应 `output/more/`，无需鉴权，只放愿意公开的文件。

## 导出面板

组列表页的「导出」按钮调用 `/api/export/links` 取得基准地址与订阅 token，再拼出八种格式的链接：`mihomo.yaml`、`all.yaml`、`surge.conf`、`loon.conf`、`qx.conf`、`singbox.json`、`stash.yaml`、`egern.yaml`。该接口接受会话 Cookie 或 `api-key`，不会返回 `api-key` 本身。

## 多格式产物从哪里来

由本地转换内核在检测落盘时生成。内置 Sub-Store 已于 2026-11-25 整体移除，`8299` 端口不再监听。每组产物目录下同时存在 YAML 与六个客户端格式，具体清单见 [保存方法配置](Storage)。

## 规则模板与预设

`mihomo.yaml` 的规则由组配置的 `rule-preset` 决定，默认 `mrs`。八种预设、模板来源与覆盖方式见 [规则模板与预设](Rules)。

## 统计报告

每轮检测收尾时自动写入 `output/stats/`：

- `subs-filter.yaml`：订阅质量统计（达标 / 未达标 / 零成功率）；
- `subs-analysis.yaml`：节点质量分析报告，WebUI 检测报告页同源展示。

没有单独的统计开关；报告经 `/api/analysis-report` 下发。

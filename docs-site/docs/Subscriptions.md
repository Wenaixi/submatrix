# 📲 订阅使用方法

检测完成后，每组的产物在 `output/groups/<组名>/`，经 `:8199` 的订阅端点分发。WebUI「节点分组」页每行的导出按钮可复制完整链接。

## 🚀 订阅端点

```bash
http://<地址>/group/<组名>/<文件名>?token=<subscription-key>
```

- `<组名>`：组的英文标识，只允许字母、数字、下划线、连字符。
- `token`：配置里的 `subscription-key`（首次启动自动生成并写入配置）。它不是 `api-key`，`api-key` 只用于 `/api`。
- 链接末尾的 `#<组名>` 是订阅显示名，碎片段不会发送到服务器。

可分发的文件：

| 文件 | 说明 |
| --- | --- |
| `mihomo.yaml` | 规则 + 节点（Clash / Mihomo，导出面板默认项） |
| `all.yaml` | 仅可用节点，不含规则 |
| `all-raw.yaml` | 全量节点（含被协议过滤的节点） |
| `surge.conf` / `loon.conf` / `qx.conf` | Surge / Loon / Quantumult X |
| `singbox.json` | sing-box |
| `stash.yaml` / `egern.yaml` | Stash / Egern |

`history.yaml`（历史评分池，含上游订阅地址）与 `nodes-view.json`（内部视图）不对外分发。

## 🚀 分享链接

- 组分享：`/share/<分享码>` 是分享页，页面上给出文件直链
  `/share/<分享码>/<文件名>?code=<分享码>` 与通用链接
  `/share/<分享码>/auto?code=<分享码>`（按客户端 User-Agent 选格式，
  Base64 形态在运行时生成）。每个组默认有一条永久分享（全文件、永不过期），
  只能停用不能删除，在「节点分组」表格行内的分享图标里管理。
- 加密分享：`/sub`、`/share` 根路径展示 `output/sub/` 目录，需要配置
  `share-password`，验证后通过 Cookie 放行。
- 公开分享：`/more/*` 对应 `output/more/`，无需鉴权，只放愿意公开的文件。

## 🚀 多格式产物从哪里来

由本地转换内核在检测落盘时生成，不需要 Sub-Store，也不需要额外端口。
内置 Sub-Store 已于 2026-11-25 整体移除，`8299` 端口不再监听。

## 🚀 规则模板

`mihomo.yaml` 的规则由组配置的 `rule-preset` 决定，默认 `acl4ssr`，合法值：
`pro_full` / `pro_lite` / `acl4ssr` / `direct_pure` / `custom` / `mrs` / `sukka` / `minimal`。
`custom` 配合 `overwrite-url` 使用，还可以用 `rule-overrides` 覆盖 providers / rules。
抽屉里的「测试导入」会调用预检接口并显示渲染结果或渲染错误。

## 🚀 本地规则文件

`output/` 下的 `Shadowrocket-Rules-CDN.conf`、`ACL4SSR_Online_Full.yaml`、
`Mihomo-Rules-CDN.yaml`、`Mihomo-Rules-Lite-CDN.yaml` 通过 `/<文件名>` 与
`/sub/<文件名>` 无需鉴权直接访问。默认部署里没有这些文件，需要先把仓库
`assets/` 下的同名文件复制到 `output/`。

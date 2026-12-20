
# WebDAV 保存方法

> 将检测结果保存到自建或第三方 WebDAV 存储。

## 配置步骤

1) 在 `config.yaml` 设置保存方式：

```yaml
save-method: webdav
```

1) 配置 WebDAV 连接信息：

```yaml
webdav:
  url: "https://webdav.example.com/remote.php/dav/files/USERNAME"
  username: "USERNAME"
  password: "PASSWORD"
  # 可选，保存到服务端的子路径（相对路径）
  path: "/submatrix"
  # 超时（秒，可选）
  timeout: 15
```

- 常见服务：Nextcloud、坚果云、Box、某些 NAS 等。
- 建议为 submatrix 单独创建目录，避免与其他文件混放。

## 生成的文件

远端保存当前未接入调度（见 [保存方法配置](Storage)），产物始终落在本地
`output/groups/<组名>/`：

- all.yaml（Clash/Mihomo 节点）
- mihomo.yaml（带分流规则）
- 其他客户端格式：surge.conf、loon.conf、qx.conf、singbox.json、stash.yaml、egern.yaml
- history.yaml（历次检测可用节点，仅本地保留，不经订阅端点分发）

## 订阅访问（示例）

每组产物通过订阅端点取用（`token` 为 `subscription-key`）：

```
https://你的地址/group/<组名>/all.yaml?token=<subscription-key>
https://你的地址/group/<组名>/mihomo.yaml?token=<subscription-key>
```

> 提示：若确实把文件同步到了 WebDAV，能否直接公开访问取决于服务提供方；
> 也可以把文件放入 `output/more` 目录，通过无密码分享入口访问。

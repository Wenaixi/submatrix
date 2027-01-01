
# WebDAV 保存方法

> 当前 WebDAV 保存未接入调度：以下只说明保留的配置字段，配置后不会上传，检测产物始终保存在本地。

## 保留的配置字段

`config.yaml` 中保留的字段如下；配置后不会上传，产物始终落在本地 `output/groups/<组名>/`：

```yaml
save-method: webdav
webdav-url: "https://webdav.example.com/remote.php/dav/files/USERNAME"
webdav-username: "USERNAME"
webdav-password: "PASSWORD"
```

- 只有这三个 WebDAV 配置键；单次请求超时固定为 30 秒，失败最多重试 3 次、间隔 2 秒，没有单独的路径或超时配置项。
- 常见服务：Nextcloud、坚果云、Box、某些 NAS 等。
- 建议为 submatrix 单独创建目录，避免与其他文件混放。

## 生成的文件

产物始终落在本地 `output/groups/<组名>/`：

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
> 也可以把文件放入 `output/more` 目录，通过无密码分享入口访问；匿名目录只允许 `.yaml`、`.yml`、`.json`、`.conf`、`.txt` 文件。

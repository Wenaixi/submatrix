# R2 保存方法

> 当前 R2 保存未接入调度：以下只说明保留的配置字段与 Worker 参考，配置后不会上传，检测产物始终保存在本地。

## 部署

- 创建 R2 存储桶
- 将 [worker](https://github.com/Wenaixi/submatrix/blob/master/doc/cloudflare/worker.js) 部署到 Cloudflare Workers
- 在“变量和机密”设置 `AUTH_TOKEN` 为访问密钥
- 在“绑定”中将 R2 存储桶绑定到 Worker，变量名称设为 `SUB_BUCKET`

## 保留的配置字段

- 将 `save-method` 配置为 `r2`
- 将 `worker-url` 设置为你的 Worker 地址
- 将 `worker-token` 设置为你的 Worker token

## 获取订阅

> 下面是按组产物的本地取用地址（见 [保存方法配置](Storage)）。
> `<组名>` 是组的英文标识，`token` 是 `subscription-key`。

- yaml 格式

```
https://你的地址/group/<组名>/all.yaml?token=<subscription-key>
```

- 带规则的 mihomo.yaml

```
https://你的地址/group/<组名>/mihomo.yaml?token=<subscription-key>
```

- 其他客户端格式（surge/loon/qx/sing-box/stash/egern）在同一路径下，
  完整链接以 WebUI 的导出面板为准。

> 不再提供 base64.txt：`save` 包已无 Base64 产物生成代码。普通分享的通用链接在 `?target=base64` 或客户端 UA 命中时，仍由 `all.yaml` 在运行时生成 Base64 节点列表；该内容不落盘，也不经 `/group` 或导出面板的文件下载提供。

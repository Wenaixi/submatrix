# Gist 保存方法

> 当前 Gist 保存未接入调度：以下只说明保留的配置字段，配置后不会上传，检测产物始终保存在本地。

## 保留的配置字段

- 创建一个 Gist
- `github-gist-id`：Gist ID
- `github-token`：Gist Token
- `github-api-mirror`：可选；当前 [worker](https://github.com/Wenaixi/submatrix/blob/master/doc/cloudflare/worker.js) 的 `/github` 路由转发时不保留 `Authorization`，不能用于写入 Gist，只有在镜像能够转发凭据时才配置。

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

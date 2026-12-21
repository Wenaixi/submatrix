
## Gist 保存方法

### 部署

- 创建一个 Gist
- 将 Gist ID 配置到 `github-gist-id`
- 将 Gist Token 配置到 `github-token`

### Worker 反代 GitHub API（可选）

- 将 [worker](https://github.com/Wenaixi/submatrix/blob/master/doc/cloudflare/worker.js) 部署到 Cloudflare Workers
- 在“变量和机密”设置：
  - `GITHUB_USER` 为你的 GitHub 用户名
  - `GITHUB_ID` 为你的 Gist ID
  - `AUTH_TOKEN` 为访问密钥
- 将 `github-api-mirror` 配置为你的 Worker 地址

示例：

```
github-api-mirror: "https://your-worker-url/github"
```

### 获取订阅

> 远端保存当前未接入调度（见 [保存方法配置](Storage)），下面是按组产物的本地取用地址。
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

> 不再提供 base64.txt：`save` 包已无 Base64 产物生成代码。

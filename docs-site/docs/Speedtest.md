# 自建测速地址（可选）

避免使用 Speedtest 或 Cloudflare 下载链接，因为部分节点会屏蔽测速网站。

1. 将 [`doc/cloudflare/worker.js`](https://github.com/Wenaixi/submatrix/blob/master/doc/cloudflare/worker.js) 部署到 Cloudflare Workers。
2. 绑定自定义域名（避免被节点屏蔽）。
3. 在配置文件中设置 `speed-test-url` 为你的 Workers 地址（`/speedtest` 需带 `bytes` 参数与 `token`，`bytes` 上限 25 MiB）：
4. 建议使用 `speed-test-url: random` 使用随机测速地址，避免对单个测速源造成负担。

```yaml
# 10MB
speed-test-url: https://custom-domain/speedtest?bytes=10485760&token=<AUTH_TOKEN>
# 25 MiB（worker 上限）
speed-test-url: https://custom-domain/speedtest?bytes=26214400&token=<AUTH_TOKEN>
```

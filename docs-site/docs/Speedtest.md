# 自建测速地址（可选）

避免使用 Speedtest 或 Cloudflare 下载链接作为测速目标，因为部分节点会屏蔽测速网站。

1. 将 [`doc/cloudflare/worker.js`](https://github.com/Wenaixi/submatrix/blob/master/doc/cloudflare/worker.js) 部署到 Cloudflare Workers。
2. 在 Worker 的变量和机密里设置 `AUTH_TOKEN`（未配置时所有请求一律拒绝，这是 fail-closed 设计）。
3. 绑定自定义域名（避免被节点屏蔽）。
4. 在配置文件里设置 `speed-test-url` 为你的 Worker 地址：`/speedtest` 需带 `bytes` 参数与 `token`，`bytes` 取值 1 到 26214400（25 MiB）。
5. 建议使用 `speed-test-url: random`，优先从内置精选测速地址（当前 24 条）里随机挑选，精选为空时回退到 69 条静态列表，避免对单个测速源造成负担。

```yaml
# 10MB
speed-test-url: https://custom-domain/speedtest?bytes=10485760&token=<AUTH_TOKEN>
# 25 MiB（worker 上限）
speed-test-url: https://custom-domain/speedtest?bytes=26214400&token=<AUTH_TOKEN>
# 随机使用内置测速地址（推荐）
speed-test-url: random
```

注意：`speed-test-url` 解析为空会**关闭所有组的测速**（即使组里打开了 `check-speed`）。缺键、`null` 或裸空值会在启动迁移时补为 `random`；只有显式写成带引号的空串（`''` 或 `""`）才保持为空、有意关闭测速。

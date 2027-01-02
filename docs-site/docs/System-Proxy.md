# 系统代理与 GitHub 代理设置（可选）

程序会探测可用代理，并为本进程设置 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY` 等代理环境变量；不会修改操作系统的代理设置。常规检测会把 `github-proxy` 放进代理候选组并行评测，按速度与延迟倒数加权评分选择。

```yaml
# 优先级 1.system-proxy;2.github-proxy;3.ghproxy-group
# 即使未设置,也会检测常见端口(v2ray\clash)的系统代理自动设置

# 系统代理设置: 适用于拉取订阅、消息推送等；远端文件上传当前未接入。
# 写法跟环境变量一样
# system-proxy: "http://username:password@192.168.1.1:7890"
# system-proxy: "socks5://username:password@192.168.1.1:7890"
system-proxy: ""
# Github 代理：获取订阅使用
# github-proxy: "https://ghfast.top/"
github-proxy: ""
# GitHub 代理列表：程序会自动筛选可用的 GitHub 代理
ghproxy-group:
# - https://ghp.yeye.f5.si/
# - https://git.llvho.com/
# - https://hub.885666.xyz/
# - https://p.jackyu.cn/
# - https://github.cnxiaobai.com/
```

## 三个代理字段的区别

| 字段 | 作用范围 | 备注 |
| --- | --- | --- |
| `system-proxy` | 全局：拉取订阅、消息推送等（远端文件上传当前未接入） | 配置的代理不可用或未配置时会探测常见本地端口；`direct` 跳过自动探测、强制直连；只为本进程写入代理环境变量 |
| `fetch-proxy`（组级） | 只作用于该组从订阅源下载节点列表 | 显式配置后只用它，不再混入 ghproxy 改写与直连策略；显式空串表示强制直连 |
| `proxy`（组级） | 只作用于该组节点的测活与测速 | 与拉取代理完全独立，互不替代 |

`HTTP_PROXY`、`HTTPS_PROXY` 等环境变量不是配置入口。每轮检测启动时会调用 `InitEnvironment` 初始化代理；`GetSysProxy` 先清理这些变量，再按 `system-proxy` 或自动探测结果重建。修改配置不会立即重置环境变量，也不保证等到下一轮检测才生效。请直接配置 `system-proxy`，它支持 `http://`、`https://`、`socks5://`、`socks5h://` 等写法，**不会影响节点测速**。`system-proxy: direct` 表示禁用系统代理并跳过自动探测，强制直连。如果在容器里运行，容器内的 `127.0.0.1` 是容器自己，代理地址必须写 `host.docker.internal` 或宿主机实际 IP：

```yaml
system-proxy: "http://username:password@192.168.1.1:7890"
# system-proxy: "socks5://username:password@192.168.1.1:7890"
# system-proxy: "socks5h://username:password@192.168.1.1:7890"
```

修改代理配置后，建议重启服务，让新的代理设置生效。

## GitHub 代理

如果想加速 GitHub 链接，可使用公开的 GitHub 代理：

```yaml
# Github Proxy，获取订阅使用，结尾要带的 /
github-proxy: "https://proxy.custom-domain/"
```

也可使用 GitHub 项目 [CF-Proxy](https://github.com/sinspired/CF-Proxy) 自建：把 [worker.js](https://github.com/sinspired/CF-Proxy/blob/main/worker.js) 复制到 [Cloudflare](https://dash.cloudflare.com/) Workers。

常规检测调用 `GetGhProxy()`，最终以 `isManual=false` 调用 `FindBestGhProxy`，把 `github-proxy` 与 `ghproxy-group` 的条目放入同一个候选组，并发测试后选择评分最高者：速度 KB/s 权重 0.7，延迟倒数的权重 0.3。`github-proxy` 即使成功也仍参与组内比较。只在手动指定单个代理的测试路径中，该单测成功才直接采用；清空输入后走组评测则是另一条路径，不属于常规检测。

## 在容器里排查代理

```bash
# 看容器里实际注入了哪些代理变量
docker inspect <容器> --format '{{range .Config.Env}}{{println .}}{{end}}' | grep -i proxy

# 测宿主机代理端口是否可达（容器内通常没有 curl）
nc -z host.docker.internal 7890
```

Docker Desktop 的 `daemon.json` 可能把 `127.0.0.1:<端口>` 注入每个容器，那在容器内是它自己，必然失败。用 `-e HTTP_PROXY= -e HTTPS_PROXY= -e http_proxy= -e https_proxy= -e ALL_PROXY= -e all_proxy=` 显式清空，详见 [安装与部署](Deployment)。

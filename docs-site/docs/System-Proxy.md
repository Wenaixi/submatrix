# 系统代理与 GitHub 代理设置（可选）

程序会自动探测可用代理，并为本进程设置 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY` 等代理环境变量；不会修改操作系统的代理设置。GitHub 代理也会并发探测，按延迟择优使用。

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
| `system-proxy` | 全局：拉取订阅、消息推送等（远端文件上传当前未接入） | 未配置时自动探测常见本地端口；只为本进程写入代理环境变量 |
| `fetch-proxy`（组级） | 只作用于该组从订阅源下载节点列表 | 显式配置后只用它，不再混入 ghproxy 改写与直连策略；显式空串表示强制直连 |
| `proxy`（组级） | 只作用于该组节点的测活与测速 | 与拉取代理完全独立，互不替代 |

`HTTP_PROXY`、`HTTPS_PROXY` 等环境变量不是配置入口。程序在每轮检测开始时清理这些变量，再按 `system-proxy` 或自动探测结果重建。请直接配置 `system-proxy`，它支持 `http://`、`https://`、`socks5://`、`socks5h://` 等写法，**不会影响节点测速**。如果在容器里运行，容器内的 `127.0.0.1` 是容器自己，代理地址必须写 `host.docker.internal` 或宿主机实际 IP：

```yaml
system-proxy: "http://username:password@192.168.1.1:7890"
# system-proxy: "socks5://username:password@192.168.1.1:7890"
# system-proxy: "socks5h://username:password@192.168.1.1:7890"
```

修改代理配置后，重启服务最稳妥。

## GitHub 代理

如果想加速 GitHub 链接，可使用公开的 GitHub 代理：

```yaml
# Github Proxy，获取订阅使用，结尾要带的 /
github-proxy: "https://proxy.custom-domain/"
```

也可使用 GitHub 项目 [CF-Proxy](https://github.com/sinspired/CF-Proxy) 自建：把 [worker.js](https://github.com/sinspired/CF-Proxy/blob/main/worker.js) 复制到 [Cloudflare](https://dash.cloudflare.com/) Workers。

`ghproxy-group` 里列出的候选会被并发探测，按速度和延迟择优使用可用项；`github-proxy` 是首选，`ghproxy-group` 是备选池。

## 在容器里排查代理

```bash
# 看容器里实际注入了哪些代理变量
docker inspect <容器> --format '{{range .Config.Env}}{{println .}}{{end}}' | grep -i proxy

# 测宿主机代理端口是否可达（容器内通常没有 curl）
nc -z host.docker.internal 7890
```

Docker Desktop 的 `daemon.json` 可能把 `127.0.0.1:<端口>` 注入每个容器，那在容器内是它自己，必然失败。用 `-e HTTP_PROXY= -e HTTPS_PROXY= -e http_proxy= -e https_proxy= -e ALL_PROXY= -e all_proxy=` 显式清空，详见 [安装与部署](Deployment)。

# 安装与部署

本页覆盖首次启动、WebUI 初始化、二进制 / 源码 / Docker / Compose 四种运行方式，以及容器部署时最容易踩的代理、DNS、挂载与端口问题。配置项完整清单以仓库的 `config/config.yaml.example` 为准。

## 首次启动与初始化

配置文件默认位于**可执行文件同级**的 `config/config.yaml`（不是当前工作目录）：

- 用 `-f <路径>` 指定其他配置文件时，以该路径为准；
- `auth.json`、`auth-initial-password.txt` 与 `config.yaml` **同目录**；
- 输出目录默认是可执行文件同级的 `output/`；若配置文件放在非默认位置，输出目录跟随配置文件所在目录（也可用 `output-dir` 显式指定）。

首次运行分两步，这是设计行为：

1. 配置文件不存在时，程序写出内置的默认配置并**退出**，日志提示「请再次运行以加载配置」；
2. 再次运行才真正启动 HTTP 服务。

Docker 下 `--restart always` 会自动完成第二次启动，看起来就是一次启动。

第二次成功启动服务时会生成两份凭据文件（首次运行只写出默认配置并退出）：

| 文件 | 内容 | 权限 |
| --- | --- | --- |
| `auth.json` | 管理面板的用户名、密码哈希、会话签名密钥 | 0600 |
| `auth-initial-password.txt` | 首次成功启动服务时生成的随机初始密码 | 0600 |

登录 `http://localhost:8199/admin`，用初始密码进入后按提示完成初始化（设置自己的用户名与密码），密码文件会在初始化成功后自动删除。`auth.json` 丢失或损坏时，删除它并重启即可重新生成初始凭据；程序不会静默重建，因为那会掩盖磁盘或权限问题。

## 凭据与访问凭据的分工

| 凭据 | 用途 | 不能做什么 |
| --- | --- | --- |
| 用户名 + 密码 | 登录 WebUI（`/admin`、`/analysis`） | — |
| `api-key` | 调用 `/api/*`、`/api/export/*`（`X-API-Key` 或 `Authorization: Bearer`） | 不能登录 WebUI |
| `subscription-key` | 拉取 `/group/*` 订阅（`?token=`、`X-API-Key` 或 Bearer） | 不能调用 `/api/*` 管理接口 |
| `share-password` | 打开 `/sub` 加密分享目录 | — |
| 分享码 | 打开 `/share/<分享码>` 分享页 | — |

`subscription-key` 在首次成功启动服务时自动生成并写回配置，**永不回退到 `api-key`**。两者被手动设成同一个值时，程序会自动重新生成独立的 `subscription-key` 并写回配置，同时警告现有订阅链接需重新分发；写回失败等极端情况下才会继续共用，应在日志中确认。`/more/*` 无鉴权，只应放愿意公开的文件。

## WebUI 控制面板

WebUI 集成了配置编辑、分组管理、订阅分享、检测报告与日志查看，建议作为主要管理入口。

浏览器访问 `http://localhost:8199/admin` 或 `http://127.0.0.1:8199/admin`。`8199` 是默认监听端口（`listen-port`），支持 `8199`、`:8199`、`0.0.0.0:8199` 等写法，改过后请替换为实际端口。

## 二进制文件运行

当前自动发布只提供 Docker Hub 多架构镜像，GitHub Releases 不含预编译二进制或压缩包。需要直接运行时从源码构建：

```bash
CGO_ENABLED=0 go build -o submatrix .
./submatrix -f ./config/config.yaml
```

（Windows 下产物名为 `submatrix.exe`。）首次运行仍按上一节所述生成配置并退出，第二次运行才会启动服务。

## 源码运行

```bash
git clone https://github.com/Wenaixi/submatrix
cd submatrix
go run . -f ./config/config.yaml
```

构建与测试需要 Go 1.27 工具链（`go.mod` 声明，`GOTOOLCHAIN=auto` 可自动拉取）。前端产物已随仓库提供；只有改前端源码时才需要 `cd frontend && npm run build`。

## Docker 运行

镜像只暴露 **8199**，只需要映射这一个端口。旧文档里的 `8299` 是已移除的内置 Sub-Store 端口（2026-11-25 起不再监听），映射它没有任何作用；多格式订阅由每组产物目录直接提供。

```bash
# 基础运行
docker run -d \
  --name submatrix \
  -p 8199:8199 \
  -v ./config:/app/config \
  -v ./output:/app/output \
  --restart always \
  wenxiloveyou/submatrix:latest
```

挂载目录的语义：

- `/app/config`：配置文件、`auth.json`、初始密码文件、配置备份；
- `/app/output`：各组产物、统计报告、分享数据、加密分享文件。

两个目录都必须持久化，否则容器重建后登录凭据和已分发的分享/订阅数据都会丢失。

### 挂载目录属主：镜像以非 root 运行

镜像内的进程以 UID/GID **10001**（用户 `submatrix`）运行，不是 root。Docker 会把不存在的绑定目录建成 `root:root`，已有目录通常也归调用者所有，容器内的 10001 于是写不了 `config.yaml`、`auth.json`、日志与 `output/` 产物，表现为启动或初始化阶段直接失败。

Linux 宿主机上先迁移属主再启动：

```bash
mkdir -p ./config ./output
sudo chown -R 10001:10001 ./config ./output
# 没有 sudo 时可用一次性容器改属主：
docker run --rm -v "$PWD/config:/data" -v "$PWD/output:/data2" busybox chown -R 10001:10001 /data /data2
```

Windows / macOS 的 Docker Desktop 绑定挂载不保留 Linux 属主，可跳过这一步；仍建议进容器用 `id` 与 `touch` 验证可写性。从旧的 root 镜像升级、卷里已有 root 所有的文件时，同样按上面的命令迁移一次（Dockerfile 注释里有更详细的说明）。

### 代理变量：最常见的事故源

Docker Desktop 的 `daemon.json` 会把 `proxies` 段注入**每一个新容器**，容器内于是出现 `HTTP_PROXY=http://127.0.0.1:10801`。容器里的 `127.0.0.1` 是容器自己，该代理端口并不存在，结果是检测流量全部 connection refused、可用节点为 0。

重新创建容器时显式清空：

```bash
docker run -d \
  --name submatrix \
  -p 8199:8199 \
  -e HTTP_PROXY= -e HTTPS_PROXY= -e http_proxy= -e https_proxy= \
  -e ALL_PROXY= -e all_proxy= \
  -v ./config:/app/config \
  -v ./output:/app/output \
  --restart always \
  wenxiloveyou/submatrix:latest
```

确实需要通过宿主机代理访问网络时，在配置里设置 `system-proxy`（或组级 `fetch-proxy`），地址写 `host.docker.internal`，不要写 `127.0.0.1`：

```yaml
system-proxy: http://host.docker.internal:7890
```

`HTTP_PROXY`、`HTTPS_PROXY` 等环境变量不是配置入口：程序会在每轮检测开始时清理这些变量，再按 `system-proxy` 或自动探测结果重建。部分 Docker Desktop 版本下 `host.docker.internal` 需要 `--add-host` 写死宿主机当前 IP；换网络后该 IP 会失效，重建容器前重新确认。

### DNS：影响 ECH 节点

Docker Desktop 默认注入的容器 DNS 不返回 HTTPS(type 65) 记录，带 ECH 配置的节点会全部测活失败。建议显式指定公共解析器：

```bash
docker run -d \
  --name submatrix \
  -p 8199:8199 \
  --dns 223.5.5.5 --dns 119.29.29.29 \
  -v ./config:/app/config \
  -v ./output:/app/output \
  --restart always \
  wenxiloveyou/submatrix:latest
```

### 内存限制

```bash
--memory="500m"
```

程序会在检测期间读取 cgroup 限制并按七五折设置 Go 的软内存上限，也可以用配置里的 `memory-limit-mb` 显式指定；检测结束后恢复。

## Docker Compose

```yaml
services:
  submatrix:
    image: wenxiloveyou/submatrix:latest
    container_name: submatrix
    volumes:
      - ./config:/app/config
      - ./output:/app/output
    ports:
      # 只暴露 8199。8299 是已移除的 Sub-Store 端口，写在这里没有作用。
      - "8199:8199"
    environment:
      - TZ=Asia/Shanghai
      # Docker Desktop 注入的代理变量通常在 daemon.json，若容器内出现 127.0.0.1 代理，
      # 在这里显式清空：
      # - HTTP_PROXY=
      # - HTTPS_PROXY=
      # - http_proxy=
      # - https_proxy=
      # 若确实要用宿主机代理：
      # - HTTP_PROXY=http://host.docker.internal:7890
      # - HTTPS_PROXY=http://host.docker.internal:7890
    dns:
      - 223.5.5.5
      - 119.29.29.29
    restart: always
    network_mode: bridge
```

## 端口、对外地址与反向代理

- `listen-port` 决定监听地址，默认 `:8199`。
- `public-url` 可选。留空时网关按请求的 Host/转发头自动识别；后台组间引用会回退到 `http://127.0.0.1:<listen-port>` 自拉。显式填回环地址等同未配置并给出警告。
- `public-url` 只接受 `http(s)://主机[:端口]`，**不支持路径前缀**，也不能含空白、引号、`#`、`?` 等会破坏 YAML 的字符。
- 经反向代理部署（Cloudflare Tunnel 等）时必须配置 `trusted-proxy-ips`，否则所有访客的来源 IP 会塌缩成回源地址，分享限速与登录退避会把所有人当成同一个来源。详见 [Cloudflare Tunnel 外网访问](Cloudflare-Tunnel) 与 [鉴权与安全](Security)。

## 调试：pprof 性能分析端点

设置环境变量 `SUB_CHECK_PPROF` 为 Go 布尔真值（`1`、`true`、`t` 等）后，程序会在 `:61000` 启动 `net/http/pprof` 调试端点：

```bash
docker run ... -e SUB_CHECK_PPROF=1 -p 61000:61000 wenxiloveyou/submatrix:latest
```

该端点**没有任何鉴权**，能读取运行时内存、goroutine 与 CPU profile。只在排障时临时开启，不要在生产环境长期启用，也不要把 61000 暴露到公网。空值或无法识别的值一律视为关闭。

## WatchTower 自动更新并通知

### 每小时检查更新

```bash
docker run -d \
  --name watchtower \
  -e WATCHTOWER_POLL_INTERVAL=3600 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  containrrr/watchtower wenxiloveyou/submatrix
```

### 配置 shoutrrr 格式的 Telegram 通知

```bash
docker run -d \
  --name watchtower \
  -e WATCHTOWER_NOTIFICATIONS=shoutrrr \
  -e WATCHTOWER_NOTIFICATION_URL=telegram://<bot_token>@telegram?channels=<chat_id> \
  -v /var/run/docker.sock:/var/run/docker.sock \
  containrrr/watchtower wenxiloveyou/submatrix
```

### 通过 webhook 使用 apprise 通知

```bash
docker run -d \
  --name watchtower \
  --restart always \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -e WATCHTOWER_POLL_INTERVAL=3600 \
  -e WATCHTOWER_NOTIFICATIONS=shoutrrr \
  -e WATCHTOWER_NOTIFICATION_URL="webhook://<server-ip>:8000/notify?urls=telegram://<bot_token>@telegram?chat_id=<chat_id>,mailto://user:pass@smtp.example.com/?from=watchtower@example.com&to=you@example.com" \
  containrrr/watchtower wenxiloveyou/submatrix
```

## 配置热重载与备份

- 程序每 3 秒轮询一次配置文件，并尝试 inotify；两者去重，同一份改动只应用一次。
- 检测进行中收到的配置变更会等本轮检测结束后统一应用。
- 在 Docker Desktop + Windows 挂载目录下，宿主机文件事件可能传不进容器，轮询是唯一可靠路径；若改完配置迟迟不生效，`docker restart` 一次。
- 通过 WebUI 保存配置时后端会先备份再原子写，不需要重启。
- 启动时配置解析失败会自动从最近的可用 `.bak` 恢复，损坏文件保留为 `.corrupt.<时间戳>`。

## 安卓手机运行

参考 [安卓手机运行 SubMatrix 教程](android)。

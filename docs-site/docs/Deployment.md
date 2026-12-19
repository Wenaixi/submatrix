# 🛠️ 安装与部署

> 首次运行会在当前目录生成默认配置文件。

## 🌏 WebUI 控制面板

WebUI 集成了配置编辑、订阅分享、订阅管理、检测结果分析报告、日志查看等功能，请务必使用 WebUI 作为主要管理入口

首次启动后，WebUI 初始密码写入 `auth-initial-password.txt`（0600）：打开该文件读取初始密码登录，登录后完成初始化改账号改密码；文件在初始化后自动删除。`api-key` 仅用于程序化 API；订阅下载使用独立的 `subscription-key`（首次启动自动生成并写入配置）。两者都不用于 WebUI 登录。

浏览器输入 `http://localhost:8199/admin` 或 `http://127.0.0.1:8199/admin` 访问 WebUI

注意 `8199` 为默认监听端口，如已修改，请替换为实际端口

## 📦 二进制文件运行

下载 Releases 中适合的版本，解压后直接运行即可。

```powershell
./submatrix.exe -f ./config/config.yaml
```

## 🖥️ 源码运行

欢迎提交 PR

```bash
git clone https://github.com/Wenaixi/submatrix
cd submatrix
go run . -f ./config/config.yaml
```

## 🐳 Docker 运行

> 注意：
>
> - 限制内存请使用 `--memory="500m"`。
> - **只需要映射 8199**。镜像 `EXPOSE` 只有 8199；`8299` 是已移除的内置 Sub-Store 端口
>   （2026-11-25 起不再监听），映射它没有任何作用。多格式订阅改由每组产物目录直接提供，
>   不需要额外端口。

```bash
# 基础运行
docker run -d \
  --name submatrix \
  -p 8199:8199 \
  -v ./config:/app/config \
  -v ./output:/app/output \
  --restart always \
  wenxiloveyou/submatrix:latest

# 使用代理运行（容器内的 127.0.0.1 是容器自己，代理要写宿主机地址）
docker run -d \
  --name submatrix \
  -p 8199:8199 \
  -e HTTP_PROXY=http://host.docker.internal:7890 \
  -e HTTPS_PROXY=http://host.docker.internal:7890 \
  -v ./config:/app/config \
  -v ./output:/app/output \
  --restart always \
  wenxiloveyou/submatrix:latest
```

## 📜 Docker Compose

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
      # - HTTP_PROXY=http://host.docker.internal:7890
      # - HTTPS_PROXY=http://host.docker.internal:7890
    restart: always
    network_mode: bridge
```

## 🔁 使用 WatchTower 自动更新并通知

### 基础命令，每小时检查更新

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

## 📱 安卓手机运行SubMatrix教程

参考教程 [安卓手机运行SubMatrix教程](android)

# SubMatrix

<p align="center">
<a href="https://github.com/Wenaixi/submatrix/releases"><img src="https://img.shields.io/github/v/release/Wenaixi/submatrix?logo=github&include_prereleases"/></a>
<a href="https://hub.docker.com/r/wenxiloveyou/submatrix"><img src="https://img.shields.io/docker/pulls/wenxiloveyou/submatrix?logo=docker" /></a>
<a href="https://wenxiloveyou.github.io/submatrix/"><img alt="doc-site" src="https://img.shields.io/website?url=https%3A%2F%2Fwenxiloveyou.github.io%2Fsubmatrix%2F&up_message=online&down_message=offline&down_color=red&logo=docusaurus&label=%E6%96%87%E6%A1%A3" /></a>
<a href="https://github.com/Wenaixi/submatrix/wiki"><img src="https://img.shields.io/website?url=https%3A%2F%2Fgithub.com%2FWenaixi%2Fsubmatrix%2Fwiki&down_color=red&logo=github&label=Wiki" /></a>
</p>

高性能代理订阅检测器：测活、测速、媒体解锁，PC / 平板 / 手机全自适应的 WebUI（支持触屏操作），按组生成 Mihomo / Clash、sing-box、Surge、Loon、Quantumult X 等多格式订阅，支持分享与多格式导出。

另有基于 Wails 的跨平台本地图形界面客户端 [Subs Free](https://github.com/sinspired/subs-free)（独立项目，不是本仓库的 Android 客户端），已支持 Android 手机与 Windows、Linux、macOS。

![preview](https://wenxiloveyou.github.io/submatrix/img/SubMatrix_OG.png)

## 快速入口

- [安装与部署](Deployment)
- [Cloudflare Tunnel 外网访问](Cloudflare-Tunnel)
- [订阅使用方法](Subscriptions)
- [规则模板与预设](Rules)
- [保存方法](Storage)
- [鉴权、凭据与访问控制](Security)
- [subctl 无头运维](subctl)
- [系统与 GitHub 代理](System-Proxy)
- [通知渠道（Apprise）](Notifications)
- [自建测速地址](Speedtest)
- [功能与性能详情](Features-Details)
- [安卓手机 CLI（Termux）运行](android)

## 快速开始

### WebUI 控制面板

WebUI 集成了配置编辑、分组管理、订阅分享、检测报告与日志查看，建议作为主要管理入口。

首次成功启动服务时，初始密码写入配置文件同目录的 `auth-initial-password.txt`（0600）：打开该文件读取初始密码登录，登录后完成初始化、改成自己的账号密码；文件在初始化后自动删除。

- `api-key`：程序化 API（`/api/*`）凭据，不能登录网页；
- `subscription-key`：订阅下载凭据，首次成功启动服务时自动生成并写入配置，同样不能登录网页。

浏览器访问 `http://localhost:8199/admin` 或 `http://127.0.0.1:8199/admin`。`8199` 是默认监听端口，改过后替换为实际端口。

### 二进制运行

当前自动发布只提供 Docker Hub 多架构镜像，GitHub Releases 不含预编译二进制。需要直接运行可执行文件时，从源码构建：

```bash
CGO_ENABLED=0 go build -o submatrix .
./submatrix -f ./config/config.yaml
```

（Windows 下产物名为 `submatrix.exe`。）首次运行生成默认配置并退出，再次运行才启动服务。

### Docker（最简）

```bash
docker run -d \
  --name submatrix \
  -p 8199:8199 \
  -v ./config:/app/config \
  -v ./output:/app/output \
  --restart always \
  wenxiloveyou/submatrix:latest
```

容器部署的代理变量、DNS 与挂载注意事项见 [安装与部署](Deployment)。

- 配置示例：[默认配置](https://github.com/Wenaixi/submatrix/blob/master/config/config.yaml.example)

## 域名相关

Cloudflare Tunnel 外网访问和通知渠道部署需要域名，可自行注册或点击下方链接注册免费域名。

[![域名注册](https://img.shields.io/badge/DigitalPlat-注册免费域名-2563eb?style=flat-square&logo=databricks&logoColor=ffffff)](https://dashboard.digitalplat.org/signup?ref=HZcosTVlmQ)

请勿用于非法用途。

## 贡献

欢迎提交 PR 与 Issue：

```bash
git clone https://github.com/Wenaixi/submatrix
cd submatrix
```

更多文档请通过左侧边栏或以上入口访问。

# Cloudflare Tunnel（隧道映射）外网访问

本页只讲怎么把本机的 `8199` 通过 Cloudflare Tunnel 暴露出去。程序本身只有一个 HTTP 端口；旧文档里的 `8299` 是已移除的内置 Sub-Store 端口，2026-11-25 起不再监听，不要再为它建路由。

## 简易操作步骤

1. 登录 Cloudflare（CF），左侧菜单进入 `Zero Trust`。
2. 在 `网络` → `Tunnels` → `创建隧道`，选择 `Cloudflared`。
3. 按提示命名隧道、安装并运行连接器、完成初步配置。
4. 创建完成后，在 `Tunnels` 页面点击隧道名称进入编辑。
5. 在隧道详情页点击 `已发布应用程序路由` → `添加已发布应用程序路由`。
6. 配置主机名和服务：
   - 示例：`scp.你的域名.com/path`
     - `scp`：可选子域
     - `你的域名`：域名
     - `path`：可选路径
   - 服务类型选 `http`
   - URL 填 `localhost:8199`

## 需要添加的路由条目

产物目录不直接对外：`/group` 需订阅凭据，`/share` 需分享码，`/sub` 需 `share-password`，`/more` 无鉴权（只放愿意公开的文件）。

### 使用子域映射端口

只需要映射 `8199` 一个端口。旧文档里的 `scp-store` 子域指向 `8299`，那是已移除的内置 Sub-Store，不要再配这条路由。

| 外网访问地址 | 本地服务地址 | 用途 |
| --- | --- | --- |
| `scp.你的域名.com/*` | `localhost:8199` | SubMatrix |

### 使用路径映射端口

推荐使用上面的子域通配映射。如果只能逐路径映射，至少需要以下条目；缺少 `/login`、`/setup`、`/group` 或 `/sub-info` 会导致无法登录或拉不到订阅。

| 外网访问地址 | 本地服务地址 | 用途 |
| --- | --- | --- |
| `scp.你的域名.com/admin` | `localhost:8199` | 配置管理主页 |
| `scp.你的域名.com/login` | `localhost:8199` | 登录页 |
| `scp.你的域名.com/setup` | `localhost:8199` | 首次初始化 |
| `scp.你的域名.com/static` | `localhost:8199` | ico、js、css 等静态资源 |
| `scp.你的域名.com/api` | `localhost:8199` | 软件运行状态与配置接口 |
| `scp.你的域名.com/analysis` | `localhost:8199` | 检测结果分析报告 |
| `scp.你的域名.com/group` | `localhost:8199` | 分组订阅与导出文件 |
| `scp.你的域名.com/sub-info` | `localhost:8199` | 公共订阅信息头 |
| `scp.你的域名.com/sub` | `localhost:8199` | 加密分享（share-password） |
| `scp.你的域名.com/share` | `localhost:8199` | 分享码分享 |
| `scp.你的域名.com/more` | `localhost:8199` | 无密码公开目录 |

每组的多格式订阅直接从 `/group/<组名>/` 与分享页取得，全部走 8199。

## 通过隧道部署时必须处理的两件事

### 1. 配置 trusted-proxy-ips

隧道回源时，程序看到的来源地址是回环 `127.0.0.1` / `::1` 或 Cloudflare 边缘地址。不配置 `trusted-proxy-ips` 时，程序不信任 `X-Forwarded-For`，**所有访客会被视为同一来源**，分享限速与登录失败退避会把所有人当成一个人。回源实际使用 IPv4 回环就填 `127.0.0.1`，使用 IPv6 回环就填 `::1`。

```yaml
trusted-proxy-ips:
  - 127.0.0.1          # cloudflared 通过 IPv4 回环回源
  - ::1                # cloudflared 通过 IPv6 回环回源（至少填实际使用的一个）
  # 或直连 Cloudflare 边缘时填其网段，例如 173.245.48.0/20
```

程序在检测到公网 `public-url` 但未配置可信代理时会打印警告；白名单非空但漏掉实际回源地址时不会告警，需要自己核对。

### 2. 配置 public-url

`public-url` 可选。留空时按请求域名自适应；显式填写时只接受 `http(s)://主机[:端口]`，不支持路径前缀。

```yaml
public-url: https://scp.你的域名.com
```

### HTTPS 部署时的 Cookie

会话 Cookie 是否带 `Secure` 取决于请求协议。经 HTTPS 反向代理访问时，请让代理传递 `X-Forwarded-Proto: https`，否则浏览器收到的是不带 `Secure` 的 Cookie（能登录，但会话在明文段可被截获）。

## 使用方法

浏览器访问 `scp.你的域名.com/admin`，用用户名和密码登录。首次成功启动服务时的初始账号密码写在配置文件同目录的 `auth-initial-password.txt`（默认部署即 `config/auth-initial-password.txt`，权限 0600，不进日志）；登录后按提示完成初始化，该文件自动删除。

`api-key` 不能登录网页，只服务程序化 API；订阅下载使用独立的 `subscription-key`。两者的分工见 [鉴权、凭据与访问控制](Security)。

## 域名相关

Cloudflare Tunnel 外网访问需要域名，可自行注册或点击下方链接注册免费域名。

[![域名注册](https://img.shields.io/badge/DigitalPlat-注册免费域名-2563eb?style=flat-square&logo=databricks&logoColor=ffffff)](https://dashboard.digitalplat.org/signup?ref=HZcosTVlmQ)

请勿用于非法用途。

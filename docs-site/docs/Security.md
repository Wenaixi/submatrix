# 鉴权、凭据与访问控制

本页汇总程序里有哪些凭据、各自能做什么、以及公网部署时需要注意的边界。所有行为以当前代码为准。

## 凭据分工

| 凭据 | 能做什么 | 不能做什么 | 存放位置 |
| --- | --- | --- | --- |
| 用户名 + 密码 | 登录 WebUI，签发会话 | — | `auth.json`（bcrypt 哈希） |
| `api-key` | 调用 `/api/*`、`/api/export/*` | 登录 WebUI，拉 `/group/*` 订阅 | `config.yaml` |
| `subscription-key` | 拉取 `/group/*` 订阅 | 调用 `/api/*` 管理接口 | `config.yaml` |
| `share-password` | 打开 `/sub` 加密分享 | — | `config.yaml` |
| 分享码 | 打开对应的 `/share/<分享码>` | 拉其他组的分享 | `output/shares.json` |

`api-key` 与 `subscription-key` 是两个独立的值：订阅链接会分发给每个订阅使用者，若它与管理凭据相同，拿到任意一条订阅链接就能重写服务器配置。`subscription-key` 在首次成功启动服务时自动生成并写回配置；留空或与 `api-key` 相同时，程序会重新生成并把旧订阅链接作废（日志会明确警告需重新分发）。

`api-key` 和 `subscription-key` 都可以通过 `X-API-Key` 头或 `Authorization: Bearer` 传递；订阅端还接受 `?token=` / `?api_key=` 查询参数。两个头同时出现时以 `X-API-Key` 为准。

## 首次登录与会话

首次成功启动服务时会在配置文件同目录生成 `auth.json` 和 `auth-initial-password.txt`（0600）。用初始密码登录 `/admin`，按提示设置自己的账号密码，密码文件随即删除。`api-key` 不能登录网页。

会话 Cookie 名为 `scp_session`，HMAC-SHA256 签名，有效期 7 天，没有服务端会话表。修改用户名或密码会轮换签名密钥，所有旧会话立即失效。Cookie 的 `Secure` 属性按请求协议动态决定：HTTPS（含反代声明的 `X-Forwarded-Proto: https`）才加，纯 HTTP 部署不加，否则浏览器会拒收 Cookie、登录后立刻掉线。

`auth.json` 丢失或损坏时，删除它并重启即可重新生成初始凭据；程序不会静默重建。

## 登录失败退避

同一来源连续失败 5 次后封禁 5 分钟，窗口 10 分钟，返回 429 且不再执行密码校验（避免用错误密码打满 CPU）。成功登录清零。同一套退避也作用于 API 与订阅凭据的错误猜测。

来源判定默认只认 TCP 对端地址，不信任 `X-Forwarded-For`。只有来源命中 `trusted-proxy-ips` 时才解析转发头。

## 同源校验

会话 Cookie 是 `SameSite=Lax`，跨站 POST 本就不带 Cookie。对仍然带 Cookie 的写操作（初始化、改密码、登出）另加一层 Origin/Referer 校验：

- 优先 `Origin`，缺失时看 `Referer`；
- 两者都没有时放行（curl 等脚本不带这两个头）；
- 值为 `null`（沙箱 iframe / data: 页面）或主机不一致时拒绝。

这层属于纵深防御。

## 反向代理与可信代理

经 Cloudflare Tunnel 或 Nginx 等反代部署时，务必配置 `trusted-proxy-ips`：

```yaml
trusted-proxy-ips:
  - 127.0.0.1              # Cloudflare Tunnel 通过 IPv4 回环回源
  - ::1                    # 通过 IPv6 回环回源时填写（至少填实际使用的一个）
  - 173.245.48.0/20        # 直连 Cloudflare 边缘时填其网段
```

不配置 `trusted-proxy-ips` 时，程序不信任 `X-Forwarded-For`，所有访客都会被当作同一来源（回源地址），分享限速与登录退避会合并计数。配置后只有命中白名单的来源才被信任转发头。

`public-url` 可选。留空时按请求的域名与协议自适应；填写时只接受 `http(s)://主机[:端口]`，不支持路径前缀。公网 HTTPS 部署建议设置它。

## 端点鉴权一览

| 路径 | 谁能访问 |
| --- | --- |
| `/admin`、`/analysis` | 会话 |
| `/api/*` | 会话或 `api-key` |
| `/api/export/*` | 会话或 `api-key` |
| `/group/<组名>/*` | `subscription-key` |
| `/share/<分享码>` | 分享码本身；可停用、可过期 |
| `/sub`、`/share` 根路径 | `share-password`（验证后 Cookie 放行；Cookie 作用域仅 `/sub`，`/share` 每次需重验） |
| `/more/*` | 任何人（只放愿意公开的文件） |
| `/login` | 匿名 |
| `/setup` | 已登录会话（提交初始化动作另需会话） |
| `/sub-info` | 公共订阅信息头 |

`/group` 只分发白名单文件：`all.yaml`、`all-raw.yaml`、`mihomo.yaml` 与六种客户端格式。`history.yaml`（含上游订阅地址）和 `nodes-view.json`（内部状态）即使持有订阅凭据也会被拒绝。

## 调试端点 pprof

`SUB_CHECK_PPROF=1`（或 `true` 等 Go 布尔真值）会在 `:61000` 启动 `net/http/pprof`，**无任何鉴权**，可读取内存与 goroutine、采集 CPU 剖析。只在排障时临时开启，用完即关，不要把 61000 暴露到公网。非法值一律按关闭处理。

## 其他安全开关

- `allow-private-targets`（默认 `false`）：对经过内网拨号校验的检测连接生效，拒绝拨号到本机 / 内网 / 链路本地地址。免检直通不拨检测连接，不受此开关影响；测速及前置路径也不统一使用同一道拨号校验，不能据此认为每个检测连接都会被拦截。只有订阅自建内网中转节点时才设 `true`。
- `allow-insecure-sub-url`（默认 `false`）：订阅拉取默认校验证书；只有自签证书的内网源才需要跳过。
- 配置经 `/api/config` 下发时敏感值会被脱敏，保存时成对还原；`auth.json`、`config.yaml` 与分享数据都不应提交到版本库。

## 出事后的恢复路径

| 情况 | 处理 |
| --- | --- |
| 忘记网页密码 | 有 `api-key` 也不能登录网页；只能删除 `auth.json` 后重启，重新生成初始账号 |
| 忘记 `api-key` | 查看 `config.yaml`；它明文保存在配置里 |
| 订阅链接失效 | 检查 `subscription-key` 是否被重新生成；从 WebUI 导出面板重新复制 |
| 分享链接失效 | 在「节点分组」行内分享面板查看是否停用或过期 |
| 配置损坏 | 启动时会自动从 `.bak` 恢复，坏文件保留为 `.corrupt.<时间戳>` |

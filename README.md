# SubMatrix

按组独立检测的订阅管理工具。每个组配自己的订阅源、检测参数和分流模板，组之间按优先级串行执行，产物各自落盘、各自分发。内置 WebUI 与无头 CLI。

Go 后端加 React 前端，打包成单个二进制。云端、路由器、桌面环境都能跑。

## 特性

- 按组独立检测：每组自己的订阅源、检测参数、规则预设，组间按 `priority` 串行
- 组间优先级：`priority` 小的先跑，相同时按配置里的声明顺序
- 过滤双轨制：`filter-protocols` 命中的节点跳过检测，但照样落盘到 `all-raw.yaml`，把过滤清空就能恢复全部节点
- 凭证指纹去重：`type + server + port + 凭证 + TLS` 全字段指纹，同 IP 不同账号的节点都保留
- 组间引用：组 URL 可以写相对路径（`/group/<name>/all.yaml`），系统自动展开成带订阅凭据的完整地址
- 规则预设八档，默认 `acl4ssr`；内置模板策略组名以中文为主
- 每组落盘 `all.yaml`（已检测）、`all-raw.yaml`（全量原始）、`mihomo.yaml`（融合规则）、`history.yaml`（历史评分），另加 6 种客户端格式
- 现代 WebUI：设置表单、分组拖拽排序、检测报告、节点明细、日志查看
- 无头 CLI `subctl`，容器和服务器上精确读写配置
- 位置角标 `HK²`（非 CF 直连）、`HK¹⁺`（CF 同区）、`HK¹-US⁰`（CF 跨区）

## 快速开始

### Docker

```bash
docker run -d \
  --name submatrix \
  -p 8199:8199 \
  -v ./config:/app/config \
  -v ./output:/app/output \
  --restart unless-stopped \
  wenxiloveyou/submatrix:latest
```

首次启动在 `config/` 生成默认配置、`auth.json` 和初始账号密码文件 `auth-initial-password.txt`。浏览器打开 `http://localhost:8199/login` 用该文件里的初始账号登录，完成初始化。

### 二进制

下载 Releases 里对应平台的压缩包，解压运行：

```bash
./submatrix -f ./config/config.yaml
```

首次运行生成默认配置，初始账号密码写入 `config/auth-initial-password.txt`（权限 0600，不进日志），完成初始化后自动删除。Go 与 goja 都是纯 Go 实现，不需要 CGO 和 C 编译器，`CGO_ENABLED=0 go build` 直接能编。

## 登录与凭据

两套凭据，职责不重叠：

| 凭据 | 用途 | 存在哪 |
|---|---|---|
| 用户名 + 密码 | 只用来登录网页 | `config/auth.json`（权限 0600，已 gitignore） |
| `api-key` | 只服务程序化 API（订阅端点只认 `subscription-key`） | `config/config.yaml` |

`api-key` 登录不了网页。`auth.json` 丢了就删掉它重启，会重新生成随机初始账号。

`subscription-key` 是订阅专用凭据：留空或与 `api-key` 相同时，会自动生成一个独立的 16 位随机值并落盘；订阅端点只认它，`api-key` 拉不到订阅，这是刻意的边界。升级后旧订阅链接需重新分发。

## 核心概念

### 组

组是执行单元：一组订阅源加一组检测参数加一个规则预设。写在 `config.yaml` 的 `groups` 段：

```yaml
groups:
  - name: free-a
    remark: 公网免费 A 组      # 中文备注，纯展示
    priority: 10               # 越小越先执行
    check-speed: true
    min-speed: 0               # KB/s，0 不限制；WebUI 默认自动填 0，清空或非法输入回落 0
    rule-preset: pro_full
    filter-protocols: [http]   # 不检测但保留
    urls:
      - https://example.com/sub.yaml
  - name: all-in-one
    remark: 全量聚合
    priority: 900              # 聚合组放最后
    filter-protocols: []
    urls:
      - /group/free-a/all.yaml # 相对路径引用别的组
      - /group/free-b/all.yaml
```

`name` 是唯一标识，只能用 `[A-Za-z0-9_-]`，它决定目录 `output/groups/<name>/` 和订阅端点 `/group/<name>/`。改名会让客户端手里那些链接全部 404。

### 组间引用与公网地址

组 URL 两种写法：

- 绝对地址 `https://example.com/sub.yaml`，直接拉取。指向本机回环的地址会被拒绝
- 相对路径 `/group/<name>/all.yaml`，系统内引用，自动展开成 `<基准地址>/group/<name>/all.yaml?token=<订阅凭据>`

基准地址优先取 `public-url`，留空时回退 `http://127.0.0.1:<listen-port>` 让服务端自拉自己的产物。把 `public-url` 显式配成本机地址会被当成未配置（打警告并回退本机自拉），防误配。

浏览器下载订阅不用填 `public-url`，网关会按当前请求域名自动替换 provider 直链。

### 过滤双轨制

`filter-protocols` 决定哪些协议不参与检测，默认过滤 `http` 明文：

- 命中的节点跳过测活、测速、打标，但还是落盘到 `all-raw.yaml`
- `all.yaml` 和 `mihomo.yaml` 只含已检测节点
- 清空 `filter-protocols` 就恢复全部节点的检测

### 检测流程

```text
ResolveAllGroups → 按 priority 排序 → 逐组串行：
  FetchGroupProxies（拉组 URLs → 凭证指纹去重 → 过滤打标）
    → CheckGroup（测活 → 测速 → 媒体检测 → 重命名）
      → SaveGroup（落盘全部产物）
```

组间失败互不影响，`ForceClose` 能随时中断剩下的组。

## 规则预设

| 预设 | 说明 |
|---|---|
| `pro_full` | 126 个策略组，含流媒体、AI、各厂全家桶、去广告与隐私拦截 |
| `pro_lite` | 精简策略组（Lite-CDN 模板） |
| `acl4ssr`（默认） | 经典 ACL4SSR 在线全量规则集 |
| `direct_pure` | 纯节点直通，只有节点列表 |
| `custom` | 自定义外部模板，配 `overwrite-url`；未填地址时回落内置 CDN 模板 |
| `mrs` | 骨架加 MetaCubeX 官方 MRS 规则包，加载最快 |
| `sukka` | 骨架加 SukkA 高质量规则包 |
| `minimal` | 骨架加极简规则包，零第三方依赖，只用内置 GEOSITE/GEOIP |

内置模板的策略组名以中文为主，品牌名采用中文圈通行译法（奈飞视频、油管视频、谷歌服务等）。

`pro_full` 模板共 31 个 provider：5 个 proxy-providers（指向本组产物）与 26 个 rule-providers（blackmatrix7 24 个，加 AdRules 去广告与 BlockPCDN）。rules 头三条是 `RULE-SET,BlockPCDN,REJECT`、`RULE-SET,AdRules,REJECT`、`RULE-SET,Privacy,REJECT`，先拦 PCDN、广告和追踪。

## 产物

每组产物在 `output/groups/<name>/`：

| 文件 | 内容 |
|---|---|
| `all.yaml` | 已检测通过的节点列表，客户端直接用 |
| `all-raw.yaml` | 全量原始节点，含未检测的 skipped |
| `mihomo.yaml` | 按规则预设融合后的完整 Mihomo 配置 |
| `history.yaml` | 本组历史评分池，供下次检测复用 |
| `nodes-view.json` | 节点明细，带状态和原因，不含任何凭据 |
| `surge.conf` / `loon.conf` / `qx.conf` | Surge、Loon、Quantumult X 格式 |
| `singbox.json` / `stash.yaml` / `egern.yaml` | sing-box、Stash、Egern 格式 |

订阅直链 `https://<public-url>/group/<name>/all.yaml?token=<凭据>`，Mihomo 配置在 `/group/<name>/mihomo.yaml`。

多格式产物是本地 `converter` 包生成的，不需要任何外部转换服务。

## 命名

节点名默认由有序的 `name-blocks` 块列表拼出：块放在哪，它的产物就落在名的哪个位置，序号也不例外。默认顺序 `country → index → speed → platform → isp → custom`，分隔符默认 `|`，组级可覆盖块列表与 `separator`。常用块类型：`country`（国旗加中文地区名，`enhanced-tag` 开启时带 `HK²` 这类位置角标）、`groupName`、`rawName`、`speed`、`platform`（或按厂商的 `platform-openai` 等）、`isp`、`index`、`custom`（配 `text`）。

`name-blocks` 为空列表（如组级显式写 `name-blocks: []`）时回退旧版散装字段：`unify-name`、`enhanced-tag`、`node-prefix` 独立生效，优先级 `unify-name > enhanced-tag > node-prefix`，三个全关就保持机场原名。`suffix` 在旧规则下追加 `|后缀`（`unify-name` 开启或块模式时不生效）。

| 旧字段 | 效果 |
|---|---|
| `unify-name` | 基础名 = `node-prefix` 或 `name`，自动补序号 `-N`，开启时跳过后缀 |
| `enhanced-tag` | 国旗加国家角标加序号，如 `🇭🇰HK²_1` |
| `node-prefix` | 只在原始名前加前缀，不改名也不查位置 |

WebUI 分组抽屉里有实时预览，改一项名字立刻变。

## 无头 CLI

`subctl` 位于 `cmd/subctl`（用 `go build ./cmd/subctl` 构建），容器和服务器场景下精确读写配置：

```bash
subctl validate                         # 校验配置语法与关键字段
subctl get groups.0.name                # 点号路径 + 下标
subctl set public-url "https://sub.example.com"
subctl groups list                      # 列出分组含优先级
subctl groups toggle free-b true        # 启停分组
subctl set groups.0.priority 10          # 改优先级
subctl presets                          # 查看预设目录
```

`set` 支持 bool、int、字符串和逗号分隔数组。

## API

`/api` 鉴权接受会话 Cookie、`X-API-Key` 头或 `Authorization: Bearer`；订阅端点（`/group/*`）只认订阅凭据，可用 `?token=` 查询参数、`X-API-Key` 或 Bearer，不接受会话 Cookie：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET/POST | `/api/config` | 读取 / 保存配置 |
| GET/POST | `/api/groups` | 组列表 / 整表保存（拖拽排序走这个） |
| POST | `/api/groups/toggle` | 单组启停 |
| GET | `/api/status` | 检测状态 |
| POST | `/api/trigger-check` | 手动触发检测 |
| POST | `/api/force-close` | 强制中断 |
| GET | `/api/logs` | 日志 |
| GET | `/api/analysis-report` | 检测分析报告 |
| GET | `/api/nodes-view` | 节点明细 |
| GET/POST | `/api/shares` 等 | 分享链接管理 |

对外入口：`/group/:name/*` 组订阅分发（订阅凭据）、`/sub/*` 与 `/share/*` 加密分享、`/more/*` 文件分享、`/login` 公开；`/setup`、`/admin`、`/analysis` 需已登录会话。

## 配置速查

完整项见 `config/config.yaml.example`：

```yaml
public-url: ""            # 公网地址，可留空，浏览器端自动识别
api-key: ""               # API 凭据，留空则自动生成并落盘；订阅凭据是自动生成的 subscription-key
subscription-key: ""      # 订阅专用凭据；留空或与 api-key 相同会自动生成并落盘，订阅端点只认它，升级后旧订阅链接需重新分发
listen-port: ":8199"
min-speed: 128            # 全局最低测速门槛 KB/s；组级显式 min-speed 覆盖它（新建组默认显式 0），0 表示不限制
enhanced-tag: false       # 增强位置角标
cron-expression: "0 2 * * *"  # 定时检测，填了就忽略 check-interval
check-interval: 2880      # 间隔分钟，cron 留空时才生效
speed-test-url: "random"  # 留空会关掉所有组的测速
allow-private-targets: false # 默认拒绝检测指向内网的节点
```

登录失败按来源退避：同一来源 5 次错误密码封 5 分钟。挂在 Cloudflare 后面时记得配 `trusted-proxy-ips`，否则所有访客会被算成同一个来源。

## 开发

```bash
# 后端，不需要 CGO
go build -o submatrix .

# 前端，产物落到 webui/static/dist/
cd frontend && npm install && npm run build

# Docker，国内网络要清掉代理 build-arg
docker build \
  --build-arg NPM_PROXY= --build-arg NPM_NO_PROXY= \
  --build-arg GO_HTTP_PROXY= --build-arg GO_NO_PROXY= \
  -t wenxiloveyou/submatrix:latest .
```

构建期代理只认 `NPM_PROXY` / `NPM_NO_PROXY`（前端）与 `GO_HTTP_PROXY` / `GO_NO_PROXY`（Go）；
`HTTP_PROXY` 等预定义变量会被 BuildKit 自动注入，不能当作透传入口。
容器**运行时**清代理仍是 `-e HTTP_PROXY=` 等，两者语义不同。

前端产物靠 `//go:embed` 打进二进制，所以改了前端必须先 `npm run build` 再构建镜像，顺序反了镜像里就是旧页面。

## 版本

版本号遵循语义化版本，当前为 `0.1.0-beta.14`（预发布）。

预发布版在容器仓库里**不会打 `latest` 标签**，也不生成 SBOM，需要稳定版请等正式版。拉取时要写明确版本：

```bash
docker pull wenxiloveyou/submatrix:0.1.0-beta.14
```

版本号写作 `0.1.0-beta.1` 而不是 `0.1.0beta1`，这是硬性要求：程序用 semver 库解析版本号，缺少连字符的写法会被直接判为非法，自动更新检查随之失效。

每个版本的改动见 [CHANGELOG.md](CHANGELOG.md)。

## License

MIT。上游参考 subs-check-pro（sinspired）与 subs-check（beck-8），本项目在其基础上重构。

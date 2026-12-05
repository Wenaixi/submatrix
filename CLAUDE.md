# SubMatrix 核心工程架构与记忆库

## 项目定位
- 仓库命名空间：`github.com/Wenaixi/submatrix`（全仓已彻底去外部化，归属主人专属命名空间）
- 核心引擎：高性能订阅拓扑矩阵与检测筛选工具（基于 Go 1.24+ 与 React 18 SPA 架构）
- 部署镜像：`wenxiloveyou/submatrix:latest`（本地 Docker 构建并同步发布至 GitHub Packages / Docker Hub）

## 关键技术架构与设计规范

### 1. 全自动规则装配与域名自适应 (Auto-Configured Rules & Adaptive Host)
- **零硬编码安全原则**：系统代码与前端界面严禁硬编码任何私人/私有域名。
- **纯动态自适应**：
  - 前端：采用 `location.origin` 动态自适应当前访问源，支持在【订阅链接】界面填入可选的自定义外部域名并持久化于 `localStorage`；
  - 后端网关：在 `app/gateway.go` 与 `app/server.go` 中通过 `GetCanonicalBaseURL(c)` 自动捕获 `X-Forwarded-Proto`、`X-Forwarded-Host` 与 `c.Request.Host`；
  - 自动重写：当客户端拉取 `mihomo.yaml` 时，服务端自动将 2298 行完整规则模板中的 `ProviderALL` 直链动态重写为当前可访问的对应组 `all.yaml` 地址，确保客户端瞬间秒拉 Provider 绝不报 Host 错误。

### 2. 模块结构与命名空间
- 根模块声明：`module github.com/Wenaixi/submatrix`
- 内部子包统一路径：
  - `github.com/Wenaixi/submatrix/config`
  - `github.com/Wenaixi/submatrix/check`
  - `github.com/Wenaixi/submatrix/save`
  - `github.com/Wenaixi/submatrix/app`
  - `github.com/Wenaixi/submatrix/webui`
  - `github.com/Wenaixi/submatrix/utils`

### 3. Docker 构建与部署
- 编译镜像自带 `ENV GOPROXY=https://goproxy.cn,direct`，保障国内网络环境下秒级无损下载 Go 依赖；
- 容器命名：`submatrix-test`，端口：`8199:8199`，持久化挂载宿主机 `output/` 与 `config/` 目录。

## 4. 按组切分与无头 CLI（2026-11-07）

### 组功能现状与决策
- 早期提交 0343058 曾实现「按组独立流水线」（ExecuteGroupProxies + SaveGroupConfig 调用链），
  同日的 f2109d6 以 sinspired 为基座重构时整段删除，`SaveGroupConfig` 成为零调用孤儿函数。
- 已恢复的形态：**全局检测一次 + 按组切分落盘**。切分数据源必须是 `historyNodes`
  （保留完整 sub_url/sub_tag），`results` 在 `check.CleanupMetadata()` 已被剥离归属字段。
- `SaveGroupConfig` 依赖 check.Result；`SplitResultsByGroupFromPool` 直接吃 map 池，
  两者复用 `writeGroupYAML` 落盘（groups/<name>/all.yaml + 按 rule-preset 融合 mihomo.yaml）。

### 命名修复（核心三处）
- `updateProxyName`（check/check.go）else 分支不再无条件拼接原始名，
  未知地区统一 `Rename("","")` → 占位旗 + 序号，杜绝 🏴☠_1D🔴... 滚雪球。
- `config/group.go` 新增 `MatchesNode`：按 sub_tag/sub_url 判定节点归属组。
- 诊断结论：`append-original-name` / `tag-ip-type` / `node-prefix` 在代码里无消费点（上游行为）；
  `enhanced-tag` 默认开，但当前 config.yaml 缺该键（示例配置有，值为 true）。

> 注：第 4 节顶部「按组切分」的形态已被第 5 节（按组独立检测）取代，
> 保留在此仅为历史演进记录。当前实现以第 5 节为准。

### CLI subctl（cmd/subctl/）
- 命令：`validate` / `get <路径>` / `set <路径> <值>` / `groups list|toggle` / `presets`。
- 路径语法：点号 + 切片下标，如 `subctl get groups.0.name`；
  `set` 支持 bool/int/string/逗号分隔 []string/YAML 片段。
- 依赖：新增 `github.com/urfave/cli/v2`（v2.27.5）。
- 用途：容器/服务器/无浏览器环境下精确读写配置，替代 WebUI 操作。

### Docker 构建坑（2026-11-07 实测，7 次失败总结）
- `daemon.json` 的 `proxies` 段通过 **build-arg**（非 ENV）注入构建容器，
  优先级高于 Dockerfile 的 ENV 清空；容器内 127.0.0.1 是容器自己，代理必连不上。
  解法：`docker build --build-arg HTTP_PROXY= --build-arg HTTPS_PROXY= --build-arg http_proxy= --build-arg https_proxy= --build-arg ALL_PROXY= --build-arg all_proxy= `
- `go.mod` 要求 go 1.27，本地缓存基础镜像只有 golang:1.24 → 必须 `ENV GOTOOLCHAIN=auto`
  （且改 Dockerfile 全程留意别误删此行）。
- apt 换源：`sed -i s|deb.debian.org|mirrors.aliyun.com|g /etc/apt/sources.list.d/debian.sources`，
  musl-dev 在 bookworm 无候选，不要装。
- 容器 API 健康检查必须 `curl --noproxy "*"`：本机系统代理（Clash 10801）会把
  回环请求也代理掉，产生假 502。
- 新镜像验证三件套：容器日志「组订阅已落盘」行 + `output/groups/*/all.yaml` 时间戳 + 节点名抽查。

## 5. 按组独立检测 + priority 串行（2026-11-07 完成）

### 架构
- `app.checkProxies` 组循环：ResolveAllGroups → priority 排序 → 逐个 `check.CheckGroup` → `save.SaveGroup`
- `check.CheckGroup(grp)` 用 `proxy.FetchGroupProxies` 拉组 URLs（不再走全局 GetProxies）
- `save.SaveGroup(grp, results, historyPool)` 落盘 `groups/<name>/{all,mihomo,history}.yaml`
- 相对路径 URL（`/group/x/all.yaml`）→ `expandGroupRelativeURL` 拼接 `基准地址 + token`；基准地址优先 `public-url`，为空则回退 `http://127.0.0.1:<listen-port>`（服务端自拉自身产物）
- 组内跨 URL 凭证指纹去重（GenerateProxyKey）；同 IP 不同账号保留

### 已删除
- 全局产物体系（output/all.yaml、sub/*、base64.txt 保存 + 路由 + GetProxies 的 last/history 回灌）
- `check.Check()`（被 CheckGroup 取代）、`SplitResultsByGroup*`、`ConfigSaver/SaveConfig/getSaverFunc`
- `use-last-result/use-history-result` 失去功能（字段保留标记 deprecated）

### 新能力
- WebUI 组卡片拖拽排序（原生 HTML5 DnD，drop 重写 priority）
- 组名白名单校验 `[A-Za-z0-9_-]`（saveGroupsHandler，防路径穿越）
- subctl `groups list` 显示优先级，`set groups.N.priority N` 可改

### 配置要求
- `public-url` 可留空：浏览器下载订阅时网关按请求域名自动识别；后台组间引用回退 `127.0.0.1:<listen-port>`。显式填本机地址仍被拒绝（防误配回环）
- `min-speed` 阈值直接影响可用节点数（free-a 当前 4 个节点，因 min-speed=1 太严）
- 当前实测：`public-url = https://sub-s.wenxi.dev`（Cloudflare Tunnel 公网入口）；该值是可选覆盖项，不是必填

## 6. 过滤双轨制 + 126 模板 + 设置界面（2026-11-07 完成）

### 过滤双轨制（不检测但保留）
- `FetchGroupProxies`（proxy/group_fetch.go）不再丢弃被过滤节点：
  `MatchesProtocol` 命中的节点打 `skipped: true` 标记保留
- `distributeJobs`（check/check.go）遇 `skipped` 直接放行（不测活不测速），与免检直通同路径
- `SaveGroup`（save/save.go）落盘双轨：
  - `all.yaml`：已检测节点（客户端直用）
  - `all-raw.yaml`：全量原始（含 skipped，取消过滤即恢复）
  - `mihomo.yaml`：融合规则（只含已检测）
  - `history.yaml`：历史评分池
- `filter-protocols` 置空 = 全部节点检测 + 落盘

### 126 组最详模板
- `assets/Mihomo-Rules-126.yaml`：由旧 output/mihomo.yaml 静态化，5 处 `{{ProviderURL}}` 占位符
- `pro_full` 默认指向它；`groupProviderURL`（save/save.go）落盘时替换为组产物公网直链
- 现有 25 个 rule-providers：自家 5 个 Provider（组产物）+ blackmatrix7 18 个 + AdRules 去广告 + Privacy 隐私
- rules 首两条 `RULE-SET,AdRules,REJECT` / `RULE-SET,Privacy,REJECT`
- 模板备份：/tmp/Mihomo-Rules-126.yaml.bak

### 设置界面（WebUI）
- ConfigView 重构：常用设置表单（4 区 16 项）+ 进阶 YAML 折叠编辑器
- 表单项读写 YAML 文本（行级精确替换），单一数据源；`min-speed` 标注 KB/s 单位
- 导航 Tab「系统设置」独立
- 每个常用参数带 `InfoTooltip`（`text` 一句说明 + 可选 `hint` 一句建议），不再用常驻小字
- **检测调度用控件而非表达式**（2026-11-21）：`ConfigView.parseSchedule` / `toCron`
  把 `cron-expression` 与 `check-interval` 合成一套 UI——每天 / 每周某天 / 每月某号 /
  固定间隔 / 自定义表达式。时刻类写 cron（清空间隔），间隔类清空 cron 只写间隔。
  只认单一时刻的 5 字段表达式（`0 2 * * *` 形态）才还原成控件，其余（含 `*/2`、带秒 6 字段）
  一律落到「自定义表达式」原样保留，绝不丢用户写过的内容。
- 间隔下限 60 分钟是服务端硬约束（`app/app.go` 的 interval 计算 `<=60 → 60`），
  控件直接标明，避免允许填 15 却静默变 60。
- **自定义模式只换视图、不写 YAML**：切到「自定义表达式」时若立即写回，
  此刻 `expr` 还是空串，会把已配好的 cron 清成 `""`。因此该按钮只设 `pinnedMode`。
  同理，`pinnedMode` 用于压住 YAML 反推（同一串 cron 既可能是「每天」也可能是「自定义」），
  重载配置时才清空。
- **`speed-test-url` 留空会关闭所有组的测速**（`config/group.go:162` 的
  `CheckSpeed = global.SpeedTestURL != ""`）。因此启动迁移 `ensureSpeedTestURL`
  会在配置里**完全没有该键或键存在但值为空**时补 `random`（内置 69 条测速地址里随机挑），
  启动即落盘，页面打开就是已保存状态，不需要用户手动确认。
  用户显式写成 `''` 或具体地址都视为有意选择，不覆盖。`config.yaml.example` 的默认值
  同样是 `random`。
- `writeYamlValue` 追加缺失的键时要跟随文件既有行尾（CRLF 文件补 `\r`），
  否则一行 LF 混进 CRLF 文件。
- **敏感值脱敏与还原必须成对**（2026-11-21）：`getConfig` 用 `redactConfigSecrets` 把
  10 个敏感键（`sensitiveConfigKeys`，含 api-key/github-token/各类密码）替换为
  `***REDACTED***` 再下发；前端保存时原样带回整份文本，`updateConfig` 必须先调用
  `restoreRedactedSecrets` 把占位符换回磁盘真实值，再做 YAML 解析与写盘。
  漏掉这一步的后果是保存直接 400（`***REDACTED***` 不是合法标量），
  即使用户只改了监听端口也存不进去。回归见 `app/redact_test.go`。

### 检测调度（后端）
- `app/app.go` 的 cron 解析器用 `SecondOptional`，与 `app/sub_info.go` 的 `nextCronTime` 对齐，
  5 字段与 6 字段都能调度。
- 「下次检测时间」统一走 `App.nextRunTime(now)` 按当前时刻重算，不用 `cron.Entry.Next`
  （那个值在检测跑超一个周期时已经过去，会把「过去」报成「下次」）。

### 内置 Sub-Store（2026-11-21 定位与修复）
- **是什么**：订阅格式转换器，能力是「把同一批节点转成别的客户端格式」——
  `?target=sing-box / Surge / V2Ray / URI / ShadowRocket / QX`（见 `docs-site/docs/Subscriptions.md`）。
  本项目自身只产出 `mihomo.yaml`（Clash 带分流规则），所以只有 Clash 客户端时**不需要它**；
  要在 sing-box/Surge/手机 Shadowrocket 上订阅同一批节点才用得上。
- **是内置的**：`assets/assets.go` 用 `go:embed` 打包 `sub-store.min.js`，
  由 `substore/loon_engine.go` 的 JS 引擎执行，HTTP 服务是主程序自己起的
  （`substore/loon_server.go` 的 `http.Server`）。不需要 Node 或额外容器。
- **为什么占独立端口**：`substore/sub_run.go` 有硬检查——端口与 `listen-port` 相同时
  直接禁用。默认 `:8299`，绑 `127.0.0.1` 只对本机开放，**8299 不对外暴露**。
- **面板挂在主程序根路径上，不挂 `/sub-store/` 子路径**（2026-11-22 定稿）：
  面板前端是 Vue Router 的 web history 且**不设 base**（`history: ce()` 无参数、
  `routes` 从 `"/"` 开始），内部跳转全是 `push("/subs")`、`push("/settings/more")`
  这类根绝对路径；`index.html` 写死 `src="/index.js"`，chunk 里写死
  `"/images/clash_color.png"`。挂子路径时地址栏变成 `/sub-store/subs`，
  路由匹配不到任何页面直接 404，且这些路径藏在压缩过的 JS 字符串里，
  改写文本每次升级都会失配。因此：
  - **面板页面与静态资源由 `app/gateway.go` 的 `RegisterSubStorePanelRoutes` 提供**，
    走 gin 的 `NoRoute` 兜底（主程序路由先注册，天然优先，`/admin`、`/api`、
    `/group`、`/more` 等一个都不受影响）。
  - **接口仍走 `/sub-store/<随机串>/api/...`**，由 `RegisterSubStoreProxy`
    反代到 `127.0.0.1:8299`。`SUB_STORE_FRONTEND_BACKEND_PATH` 注入时必须带
    `/sub-store` 前缀（`substore/loon_server.go`），否则前端拼出的接口地址会打到
    8199 根路径而 404。
  - **面板入口是 `/subs`**，不是 `/sub-store/`。
  - **`sw.js` / `registerSW.js` / `workbox-*` 返回空 JS 而不是 404**：面板的 service worker
    作用域写死 `scope:"/"`，会接管整个 8199 origin（含 `/admin`、`/api`），
    把它自己的缓存策略加到主控台头上，必须阻止注册。但**不能返回 404**——
    浏览器会因 MIME 类型不符报错并中断后续脚本加载，面板 `#app` 一直空白。
    给一个内容为空的合法 JS，注册静默失败、页面照常渲染。
  - **面板必须下发放宽的 CSP**（2026-11-22 实测定位）：主程序全站中间件下发
    `script-src 'self'`，而面板的 Vue 运行时用 `new Function` 编译模板，
    会被严格 CSP 静默阻止，表现为 `#app` 空白、控制台只有一条
    `EvalError: ... violates ... 'unsafe-eval'`。`servePanelFile` 为面板单独下发
    `script-src 'self' 'unsafe-eval'`、`img-src ... data: blob:`、`font-src 'self' data:`
    的 CSP；**主控台 `/admin`、`/api` 仍走全站严格 CSP**，防护不降级。
  - **约束**：面板与主控台共用同一 origin 的根路径。现在两者路径集合不相交，
    但主程序以后新增根路径时若与面板路由重名，主程序会赢、面板那个页面变 404。
- **`/sub-store/` 是反代不是功能页**：`app/gateway.go` 的 `RegisterSubStoreProxy`
  把 `/sub-store/*` 转发到 `127.0.0.1:<sub-store-port>`，转发前剥掉 `/sub-store`
  前缀——Sub-Store 后端按 `backendPath`（`/<随机串>/api/...`）匹配，
  原样转发会被当成 SPA 路由返回 `index.html`，面板能打开但所有接口拿不到数据。
- **面板鉴权用专用 Cookie，不复用主 API 中间件**（2026-11-22）：
  Sub-Store 面板发出的 XHR 是裸请求，不带 `token` / `X-API-Key` / `Bearer`，
  沿用 `UnifiedAuthMiddleware` 会把每个接口拦成 401。现在 `/sub-store` 组挂
  `SubStoreAuthMiddleware`：首次通过带 `?token=` 的链接进入时种下
  `Path=/sub-store`、`HttpOnly`、`SameSite=Lax` 的 Cookie，后续请求靠它过闸。
  Cookie 值是 `sha256("sub-store-panel|" + apiKey)` 的前 16 字节十六进制，
  **不下发明文 key**；轮换 `api-key` 后旧 Cookie 立刻失效，不会变成长期后门。
  回归见 `app/gateway_test.go` 的 `TestSubStoreAuthCookieLifecycle`。
  `/subs` 页面上带 `?token=` 进入时，`RegisterSubStorePanelRoutes` 会顺带种 Cookie。
- **反代目标必须请求时现算**（本次修复的缺陷）：原先在 `initHTTPServer` 里拼好
  `http://127.0.0.1:+port` 就固化进 `ReverseProxy`。若启动时配置还没写 `sub-store-port`，
  拼出的地址是 `http://127.0.0.1:` → 实际拨到 80 端口 → 502（日志
  `http: proxy error: dial tcp 127.0.0.1:80: connect: connection refused`），
  且配置热重载改了端口也不会生效。现在 handler 内每次请求重新解析端口，
  未启用时返回 503 并给出明确提示。回归见 `app/gateway_test.go` 的两个 Sub-Store 用例。
- **配置默认值**：`OriginDefaultConfig.SubStorePort = ":8299"`（默认启用）；
  现网 `config.yaml` 也写了 `sub-store-port: ":8299"`。留空即禁用。
- **`sub-store-path` 必须在配置里固定**（2026-11-22）：留空时 substore 层每次启动
  随机生成路径且**不回写配置**，重启后之前发出去的订阅链接全部失效。
  `app/config_migrate.go` 的 `ensureSubStorePath` 在 Sub-Store 已启用但路径留空时
  写入一条固定值，跨重启稳定。
- **WebUI 入口必须带参数**（2026-11-22 定稿）：侧栏「Sub-Store 转换」链接指向
  `/subs?api=/sub-store<sub-store-path>&token=<api-key>`。`api` 参数是面板要求的
  后端路径（必须含 `/sub-store` 前缀），`token` 用于首次种 Cookie。
  前端从 `/api/status` 的 `subStorePort` / `subStorePath` 取值拼装，
  见 `frontend/src/App.tsx`。

### 命名格式
- 当前 `🇺🇸US_1|30KB/s|免费A`（no enhanced-tag，config 缺 `enhanced-tag: true`）
- 若要恢复 CF 角标（HK² 等）：config.yaml 加 `enhanced-tag: true` 即可

## 7. 前端产物陷阱与登录凭证断链（2026-11-14 修复）

### 前端产物必须重建才生效（最易踩）
- `webui/embed.go` 用 `//go:embed static/*` 把 `webui/static/dist/` 打进 Go 二进制，
  而 `Dockerfile` 只跑 `go build`，**不构建前端**。
- 后果：只改 `frontend/src/` 而不 `cd frontend && npm run build`，容器里跑的永远是旧产物。
  本次两个 bug（登录二次输入、订阅页四条全局直链）都源于 11-08 的旧产物与源码脱节。
- 必做顺序：改源码 → `npm run build`（产物落到 `webui/static/dist/`）→ 重建 Go / Docker 镜像。
- 本机无 zig、无 gcc，无法 `go build`（CGO 依赖 quickjs）；验证只能走 Docker 构建。

### 登录凭证两套命名（曾导致登录后二次弹窗）
- 登录页 `login.js` 写 `scp_api_key`（sessionStorage + localStorage + cookie）；
  React `client.ts` 原只读 `submatrix_api_key` / `apiKey`，两套永不交汇。
- 修法：`getApiKey()` 读取链补上 `scp_api_key`（localStorage 与 sessionStorage），
  `setApiKey()` 归一化回写三个键。
- 附带断链：`apiRequest` 曾无条件下发空 `X-API-Key`，使服务端 `authMiddleware`
  判定「header 已提供」而跳过 cookie 兜底分支。现改为 token 非空才下发 header 与 `?token=`。

### 已删除的全局产物路由（勿再在 UI 暴露）
- `/mihomo.yaml`、`/base64.txt`、`/all.yaml`、`/history.yaml` 四条均为旧全局架构遗留，
  实测全部 404。按组架构只提供 `/group/<组名>/{all,all-raw,mihomo,history}.yaml`。
- `save` 包内无任何 base64 生成代码，`/group/<组名>/base64.txt` 同样恒 404，
  `GroupsView` 的「复制通用订阅 (Base64)」按钮已移除。

### 死代码备忘（2026-11-26 部分清理）
- `App.tsx` 的 `if (gRes.apiKey) setKey(...)`：后端 `getGroupsHandler` 从不返回该字段（未清理）。
- **旧版静态脚本已全部删除**（2026-11-26，commit `095be2f`）：`admin.js`、`analysis.js`、
  `config-form.js`、`cfg-quickpreview.js`、`icons.js`、`reg-sw.js`、`sw.js`、
  `libs/codemirror.bundle.js`、`libs/yaml.bundle.js`。
  同时删除 `admin-cfg-form.css`、`analysis.css`（commit `39b17dd`），
  以及孤儿包 `utils/script/` 与 `webui/{codemirror,yaml}-build/`（commit `1d98ea4`）。
  三者合计使二进制体积由 130,774,016 降至 127,757,312 字节（-2.88 MB / -2.31%）。
  如需恢复任一分包，从上述提交的父提交取回即可。
- **`webui/static/js/` 当前只有两个文件**（`login.js` 与 `share.js`）。
  此处原写「只剩 `login.js`」，2026-12-04 核实为错误记载：`share.js` 仍被
  `share.html` 加载（加密分享页的验证框与复制链接逻辑）。两者都是「未认证页面
  用独立小脚本」的分层结果，不是遗漏（见 29.2）。
- **`admin.css` 必须保留**：`share.html:11` 仍以 `?v20260324` 引用它渲染分享页，
  它不是死文件。

### .gitignore 的 dist/ 规则曾误伤内嵌产物（2026-11-14 修正）
- 规则 `dist/` 会匹配**任意层级**的 `dist` 目录，包括 `webui/static/dist/`；
  原先只靠第 71 行注释声明「刻意不忽略」，注释不是规则，不生效。
- 已补 `!webui/static/dist/` 否定规则。验证方式：`git check-ignore -v <路径>`，
  对象为 `webui/static/dist/app.js` 时应无输出，而 `frontend/dist/test.js` 仍被忽略。
- 已跟踪文件不受忽略规则影响，但合并冲突后文件状态会变复杂，`git add` 可能被挡，
  需要 `git add -f`。

### 容器重建必查代理变量（2026-11-14 再次踩坑）
- Docker Desktop 的 `daemon.json` 会把 `proxies` 段注入**每一个新容器**，
  导致容器内出现 `HTTP_PROXY=http://127.0.0.1:10801`。
- 容器内的 127.0.0.1 是容器自己，该代理端口不存在，**检测流量全部 connection refused**。
- 本次实测后果：15186 个节点在 3 分 38 秒内全军覆没，可用节点 0。
- 重建容器命令必须带齐 `-e HTTP_PROXY= -e HTTPS_PROXY= -e http_proxy= -e https_proxy= -e ALL_PROXY= -e all_proxy=`，
  之后用 `docker inspect <容器> --format '{{range .Config.Env}}{{println .}}{{end}}' | Select-String PROXY` 复核。

## 8. 分支模型（2026-11-14 生效）

- **`master`**：稳定可发布分支，CI（`.github/workflows/docker.yml`）只在此分支推送时自动构建镜像。
- **`dev`**：日常开发分支，功能完成后合入 master。
- 已删除的 `main` 分支：曾有 77 个提交与 master 的 41 个旧提交分叉，11-04 后 master 停止更新，
  全部工作都在 main 上。11-14 将 main 内容接管为 master 并强推，旧 master 的提交已丢弃
  （其中 `check/group_check_test.go` 引用的三个函数在 main 上已不存在，属过时死测试）。
- 本地 `master` 的 upstream 需手动指向 `origin/master`（重命名后会残留 `origin/main` 的追踪，用
  `git branch --unset-upstream` 后重新 `-u`）。

## 9. CRLF 配置读取陷阱（2026-11-14 修复）

- 配置文件 `config/config.yaml` 在 Windows 下是 **CRLF 行尾**（`config.yaml.example` 经 go:embed 生成时同样）。
- 前端 `ConfigView` 的 `readYamlValue` 原用 `(.*)$` 匹配：JS 正则的 `.` 不匹配 `\r`，
  `$` 无法在行尾成立，**整行匹配失败并返回空串**。
- 后果不是单项失效，而是**设置页所有输入框都为空、所有开关都显示「已关闭」**，
  而 config.yaml 里的真实值一直在生效 —— 表现为「WebUI 显示已关闭却仍能访问」。
- 修复：正则改 `(.*?)\s*\r?$`；`writeYamlValue` 改写行时保留原 `\r`，避免 CRLF 文件局部变 LF。
- 回归验证：用真实配置内容跑 10 项断言，全部应读到正确值。
- 相关事实：`enable-web-ui` 默认值本就是 `true`（`config.yaml.example:204`），
  配置热重载由 `app/config.go` 的 fsnotify 实现，二者无需改动。

## 10. 拉取代理与检测代理分离 + 统一 UA（2026-11-14）

### 两个代理字段语义不同，勿混用
- `proxy`（yaml `proxy`）：**检测代理**，只作用于该组节点的测活与测速
  （消费点 `check/check.go` 的 `pc.grp.Proxy` → `mapping["group_proxy"]`）。
- `fetch-proxy`（yaml `fetch-proxy`）：**拉取代理**，只作用于从订阅源下载节点列表
  （消费点 `proxy/group_fetch.go` 的 `FetchSubsDataWithProxy(fetchURL, grp.FetchProxy)`）。
- 未配 `fetch-proxy` 时回退全局 `system-proxy`；配了则**只用它**，
  不再混入 ghproxy 改写与直连策略（避免「配了代理却仍从直连拉」的误判）。

### 订阅站的 UA 白名单陷阱
- 实测某订阅站（sub-yes.small1999.sbs）：`clash-verge/v1.6.0` 返回 40 个真实节点，
  `Clash/v1.18.0` 返回 `proxies: []` 空壳，`Mihomo` 返回无 proxies 段，curl 默认 UA 直接 403。
- 空壳响应**不会报错**，程序会以为拉取成功但拿到 0 节点——比 403 更隐蔽。
- 现已将 UA 池统一为 `clash-verge/v1.6.0`（`proxy/fetch.go` 的 `uaList`），
  GitHub 域名仍走浏览器 UA 分支。
- `fetchOnce` 的 UA 兜底由 `len(ua) <= 1` 改为空值判断，避免误替换短 UA。

### 容器内访问宿主机代理
- 必须写 `http://host.docker.internal:10801`，**不能用 `127.0.0.1:10801`**（那是容器自己）。
- 已验证：容器内经该地址拉取同一订阅成功返回 40114 字节。
- **`--add-host` 里写死的宿主机 IP 会随网络切换而失效（2026-11-15 实测踩坑）**：
  此前记录的是 `192.168.2.13`，换网络后宿主 WLAN IP 变成 `192.168.1.141`，
  容器内所有组级 `fetch_proxy` 全部 `i/o timeout`，表现为「4 个组拉取全失败、
  只有走公网域名的组正常」。重建容器前先用
  `powershell -NoProfile -Command "Get-NetIPAddress -AddressFamily IPv4 | Where-Object {$_.IPAddress -like '192.168.*'} | Select -ExpandProperty IPAddress"`
  确认当前 IP，再写 `--add-host "host.docker.internal:<当前IP>"`。
- 容器内测端口用 `nc -z host.docker.internal 10801`；**容器没有 curl，也没有 bash 的 `/dev/tcp`**，
  用 `sh -c 'echo > /dev/tcp/...'` 会得到 `nonexistent directory` 的假阴性。

### 无自定义 DNS 时不要重建 mihomo 解析器（2026-11-15 实测，重要）
- `SetupMihomoDNS` 在配置里没有 `nameserver` 时，曾经加过「用 `dns.NewResolver(cfg)`
  重建兜底解析器」的分支。该分支**实测把检测打到全线 0 可用**：
  hneko 与 mtf 两组 0 可用，且日志显示「开始检测节点」到「可用节点 0」
  发生在同一秒内——检测根本没有发起连接就全判失败。
- 根因：mihomo 的 `dns` 包在 `init()` 里构造了一个带 `systemClient` 的
  `resolver.SystemResolver`（见 `mihomo/dns/system.go`），那才是系统 DNS 的正确实现。
  用 `dns.NewResolver()` 覆盖它会替换掉这个实现，在受限网络下（容器只放通特定 DNS）
  导致所有解析秒级失败。
- 正确认知：`cleanupMihomo` 只把 `DefaultResolver` 置 nil，`SystemResolver`
  由 mihomo 的 `init()` 保证非 nil；`resolver` 各 `Lookup*`/`Resolve*` 入口在
  `DefaultResolver` 为 nil 时会自动回退到 `SystemResolver`。
  因此无自定义 DNS 时**不需要任何重建动作**，直接 return 即可。
- 识别特征：某组「节点全部 0 可用」+「检测耗时不到 1 秒」= DNS 解析全线失败，
  优先查解析器状态，不要先去查节点本身。

### 容器 DNS 必须显式指定，否则 ECH 节点全部失败（2026-11-14）
- Docker Desktop 默认注入 `192.168.65.7` 作为容器 DNS，该解析器**不返回 HTTPS(type 65) 记录**。
- 后果：节点带 `ech-opts: { enable: true, query-server-name: cloudflare-ech.com }` 时，
  Mihomo 报 `resolve ECH config error: no ECH config found in DNS records`，测活全部失败。
- 实测对比：宿主与公共 DNS（223.5.5.5 / 1.1.1.1 / 8.8.8.8）均返回 1 条 ECH 记录，容器旧 DNS 返回 0 条。
- 修复：重建容器时加 `--dns 223.5.5.5 --dns 119.29.29.29`。
- 排查手法：开 `-e LOG_LEVEL=debug` 后，`check/platform/google.go` 的 `slog.Debug(err.Error())`
  会打印真实失败原因；`checkAlive` 里那条 `slog.Debug("测活出错", "error", err)` 因
  `CheckAliveWithFallback` 吞掉错误而恒为 `<nil>`，**不要被它误导**。

### 测活失败的其他已知成因（按出现频率）
- `dns resolve failed: couldn't find ip`：IPv6 节点但配置 `ipv6=false`
- `failed to dial WebSocket: EOF`：节点自身已失效
- `REALITY authentication failed`：REALITY 节点凭证或时间不同步

### 配置热重载在容器内不可靠（2026-11-14 实测）
- `app/config.go` 用 fsnotify 监听 `config.yaml`，本机直接跑二进制时可靠。
- 但 Docker Desktop + Windows 挂载目录下，宿主机的文件事件**不一定传进 Linux 容器**，
  改完宿主机文件后容器可能仍用旧配置。
- 实测：把 `enabled: true` 改成 `false` 后触发检测，容器仍执行了已禁用的组。
- 结论：改宿主机 `config.yaml` 后需 `docker restart submatrix-test`；
  通过 WebUI「保存配置」走 `/api/config` 时后端主动写文件并重载，无需重启。
- **重载语义已收紧（2026-11-15）**：检测进行中收到的配置变更不再立即应用，
  而是记 `pendingReload`，等本轮检测彻底结束（含 `releaseMemory` 的内存回收）
  后由 `applyPendingReload` 统一应用。原因是 `loadConfig` 用
  `*config.GlobalConfig = newConfig` 做逐字段整结构覆盖且无锁，
  检测中途重载会让正在跑的那轮读到「一半新一半旧」的配置。
  排查时若发现「改完配置要等一轮检测结束才生效」，这是设计行为，不是故障。

## 11. 测速地址为空导致节点全灭（2026-11-14 修复）

### 症状与定位
- 症状：`check-speed: true` 的组可用节点恒为 0，`check-speed: false` 的组却有一批可用。
- 对照实验（同一组、同一批节点、同一镜像，只改一个开关）：
  `check-speed: false` → 15 可用；`true` → 0 可用。
- 日志关键行：`随机选择的测速URL  url=""` —— 测速 URL 是空字符串。

### 根因
- `config.yaml.example` 明确写着「speed-test-url 留空关闭测速」，
  但 `CheckSpeed` 没有实现该语义：空值时仍 `http.NewRequestWithContext(ctx, "GET", "", nil)`，
  `""` 不报错，请求发出后必然失败 → 节点判 `speed_fail` → 丢弃。注释与实现不符。
- 叠加因素：`fastSpeedTestURLs`（由测试聚合生成）可能为空数组，
  导致 `init()` 里 `testURLs` 保持 nil，`random` 语义也失效。

### 三层修复（`fix/alive-check`，commit dae862b）
1. `CheckSpeed` 入口：URL 为空直接返回 `(0,0,nil)`，不再发空请求。
2. `speed.go` 的 `init()`：`fastSpeedTestURLs` 为空时回退到静态 `SpeedTestURLs`（69 条）。
3. `ResolveGroup`：`SpeedTestURL` 为空时**强制** `CheckSpeed = false`，
   放在所有组级覆盖之后 —— 即使前端把开关点开也会被兜住，`min-speed>0` 时同样安全。

### 附带修复：测试会污染生产代码
- `TestAggregateSpeedResults` 直接写 `check/platform/speed_var.go`。
  网络受限时聚合结果为空，会把 24 条精选 URL 覆盖成空数组（该文件头写着 DO NOT EDIT，
  但测试自己在 EDIT 它）。
- 已加三道保护：`GENERATE_SPEED_URLS=1` 环境变量门控、聚合结果不足现有列表一半时拒绝覆盖、
  写临时文件后原子 rename（避免中断留下半截文件导致包编译失败）。
- 验证方式：`md5sum check/platform/speed_var.go` 跑测试前后应一致。

### 端到端验证结果
- hneko 组（`check-speed: true` + 空 `speed-test-url`）：修复前 0 可用 → 修复后 **6 可用**
  （2 vless + 4 hysteria2），日志 `enable-speedtest=false` 证明配置降级生效。
- mtf 组（`check-speed: false`）：15 可用。

## 12. 热重载：双保险 + 模板嵌入兜底（2026-11-14）

### 症状与根因
- 症状：容器内改 `config.yaml` 后完全无反应，等 2 分钟零日志。
- 根因：`initConfigWatcher` 把「inotify 初始化成功」当成「inotify 会收到事件」。
  Docker Desktop 的 bind mount 不把宿主机文件事件传进容器内核，事件永不到达；
  而轮询兜底只在 inotify **初始化失败**时才启动，于是两条路径同时哑火。

### 修复（commit f9e8664）
- **轮询无条件启动**：先起 `pollConfigFile` goroutine，再尝试 inotify，后者失败只记日志。
- **统一去重**：新增 `tryReloadByModTime()`，inotify 事件与轮询 tick 共用
  `configModMu` + `lastConfigMod`，只有 mtime 真正前进才触发 `onConfigChange`。
- 轮询间隔 5s → **3s**（容器内这是唯一响应路径）。
- `App` 结构体新增 `lastConfigMod time.Time` / `configModMu sync.Mutex`。

### 模板加载的三层兜底（save/save.go）
查找顺序：`output/<名>` → `assets/<名>` → **`go:embed` 内嵌副本** → HTTP 自拉。
- 容器镜像**不含 `assets/` 目录**，此前嵌入的 `EmbeddedOverrideYamlACL4SSR` 等变量
  从未被使用，读到失败就回退 HTTP 自拉（容器内回环，大概率失败）。
- 新增 `embeddedTemplate(filename)` 按文件名返回内嵌模板。

### 模板合并失败不再静默（save/save.go）
- 原实现 `err != nil` 时什么都不做：不写 `mihomo.yaml`、不打日志、不降级，
  用户只能看到文件消失而无任何线索。
- 改为 `err != nil` 与模板为空两种情况都 `slog.Warn` + 降级保存纯节点列表。

### 验证结果（hotreload2 镜像，全新空 output 目录）
| 验证项 | 结果 |
|---|---|
| 容器内配置热重载 | 1 秒内触发 |
| 连续两次改动（间隔 0.3s） | 只触发 1 次（去重生效） |
| 空目录下模板加载 | `mihomo.yaml` 正常生成 15266 字节 / 31 providers |
| 改 output/ 模板策略组名 | 产物中 17 处同步更新 |

### 规则模板热重载天然支持
`fetchLocalOrAssetTemplate` 每次调用都 `os.ReadFile`，无任何缓存。
改 `output/` 里任一模板，下次检测自动用新版，无需重启。

## 13. 全量检测配置基线（2026-12-05 实测 324 可用）

### 容器启动参数（缺一不可）
```powershell
docker run -d --name submatrix-test --restart unless-stopped -p 8199:8199 `
  --dns 223.5.5.5 --dns 119.29.29.29 `
  --add-host host.docker.internal:host-gateway `
  -e TZ=Asia/Shanghai -e RUNNING_IN_DOCKER=true `
  -e HTTP_PROXY= -e HTTPS_PROXY= -e http_proxy= -e https_proxy= `
  -e ALL_PROXY= -e all_proxy= `
  -v "D:/newC/CCC/fuwuq/artifacts/submatrix/config:/app/config" `
  -v "D:/newC/CCC/fuwuq/artifacts/submatrix/output:/app/output" `
  submatrix:latest
```
- `--dns` 公共解析器：**主因不是 ECH 记录**（那是次要的一层），而是宿主 Clash Verge
  （`verge-mihomo` 占 10801）在做 fake-ip 劫持，把**正常公网域名**解析成
  `127.0.0.1`/`::1`。容器沿用 Docker Desktop 的 `192.168.65.7` 转发宿主 DNS，
  拿到被污染的答案，`check/dialguard.go` 的 `isForbiddenDialTarget` 按「解析到内网」
  拒掉，日志刷 `拒绝检测指向本机/内网的节点`。**防护没写错，是输入脏了。**
  实测同域名：宿主默认 DNS → `127.0.0.1`；`223.5.5.5` / `1.1.1.1` → `66.163.117.65`。
  修复前后同一套检测：252 → **324 可用**（+28.6%），拒绝日志 542 → 60 条；
  未受污染的 hneko(8)、mtf(7) 完全不变，构成对照。
- `--add-host ...:host-gateway`：**一旦指定 `--dns`，Docker Desktop 就不再注入
  `host.docker.internal` 的解析**（实测 `nslookup` 返回 NXDOMAIN），
  四个组的 `fetch-proxy: http://host.docker.internal:10801` 会全线失败。
  用 `host-gateway` 由 Docker 自动填当前网关，替代 2026-11-15 的「写死 WLAN IP」做法——
  那个做法换网络就失效（`192.168.2.13` → `192.168.1.141` 已踩过两次）。
- `-e *PROXY=`：Docker Desktop 会注入 `127.0.0.1:10801`，容器内那是自己，必然 connection refused
- Docker Desktop 的 `~/.docker/config.json` 的 `proxies` 段优先级最高，重建容器前先确认已移除。
  该段同时以 **build-arg** 形式注入构建容器，`docker build` 必须显式传 6 个空 build-arg
  （`HTTP_PROXY= HTTPS_PROXY= http_proxy= https_proxy= ALL_PROXY= all_proxy=`），
  否则 `go mod download` 会去连一个构建沙箱内不存在的代理。

### 五组配置（2026-11-15）
| 组 | URL 数 | 可用 | 说明 |
|---|---|---|---|
| free-a | 19 | 229 | 公网免费源，可用率 1.5% |
| free-b | 5 | 16 | 公网免费源 |
| all-in-one | 2 | 181 | 聚合前两组产物 |
| hneko | 2 | 6 | 付费机场（sub-yes + study 两个域名） |
| mtf | 1 | 16 | 付费机场，可用率 73% |

### 关键配置项
- `check-speed: false`（全部组）：省流量，且规避空 `speed-test-url` 的历史坑
- `fetch-proxy: http://host.docker.internal:10801`（除聚合组）：GitHub raw 与境外订阅源必需
- `rule-preset: acl4ssr`：29 策略组 / 31 providers / 15 KB，与首尔 Debian 部署一致
- `timeout: 20000`：免费节点握手慢，5 秒不够

### Debian 订阅迁移结论
- 首尔 `subs-check` 的 token `d6ac01e7...` **已失效**（403 Forbidden 页面）
- 但其域名 `study.small1999.sbs` 仍可用，用本机有效 token 访问返回完整订阅
- 已把该域名加入 hneko 组，两个域名并行拉取

## 14. 报告地区分布：单组覆盖 → 全组合并去重（2026-11-16 修复）

### 症状
`stats/subs-analysis.yaml` 里的 `global_analysis.geography_distribution` 只显示
最后检测完的那一组。实测 mtf 最后一组跑完时报告只有 `SG 7 / KR 5 / TW 3 / US 3 / JP 1`，
一共 19 个节点——正好是 mtf 单组的量，其余四组的地区完全看不到。

### 根因
- `GenerateAnalysisReport` 是 `ProxyChecker` 的方法，数据源是 `pc.results`，**只有本组**。
- 它写的 `stats/subs-analysis.yaml` 是固定文件名，**每组的报告覆盖前一组**。
- 于是磁盘上最终只剩最后一组的统计。这不是数据计算错误，是覆盖写导致的信息丢失。

### 修法
- 新增进程级全局集合 `globalAliveNodes`（map + mutex + 插入顺序表），
  `ResetGlobalAliveNodes` 在每轮检测开始时清空。
- 每 `CheckGroup` 结束后由 `CollectGroupAliveNodes(results)` 并入，
  去重键用 `utils.GenerateProxyKey`（server + 端口 + 凭据 + SNI/Host 物理指纹）。
- 所有组检测完后 `WriteGlobalAnalysisReport` 用全局去重重写报告。
- 抽出 `applyNodeToStats`，让单组与全局共用同一套解析口径，避免两处正则分叉。

### 去重语义（务必保持）
- 同一物理节点被多个组引用 → 只算一次（free-a/free-b/all-in-one 共享订阅源，重复率约 47%）。
- **同 IP 不同凭据 → 保留为不同节点**。`GenerateProxyKey` 含密码/UUID，
  这是刻意的：不同账号限速/限流量独立，合并会少算真实可用节点。
- 单测 `check/analysis_stats_test.go` 固化了这两条语义。

### 验证手法（下次改统计时照做）
**总和校验**：把地区分布各值相加，必须等于 `alive_count`。
这次 213 = 213 才敢说统计正确；不等就说明有节点重复计入或静默丢失。

### 实测对照
| | 覆盖地区 | 去重可用节点 |
|---|---|---|
| 修复前（只 mtf） | 5 | 19 |
| 修复后（全合并） | 27 | 213（4 组合计 402，去重率 47%）|

## 15. 报告 YAML 手工拼接被引号截断，前端统计全 0（2026-11-16 修复）

### 症状
WebUI「节点质检分析报告」页面所有卡片显示 0：探测节点总数 0、可用节点总数 0、
存活率 0.00%、覆盖 0 个地区、暂无订阅源数据。但顶部的「上次检测时间」是正确的。

### 根因（两层）
1. `stats/subs-analysis.yaml` 里 `error:` 字段用手工拼引号：
   `WriteString("    error: \"") + WriteString(ErrMsg) + WriteString("\"")`。
   而 `ErrMsg` 常是 Go 标准库错误文本，形如 `Get "https://...": EOF`，**自带双引号**。
   YAML 读到内层第二个 `"` 就认为字符串结束，后面内容成为非法结构，**整份文件解析失败**。
2. `getAnalysisReport` 解析失败时走兜底分支，只返回 `{"report": 原文}`，
   没有 `report_data`。前端只认 `report_data`，因此所有卡片空白。

### 关键判据
**「上次检测时间对、其它全 0」= 接口通了但 report_data 缺失**，不是检测失败。
直接 curl `/api/analysis-report` 看有没有 `report_data` 键即可确诊。

### 修法
YAML 里所有用户/系统来源的字符串一律 `strconv.Quote`，不要手工包引号：
- `error:` 字段（`pStat.ErrMsg`、`r.ErrMsg`）
- `url:` 字段——**URL 里的 `#` 在 YAML 中是注释起始符**，
  组间引用常用的 `/group/x/all.yaml#tag` 不 Quote 会被截断。
- 已有的 `buildRemoteSubsYAML` 早就正确用了 `strconv.Quote`，说明正确做法一直清楚，
  只是 `saveDetailedAnalysis` 里漏改。

### 附：sub_url 与 SubStats 的键是两个不相交的集合（2026-11-16 踩坑）
做全组合并报告时曾试图「用节点的 `sub_url` 重建订阅源排行」，实测失败：
```
subAnalysis 键数=24   sortedURLs 键数=24   交集=0
```
- `SubStats` 的键 = **本组拉取过哪些 URL**（聚合组拉的是前组产物地址，
  如 `sub-s.wenxi.dev/group/free-a/all.yaml`）。
- 节点的 `sub_url` = **该节点来自哪个原始订阅源**（如 `raw.githubusercontent.com/...`）。

这是两个完全不同的维度，混用会让所有源掉进 `subs_ranking_bad`。
正确做法：`subs_ranking` 用各组 `GenerateAnalysisReport` 算好的 `subAnalysis`
累积（`mergeSubAnalysis`，同 URL 取较大者）；只有 `global_analysis`
（地区/协议/解锁）才用全局去重节点重建。

**两种统计的语义边界**：
- 地区分布 → 必须去重（同一节点不该在多个地区重复计入）
- 订阅源排行 → 不能去重（每个源要独立评估质量，聚合源的贡献不能被抹掉）

### 地区分布的两个静默错误（2026-11-16 用「和 == Total」校验查出）
在报告里把地区分布各值相加，与 `alive_count` 对比，一次抓出两个问题：

**1. 海盗旗节点静默消失（差 12）**
`🏴‍☠️`（`U+1F3F4 U+200D U+2620`）是**多码点组合 emoji**，机场用它标记
「匿名/未知地区」。`reFlag` 只匹配 `[\x{1F1E6}-\x{1F1FF}]{2}`（两个区域指示符），
海盗旗不在该范围，于是 `Total` 加了但 `Countries` 没加，节点在分布里凭空消失。
修法：无角标也无国旗时显式记入 `Countries["Unknown"]`。

**2. `⁰` 节点被重复计地区（多算）**
`reCFConsistent` 的字符范围是 `[\x{00B9}\x{00B3}-\x{2079}\x{207A}]`，
而 **U+2070（⁰）正好落在 `\x{00B3}-\x{2079}` 之内**，导致带 `⁰` 的节点
（本应只由 `reCFInconsistent` 处理）被两条正则各加一次 Countries。
实测 `🇺🇸US⁰_1|X` 的地区之和为 2，而 Total 为 1。
修法：把范围拆成 `[\x{00B9}\x{00B3}-\x{206F}]|[\x{2071}-\x{2079}]|[\x{207A}]`，
排除 U+2070。

**不变式（已写进单测）**：`sum(geography_distribution) == alive_count`。
改任何统计口径后都必须跑这条校验，它是发现「静默丢节点/重复计数」最便宜的手段。



### 验证手法
改完统计输出后，**不能只看文件内容像不像**（肉眼看着是合法 YAML 也可能解析失败）。
必须真的跑一次 `goccy/go-yaml` 的 `Unmarshal`，或 curl 接口确认返回体含 `report_data`。

## 16. 复合角标导致地区重复计数（2026-11-17 根因定位并修复）

### 症状
每轮检测的日志里都有 `地区统计不一致 total=X countries_sum=X+2 diff=2`，
**稳定为 2**，不是随机竞态。

### 定位过程（「加诊断日志」如何换来根因）
先在 `WriteGlobalAnalysisReport` 里加了一个**只在总和确实不一致时才跑**的
逐节点自检（正常情况零开销，异常时打印每个不合格节点的名字）。一次端到端
检测就直接打出了元凶：
```
单个节点地区计数不对称 name=🇺🇸US¹-US⁰_1|免费A type=http total=1 countries_sum=2
单个节点地区计数不对称 name=🇺🇸US¹-US⁰_2|免费A type=http total=1 countries_sum=2
```

### 根因
机场用**复合标注**表达「主状态 + 附加状态」：`🇺🇸US¹-US⁰` 表示
「CF 一致（¹）、但 IP 不一致（⁰）」。四条角标正则**各自独立匹配**：
`US¹` 命中 `reCFConsistent`、`US⁰` 命中 `reCFInconsistent`，
于是同一个节点给 `Countries` 加了两次。

### 修法
抽出 `classifyByTag(name)`，四类**互斥**只取第一个命中的，按信号强度排序：
`block(⁻¹) > incon(⁰) > consistent(¹⁺) > nonCF(²)`。

### 为什么此前的穷举测试没抓到
测试只用了**单角标**命名（`US⁰`、`SG¹⁺`、`TW²`），从没构造过
`XX¹-XX⁰` 这种**双段复合**格式。教训：解析类测试要覆盖「格式的组合与嵌套」，
不只是单一形态的枚举。

### 当前不变式（两条，都要校验）
- `sum(geography_distribution) == alive_count`
- `sum(protocol_distribution) == alive_count`
两条都过才证明「每个节点恰好被计入一次地区、一次协议」。

## 17. 地区分布支持按组筛选（2026-11-17 新增）

### 需求
地区分布不再固定显示「所有组合并去重」，用户要能选一个组、只看它自己的节点。

### 实现要点
- `globalAliveNode` 增加 `Groups []string`，记录该物理节点被哪些组引用过。
  `CollectGroupAliveNodes(results, groupName)` 在节点已存在时只追加组名、不重复计数。
  这一步是必需的前提：原数据结构只有 `{Name, Type, Speed}`，拿不到组归属。
- `WriteGlobalAnalysisReport` 在累加全局统计的同时，按 `Groups` 为每组各算一份
  `AnalysisStats`，写进报告的新段 `per_group_geography`。
- 前端 `AnalysisView` 顶部下拉：默认「全部组（合并去重）」，可选单个组；
  切换后 4 维指标卡片、世界地图、地区列表、协议分布全部跟着切。

### 口径（关键，勿混淆）
```
各组 alive 之和  >  全局去重后的 alive_count
```
因为同一节点可能被多个组引用（`all-in-one` 聚合 `free-a` + `free-b` 的产物）。
实测：5 组之和 647 vs 全局去重 338，差值 309 正是共享节点。
**这是设计如此**：每个组内部各自去重、组间不去重，才符合「这个组里有什么」的语义。

若哪天发现各组之和等于全局数，反而说明组归属记录失效了，要查 `Groups` 是否没被写进去。

### 校验方式
`per_group_geography` 里每组须满足：
```
sum(该组 geography_distribution) == 该组 alive
sum(该组 protocol_distribution) == 该组 alive
```

## 18. 节点明细页：存活硬删除 / 协议与速度软禁用（2026-11-18 新增）

### 三种状态（这是全项目的统一口径）
| 状态 | 含义 | 是否进 all.yaml | 能否恢复 |
|---|---|---|---|
| `alive` | 测活通过 + 速度达标 + 协议允许 | 是 | — |
| `skipped` | 协议命中 `filter-protocols` | **否** | 改 filter-protocols 后重跑 |
| `slow` | 速度低于 `min-speed` | **否** | 改 min-speed 后重跑 |
| 死亡 | 测活失败 | 否 | **硬删除，永久消失** |

死节点在 `check/check.go` 的 `alive_fail` 分支 `job.Close() + continue` 后
就不存在了——它从不进入 `resultChan`，因此在任何产物、任何接口里都看不到。
这是「存活过滤=硬删除」的实现方式，不是靠后续过滤。

### 产物分层
```
groups/<name>/
  all.yaml         仅 alive（客户端直用；实测 _state 出现 0 次）
  all-raw.yaml     全量（alive+skipped+slow），同样剥离 _state
  nodes-view.json  前端展示载荷，含 state 与 reason，不含任何凭据
```
`_state` / `_state_reason` 是**内部标记**，`stripInternalState` 会在写
all.yaml / all-raw.yaml 前剥离。它们在 share_handler.go 里是**可对外分享**的文件，
不能把内部字段暴露给客户端。

### 状态判定的兼容性（易踩）
`save.go` 判定状态时 `_state` 优先，缺失则**回退看旧的 `skipped: bool`**。
两套标记并存的原因：`_state` 是新增的（带可读原因），`skipped` 是既有字段，
历史产物与部分测试仍只带后者。只认 `_state` 会让这些节点被误判成 alive
（`TestSaveGroupAllSkipped` 就是因此失败的）。

### 接口
`GET /api/nodes-view?group=X`
- 有 group：直读该组 `nodes-view.json`
- 无 group：合并各组 nodes 并汇总 total/alive/skipped/slow
- 组名走 `groupNamePattern` 校验（防路径穿越）

### 验证手法（改这块必做）
1. 临时给某组配 `filter-protocols: [vless]`，跑一次检测，确认：
   - `nodes-view.json` 里 skipped > 0 且每条带原因
   - `alive` 里该协议数量为 0
2. `grep -c "_state" output/groups/*/all.yaml` 必须全为 0
3. 验证完**记得恢复配置并重启容器**（容器内热重载不可靠）

## 19. 统一命名与原始名（2026-11-18 新增）

### 统一命名 `unify-name`
开启后同组节点共用一个基础名，序号由 `RenameDuplicateNodes` 自动追加：
```
MTF 组、MTF 组-1、MTF 组-2 ……
```
基础名优先级：`node-prefix` → `display-name` → 组名。
统一命名时**不再追加 `|sub_tag` 后缀**（否则名字又乱回去）。

### 三条必须记住的实现细节
1. **`RenameDuplicateNodes` 必须作用于主产物**。
   它原先只用在历史池（save.go 的 historyPool 去重处），
   主产物 `proxiesList` 从来没做名称唯一化。统一命名一开，
   同组节点基础名完全相同，不补这一步就会出现一堆无法区分的同名节点。
   位置在 `SuccessLimit` 截取**之前**（否则截取后可能又重名）。
2. **`raw_name` 在重命名之前捕获**。
   `updateProxyName` 开头先把原始 `name` 存进 `raw_name`，
   否则重命名覆盖后就再也拿不到机场原本的命名。
   `raw_name` 已在 `sanitizeProxyForYAML` 的字符串白名单内。
3. **节点明细在「节点分组」页，不在「节点统计」页**。
   每个组卡片下方就地展开（复用 `/api/nodes-view`），
   改完组配置能立刻对比节点变化，不用两页来回跳。

### 命名链路全貌（改名字相关逻辑时照这张图核对）
```
原始名 raw_name（先在 updateProxyName 开头保存）
   ↓
RenameNode 开启时改 name：
   ├─ UnifyName → node-prefix || display-name || 组名
   └─ 否则     → NodePrefix + Rename(国家,角标,增强标签)
   ↓
追加标签：速度 / 平台 / sub_tag（UnifyName 时跳过 sub_tag）/ ISP
   ↓
save 层 RenameDuplicateNodes 补序号
```

## 20. 前端改动必须「vite build → docker build → 重启容器」三步连做（重要）

### 症状
改完前端、`docker build` 了、容器也重启了，但浏览器里看不到新功能。

### 根因（踩过两次）
前端产物 `webui/static/dist/*` 通过 `//go:embed` 烤进二进制，
所以**镜像里的前端 = 构建那一刻磁盘上的 app.js**。
如果先 `docker build` 再 `vite build`，镜像里就是旧版；
如果只 `vite build` 不重建镜像，镜像里也是旧版。

### 正确顺序
```bash
cd frontend && npx vite build
cd .. && docker build -f Dockerfile -t submatrix:xxx .
docker rm -f submatrix-test && docker run ... submatrix:xxx
```

### 排障：确认镜像里到底是哪个版本
```bash
curl -s http://127.0.0.1:8199/static/dist/app.js | grep -c "<新功能的某个中文字串>"
# 返回 1 = 已更新；0 = 镜像里是旧版
```
浏览器端还需 `Network.clearBrowserCache` + `Page.reload(ignoreCache=True)`，
普通 reload 会用缓存的旧 JS。

### 验证时注意
用 `bs4`/JS 检查页面是否含某中文串时，**确认字码正确**。
本会话曾把「看」写成 `0x7709`（那是「眉」），误判功能没生效。
正确：查 0x67e5 / 看 0x770b / 节 0x8282 / 点 0x70b9。

## 21. 免检模式（关闭连通测活）下的 UI 收起规则（2026-11-19）

关闭组的「启用连通测活」后，GroupsView 只显示基础字段（分组名/URL/开关主卡）
和一行说明文字，**以下全部隐藏**：
- 统一命名（UnifyName）
- 增强位置角标（EnhancedTag）
- 节点名前缀（NodePrefix）
- ISP 检测 / 流媒体AI检测 / 测活超时 / 测速相关
- 丢弃相关（DropOnFail）

说明文字：免检模式仅直连放行节点，探测、智能改名与丢弃功能均不生效。
（「智能改名」大开关已于 2026-11-21 移除，见第 22 节。）

## 22. 改名链路：大开关已移除，子项独立生效（2026-11-21）

### 现状
「智能改名（RenameNode）」总开关已删除。改名行为由三个独立子项驱动，
优先级 **UnifyName > EnhancedTag > NodePrefix**，全部关闭 = 保持原始名：

| 子项 | 行为 |
|---|---|
| UnifyName | 基础名（NodePrefix \|\| DisplayName \|\| Name）+ 自动序号 |
| EnhancedTag | 国旗+国家角标+序号（如 🇭🇰HK²_1\|Tag），唯一消费位置码 |
| NodePrefix | 仅在原始名前加前缀（不改名、不查位置）|

### 关键实现细节（改这块必看）
1. **needLocInfo 触发条件**（check.go:1339）：
   `ISPCheck || MediaCheck || (EnhancedTag && !UnifyName)`。
   UnifyName/NodePrefix 纯拼串不需要位置查询，不查省一次网络往返。
2. **迁移**（app/config_migrate.go rewriteRenameNode）：
   `rename-node: true` → `enhanced-tag: true`；`false` → 删行。
   **替换前先删同缩进的已有 enhanced-tag 行**（旧配置可能两个都有，防重复键）。
3. **progress.go 的 renameActive**：用 ProgressTracker 的
   `UnifyName||EnhancedTag||NodePrefix!==""`（组级），替代旧的
   `config.GlobalConfig.RenameNode`（读全局而非组级，不一致）。
4. **AppendOriginalName 已删除**：后端从无消费点（历史只剩注释说明
   「国旗+原名滚雪球」叠字 bug），raw_name 字段承担溯源。
5. 前端新组默认 `EnhancedTag: true`（与迁移一致，保默认改名体验）。

### 验证手法
- 端到端看产物节点名：enhanced-tag 时应为 `🇭🇰HK²_1|Tag` 格式；
  UnifyName 时应为 `mtf-1` 格式；全关时保持原始名。
- 迁移验证：config.yaml 里 `rename-node` 消失、`enhanced-tag` 唯一。

## 23. 组名统一与节点后缀独立（2026-11-21）

### 组名模型：一个英文标识 + 一个中文备注
| 字段 | 语义 | 约束 |
|---|---|---|
| `name` | 唯一标识：目录 `output/groups/<name>/`、端点 `/group/<name>/all.yaml`、`mihomo.yaml` 的 provider 直链 | `^[A-Za-z0-9_-]+$`，唯一非空 |
| `remark` | 中文备注，纯展示 | 任意字符，可空；**不参与任何兜底** |

- `display-name` 已删除，值原样迁入 `remark`。前端只留「组名标识」与「备注」两个输入框。
- 现有 5 个 slug（hneko / mtf / free-a / free-b / all-in-one）全部不变，
  因此客户端订阅链接与组间聚合引用（`/group/free-a/all.yaml`）都不受影响。
- **改名会断链**：`name` 一旦被客户端引用，修改会让 /group/<name>/ 全部 404，
  改前必须确认无外部引用。

### 节点命名：4 个平铺键
| 键 | 默认 | 行为 |
|---|---|---|
| `unify-name` | false | 基础名 = `node-prefix` ‖ `name`，序号由 `RenameDuplicateNodes` 补 `-N`；**开启时跳过后缀** |
| `enhanced-tag` | false | `国旗+国家角标+_N`，唯一消费位置码的分支 |
| `node-prefix` | 空 | 加在最终名字最前 |
| `suffix` | 空 | 追加 `|后缀`（由 `tag` 改名而来），留空即不加 |

- 优先级仍是 `UnifyName > EnhancedTag > NodePrefix`（switch 结构不变），
  后缀在其后单独叠加。标签顺序：速度 → 平台 → 后缀 → ISP。
- `suffix` 只影响节点名，**不再写 `sub_tag`、不参与组匹配**。

### 已删除的字段（清账）
- `tag` → 改名 `suffix`（值原样保留）
- `display-name` → 改名 `remark`
- `sub_tag` 全链移除：`group_fetch.go`、`proxies.go`、`check.go` 后缀段、
  `save.go` 的 `nodeViewItem`、`analysis_stats.go` 保留键集合、前端 `NodeViewItem`
- `append-original-name`、`tag-ip-type`：零消费点，删除
- `FindGroupByTagOrURL` 匹配收敛为只按 `name` 与 URL
- `scoreAndRecycle` 的 `sub_tag=="#History"/"#Succeed"` 判据删除（全仓无生产者）
- 报告「来源」列改显示 `raw_name`（机场原始名），保留溯源

### 迁移实现（app/config_migrate.go）
- `renameKeyLine(content, oldKey, newKey)`：按行只改键名，保留缩进、值、行尾注释与 `\r`。
  返回 `(新内容, 是否改动)`，调用方据此决定是否写回。
- `hasKeyAtIndent(lines, idx, key, indent)`：**判重必须限定在同一 YAML 块内**。
  按整文件搜索会误删第二个组的 `display-name`（每个组缩进相同）——已写成单测固化。
- `dropKeyLine(content, key)`：只删「key 行 + 紧邻上方连续注释」，不碰空行、
  不碰键行之后的注释（那属于下一个字段）。
- 迁移幂等：二次运行 `changed=false`。
- 单测 `app/config_migrate_test.go` 固化 8 条契约（含 CRLF 保留与块内判重）。

### 本机验证环境（重要，之前是盲区）
- 本机原本 `CGO_ENABLED=0` 且无 C 编译器，`app`/`substore` 包（依赖 quickjs）无法编译。
- 已用 MSYS2 装 `mingw-w64-ucrt-x86_64-gcc`（GCC 16.2.0），路径 `E:\DevTools\msys64`
  （`C:\msys64` 是指向它的符号链接；MSYS2 安装锁文件残留时先删 `var/lib/pacman/db.lck`）。
- **三要素缺一不可**：`CGO_ENABLED=1`、`CC=C:/msys64/ucrt64/bin/gcc.exe`、
  `PATH` 必须以** Windows 分号风格**把 `E:\DevTools\msys64\ucrt64\bin` 放在最前。
  用 POSIX 冒号风格 PATH 会让 `cc1.exe` 找不到同目录 DLL，报 `0xC0000135`（DLL 未找到），
  而 Go 只会显示 `cgo.exe: exit status 2`，**不打印真实原因**，极易误判为编译器损坏。
- 验证命令模板（PowerShell/Python 子进程同样适用）：
  ```
  CGO_ENABLED=1 CC=C:/msys64/ucrt64/bin/gcc.exe CXX=C:/msys64/ucrt64/bin/g++.exe \
    PATH="E:\DevTools\msys64\ucrt64\bin;%PATH%" go test ./config/ ./proxy/ ./check/ ./save/ ./utils/ ./app/
  ```
- 既有红灯（与命名改动无关，HEAD 上就已失败）：`app` 的 `TestShareAllowedFiles`
  期望 `mihomo.yaml`/`history.yaml` 在 `shareAllowedFiles` 白名单，
  而实现只有 `all.yaml`/`all-raw.yaml`。属遗留不一致，勿误判为本次回归。

## 12. 分组界面表格化重构 + 后端保存缺陷修复（2026-11-21 完成）

### 起因与范式来源
参照 New-API（`calciumion/new-api` rc.48）渠道列表的 UI 范式：
**列表行只放单值可即时落库的轻量控件，复杂配置点「详细编辑」进详情面板**。
原 `frontend/src/views/GroupsView.tsx` 是 972 行单文件，卡片网格把所有字段平铺在卡面，
改一个开关要在满屏输入框里找，且组名输入框暴露在卡面（误改会让 `output/groups/<name>/`
与订阅端点 `/group/<name>/all.yaml` 同时失效）。

### 现在的结构（`frontend/src/views/groups/`）
| 文件 | 职责 |
|---|---|
| `index.ts` | 只导出 `GroupsView`；`App.tsx` 导入路径为 `'./views/groups'` |
| `GroupsView.tsx` | 容器：顶栏、批量启停、增删、保存、未保存标记、编排表格与抽屉 |
| `GroupsTable.tsx` | 八列表格 + 行内启用 Switch 与优先级 NumericSpinner + 拖拽重排 |
| `GroupDetailDrawer.tsx` | 右侧抽屉（`min(560px,100vw)`），六分区 |
| `GroupNodesPanel.tsx` | 节点明细面板（自旧文件原样搬移，仅改导入路径） |
| `NumericSpinner.tsx` | 受控数字微调器，无副作用 |
| `model.ts` | 双键归一写入、摘要推导、组名校验、模板生成 |

表格八列：组名(只读) / 备注(只读) / 启用 / 优先级 / 测活总控 / 摘要徽章 / 源数 / 操作(详情·节点·删除)。
抽屉六分区：基本 / 探测与质检 / 命名与打标 / 分流模板 / 订阅源与代理 / 危险区。

### 关键约定（改代码前必读）
- **双键写入唯一出口**：所有字段更新只经 `patchGroup(list, idx, patch)`。
  后端 `config.GroupConfig` 的 JSON tag 是下划线风格，Pascal 键会被 `ShouldBindJSON` 丢弃；
  `patchGroup` 内部按映射表把 snake/Pascal/camel 三键一次性写齐，未登记字段直接抛错。
  映射表覆盖 `GroupItem` 全部 61 个字段，已实测。
- **优先级与拖拽的统一出口**：两者都**不即时落库**，只标记未保存，统一随「保存配置」提交。
  同一次未保存会话内先改数字后又拖拽，以拖拽为重（拖拽会把全部 priority 重编号为连续整数）。
  不新增单字段优先级接口的理由：优先级决定 `app.go` 各组检测执行顺序，属结构性改动，
  应有一次显式确认；且可避免与既有 toggle 形成双写竞争。
- **例外**：行内「启用」开关走 `POST /api/groups/toggle` 单字段即时落库，失败回滚本地状态
  （沿用旧实现范式）。
- **保存前前端预校验三项**：组名匹配 `^[A-Za-z0-9_-]+$`、组名不重名、每组 `urls` 至少一条。
  任一不满足本地拦截并 toast，不发请求，避免必然的 400。
- **三态继承不可压平**：`min_speed` 留空发 `null`（继承全局）、填 `0`（不过滤）；
  `timeout` 填 `0` 或留空取默认 8000ms（2026-11-21 起不再继承全局 `timeout`，该全局项已废弃）。用 `??` 不 `||`，否则 0 会被误判成空。
- **`check_alive` 关闭时折叠质检项**：免检模式下测速/流媒体/ISP/最低速度等开关不生效，
  抽屉内整块折叠为一行说明，但「连通测活总控」开关本身保留（否则关不掉）。
- **组名实时校验**：抽屉内 `name` 变化即算 `validateGroupName`，不合法则显示错误并禁用「保存本组」。

### 后端修复（`app/server.go`）
两个 handler 原有「静默假成功」缺陷，本次修掉：
- `saveGroupsHandler`：`yaml.Unmarshal` / `yaml.Marshal` 失败时原本静默跳过写盘并返回 200，
  用户会看到「已保存」而配置未变。现改为各自显式返回 500 带错误文本。
- `toggleGroupHandler`：读、解析、序列化、写盘四步原本全部吞错误（`_ = os.WriteFile`），
  恒返回 200。现改为四步各自显式 500。
- **失败分支的 `_ = app.loadConfig()` 是必要的回滚**，不是静默丢错：
  `LoadConfig` 会整份替换 `*config.GlobalConfig`（`app/config.go:50`），
  `toggleGroupHandler` 在落盘前已改写内存 `Enabled`，失败时必须重读磁盘对齐，
  否则 GET `/api/groups` 会读到「已翻转但未落盘」的脏值。每处失败分支旁配一条 `slog.Error`。
- 回归测试 `app/groups_handler_test.go`：用「内容非法 YAML」构造解析失败
  （而非 chmod 只读文件，规避 Windows 无法阻止写入的平台差异），断言 500 且 body 含 `error`。

### 验收基准（新增改动需回归）
- `cd frontend && npm run build` 零 TS 错误；产物 `webui/static/dist/app.js` + `app.css` 必须重建并提交
  （`webui/embed.go` 用 `//go:embed static/*`，不重建则容器跑旧产物——见第 7 节）。
- `go build ./...` 通过；`go test ./app/ ./config/` 仅 `TestShareAllowedFiles` 既有红灯可忽略。
- 浏览器实测项：八列顺序、摘要徽章推导、空源组红字提示、优先级改值→未保存→保存→刷新生效、
  预校验拦截、抽屉六分区、组名实时校验禁用保存、免检折叠、窄屏 400px 抽屉全屏、深浅主题对比度。

### 已知遗留（延迟项，非本次引入）
- `os.WriteFile` 分支无自动化测试覆盖（Windows 无法稳定构造写盘失败，建议 Linux CI 补）。
- 磁盘 YAML 本身已损坏时，失败分支的 `loadConfig` 回滚不生效（解析失败即 return，不替换内存）。
- `--danger` 未在 `styles/index.css` 定义，靠 `#dc2626` 回退（与 `SharesView` 现状一致）。
- `--accent` 全仓未定义，拖拽高亮改用 `--border-black`（浅色 `#09090b` / 深色 `#ffffff`）。

## 13. 前端无障碍与平台能力改造（2026-11-21 完成）

### 规范来源与执行纪律
全部依据 `modern-web-guidance`（skill version `2026_11_10-47b4c80e`）检索到的官方规范执行，
检索并实际采纳的 guide：`dialog`、`prevent-page-scroll-under-modal-dialog`、`forms`、
`accessibility`、`responsive-table`、`form-factor-adaptation`、`validate-input-after-interaction`。
后续任何前端交互改动都应先检索该规范，不得凭记忆自造遮罩、焦点陷阱或表单语义。

### 三条硬性约束（不得违反）
1. **不用手写模态**：一律用原生 `<dialog>` + `showModal()`。浏览器已提供背景 inert、焦点限制、
   顶层渲染与 Esc 关闭；再加 `role="dialog"`、`aria-modal`、手动焦点陷阱或 `inert` 切换属于反模式。
2. **不用 `overflow:hidden` / `position:fixed` 锁 `html`/`body`**。滚动隔离靠
   `dialog:modal { overscroll-behavior: contain }` 加 `dialog::backdrop { overflow:hidden; overscroll-behavior: contain }`。
3. **不得 `outline: none` 而无替代**。全局 `:where(...):focus-visible { outline: 3px solid var(--text-primary) }`
   是唯一焦点指示来源；输入框不再单独覆盖 outline。

### 原生 dialog 的两个已验证陷阱
- **关闭时不能卸载组件**。`if (!open) return null` 会让 `dialogRef.current` 变 null，
  effect 里的 `d.close()` 无处调用，模态遮罩永久残留。正确做法：始终挂载，
  用 `showModal()`/`close()` 控制显隐，未打开时内联 `display: none`。
- **`content` 不接受字符串拼接**。`content: var(--x) ": "` 是无效值，必须把
  「列名 + 分隔符」整体作为带引号的 CSS 字符串放进变量：`--stack-label: "'备注：'"`。

### 关键实现位置
- `frontend/src/styles/index.css` 末尾「无障碍与平台能力基线」区块：焦点环、触控目标、
  `.visually-hidden`、`.skip-link`、原生 dialog 模态、`.table-wrapper` 堆叠、减弱动效、排印。
- `views/groups/GroupDetailDrawer.tsx`：原生 dialog、`cancel` 拦截未保存、
  `Field` 自动生成 id 并关联 `<label for>`、`aria-invalid`、blur 报错/input 清错。
- `views/groups/GroupsTable.tsx`：`role=region` + `caption` + `tabIndex=0`、
  列 `scope=col` / 行 `scope=row`、图标按钮消歧 `aria-label`、键盘上移下移（与拖拽共用重编号出口）。
- `components/Toast.tsx`：常驻 `role=status`(polite) 与 `role=alert`(assertive) live region，
  视觉 toast 标 `aria-hidden` 避免重复播报。
- `App.tsx`：跳转链接、`nav aria-label`、`aria-current`、`main tabIndex=-1`、密钥弹窗改原生 dialog。

### 顺带修复的真实缺陷（非本次引入）
- `App.tsx` 的 `openKeyModal` 内部调用自身，点击「API 密钥」会无限递归栈溢出。
- 抽屉保存后遮罩残留：根因是卸载式渲染与原生 dialog 生命周期冲突。
- 表格堆叠布局列名不显示：`content` 拼接语法无效。

### 验收基准（2026-11-21 浏览器实测）
- 结构审计：128 个可交互元素，可访问名缺失 0、装饰 svg 暴露 0、标题跳级 0、表格缺 caption 0。
- 抽屉：`matches(':modal')` 为 true；dirty 时 Esc 被拦截并显示占位警示；
  保存后 `open=false`、`display:none`；关闭后焦点回到触发的铅笔按钮。
- 键盘：跳转链接首次 Tab 即显现（95×38.8）；深色下焦点环为纯白 `rgb(255,255,255)`。
- 堆叠：窗口 <720px 时 `thead` 隐藏、行单元格变块级、`::before` 注入「备注：」等列名。
- 重排：键盘下移后顺序由 `hneko,mtf,...` 变为 `mtf,hneko,...` 并出现未保存标记。
- 触控目标：表格内按钮实测 24×24 以上（鼠标环境）。


## 24. 内置 Sub-Store 升级与自动更新修复（2026-11-23）

### 结论先行：不需要重写，submatrix 跑的就是官方原版

`substore/update_substore_assets.go:225` 明确从官方 Releases 下载：

```go
updater.updateComponent("后端", "sub-store-org/Sub-Store", "sub-store.min.js", ...)
updater.updateComponent("前端", "sub-store-org/Sub-Store-Front-End", "dist.zip", ...)
```

配合 `substore/loon_engine.go` 的 quickjs 执行 + Loon 环境模拟
（`$httpClient` / `$persistentStore` / `$notification` / `$dns` / `$done` / `console`）。
**没有改官方一行逻辑**，只是给它造了一个 Loon 运行时。

任何「用 Go 重写官方 65,309 行」的方案都是死路：官方 2026-11-06 到 11-21 之间
发了 18 个版本，重写永远追不上。详见归档说明
`fuwuq/.claude/worktrees/feat+substore-go/substore-go/ARCHIVED.md`。

### 升级兼容性实测（2026-11-23 完成）

用本仓自己的 `NewLoonEngine()` 驱动两版 JS 跑真实 HTTP 请求：

| 版本 | 结果 | 耗时 | Loon API 使用次数 |
|---|---|---|---|
| 旧版 2.44.5 | status 200，合法信封 | 112ms | 基准 |
| 新版 2.44.24 | status 200，合法信封 | 121ms | 逐项一致（仅 require 58→60）|

**升级不需要改任何代码。**

### 停更 16 天的真实根因（三重）

1. **cron 周期太长**：默认 `"0 12 * * 5"` 每周五 12:00 才跑一次
2. **撞上检测锁即跳过**：回调里 `if !app.checking.Load()`，检测进行中直接跳过
3. **启动时不检查 Sub-Store 资产**：`runStartupUpdateCheck` 只检查主程序更新

三者叠加的结果：容器反复重启十几次，Sub-Store 一次都没更新过。
另外 2026-11-22 实测那一次失败的直接原因是 **容器内直连 GitHub 超时**
（`dial tcp 57.155.223.240:443: i/o timeout`），但次日重试即成功——属网络抖动，非持续阻断。

### 本次修复（`app/cron.go`）

- 新增 `checkSubStoreAssetsOnStartup()`：启动时检查一次资产，让「重启容器」本身成为更新契机
- `SetupUpdateTasks` 里以 `go app.checkSubStoreAssetsOnStartup()` 异步调用，不阻塞启动
- cron 默认周期 `"0 12 * * 5"` → `"0 12 * * *"`（每周 → 每天）
- 回归测试 `app/substore_startup_test.go`：
  断言限定在 `SetupUpdateTasks` **函数体内**（早先整文件搜索会被第 195 行 cron 回调
  里的 `UpdateSubStoreAssets()` 命中而假通过）

### 升级结果（2026-11-23 实测）

| 项 | 升级前 | 升级后 |
|---|---|---|
| 后端 | 2.44.5（11-06） | **2.44.24**（11-23，最新） |
| 后端 JS | 1,381,149 字节 | 1,409,243 字节 |
| 前端 | 2.34.3 | 2.34.3（已是最新，无需更新）|
| 热重载 | — | 成功，无需重启容器 |

验证方式：`/api/status` 的 `subStoreUpdateMsg` 返回 `"Sub-Store 更新成功: 后端 2.44.24"`；
`/api/utils/env` 返回 `status: success` 且 `guide` 含新版特征 `xream`。

### 18 个版本的实质收益

| 版本 | 内容 | 对本仓相关度 |
|---|---|---|
| 2.44.18 | **Loon 支持 Snell v4/v5、VLESS、VMess(AEAD)、Trojan XHTTP** | 高——引擎就是 Loon 环境 |
| 2.44.10 | **Loon 支持 Tailscale** | 高 |
| 2.44.17 | QX 支持 Hysteria 2 | 中 |
| 2.44.20/19 | Surge 支持 ech-config / client-fingerprint | 中 |
| 2.44.21/22 | YAML 解析与正则排序效率优化 | 中 |
| 2.44.23 | Surfboard 支持 VLESS | 中 |

### 清理掉的错误认知（避免后人重复踩）

- **接口 200 不等于更新成功**：`POST /api/substore/update` 是异步设计，
  立即返回 `"启动 Sub-Store 资源更新任务"`（表示任务已排队），真实结果要看
  `/api/status` 的 `subStoreUpdateMsg`。首次见到 200 + 后续失败时，
  不要判定为「静默假成功」缺陷——错误处理本身是正确的。
- **容器内没有 curl**：验证外部连通性要用 `wget`，或用容器内的 Go；
  `sh -c 'echo > /dev/tcp/...'` 会给出假阴性（记于第 10 节同类坑）。
- **`system-proxy` 未配置时**更新器只走直连，四条降级策略全部超时后报错。
  容器内 `host.docker.internal:10801` 可达（`nc -z` 实测 PORT_OPEN），
  但 `--add-host` 写死的宿主 IP 会随网络切换失效，重建容器前需重新确认
  （当前实测为 `192.168.1.141`，历史记录里的 `192.168.2.13` 已失效）。

### 既有红灯（勿误判为本次回归）

`app` 的 `TestShareAllowedFiles` 期望 `mihomo.yaml` / `history.yaml` 在白名单，
而 `share_handler.go:22` 出于**安全考虑**已经只剩 `all.yaml` / `all-raw.yaml`：

```
【安全修复 2026-11-10】mihomo.yaml 内嵌真实 API key（groupProviderURL 写入 token=），
history.yaml 保留上游订阅原始 URL（sub_url 含 token），
仅凭分享码即可拉取 = 分享码即管理员钥匙（CRITICAL）。
```

**这是测试过时，不是实现有错。修测试会让安全倒退**——正确做法是更新测试断言，
而不是把文件加回白名单。

---

## 25. Sub-Store 面板隐藏开关（2026-11-23）

### 25.1 为什么需要

本程序只借用 Sub-Store 的订阅转换能力，不需要在网页上暴露它的管理界面。
但面板原先有两个出口，都要分别处理，只关一个仍能访问：

| 出口 | 位置 | 说明 |
|:---|:---|:---|
| A. 主程序根路径 | `app/gateway.go` `registerPanelNoRoute` | gin `NoRoute` 兜底，面板挂在根路径 |
| B. 引擎自带静态服务 | `substore/loon_server.go` `handleFrontend` | 直接访问 8299 端口也能看到面板 |

### 25.2 实现

配置项 `sub-store-panel-hidden`（`config/config.go`，默认 `false` 保持既有行为）：

- `false`：面板可见，与改动前完全一致
- `true`：两个出口同时返回 404

门禁都放在「读取前端目录之前」，否则目录存在与否会泄漏面板是否存在这一信息。

**功能链路完全不受影响**：`/sub-store/` 的 API 反代（`RegisterSubStoreProxy`）、
保存配置触发的 `SyncSubStorePartial`、`StartSubStoreCronJobs` 定时任务、
官方 JS 的自动更新，全部照常工作。隐藏的只是页面。

### 25.3 验证

| 测试 | 覆盖 |
|:---|:---|
| `app/substore_panel_test.go` | 出口 A：隐藏时 404 / 可见时返回 index.html |
| `substore/loon_frontend_test.go` | 出口 B：隐藏时 404 / 可见时 200 |

两个测试都刻意构造**真实存在的** `index.html`：
若用不存在的目录，「目录不存在」本身就会 404，开关有没有生效都能通过，测试会假绿。

### 25.4 与「不要重写」的关系

这次只加了开关，没有碰官方 JS、没有碰引擎模拟层、没有改 API 契约。
符合第 24 节结论：用官方原版 + 自动更新，不重写。

---

## 26. Sub-Store 整体移除与本地格式转换内核（2026-11-25）

### 26.1 为什么移除

Sub-Store 在本项目里承担的唯一职责是**把节点转成各客户端格式**。
但它带来三份成本：内嵌 1.38 MB 官方 JS、3.82 MB 前端资源、一套 quickjs + Loon 模拟层（3,937 行 Go），
还要跟进官方每几天一版的发布节奏。

决定：删除整套 Sub-Store，改由本地 `converter` 包做格式转换。
**这不是重写官方 Sub-Store**（那条路 2026-11-23 已证伪并归档），
只移植它里面纯函数式的格式转换内核 —— 无 API、无存储、无脚本调度。

### 26.2 移植了哪些

从归档的 `substore-go` 移入 `converter/`，五个子包共 53 个文件：

| 子包 | 职责 | 行数 |
|:---|:---|---:|
| `model` | 规范化节点（map 底存，未知字段透传） | 115 |
| `parser` | 输入识别与解析：URI / ClashYAML / ClashJSON / PairList / Base64 | 1,163 |
| `producer` | 14 个输出 target 别名 | 903 |
| `processor` | 算子管线：正则筛选排序、重命名、DNS 解析、节点裂变 | 1,032 |
| `script` | goja 脚本引擎，官方脚本算子契约 | 1,654 |

外部依赖只有两个：`github.com/dop251/goja`（纯 Go JS 引擎，无 CGO）与 `goccy/go-yaml`。

### 26.3 移植时踩过的坑（重要）

**YAML 库不兼容导致整数静默变 0。**
本项目用 `goccy/go-yaml`，归档项目用 `gopkg.in/yaml.v3`。两者对 YAML 整数的解码类型不同：
前者产出 `uint64`，后者产出 `int`。`model.Proxy.int()` 原先只认 `int`/`int64`/`float64`，
换库后节点 `port` 静默变成 0，**不报任何错误**，下游会生成非法配置。

修复：`int()` 补全 int8/16/32/64、uint/8/16/32/64、float32/64 全部分支。
教训：跨库移植后必须跑真实数据测试，单元测试的手写样本容易漏掉这类类型差异。

`Marshal`/`Unmarshal` 的 API 两边兼容，只改 import 路径即可，无需改调用。

### 26.4 产物：每组多格式

`SaveGroup` 落盘原有 YAML 后，追加 `writeGroupMultiFormat`（`save/multiformat.go`），
在同一个组目录下额外产出：

| 文件 | 平台 |
|:---|:---|
| `surge.conf` | Surge |
| `loon.conf` | Loon |
| `qx.conf` | Quantumult X |
| `singbox.json` | sing-box |
| `stash.yaml` | Stash |
| `egern.yaml` | Egern |

实测 340 个真实节点 / 10 种协议全部转出，各格式 35 KB ~ 78 KB。

**egern.yaml 与 surge.conf 字节数相同不是 bug**：官方设计里 Egern 与 Surge 同源，
`produceEgern` 复用 `surgeLine`，只换协议白名单。

### 26.5 删掉了什么

| 项 | 规模 |
|:---|---:|
| `substore/` 整个包 | 3,937 行 / 11 文件 |
| `assets/sub-store.min.js` | 1,382,247 字节 |
| `assets/frontend/` | 3,818,109 字节 |
| `assets/backend.version` | 版本记录文件 |

主程序侧连带清理：`app.go` 的服务启停、`config.go` 的生命周期与端口校验、
`cron.go` 的资产更新任务、`server.go` 的同步调用与 `/sub-store` 反代、
`gateway.go` 的面板路由与 Cookie 鉴权。

### 26.6 配置字段的处理方式

`config.go` 里 8 个 `sub-store-*` 字段**保留定义但不产生任何行为**，
默认值 `SubStorePort` 改为空串。理由：用户现有 `config.yaml` 里仍写着这些键，
删字段虽不影响解析（未知键被忽略），但保留并标注废弃更不容易让人困惑。
新配置不需要写它们。

### 26.7 验证

```
go build ./...        → 通过
go vet ./...          → 通过
go test ./app ./config ./save ./proxy ./check ./converter/...  → 全部 ok
```

真实数据测试：340 节点 / 10 协议，解析→规范化→六格式输出，零丢失。

### 26.8 仍需注意

- `proxy/proxies.go` 的 `identifyLocalSubType` 仍接收 `storePort` 参数，
  现在恒为空串，只影响「用户把 Sub-Store 订阅地址填进 subs-urls」的场景 —— 该场景已不再存在。
- 冷备在 `D:\newC\CCC\ref\submatrix-before-substore-removal-20261125-002450`（5.28 MB），
  确认稳定后可删。

## 27. 账号密码鉴权与订阅导出（2026-11-26）

### 27.1 凭据职责分离

改造前 `api-key` 一个值同时管网页登录、API 调用、订阅 token。最严重的耦合是
`save/save.go:340` 把 api-key 明文拼进 `mihomo.yaml` 的 `?token=`，
导致任何拿到该文件的人都同时获得了管理面板的钥匙。

改造后两套凭据职责不重叠：

| 凭据 | 用途 | 存储 |
|:---|:---|:---|
| 用户名 + 密码 | 只登录网页 | `auth.json`（0600，已 gitignore） |
| `api-key` | 只服务订阅下载与程序化 API | `config.yaml`（不变） |

`api-key` **无法登录网页**。用户已明确否决兜底方案，因此 `auth.json` 丢失时的
唯一恢复方式是删除该文件后重启，会重新生成随机初始账号并写入 `auth-initial-password.txt`。

### 27.2 会话机制

`scp_session` Cookie，HMAC-SHA256 签名，7 天有效，无服务端会话表。
改密码或改用户名会轮换 `session_secret`，令全部历史会话立即失效。
这正是"初始化后必须重新登录"的机制来源。

Cookie 的 `Secure` 属性按请求实际协议动态决定（`TLS != nil || X-Forwarded-Proto == https`），
不在代码里写死：本项目默认监听 `:8199`，多数自托管部署走明文 HTTP，
写死 `Secure: true` 会让浏览器直接拒收 Cookie，表现为登录成功后立刻掉线。

### 27.3 订阅导出

组列表页的「导出」按钮打开底部面板，八个格式选项：
`mihomo.yaml` / `all.yaml` / `surge.conf` / `loon.conf` / `qx.conf` /
`singbox.json` / `stash.yaml` / `egern.yaml`。

链接形态 `.../group/<name>/<file>?token=<api-key>#<英文组名>`。
`#` 后为碎片段，不发送到服务器，仅用于客户端显示订阅名称。

### 27.4 旧版清理

前端删除四层 localStorage 回退链（`submatrix_api_key` / `scp_api_key` /
`sessionStorage.scp_api_key` / `apiKey`），删除 `X-API-Key` 头发送与
API URL 拼 token 的逻辑，401 改为跳 `/login`。

后端删除 `scp_api_key` Cookie 种下逻辑，`pageAuthMiddleware` 改会话校验。
`server.go` 里 Sub-Store 遗留的四个状态变量
（`subStoreSyncing` / `subStoreUpdating` / `subStoreUpdateMsg` / `subStoreUpdateMu`）
及其在 `/api/status` 的响应字段一并删除，`app.go` 的 `idSubStore` 同上。
旧前端 `webui/static/js/admin.js`、`analysis.js` 已不再被任何模板加载；
这两个文件连同同批 7 个零引用脚本已于 2026-11-26 整体删除（见第 7 节「死代码备忘」），
其中残留的 `scp_api_key` 字样已不随仓库分发。

### 27.5 验证

```
go build ./... && go vet ./... && go test ./app/ ./config/ ./save/
grep -rn "scp_api_key|submatrix_api_key" app/ frontend/src webui/templates  # 必须为空
```

### 27.6 改造中发现并修复的既有缺陷

1. **初始密码曾明文进日志**。`ensureAuth` 原本把初始账号密码打 `slog.Warn`，
   而 `/api/logs`（`server.go`）只需 api-key 即可读该日志，api-key 又明文进入订阅产物
   （`save/save.go`），导致任何订阅使用者都能读到管理密码。
   现改为写入 `auth-initial-password.txt`（0600），初始化成功后自动删除。

2. **`authMiddleware` 在配置未加载时 panic**。原实现直接访问
   `config.GlobalConfig.APIKey`，`GlobalConfig` 为 nil 时空指针崩溃。
   现加 nil 保护。

3. **`Secure` Cookie 在 HTTP 部署下使登录失效**。`setSessionCookie` 原本硬编码
   `Secure: true`，浏览器在明文 HTTP 下拒绝存储，登录后立刻掉线。
   现按 `TLS != nil || X-Forwarded-Proto == https` 动态决定。

4. **api-key 曾被明文写入启动日志**。WebUI 禁用时
   `slog.Info(..., "api-key", config.GlobalConfig.APIKey)` 把握有凭据的人
   不需要的信息写进日志。现只保留"仍可通过已配置的 api-key 访问订阅文件"的文案，
   不再打印值本身。
	
5. **`ensureAuth` 从未被生产代码调用（本次最严重的缺陷）**。`ensureAuth` 只存在于测试里，
   `App.Initialize()` 的调用链上完全没有它。真实进程启动后 `app.auth` 永远是 nil，
   所有鉴权接口返回 503「凭据未加载」，登录页永远点不进去。
   **计划文档从头到尾都没有"在 Initialize 里调用 ensureAuth"这一步**，
   是端到端验收（启动真实进程）才暴露出来的。
   现已在 `Initialize()` 的 `InitConfigLoad()` 之后、开监听之前调用。

6. **导出接口的鉴权口径与其他 `/api` 接口不一致**。`registerAuthRoutes` 最初给
   `/api/export` 挂了只认会话的 `requireSessionMiddleware`，导致脚本用
   `X-API-Key` 调导出接口得 401，而 `/api` 下其余业务接口都能用 api-key。
   现改用 `authMiddleware`（会话或 X-API-Key），与其余接口统一。

### 27.7 端到端验收结论（2026-11-26 实测）

启动真实进程（临时目录、`:18199`、独立 api-key）逐项验证：

| 验收项 | 命令 | 结果 |
|:---|:---|:---|
| 首次启动生成凭据 | 启动进程 | `auth.json`(320B) + `auth-initial-password.txt`(224B) 均生成 |
| 日志不含明文密码 | 用密码文件里的真实密码串 grep 日志 | 0 命中 |
| api-key 不能登录网页 | `Cookie: scp_api_key=...` → `/admin` | 302 |
| api-key 不能登录网页 | `?token=...` → `/admin` | 302 |
| 无凭据访问面板 | `/admin` | 302 |
| 无凭据访问导出 | `/api/export/links` | 401 |
| api-key 访问导出 | `X-API-Key` → `/api/export/links` | 200 |
| api-key 拉订阅 | `/group/e2e-group/all.yaml?token=...` | 404（产物未生成，非 401） |
| 无凭据访问初始化页 | `/setup` | 302 |
| 初始密码登录 | `POST /api/auth/login` | `{"needSetup":true,"ok":true}` |
| 会话 Cookie | 响应头 | `#HttpOnly_...scp_session=eyJ1Ijoi...`（HMAC 格式） |
| 会话访问面板 | Cookie → `/admin` | 200 |
| 会话访问导出 | Cookie → `/api/export/links` | 200 |
| 状态接口 | Cookie → `/api/auth/status` | `{"authenticated":true,"needSetup":true,...}` |
| 初始化改账号 | `POST /api/auth/setup` | `{"ok":true,"message":"账号已更新..."}` |
| 初始密码文件清理 | setup 成功后检查 | 已删除 |
| `auth.json` 落盘 | setup 后检查 | 用户名变 `myadmin`、`initialized:true`，无明文密码 |
| 旧会话失效 | 旧 Cookie → `/admin` | 302（`session_secret` 已轮换） |
| 新密码登录 | `POST /api/auth/login` | `{"needSetup":false,"ok":true}` |
| 新会话可用 | 新 Cookie → `/admin` | 200 |
| 错误密码 | `POST /api/auth/login` | 401 + 统一文案「用户名或密码错误」 |

**结论：账号密码鉴权、会话签发校验、初始化流程、凭据职责分离全部按设计工作。**

### 27.8 部署与升级注意

1. **首次启动后必须立即登录并完成初始化**，否则 `auth-initial-password.txt` 会一直留在磁盘上。
2. **升级到本版本后，旧日志仍可能含历史明文密码**（旧版 `ensureAuth` 把密码打进日志，
   lumberjack 保留 `MaxBackups 3` / `MaxAge 7` 天）。升级后应清理一次日志。
3. **`api-key` 依然会明文写进订阅产物**（`save/save.go`），这是订阅协议决定的，
   无法避免。它是**机器凭据**，不能登录网页——这正是本次改造要保证的边界。
4. **HTTP 部署下 Cookie 不带 `Secure`**（按协议动态判定）。若部署在公网，
   应通过反代提供 HTTPS 并设置 `X-Forwarded-Proto: https`，否则会话明文传输。

## 28. 分享链接并入组行面板（2026-11-26）

### 28.1 变更内容

「分享管理」不再是侧栏独立页，改为「节点分组」表格每行操作列的一个分享图标，
点开底部原生 dialog 面板管理该组的全部分享。

| 项 | 变更前 | 变更后 |
|:---|:---|:---|
| 入口 | 侧栏「分享管理」标签 | 分组表格行内 `Link2` 图标按钮 |
| 面板 | 独立整页 `SharesView.tsx` | `GroupSharesPanel.tsx` 原生 `<dialog>` |
| 新建表单 | 顶部整块表单 | 面板内联展开 |
| 跨组总览 | 有 | **无**（逐行查看） |
| 后端接口 | `/api/shares` 等 | **零改动** |

### 28.2 实现要点

- **后端零改动**：`/api/shares` 本就一次返回全部分享（含统计与 `link`），
  前端 `getShares()` 后按 `s.group === groupName` 过滤即可，不必新增按组查询接口。
- **面板始终挂载**：`GroupsView` 用 `sharesIdx: number | null` 控制 `open`，
  面板内部用 `showModal()` / `close()` 驱动显隐。卸载式渲染会让 `dialogRef.current`
  变 null，遮罩永久残留——这是本仓已记录过的真实事故（第 13 节）。
- **关闭时传空组名**：`sharesName` 在 `sharesIdx === null` 时为空串，
  防止组被删除后下标悬空，面板显示上一个组的陈旧名字。
- **新建表单默认值**：备注、过期时间、文件三项全留空 = 「全部文件、永不过期、无备注」。
  文件勾选仍保留 `all.yaml` / `all-raw.yaml` 两项，与 `app/share_handler.go` 的
  `shareAllowedFiles` 白名单严格对齐；`mihomo.yaml`（内嵌 api-key）与 `history.yaml`
  （含上游 token）不得加入，这是 2026-11-10 的安全修复。
- **统计按需拉取**：只有展开某项时才请求 `/api/shares/stats?code=`，
  结果缓存在 `statsDetail`；概览数字（拉取次数 / 唯一 IP / 最近命中）来自列表接口本身。
- **复制链接**：后端未配置 `public-url` 时 `link` 是相对路径 `/share/<id>`，
  前端用 `new URL(link, window.location.origin)` 补全，保证复制出去的链接在别的设备可打开。
- **`expires_at` 必须转 RFC3339（本次修掉的真实缺陷）**：`<input type="datetime-local">`
  的值形如 `2026-11-26T18:30`（无秒、无时区），后端 `ExpiresAt time.Time` 只认 RFC3339，
  原样提交会让整个创建请求 400 失败。前端用 `new Date(v).toISOString()` 补齐，
  实测 `2026-11-26T18:30` → `2026-11-26T10:30:00.000Z`（本地时区换算正确），
  Go 的 `time.Time` 能解析带毫秒的该格式（已用 `go run` 实测）。
  空值分支用 `newExpires ? ... : undefined` 守住，`new Date('')` 是 `Invalid Date`。
  **这个坑在旧 `SharesView` 里就存在**（原样传 `newExpires`），属迁移时顺带修掉。

### 28.3 旧入口的兼容处理

- 侧栏 `navItems` 删除 `shares` 项，`App.tsx` 的 `activeTab` 联合类型收敛为
  `'groups' | 'monitor' | 'analysis' | 'config'`。
- `parseTab` 不再识别 `#shares`：旧书签访问会自动落到「节点分组」，不报错不白屏。
- `frontend/src/views/SharesView.tsx` 整文件删除，`Share2` 图标引用一并移除。

### 28.4 验收基准

```
cd frontend && npm run build          # tsc 零错误 + vite 产出
go build ./... && go vet ./app ./save ./config
```

浏览器实测项：
1. 点某组行分享图标 → 面板打开，标题显示正确的组名
2. 新建分享 → 列表出现该分享，默认「全部文件 / 永不过期」
3. 复制链接 → 粘贴得到绝对地址 `https://<host>/share/<12位码>`
4. 停用 → 徽章变「已停用」，重复启用可恢复
5. 展开统计 → 出现拉取历史表，IP 已脱敏
6. 删除 → 该项消失
7. 访问 `/#shares` → 落在节点分组页
8. 面板 Esc / 点遮罩可关闭，关闭后页面可正常点击（无遮罩残留）

## 29. 前端语言构成审计与死资产清理（2026-11-26）

### 29.1 结论：主控台全 TS，全仓不是全 TS

| 区域 | 构成 | 是否 TS |
|:---|:---|:---|
| `frontend/src/` | 16 `.tsx` + 3 `.ts` + 1 JSON + 1 CSS，4,353 行 | **100% TS** |
| `docs-site/` | 4 个 `.ts`/`.tsx` | **100% TS** |
| `webui/static/js/login.js` | 289 行裸 JS，`login.html:85` 与 `setup.html:102` 实际加载 | 否（活的） |
| `webui/templates/share.html:460-572` | 113 行内联 JS（主题切换 + 复制链接） | 否（活的） |
| `doc/cloudflare/worker.js` | Cloudflare 边缘脚本，独立部署物 | 边界外 |
| `webui/static/dist/app.js` | TS 构建产物（故意入库） | 产物非手写 |

**`frontend/` 在物理上拒绝 JS**，三重证据：`tsconfig.json` 无 `allowJs`/`checkJs` 且
`include: ["src"]`；`package.json` 的 build 是 `tsc && vite build`；`strict: true`。

按文件后缀数 JS 会把 `webui/static/dist/app.js`（TS 产物）误算成手写代码，必须区分。

### 29.2 `login.js` 与 share 内联脚本为何不并入 React

登录页与初始化页处于**未认证状态**，拉入 326 KB 主包会让首屏变慢；分享页面向外部访客，
是独立页面。两者走「独立模板 + 独立小脚本」是架构分层结果，不是遗漏。
若要 TS 化，正确做法是在 `vite.config.ts` 增加第二个 entry 产出 `dist/login.js`
（需把 `entryFileNames` 从固定 `'app.js'` 改为函数形式），而非并入主 SPA。

### 29.3 本次清理（三个提交，已端到端验证）

| 提交 | 内容 |
|:---|:---|
| `095be2f` | 删 9 个零引用 JS：`admin.js`、`analysis.js`、`config-form.js`、`cfg-quickpreview.js`、`icons.js`、`reg-sw.js`、`sw.js`、`libs/codemirror.bundle.js`、`libs/yaml.bundle.js` |
| `39b17dd` | 删 2 个零引用 CSS：`admin-cfg-form.css`、`analysis.css`（**保留 `admin.css`**，`share.html:11` 在用） |
| `1d98ea4` | 删孤儿包 `utils/script/`（`go:embed` 两个 JS 但零 import、变量零消费，Sub-Store 移除残渣）与 `webui/{codemirror,yaml}-build/` 脚手架 |

**体积实测**：`130,774,016` → `127,757,312` 字节，减少 **2.88 MB（2.31%）**。
比静态资产本身（约 1.24 MB）更多，因 `//go:embed` 内嵌还有对齐与索引开销。

### 29.4 验证手法（改前端静态资源后照做）

删除前必须六条 grep 门禁全空，任一非空即停：
`admin.js|analysis.js|config-form.js|cfg-quickpreview.js|icons.js`、
`codemirror|yaml.bundle|reg-sw|serviceWorker`、`admin-cfg-form|analysis.css`、
`utils/script`（Go import）、`EmbeddedSubInfoJS|EmbeddedNodeSplitScript`（需 `-E`，
否则 `|` 是字面量假通过）、`static/js` 在 `*_test.go`。

删除后运行时验收：`go build ./...`、`go vet ./...`、`go test ./app/ ./config/ ./save/`
（仅 `TestShareAllowedFiles` 既有红灯可忽略）。起真实进程后逐页抓取 `/login`、`/setup`、
`/admin`、`/analysis`、`/share/<id>`，断言存活资源 200、已删资源 404、页面无残留引用。

### 29.5 遗留线索（本次未动，属更大议题）

- `config.SubProcessConfig`（含 `NodeSplit` / `SubInfo` / `RegexFilter` / `RegexSort` /
  `ResolveDomain`）**整个结构体无运行时消费点**，仅 `app/config_migrate.go` 读取
  `ResolveDomain` 的原始 YAML 值做迁移。`converter/processor` 里的同名能力是**另一套独立实现**，
  不读这份配置。是否整体移除需单独评估（涉及老配置兼容）。
- `utils/utils/memlimit_other.go`：仓库内既有的奇特路径，非本次产物，未动。

## 30. 全栈黑白盒安全测试与修复（2026-11-26）

> 完整报告见 `.blackbox/FINDINGS.md`（已 gitignore），修复台账见 `.blackbox/FIX-PROGRESS.md`，
> 可复现脚本 `.blackbox/probe.py` / `probe2.py` / `verify_fixes.py`。

### 30.1 测试方法

- **白盒**：5 路并行审查（鉴权/凭据、外部输入攻击面、并发与资源、配置迁移、测试质量），
  另有 2 路交叉核实与黑盒发现复核。
- **黑盒**：用当前源码构建独立镜像（`submatrix:blackbox-20261126`），在独立端口/卷上
  跑 100+ 条真实 HTTP 请求：路径穿越 10 种编码变体、鉴权绕过、SSRF、状态机、
  并发压测、巨型/畸形输入、注入。
- **端到端**：造上游组产物 → 消费组引用它 → 触发检测 → 校验 11 个产物内容与凭据剥离。

### 30.2 最严重的三条（均已修复）

1. **一条请求即可让服务永久瘫痪**
   `POST /api/config` 无大小限制、无内容校验、无备份、缺字段也写；而启动时
   `yaml.Unmarshal` 失败直接 `os.Exit(1)`，**没有任何自动回滚**。
   实测：容器 `Exited (1)`，唯一出路是手工修文件。
   附带发现：提交 `api-key: 'x'` 后热重载立刻生效，**操作者自己也被锁在门外**。

2. **订阅 token 就是管理凭据**（安全审查员认定为本轮唯一 HIGH 级提权路径）
   `save/save.go` 把 `api-key` 明文写进每份 `mihomo.yaml` 发给所有订阅客户端，
   而 `/api` 中间件接受同一个 `X-API-Key`。
   于是「拿到任意一条订阅链接 → 拿到 api-key → 重写整份服务器配置」。
   **本条未修复**：彻底修需拆出独立的 `admin-api-key`，属破坏性变更
   （现有部署的订阅链接全部要换），需主人决策。

3. **初始化完成后仍可改账号密码**
   `handleSetup` 只校验会话、不检查 `a.Initialized`。
   实测：持有效会话 → 改成 `hacker/NewPass12345` → 新账号登录成功、原密码立刻 401。
   即「会话即所有权」，被盗 Cookie 可把主人锁在门外。

### 30.3 SSRF：防护只做了一半

项目对「拉取」有防护（`proxy/fetch.go` 的 `guardDialer`），对「连接」没有——
而连接离外部数据更近。三条 HIGH 全在出站边界：

| 位置 | 缺陷 | 后果 |
|---|---|---|
| `check/check.go` DialContext | 节点 `server` 直接决定拨号目标，零校验 | 恶意订阅源可做内网端口扫描 |
| `proxy/fetch.go` 白名单 | 按裸 IP 放行**全部端口** + 对该本机请求注入真实 `X-API-Key` | 302 到任意本机端口即送管理密钥 |
| `proxy/parse/yamlchunk.go` | 检测到 YAML 别名**退回整体解析** | 385 字节别名词典可展开出百万级对象 |

第三条的关键认知：goccy 的 `maxDecodeDepth=10000` 只限制**嵌套深度**，
别名是横向指数膨胀、深度只加 1，那条限制完全不奏效。实测 goccy v1.19.2 **真的会展开别名**。

### 30.4 值得保留的正确设计（不要误改）

- **路径穿越**五处重复校验（`save.go:363`、`writeGroupYAML:611`、`gateway.go:79`、
  `share_handler.go:250`、`nodes-view:771`），判据用 `filepath.Rel` 而非前缀比较。
- **`utils.IsLocalURL`** 做真实 DNS 解析查私网/回环，是防 `nip.io` 绕过的正解。
- **YAML 序列化注入不存在**：goccy 的 `IsNeedQuoted` 会自动给含 `: `、`#`、`*`
  或首字符 `-` 的值加引号，实测恶意节点名反向解析结构完好。
- **配置脱敏还原成对**：读时 `***REDACTED***`，存时 `restoreRedactedSecrets`；
  用户显式改成空串时**尊重用户意图**不强行还原。
- **前端零 `dangerouslySetInnerHTML`**；`/api/logs` 走 `c.JSON`。
- **ensureAuth 的失败顺序**（先写密码文件、后落盘 auth.json，失败则回滚密码文件）
  考虑到了「用户被永久锁在门外」这一最坏结局。

### 30.5 测试质量：9 条假绿

最典型三条：

- `check/decay_test.go` 整个文件是打印程序，`else { t.Log("测试通过") }`
  —— **把「没触发上界」自我宣告为通过**。
- `utils/notify_test.go` 三个测试**零断言**，且 `TestURLs` 全被注释成空切片，
  函数在门口 `len(RecipientURL)==0` 直接 return。
- `app/share_store_test.go` 的 `TestShareExpiry` 只验证「我设的时间是过去的」，
  真正该验的「过期分享被拒绝」零覆盖。

以及 3 条**未门控的真实外网测试**（`TestCheckGemini`、`TestCheckCopilot_Success`、
`TestCheckSpeedConcurrently` 下载 93 个外网地址、`utils/proxy_test.go` 扫 280 个域名），
无网络环境下必然失败或空跑。

既有红灯 `TestShareAllowedFiles` 已在本轮修正：mihomo.yaml / history.yaml
移入「必须拒绝」列表，固化「分享码 != 管理员钥匙」。

### 30.6 修复清单（24 文件 +1262/-103，commit c8b9f54）

新增文件：
- `app/atomicfile.go`：`writeFileAtomic`（临时文件 + rename）、`backupConfigFile`
- `check/dialguard.go`：`isForbiddenDialTarget`（字面 IP + DNS 解析后判定）
- `app/fixes_regression_test.go`：8 条回归

关键改动：
- `updateConfig` 五道闸（1MB 上限 / 空内容拒绝 / YAML 预检 / 写前备份 / 原子替换 + 显式重载）
- `loadConfig` 从 `.bak` 自愈，损坏现场留 `.corrupt.<时间戳>`
- `handleSetup` 检查 `Initialized`（409）+ 新增 `change-password`（要求旧密码）
- `handleLogout` 轮换 `session_secret`
- `WithNewCredentials` / `RotateSessionSecret` 产出副本，Save 成功后整体替换
- `auth.json` 原子写（`LoadAuth` 保持严格报错，尊重原设计「不静默重建」）
- 加密分享改用 HttpOnly Cookie（`Path=/sub`，值 = sha256 摘要），模板与 URL 不再带密码
- `share_utils` 两处改 `filepath.Rel`；`/share/:code` 先查 store
- 拉取白名单收窄到 `host:port`；加 `CheckRedirect`（限 3 次 + 跨主机剥凭据头）
- 测活加私网拦截 + `allow-private-targets` 开关
- 含 YAML 别名的订阅跳过整体解析
- `InitMemory` 导出并在 `checkProxies` 入口调用一次
- `stripQuery` 改 `url.Redacted()`
- 组名加 Windows 保留名黑名单；`/api/proxy/check` 拦内网；`/admin/theme` 写接口加鉴权
- `UnifiedAuthMiddleware` 空 key 改 503

### 30.7 验证证据

- `go build ./...` + `go vet ./...` 通过
- 全仓 `go test` 13 包全绿（仅 `check/platform` 2 条外网测试因容器无外网失败）
- 修复后镜像端到端复测 **29/29 通过**

### 30.8 部署影响（升级必读）

1. **`allow-private-targets` 默认 false**：若你订阅的是自建内网中转节点
   （局域网里的 hysteria 等），升级后需在配置里显式置 `true`。
2. **加密分享 `/sub/<密码>` 仍可用**，但验证通过后改由 Cookie 承载；
   页面上的「复制订阅链接」现在复制的是 `/sub/<文件名>`，**同一浏览器需先验证过**。
3. **`POST /admin/theme` 需凭据**：Web 前端未调用该接口（那是 Wails 桌面版用的），
   不受影响。
4. **`/api/config` 拒绝空内容**：前端若在某处会提交空 payload，需修正。
5. **配置文件损坏时自动回滚到 `.bak`**：若真发生，日志会打印
   `已从备份恢复` 与损坏文件路径，请据此排查是谁写坏的。

## 31. 订阅凭据与管理凭据分离 + 登录限流（2026-11-27）

> 承接第 30 节遗留的两项决策项。本次由主人授权后自行拍板实施，
> 采用「默认向后兼容、可主动收紧」的方式，不打断任何现有部署。

### 31.1 订阅 token 不再等于管理钥匙

**问题**：订阅产物（`mihomo.yaml` 的 `proxy-providers` 直链）必须内嵌一个 token
客户端才能拉到 `all.yaml`，这个值天然外泄给每个订阅使用者。而它此前就是 `api-key`，
`/api` 又认同一个 `api-key` —— 拿到任意一条订阅链接 = 拿到服务器配置写权限。

**方案**：新增配置项 `subscription-key`（`config/config.go`）。

| 配置状态 | 订阅端认谁 | 产物写谁 | `/api` 认谁 |
|---|---|---|---|
| 留空 | `api-key` | `api-key` | `api-key` |
| 已填 | 只有 `subscription-key` | `subscription-key` | `api-key`（订阅钥被显式拒绝） |

留空时行为与改造前**完全一致**，因此未主动配置的部署升级后无需更换任何订阅链接。

**实现要点（改这块必看）**：

1. **`config.SubscriptionToken()` 是下发 token 的唯一出口**。以下五处必须走它，
   任何一处退回直接读 `APIKey` 都会重新制造分叉：
   - `save/save.go` 的 `groupProviderURL`（写进 `mihomo.yaml` 的 provider 直链）
   - `app/export_api.go` 的 `handleExportLinks`（前端导出面板的 token）
   - `app/gateway.go` 的 `UnifiedAuthMiddleware`（`/group/*` 鉴权）
   - `proxy/group_fetch.go` 的 `expandGroupRelativeURL`（组间引用自拉）
   - `proxy/fetch.go` 本机请求注入的 `X-API-Key`
2. **`app/gateway.go` 替换产物内 token 时用 `config.SubscriptionToken()`，
   不用「请求者带来的 token」**。这是纵深防御：即便上游鉴权哪天被绕过、
   放行了 api-key，落进客户端配置里的也只会是低权限值。
3. **`app/server.go` 的 `authMiddleware` 显式拒绝订阅凭据**，且该分支放在
   「api-key 比对失败之后」，所以不会误伤正常的 api-key 调用。
4. **两者被设成同一个值时隔离不生效**（`IsSubscriptionOnlyKey` 返回 false）。
   这是允许的用户选择，但 `ensureAPIKey` 会在启动日志里明确警告，
   否则用户会误以为已经安全。
5. **必须加进 `sensitiveConfigKeys`**（`app/server.go`），否则它会以明文
   经 `/api/config` 下发给前端。脱敏与还原必须成对，回归见
   `app/redact_test.go` 的 `TestRedactSubscriptionKey` / `TestRestoreSubscriptionKey`。
   注意 `api-key` 的正则 `^(\s*api-key\s*:\s*)(.+)$` 带行首锚定，
   不会误伤 `subscription-key:` 行（已用测试固化）。
6. **`cmd/subctl validate` 不再打印明文 api-key**（输出常被贴进 issue/聊天）。

### 31.2 登录失败按来源退避

**问题**：bcrypt cost 12 单次约 200-400ms（这是防离线爆破的正确设计），
但它同时让登录接口成为廉价 DoS 开关——并发打几千次错误密码即可吃满 CPU。

**实现**（`app/login_throttle.go`）：

| 参数 | 值 | 理由 |
|---|---|---|
| `loginThrottleMaxFailures` | 5 | 正常人手滑两三次不触发，脚本爆破立刻被拦 |
| `loginThrottleWindow` | 10 分钟 | 滑动窗口 |
| `loginThrottleCooldown` | 5 分钟 | 冷却期 |
| `loginThrottleMaxEntries` | 4096 | 记录表上限 |

**四条容易做错的地方**：

1. **限流判定必须在 bcrypt 之前**。先跑完 bcrypt 再拒绝，限流就失去了
   保护 CPU 的意义，等于没做。
2. **来源必须用 `getClientIP(c)`，不能用 `c.ClientIP()`**。后者无条件采信
   `X-Forwarded-For`，攻击者每次换一个伪造值就能让计数各自归零；
   更糟的是能反过来把别人的 IP 打进封禁名单。`getClientIP` 默认只认
   TCP 真实来源，仅在 `trusted-proxy-ips` 命中时才信 XFF，与分享限速同口径。
3. **表满时必须失败关闭，不能整体重置**。原实现的「清不出空间就整表重置」
   给了攻击者一条解封路径：用 4096 个不同来源灌满表触发重置，
   自己原本的封禁记录一并消失。回归见 `TestLoginThrottleNoResetBypass`。
4. **冷却到期必须自动恢复**，否则一次误操作会把管理员永久锁在门外。

成功登录清零计数；限流拒绝返回 429 且不执行 bcrypt。

### 31.3 验证

- 新增 16 条单测：订阅凭据隔离 10 条（`app/subscription_key_test.go`）、
  限流 6 条（`app/login_throttle_test.go`）、脱敏边界 2 条（`app/redact_test.go`）
- 六包全绿：`app` / `config` / `save` / `proxy` / `check` / `utils`
- `go build ./...` 与 `go vet ./...` 通过
- 端到端脚本 `.blackbox/verify_sub_and_throttle.py`（需真实实例）

### 31.4 部署影响

1. **默认无需任何操作**：不配 `subscription-key` 时行为与升级前完全一致。
2. **想收紧就配一个随机值**，然后重跑一次检测让产物里的 token 更新。
   配置后需要注意：**api-key 不能再用来拉订阅**，这是刻意的边界。
3. **登录失败 5 次会被封 5 分钟**。若在 Cloudflare 后面部署，
   必须配 `trusted-proxy-ips` 填入 CF 边缘 IP 段，否则所有用户
   会共用同一个来源（反代 IP），容易被一起限流。

### 31.5 第二轮补齐（2026-11-27）

承接第 30 节 P1/P2 清单，把剩余有价值的项修完，并明确**拒绝修**的项及理由。

**已修**：

| 编号 | 项 | 位置 |
|---|---|---|
| M-4 | 保存组配置时校验 URL scheme（`isValidSubURL`），`file://`/`ftp://`/`data:` 等即时 400 | `app/server.go` |
| P1-15 | `/api` 与 `/group` 统一接受 `Authorization: Bearer`，凭据解析抽成 `extractBearerToken` 两处共用 | `app/server.go` + `app/gateway.go` |
| P1-19 | 热重载补 `ensureAPIKey`，避免清空 api-key 后 `/api` 全 401 而 `/group` 用旧 key 的口径撕裂 | `app/config.go` |
| X-5 | 删除死变量 `initAPIKey` / `geneAPIKey`；`getConfig` 停止下发废弃的 `sub_store_path` | `app/server.go` + `frontend/src/api/client.ts` |

**刻意不修（技术债，已评估）**：

1. **会话校验 7 处重复**（`server.go:333/359/451/1394`、`auth_api.go:203/267` 等）。
   已逐处核实：全部是 `VerifySession(cookie)` 返回 `(user, ok)`，只是对 `ok` 的处理不同，
   **口径完全一致，没有不一致导致的漏洞**。抽出公共函数需动 7 处鉴权代码，
   每处都可能引入绕过，风险远大于收益。
2. **`?api_key=` 查询参数别名移除**。会打断现有脚本，属破坏性变更，
   收益（少一个查询参数）不值得。
3. **九条假绿测试全部改造**。工作量巨大；已有 33 条新测试覆盖了核心安全路径
   （订阅隔离 11、限流 7、脱敏 2、URL scheme 2、Bearer 6、热重载 1、双头 3）。

**新增测试**（`app/hardening_round2_test.go`）：
- `TestValidateGroupURLScheme`：10 种 URL 的纯函数判定
- `TestGroupURLSchemeRejectedOnSave`：保存入口真的拒绝（不只是纯函数对）
- `TestAPIAcceptsBearerToken`：6 种头组合
- `TestSubscriptionKeyCannotAccessAPIViaBearer`：开了 Bearer 后隔离仍成立
- `TestDualCredentialHeadersNoBypass`：同时发两种头不能互相顶替
- `TestEnsureAPIKeyOnReload`：热重载后 key 仍非空

**双凭据头的固定顺序**：`X-API-Key` 优先、为空才看 `Authorization`。
若改成「任一命中即放行」，攻击者塞 `X-API-Key: sub-key` + `Bearer: admin-key`
就可能触发错误放行。已用测试固化这个顺序。

### 31.6 补齐 P0 测试缺口（2026-11-27）

报告第 3.2 节点名了 8 个关键覆盖缺口。本喵只补**有安全价值**的三项，
其余（`pendingReload`、worker 池、`CheckGroup`）属检测编排核心，
需要构造完整检测环境，留待专门的测试轮次。

**已补**：

| 缺口 | 测试 | 为什么值得补 |
|---|---|---|
| 会话过期拒绝 | `TestVerifySessionRejectsExpired` | 现有测试全是「刚签发就验」，走不到 `p.Exp < now` 分支。删掉该分支照样全绿，过期机制等于无人守护。构造手法：直接篡改 payload 的 exp 再用凭据自己的 secret 重新签名，这样签名校验能通过，唯一能拒绝它的就是过期判定。 |
| 改名即全下线 | `TestVerifySessionRejectsOtherUsername` | 「payload 用户名与当前凭据不一致即失效」是改名的强制下线机制，此前零覆盖。 |
| 签名篡改 | `TestVerifySessionRejectsTamperedSignature` | 翻转签名末位字符，验证 `hmac.Equal` 真的在比较。 |
| `nodes-view` 不含凭据 | `TestNodesViewNeverLeaksCredentials` | 记忆库第 18 节的安全承诺。`buildNodeViewPayload` 靠**白名单结构体**（只挑 8 个字段）实现隔离，若将来有人加个 `Raw map[string]any` 把整个 map 塞进去，凭据就随前端接口泄露，而旧测试一条都发现不了。测试同时正向断言展示字段仍在（防止白名单收得过紧）。 |
| Bearer 边界解析 | `TestExtractBearerEdge` | `"bearerx"` 必须返回空串。若实现写成 `TrimPrefix(ToLower(h), "bearer")`，任何以 bearer 开头的垃圾串都会被当作凭据参与比对。 |

**仍未覆盖（已知，非本次范围）**：`pendingReload` 语义、`CheckGroup` worker
池取消/背压、`releaseMemory`、`per_group_geography`。这些需要完整检测环境，
属独立测试轮次的工作量。

---

## 32. 节点命名实时预览（2026-11-28）

### 32.1 需求与实现选择

抽屉「命名与打标」分区底部有一张实时预览卡片：改 `unify-name` / `enhanced-tag` /
`node-prefix` / `suffix` 任意一项，三个示例节点的最终名字立刻变。

**为什么是纯前端复刻而不是后端接口**：后端 `updateProxyName` 的命名链是纯字符串拼接，
没有网络、没有状态依赖，复刻成本极低。代价是可能漂移，用**双向注释**守：
`check/check.go` 那段 switch 上方写明「改命名规则必须同步前端预览」，
`namingPreviewCore.js` 上方写明「必须同步后端 updateProxyName」。

### 32.2 三文件分层（重要，别合并）

| 文件 | 职责 | 为什么分开 |
|---|---|---|
| `namingPreviewCore.js` | 纯 JS 实现，无类型无依赖 | 断言脚本可直接 `import` 真实代码，无需剥类型或构建 |
| `namingPreviewCore.d.ts` | 类型声明 | `allowJs` 未开启且 `strict: true`，缺少声明会 TS7016 |
| `namingPreview.ts` | 类型包装 + `namingFieldsFromDraft` 适配 | 组件 import 它，`GroupItem` 双键兜底逻辑收在这里 |

**试过的错误方案（勿重蹈）**：把逻辑写在 `.ts` 里，断言脚本用正则剥类型后求值。
剥了三次仍失败（`): { name; branch }`、`new Map<string, number>()`、返回值注解），
每次补一个正则都像打地鼠。改成纯 `.js` 核心后零剥离、零猜测。

### 32.3 复刻的规则（与后端逐条对应）

优先级顺序**照抄后端 switch**，不是重新排的：
`UnifyName ＞ EnhancedTag ＞ NodePrefix ＞ 保持原名`

| 分支 | 产物 | 后端依据 |
|---|---|---|
| UnifyName | `node-prefix ‖ 组英文名`（**不是 Remark**） | `check.go:1382-1385` |
| EnhancedTag | `node-prefix + 国旗 + (角标 ‖ 国家名+"ˣ") + _N` | `check.go:1390-1391` + `rename.go` |
| NodePrefix 非空 | `node-prefix + 原始名`（不改名、不查位置） | `check.go:1394` |
| 全关 | 原始名 | — |

之后统一拼 `\|suffix`，但 **UnifyName 时跳过**（后端 `check.go:1506` 的
`if !UnifyName`，是真实行为不是预览简化）。最后模拟 `RenameDuplicateNodes` 补 `-2`、`-3`。

**国旗算法与后端 `CountryCodeToFlag` 一致**：两字母转区域指示符（U+1F1E6 + 字母序号），
非法输入返回海盗旗 `🏴‍☠`（`len != 2` 分支）。

### 32.4 预览刻意不展示的东西（诚实边界）

- **序号只展示形态，不展示真值**：真实序号来自检测时全局计数器（每组开始前
  `ResetRenameCounter`），预览假定从 1 起算。卡片上有这句说明。
- **不展示速度/平台/ISP 标签**：那是探测结果，预览无法知道，假装知道比不展示更糟。

### 32.5 验证方式

```
cd frontend && node scripts/check-naming-preview.mjs
```
23 条断言，覆盖四个分支 + 后缀被 UnifyName 吞掉 + 序号连续推进 + count 上下限
+ 未登记国家退回海盗旗。**被测对象是真实代码**（直接 import `namingPreviewCore.js`），
不是第二份等价实现。

已知既有红灯（与本次无关）：`App.tsx` 的 `lucide-react` `Github` 图标
（v1.82.0 已改名）、`main.tsx` 的 CSS side-effect import 缺声明。
这两条让 `npm run build` 的 `tsc` 步骤非零，但 `vite build` 正常。

## 33. 每组默认永久分享链接（2026-11-28）

### 33.1 承诺与实体

每个组**恰好一条**默认分享：永不过期（`ExpiresAt` 零值）、全文件（`Files` 空）、
**只能停用不能删除**。数据模型只加了一个 `Default bool` 字段——「永久+全文件」
现有语义已覆盖，不需要新逻辑。

### 33.2 三个挂载时机与顺序（顺序不可换）

| 时机 | 位置 | 动作 |
|---|---|---|
| 启动 | `App.Initialize()` 里 `ensureAuth` 之后 | `EnsureDefaultShares(groupNames())` |
| 保存组配置 | `saveGroupsHandler` 落盘并重载之后 | `SyncSharesWithGroups(组列表, renames)` |
| 删除组 | 同上（组不在新列表里 → PruneDefaults 清理） | — |

`SyncSharesWithGroups` 内部顺序**必须**是：
```
改名迁移 → 剔除已删组的默认分享 → 为（新增的）组补齐
```
颠倒会把一次改名拆成「删旧默认 + 建新默认」，分享码换了，老链接死掉。
回归测试 `TestSyncSharesWithGroupsRenameThenPruneOrder` 固定这条。

### 33.3 改名同步必须是显式清单，不能推断

前端 `GroupsView` 在**抽屉确认改名那一刻**记下 `旧名 → 新名`（`pendingRenames` ref），
保存时作为 `renames` 数组提交。后端只按这份清单执行 `MigrateGroupName`。

**为什么不靠比对前后列表推断**：删掉 A、加上 B 在数据上与「A 改名为 B」完全同形。
猜错就是把 A 的默认分享改挂到无关的 B 上，已发出去的链接指向错误的组。

细节：
- 用**旧组名**做 key 而非下标（删组会让下标移位，改名之前组名是稳定的）。
- 链式改名 A→B→C 收敛成 A→C（找哪个 key 的终点是 oldN 就续上）。
- 目标组已不存在（改完又删）的条目在提交时丢弃——分享该随组消失，不该迁移。
- 保存失败时不清 `pendingRenames` 与 `dirty`，下次重试还要用。

### 33.4 只能停用不能删

前后端**双重**守住，不只藏按钮：
- `deleteShareHandler` 检查 `sh.Default` 直接 400，带明确文案
  「默认分享不能删除，请使用停用开关」。
- `GroupSharesPanel` 的删除按钮对该项 `disabled` + tooltip。

`EnsureDefaultShares` **不会**把用户停用的默认分享重新启用：停用是用户表达
「我不想分享这个组」的唯一手段，擅自重启等于剥夺这个手段。
回归 `TestEnsureDefaultSharesKeepsDisabledState`。

### 33.5 手动分享不受影响

- 改名迁移只动 `Default` 项。手动分享不跟随——用户建它是为了自己引用。
- `PruneDefaults` 只删 `Default` 项。组没了，用户的手动分享仍保留在列表里。
- 回归 `TestMigrateGroupNameIgnoresManualShares` / `TestPruneDefaultsDeletesOnlyDefaultOfRemovedGroup`。

### 33.6 测试基础设施的坑（重要）

`NewShareStore()` 会读真实 `output/shares.json`，用它写测试有双重问题：
测试之间共享磁盘状态、且会往仓库 output 目录写数据。

`app/share_default_test.go` 用 `newMemStore(t)` 构造隔离 store（`t.TempDir()` 作落盘位置），
handler 类测试再用 `useTestStore(t, s)` 把全局单例临时指过去并 `t.Cleanup` 还原。

**踩过的实例**：第一版测试用 `NewShareStore()`，`TestPruneDefaults` 断言「只删 1 条」
实际删了 5 条——全是前几个测试留下的默认分享。这类失败看起来像逻辑错，实际是测试隔离没做。

### 33.7 验证

```
CGO_ENABLED=1 CC=C:/msys64/ucrt64/bin/gcc.exe go test ./app/ -run 'TestEnsureDefault|TestMigrateGroup|TestPruneDefaults|TestSyncShares|TestDeleteShareHandlerRejectsDefault'
```
8 条全绿（约 52 秒）。

### 33.8 测试环境注意（Windows 上跑全量 app 包会超时）

`go test ./app/` 全量在本机 **跑不完**：`TestLoginSuccessResetsCounter`
（`app/login_throttle_test.go`）要多次跑 bcrypt cost 12，单条就吃掉大量时间，
整包 600 秒以上仍不结束。这是既有测试的固有成本，不是本次改动引入的。

验证本功能时**必须用 `-run` 精确筛选**，否则会被无关的慢测试拖到超时，
看到 `FAIL ... 627.211s` 会误判成自己的改动有问题。

---

## 34. 深度验证中发现并修复的三个真实缺陷（2026-11-29）

> 本轮不只是跑测试，是对抗性验证——构造了伪造输入与并发场景，抓出三个
> 只在边界条件下才现形的缺陷。全部已修，并各自留了回归测试。

### 34.1 伪造 renames 能劫持别的组的默认分享（跨组数据泄漏）

**怎么发现的**：写完 `SyncSharesWithGroups` 后问自己「如果 renames 里的 old
指向一个仍然存在的组会怎样」，构造测试即失败。

**后果**：`{Old: "B", New: "A"}` 谎称「B 改名为 A」，而 B 明明还在配置里。
旧实现照办，把 B 正在用的默认分享改挂到 A，于是：
- B 的老链接开始返回 A 的节点（**跨组内容泄漏**）
- B 被 Ensure 补建一条新的默认分享，码变了，B 的老链接彻底失效

**修法**：`validRename` 在迁移前校验两条判据，任一不满足就拒绝并打警告：
```
旧组必须已从配置消失（否则不是改名，是劫持）
新组必须真的在配置里（否则分享变孤儿）
```
回归：`TestSyncSharesRejectsForgedRenameOfLiveGroup`、
`TestSyncSharesIgnoresRenameToMissingGroup`。

### 34.2 预览的国旗算法照抄后端，但 JS 与 Go 的 len 语义不同

**怎么发现的**：写后端/前端对照测试时用中文名调用 `Rename("香港", ...)`，
期望 🇭🇰 却得到海盗旗——由此反查出前端同一处判断也有 bug。

**两边的差异**：
| | Go `len("火星")` | JS `"火星".length` |
|---|---|---|
| 结果 | 6（字节数） → 判非法 → 海盗旗 | 2（UTF-16 码元） → **判合法 → 算出乱码 𦈐𥟄** |

前端照抄 `code.length !== 2` 会把中文名误判成合法国家码。

**修法**：判据改成 `/^[A-Za-z]{2}$/`，表达后端真正想要的语义（两个 ASCII 字母），
而不是照抄一个在 JS 里含义不同的长度检查。

### 34.3 预览的输入模型比后端多了一层后端没有的映射

**怎么发现的**：34.2 的排查中发现后端 `res.Country` 实际是 `"IT"`/`"TH"` 这种
**两字母代码**（真实产物 `🇮🇹IT²_1` 为证），不是中文名。

前端预览原先接受「香港」再内部映射成 `HK`——**后端根本没有这层映射**。
结果碰巧一样，但这是个隐藏漂移点：一旦后端改了代码来源，预览仍靠自己的
中文映射表「算对」，反而更危险。

**修法**：预览输入契约改成与后端一致（收两字母代码），删掉整张中文映射表，
抽屉调用处传 `country: 'HK'`。断言脚本同步改成代码输入。

### 34.4 一条测试自身写错（不是实现错）

首次对照测试用 `{"香港", "HK¹", true}` 期望 `🇭🇰HK¹_1`，失败。
**这是测试写错了输入类型，不是 Rename 有 bug**——后端契约本就要求两字母代码。
改正输入后 8 条对照全过。教训：写契约测试前先确认被调函数的真实输入形态，
否则会把自己写错的期望当成实现缺陷。

### 34.5 并发一致性（实测通过，无缺陷）

`SyncSharesWithGroups` 由三个独立加锁的方法组成，中间有瞬时状态。
构造 200 轮「改名 + 删组 + 补齐」与两个并发读者检查「同一组不能出现两条默认分享」，
全程无违规。测试结构本身也踩过坑：先 `close(stop)` 再等写者会让读者立刻退出、
等于没测，且 `t.TempDir` 清理时报目录非空——正确顺序是
**写者 wait → close(stop) → 读者 wait**。

### 34.6 本轮验证矩阵

| 组 | 项 | 结果 |
|---|---|---|
| 安全 | 伪造 renames 劫持 | 已修，测试通过 |
| 安全 | 改名到不存在组 | 已修，测试通过 |
| 契约 | 后端 Rename vs 前端预览（8 种输入） | 全一致 |
| 契约 | JS 与 Go 的字符串长度语义差 | 已修 |
| 并发 | 200 轮改名 + 2 读者不变式检查 | 无违规 |
| 幂等 | 连跑 3 次 Ensure 码不变 | 通过 |
| UI | 预览卡片渲染 / 开关即时联动 | 浏览器实测通过 |
| UI | 默认分享徽章 / 删除按钮禁用 | 浏览器实测通过 |

---

## 35. 全仓深度审查（2026-11-29，三轮委派协议）

### 35.1 环境限制：只能走 antigravity 通道

本次审查在 T3 Code 环境下派子代理，**`claudeAgent` 的三个高端模型全部不可用**：

| provider | 模型 | 结果 |
|:---|:---|:---|
| `claudeAgent` | `claude-opus-5-5` | 400「requires adaptive thinking」，传不传 `effort` 都一样 |
| `claudeAgent` | `claude-sonnet-5-5` | 503「No available channel」 |
| `claudeAgent` | `claude-fable-5-2` | 503「No available channel」 |
| **`antigravity`** | **`claude-sonnet-4-6`** | **可用，但个人配额极易耗尽**（6 路跑一半即报 quota reached，重置需 5 小时） |
| `codex` | `gpt-5.6-sol` | 503 —— 被映射到 `muse-spark-1.2-contributor-max`，该模型渠道池空 |
| **`opencode`** | **`opencode/beam-free`** | **可用，实测可并行 4 路，首选** |

**根因**：`claudeAgent` 与 `codex` 最终都打到同一个 NewAPI 网关
（`http://127.0.0.1:15726/v1/responses` → `api.wenxi.dev`），
而网关里这些模型的渠道池是空的。换 provider 常常只是换了个名字，底层 channel 一样缺。

派工首选 **`providerInstanceId: "opencode"`**，不指定 model。
**不要再逐个试 claudeAgent / codex**，它们共享同一个空渠道池。
antigravity 若要指定推理强度用 `options: {"thought_level": "high"}`；opencode 不需要 options。

**识别特征**：整批代理几乎同时 `failed`，且每条末句完全相同 ——
这是通道问题，不是任务书写错，**不要为此改写任务内容重试**。

### 35.2 基线（先跑，用于归因）

```
CGO_ENABLED=1 CC=C:/msys64/ucrt64/bin/gcc.exe go build ./...   → 退出码 0
go vet ./app ./check ./proxy ./save ./utils ./config ./converter/... → 退出码 0
```

编译与静态检查全绿，因此本轮所有发现都不是「本来就编译不过」的噪音。

### 35.3 第一轮已核实的三条结论

**A. [P2] 改密日志用了 `c.ClientIP()` 而非 `getClientIP()`**
`app/auth_api.go:283` 与 `:302`。同文件 L45-50 的注释白纸黑字写着
「来源必须用 `getClientIP()` 而不是 gin 的 `c.ClientIP()`」——限流认一个 IP、
日志记另一个，事后取证对不上。后果是日志污染，**不是鉴权绕过**，故降为 P2。

**B. [P2] `updateConfig` 是无锁的读-改-写，叠加 `writeFileAtomic` 固定 `.tmp` 名**
`app/server.go:636-695` 从读盘(L667)到原子写(L691)全程无任何 mutex
（`app/server.go` 内 `sync.Mutex` / `.Lock()` 零命中），
`app/atomicfile.go:24` 的临时文件名固定为 `base+".tmp"`。
两条并发 `POST /api/config` 会在同一临时文件上互覆。
**根因不是 `.tmp`，而是缺 CAS**：即便文件名唯一，后写者仍会静默覆盖先写者。
实际触发需要两个管理员同时保存，单管理员模型下概率低，故 P2 而非 P1。
修法优先级：先加写配置的互斥锁（覆盖面最大），再谈唯一临时名。

**C. [误报] `loginThrottle.allow()` 窗口到期清零计数导致限流失效**
`app/login_throttle.go:74-78`。报告称「每 10 分钟可重置计数无限续杯」。
**实测读代码：不成立。** `allow()` L66 先判 `now.Before(st.blockedUntil)` 直接拒，
封禁是独立于计数的第二道闸，不随 `firstFailure` 过期而解除。
`fail()` L100-107 在 `failures >= 5` 时设 `blockedUntil = now+5min`，
攻击者按「每次送 4 次、等 10 分钟」的节奏永远触发不了封禁。
把「窗口滑动」误读成「封禁被清除」是这类误报的典型形态。

### 35.4 一条我自己的误读（记下来防再犯）

我曾怀疑 `config.go:56` 的 `return app.loadConfig()` 会无限递归到栈溢出。
**读 `tryRecoverFromBackup` 后证伪**：L92-97 会先验证备份自身能否解析，
不能解析就 `return false, ""`，坏备份不会触发恢复，递归最多 2 层。

教训：**递归怀疑必须先看终止条件的实现，不能只看调用点**。
这也说明第三轮独立复核判断本身是必要的——不只是复核代理的结论，
也要复核总控自己的结论。

### 35.5 总控自行顺序审查的发现（代理通道不可用后的替代方案）

由于本环境所有非 antigravity 通道都打到同一个空渠道池，
总控改为自行顺序审查。已完成三条：

**D. [P2] `callback.go` 的回调脚本白名单存在 TOCTOU 窗口**
`utils/callback.go:42` 用 `EvalSymlinks` 解析出 `realScript` 做白名单检查，
但 L98/L108/L111/L118 执行时用的却是词法路径 `absPath` 或原始 `callbackScript`。
检查与执行用的不是同一个路径：在 L52 检查通过后、L98 执行前，
把 `output/x.bat` 换成指向任意程序的软链即可绕过。
该段注释自称「修掉 RCE 链（CRITICAL）」，说明作者认为这是高价值防线，
因此这个残留漏洞值得修。修法：`exec.Command(realScript)`，检查与执行同路径。

**E. [P3] `converter/processor/resolve.go` 的 `argInt` 字符串分支实现冗余且不可靠**
L126-130 先用 `fmt.Sscanf(v, "%d", new(int))` 只验格式（结果立即丢弃），
再第二次 `Sscanf` 扫进 `out` 且不检查 err。第二次失败时 `out` 保持零值返回 0。
当前调用方 `concurrent` 有 `<=0 则取 8` 的兜底掩盖了它，
但这是靠调用方防御而非工具函数本身正确。正确写法是单次扫描并检查 err。

**F. [P3] `resolveWithTimeout` 的超时管不住解析 goroutine**
`resolve.go:100-109` 用 `time.After(5s)` 返回，但内部 goroutine 要等
`net.LookupHost` 自己返回才退出。缓冲 1 防止了永久阻塞，却没有上限：
配置慢 DNS 时几百个节点会堆出几百个滞留 goroutine。

**G. [P2] `restoreRedactedSecrets` 对重复敏感键只取第一处的磁盘值**
`app/server.go:605` 用 `re.FindStringSubmatch(onDisk)` 只取**第一个**匹配，
L612 却把提交内容里**所有**占位符都替换成这一个值。
若同一敏感键在配置里出现多次且值不同（最典型是多个组的 `share-password`，
或两套 `s3-access-key`），后几处会被静默改成第一处的值，UI 仍显示保存成功。
不是安全漏洞，是数据正确性缺陷。顶层单例键（api-key 等）不受影响，故 P2 非 P1。
修法：按出现顺序成对还原，或对多值键显式拒绝并要求逐项保存。

### 35.6 已证伪的两条（避免后人重复怀疑）

- `check/check.go:1135` 与 `:1359` 的 `&http.Client{}` 看似无超时，
  实际是多行写法，`Timeout` 在后续行，**有超时**。单行 grep 会误判。
- `converter/script` 的 goja 沙箱**未接入生产链路**
  （`engine.go:3-7` 明示，全仓 grep 确认只被自身测试引用）。
  其「`while(true)` 无法中断」「`$http.get` 无 SSRF 防护」两条当前不可达，
  但注释已列明接入生产前必须补的两件事，属正确的风险隔离，不是缺陷。

### 35.7 已确认兑现的两条安全承诺（本轮亲自复核）

**SSRF 防护：真实到位。** `proxy/fetch.go:586` 的 `guardDialer` 用
`net.Dialer.Control` 在**实际连接建立前**检查，拿到的是已解析的 `IP:port`，
因此 DNS rebinding 没有时间窗口；白名单按 `host:port` 精确匹配，
避开「放行 127.0.0.1 全端口」的经典坑；`IsLoopback / IsPrivate /
IsUnspecified / IsLinkLocal*` 四类全覆盖。

**YAML 别名炸弹：真实到位，且修得比文档更彻底。**
`proxy/parse/stream.go:82-90` 在整体解析前先 `hasYamlAlias(data)`，
命中即 `generic = nil` **完全不进整体解析**，由上层行级解析兜底。
L75-80 的注释记录了这段历史：此前分块解析遇别名会「退回整体解析」，
而退回的正是会被撑爆的那条路——**方向是反的**。这类「不只记现状、
还记之前错在哪、错的方向是什么」的注释方式值得保留。

### 35.8 本轮账目：误报率接近一半

| 类别 | 条目 |
|:---|:---|
| 真发现（6） | A 日志 IP（P2）、B 配置无锁读改写（P2）、D callback TOCTOU（P2）、E argInt 双扫描（P3）、F goroutine 滞留（P3）、G 重复键还原（P2） |
| 误报/误判（5） | C 登录限流窗口（代理误报）、config.go 递归（总控误判）、check.go 两处 client（总控误判）、mediaCheck ctx（总控误判）、goja 沙箱（不可达） |
| 已兑现承诺（2） | SSRF guardDialer、YAML 别名防护 |

**5/11 ≈ 45% 的条目在复核后被推翻。**
这个数字是本节最重要的产出：它证明「代理报的必须复核」不是谨慎，是必需；
也证明「看起来可疑」与「真是缺陷」之间，差着一次完整的代码阅读。

### 35.9 第二轮：opencode 通道完成的 L17（converter 脚本引擎）

通道探索的意外收获：`opencode`（`opencode/beam-free`）可用，完成了 L17。
该报告 9 条发现，总控逐条复核后 **0 条误报**，但 2 条严重度判断不准。

**关键认知修正**（比我原先的判断更准确）：
原判「goja 沙箱未接入生产所以不可达」。复核后补充：
`converter/script` 的 `init()` 会注册 `processor.ScriptHandler` / `InputHandler`，
**任何未来 import 都会启用脚本执行**。因此它不是死代码，是**上膛的枪**——
两条 P1（无超时、无 SSRF 防护）必须按 P1 处理，只是触发时机取决于何时接入。

| 条目 | 报告原判 | 复核结论 |
|:---|:---|:---|
| `RunString` 无 Interrupt/超时 | P1 | **P1 保留** |
| `ProxyUtils.download` 无 SSRF 防护（绕过 guardDialer） | P1 | **P1 保留** |
| 无内存上限（`new Array(1e9)` 可 OOM） | P2 | P2 保留 |
| `console` 无节流，可刷爆日志 | P2 | P2 保留 |
| `artifactProvider` 包级变量无同步 | P2 | P2 保留 |
| `isIPv4`/`isIPv6` 只按字符计数 | P3 | **升 P2** |
| `$substore` 注释称「已实现（部分）」但未注入 | P3 | P3 确认 |
| `isFunctionForm` 纯子串匹配 | P3 | P3 确认，后果轻于报告 |
| `runFunctionForm` 静默跳过非 map 项 | P3 | P3 确认，修法缩小为加日志 |

**升级理由（`isIPv4`/`isIPv6`）**：`proxyutils.go:47-51` 用
`strings.Count(s, ".") == 3` 与 `strings.Contains(s, ":")` 判定 IP。
`"host:port"`、`"http://x"` 都会被判成 IPv6，`"..."` 会被判成 IPv4。
官方语义是「判断这是不是 IP」，脚本据此决定要不要做域名解析，
判错会直接改变脚本行为，属契约不一致而非单纯判断不准。修法：统一换 `net.ParseIP`。

**降级理由（`runFunctionForm`）**：L122-150 有四重兜底，
脚本出错 / 导出失败 / 返回值非数组，全部 `return ps` 原样保留，
只有拿到合法数组才继续。整体方向正确，仅「数组内非 map 项被跳过且无日志」
这一点需要补一条 Warn。

**另一条重要发现（`isFunctionForm` 的实际后果比报告轻）**：
误判走错分支时，`runQuickForm`（L92-96）与 `runFunctionForm`（L135-139）
遇异常**都返回原节点**，因此不会丢数据，最差是「该生效的改写没生效」。

### 35.10 第二轮：opencode 通道完成的 L19（前端分组视图族）

报告 2 条 P1、5 条 P2、5 条 P3。总控亲验两条 P1，**均确认可复现**。

**H. [P1 确认] 抽屉草稿被父级 `groups` 变更静默重置**
`GroupDetailDrawer.tsx:131` 的 effect 依赖数组含 `groups`：
```
}, [open, selfIdx, groups]);
```
`GroupsView` 每改一次组（切启用开关、拖拽排序、批量启停）都会 `setGroups(...)`
产生新引用，于是抽屉打开期间该 effect 重跑，执行
`setDraft(init)` + `setBaseline(JSON.stringify(init))`（L123-124）。
后果：用户正在输入的未保存内容全部丢失，且 `baseline` 同步重置使
`dirty`（L219）归零——**「未保存」标记与 Esc 拦截一并失效**。
修法：依赖改为 `[open]`，用 ref 缓存打开瞬间的初始组；
或加 `if (!open) return` 并在 `open` 由 false→true 时才初始化。

**I. [P1 确认] 删除分组后面板下标悬空，渲染抛 TypeError 白屏**
`GroupsView.tsx:134-141` 的 `handleDelete` 只执行 `setDetailIdx(null)`，
未清理 `nodesIdx` / `sharesIdx`。而 L192-194 直接索引：
```
const nodesName = nodesIdx !== null ? getGroupName(groups[nodesIdx]) : '';
const sharesName = sharesIdx !== null ? getGroupName(groups[sharesIdx]) : '';
```
删除后 `groups` 变短，下标越界得到 `undefined`，`getGroupName` 读 `.Name`
抛 TypeError。修法：`handleDelete` 同步 `setNodesIdx(null)`、`setSharesIdx(null)`。

**J. [P2] 前端改名清单只校验「目标存在」，未对齐后端 `validRename`**
`GroupsView.tsx:174` 只 `.filter(([, to]) => liveNames.has(to))`，
而后端（§34.1）要求「旧组必须已消失 + 新组必须存在」两条。
缺前者属纵深防御少一层；后端会拒绝并告警，故实际风险低。
修法：补 `.filter(([old]) => !liveNames.has(old.trim()))`。

其余 P2/P3（保存无重入保护、切换失败后 dirty 未回滚、
ExportDialog 缺 dialog 语义、NumericSpinner 可访问名泛化、
表格行用下标作 key）均为真实但影响面小的问题，已记录在案待后续处理。

---

## 36. 2026-11-30 三轮深度审查与 30 项修复

> 三联验证：9 分区并行审（每区双通道）× 对抗验证（专去证伪）× 我逐条复核。
> 完整证据链在 `.omo/review/`（`ORCHESTRATOR-FINDINGS.md` / `FIX-LEDGER.md` /
> `round2-*.md`）。本节只记「改了什么、为什么、以后别再犯什么」。

### 36.1 四个 P0（全部已修）

| 编号 | 缺陷 | 根因 |
|---|---|---|
| **C-32** | 管理凭据明文发给任意第三方订阅源 | `isLocalRequest` 把 `u.Hostname()`（**裸主机名**）传给 `utils.IsLocalURL`。`url.Parse("evil.example.com")` 的 `Host=""`、主机名在 `Path` 里，`Hostname()` 返回**空串** → 命中 `IsLocalURL` 的 `host==""` 分支 → 恒 true |
| **C-33** | YAML 别名绕过 → 1KB 订阅撑爆 11GB | 别名防护只覆盖整体 Unmarshal；行级解析器 `ParseYamlFlowList` / `ExtractAndParseProxies` 无检测。goccy 展开别名是**共享引用**（Unmarshal 不涨），但落盘 `yaml.Marshal` 无法共享、必须逐份写出 |
| **C-30** | 迁移写出重复键 + 跨块误删后续组 | `rewriteRenameNode` 只向后扫、无块边界。一个函数两个 bug：前面有 `enhanced-tag` 就写重复键（服务起不来）；扫到文件末尾就删掉后续所有组的 `enhanced-tag` |
| **C-28** | 私网拦截拦的是「请求目标」而非「节点 server」 | `DialContext` 收到的 `addr` 恒为 `gstatic.com:443`（`CheckAliveWithFallback` 的固定目标），节点 server 由 mihomo 内部拨。`allow-private-targets` 自加入以来**从未生效** |

### 36.2 十条 P1 的关键认知

- **C-26** `/group/:name/*filepath` **无文件白名单**，订阅 token 可拉 `history.yaml`，
  内含上游机场的完整订阅 URL。与 `shareAllowedFiles` 同一原则必须在**每个对外出口**都守。
- **C-27** `/api/auth/logout` 在**匿名组**且内部不校验会话就轮换 `session_secret` →
  任何人循环调用可永久踢掉管理员。注释把 logout 和 login 归为「都需要匿名」是错的：
  登出时浏览器手里本来就有 Cookie，校验它零成本。
- **C-34** `system-proxy` 在按组架构下**永不生效**：唯一设置 `IsSysProxyAvailable` 的
  `initEnvironment` 只被零调用的 `GetProxies` 调用。
- **C-15** 行式格式（surge/loon/qx/egern）的名称含换行会**凭空注入整条伪造代理行**；
  含 `=` 会让自家 parser 在第一个 `=` 处切断（机场真实命名 `HK05=Premium` 触发）。

### 36.3 三个「我自己的修复也是错的」——必须记住

1. **用 `IsLocalURL(u.String())` 修 C-32 是错的**。该函数在 DNS 解析失败时
   **保守返回 true**（`utils/proxy.go:93`），无 DNS 环境下所有公网 URL 都被判成本机，
   组间引用的 5 个测试子用例全部失败。正解：**纯文本**判定本机字面量
   （`localhost`/`127.0.0.1`/`::1`/`0.0.0.0`）+ 端口必须等于监听端口。
   → **教训：修安全缺陷时不要复用带「保守失败」语义的既有函数，它的失败方向可能正好相反。**

2. **用 `curIndent <= indent` 作 YAML 块边界是错的**。同缩进的兄弟键属于**同一个块**
   （`hasKeyAtIndent:792` 用的是 `< indent`）。用 `<=` 会让块内只剩目标键自己，
   去重永远不命中。

3. **变量名 `url` 会遮蔽 `net/url` 包名**。`url.QueryEscape` 报
   `undefined (type string has no field or method)`。

### 36.4 25% 的误报率（15/60）

误报集中在四类，识别方法写在记忆库 `adversarial-review-false-positive-rate`：

| 类型 | 本轮实例 |
|---|---|
| 设计选择当缺陷 | `enable-web-ui:false` 仍开 `/api`（文档明写「仅启动订阅服务相关接口」） |
| 正确实现当缺陷 | `WithNewCredentials` 值拷贝 + 整体替换（§34 已记录的正确模式） |
| 风格偏好当缺陷 | `key={idx}`（改用组名在编辑期间临时重名时反而产生重复 key） |
| 夸大影响面 | `fetching` 泄漏但前端**全程不读**；`check_success_limit` 前端**不渲染** |

**总控自己的结论同样要复核**。本轮我采信了子代理的错误前提
（「`PathEscape` 不转义逗号」），实测 `url.PathEscape(",") == "%2C"` —— 确实转义。

### 36.5 新增的回归测试（防止修复被回退）

```
app/fixes_20261130_test.go             迁移不破坏组配置（3 个场景）
proxy/local_request_test.go            第三方域名不外发凭据 + 本机端点仍放行
converter/producer/line_escape_test.go 行式格式注入防护 + 正常值不误伤
```

### 36.6 刻意不修（避免后人重复「发现」）

`save-method` 零消费死代码（§18）、`unique_ips` 重启后退化、
`updateConfig` 无锁读改写、`converter/parser|processor|script` 三包的潜伏缺陷
（**零生产引用**）、sing-box 忽略 `IncludeUnsupportedProxy`。
理由与复核证据见 `.omo/review/FIX-LEDGER.md`。

### 36.7 补修：对抗验证通道带回的 6 条（2026-11-30 晚）

第一轮 3 个 opencode 通道因 TLS/地区封锁失败，重派后带回的线索核实如下。

**真缺陷（已修）**：

| 编号 | 缺陷 | 关键点 |
|---|---|---|
| **C-38** | ticker/interval 数据竞争 | `if ticker != nil` 与 `.Reset()` 之间 `setTimer` 可置 nil → nil panic。**race detector 实锤**。加 `timerMu`，所有临界区短且无嵌套（`setTimer` 解锁后才可能调 `useIntervalTimer`） |
| **C-39** | 包级 lastNotify / isSysProxy / latestVersion 无锁 | 启动探测与定时任务并发读写；`/api/version` 无锁读。`lastNotify` 加 mu、`isSysProxy` 改 `atomic.Bool`、`latestVersion` 改 `atomic.Value` |
| **C-40** | `@every` / `@daily` 让「下次检测时间」算错 | 调度器带 `cron.Descriptor` 能跑，但 `nextCronTime` 只切 5/6 字段 → 描述符返回 false → 日志与 `/sub-info` 的 expire 全按 CheckInterval 算 |
| **C-41** | `migrateConfig` 写前不校验输出 | **这才是「迁移写出重复键毁配置」能发生的真正原因**。补 `yaml.Unmarshal` 预检 + `writeFileAtomic` |
| **C-36** | CI 的 build-arg 被静默丢弃 | `docker.yml` 传 `VERSION`/`GITHUB_SHA` 但 Dockerfile 无 `ARG` → 镜像永远 `dev-unknown` |
| **C-37** | `.dockerignore` 没排除运行时凭据 | `config/` 下有 `auth.json`(password_hash+session_secret)、`config.yaml`(api-key)、4 个 `.bak`、9.4MB 日志。原规则的 `config.yaml` 只匹配仓库根 |

**C-37 的踩坑**（值得记住）：第一版我写了 `config/`，但那目录里有
`config.go` / `group.go` **源代码**，整体排除会让 `go build` 直接失败。
`.dockerignore` 必须精确到文件。

**核实为假阳性（不修）**：
- **构建产物入库**：`subctl.exe` / `.build-astryx-latest.log` 已被
  `.gitignore` 的 `*.exe` / `*.log` 覆盖，`git status` 干净。
- **`login.js` 的 `loginBtn` 空引用**：`login.html:81` 与 `setup.html:98`
  都有 `id="login-button"`。

**C-41 的教训**：我第一版注释里写了「已做过 YAML 校验」，核实后发现**并没有**。
差点留下假注释。**写注释声称某事已做时，必须回到代码确认它真的做了。**

### 36.8 第三轮补修（2026-12-01）：从中断通道的 partial 结论里挖出的 3 条

两条 opencode 通道被中断，但留下了 partial 结论。逐条核实后 3 条成立：

| 编号 | 缺陷 | 关键点 |
|---|---|---|
| **C-42** | `hasDatePlaceholder` 裸子串匹配 | 对整个 URL 扫 `"mm"/"dd"/"yy"/"day"/"month"`，而 `dateRegexes` 才是权威定义（占位符必须带 `${ymd}`/`%Y%m%d` 这类标记）。实测 5 个真实订阅里 4 个被误判 → ① fatal 短路失效，404 仍对所有代理策略重试白等超时 ② 全部失败返回 `ErrIgnore`，**真实网络错误被记成「日期占位符不可用」** |
| **C-43** | `ExtractAndParseProxies` scanner 无 Buffer | 同文件另三处都有 2~4MB Buffer，只这里漏。默认 64KB 上限，base64 长行一超，后续所有 `proxies:` 块**静默消失且零日志**（从不检查 `scanner.Err()`） |
| **C-44** | 抽屉「放弃改动」永不关闭 | `if (d && dirty) { setWarn(true); return; }` —— 注释说「走 requestClose」而**该函数不存在**。叠加 Esc 被 preventDefault 拦截、遮罩有 `!dirty` 守卫，**用户被困在抽屉里**，只能保存或删组 |

**三条共性教训**：都是「注释描述了一个正确的意图，代码没跟上」。
修 C-44 时我特意核实了 `requestClose` 是否真的存在（grep 零命中）——
与 §36.7 的 C-41 同一类陷阱：**别信注释，回代码确认**。

**另外两条是假阳性，勿重复怀疑**：
- 「`converter/script` 包不编译」（报 P0）：实测 `go build ./converter/script/` = 0，
  `injectScriptGlobals` 在 `globals.go:28`、`processor.Input` 在 `input.go:11`。
  该通道是**在工作树被清空的窗口期**跑的编译，看到的是残缺文件。
  → **教训**：`go build` 报「未定义 X」时，先确认 X 所在的文件在不在磁盘上。
- 「裸主机名白名单无端口校验」：**生产死分支**，`dialGuardAllowlist` 只写 `host:port`。


### 36.9 第四轮：3 路原生子代理复核，抓出我自己引入的 6 个问题

2026-12-01 按主人指示改用原生 Claude Code 子代理（不再用 opencode，
因为 opencode 地区封锁/TLS 失败率高）。三路分别审：
save/check 产物一致性、app 并发与生命周期、**本轮 54 处修复的质量**。

**第六条最重要**：子代理的价值不在找新缺陷，而在**把我的修复质量审一遍**。

#### 我引入的 6 个问题

| # | 缺陷 | 我的哪次修复 | 修正 |
|---|---|---|---|
| 1 | `groupFileAllowed` 连 `mihomo.yaml` 也拒了 | C-26 白名单（照搬了「分享」场景的窄名单） | 放行 mihomo，仍拒 history |
| 2 | `defer recover()` 写在 goroutine 顶层 | C-29 | 下沉到 `checkAlive` / `CheckSpeed` / `updateProxyName` |
| 3 | `rewriteRenameNode` 块边界用 `<=` | C-30 | 改 `<`（同缩进兄弟键属同一块） |
| 4 | **`configureTrustedProxies` 无锁重建包级 map** | C-8 热重载刷新 | `atomic.Value` 不可变快照 |
| 5 | `sanitizeLineValue` 的 `%2C` 碰撞 | C-15 | 先 `%`→`%25` 再转逗号 |
| 6 | **`SaveGroup` 零可用守卫修过头** | C-16 | 见下 |

#### #4 是进程级崩溃，机理值得记

我把它加进 `onConfigChange` 之后就有了并发：保存配置的 goroutine
正在 `make` 新 map 并逐条插入，同时到达的请求在 `isTrustedProxy` 里
读同一个 map → Go 运行时 `fatal error: concurrent map read and map write`，
**进程直接退出，无法 recover**。修复前它只在启动写一次，所以是我引入的。

#### #6 连错两次，最终判据是「文件是否已存在」

第一次：守卫写在函数入口直接 `return` → `TestSaveGroupAllSkipped` 报
`all-raw.yaml 缺失`。**测试是对的**——全 skipped 的组里 all-raw.yaml
本该保留全部原始节点（「取消过滤即可恢复」是它的设计语义）。

第二次：改成跳过 `writeGroupYAML` → 仍然失败，因为测试断言
「all.yaml 存在且 `proxies: []`」，而新组首轮全 skipped 时磁盘上压根没有该文件，
跳过会让 `/group/<name>/all.yaml` 永远 404。

第三次（正确）：`skipPrimaryArtifacts && allYamlExists`
—— 只有**已有文件**才跳过覆盖；不存在时正常写出空列表。

**语义分层（改 save 时照这张表核对）**：
| 产物 | 代表什么 | 零可用时 |
|---|---|---|
| `all.yaml` / `mihomo.yaml` | 当前可用集，客户端直用 | 已有文件→不覆盖；不存在→写空列表 |
| `all-raw` / `nodes-view` / `history` | 原始池与内部视图 | 照常写 |

#### 一条刻意不修的 P1（架构级）

`*config.GlobalConfig = newConfig` **整结构逐字段覆盖、完全无锁**
（`app/config.go:60`，且 `app/config.go`/`app/server.go` 零 RWMutex）。
检测 goroutine 并发读其中的 `NameServer` 切片与 `ProxyServerNameserverPolicy` map
→ 同样可能触发运行时 fatal。

**不修理由**：修它要把全局配置改成 `atomic.Pointer[Config]` 或加 RWMutex，
动到几十处 `config.GlobalConfig.X` 读取点，风险远高于收益。这是**架构级既有设计**，
不是本轮引入。要修应单独开一轮。

#### 子代理确认可靠的项（勿重复怀疑）

- `isLocalRequest` 纯文本判定：公网 public-url **不会**被误判成本机（C-32 目标达成）。
  代价：组间自拉走公网域名时 `from_subs_check` 头不再设置 → 该请求会进访问日志。
  功能无影响（token 在 query 里，鉴权照过）。
- `rewriteRenameNode` 从 out 尾部弹注释：与原 `start` 回溯语义等价，跨块不污染。
- `configureTrustedProxies` 两处消费点都走 `isTrustedProxy`，无遗漏裸 map 访问。

#### 测试盲区（未修）

`proxy/local_request_test.go` 只断言 `127.0.0.1:8199` / `localhost:8199` / `[::1]:8199`，
**缺 public-url 公网域名的用例**。按逻辑推演不会误判，但缺测试保护。

---

## 37. 静默日志判据：来源 → 凭据（2026-12-01 修复）

### 缺陷

`silentLoggerMiddleware`（`app/server.go`）原本要求
`marked && isInternalSource(RemoteAddr)`。注释把这解释为「可靠性约束」，
但它只在**直连部署**下成立。

本项目的生产形态是 **Cloudflare Tunnel**：cloudflared 在宿主机上回源，
所以**每一个外部访客的 `RemoteAddr` 都是 127.0.0.1**。于是 `isInternalSource` 恒为真，
判据退化成「只要带标记就静默」。任何匿名者加一个
`?from_subs_check_pro=true`，自己的扫描、爆破、配置写入探测就完全不进访问日志，
审计与取证链被整体切断。

这与 §36 的 C-32 同型：**安全判据依赖了一个在真实部署形态下恒定成立的属性**。

### 修法

判据改为「标记 + 有效订阅凭据」。内部自拉一定会注入 `X-API-Key`
（`proxy/fetch.go:877`，值是 `config.SubscriptionToken()`），外部伪造者没有凭据。
这样判据不再依赖部署形态，直连与隧道下都成立。

`hasValidInternalCredential` 与 `UnifiedAuthMiddleware` 同口径：
`X-API-Key` → `Authorization: Bearer` → `?token=`，用 `subtle.ConstantTimeCompare` 比对。

### 三个必须记住的点

1. **必须用 `config.SubscriptionToken()` 而不是 `GlobalConfig.APIKey`**。
   配了 `subscription-key` 的部署里，内部自拉注入的是前者；
   拿后者比对会让所有内部请求在升级后被记进日志（刷屏），
   而更糟的是把高权限管理凭据当成静默凭证。
2. **`expected == ""` 时必须返回 false（失败关闭）**。否则空期望值匹配空请求值，
   任何不带凭据的请求都静默，等于把审计链整体关掉。回归见
   `TestSilentLoggerEmptyConfigNeverSilences`。
3. **`isInternalSource` 已删除**（零调用者）。它不会再被误用。

### 测试（`app/silent_logger_test.go`，8 条）

正向与反向必须成对——只测「匿名被记日志」的话，把静默功能整个删掉也能通过；
只测「内部静默」，改回按来源判断也能通过。

| 断言 | 守什么 |
|---|---|
| `TestSilentLoggerRequiresCredential` | 4 种匿名伪造都进日志 |
| `TestSilentLoggerSilencesValidInternal` | 3 种凭据载体仍静默 |
| `TestSilentLoggerFallsBackToAPIKey` | 未配 sub-key 时回退 api-key |
| `TestSilentLoggerIgnoresAPIKeyWhenSubscriptionKeySet` | 配了 sub-key 后管理凭据不得静默 |
| `TestSilentLoggerEmptyConfigNeverSilences` | 失败关闭 |
| `TestSilentLoggerUnmarkedAlwaysLogged` | 凭据不能替代标记 |
| `TestSilentLoggerRejectsBearerLookalike` | `bearerx...` 不被当凭据 |

**已做变异验证**：把判据改回 `if marked {`，上述 4 条立刻变红。
这说明测试确实在守这条逻辑，不是假绿。

### 观察手法

`gin.Logger()` 在**每次请求时**才读 `gin.DefaultWriter`，所以测试里按用例接管
writer 即可判断「这轮有没有写日志」，不需要 `TestMain` 或全局 sink。
本仓 `app` 包原本没有 `TestMain`，加一个会与将来引入的冲突。

### 一处自己犯的错（记下来防再犯）

第一版测试把 8 条断言的方向整体写反了——匿名用例本来期望「被记日志」，
却写成「记了就报错」。测试跑出来 8 条全红，看起来像实现坏了，
实际是断言写反。**写「不应该发生」类断言时，先读一遍函数名与期望值是否同向**。

---

## 38. 第五轮分区审查：E converter / D save（2026-12-04）

> 本轮派 opencode 分 10 区并行审。本节只记 **E 区与 D 区**的核实结论，
> 其余区（A1/A2/A3/B/C/F/G/H）的结论待复核。
> 按 §35.8 的教训，每条都回代码核实，**不采信报告原文**。

### 38.1 可达性分级（本轮最重要的产出）

审查报告把大量缺陷标成 P2/P3 而未区分「生产可达」与「零引用」。
核实后的分级：

| 包 | 生产可达 | 依据 |
|---|---|---|
| `converter/producer` | **是** | `save/multiformat.go` 直接 import，六格式落盘 |
| `converter/model` | **是** | 同上 |
| `converter/parser` | 否（仅测试与 script 引用） | 生产路径不解析，节点已在 check 层结构化 |
| `converter/processor` | 否（仅 script 引用） | 同上 |
| `converter/script` | **否，但「上膛」** | 零生产 import，但 `init()` 注册 `processor.ScriptHandler` / `InputHandler`，任何未来 import 即启用 |

**结论：producer 的缺陷是真缺陷，parser/processor/script 的缺陷当前不可达。**
这与 §35.9 的判断一致，本轮复核后仍成立。

### 38.2 已修（4 条，全部有回归）

| 编号 | 缺陷 | 关键点 |
|---|---|---|
| **DO-01** | `skipPrimaryArtifacts` 残留 `&& len(historyPool) == 0` | P1 功能。`8e76f4f` 把判据改成 countAlive 但只改一半。组只要引用过自己的 `history.yaml`，历史池就长期非空，守卫永不触发——恰好是长期运行的组完全失去保护。**已实测复现**：第一轮 1 alive → 第二轮零可用 + 池非空 → `all.yaml` 变 `proxies: []` |
| **EO-01** | Loon http/socks5 的 `username` 未清理 | 位置参数格式，逗号让密码错位。Surge 早就清理了，Loon 是漏网 |
| **EO-02** | 行式格式的 `sni`/`ws-path`/`ws-host` 未清理 | 18 处拼接点，可注入额外参数或伪造整条代理行 |
| **DO-03** | 多格式产物用 `os.WriteFile` 直写 | 主产物早就是原子写，增强产物不是。写一半被杀留下半截 `surge.conf` |

**顺带修**：DO-02（`writeGroupFile` 临时名加随机后缀）、
DO-04（`all-raw`/`nodes-view` 空结果时显式写空列表，不保留陈旧产物）。

### 38.3 修复位置的选择（EO-02 的关键决策）

`sniOf` 的消费者**全部**是行式格式，但 `pathOf`/`hostOf` 还被
`uri.go`（URL 编码）与 `singbox.go`（结构化字段）使用。

因此在 **18 处拼接点**逐个 `sanitizeLineValue`，**不在取值函数内部清理**：
在 `pathOf`/`hostOf` 里清理会污染 URL 编码与 JSON 输出这两条正确路径。

### 38.4 刻意不修（可达性为零，重复发现请先看这里）

| 编号 | 缺陷 | 不修理由 |
|---|---|---|
| EO-03 | `RunString` 无超时/Interrupt | `script` 零生产引用 |
| EO-04 | `ProxyUtils.download` 无 SSRF 防护 | 同上 |
| EO-05 | `isIPv4`/`isIPv6` 按字符计数 | 同上（但接入前必须改，见 §35.9） |
| EO-06/07/08/09 | console 无节流 / artifactProvider 无同步 / isFunctionForm 子串匹配 / 静默跳过非 map | 同上 |
| EO-10 | `resolveWithTimeout` 超时后 goroutine 滞留 | `processor` 不可达，且有 8 并发上限封顶 |
| EO-11 | `converter/parser` 无 YAML 别名防护 | `parser` 不可达。别名防护在 `proxy/parse` 已覆盖生产路径（§30.3、§36.1 C-33） |
| EO-13 | 正则 ReDoS | Go regexp 是 RE2 线性时间，不成立 |

**接入 script/processor 前必须补的（来自 §35.9 + 本轮）**：
`RunString` 超时与 Interrupt、`ProxyUtils.download` 的 SSRF 防护、
`isIPv4`/`isIPv6` 换 `net.ParseIP`、`artifactProvider` 加同步。

### 38.5 已核实正确的控制点（勿重复怀疑）

- `sanitizeLineValue` 先 `%`→`%25` 再转逗号，映射单射可逆（§36.7 修）。
- `sanitizeLineName` 去换行与 `=`，且 `=` 换全角保留可读性。
- `supported` 白名单与 `surgeLine`/`loonLine`/`qxLine` 的实现集严格同步。
- `parser/clashyaml.go` 的 base64 嵌套深度限制为 2，防套娃。
- `save/multiformat.go` 的 `DeleteUnderscoreFields` 防内部字段泄漏到客户端配置。
- `save/save.go` 的 `nodeViewItem` 白名单结构体不含凭据（§31.6 已测试固化）。

### 38.6 方法论：报告的可达性必须自己核

本轮报告的 13 条发现里，**8 条落在零生产引用的包**（parser/processor/script）。
若照单全修，会花掉大半时间改不影响任何用户的代码。

判据只有一条：`grep -rn "<包路径>" --include=*.go save/ app/ check/ proxy/ | grep -v _test`
——空即不可达。这一步应该在动手前做，而不是修完之后。

---

## 39. 第七轮：proxy/save/lifecycle 簇对抗验证（2026-12-04）

> opencode 对抗验证通道带回 6 条，逐条回代码与实测核实。
> **误报率 0/6，但两条严重度需调整、一条机制描述需修正。**

### 39.1 已修（5 条，全部有回归）

| 编号 | 缺陷 | 关键点 |
|---|---|---|
| **CAND-21** | `ensureAPIKey` 随机 key 只写内存不落盘 | **升为 P1**。`config.yaml.example` 默认 `api-key: ''`，首次部署即走随机分支；重启后磁盘仍为空 → 再生成新 key。而 `subscription-key` 留空时 `SubscriptionToken()` 回退到 `api-key`，**每次重启所有订阅链接集体失效**。日志又 `maskSecret` 打码，用户拿不到新值 |
| **CAND-22** | 裸 `%d`/`%m` 正则撞 percent-encoding | 实测 `%d0%bf%d1%81` → `040%bf041%81`，URL 彻底损坏。机场订阅含 percent-encoded 路径是常态 |
| **CAND-23** | `url.Redacted()` 不遮 userinfo 用户名位 token | 实测：`https://secrettoken@host/sub` **原样返回**，只有 `user:pass` 形态才遮密码位。代码注释「Redacted() 把 userinfo 替换为 xxxxx」是**错的**。token 顺 `sub_url` 进 `history.yaml` |
| **CAND-24** | 策略链用 `utils.IsLocalURL` 判本机 | 该函数 DNS 失败时**保守返回 true**，DNS 一抖动所有公网订阅被判成本机 → `fetch-proxy` 静默跳过。改用纯文本 `isLoopbackLiteral` |
| **CAND-26** | `RenameDuplicateNodes` 两次独立编号 | rawList 是全集、proxiesList 是 alive 子集，编号空间不同。skipped 排在 alive 之前时同一节点在 `all.yaml` 叫 `node`、`nodes-view` 叫 `node-1` |

### 39.2 降级（1 条）

**CAND-25** `history.yaml` 落盘未剥离 `_state` → **P3**。
代理称「跨轮延续」**不成立**：全仓 grep 确认 `history.yaml` 从未被读回 `historyPool`
（`check/check.go` 的池全在内存构建）。且 `groupFileAllowed` 白名单**不含**
`history.yaml`，当前不对外分发。仍修（随 output 上云时不该带内部字段），但非 P2。

### 39.3 修复位置的两个决策

1. **`stripQuery` 显式 `u.User = nil`，不依赖 `Redacted()`**。不能只改注释——
   Redacted 对「凭据在用户名位」的形态就是原样返回，必须自己清。
2. **策略链新增 `isLoopbackLiteral`，不改 `isLocalRequest`**。后者服务于
   「是否注入订阅凭据」，要求端口等于监听端口且路径像本程序产物，口径必须严；
   策略选择只需要回答「是不是回环字面量」，两者职责不同不能合并。

### 39.4 我自己引入并当场修掉的回归（重要教训）

把裸码从 `dateRegexes` 拆到 `bareCodeRegexes` 时，**连带删掉了
`{mm}` / `${mm}` / `[mm]` 等花括号变体**——只有裸 `%m` 需要单独处理，
括号变体必须留在原表。`TestDynamicDateEngine` 立刻变红，抓到了。

第二个更隐蔽：单码逐个替换时，`%m%d` 的第二个匹配尾随字符正好是下一个
占位符的 `%`，它会随 `$2` 原样保留，结果变成 `12%04` 而不是 `1204`。
**修法：捕获组写成 `(?:%[ymd])+` 整段序列一次匹配、逐码拼接**，
这样 `%m%d`→`1204`、`%d%m`→`0412` 都正确，且 `%d0` 仍不替换。

教训：**拆分正则表时，先确认「哪些变体属于同一个语义」再删**；
替换类修改必须同时验证「相邻连写」和「后跟同族字符」两种边界。

### 39.5 验证

- `go build ./...` = 0，`go vet` = 0
- `proxy` / `save` / `converter` 五包 / `config` / `utils` 全绿
- 既有 `TestDynamicDateEngine`、`TestHasDatePlaceholderOnlyMatchesRealPlaceholders` 仍过
- 新增 4 个测试文件：`proxy/date_percent_test.go`、`proxy/strip_query_test.go`、
  `proxy/loopback_literal_test.go`、`save/rename_consistency_test.go`、
  `app/apikey_persist_test.go`

### 39.6 供后人复用：实测 Go 标准库行为（勿凭记忆）

```
url.Redacted():  https://user:pass@host/s     → https://user:xxxxx@host/s
                 https://token@host/s         → https://token@host/s   ← 原样！
                 https://host/s?token=abc     → 不变（查询串需自己清）
```

---

## 40. FIX-PLAN 三项结项（2026-12-04）

> 委派通道（opencode）被地区封锁挡回三次，本地接手完成。
> 台账 `.omo/review/FIX-PLAN.md` 已同步标注完成状态与两处「台账写法有误」。

### 40.1 三项状态

| 任务 | 结论 | commit |
|---|---|---|
| **FIX-01** save 零可用守卫 + history `_state` | 早已完成，本轮核实 | `57c5074` + `0d9b86b` |
| **FIX-06** proxy 拉取与脱敏 | 早已完成，本轮核实 | `0d9b86b` |
| **FIX-04** converter/producer | 本轮补齐剩余一半 | `f7fe361` |

### 40.2 FIX-04 的实质内容

**CAND-06 的清理面比上一轮以为的更宽**。`c856336` 只做了
sni/path/host/username，本轮 grep 出还有三类：

| 字段 | 位置 | 为什么可注入 |
|---|---|---|
| `server` | surge/loon/qx 共 20 处位置参数 | URI 的 host 段允许逗号（`ss://b64@host,evil:443` 合法）；Clash YAML 里更是任意字符串 |
| `cipher` | loon 位置参数、surge `encrypt-method=`、qx `method=` | 来自 YAML，任意字符串 |
| `flow` | vless 的 `flow=` | 同上 |

**连带发现**：`sanitizeLineName` **缺逗号转义**。surge/loon 的节点名是
`fmt.Sprintf("%s:%d", p.Server(), p.Port())`，含 server 原始值；而名字只过
`sanitizeLineName`（原只处理 `=` 与换行）。实测产出
`1.2.3.4,evil＝true:8388 = ss, ...`——名称侧的逗号照样切断结构。
已补 `%`→`%25` 再 `,`→`%2C`，与 `sanitizeLineValue` 同序同口径。

这是**测试写出来才发现的**：先写的断言只检查值位置，跑绿之后我改判据
按结构字符切分，才照出名字侧这个洞。

### 40.3 sing-box 四项能力补齐

| 编号 | 缺陷 | 影响 |
|---|---|---|
| **CAND-05** | `buildSingBoxTLS` 一律要求 `tls: true` | hysteria2/tuic/anytls **协议本身强制 TLS**，解析层不写该字段 → 产出无 tls 的 outbound，客户端拒绝连接。功能性缺陷 |
| **CAND-29** | hysteria2 的 `obfs` 未输出 | 平铺的 `obfs`/`obfs-password` 需重排成 `obfs: {type, password}`；带 salamander 的节点连不上 |
| **CAND-30** | `httpupgrade` 落进 default 返回 nil | 节点被静默降级成裸 TCP，服务端期望 upgrade 握手 |
| **CAND-28** | reality 未处理 | `reality-opts` → `tls.reality {public_key, short_id}`；已核实解析层在 `security=reality` 时确实产出该字段 |

### 40.4 台账写法与实现不符的两处（重要）

1. **CAND-22**：台账写「移除裸 `%y/%m/%d`」。实际**不能移除裸 `%y`**——
   `(?i)` 下它本来就被四位年份的 `%Y` 先匹配，移除会改变既有语义
   （`%y` 目前产出四位年份）。只移除裸 `%m`/`%d` 才是最小改动。
2. **CAND-23**：台账写 `u.User = url.User("xxxxx")`。实测 `Redacted()`
   对 `https://token@host/` **原样返回**，而 `url.User("xxxxx")` 只是把
   token 换成占位符、仍保留 userinfo 结构。要真正去掉必须 `u.User = nil`。

**教训**：台账是「当时的判断」，不是可直接执行的规格。动手前回代码与实测核对，
两处都会让照抄的实现出错。

### 40.5 验证

- `go build ./...` = 0，`go vet ./converter/...` = 0
- `converter` 五包 / `save` / `proxy` 全绿
- `converter/producer/singbox_tls_test.go` 7 条
- **变异验证**：删掉 `sanitizeLineName` 的逗号转义 → `TestLineFormatsSanitizeServerAndCipher` 立刻变红

### 40.6 我自己写错的测试断言（第二次同类）

第一版断言 `!strings.Contains(body, "evil=true")`——但 `evil=true` 作为
**已转义字段值的一部分**出现（`1.2.3.4%2Cevil=true`）是完全正确的。
正确判据是「按结构字符 `,` / `=` 切分后，不该出现独立的 `evil` / `injected` 键」。

与 §37 的「8 条断言方向写反」同型：**写「不应该发生」类断言时，
先想清楚「什么形态才算真的发生」，不要用子串搜索代替结构判断。**

---

## 41. FIX-PLAN 结项：剩余五项与「台账不是规格」的代价（2026-12-05）

> 承接 §40。本轮把 FIX-02 / FIX-03 / FIX-05 / FIX-07 / FIX-08 做完，
> 至此 FIX-PLAN 全部八项结项。

### 41.1 开账前的核实挽回了多少工作量

台账 12-04 的状态行只覆盖 FIX-01/04/06，其余写着「未刷新，使用前请先回代码核实」。
真去核实后，**五项里近一半条目早已完成**：

| 条目 | 台账状态 | 实际 |
|---|---|---|
| CAND-08 静默日志 | 待修 | 2026-12-01 已完成（§37，8 条测试在） |
| CAND-90 isPrivateIP | 待修 | 已改为 `utils.IsInternalIP` |
| CAND-21 api-key 落盘 | 待修 | `config_migrate.go:531` + `server.go:235` 已在 |
| F-07 `.dockerignore` | 待修 | L92 已有 `blackbox/` |
| A1-03 的 `access-token` | 待修 | **误报**：全仓零命中，配置里没这个键 |

**教训**：这份台账的「待修」标记不等于「未修」。不核实就照单动手，
轻则重复劳动，重则把已正确的代码改坏（尤其 A1-03，真去加 `access-token`
会往脱敏清单塞一个不存在的键，纯噪声）。

### 41.2 五项修复的实质内容

| 项 | commit | 关键点 |
|---|---|---|
| FIX-02 加密分享下载 | `bcc63b1` | 根因是 gin catch-all 的 301：`/sub/all.yaml` → `/sub/all.yaml/`，`relPath="/"` 漏判。台账方案「改 URL 形态」是多余的，已发链接全部继续有效 |
| FIX-03 来源识别 | `bcc63b1` | 注释修正 + 实现 `warnTrustedProxyMissing` 启动警告 |
| FIX-05 端点加固 | `d812a38` | 体积上限挂路由组而非逐个 handler；`recipient-url` 列表脱敏新增 `config_redact_list.go`；重复键按序还原 |
| FIX-07 生命周期 | `b0deb41` | `sync.Once` 不可行，改两处共用 `stopTimerLocked` |
| FIX-08 顺手修 | `d4c5893` | `check/platform` 由必红变必绿 |
| B-04（FIX-07 内） | `6175aef` | `Fetching` 提前返回未复位 |

### 41.3 三处「台账写法与实现不符」的再次出现

§40.4 已记过两处。本轮又遇三处：

1. **FIX-07 的「done 改 sync.Once」不可行**。`setTimer` 每次热重载都要关闭旧
   `done` 并重建新通道，`sync.Once` 只能关一次。正确修法是让 `Shutdown` 与
   `setTimer` 共用一把锁、一段逻辑。
2. **FIX-02 的「改 URL 形态 + 向后兼容」是多余设计**。真正的根因是
   `relPath == "/"` 漏判，一行条件就够，不需动任何链接形态。
3. **FIX-05 的「给每个端点加 MaxBytesReader」太散**。挂到 `api` 路由组
   上一个中间件即可，且不会漏掉将来新增的端点。

### 41.4 慢读代码换来的两条额外修复

不是台账要求的，是修的过程中撞见的：

- **`restoreRedactedSecrets` 的引号隐性缺陷**。比较占位符时不去引号，
  `'***REDACTED***'`（带引号）永远匹配不上裸占位符。这条在
  「脱敏输出不带引号」的自产自销链路里看不出来，只有用户手写带引号才暴露。
- **`Shutdown`/`Run` 的 defer 无锁读 `ticker`/`cron`**。与 §36.7 的 C-38
  同型数据竞争，`setTimer` 在热重载 goroutine 里会把它们置 nil。

### 41.5 我这次犯的两个错（都靠测试/工具抓回）

**1. 写注释时声称调用了不存在的函数。**
修 CAND-07 时我在注释里写「见 `warnTrustedProxyMissing`」，而该函数不存在。
grep 核实后改为真正实现它——这与 §36.7 的 C-41、§36.8 的 C-44 完全同型：
**注释声称做了某事时，必须回代码确认它真的做了。**

**2. 第一版 scheme 测试是假绿。**
我在测试文件里自己复刻了一份校验逻辑（`containsBadScheme`），
而不是调真实的 `updateConfig` handler。变异验证时把 handler 里的校验关掉，
测试仍然是绿的——这正是 §30.5 记的「测试复刻结构而非调真实代码」。
重写为真实走 handler 后才抓到（响应 200 vs 400 + 文件是否真被写入）。

### 41.6 本轮验证矩阵

```
go build ./...                                         = 0
go vet ./...                                           = 0
go test ./app/ （按 -run 筛）                          全绿
go test ./config ./save ./proxy ./utils               全绿
go test ./converter/... （五包）                       全绿
go test ./proxy/parse ./check/platform                全绿
```

变异验证 6 处，全部确认「改回旧实现 → 测试变红 → 恢复 → 复测通过」：
列表脱敏、列表还原顺序、scheme 校验、`stopTimerLocked` 的锁（race detector）、
`Fetching` 的 defer、FIX-02 的 `relPath == "/"`。

### 41.7 明确仍未做（技术债，不是遗漏）

| 项 | 不修理由 |
|---|---|
| A3-03 配置写互斥锁 | `updateConfig`/`saveGroupsHandler`/`toggleGroupHandler` 三处并发保存会互覆。需引入一把进程级锁，动到三个 handler，与本轮已改的代码相邻，风险高于收益。单管理员模型下概率极低 |
| A3-01 保存组配置保注释与 CRLF | 现走 map 往返会抹掉 YAML 注释。需重写为 `yaml.Node` 或文本级替换，属独立重构 |
| A1-04 凭据版本号 | 单管理员模型概率极低 |
| A1-01 限流冷却删条目 | 设计本意，已在 §31.2 记录 |
| A1-06 auth.json 自愈 | 会掩盖磁盘故障 |
| F-01 Windows 路径含空格 | 属边缘部署形态 |

# R6 过程卫生复审（HYG）— R4 改动

- 基线：HEAD=`22ec1b5`。范围界定：R4 六代理报告（round4/*.md）所列条目；时间窗 2026-12-16 18:44–19:01（文件 mtime），19:05 的 dist 重写为 R5 复跑 vite build。窗口外（12-15）的在途改动只做归属隔离，不计入 R4 计数，单列说明。
- 方法：逐文件比对 `git show HEAD:<f>` 与工作区文件 CR 计数；`git diff --numstat` 与 `git diff --ignore-all-space --numstat` 对照；新增行（`git diff HEAD` 的 `+` 行）扫域名/密钥/日志敏感变量；dist 与 frontend/src 对照。
- 纪律：只审不修，未改源码、未 commit、未还原任何在途改动。本文件为唯一写入。

## 结论计数

| 项 | 数 |
|---|---|
| R4 窗口内行尾污染文件 | **2** |
| 全工作区 vs HEAD 行尾污染文件 | 4（另 2 个为 R4 前在途，见 HYG-03） |
| 未声明越界 | **0** |
| 已声明的写域外扩（决策清单/根因助手，见 HYG-04） | 4 处文件级外扩 + 2 处接线，均已在 R4 报告自述 |
| 硬编码敏感值（生产代码） | 1（公开型 bearer，见 HYG-05）；测试夹具域名/假 token 1（HYG-06） |

## HYG-01 [污染·确证] check/mihomo.go 整文件 CRLF 翻转（R4 CHECK-06）

- 证据：HEAD CR=0 → 当前 CR=131；普通 diff 131+/138-，`--ignore-all-space` 后仅 2+/9-（删 bootstrap 两行 + SystemResolver 覆写删除，逻辑本身干净）。
- 归属：mtime 2026-12-16 18:45:42，check 代理 CHECK-06。报告未做该文件 LF 自查声明。
- 影响：整文件翻转淹没真实 11 行改动，diff 不可审；与仓库「源码一律 LF」纪律（CLAUDE 第 37/38 节）冲突。修法（不在本审范围）：仅还原行尾的字节级处理后复核 `--stat`。

## HYG-02 [污染·确证，且报告自述与现状不符] app/config_scheme_test.go 整文件 CRLF 翻转（R4 APPWEB-3）

- 证据：HEAD CR=0 → 当前 CR=162；普通 diff 162+/162-，`--ignore-all-space` 后仅 1+/1-（样本密码 `'pw'` → `'pw-123456789'`）。
- 归属：mtime 2026-12-16 18:47:37，appweb 代理。
- 报告不符：appweb.md 称「`config_scheme_test.go` 曾被改 CRLF，已还原 LF」「本批文件 CR=0」，现状仍为 162 个 CR，未还原。自述清理未落地（可能还原后又被后续编辑翻回，或还原作用于别的副本）。

## HYG-03 [污染·非 R4，在途] .gitignore 与 go_build.ps1（隔离说明，不计入 R4）

- `.gitignore`：HEAD CR=0 → 159；普通 159+/158-，忽略空白后仅 +1 行（`.gocache-f1/`）。mtime 2026-12-15 07:58，早于 R4 窗口。
- `go_build.ps1`：HEAD 为 UTF-8 LF（9149B，CR=0）→ 当前 UTF-16LE+BOM（15752B，含 7497 个 NUL，CR=236），git 判 Bin，`--ignore-all-space` 对二进制无效。解码后真实改动为 Zig→纯 Go CGO_ENABLED=0、构建前 vite 重建 dist 等逻辑（并非纯行尾）。mtime 2026-12-15 09:07，早于 R4 窗口；R4 glue/front 报告均未声明改此文件。
- 同类（非行尾，空白 churn，窗口外）：`check/platform/speed_var.go` 的 23+/23- 在 `--ignore-all-space` 下为 0（纯 gofmt 对齐空格）；`proxy/rename_test.go`、`proxy/date_placeholder_fix_test.go` 各 1 行空白。均 12-15 mtime，不计 R4，但全工作区提交前需一并清理。

## HYG-04 [越界] 无未声明越界；converter/** 未被 R4 触碰

- converter 核查：9 个改动文件（processor/filters、producer/singbox、producer/uri、script/artifact、script/engine、script/proxyutils 及 3 测试）mtime 全为 2026-12-15 07:26–09:19，R4 窗口内零写入；glue.md、round5 集成报告均声明「converter 未改/在途」。**R4 未碰 converter 在途改动，确证。**
- 已声明外扩（有决策依据或根因必需，不计违规，但须总控知悉）：
  1. proxy-save：`utils/utils.go`、`utils/dedup.go`、`utils/proxy.go`、`proxy/parse/stream.go`（一行对齐）与 `config/group.go` 回环判定——根因助手落点，报告冲突节已逐项声明。
  2. check：`utils/dedup.go` 空名防线（与 proxy-save 同文件双写，报告已声明请 lead 确认；两边改动同文件不同函数，R5 构建已绿），`config/config.go` 默认七块归 front 代理独占、check 未碰。
  3. glue：`app/server.go` 静态挂载 3 行接线（中间件本体在自写域 `webui/cache.go`），报告已声明可回退点。
  4. appcore：`app/server.go` 监听 goroutine 段、`utils/proxy.go` 助手——写域内已声明的根因落点。
- 顺手无关改动：R4 窗口内 43 个源码/测试/配置文件（53 含 dist）逐个对应六份报告条目，未发现与条目无关的代码改动；`config/config.yaml` 未触（`git status` 空），仅 `config.yaml.example` 4+/4- 为注释口径同步（CR 0→0，非污染）。

## HYG-05 [敏感·生产代码] check/platform/x.go 硬编码 X bearer（R4 PLATFORM-6）

- 证据：`check/platform/x.go:13` 新增 `xBearer = "AAAA…"` 并在 `:36` 以 `Authorization: Bearer` 发出；注释自述来源为 X web 前端公开 bundle，与既有 disney 内嵌 bearer（HEAD 已有，非本次引入）同形。
- 定性：公开型 bearer，非私人密钥，不构成凭据泄露；但属硬编码凭据进源码，端点轮换即全体 X 判 false（报告残留风险 3 已自述未实网复测）。建议总控决定保留（与 disney 先例一致）或改配置注入。

## HYG-06 [敏感·仅测试] 私有域名与假 token 进测试夹具

- 证据：R4 新增行中 `https://sub-s.wenxi.dev` 与 `token=wenxi-admin` 出现在 `proxy/group_fetch_test.go`（mtime 18:56，R4 窗口内；HEAD 同文件已有 10 处该域名，本次 +1 处域名与 1 处 token 样本）。
- 定性：仅测试夹具（另有 `SubscriptionKey: "k"` 假值），生产路径无此域名；新增扫描未见真实 api-key/密码/私钥进生产代码，新增 slog 敏感行仅 `share-password` 打长度不打原值（合规），无私网 IP 硬编码。
- 备注：与 CLAUDE「零硬编码私人域名」原则有张力，但为既有测试范式放大，非 R4 新引入的生产问题；建议后续测试改用 example 域名。

## HYG-07 [dist] 产物确由构建生成，但混入 R4 前在途前端改动且有残留旧分片

- 对应性：`webui/static/dist/app.js` 19:05 重写（R5 复跑 vite build），含 R4 文案「命名与打标不生效」（源码与产物各 1 处命中），顺序 vite→go build 正确（round5 已核）。HEAD 的 `ThemeSwitch.CVRr9bsl.js` 引用被新 `ErrorBoundary.ze6wwTTX.js`（未跟踪文件，mtime 12-15 的 ErrorBoundary.tsx 在途源码）替换——即 dist 已把 12-15 在途前端一并烤入。
- 残留：`frontend/vite.config.ts:10 emptyOutDir: false`，旧分片 `chunks/AuthShell.CxA4A0yo.js`、`chunks/ThemeSwitch.CVRr9bsl.js`、`chunks/auth.BInNKEwg.js` 仍留在 dist 目录但已无 html 引用（新引用为 `AuthShell.BUgEDeCg`/`auth.BzZZIqSi`/`ErrorBoundary.ze6wwTTX`，均未跟踪）。提交前需清理孤儿分片或统一重建，否则新旧并存继续堆积。
- 结论：未发现手改 dist 证据（app.css/auth.css/login.js 等为 1+/1- 的构建对齐差异）；问题在「构建输入含在途源码 + 未清孤儿」，非伪造产物。

## 未发现项（已核）

- R4 窗口内其余 41 个文件 CR 计数与 HEAD 一致（全 0）；未跟踪的 R4 新文件（测试、share_throttle.go、webui/cache.go 等）CR 全 0。
- `git diff --ignore-all-space` 下无其他整文件翻转（speed_var 等空白 churn 全在 12-15 窗口外）。
- 新增行无 `192.168.*` 等私网地址硬编码，无明文真实口令；测试样本 `test-admin-key`/`pw-123456789` 为既有/新假值。

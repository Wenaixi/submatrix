# R10 终局对抗审计 — 规范轴（standards）

只审不修。基线：工作区 `git diff HEAD`（165 文件，6106+/2979-）与 `git diff --ignore-all-space HEAD`（162 文件，5753+/2626-）对照；口径：CLAUDE.md 37.4/37.6、18 节 _state 不变式、7/20 节前端产物纪律。

## 违规

### STD-1（最严重）`.gitignore:1` 整文件行尾翻转，真实改动仅 1 行
- `git diff --numstat`：159+/158-；`git diff --ignore-all-space --numstat`：1+/0-。
- 字节核对：`git show HEAD:.gitignore` CR 计数 0 → 当前文件 CR 计数 159（全文件 LF→CRLF）。
- `--ignore-all-space` 下真实改动只有末尾新增 `.gocache-f1/` 一行。
- 违反 37.4「行尾必须是 LF……git diff 表现为整文件重写，diff 完全不可审」。

### STD-2 `go_build.ps1:1` 整文件编码翻转（TEXT→UTF-16LE BOM）
- `git diff` 报 `Binary files a/go_build.ps1 and b/go_build.ps1 differ`（9149→15752 字节）。
- `od -c`：当前首字节 `377 376`（UTF-16LE BOM）+ 每字符后 `\0`；HEAD 为纯 ASCII。
- 与 STD-1 同类整文件翻转，任何文本 diff 不可审。

### STD-3 `check/platform/speed_var.go:7-30` 纯空白重排（23+/23-）
- `git diff --ignore-all-space -- check/platform/speed_var.go` 输出为空：23 行全是注释对齐空格变化，无语义改动（URL 集合与 avg/samples 注解数值未变）。
- 该文件为生成列表（37 节记「DO NOT EDIT」性质），纯 gofmt 对齐 churn 属决策外噪音。

### STD-4 两测试文件纯空白改动（`--ignore-all-space` 下消失）
- `proxy/rename_test.go`：raw 9+/9-，ignore-all-space 后为 0（结构体字段对齐空格）。
- `proxy/date_placeholder_fix_test.go:27`：raw 1+/1-，ignore-all-space 后为 0（缩进一个 tab）。
- CR 计数改前改后均为 0，非行尾问题，但属无语义 diff 噪音，应单独还原或在提交说明中声明。

### STD-5 `webui/static/dist/chunks/` 陈旧 chunk 残留，与当前构建产物不对应
- 当前入口实际引用（grep `chunks/*.js` 于 dist 入口/html）：`AuthShell.BUgEDeCg.js`、`ErrorBoundary.ze6wwTTX.js`、`auth.BzZZIqSi.js`。
- 磁盘上仍存已跟踪但无引用者：`AuthShell.CxA4A0yo.js`、`ThemeSwitch.CVRr9bsl.js`、`auth.BInNKEwg.js`（`git ls-files` 命中、引用 grep 零命中）。
- 成因：`frontend/vite.config.ts` 设 `emptyOutDir: false`（多入口共享输出目录），新构建不清理旧 hash 文件；已有未跟踪的 `frontend/scripts/prune-orphan-chunks.mjs` 但尚未执行/入库。
- 违反「dist 产物与源码对应」：镜像内嵌（`go:embed static/*`）会把这 3 个死文件一并打进二进制。

### STD-6 十轮报告不齐全、无索引
- `artifacts/review-10r/` 仅 round1–round9（本报告所在 round10 在审计前不存在）。
- 各轮文件数不一致：round1=10、round2=10、round3=5、round4=6、round5=1（仅 `integration.md`）、round6=6、round7=3、round8=4、round9=3；无总索引/收官汇总文件。
- 旧证据链 `.omo/review/`（27 文件）与 `artifacts/review/`（findings/verify1/verify2 三代）并存，与 review-10r 无交叉索引，无法判定哪一套是「十轮」口径的完整链。

## 逐项已核（无违规）

1. **其余 tracked 文件行尾 LF**：对全部 165 个改动文件逐一比对 `HEAD` 与当前 CRLF 计数，除 STD-1/STD-2 外无文件 CR 计数变化；未跟踪新文件 CR 计数全为 0。`config/config.yaml.example:37,347,352` 改动为真实注释更新（fetch-proxy 继承语义、本地 ASN 已删），改前改后 CR 均为 0，不触发 CRLF 例外。`config/config.yaml` 本轮未改动，不在 diff 内。
2. **无其他整文件翻转**：除 STD-1~STD-4 外，`git diff --numstat` 与 `--ignore-all-space --numstat` 逐行比对差异仅为上述文件及个别行尾注释空格；大文件如 `proxy/proxies.go`（891 行删除，含 `RemoteStat` 死链删除，代码内留痕 `r8proxyconf-4`）、`assets/asn_db_process.go`/`asn_db_test.go` 整删，与 `config.yaml.example`「本地 ASN 已删」注释自洽，未见行尾性反复写入。
3. **`_state` 无新增状态字符串**：对全量 diff 新增行 grep `"alive"|"skipped"|"slow"` 及候选新字面量（dead/failed/fail/timeout/pending/unknown/disabled/dropped/filtered/*_fail）：新增行仅出现既有三态的复用——`m["_state"]="skipped"`、`p["_state"]="skipped"`、多处 `delete(..., "_state"/"_state_reason")` 入站清洗，以及 `_state_reason` 文案；`pending` 命中为 cron 停止 JSON 字段、`timeout` 为 slog 键，均非状态枚举。未跟踪新测试文件中的 `"pending":true` 为 HTTP 响应断言。`total == alive+skipped+slow` 不变式口径未被新增字符串破坏。
4. **前端 dist 主产物确由构建生成、非手改**：`webui/static/dist/app.js` 时间戳 2026-12-16 19:31 晚于全部源码（`App.tsx` 12-15、`GroupsView.tsx` 12-15 09:05、`ErrorBoundary.tsx` 12-15 09:03）；`app.js` 首行 import `./chunks/ErrorBoundary.ze6wwTTX.js`，与未跟踪源码 `frontend/src/components/ErrorBoundary.tsx` 对应；`index.html` 的 modulepreload 指向同一新 chunk；`frontend/package.json` 构建为 `tsc && vite build` 且 `vite.config.ts` outDir= `webui/static/dist`。`dist/*.html` 的 CRLF 计数与 HEAD 一致（index.html 12→12、auth/*.html 10→10），非本轮新增翻转。仅 STD-5 的陈旧 chunk 残留问题。
5. **R8 两处行尾还原（抽查通过）**：`check/mihomo.go`（HEAD CR=0→当前 CR=0）raw diff 11 行（3+/8-系删 bootstrap resolver 两步 + SystemResolver 覆写，`check/mihomo.go:46-49` 删除、`check/mihomo.go:111-115` 注释改写）与 `--ignore-all-space` 输出完全一致，无行尾残留；`app/config_scheme_test.go:56`（HEAD CR=0→当前 CR=0）raw 与 ignore-all-space 均为同一行（`share-password` 测试值加长），无其他改动。两文件均只剩真实逻辑改动。
6. **决策外条目抽查**：大额删除均有代码内决策编号留痕（如 `proxy/proxies.go` 的 `r8proxyconf-4`、check 层 `CHECK-01a` 入站清洗），`save/save.go`、`check/analysis_stats.go` 等改动在 diff 中未见与本轮主题（凭据链/状态口径/行尾）无关的顺手重构区块；37.6 技术债清单中的同源重复项未被顺手扩改（仅 `check.go` 916/929/938/1054 同批分支按既定清单出现）。

## 结论

- 违规数：6（STD-1 ~ STD-6）。
- 最严重：STD-1 `.gitignore:1` 整文件 CRLF 翻转——1 行真实改动被 317 行 diff 淹没，正是 37.4 明文禁止的形态，且同类问题在 STD-2（`go_build.ps1` UTF-16）复现，说明行尾纪律在本轮仍未被编辑工具链强制守住。
- 十轮报告齐全度：不齐。round1–round9 共 48 篇在盘，round10 审计前缺失（本文件补位），各轮篇数 10/10/5/6/1/6/3/4/3 无统一结构、无总索引；`.omo/review` 与 `artifacts/review` 两套旧链与 review-10r 未做映射。

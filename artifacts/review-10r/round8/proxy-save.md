# R8 残留修复 — proxy-save（PROXY-4 partial / NEW-1 / NEW-2 / glue NEW-2·NEW-3）

依据：`round7/glue-front.md`（含 proxy-save NEW-1/NEW-2 与 PROXY-4 partial 裁定）、`round6/proxy-save.md` 对应条目。工作目录 `D:\newC\work\submatrix`。未 commit。改前重读目标文件，LF 行尾（5 个改动文件 CR 计数均为 0）。

完成条数：**4/5 真修（②③④⑤）+ ①记账不扩改**。写域外文件零改动：未碰 `app/server.go` saveGroups/toggle、未碰 `frontend/src/**` 业务代码（仅新增 `frontend/scripts/prune-orphan-chunks.mjs` 构建清理脚本）。

---

## ① PROXY-4 partial 口径分叉 — 不扩改，记账（round7 裁定优先于任务单描述）

- **round7 裁定结论**（`round7/glue-front.md:103-117`）：history 外站绝对放行不是分叉，是决策明示预期（保存放行 + 运行时原样拉取，结论一致）；降级理由「history 口径不完整」撤销。真实缺口改写为 P3 记账项：**`app` 保存层相对 fragment/query 与运行时口径不一致**——WebUI 保存入口 `isValidSubURL` 的独立正则 `groupArtifactRelPattern`（`app/server.go:1641,1668-1669`，不含 `[?#].*` 后缀）对 `/group/x/all.yaml#tag`、`/group/x/all.yaml?token=k` 判 false，而运行时 `config.ValidateSubURL`（`config/group.go:652-661`，经 `GroupArtifactRelPath:586`）判 true，属「能拉却存不进」可用性缺口，非安全绕过。
- **本轮处理**：按任务单「若 round7 裁定为 fix-later 则不要扩改」——round7 明确判 **P3 记账**（`repair: isValidSubURL 改调 config.ValidateSubURL 并补 fragment/query 两格断言`），且落点 `app/server.go` 在本代理禁碰清单（命名代理独占），故**本轮不改代码、不补断言**，仅在此记账。`config/group.go` 保存校验相关段未动（`ValidateSubURL`/`GroupArtifactRelPath` 本身无缺陷，缺口在 app 层第二份正则漏收敛）。
- **复跑确认现状**：`go test ./proxy/ -run 'TestValidateRuntimeConsistencyPROXY4|TestExpandGroupRelativeURLPathTraversal'` PASS、`go test ./config/ -run TestValidateSubURLPROXY4` PASS——运行时口径（同源收敛、回环拒绝、fragment/query 放行）已由既有测试锁死，无回归。

## ② proxy-save NEW-1 [P3] url_utils.go 对 `[::1]:8199` 无 scheme 取到 `[` 的回环短路恒假 — 已修

- **根因**：`proxy/parse/url_utils.go:32`（旧）`loopbackHostLiteral(strings.Split(s, ":")[0])`，对 `"[::1]:8199/x"` 首段恒为 `"["`，回环判定恒假，靠 `:36` 兜底 `http://` 偶然同结果（当前无行为差异，但分支假命中）。
- **修法**（最小 diff，一行 + 注释）：`loopbackHostLiteral(s)` 整串传入——`utils.IsLoopbackLiteralURL`（转调 `config.IsLoopbackLiteralURL:594-602`）含无 scheme 时的 `http://` 前缀回退，对 `[::1]:8199/x` 本可正确判定，与横向对照 `utils.WarpURL` 同口径，不再自维护切分。未改兜底分支、未改 github https 分支。
- **补测**（`proxy/parse/url_utils_r4_test.go` `TestEnsureSchemeNoDNS` 追加）：断言回环短路命中本身（`loopbackHostLiteral("[::1]:8199/x")`、`"[::1]"` 为真）而非仅前缀——若退回 Split 取段必红；公网无 scheme 形态（`example.com:8199/x`、`.invalid`）断言判非回环，防短路改宽误伤。实跑中发现裸 `"::1"`（无方括号无端口）经 url.Parse 亦判非回环，已从断言中剔除（该形态非合法 URL 写法，超出本条范围）。

## ③ proxy-save NEW-2 no_token 测试不变式对 api_key= 盲视 — 已补断言（round7 判 refuted，本轮按任务单做 P4 加固）

- **round7 裁定**（`round7/glue-front.md:89-99`）：「盲视」在当前代码下不成立——同函数 `:94-96` 的精确 `want` 逐字对照已锁死 `api_key=` 残留，判 **refuted**，至多 P4 测试卫生。任务单要求补的正是这条 P4 加固，只改测试不改实现。
- **改动**（`save/no_token_in_output_test.go:97-108`）：核心不变式由小写单关键词 `token=` 改为大小写不敏感双关键词扫描——`strings.ToLower(got)` 后查 `token=`、`api_key=` 各一遍，覆盖 `Token=`/`API_KEY=` 残留。仍只对 `changed=true` 子例启用（节点名 `token=abc` 冒烟子例靠精确 `want` 兜底，不误伤）。
- **结果**：断言未揪出真残留——`TestStripProviderTokens` 10 子例全 PASS（输出与各 `want` 逐字相符，生产剥离正则 `save.go` 未改范围内本就满足）。无真残留需要上报留裁。

## ④ glue NEW-2 [P4] .dockerignore 否定行顺序与 `**/*.tmp` 过宽 — 已收紧

（round7 已由 P3 降为 P4：当前无实际误伤、无凭据泄漏面，本轮按其建议落地。）

- **改动**（`.dockerignore`）：
  - `**/*.tmp` → `**/*.tmp-*`：收窄为原子写残留形态（`app/atomicfile.go` 的 `CreateTemp(dir, base+".tmp-*")`、`config/*.tmp-*` 双覆盖不变），不再误伤将来可能出现的合法 `*.tmp` 夹具。
  - 删除重复否定行：删根段旧 `!.env.example`（原第 72 行）与 GLUE-2 段的根 `!.env.example`（原第 89 行），仅保留文件末尾一条 `!**/.env.example`——根目录 `.env.example` 由 `**/` 形态覆盖，否定链只剩一条、无顺序陷阱（原链：根否定→`**/.env.*` 再吞→根否定→`**/` 否定，终态靠两层兜底）。新增注释说明收紧理由与否定行去重。
- **实测**（`git check-ignore` 只读 .gitignore 口径，.dockerignore 不被 git 读，此处作对照）：`.env.example`、`config/.env.example` 未被忽略（命中 `.gitignore:19` 否定行）；`x.tmp`、`config/.subctl-1.tmp` 被 `*.tmp` 忽略。**`.dockerignore` 口径实测方式**：本机无 docker 构建证据链，按 round7 建议的验证命令留待后续 `docker build --target builder` 时核对（断言哑 `.env`/`x.pem`/`.subctl-x.tmp` 不在上下文、`.env.example` 在）——本轮未起构建，不臆断结论。

## ⑤ glue NEW-3 [P3] 孤儿 chunks 堆积 — 已查明来源并落地最小清理，不手删入库产物

- **来源查明**（实测坐实 round7 证据）：`frontend/vite.config.ts` 的 `emptyOutDir: false`（多入口共享 `webui/static/dist` 目录必需，否则后构建入口清掉先构建产物）+ `chunkFileNames: 'chunks/[name].[hash].js'` 带 hash——每次 `vite build` 旧哈希文件只增不减、从不清理，`webui/embed.go` 的 `//go:embed static/*` 把死文件一并打进二进制。现存 6 份 chunk 中 3 份无人引用且已入库：`AuthShell.CxA4A0yo.js`（849B）、`ThemeSwitch.CVRr9bsl.js`（146KB）、`auth.BInNKEwg.js`（944B）；入口（`app.js`/`login.js`/`setup.js`/`share.js` + html）只引用新三份哈希 `ErrorBoundary.ze6wwTTX.js`、`AuthShell.BUgEDeCg.js`、`auth.BzZZIqSi.js`（本轮 node 干跑引用集核对一致）。三份孤儿均已被 git 跟踪，**本轮没有手删**（删除入库产物须走正常提交流程由 lead/主人定夺）。
- **最小处理**：新增构建后清理脚本 `frontend/scripts/prune-orphan-chunks.mjs`（仓库内既有 `scripts/` 目录同风格）——扫描 `webui/static/dist/{*.js,*.html,auth/*.html}` 的 `chunks/` 引用集合，删除未被任何入口引用的文件，被引用文件一律不动。用法：`npm run build` 之后或定期手动运行 `node scripts/prune-orphan-chunks.mjs`（脚本头注释已注明）。未改 `emptyOutDir`、未改 vite 配置、未碰 `webui/static/dist/` 产物。
- **附带说明**：更彻底的方案（构建时自动 prune / plugin 清理）涉及 vite 配置改动面，超出本轮最小处理范围；当前脚本可直接清掉现存 3 份孤儿（约 148KB），下次构建时运行即可。

---

## 验证结果（本轮实跑）

环境：`PATH` 加 `C:/Users/Administrator/sdk/go1.26.5/bin`。

| 命令 | 结果 |
|---|---|
| `gofmt -l`（3 个 Go 文件） | 无输出 |
| `go build ./...` | PASS（exit 0） |
| `go vet ./proxy/parse/ ./save/ ./config/` | PASS（无输出） |
| `go test ./proxy/parse/ -run TestEnsureSchemeNoDNS -count=1 -v` | PASS（补测后；中途 `::1` 断言先红已剔除，属测试写法问题非实现缺陷） |
| `go test ./save/ -run TestStripProviderTokens -count=1 -v` | PASS（10 子例全绿，未揪出真残留） |
| `go test ./proxy/ -run 'TestValidateRuntimeConsistencyPROXY4'` + `./config/ -run TestValidateSubURLPROXY4` | 均 PASS（①现状确认） |
| `git check-ignore -v`（4 路径） | `.env.example` / `config/.env.example` 未忽略；`x.tmp` / `config/.subctl-1.tmp` 被忽略 |
| prune 脚本逻辑干跑（node 只读引用集） | 入口引用 3 份新哈希，chunks 6 份，将删恰为 3 份孤儿 |
| LF 行尾自查（5 个改动文件） | CR 计数均为 0 |

改动文件清单：`proxy/parse/url_utils.go`、`proxy/parse/url_utils_r4_test.go`、`save/no_token_in_output_test.go`、`.dockerignore`、新增 `frontend/scripts/prune-orphan-chunks.mjs`。工作树另有大量同轮其它代理的既有未提交改动（`git diff --stat` 全量 165 文件含历史轮次），本报告 diffstat 口径只计上述 5 文件本轮变更，未 commit。

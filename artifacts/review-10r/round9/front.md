# R9 前端复验（只验证，未修业务源码；dist 仅经构建生成）

工作目录 `D:\newC\work\submatrix`。依据 `round8/naming.md`、`round4/front.md`。
未 commit、未 hand-edit dist、未改 `frontend/src` / 后端业务代码。本文件为唯一写入（报告）。

## ① cd frontend && npx vite build（先于一切 go build）

- 结果：**成功**。vite v6.4.5，1612 modules transformed，`✓ built in 4.07s`；端到端墙钟 **6601ms**（含 npx 启停）。
- 产物去向：`webui/static/dist/`（app.js 220.73kB/gzip 68.06kB、app.css 8.80kB、auth.css 6.11kB、chunks/AuthShell.BUgEDeCg.js、chunks/auth.BzZZIqSi.js、chunks/ErrorBoundary.ze6wwTTX.js 等）。
- 构建前状态（避免嵌旧产物陷阱的对照基线）：构建前 `git status` 已显示 `webui/static/dist/*` 为 M + 3 个新 chunk 为 `??`（工作区既有的未提交前端改动已构建过一轮，非本代理手改）；构建后再次 `git status -- webui/static/dist` 仍为同一批 **10 改（M）+ 3 未跟踪（??）**，`git diff --stat` 10 文件 63+/62−。即本次构建是确定性的再生成（hash chunk 名不变：`AuthShell.BUgEDeCg`/`auth.BzZZIqSi`/`ErrorBoundary.ze6wwTTX` 构建前后一致），没有新增文件、没有内容漂移——产物与当前源码对应。
- 陷阱顺序满足：先 vite build，后续未跑任何 go build（本次未嵌）。

## ② npx tsc --noEmit

- 结果：**退出 0，无输出**（零 TS 错误）。round4 记载的既有红灯（lucide `Github` 改名、main.tsx CSS side-effect import）本次同样未复现。

## ③ node scripts/check-naming-preview.mjs

- 结果：**通过 59 项，失败 0 项，EXIT 0**，与期望 59 一致，无增减。
  - 尾部三态用例全过：`显式空块 [] … 不应命中默认七块`、`显式空块：score 分支标记为 legacy（不回退默认块）`、`未配块（无 blocks 字段）仍回退默认七块`。
  - 角标相邻三条全过：`角标紧邻国家时生效` / `角标被别的块隔开时不生效` / `国家为空时角标也不生效（不得输出孤立 HK¹）`。

## ④ 静态 UI 复核

### 4.1 语义 CSS 变量 --card/--accent/--success 等是否仍有未定义引用

扫描口径：`frontend/src` 全部 `.css/.ts/.tsx`，定义 = `--x:` 声明点，引用 = `var(--x)` 逐处计 fallback 有无。共 **23 个已定义变量**（亮/暗各一套语义色板在 `styles/index.css:8-41` 与 `:123-150`）。

- **曾报的未定义变量全部已修好**，且定义点与 round4 修复一致：
  - `--card`：定义 `styles/index.css:34`（亮 `#ffffff`）/ `:146`（暗 `#101012`）；唯一引用 `ExportDialog.tsx` 底色 `background:var(--card)`（经构建产物确认），浅色主题下不再回落深底。
  - `--accent`：定义 `:35`（亮 `#1d4ed8`，白底 6.70:1）/ `:147`（暗 `#60a5fa`）；`auth.css` 订阅框 focus 此前用未定义的 `--accent` 整条 outline 失效的问题，定义补齐后生效（代码注释 `:32-33` 自述原因为「此前全仓未定义，var() 引用失效会让声明整条作废」）。
  - `--success`：定义 `:37`（亮 `#15803d`）/ `:149`（暗 `#4ade80`）；`GroupNodesPanel.tsx` 状态色引用现可达（此前无定义且无回退）。
  - `--danger`：定义 `:36/:148`；全仓 22 处引用，**仅 3 处无 fallback**（`ExportDialog`/`GroupDetailDrawer` 内 `var(--danger,#dc2626)` 均有 fallback，其余多有 `#dc2626` 回退）——现 3 处无回退引用也因定义已存在而命中，风险已消除。
  - `--warning`：定义 `:38/:150`，5 处引用全带 fallback。
- **残留「未定义」仅 1 个变量、1 处引用，且不是真未定义**：
  - `--stack-label`（`styles/index.css:525` `content: var(--stack-label)`，无 fallback）。定义不在 `:root` 而是每单元格内联注入：`GroupsTable.tsx:88-108` 七处以 `['--stack-label' as any]: "'备注：'"` 等带引号字符串逐个注入（列名+分隔符整体入变量，正是 §13 记录的合法写法：`content` 不接受拼接 `var(--x) ": "`）。
    无 fallback 的后果仅限：若某 `stack-label` 单元格漏注入，窄屏堆叠下 `::before` 内容为空（列名不显示），桌面不受影响。现七列全注入，故**真实残留 = 0 处真未定义**；按静态扫描口径计 **1 个变量（实例化定义，运行期可达）**。
- **新发现（独立于上，属 auth 入口）**：`auth.css` 声称「颜色全部复用主应用 CSS 变量、主题切换自动跟随」（`auth.css:6`），但 auth 三入口（`main-login.tsx:13`/`main-setup.tsx:7`/`main-share.tsx:7`）只 `import './auth.css'`，**不加载 `styles/index.css`**；构建产物 `dist/auth.css` 中 `:root` 计数为 **0**（`dist/app.css` 为 1），且 auth 页 HTML 只引 `/auth.css`（见 `dist/auth/login.html`）。
  后果：auth 页用到的 `--surface-*/--text-*/--border*/--btn-primary-*/--danger/--font-mono` 等在该页**无定义、无 fallback**（少数如 `var(--danger,#dc2626)` 有回退，主体无），变量声明整条作废——背景回落 transparent、边框/文字色回落 inherit/currentColor，深浅主题切换对 auth 页不生效。
  这不是本轮期望的四项变量（--card/--accent/--success 在 auth.css 中未被引用），单独记为 **auth 入口变量定义缺失**；报告结论按「期望变量」口径统计时不计入，但按「全仓真未定义」口径它是唯一一处成批出现，建议在 auth 入口补 `:root` 语义色板或引入 `styles/index.css`（本代理不改）。

### 4.2 原生 dialog 是否仍始终挂载（未被 R4/R8 改回卸载式）

全仓 `<dialog>` 共 **4 处**，无一为卸载式：

| 处 | 挂载点 | 证据 |
|---|---|---|
| `GroupDetailDrawer.tsx:611` 主抽屉 | 始终挂载，`style display:open?'flex':'none'` | `dialogRef.current` + `showModal()/close()` effect `:264-268`；注释 `:312` 明写「不能在关闭时 return null 卸载」 |
| `GroupDetailDrawer.tsx:1259` 生成配置预览 | 始终挂载（在主抽屉内） | `previewDialogRef`，`openMihomoPreview:552` `showModal()`，关闭走 `close()` |
| `ExportDialog.tsx:130-131` | 始终挂载 | `dialogRef` + effect `:41-46`；注释 `:37-39` 引本仓真实事故（return null → close 无处调用、遮罩残留） |
| `GroupSharesPanel.tsx:190-191` | 始终挂载 | `dialogRef` + effect `:58-61`；注释 `:56`「始终挂载，只用 showModal()/close()」 |

- 父级挂载证据：`GroupsView.tsx:448-475` 三面板均为直接渲染（`open={detailPos>=0}` / `open={exportGroup!==null}` / `open={sIdx!==null&&!!sharesName}`），无条件卸载分支；注释 `:448/:463/:471` 三处均述明始终挂载原因。
- 卸载式检查：`grep "if (!open) return null"` 在 dialog 组件上 **零命中**（仅注释提及该反模式）；其余 `return null`（`App.tsx:451` 时间为空、`ConfigView.tsx:422` 渲染分支、`GroupsView.tsx:271-272` 目标相同时跳过重排）均与 dialog 生命周期无关。
- `App.tsx` 已无 dialog 残留（密钥弹窗改原生 dialog 后已收编，`grep dialog App.tsx` 为空）——不构成回退。

结论：**R4/R8 未改回卸载式，4 处 dialog 全部始终挂载，模态遮罩残留的旧坑未复发。**

### 4.3 FRONTVIEW-01 补默认七块后，前端 effectiveBlocks 回退与后端是否一致

一致。三态逐项对齐（证据均为当前源码行号）：

| 三态 | 前端 | 后端 |
|---|---|---|
| 未配（字段缺失） | `resolveDraftBlocks`(:159) 缺失/null → `undefined`；`effectiveBlocks`(`GroupDetailDrawer.tsx:351-352`) `rawBlocks===undefined` → `DEFAULT_NAME_BLOCKS` 七块（仅预览，**不写回草稿** :345-346）；`namingCount`(:409) 按 `effectiveBlocks.length>0?1:0`，未配徽标=1 | `ResolveGroup`(`config/group.go:409` 默认取 `global.NameBlocks`，`:449-451` 仅 `g.NameBlocks!=nil` 才覆盖)；OriginDefaultConfig 七块 `config/config.go:338-346`（country→countryTag→index→speed→platform→isp→custom）|
| 显式空 `[]` | `resolveDraftBlocks` 返回 `[]`；`effectiveBlocks` 取原样空(:352)；`namingCount`=0(:409)；`previewNameFromBlocks` 空块走 `legacyName`(`namingPreviewCore.js:249-252`)，绝不回填默认块 | `g.NameBlocks!=nil`（显式空非 nil）→ 覆盖为显式空(`group.go:449-451`)；`EffectiveNameBlocks` `len==0` 返回 nil(`group.go:264-266`)→ 走旧 switch |
| 自定义列表 | `effectiveBlocks` 原样(:352)；所有操作（增/删/ISP 联动/改文本/重排）以 `rawBlocks===undefined` 为门决定取默认或现值(:418/:424/:439/:457/:474)，显式空从空起步(:418) | 整体覆盖全局默认(`group.go:449-451`，非浅拷贝 append；`config/name_blocks_test.go:93` 浅拷贝用例锁死不叠加）；无效块类型过滤后全无效返回 nil(`group.go:269-282`) |

- 默认顺序两边逐字相同：前端 `namingPreviewCore.js:33-41` `DEFAULT_NAME_BLOCKS`（country, countryTag, index, speed, platform, isp, custom）= 后端 `config.go:338-346`。
- 前端未配回退**不写草稿**（`GroupDetailDrawer.tsx:345-346`、`setBlocks` 仅用户操作时落配置 :412-414），与后端 nil 继承（不落盘显式空，见 round8 的 `marshalGroupsBlock` 删键）的口径闭环一致——round8 落盘跳修复后，nil 不再被写成 `[]` 冲掉继承，前端预览的「未配=默认七块」与后端生效值不再分叉。
- 命名预览脚本 59 项中三态/角标用例全过（上），与代码证据互相印证；`previewBranch`(`namingPreviewCore.js:392-394`) 显式空返回 `'legacy'` 与后端旧规则分支一致。

### 4.4 顺带静态确认（未改，仅记录）

- `GroupDetailDrawer` 的「放弃改动」按钮(:1242-1256) 直接 `onClose()`，不再调已删除的假想函数 `requestClose` —— round4/§36.8 记录的「困在抽屉」旧坑未复发（grep 全仓 `requestClose` 仅该处注释提及）。
- `previewDialogRef` 的注释掉代码块(`:1242`) 为历史修复说明，不影响运行。

## ⑤ webui/static/dist 产物与源码对应、是否需入库

- 对应：本次全量 `vite build` 后 `git status -- webui/static/dist` = **10 文件 M（app.js/css、auth.css、index.html、auth/{login,setup,share}.html、login.js、setup.js、share.js）+ 3 未跟踪 chunk**，`git diff --stat` 63+/62−。
  - 3 个未跟踪 chunk：`AuthShell.BUgEDeCg.js`、`auth.BzZZIqSi.js`、`ErrorBoundary.ze6wwTTX.js`（均为本次构建生成的新 hash；同目录旧 hash 文件 `AuthShell.CxA4A0yo.js`、`ThemeSwitch.CVRr9bsl.js`、`auth.BInNKEwg.js` 仍被 git 跟踪）。
- **需入库**：`webui/static/dist/` 是 `//go:embed static/*` 的运行必需资产，`.gitignore:62-65` 已用 `!webui/static/dist/` 显式否定 `dist/` 规则（`git check-ignore -v webui/static/dist/app.js` 无输出被忽略的证据，文件可正常追踪）。按 CLAUDE.md §7/§20 纪律：改源码 → `vite build` → 产物提交 → `go build`/Docker，缺产物入库则容器跑旧界面。
- **入库前置动作（重要）**：本次 `npx vite build` 本身不删旧 chunk（`emptyOutDir=false` 多入口共享目录所致，见 untracked 脚本 `frontend/scripts/prune-orphan-chunks.mjs` 头注释）。现 dist/chunks 共 6 文件，其中 3 个为已无引用的旧 hash（git 跟踪）+ 3 个新 hash（未跟踪）。直接提交将把旧无引用 chunk 一并打进二进制（`embed` 全量打包）。建议流程：先 `node frontend/scripts/prune-orphan-chunks.mjs` 清孤儿 → 复跑 `vite build` 确认引用不变 → `git add` 新 hash 文件并 `git rm` 已删旧 hash，或至少登记「删除 3 个旧 hash chunk」——本代理未运行该清理脚本（范围外：只报告），未手改 dist。
- 工作区另有大量前端源码未提交改动（`frontend/src/*` 24 文件 M + 2 新增文件未跟踪，见构建前 status），非本代理引入；dist 的 10 改 + 3 新增与之对应。

## 结论（最重要 UI 结论）

期望的四项（构建/类型/命名脚本/三项 UI 静态复核）：构建与类型零错误、命名 59/59、语义变量期望项全部有定义且深浅两套齐全、4 处原生 dialog 全部始终挂载、FRONTVIEW-01 三态前后端一致——**全部过关**。唯一需 lead 决断的是新发现的 auth 入口变量缺失（`auth.css` 不加载 `styles/index.css` 的 `:root` 定义，登录/初始化/分享页主题变量在产物中无定义，主体无 fallback），及入库前 prune 旧 chunk 的动作；两者均在本代理「只验证不修」范围外，未动手。

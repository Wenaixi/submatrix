# R7 二次核实 — glue-front + proxy-save NEW 项（只核实不修源码）

依据：`round6/glue-front.md`、`round6/proxy-save.md` 全部 NEW 项。逐项亲自构造只读探针核实（探针在仓库外 `/tmp/opencode/probe2`，`GOPROXY=off`，跑完不留仓库文件；未改源码、未 commit）。工作目录 `D:\newC\work\submatrix`。

统计：**confirmed 3 / refuted 1 / downgrade 2**（共 6 项：glue-front NEW-1/NEW-2/NEW-3、proxy-save NEW-1/NEW-2、PROXY-4 partial 口径）。
- confirmed：glue-front NEW-1（P1 成立）、glue-front NEW-3（P3 成立）、proxy-save NEW-1（P3 成立，当前无行为差异）。
- refuted：proxy-save NEW-2 的「盲视」表述在当前代码下不成立（精确 `want` 逐字对照已锁死 api_key 残留）→ 判 refuted（或至多 P4 测试加固建议）。
- downgrade：glue-front NEW-2 由 P3 降为 P4（否定行顺序实测无吞噬、`.env.example` 在上下文；`**/*.tmp` 过宽当前无命中）；PROXY-4 partial 的口径分叉由「分叉」降为「缺一格对照表 + 保存层 fragment 漏放行」（真实分叉点不在 history 而在相对 `#fragment`）。

最危险一条：glue-front NEW-1——WebUI 一次任意保存就把未触碰组从「继承默认七块」静默改写成「显式空走旧规则」，预览与落盘分叉且无任何日志/提示。

---

## glue-front NEW-1 [P1] nil name-blocks 经 WebUI 保存回写成显式 [] — verdict=confirmed，建议 P1（不降级）

### 双向追踪（代码路径逐跳）

1. **字段定义（无 omitempty）**：`config/group.go:242`
   `NameBlocks []NameBlock \`json:"name_blocks" yaml:"name-blocks"\`` —— yaml/json 均无 `omitempty`。对照 `Priority`（`:238` 有 `yaml:"priority,omitempty"`），本字段刻意/遗漏地没有。
2. **后端三态语义（nil≠[]）**：`config/group.go:240-241` 注释 + `ResolveGroup` `:447-451`：
   `if g.NameBlocks != nil { res.NameBlocks = g.NameBlocks }`，先以 `res.NameBlocks = global.NameBlocks`（`:409`）继承。所以 **nil→继承全局默认七块**；**显式空 `[]NameBlock{}`→覆盖为 nil 走旧规则**（`EffectiveNameBlocks` `len==0` 返回 nil，`:263-265`）。
3. **全局默认七块**：`config/config.go:228`（全局字段）+ `:338-346` `OriginDefaultConfig.NameBlocks` 默认七块。`app/config.go:46-47` `loadConfig` 浅拷贝默认后 Unmarshal——无键保留七块（探针见下）。
4. **前端加载不归一**：`getGroupsHandler`（`app/server.go:1614-1619`）直接 `c.JSON` 下发 `config.GlobalConfig.Groups`；nil 切片 JSON 输出 `null`（探针确认 `"name_blocks":null`）。前端 `GroupsView` 仅 `getConfig` 取 platforms（`:86-91`），**从不对 groups 做归一化**（`grep name_blocks|NameBlocks` 在 GroupsView 零命中）；`resolveDraftBlocks`（`namingPreview.ts:154-159`）：`raw===undefined||raw===null → undefined`（未配），`[] → []`（显式空）。所以 GET 下发的 `null` 正确落到「未配」态，抽屉预览走 `DEFAULT_NAME_BLOCKS`（`GroupDetailDrawer.tsx:351-353`）。
5. **前端保存原样提交**：`GroupsView.tsx:346` `saveGroups(groups)` → `client.ts:244-247` `JSON.stringify({groups})`，整份 GroupItem 原样发出。未触碰组 `name_blocks=null`（或新组 `undefined`，`model.ts:188` 注释「null 与 undefined 在保存 JSON 里同样省略/变 null」），**前端不写空数组**。
6. **后端绑定**：`saveGroupsHandler`（`app/server.go:1691-1702`）`ShouldBindJSON(&req)`，`req.Groups []config.GroupConfig`。JSON `null`→Go `nil` 切片；`undefined`（字段省略）→同样 `nil`。**这一跳不丢信息**。
7. **落盘整段重写（丢信息点）**：`app/server.go:1786` `marshalGroupsBlock(req.Groups)` → `app/config_migrate.go:1159-1161` `yaml.Marshal(map[string]any{"groups": groups})`。因 tag 无 `omitempty`，goccy 把 **nil 切片输出为 `name-blocks: []`**（探针实测），`replaceTopLevelSection`（`:1792`）整段替换 groups 块写盘。
8. **重载语义翻转**：重载后该组 `NameBlocks` 为非 nil 空切片 → `ResolveGroup` 不再继承 → `EffectiveNameBlocks()==nil` → 走旧 switch。**用户从未打开过该组、从未动过块列表，仅保存一次（哪怕只改优先级），即被写成显式空。**

### toggle 同步中招（第二入口）

`toggleGroupHandler`（`app/server.go:1872`）：锁内从磁盘 `yaml.Unmarshal`（`:1907`）读出无键组（`NameBlocks==nil`，探针确认）→ 翻转 `Enabled` → `:1923` 同一 `marshalGroupsBlock` → 同样输出 `name-blocks: []`。**行内启用开关一次点击即触发同一回写**，无需走保存按钮。

### 最小复现证据（亲自跑的只读探针）

仓库外 `probe2`（`replace => D:/newC/work/submatrix`，`GOPROXY=off`）：

- `TestProbeNameBlocksRoundTrip`：nil 组 `yaml.Marshal` 输出含 `name-blocks: []`；Unmarshal 回读 `nil=false len=0`；`ResolveGroup(*OriginDefaultConfig)` 得 `res.NameBlocks nil=false len=0, eff nil=true` —— **与显式空组的输出逐字不可区分**，证明回写后三态不可恢复。
- 同探针：JSON 往返 nil→`null`→nil（不丢）；缺失字段→nil（不丢）。**丢失点唯一在 yaml 落盘跳，不在前端序列化、也不在 GET 下发。**
- `TestProbeTogglePath`：磁盘无键组读入 `nil=true` → 翻转后 marshal 含 `name-blocks: []`（含该行）。
- `TestProbeGlobalNull`：全局无键/`name-blocks: null` → 保留默认七块（`len=7`）；显式 `[]` → `len=0`。与 round6 探针一致，本条无问题，丢失只在组级落盘支。

### 是否真冲掉 FRONTVIEW-01 修复

**是，真冲掉。** FRONTVIEW-01 的验收是「无键继承默认七块、显式空覆盖、自定义整体替换」（`config/name_blocks_test.go:72-100`，本轮复跑 PASS），这些只覆盖**读路径**。写路径（WebUI 保存/toggle）每次都把 nil 洗成 `[]`，等于**默认七块的修复只在「从未保存过」时成立**；现行配置里无 `name-blocks` 键的组（即新组模板 `:188` 期望的正常形态）保存一次即永久退回旧规则，且抽屉仍按 `undefined` 预览默认七块——正是 FRONTVIEW-01 要消灭的「预览说七块、落盘走旧规则」换了触发点复发。建议维持 **P1**，修法方向与 round6 一致（tag 加 `omitempty`，或 `marshalGroupsBlock` 对 nil 跳键），落地须复跑本探针 + 三态回归。

---

## glue-front NEW-2 [P3] .dockerignore 否定行顺序与 `**/*.tmp` 过宽 — verdict=downgrade，建议 P4

### 证据

- 文件现状（`.dockerignore:70-94`）：根段 `.env`/`.env.*`/`!.env.example`（70-72）在前，GLUE-2 追加段 `**/.env`/`**/.env.*`/`!.env.example`/`!**/.env.example`（87-90）在后，**重复 `!.env.example` 并存**（72 与 89），且末尾又加一条根否定 `!.env.example`（89）。
- dockerignore 语义：规则按文件顺序应用，**后出现的否定行可重新包含先前被排除的路径**，但已排除的目录不能被其下文件否定行重新包含（父目录排除陷阱）。根目录 `.env.example`：70-71（根 `.env`/`.env.*` 命中）→72 否定重新包含 →87-88（`**/.env.*` 再次吞噬）→89（`!.env.example` 重新包含）→90（`!**/.env.example` 再确认）。**最终命中取决于引擎顺序语义**，round6 已指出未实测——本轮仍无 docker 复跑，不臆断；但终态在当前文件顺序下有两条否定行兜底（89+90），被吞噬的概率低于 round6 的担忧。重复行本身无功能危害，仅噪音（建议删 72 或 89 一条）。
- `**/*.tmp` 命中核查：全仓 `find -name '*.tmp'`（排除 node_modules）**零命中**——仓库内当前没有任何合法 `*.tmp` 源文件/测试夹具会被误伤。它能命中的是原子写残留（`app/atomicfile.go:33` `CreateTemp(dir, base+".tmp-*")` 产出 `*.tmp-*` 形态，由 `config/*.tmp-*` 与 `**/*.tmp` 双覆盖）。round6 的「过宽」是**将来风险**而非现行命中。

### 判定

「顺序敏感、需实测」与「过宽可能误伤」两点在文本上成立，但**当前无实际误伤、无凭据泄漏面，后果仅为示例文件可能缺失（低）**。维持 P3 偏高，**降为 P4**：建议合并重复否定行、收窄 `**/*.tmp` 为 `**/*.tmp-*`，并实跑一次 `docker build --target builder` 断言哑 `.env`/`x.pem`/`.subctl-x.tmp` 不在上下文、`.env.example` 在。无构建证据前不升回 P3。

---

## glue-front NEW-3 [P3] 孤儿 chunks 堆积 — verdict=confirmed，建议 P3（维持）

### 证据（亲自核）

- `webui/static/dist/chunks/` 现存 6 文件，本轮逐一核对入口引用（`app.js`/`login.js`/`setup.js`/`share.js` + html）：入口只引用新三份哈希 `ErrorBoundary.ze6wwTTX.js`、`AuthShell.BUgEDeCg.js`、`auth.BzZZIqSi.js`。
- **无任何入口引用的三份**：`AuthShell.CxA4A0yo.js`（849B）、`ThemeSwitch.CVRr9bsl.js`（146035B）、`auth.BInNKEwg.js`（944B）。`grep -rl` 证实 `CxA4A0yo`/`BInNKEwg` 仅命中自身文件，`ThemeSwitch` 在四入口及 html 中零命中（源码 `App.tsx:17` 仍 import，但打包后已内联或换哈希，旧哈希文件成为孤儿）。
- 关键增量：三份孤儿**均已被 git 跟踪**（`git ls-files` 三份全在），且 `git check-ignore` 返回未忽略——**不是本地残留，是已入库的死文件**，每次 `vite build`（`emptyOutDir: false`，`frontend/vite.config.ts:10`，多入口共享目录必需）只增不减。Round6 记为「GLUE-16 已知取舍的实测落点」，本轮确认属实且已扩大到入库面。
- 影响：镜像内嵌（`webui/embed.go:9-10` `//go:embed static/*`）多带约 148KB 死代码，`ThemeSwitch` 一份尤其大；无功能危害（未被引用即不会加载）。维持 **P3**，修法为构建后清理未引用 chunks 或定期 prune，不改 `emptyOutDir`。

---

## proxy-save NEW-1 [P3] EnsureScheme 对 `[::1]:8199` 无 scheme 取到 `[` — verdict=confirmed，建议 P3（维持，当前无行为差异）

### 证据

- `proxy/parse/url_utils.go:32`：`loopbackHostLiteral(strings.Split(s, ":")[0])`，`"[::1]:8199/x"` 首段恒为 `"["`，回环判定恒假。探针实测：
  `EnsureScheme("[::1]:8199/x") = "http://[::1]:8199/x" | Split[0]="[" | loopbackHost=false`，与 `127.0.0.1`/`localhost` 的 `true` 对照鲜明。
- 但兜底 `:36` 亦返回 `"http://" + s`，结果前缀相同，**当前无行为差异**。探针同时确认 `example.com:8199/x` 走兜底 http、`raw.githubusercontent.com/...` 走 https（`:27`），均不变。
- 测试盲区属实：`proxy/parse/url_utils_r4_test.go:20-24` 只断言前缀 `strings.HasPrefix(got, "http://")`，测不出分支。决策原文（`decision-proxy-save.md:18-19`）明确要求「漏 `::1` 带方括号形态会误判」须防，回归断言①含 `[::1]:8199` 三字面量——该条的**意图**（零 DNS + 判本机）未被此测试锁死（耗时断言只测 `.invalid` 一例）。
- 横向对照：`utils.WarpURL`（`utils/utils.go:41`）直接对整串调 `IsLoopbackLiteralURL`，**无此切分 bug**；`IsLoopbackLiteralURL`（`config/group.go:594-602`）含 `http://` 前缀回退，对 `[::1]:8199` 本可正确判定。

### 判定

**confirmed，维持 P3。** 属「分支假命中 + 测试读不出来」，将来若兜底改 https 默认会静默漂移。修法建议（只审不修）：`:32` 改 `net.SplitHostPort` 或直接整串 `utils.IsLoopbackLiteralURL(s)`，并补一条能区分分支的断言（断言回环短路命中而非仅前缀）。

---

## proxy-save NEW-2 [P3] no_token 测试只查 token= 对 api_key= 盲视 — verdict=refuted，建议 P4（至多测试加固）

### 证据

- NEW-2 指 `save/no_token_in_output_test.go:98` 核心不变式 `strings.Contains(got, "token=")` 只查 token。但同函数循环 `:94-96` 对每例做**精确 `want` 逐字对照**：`?api_key=secret` 子例（`:57-61`）的 `want` 为无参 URL，若输出残留 `api_key=` 必与 `want` 不符直接报「内容不符」——**当前已锁死，非盲视**。本轮复跑 `TestStripProviderTokens` 10 子例全 PASS。
- NEW-2 的条件句「若后续有人改断言为只跑不变式」是未来假设，不是现行缺陷。现行失效需同时改掉精确对照才会变盲，而届时不变式本身也会被改——属测试维护风险，非测试强度缺口。
- 附：不变式 `:98` 用小写 `token=`，`Token=` 残留靠 `:63-67` 子例的精确 `want` 兜底，同样已锁。

### 判定

**refuted（当前代码下不成立）。** 建议在 `:98` 循环里顺手加一行大小写不敏感的 api_key 断言是合理的加固，属 P4 测试卫生，不构成 P3 缺陷。

---

## PROXY-4 partial 口径分叉是否成立 — verdict=downgrade（分叉点修正），建议 P2→P3 记账

### Round6 的 partial 理由

相对/同源绝对 history 一致拒绝（对），但外站绝对 `https://mirror.example.com/group/x/history.yaml` 被保存与运行时双双放行（`group_fetch_test.go:159,189-195` 固化为期望），注释口径不完整、对照表缺格。

### 亲自核后的结论：history 分叉不成立，真实分叉在相对 fragment

1. **history 外站放行是决策明示的预期行为，不是分叉。** 决策原文（`decision-proxy-save.md:22,25`）：修法①「history 是否算产物路径一次定死（建议：仅相对形态与本程序同源形态算）」，回归断言③「外站绝对 `…/group/x/history.yaml` 保存结论与运行时结论**一致**（逐条对照表断言）」。现行实现：外站 history 不匹配产物正则（`config/group.go:586` 只认 all/all-raw/mihomo）→ `ValidateSubURL` 放行（`:664-668` 非回环）→ 运行时 `expandAbsoluteGroupURL`（`proxy/group_fetch.go:462-463` 非产物原样返回）。**保存放行 + 运行时原样拉取 = 结论一致**，与断言③逐字对齐。Round6 称「实际结论是『一致放行』而非决策分工里『一致拒绝同源、放行外站』的对照表」——**恰恰相反**，「一致放行外站」正是决策分工本身；注释（`group_fetch.go:477-478`「相对与绝对同源形态一致拒绝」、`group.go:582-584`）写的是同源口径，无不完整。缺的只是同源绝对 history 一格的显式断言（`TestValidateRuntimeConsistencyPROXY4:157` 有同源回环 all 被拒，但无同源公网域名 history 被拒——该格由网关白名单 `app/gateway.go:145` + `groupFileAllowed:39-44` 拒 history 兜底，且同源判定走 `sameOriginAsSelf:506`，机器人可测但非安全缺口）。
2. **真实分叉在 `app` 保存层的相对 fragment/query（本轮新发现，round6 未点名）**：运行时 `config.ValidateSubURL`（`group.go:652-661`，经 `groupArtifactRelConfig`）允许 `[?#].*` 后缀；但 WebUI 保存入口 `isValidSubURL`（`app/server.go:1668-1669`）用独立正则 `groupArtifactRelPattern`（`:1641`，**不含 query/fragment 后缀**）。探针实测：该正则对 `/group/x/all.yaml#tag` 与 `/group/x/all.yaml?token=k` 均判 false 而运行时判 true——**「能拉却存不进」**，正是 PROXY-4 要消灭的「能存却拉不到」的镜像。保存层两处测试（`app/group_save_validation_test.go`、`app/config_scheme_test.go:144-161`）均无 fragment 用例，未锁此格。
3. 根因同 NEW-1 类：两份正则各自维护。`config.GroupArtifactRelPath` 已是「全仓唯一」（`group.go:582`），`app` 层的 `groupArtifactRelPattern` 是漏收敛的第二份。

### 判定

**downgrade：原 partial 的 history 理由不成立（属误判，建议撤销该降级理由）；真实缺口是 `app` 保存层相对 fragment/query 与运行时口径不一致。** 后者后果是可用性（带 `#tag` 的组间引用经 WebUI 保存被误拒，需手改配置或去掉 fragment），非安全绕过，建议 **P3** 记账：`isValidSubURL` 改调 `config.ValidateSubURL`（或引用 `GroupArtifactRelPath`），并补 fragment/query 两格断言。PROXY-4 本体（同源收敛、回环拒绝、fragment 运行时能力）**可由 partial 升为 pass 附 P3 跟进**，或保留 partial 但理由改写为上述 fragment 缺口——不应再以 history 外站放行为降级依据。

---

## 验证命令汇总（本轮实跑）

- 仓库外探针：`TestProbeNameBlocksRoundTrip`（三态 yaml/json 往返 + Resolve）、`TestProbeTogglePath`（toggle 落盘回写）、`TestProbeEnsureScheme`、`TestProbeGlobalNull`、`TestProbeFragmentSaveLayer`（app 正则对 fragment/query 判定）→ 全部 PASS，输出见上文逐项。
- `go test ./config/ -run 'TestResolveGroupNameBlocksInheritance|TestOriginDefaultNameBlocks'` → PASS
- `go test ./proxy/ -run 'TestValidateRuntimeConsistencyPROXY4|TestExpandGroupRelativeURLPathTraversal'` → PASS
- `go test ./save/ -run TestStripProviderTokens` → 10 子例 PASS
- `find . -name '*.tmp'`（排除 node_modules）→ 零命中；`git ls-files webui/static/dist/chunks/` → 三份孤儿均已跟踪；`git check-ignore` → 未忽略

最危险一条：glue-front NEW-1——WebUI 一次任意保存（或行内启停开关一次点击）就把未触碰组从「继承默认七块」静默改写成「显式空走旧规则」，预览与落盘再次分叉且无任何日志/提示，用户无从察觉，且已写盘不可逆（重载后与真显式空不可区分）。

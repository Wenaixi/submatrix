# R2 对抗复核（front-views，20 条）

方法：只审不修。逐条回原文（`artifacts/review-10r/round1/front-views.md`）与当前源码双向核对，证伪优先。结论四档：confirmed / refuted / downgrade（真但严重度须降）/ upgrade。

统计：confirmed 11（01、02、11、12、14、15、16、17、18、19、20），downgrade 5（03、04、05、06、09），refuted 4（07、08、10、13），upgrade 0。P1 清单（复核后仍成立）：FRONTVIEW-01、FRONTVIEW-02。最被夸大：FRONTVIEW-07（见该条）。

---

## FRONTVIEW-01 | P1 | confirmed（P1 保留，触发面比标题窄）

- 前端回退链：`resolveDraftBlocks` 在草稿无 NameBlocks 三键时返回 `undefined`（`frontend/src/views/groups/namingPreview.ts:154-159`）；抽屉 `effectiveBlocks = rawBlocks===undefined ? DEFAULT_NAME_BLOCKS(七块) : rawBlocks`（`GroupDetailDrawer.tsx:348-353`，常量 `namingPreviewCore.js:33-41`），预览三入口（`previewNodes/editorLine/tagInfo`）全吃 `effectiveBlocks`（`GroupDetailDrawer.tsx:361-384`）；徽标 `namingCount` 却用 `nameBlocks`（未配时为空 → 恒 0）（`GroupDetailDrawer.tsx:408-411`）。编辑器显示七块、徽标报 0，同一界面自相矛盾，属实。
- 后端分支：默认配置只给 `Platforms` 四项、无 `NameBlocks`（`config/config.go:273-282`），字段注释自认「为空表示沿用旧字段…直到迁移完成」（`config/config.go:226-228`）；`ResolveGroup` 全局未配即 nil、组级 `!=nil` 才覆盖（`config/group.go:407,445-449`）；`EffectiveNameBlocks()` 空返回 nil（`config/group.go:261-263`）→ `updateProxyName` 走旧 switch（`check/check.go:1873-1888` 有块分支 vs `1900-1918` 旧 switch）。
- 迁移不能兜住全部情形：`migrateLegacyNameFields` 仅当文本含旧四键（`app/config_migrate.go:142-149,1179-1197`）才把旧字段换算成块（`app/config_migrate.go:1208-1238`，结果是 legacy 派生块如 `[rawName]`，从不是默认七块）；且迁移只在启动期跑，UI 保存组配置后同进程重载不重跑迁移（`app/server.go:1583-1588` 接口回的是原始 `GlobalConfig.Groups`，无块即无块）。故「全局+组都没配块、且无旧键可迁」时，前端默认七块 vs 后端旧 switch 的不一致真实存在；典型 example 配置（`config/config.yaml.example:19-22,290-296`）启动迁移后块已落盘、两端一致，不在此列。
- 附带假注释：抽屉「没配块时用默认顺序（与后端迁移生成的结构一致）」（`GroupDetailDrawer.tsx:345`）与 Core 同句（`namingPreviewCore.js:32`）均不成立——迁移从不生成默认七块。
- 判定：机制与后果均成立，P1 保留；但标题「未配 name-blocks 时」须收窄为「未配块且未被迁移写过块时」。

## FRONTVIEW-02 | P1 | confirmed（P1 保留）

- 前端：探测区在 `!checkAlive` 时整块折叠为一行说明（`GroupDetailDrawer.tsx:334,708,820-825`），但命名区无条件渲染（`GroupDetailDrawer.tsx:828` 起）且预览无条件计算（`GroupDetailDrawer.tsx:361-368,970-1008`）；`namingFieldsFromDraft` 入参根本没有 `checkAlive` 项（`namingPreview.ts:117-145`），预览核心的 speed/platform/isp 块只看 `checkSpeed/mediaCheck/ispCheck`（`namingPreviewCore.js:300-318`），不看测活总控。
- 后端：免检节点在 `distributeJobs` 直接进 `resultChan`（`check/check.go:832-844`），全仓 `updateProxyName` 唯一调用点在媒体阶段（`check/check.go:1240`），免检与协议过滤两路都不经过；函数头注释亦明示「免检路径绕过本函数」（`check/check.go:1892`）。
- 判定：关测活后命名区仍可拖块改后缀、预览继续生成国旗/角标/探测标签，而落盘恒为原名（仅去重补号），误导成立，P1 保留。注：块配置本身会落盘、后续开启测活即生效，故属「预览说谎+死编辑」而非数据损坏。

## FRONTVIEW-03 | P2 → downgrade P3

- 机制属实：`Timeout` 是非指针 `int`（`config/group.go:213`），缺键序列化为 0，`numTextsFromDraft` 显示 `"0"`（`GroupDetailDrawer.tsx:57`），`parseNumField` 空值回退也写 0（`GroupDetailDrawer.tsx:495-496`）；后端 0 → 默认 8000（`config/group.go:137,391,456-458`），语义一致。
- 但输入框旁 tooltip 已明说「留空或填 0 用默认 8000ms」（`GroupDetailDrawer.tsx:717`），仅剩「显示 0 不如占位友好」的体验问题，无误写、无数据后果 → P3。

## FRONTVIEW-04 | P2 → downgrade P3

- 事实部分对：`newGroupTemplate` 里 `MinSpeed:null/minSpeed:undefined`、`SuccessLimit:null/successLimit:undefined`、`ISPMode` 三键全 null（`frontend/src/views/groups/model.ts:161,168,183`），JSON 序列化确实丢 undefined 的 camel 键。
- 但后果判断反了：两键后端均是指针（`config/group.go:197,228`），`ResolveGroup` 中 null 继承全局、显式 0 覆盖全局（`config/group.go:418-420,459-462`）——全局配了非零值时 null 与 0 本就不同义，UI 区分两态恰是正确的，原报告「实则都不限」只在全局也为 0 时成立。真实残留仅「三键齐写名不副实」的整洁问题 → P3。

## FRONTVIEW-05 | P2 → downgrade P3

- 机制属实：`useEffect(()=>setText(String(value)),[value])` 无聚焦守卫（`frontend/src/views/groups/NumericSpinner.tsx:21-23`），`commit` 空串回退原值（`NumericSpinner.tsx:38-46`）。
- 但触发需「正文聚焦键入中途」与「父级改 Priority」同一时刻；常态下点别的控件先触发 blur 提交，拖拽入口对 input 有守卫（`GroupsTable.tsx:67-69`），且 App 层 `loadData` 有 dirty 拦截不整份覆盖（见 08）。可达窗口极窄、无落库损害 → P3。

## FRONTVIEW-06 | P2 → downgrade P3

- `key={idx}` 属实（`GroupsTable.tsx:63-65`），行内控件全走 idx 闭包（`GroupsTable.tsx:90-120`）亦属实。
- 但后果链大部分被现有设计消解：NumericSpinner 的草稿随 `value` prop 变化由 effect 同步（`NumericSpinner.tsx:23`）；`key={idx}` 恰是 §36.4 记录在案的取舍（改组名 key 会在临时重名时产生重复 key）；面板三件套已有 clamp/findByName 保护（`GroupsView.tsx:361-375`）。残留仅「键入优先级时被邻组拖拽」这类时序，与 05 同源 → P3。

## FRONTVIEW-07 | P2 → refuted ★最被夸大

- 原报告自己的证据即推翻标题：正则 `/\s+#.*$/` 要求 `#` 前有空白（`ConfigView.tsx:270`），`https://x/#frag` 的 `#` 前是 `/`，根本不命中；R1 正文亦自认「`/#` 不命中…本项建议降 P3」「实际后果仅限显示误导」。标题却仍标 P2，自相矛盾。
- 更进一步：被剥掉的「值 + 空格 + #注释」按 YAML 纯标量规则本就是行尾注释，剥离是正确语义；且保存回传整份 YAML 原文、只替换被改键行（`ConfigView.tsx:284-307`），磁盘值不会被显示值截断污染。不存在缺陷 → refuted（P2 标题与正文结论自相矛盾，是全篇最夸大的一条）。

## FRONTVIEW-08 | P2 → refuted

- 代码与描述一致（`App.tsx:184-228,248-274`），但原报告结论自己写明「最终一致，无丢数据」「无用户可见损害」：后发 `loadData` 递增 seq 使旧轮 stale 直接返回（`App.tsx:187-193`），旧轮 finally 不清 inflight、由未 stale 的新轮清（`App.tsx:223-227`）正是注释声明的正确语义（`App.tsx:184-186,223-226`）；`setGroupsError('')` 只在成功且非 stale 时走（`App.tsx:193-194`）；覆盖由 dirty 守卫挡住（`App.tsx:198`）。这是正确实现，不是残留缺陷 → refuted。

## FRONTVIEW-09 | P2 → downgrade P3

- 机制属实：`epochRef.current++` 在 `await clearLogs()` 之前（`MonitorView.tsx:89-98`），失败时旧日志留屏、下一轮 poll（≤2s）回带。
- 后果仅「短暂显示与磁盘不符」数秒，无数据损失，原报告亦自认「实际只是慢一拍」→ P3。

## FRONTVIEW-10 | P3 → refuted

- 崩溃路径不可达：后端 `nodeViewItem.Name` 带 `json:"name"` 无 omitempty（`save/save.go:978`），且由 `toStringField` 兜底恒为字符串（缺失→`""`，`save/save.go:1029,1048-1056`）；前端类型亦为必填 `name: string`（`frontend/src/api/client.ts:340-341`）。`n.name.toLowerCase()`（`AnalysisView.tsx:535`）的 `n.name` 不可能为 undefined，空串合法。
- `proto.toUpperCase()`（`AnalysisView.tsx:322`）的键来自 JSON 对象，天然为 string；三处 `key={idx}`（`AnalysisView.tsx:319,360,618`）均为无本地状态的静态行，无配对错误后果。「历史文件缺 name」在现行序列化下不可构造 → refuted。

## FRONTVIEW-11 | P3 | confirmed（P3 潜伏，与原判一致）

- 依赖数组确含 `selfIdx`（`GroupDetailDrawer.tsx:259`），兜底键 `#idx:${selfIdx}` 确在（`GroupDetailDrawer.tsx:236`）；但现行挂载方传了 `openName`（`GroupsView.tsx:450-455`）且键判重靠 ref 早退（`GroupDetailDrawer.tsx:237`），兜底分支当前不可达。属实为潜伏项，P3 不降不升。

## FRONTVIEW-12 | P3 | confirmed（P3，与原判一致）

- cleanup 在每次 dirty 变化前发 `false` 属实（`GroupDetailDrawer.tsx:400-403`），父级经 `drawerDirty` 合并上报（`GroupsView.tsx:106-109,455`），App 侧以 `groupsDirtyRef` 守覆盖（`App.tsx:113-114,198`），闪断窗口确存在但极小；且保存写回有按组名守卫（`GroupsView.tsx:283-297`），后果止于草稿作废。P3 维持。

## FRONTVIEW-13 | P3 → refuted

- 主链一致原报告已自证（占位符填号、左基名分组：`save/save.go:238-296,793-796`）。所谓残留「含 index 仍同名 → 后端二次补号、预览少一号」：save 层先按左基名填序（同基名节点得到裸名、`-1`、`-2`…必然互不相同，`save/save.go:257-276`），再 `RenameDuplicateNodes`（`save/save.go:806`）对互不相同的名字是 no-op；原报告给的触发例「基名相同、右段不同」恰恰填号后不同名（`mtf|机房` vs `mtf-1|住宅`），不触发二次补号。仅剩构造性跨前缀碰撞，预览不模拟它不构成功能缺陷 → refuted。

## FRONTVIEW-14 | P3 | confirmed（P3，与原判一致）

- 后端 X 标签要求 `res.X && !Contains(baseName,"⁻¹") && !Contains(baseName,"🏴‍☠️")`（`check/check.go:1717-1720`）；预览 X 无 baseName 判据（`namingPreviewCore.js:182-184`）。Gemini 预览缺省推 `GM`（`namingPreviewCore.js:205-216`），后端 `Region==""` 直接 continue（`check/check.go:1749-1751`）。偏差属实，但预览卡已标注示例值（`GroupDetailDrawer.tsx:1001-1005`），P3 维持。

## FRONTVIEW-15 | P3 | confirmed（P3，与原判一致）

- `document.execCommand('copy')` 未查返回值即报已复制（`GroupDetailDrawer.tsx` 同族 `GroupSharesPanel.tsx:165-180`，177 无判据）；ExportDialog 同路径已查 bool（`ExportDialog.tsx:104-115`）；`statsDetail` 缓存不失效（`GroupSharesPanel.tsx:140-141` 注释自认）。均属实，P3 维持。

## FRONTVIEW-16 | P3 | confirmed（P3，与原判一致）

- `handleTriggerGroupCheck` 无 busy/seq 守卫（`GroupsView.tsx:197-205`），相邻 `handleToggleEnabled` 有 seq 守卫（`GroupsView.tsx:165-193`）。双击双发、后端 409 至多刷 toast，无数据损害，P3 维持。

## FRONTVIEW-17 | P3 | confirmed（P3，与原判一致）

- 前端缺失回退 `pro_full`（`frontend/src/views/groups/model.ts:97-100`，注释 `model.ts:153-154` 自认与后端不同），后端空值回落 `acl4ssr`（`config/group.go:373-376`）。仅限手写配置未写 `rule-preset` 且未走 UI 保存的路径，UI 显示与实际检测不一致属实，P3 维持。

## FRONTVIEW-18 | P3 | confirmed（P3，与原判一致）

- 间隔路径 `parseInt` 不验尾字符（`ConfigView.tsx:402-412`），时/分/月路径有 `/^\d+$/`（`ConfigView.tsx:419-420`，失焦路径 `ConfigView.tsx:803`）；`flushNum` 空串回退原值与时框失焦空值保留一致（`ConfigView.tsx:415-418,798-801`）。尾字符被吞属实，P3 维持。

## FRONTVIEW-19 | P3 | confirmed（P3，与原判一致）

- `parsePlatforms` 只认 2~4 空格块式列表、`split('#')[0]` 剥注释、遇非列表行 break（`GroupsView.tsx:38-62`）；流式 `platforms: [a,b]` 解析为空 → 沿用默认四项（`GroupsView.tsx:84-91`），与后端结构化解析偏差属实，P3 维持。

## FRONTVIEW-20 | P3 | confirmed（P3，与原判一致）

- `#${groupName}` 直拼未编码（`ExportDialog.tsx:77-82`，token 已编码；格式清单 `ExportDialog.tsx:8-17` 与后端一致，原报告已核对）；后端组名正则限制 ASCII（`app/server.go:1592`），特殊字符仅能来自绕过保存的历史数据；`selected` 切组不清（`ExportDialog.tsx:29,47-73`）属实但无实际危害。P3 维持。

---

## 汇总

| 档 | 条目 |
|---|---|
| confirmed（维持原级） | 01 P1、02 P1、11–20 中除降/refuted 外的 P3 十条中的 11、12、14、15、16、17、18、19、20 |
| downgrade | 03（P2→P3）、04（P2→P3）、05（P2→P3）、06（P2→P3）、09（P2→P3） |
| refuted | 07、08、10、13 |
| upgrade | 无 |

P1 清单：FRONTVIEW-01、FRONTVIEW-02（均 confirmed，预览与落后盘不一致；01 触发面须收窄为「未配块且未被迁移写过块」）。

最被夸大：FRONTVIEW-07——标 P2 却正文自认降 P3，且被剥注释的规则本身符合 YAML 语义、回传不丢数据，实际无缺陷。

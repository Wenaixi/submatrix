# R1 前端视图审查（frontend/src/views/**）

审查范围：`frontend/src/views/**` 全部 15 文件（groups 族 11 文件 + ConfigView/AnalysisView/MonitorView），并连带 `App.tsx`/`api/client.ts` 与后端 `config/group.go`、`check/check.go`、`save/save.go`、`proxy/rename.go`、`app/config_migrate.go` 对照。基线：CLAUDE.md 第 12/13/32/37 节（第 12 节双键/三态约定、第 13 节 dialog 与脏拦截、第 32 节命名预览三文件分层、第 37 节 front-views 已修清单）。命名预览断言已实跑：`node frontend/scripts/check-naming-preview.mjs` → 59 项全过。只审不修，未跑 vite build，未改源码。

---

## FRONTVIEW-01 | P1 | GroupDetailDrawer.tsx:411 + namingPreviewCore.js:33-41 + GroupsView.tsx:28

- **证据**：`const namingCount = nameBlocks.length > 0 ? 1 : 0;`（411）；`DEFAULT_NAME_BLOCKS = [country, countryTag, index, speed, platform, isp, custom]`（namingPreviewCore.js:33-41）；`DEFAULT_PLATFORMS = ['iprisk','openai','gemini','youtube']`（GroupsView.tsx:28）。后端 `config.OriginDefaultConfig`（config/config.go:273）只给了 `Platforms` 四项，未给 `NameBlocks`（全仓 grep 无生产赋值）；`ResolveGroup`（group.go:407）`NameBlocks: global.NameBlocks`，全局未配即 nil → `EffectiveNameBlocks()`（group.go:261-263）len==0 返回 nil → 走旧 switch（check.go:1873）。
- **触发条件**：组与全局都没配 `name-blocks`、也没触发旧字段迁移（`hasAnyLegacyNameKey` 为假，config_migrate.go:143）时，任意组打开抽屉。
- **后果**：实际生效命名是旧 switch（多为原名或 `🏴‍☠_N`），抽屉却按「未配 → 默认七块」预览（effectiveBlocks，Drawer.tsx:351-353），徽标 `namingCount` 又恒为 0——预览说谎且两处说法自相矛盾，与第 39 节「默认顺序 country→…→custom」的承诺不符（该承诺在代码里无赋值点）。
- **建议修法**：二选一收口——在 `OriginDefaultConfig` 补全局 `NameBlocks` 默认七块（与前端常量逐项一致）；或前端「未配」时走 legacy 预览。后端注释称「与首次迁移生成的结构一致」须改为真实来源。
- **置信度**：高

## FRONTVIEW-02 | P1 | GroupDetailDrawer.tsx:329-342,702-707

- **证据**：`checkAlive` 单独折叠探测项（341-342 等开关在 `checkAlive ? … : …` 块内，708-825），但命名预览无条件渲染（970-1008），且 `namingPreviewCore.js` 的 speed/platform/isp 块只看 `checkSpeed`/`mediaCheck`/`ispCheck`（300-318），不看 `checkAlive`。后端注释明示「免检路径绕过 updateProxyName……这几个子项对它们本就零生效」（check.go:1892-1894），免检直放行保留原名。
- **触发条件**：抽屉里关掉「连通测活总控」，命名区仍可拖块、改后缀，预览继续生成国旗角标与探测标签。
- **后果**：免检组预览显示的改名在落盘时根本不发生，与 FRONTVIEW-01 的预览不可信叠加，直接误导命名预期。
- **建议修法**：`checkAlive` 为假时整块折叠命名编辑区并隐藏预览，只留一行「免检不改名」说明（与探测区同口径）；或预览入参带 `checkAlive` 并短路到原名。
- **置信度**：高

## FRONTVIEW-03 | P2 | GroupDetailDrawer.tsx:53,495,496

- **证据**：`const fallback = key === 'timeout' ? 0 : …`（495）把组级 `timeout` 空值写 0；tooltip 自己写明「留空或填 0 用默认 8000ms」（717）。后端 `ResolveGroup`（group.go:441-443）`if g.Timeout > 0` 才覆盖，即 0 → 默认 8000，与前端 0 一致。但 `numTextsFromDraft`（57）用 `d.Timeout ?? d.timeout ?? 0`，后端未写该键时 JSON 里是 0、输入框显示 0 而非 8000；且此处用 `??` 之外无更细口径（`Timeout` 非指针，0 与「未配」在 JSON 层不可分）。
- **触发条件**：组配置里没有 `timeout` 键，或用户在抽屉里清空测活超时框失焦。
- **后果**：输入框显示 0，用户无法从界面区分「默认 8000」与「显式 0」；保存时写 0，后端回落 8000，界面却一直显示 0，误以为超时被关。非数据损坏，故 P2。
- **建议修法**：`timeout` 文本空时显示占位「默认 8000」且 `parseNumField` 空值返回 0 保持后端语义；或后端把 Timeout 改指针三态（改动面大，后排）。
- **置信度**：高

## FRONTVIEW-04 | P2 | model.ts:151-153,161,183 + config/group.go:226,228

- **证据**：注释称 `MinSpeed`/`SuccessLimit`/`ISPMode` 取「全局继承」，`newGroupTemplate` 填 `MinSpeed: null, minSpeed: undefined`（161）、`SuccessLimit: null, successLimit: undefined`（183），`ISPMode: null` 三键全 null（168）。后端 `ResolveGroup`：`MinSpeed` nil 继承全局（group.go:416-418 附近）；`SuccessLimit` 先取全局（`res.SuccessLimit = global.SuccessLimit`），组级 nil 不覆盖——全局默认 0（config.go:220 `SuccessLimit int32` 零值，无默认赋值），check 层 `>0` 才生效（check.go:653），故 null 与 0 等价；`ISPMode` nil 或空串都继承（group.go:430 附近）。
- **触发条件**：在系统设置页为全局 `success-limit`/`min-speed` 配非零值后新建组，或抽屉清空 `minSpeed`/`successLimit` 框。
- **后果**：`cleanJSON`/`JSON.stringify` 会把 `minSpeed: undefined` 丢键、把 `MinSpeed: null` 发 null，snake/Pascal 两键一致、camel 键缺失——读取走 `??` 兜底无碍，但「三键齐写」名不副实；`SuccessLimit` 空=null 与填 0 在前端被当两态，实际同义，用户以为填 0 = 显式不限、留空 = 继承全局限额，实则都不限。属三态压平误导，P2。
- **建议修法**：两键统一 `undefined`（或统一 null 并在 UI 注明「留空与 0 同义」）；`MinSpeed` 保持 null 三态（后端确分 null/0）。
- **置信度**：高

## FRONTVIEW-05 | P2 | NumericSpinner.tsx:21-23,38-46

- **证据**：`useEffect(() => { setText(String(value)); }, [value])` 无条件同步（23）；`commit` 在空串时 `setText(String(value))`（41）。灵魂在「草稿只在失焦提交」（19-20）。问题：`value` 是受控 prop，行内 `onPriorityChange`→`handlePriorityChange`→`patchGroup` 改父 `groups` 数组 → 新 `value` → effect 覆盖正在键入的中途草稿（如刚输 `-` 或 `-9`）。键盘重排/拖拽重编号本身也会触发同一 effect（注释自认）。
- **触发条件**：表格里正在 Priority 输入框键入 `-999` 中间态（还未失焦），同一时刻任意父级 `setGroups`（批量启停、邻行开关、拖拽重编号）使该行 `Priority` 引用变化。
- **后果**：未提交草稿被父值覆盖，光标后字符丢失，与 F-10 立意相悖；无数据损坏（仍未落库），但优先级编辑是 groups 族的显式保存项，丢字会让用户填错数后保存错序。
- **建议修法**：effect 只在非聚焦时同步，或父级比较新旧 `value` 仅在外部重编号（如拖拽来源标记）时同步；草稿非空且聚焦时跳过覆盖。
- **置信度**：中

## FRONTVIEW-06 | P2 | GroupsTable.tsx:63-65 key={idx} + GroupsView.tsx:325,371-377

- **证据**：行 `<tr key={idx}>`（63-65），其余状态全走 `idx` 闭包（onToggleEnabled、onOpenDetail 等）；父级 `clampIdx`（GroupsView.tsx:362-365）与 `detailPos/findByName`（368-371）只护面板三件套，行内控件无同类保护。§36.4 却写明「key={idx} 改用组名在编辑期间临时重名时反而产生重复 key」——临时重名期间（抽屉改名未保存）重复 key 会让 React 配对错行。
- **触发条件**：拖拽后立即点行内启用开关；或重命名临时重名期间列表重渲染。
- **后果**：`key={idx}` 时 NumericSpinner 草稿 state 粘到错组（拖拽重排后 effect 同步会自愈大多情形，常态后果有限；仅「正在键入优先级时被邻组拖拽」这类时序成立）。已记为已知设计取舍，故 P2 而非 P1。
- **建议修法**：行组件拆出并在 key 上带稳定身份（组名允许临时重名时 key 用 `idx+name` 组合或内部 id 字段）；至少拖拽落点后清 NumericSpinner 草稿。
- **置信度**：中

## FRONTVIEW-07 | P2 | ConfigView.tsx:267-270,643-653 — 读时剥注释与写时加引号不对称的残段

- **证据**：`readYamlValue` 对未加引号的值用 `v.replace(/\s+#.*$/, '')` 剥行尾注释（270）；但 `writeYamlValue` 对 text 一律双引号（284-289）。第 37 节 front-views 已称「写时转义、读时不反转义」死循环已修（现为抽草稿而非逐键回写，见 322、325），但未加引号的旧配置值（如手写的 `public-url: https://x/#frag`）仍被读时剥成截断值；输入框显示截断值，用户改另一个键点保存，整份 YAML 原样回传磁盘值不丢——实际后果仅限显示误导。
- **触发条件**：config.yaml 里任一 text 顶层键是手写裸值且含 ` #`。
- **后果**：设置页表单项显示被截断的错值，用户据此「修正」会写坏 URL（触发保存后后端校验拦下，不直接落盘坏值）。P2。
- **建议修法**：读时对含 `#` 的裸值不剥（YAML 裸标量 `#` 前有空格才是注释，`/#frag` 的 `#` 前无空格本就不应剥——正则 `\s+#` 已要求空格，`/#` 不命中，故此条实际只影响「值后跟空格注释」；保留作 P3 记账）。修法：无需改逻辑，只需在存疑时整行保留原文回写已做到（写时只替换该键行）。本项建议降 P3。
- **置信度**：中

## FRONTVIEW-08 | P2 | App.tsx:184-228,248-274 — loadData 的 seq 在途标记被保存后刷新清掉

- **证据**：`loadData` 头无 inflight 守卫、直接 `loadSeqRef.current++`（187）；轮询（253-274）才有在途守卫。`visibilitychange` 和保存后 `onRefresh`（GroupsView.tsx:351）都会调 `loadData()`。第 37 节称此条已修（「dirty 提到 App 层并拦截覆盖」），现 `if (!groupsDirtyRef.current) setGroups(...)`（198）确实守住覆盖；但 seq 语义：后发的 `loadData` 使先发的一轮 `isStale()` 直接 return → `loadInflightRef` 永远不被先发轮清，只有后发轮 finally 清——最终一致，无丢数据。
- **触发条件**：慢网络下保存后紧接页面切回触发两次并发 loadData。
- **后果**：陈旧响应被丢弃是对的；仅 `groupsError` 在失败轮被 `setGroupsError('')` 清空又在另一轮失败时重设，无用户可见损害。属「大部分已修、残留仅竞态收尾不一致」，P2 记账。
- **建议修法**：`loadData` 入口与轮询同守卫（在途则只递增 seq 后直接返回，或合并）；`setGroupsError('')` 移入成功且非 stale 时。
- **置信度**：中

## FRONTVIEW-09 | P2 | MonitorView.tsx:175-182,89-98

- **证据**：进度 `done/total` 换算（167-171）分母取 `proxyCount`，与后端 `TelemetryStatus.progress` 口径注释一致；`handleClear` 先 `epochRef.current++` 再 `await clearLogs()`（90-92），在途 poll 响应已带旧 epoch 被丢（37），但 `clearLogs` 失败时 toast 报错而 epoch 已递增、旧日志留在屏上——下一次 poll 两秒后回带，实际只是慢一拍。
- **触发条件**：清屏请求失败或轮询恰压线返回。
- **后果**：短暂显示与磁盘不符，无数据损失。P2（仅注记，实际影响小于 FRONTVIEW-03/04）。
- **建议修法**：`epochRef` 在清屏成功后才递增，或失败时回滚 epoch。
- **置信度**：高

## FRONTVIEW-10 | P3 | AnalysisView.tsx:359,449,618 key={idx} + proto.toUpperCase 假定

- **证据**：榜单/黑榜/节点行均 `key={idx}`（360、450、618）；`proto.toUpperCase()`（322）假定 `protocol_distribution` 键必为字符串（JSON 键天然为 string，成立）。筛选 `n.name.toLowerCase()`（535）未守 `n.name` 为空——后端 `nodes-view` 白名单含 name，但历史池旧记录无 name 时会抛。
- **触发条件**：历史 `nodes-view.json` 缺 name 的节点被前端读到。
- **后果**：整页抛错（渲染期）白屏。白名单结构在后端 `buildNodeViewPayload` 固定，缺 name 概率低，故 P3。
- **建议修法**：过滤前 `(n.name || '')`；行 key 改 `${n.name}-${i}`。
- **置信度**：中

## FRONTVIEW-11 | P3 | GroupDetailDrawer.tsx:231-259 初始化 effect 依赖 [open, selfIdx, openNameProp]

- **证据**：`initKeyRef` 注释自认「不能靠依赖数组控制初始化时机」（219-224），实现用组名 ref 判重（236-238）已正确；但依赖数组仍含 `selfIdx`——排序后 `selfIdx` 变而 `openNameProp` 不变时 effect 重跑，仅靠 ref 早退（237）。若 `openNameProp` 为空（父级未传）则回退 `#idx:${selfIdx}`（236），拖拽重排后 key 变 → 草稿被按新下标组重置。
- **触发条件**：App 直挂抽屉且不传 openNameProp（现行 GroupsView 传了，见 GroupsView.tsx:454），即该兜底分支当前不可达。
- **后果**：现行链路无影响；兜底分支一旦被其它入口复用即复现 §35.10-H 的草稿静默重置。P3 潜伏。
- **建议修法**：删 `selfIdx` 兜底，key 只认组名；取不到组名时不初始化。
- **置信度**：高

## FRONTVIEW-12 | P3 | GroupDetailDrawer.tsx:217,401-403 dirty 上报 effect cleanup 发 false

- **证据**：`useEffect(() => { onDirtyChange?.(dirty); return () => onDirtyChange?.(false); }, [dirty, onDirtyChange])`（400-403）。cleanup 在每次 dirty 变化前发 false，父级 `setDrawerDirty` 短暂回 false → App `groupsDirtyRef` 闪断。若此时恰逢 `loadData` 回包且 `groupsDirtyRef.current` 为 false，整份覆盖 groups，正在编辑的抽屉草稿 baseline 仍在本地但底层组已被磁盘值替换——点「保存本组」时 `handleApplyDetail` 的 `findByName` 守卫（GroupsView.tsx:288）能拦下写错组，故后果止步于「草稿作废」而非写错组。
- **触发条件**：抽屉脏状态变化的一拍内 App.loadData 回包。
- **后果**：极小窗口闪断，实际可达性低（dirty 变化高频但 loadData 回包窗口小），P3。
- **建议修法**：cleanup 只在卸载时发 false（空依赖 + ref 读最新 dirty），分离上报与卸载两条路径。
- **置信度**：中

## FRONTVIEW-13 | P3 | namingPreviewCore.js:325-326 index 形态与 save 回填口径

- **证据**：预览 `segments.length===0 && n>1 → push(String(n-1))`（326）与后端占位符自成一段（check.go:1671-1673）+ save `stripIndexPlaceholder` 空 seq 时 `TrimPrefix/TrimSuffix(separator)`（save.go:289）一致；序号语义「首个裸名、后续 -1/-2」与 `resolveIndexPlaceholders` 按占位符左基名分组（save.go:254-289）一致——已核对一致，无漂移。此条仅注记：预览在「无 index 块」时末尾补 `-N`（367-369）与后端 `RenameDuplicateNodes`（save.go:219、806）一致，但块模式下名字已含 index 占位符时 `hasIndex` 为真不再末尾补（361-363），当两节点块拼结果相同、index 块又不在首段时，后端先 `resolveIndexPlaceholders` 再 `RenameDuplicateNodes` 会二次补号——预览未模拟后者，双同名时预览显示与落盘差一个末尾 `-N`。
- **触发条件**：块列表含 index，但切分后仍同名（不同 ISP 标签节点基名相同、右段不同，见 save.go:260 注释的分组键问题）。
- **后果**：预览少显示末尾补号，属纯展示偏差。P3。
- **建议修法**：预览在 index 已填后对重复项再补末尾 `-N`，或在预览卡注明「同名由去重再补号」。
- **置信度**：中

## FRONTVIEW-14 | P3 | namingPreviewCore.js:205-215 gemini/x 标签与后端判据

- **证据**：预览 gemini 走 `unlocked.gemini` 字符串（205-216），后端 `platformTagsFor`（check.go:1717 起）按 `res` 布尔字段拼；x 标签后端要求 `res.X && !Contains(baseName,"⁻¹") && !Contains(baseName,"🏴‍☠️")`（1717-1719），预览无 baseName 判据（182-184 一律 `!==false 就推 X`）。
- **触发条件**：含被封锁标记的基名（如角标含 `⁻¹`）节点，MediaCheck 开。
- **后果**：预览多出一个 X 标签，落盘没有。P3（示例值语义，卡片已注明示意，伤害有限）。
- **建议修法**：预览 platformTagsFor 传入已拼基名并复刻两条 Contains 判据。
- **置信度**：高

## FRONTVIEW-15 | P3 | GroupSharesPanel.tsx:166-180 copy 兜底未判 execCommand 返回

- **证据**：`document.execCommand('copy')` 未查返回值即报「已复制」（177-179）；ExportDialog 同路径已查 bool（ExportDialog.tsx:105）。另 `statsDetail[s.id]` 缓存永不失效（141 注释自认）计时统计会陈旧。
- **触发条件**：明文 HTTP 且浏览器拒绝 execCommand（如焦点不在文档）。
- **后果**：提示复制成功实际未复制，粘贴出空/旧内容。P3。
- **建议修法**：与 ExportDialog 对齐查返回值；统计缓存展开时重拉或加刷新钮。
- **置信度**：高

## FRONTVIEW-16 | P3 | GroupsView.tsx:198-205 triggerGroupCheck 无重入与在途序号

- **证据**：`handleTriggerGroupCheck` 无 busyRef/seq 守卫，双击连点发两笔 POST；后端 409 走 toast（403）故不产生双跑，但 toast 刷屏。相邻 `handleToggleEnabled` 已有 seq 守卫（137、168-170），单组拉取缺同等处理。
- **触发条件**：慢后端下在表格里连点 Play。
- **后果**：重复请求与重复 toast，无数据损害。P3。
- **建议修法**：复用 toggle 的 seqRef 或简单 busyRef。
- **置信度**：高

## FRONTVIEW-17 | P3 | model.ts:97-100 getRulePreset 缺失回退 pro_full 与后端 acl4ssr

- **证据**：前端 `g.RulePreset ?? … ?? 'pro_full'`（99）；后端 `ResolveGroup` 空值回落 `acl4ssr`（group.go:376-378）。模板注释自认「显式 pro_full 是产品默认选择，不是后端默认」（model.ts:153-154）——口径不一致是故意的，保存后组级显式写入 pro_full，摘要徽章与抽屉一致，不构成写错。后端若直接读未保存的磁盘组则按 acl4ssr，与 UI 显示的 pro_full 不同。
- **触发条件**：手写 config.yaml 的组不写 rule-preset，UI 显示 PRO 全量，实际检测按 ACL4SSR。
- **后果**：显示与实际检测不一致（仅限未走 UI 保存路径）。P3。
- **建议修法**：前端回退改为 acl4ssr，或注释改为「与后端一致」并在后端 ResolveGroup 默认改 pro_full（二选一，跨端需同步）。
- **置信度**：高

## FRONTVIEW-18 | P3 | ConfigView.tsx:426-431 flushNum 空串回退与 schedule 原值

- **证据**：`flushNum` 空串返回 fallback（schedule.hour 等）（418）；小时框清空失焦时 onBlur 直接 `setHourText(null)` 保留原值不 toast（801 `if (raw==='') return`），与 handleSave 的 flushNum 一致——两处都把空当原值，无漂移。残留：`parseInt('12abc')` 在 interval 路径（404）不验尾字符，`12abc` 被 parseInt 成 12 即钳到 60，toast 称「最小 60」与输入不符；hour/minute/monthday 路径已验 `/^\d+$/`（420）。
- **触发条件**：间隔框输 `abc`（NaN 拦下）或 `30x`（parseInt 得 30 → 钳 60）。
- **后果**：尾字符被静默吞，提示与输入对不上。P3。
- **建议修法**：interval 路径同样加 `/^\d+$/` 校验。
- **置信度**：高

## FRONTVIEW-19 | P3 | GroupsView.tsx:38-62 parsePlatforms 手写 YAML 行解析

- **证据**：只认 2~4 空格缩进的 `- 项`，注释剥离用 `split('#')[0]`（53）——平台名含 `#` 时截断（现实平台名无 #，可忽略）；`platforms:` 后非缩进项即 break（59），注释行/空行续行（58）。后端 platforms 走 YAML 结构化解析（config.go:215），形态为流式 `platforms: [a,b]` 时前端解析为空 → `if (parsed.length)` 不覆盖，沿用 DEFAULT_PLATFORMS（90）——恰好等于后端缺省四项，流式写了其它平台则预览用默认四项错配。
- **触发条件**：config.yaml 写流式 platforms 或非标准缩进。
- **后果**：命名预览平台标签顺序/种类与落盘不符。P3。
- **建议修法**：补流式 `[...]` 解析，或注释明确「仅支持块式」并在解析为空时信任后端缺省（现行为）。
- **置信度**：高

## FRONTVIEW-20 | P3 | ExportDialog.tsx:81 buildURL 组名未编码 + token 拼串

- **证据**：`#${groupName}` 片段直拼（81），注释称组名被后端正则限制为 ASCII（80）——但该限制只在保存时校验，历史组名若含 `#`/`?`（绕过保存的旧数据）会污染片段；`token` 已 encode（79）正确。格式清单（8-17）与后端 `exportableFiles`（export_api.go:60-69）逐项一致，已核对无项；`selected` 状态切组不清（29 只初值），切到另一组仍停在上次选中的格式——链接随后按所选格式拼，无实际危害。
- **触发条件**：含特殊字符的历史组名开导出面板。
- **后果**：复制链接片段错位，不影响服务端拉取。P3。
- **建议修法**：`#${encodeURIComponent(groupName)}`；切组时 reset selected 到默认（可选）。
- **置信度**：中

---

## 已核对正常（不计条目，防止下一轮重复上报）

- **双键登记覆盖**：`model.ts` DUAL_KEYS 31 项 vs 后端 `GroupConfig` JSON tag 32 项（`name,type,text` 等里 `type/text` 属 NameBlock 子结构、`providers/rules` 属 RuleOverrides 子结构，组级字段 31 项全登记）；未知字段抛错（model.ts:55）成立。§12 称「61 字段」已是旧数，现行 31 组级字段全覆盖。
- **草稿重置主链**：Drawer initKeyRef（231-259）+ GroupsView 面板身份改组名（128-129、367-377）+ App dirty 守卫（198）已修复 §35.10-H/I 三条 P1，本轮无回归。
- **下标越界**：`getGroupName(undefined)` 安全（model.ts:68-70）、渲染期 clampIdx（362-365）、删除 realign（270-277）三层齐全。
- **命名预览块链**：角标紧邻语义（namingPreviewCore.js:284-292 vs check.go:1641-1646）、国旗正则（74-83 vs rename.go twoASCIILetters）、国家名表 56 项逐项与后端一致（rename.go:93-115 vs Core:88-105）、59 项断言全过。
- **竞态**：Monitor inflight+epoch（17-44）、Analysis seq（502-519）、Shares seq+groupNameRef（30-35）、Export seq（34），均有在途序号守卫。
- **dirty 拦截**：Drawer Esc/cancel（275-281）、× 按钮（645-650）、遮罩 `!dirty`（621）；App beforeunload（176-178）。仅 FRONTVIEW-12 的上报闪断残留。

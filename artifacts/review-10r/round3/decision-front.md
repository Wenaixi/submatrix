# R3 决策（front-ui + front-views，共 37 条）

定级依据 CLAUDE.md §37.4 三档：fix-now = 可达且后果落在安全绕过/权限误判/数据被他人看到或覆盖/请求被拒/进程停机/产物错误；fix-later = 真实但当前不可达或仅体验/一致性；drop = 不可构造或后果链断在消费方。refuted 全部 drop。等级取 R2 复核后等级。

## 统计

| 档 | 数 |
|---|---:|
| fix-now | 2（FRONTVIEW-01 P1、FRONTVIEW-02 P1） |
| fix-later | 29 |
| drop | 6（FRONTUI-07、FRONTUI-17、FRONTVIEW-07、08、10、13） |

## 逐条定级

### front-ui（17 条）

| ID | 等级 | 档 | 理由 |
|---|---|---|---|
| FRONTUI-1 | P2 | fix-later | modal 下 toast 不可见属实，但止于反馈丢失、无数据/产物后果。 |
| FRONTUI-2 | P3 | fix-later | 服务端 CAS 兜底证伪双跑后果，仅重复 toast + 状态闪烁。 |
| FRONTUI-3 | P3 | fix-later | 裸 fetch 无超时属实，仅 promise 悬挂，无 UI/数据后果；401 后果已证伪。 |
| FRONTUI-4 | P2 | fix-later | 浮层 Tab 后不收回属实，属键盘可达性体验缺陷，无数据后果；与 -5 同批修。 |
| FRONTUI-5 | P3 | fix-later | 仅 Esc 抢焦点一支成立（鼠标路径被事件顺序豁免），与 -4 同批修。 |
| FRONTUI-6 | P2 | fix-later | rAF 叠加泄漏属实，后果是 CPU/发热，不在 §37.4 fix-now 类别内。 |
| FRONTUI-7 | P3 | drop | 核心后果被同页全量国家列表证伪，残余仅 canvas 不可聚焦的形式缺口，修法与现有列表重复。 |
| FRONTUI-8 | P3 | fix-later | 全局 dialog:modal 劫持属实，但现存弹窗均已覆盖关键尺寸，仅形态偏离。 |
| FRONTUI-9 | P3 | fix-later | skip-link 后 main 整圈焦点环，纯视觉困惑。 |
| FRONTUI-10 | P3 | fix-later | GitHub 链接高 16px < 24px，补 padding 即可，不单独立项排期。 |
| FRONTUI-11 | P3 | fix-later | 未聚焦边框对比度不足，hover/focus 有缓解，属识别性体验。 |
| FRONTUI-12 | P3 | fix-later | border-radius !important 抹掉显式圆角，属维护陷阱而非错位断裂。 |
| FRONTUI-13 | P3 | fix-later | Switch 无名契约缺口，现存调用点全覆盖，潜伏不可达。 |
| FRONTUI-14 | P3 | fix-later | 拉取失败静默吞、顶栏陈旧值，属状态一致性体验。 |
| FRONTUI-15 | P3 | fix-later | 100vw/100vh 溢出收窄后仅移动端底部遮挡，体验项。 |
| FRONTUI-16 | P3 | fix-later | ErrorBoundary 不移焦点+无可复制信息，role=alert 已兜读屏一半。 |
| FRONTUI-17 | P4 | drop | 401 重复跳转幂等、root 缺失属模板事故（仓库模板恒带 #root），后果轻且低概率，不单独立项。 |

### front-views（20 条）

| ID | 等级 | 档 | 理由 |
|---|---|---|---|
| FRONTVIEW-01 | P1 | fix-now | 未配块且未被迁移写过块时预览七块 vs 落盘旧 switch，产物错误，见下确切修法。 |
| FRONTVIEW-02 | P1 | fix-now | 免检时命名区可编辑+预览生成探测标签而落盘恒原名，预览说谎+死编辑，见下确切修法。 |
| FRONTVIEW-03 | P3 | fix-later | timeout 显示 0 vs 默认 8000，tooltip 已写明，仅显示不友好。 |
| FRONTVIEW-04 | P3 | fix-later | 三键齐写名不副实，后端指针三态区分本正确，仅整洁问题。 |
| FRONTVIEW-05 | P3 | fix-later | 聚焦中草稿被父级覆盖，可达窗口极窄且无落库损害。 |
| FRONTVIEW-06 | P3 | fix-later | key={idx} 属已记取舍，后果链大部被 value 同步消解，与 -05 同源。 |
| FRONTVIEW-07 | refuted | drop | R2 refuted：剥注释符合 YAML 语义且回传不丢数据，P2 标题与正文自相矛盾。 |
| FRONTVIEW-08 | refuted | drop | R2 refuted：seq/stale 语义是正确实现，最终一致无丢数据。 |
| FRONTVIEW-09 | P3 | fix-later | 清屏失败短暂显示不符数秒，无数据损失。 |
| FRONTVIEW-10 | refuted | drop | R2 refuted：name 后端恒为字符串，崩溃路径不可构造。 |
| FRONTVIEW-11 | P3 | fix-later | selfIdx 兜底分支当前不可达的潜伏草稿重置，删兜底即可。 |
| FRONTVIEW-12 | P3 | fix-later | dirty cleanup 闪断窗口极小，后果止于草稿作废。 |
| FRONTVIEW-13 | refuted | drop | R2 refuted：填序后互不相同，二次补号触发例不成立，主链已自证一致。 |
| FRONTVIEW-14 | P3 | fix-later | 预览 X/Gemini 标签偏差，卡片已标注示例值，伤害有限。 |
| FRONTVIEW-15 | P3 | fix-later | copy 未查返回值+统计缓存不失效，轻量体验项。 |
| FRONTVIEW-16 | P3 | fix-later | 单组触发无重入守卫，后端 409 兜底，仅重复 toast。 |
| FRONTVIEW-17 | P3 | fix-later | rule-preset 前端 pro_full vs 后端 acl4ssr，仅手写未配且未走 UI 保存路径，UI 保存即自愈。 |
| FRONTVIEW-18 | P3 | fix-later | interval parseInt 不验尾字符，提示与输入不符，轻量。 |
| FRONTVIEW-19 | P3 | fix-later | parsePlatforms 不认流式写法，预览平台标签可能错配。 |
| FRONTVIEW-20 | P3 | fix-later | 组名片段未编码，仅绕过保存的历史数据可触发，不影响拉取。 |

## fix-now 确切修法

### FRONTVIEW-01（P1）：未配块时预览与落盘不一致——收窄范围后修法

**收窄后的触发范围（核准）**：全局与组均未配 `name-blocks`、**且启动迁移未写过块**时才成立——即配置文本无旧四键（`enhanced-tag/unify-name/node-prefix/suffix`，`app/config_migrate.go:1183-1197 hasAnyLegacyNameKey`）可迁、无现成块。以下情形两端本就一致、不在此条内：显式 `[]`（后端 `EffectiveNameBlocks` 回 nil 走旧 switch，前端走 legacy 预览）；全局已配块（组级 nil 继承，`config/group.go:407,447-449`）；迁移已把旧字段换算成块并落盘（`nameBlocksForLegacy`，结果是 legacy 派生块而非默认七块）；典型 example 配置启动迁移后块已落盘。

**选定修法（后端补默认，前端只对齐徽标）**：让后端「未配」真相与前端「未配→默认七块」一致，即 §39 已承诺、代码却缺赋值点的默认七块：

1. `config/config.go` 的 `OriginDefaultConfig`（:273）补 `NameBlocks: []NameBlock{{Type: NameBlockCountry}, {Type: NameBlockCountryTag}, {Type: NameBlockIndex}, {Type: NameBlockSpeed}, {Type: NameBlockPlatform}, {Type: NameBlockISP}, {Type: NameBlockCustom}}`，顺序与 `namingPreviewCore.js:33-41 DEFAULT_NAME_BLOCKS` 逐项一致。`ResolveGroup`/`EffectiveNameBlocks`/迁移逻辑不动：用户 YAML 显式配块（含显式 `[]`）经 Unmarshal 覆盖默认，迁移写过块的配置同样覆盖默认。
2. `frontend/src/views/groups/GroupDetailDrawer.tsx:408-411`：`namingCount` 改为按生效块计（`effectiveBlocks.length > 0 ? 1 : 0`），消除「编辑器七块、徽标 0」的同界面矛盾；:345 注释删「与后端迁移生成的结构一致」的假话，改述为与后端 `OriginDefaultConfig` 全局默认一致；`namingPreviewCore.js:32,396-398` 同步改注释（含「未配→继承全局/迁移默认块」一句改为真实来源）。
3. 不采用「前端未配走 legacy」备选：那会让抽屉对全局已配块的部署也误报旧规则，且与 §39 默认顺序承诺相反。

**是否需 vite build**：是。徽标逻辑与注释在前端，需 `cd frontend && npm run build` 重建 `webui/static/dist/` 产物（`webui/embed.go` go:embed），只改前端源码不重建则容器仍跑旧徽标。

**回归验证**：
- Go：`config/name_blocks_test.go` 补断言——以 `*OriginDefaultConfig` 为全局对空组 `ResolveGroup`，`EffectiveNameBlocks()` 恰为默认七块同序；组级显式 `[]` 仍覆盖为 nil（旧规则）；另以一份带自定义 `name-blocks` YAML 对默认值浅拷贝 Unmarshal，断言结果恰为自定义长度（防默认切片被 append 叠加）。
- 前端脚本：`node frontend/scripts/check-naming-preview.mjs` 现有断言（DEFAULT 顺序等）全过。
- 浏览器：临时配置删 `name-blocks` 与旧四键 → 重启 → 抽屉块列表七块、徽标 1、预览与块编辑一致；跑一轮检测，产物节点名走块模式；再把组设显式 `[]`，预览回旧规则。

### FRONTVIEW-02（P1）：免检时命名区死编辑+预览说谎

**修法**：`frontend/src/views/groups/GroupDetailDrawer.tsx` 的命名 `Section`（:828 起，内容 :836-1008）：以已有 `checkAlive` 变量（:334）为门，`false` 时只渲染与探测区（:820-825）同样式的一行说明（「免检模式仅直连放行节点，命名与打标不生效」），整块折叠块编辑、分隔符与预览；`true` 时原样渲染。不改 `namingPreviewCore.js`/`namingFieldsFromDraft`（不走「预览入参带 checkAlive 短路原名」备选：折叠与 §21 免检折叠规则同口径，且免检落盘块配置仍保留、开测活即恢复，本就不应让用户在免检下编辑生效）。

**是否需 vite build**：是，同理由需重建 `webui/static/dist/`。

**回归验证**：浏览器抽屉关「连通测活总控」→ 命名区仅剩说明行、无块行/无预览；重开测活 → 命名编辑与预览原样恢复；开关切换不产生未保存误报（baseline 不受影响）。`node frontend/scripts/check-naming-preview.mjs` 不受影响应全过。

# R2 对抗复核（front-ui，针对 round1 的 17 条）

复核方法：证伪优先。逐条回原文核对证据链、触发条件能否构造、用户可见后果是否成立，
并追调用方/服务端语义确认后果链没有在第二步断掉。只审不修，未跑 vite build，未改源码。

## 统计

| verdict | 条数 | 明细 |
|---|---:|---|
| confirmed | 11 | FRONTUI-1/4/6/9/10/11/12/13/14/15/16 |
| downgrade | 6 | FRONTUI-2（P2→P3）、3（P2→P3）、5（P2→P3）、7（P2→P3）、8（P2→P3）、17（P3→P4） |
| refuted（整条） | 0 | 无整条被推翻；2/3/5/7 各有一半后果被证伪，计入降级理由 |
| upgrade | 0 | 无 |

原判 P2 共 8 条（1–8）→ 复核后 P2 剩 3 条（1/4/6），P3 共 13 条，P4 1 条。**确认 P1：0 条。**

## 逐条裁定

### FRONTUI-1 — confirmed，P2（重点核：Toast 在原生 modal 下不可见的 z-order 机制成立）

- 机制核实：视觉 toast 是普通文档流元素 `div.matrix-toast-center`（`frontend/src/components/Toast.tsx:52-60`），
  样式为 `position:fixed; z-index:100000`（`frontend/src/styles/index.css:306-320`）。
  三个面板全部用原生 modal：`ExportDialog.tsx:43`、`GroupSharesPanel.tsx:60`、
  `GroupDetailDrawer.tsx:266` 均为 `d.showModal()`。按 HTML 规范，modal dialog 进入 top layer，
  **top layer 恒在所有非 top-layer 内容之上，z-index 再大也无效**——R1 的机制判断完全正确，
  且「调 z-index 无效」的修法警告成立。
- 触发可构造（大量现存调用点，非假想）：`ExportDialog.tsx:67,86,95-118`（复制成功/失败、链接未就绪）、
  `GroupSharesPanel.tsx:77,96,103,112-179`（创建/启停/删除/复制全走 toast）、
  `GroupDetailDrawer.tsx:562`（文件超 8MB 拒绝，toast-only）。
- 后果核实需修正 R1 的一处从宽表述：R1 称「面板内多有内联错误文案兜底」。
  逐面板看：ExportDialog 只有「获取链接失败」一支有内联文案（`ExportDialog.tsx:159-163`），
  复制成功/失败纯 toast；GroupSharesPanel **所有**操作反馈纯 toast，无一条内联
  （`GroupSharesPanel.tsx:96-179`，失败后列表状态不变，用户无从知道成败）；
  抽屉文件过大拒绝也纯 toast。读屏侧 live region 正常（`Toast.tsx:61-62` polite/assertive 双通道）。
  即 R1 的 P2 评级理由（有内联兜底）只对了约三分之一，但后果止于「反馈丢失」、
  操作本身状态多可由列表变化旁证，不升级 P1。**维持 P2 confirmed。**
- 修法方向与 R1 一致：toast 视觉层进 top layer（popover）或面板内联提示；勿调 z-index。

### FRONTUI-2 — downgrade（P2→P3）：机制成立，但 R1 的核心后果被服务端语义证伪

- 机制成立部分：`App.tsx:289-298` `handleQuickCheck` 无 pending 锁、无序号校验，
  按钮 `disabled` 只看 `telemetry?.checking`（`App.tsx:462`），telemetry 为 null/陈旧时可点；
  其 `getStatus()` 回写（`App.tsx:293-294`）不走 `loadSeqRef` 通道
  （对比轮询在 `App.tsx:254-271` 有 seq+inflight 双守卫），慢响应确可短暂盖新值。
- **被证伪的后果**：R1 称「第二次收到『启动失败』误导提示，实际已在检测」——不成立。
  服务端 `triggerCheckHandler` 无条件返回 200「已触发检测」（`app/server.go:1190-1193`）；
  重复触发在 `TriggerCheck` 被静默忽略（`app/app.go:486-493`：无缓冲 channel 非阻塞发送失败即 Warn 丢弃，
  且 `app.go:307-310` 每信号 `go triggerCheck()` 后由 CAS `app.go:498` 兜底，第二次根本进不来）。
  所以双击的真实后果是：两发 POST 都回 200、连弹两次「已启动」toast（`App.tsx:292`），无重复检测、无失败误报。
- 残余真实后果仅剩：顶栏状态短暂回退（陈旧快照覆盖）至多一个 3s 轮询周期，属闪烁级。
  且该窗口要求 getStatus 慢于随后一轮轮询响应，概率低。**降 P3。**

### FRONTUI-3 — downgrade（P2→P3）：裸 fetch 无超时成立，但「每次加载留 401 日志」的后果对所指路径不成立

- 成立部分：`auth/theme.ts:72-77` `syncPreferenceToServer` 裸 `fetch('/admin/theme')` 无 signal/超时；
  `App.tsx:143-146` 的 effect 依赖 `[themePref]`，挂载即执行 `savePreference`，每次打开页面都打一发，
  不论偏好是否变化。
- 被证伪部分：R1 称「服务端未登录场景下每次加载留一条无意义 401 日志」。该调用点在 `App`，
  而 App 只挂在需会话的 `/admin` 入口后（`main.tsx:12-20` 仅登录后布局引入 App；
  `theme.ts:68-70` 注释亦明确分享页不调用此函数）。已登录页面打这发请求是 200，不是 401。
  401 只可能发生在 LoginPage/SetupPage 的偏好 effect（`LoginPage.tsx:53`、`SetupPage.tsx:62`），
  不在 R1 所指的 App 路径上。
- 残余后果：无超时 fetch 在端点挂起时 promise 悬挂至浏览器自身回收；每次主题切换攒一个。
  无 UI 阻塞、无数据后果。**降 P3**（并入后续给 theme fetch 加超时即可，顺带可跳过挂载首发）。

### FRONTUI-4 — confirmed，P2

- 证据链完整：显隐只有触发钮挂 `onBlur={blurHide}`（`InfoTooltip.tsx:150`，`blurHide` 在
  `InfoTooltip.tsx:98-102` 只判 relatedTarget 是否落进 `tipRef` 子树）；
  浮层容器无 `onBlur/focusout`（`InfoTooltip.tsx:180-202` 仅 mouse 事件），
  浮层内关闭钮（`InfoTooltip.tsx:209-218`）无 blur 处理。
- 触发可构造：键盘聚焦问号钮（focusShow 展开，`InfoTooltip.tsx:90-94`）→ Tab 进浮层关闭钮
  （blurHide 因 relatedTarget 在子树内放行）→ 再 Tab 到下一个控件：此时路径上无任何收起钩子，
  浮层滞留、`aria-expanded` 仍为 true（`InfoTooltip.tsx:152`）。
- 后果补充：键盘用户后续只能靠重按 Esc 或鼠标点外部（`InfoTooltip.tsx:124-129`）偶然关掉；
  浮层 fixed 定位（`InfoTooltip.tsx:187-199`）会盖住所指表单区。**维持 P2。**

### FRONTUI-5 — downgrade（P2→P3）：Esc 抢焦点成立，鼠标路径大体被浏览器事件顺序豁免

- 成立部分（键盘）：浮层可见时 `document` keydown 无条件监听（`InfoTooltip.tsx:131-139`），
  任意 Escape 都执行 `closeAndRefocus()`（`InfoTooltip.tsx:121-123,109-113`），
  不判断当前焦点是否在 trigger/tip 子树内。浮层常由 hover 打开（`InfoTooltip.tsx:66-72`，
  100ms 延迟），用户正在别的输入框里编辑时按 Esc 想取消，会被夺回问号钮。
- 被证伪/大幅减弱部分（鼠标）：外部 mousedown 同样调 `closeAndRefocus()`
  （`InfoTooltip.tsx:124-129`），但 mousedown 先于默认聚焦动作：回焦之后浏览器随即把焦点
  给到被点元素，净效果焦点仍在用户点的控件上。R1 自己也标了「鼠标路径可能被浏览器覆盖」——
  复核确认该路径基本不成立。
- 残余后果只剩键盘 Esc 一支（多按一次 Tab 回位），**降 P3**；修法同 FRONTUI-4 可合并
  （focusout 子树判断 + Esc 仅子树内回焦）。

### FRONTUI-6 — confirmed，P2（且启动瞬间即泄漏，不止 resize/主题时）

- 证据链比 R1 描述更硬：`draw()` 在 `!reducedMotion && inView` 时无条件
  `animId = requestAnimationFrame(draw)` 且续帧前不检查/不取消旧 id
  （`WorldMap.tsx:300-306`）；`rafRunning` 旗只在 IO/动效路径被检查
  （`WorldMap.tsx:327-330,346-349`），draw 内部调度完全无视它。
- 直接调 `draw()` 的入口：`resize()` 内 `draw(performance.now())`（`WorldMap.tsx:91`，
  由 ResizeObserver `WorldMap.tsx:96-97` 高频触发）、主题 MutationObserver
  （`WorldMap.tsx:336-337`）。每次额外调用都新增一条自续 rAF 链。
- 启动即双链：`resize()`（`WorldMap.tsx:310`）内部 draw 已排一帧，随后
  `WorldMap.tsx:316-317` 又无条件 `requestAnimationFrame(draw)` 排第二帧并覆盖 animId；
  cleanup 的 `stopRaf()` 只取消最后一个 id（`WorldMap.tsx:62-66,353-354`），
  其余泄漏链在卸载后虽因 canvas ctx 失效可能报错/空转，但组件存活期间每链每帧全量重绘
  （大陆环+网格+航线+逐字 fillText，`WorldMap.tsx:233-298`）。拖窗/切主题越多链越多。
- **维持 P2**（CPU 持续叠加，用户可见卡顿/发热成立）。

### FRONTUI-7 — downgrade（P2→P3）：R1 的用户可见后果被同页全量列表直接证伪

- 成立的窄部分：canvas 无 tabIndex、只监听 mousemove/mouseleave
  （`WorldMap.tsx:141-168,406`），每国 tooltip 仅悬停可达；
  canvas 的 aria-label 只报总数与 Top5（`WorldMap.tsx:38-41`）。
- **被证伪的核心后果**：R1 称键盘/触屏/读屏用户「拿不到第 6 位之后国家的节点数」——不成立。
  同页紧随地图下方就是全量国家分布列表，逐国渲染数量与百分比
  （`AnalysisView.tsx:87-88,272-299`，`geoEntries` 为完整 `geography_distribution` 降序）；
  读屏、键盘、触屏用户在该列表获得与 tooltip 完全相同的信息，无半残。
  另每个国家代码与数量本身就画在 canvas 上（`WorldMap.tsx:285`），触屏用户无需悬停即可读数；
  tooltip 文字只是同一信息的重复呈现。
- 残余只是「地图控件本身不可键盘聚焦」的形式缺口，信息可达性无损。**降 P3**；
  R1 建议的 visually-hidden 全量列表与现有可见列表重复，没必要做。

### FRONTUI-8 — downgrade（P2→P3）：全局 `dialog:modal` 规则劫持成立，但现存弹窗均已覆盖关键几何，后果未达 R1 描述

- 成立部分：`styles/index.css:428-439` 的 `dialog:modal` 无类限定，
  `height:100dvh; width:min(820px,100vw); margin:0 0 0 auto` 对一切 modal 生效。
- 逐个现存非抽屉弹窗核对覆盖情况：
  - `GroupSharesPanel.tsx:196-206` 内联全覆盖（width/margin/inset/height:auto/maxHeight），不受影响；
  - `ExportDialog.tsx:140-146` 覆盖 width（100%/maxWidth 560px）与 margin（贴底），
    但**未覆盖 height**，仍继承 `height:100dvh`——底部 sheet 实际是全高贴底柱（宽 560px），
    与 R1 说的「通栏高柱」不符（窄柱而非通栏），功能与内容均正常；
  - 抽屉内预览弹窗 `GroupDetailDrawer.tsx:1257` 只给 width/maxHeight，
    继承全高+右对齐，形态是右栏而非居中卡片，内容无损。
- 即真实后果是「两个现存弹窗形态偏离各自意图」，而非 R1 描述的整高空面板/不可用，
  且三个现存弹窗的关键尺寸都已显式声明、无一漏成空面板。**降 P3**；
  把布局收进抽屉专用类仍是正确方向，但不是现存功能缺陷。

### FRONTUI-9 — confirmed，P3

- `main` 带 `tabIndex={-1}`（`App.tsx:469`），skip-link 经 `mainRef.current?.focus()`
  程序化聚焦（`App.tsx:313-319`）；全局规则 `:where(a,button,…, [tabindex]):focus-visible`
  给 3px outline（`styles/index.css:360-363`）同样命中它。
- 键盘回车激活 link 时处于键盘模态，Chrome 下脚本 focus 命中 `:focus-visible`（启发式成立），
  整个主区（flex:1，`App.tsx:469`）被一圈 3px 边框包围。读屏位置正确、视觉困惑，
  与 R1 描述一致。浏览器差异只影响强度不影响结论。**维持 P3。**

### FRONTUI-10 — confirmed，P3

- GitHub 链接（`App.tsx:391-401`）class 为 `github-mark-link`，其 CSS（`styles/index.css:59-67`）
  只有 `inline-flex; gap:1px`，无 padding/min-size；图标 16px（`App.tsx:399`）+箭头 10px（`App.tsx:400`）
  ≈27×16px 可点区，高 16px < WCAG 2.5.8 AA 的 24px。
- 全局触控规则只覆盖 `button/select/textarea/input`（`styles/index.css:370-373`），不含 `a`，
  没有兜底。**维持 P3**（细条目标：补 padding 扩命中区即可）。

### FRONTUI-11 — confirmed，P3

- 数值核对：浅色 `--border:#e4e4e7`（`styles/index.css:11`）对白底约 1.3:1；
  深色 `rgba(255,255,255,0.12)`（`styles/index.css:126`）对黑底约 1.2:1，均远低于 3:1；
  两套主题都备有 `--border-strong`（`styles/index.css:12,127`）却未用于控件边框。
- 消费点核实为识别性边界：input/textarea/select（`styles/index.css:278`）、
  switch-track（`styles/index.css:247`）、按钮（`styles/index.css:186`）。
  缓解事实（R1 未提）：hover/focus 时边框升至 `--border-black`
  （`styles/index.css:193,285`），故鼠标/键盘路径可辨；未聚焦态识别弱是真实缺口，
  适用 WCAG 1.4.11（控件边界承载识别功能）。**维持 P3。**

### FRONTUI-12 — confirmed，P3

- 全局 `*, *::before, *::after { border-radius: 0 !important }`（`styles/index.css:153-155`）
  按层叠规则压过一切非 `!important` 行内样式，与 R1 判断一致。
- 具名受害点核实：InfoTooltip 触发钮 `borderRadius:'50%'`（`InfoTooltip.tsx:167`）
  实际渲染 0；ExportDialog 多处 `borderRadius:'8px'/'14px'`
  （`ExportDialog.tsx:144-145,175,189`）同样全部失效。
- 后果如 R1 所述为「设计意图被静默抹掉 + 维护陷阱」，非错位断裂。**维持 P3。**

### FRONTUI-13 — confirmed，P3（潜伏型，不夸大）

- 组件契约核实：`Switch.tsx:7-9` 的 `label?`、`ariaLabel?` 皆可选、无二选一约束；
  两者全省略时 input 只有 `aria-label={undefined}`（`Switch.tsx:20`），
  外层 `<label>`（`Switch.tsx:14`）内也无任何文本（`Switch.tsx:31`），可访问名为空。
- 现存调用点全覆盖：`GroupDetailDrawer.tsx:154` 的 SwitchField 传 ariaLabel、
  `GroupsTable.tsx:90,96` 均传 ariaLabel——R1 的「现存不触发」属实。
  这是新误用时才兑现的契约缺口，**维持 P3（潜伏）**，修法同 R1（联合类型二选一必填）。

### FRONTUI-14 — confirmed，P3

- 静默吞没核实：`loadData` 中 getStatus/getAnalysisReport 的 catch 皆空
  （`App.tsx:211-213,221-223`），轮询支路两处 catch 亦静默（`App.tsx:267,270`）；
  顶栏无条件用现存 state 渲染状态/总数/可用/上次检测（`App.tsx:422-457`），无失败标记、无新鲜度。
- 触发可构造成立但范围需限定：401 会被全局处理器接走跳登录
  （`client.ts:62-65` + `App.tsx:232-240`），不走此静默路；
  500/网络错误/反代抖动时结论如 R1 所述——顶栏停留在旧值且外观与实时一致。**维持 P3。**

### FRONTUI-15 — confirmed，P3（后果面比 R1 窄化一处）

- 字面证据成立：根容器 `width:100vw; minHeight:100vh`（`App.tsx:309`）、
  侧栏 `height:100vh`（`App.tsx:329`）、主列 `height:100vh`（`App.tsx:407`），
  auth 页已用 dvh 而此处未对齐。
- 复核收窄一处：主列为 `overflowY:auto` 的内部滚动容器（`App.tsx:407`），
  页面通常没有 html 级竖滚动条，`100vw` 含滚动条宽溢出的横向滚动条场景
  只在内部不滚动、html 出现滚动条时兑现；桌面端后果比 R1 描述弱。
  移动端 `100vh`（含 chrome 地址栏占用）下 sticky 侧栏/主列高度 > 可视高、
  底部被遮且只能内滚，仍真实存在。**维持 P3**，修法 `100%`/`100dvh` 同 R1。

### FRONTUI-16 — confirmed，P3（读屏一半由 role=alert 兜住，原判略重）

- 成立部分：降级页（`ErrorBoundary.tsx:22-37`）h1 无 tabIndex/未 autoFocus（`ErrorBoundary.tsx:24`），
  整棵子树替换后焦点留在已卸载节点上回落 body；生产构建只渲染
  「把控制台报错反馈给维护者」一句（`ErrorBoundary.tsx:25`），message 本体仅 DEV 展开
  （`ErrorBoundary.tsx:28-33`），无可复制摘要，用户上报须自己翻控制台。
- 需修正的半条：容器是 `role="alert"`（`ErrorBoundary.tsx:23`），
  动态插入的 alert 在多数读屏下会被主动播报，R1 的「读屏用户不知已切换」只对
  不实现插入播报的组合成立。**维持 P3**（焦点不移 + 无可复制信息两项成立）。

### FRONTUI-17 — downgrade（P3→P4）：两半均真实但后果均不及原判

- 401 重复跳转半条：`client.ts:62-65` 每发 401 调一次 `onUnauthorized`，
  `App.tsx:233-238` 无一次性守卫且用 `location.href`（非 replace）。
  但连续赋值同一目标 `/login` 是幂等的，第二次赋值随导航即被吸收，
  「跳转抖动」在实践中几乎不可见；历史栈多压一层在这种整页跳转里可忽略。
  后退回过期页再触发一轮是新会话过期周期，不是本条的重复跳转。
- root 缺失白屏半条：四入口均 `getElementById('root')!` 非空断言
  （`main.tsx:12`、`main-login.tsx:17`、`main-setup.tsx:11`、`main-share.tsx:12`），
  抛错点确在各自 ErrorBoundary 之外。触发 requires 模板改版漏写 `#root`
  ——仓库自带模板恒带该节点，属模板事故而非运行时可达路径。
- 两半都是「机制真实、后果轻/低概率」的记录级问题。**降 P4**（加守卫+replace 与入口判空
  可随手做，不单独立项）。

## 附记（非立条，R1 样式观察的复核）

- `.group-drawer-grid` 重复定义与死 `@container` 规则（`styles/index.css:334-352` 与
  `448-461`）属实：`container-type` 只在 `.table-wrapper`（`styles/index.css:472`），
  抽屉不在其中，后者确为死规则；现状由前者 `@media` 兜住，无用户可见后果，不单独立条。
- FRONTUI-8 的连带观察：ExportDialog 继承全高是由 `dialog:modal` 全局规则造成，
  已在 FRONTUI-8 裁定中计入，修布局类时一并处理。

# R1 前端基础层审查（front-ui）

范围：`frontend/src/App.tsx`、`frontend/src/main.tsx`、`frontend/src/api/**`、
`frontend/src/components/**`、`frontend/src/styles/**`。只审不修，未跑 vite build。
核对基准：CLAUDE.md 第 13 节（无障碍基线）、第 37.2 节 front-ui / front-views 已修项。

## 已核对属实（不再重复上报）

- 语义CSS变量已补齐：`--card/--accent/--danger/--success/--warning` 两套主题均有定义
  （`styles/index.css:34-38,146-150`）；登录/分享模板同时加载 app.css+auth.css，
  故 auth.css 引用的变量有实值。全量比对脚本结果：`styles/index.css` 内
  `--stack-label` 是唯一运行时注入变量（表格单元格内联设置），不属未定义。
- `apiRequest` 已有 15s 超时且活到正文读完、调用方 signal 不再旁路超时
  （`api/client.ts:32-104`）。
- App 轮询已有 inflight+seq 双守卫（`App.tsx:119-120,248-272`），`loadData` 不再
  被 visibilitychange 静默覆盖 dirty 草稿（`App.tsx:195-198`），groups/config
  常驻挂载（`App.tsx:470-487`），skip-link 改 focus() 不写 hash（`App.tsx:313-319`）。
- InfoTooltip 触发钮 blur 时焦点落入浮层不收起（`InfoTooltip.tsx:98-102`）成立，
  但 Tab 越过浮层内关闭钮之后仍收不回来，见 FRONTUI-4。

## 发现（17 条）

### FRONTUI-1 P2 — Toast 视觉层渲染在原生 modal 之下，弹窗内提示看不见
- 位置：`frontend/src/components/Toast.tsx:52-62`；`frontend/src/styles/index.css:428-445`
- 证据：视觉 toast 是普通 fixed 元素（z-index:100000，`index.css:306-323`）；
  而抽屉/导出/分享面板用原生 `<dialog>` + showModal() 进入 top layer，
  top layer 恒高于非 top-layer 内容，与 z-index 无关。
- 触发条件：任一 modal 打开期间调用 showToast（如导出链接拉取失败、面板内复制成功）。
- 用户可见后果：sighted 用户看不到任何提示，只能靠面板内联文案兜底；
  读屏用户能听到 live region 播报，视觉与听觉不一致。
- 建议修法：Toast 视觉层改用 `popover`（top layer）或 PortalProperty，
  或在 dialog 内提供内联提示并去掉对 toast 的依赖；不要调 z-index（无效）。
- 置信度：高（CSS top-layer 规则确定；面板内多有内联错误文案，故评 P2 非 P1）。

### FRONTUI-2 P2 — 顶栏「开始检测」无在途保护且回写无序号校验，可重复触发并被陈旧快照覆盖
- 位置：`frontend/src/App.tsx:289-298,462`
- 证据：`handleQuickCheck` 无 pending 状态、无 seq 校验；按钮 disabled 只看
  `telemetry?.checking`，telemetry 为 null 或陈旧时仍可点；触发后第二次
  `getStatus()` 若慢于 3s 轮询的新响应，会以旧快照覆盖新 telemetry。
- 触发条件：快速双击「开始检测」；或触发后网络慢、轮询先收到 checking=true。
- 用户可见后果：重复发 POST /api/trigger-check（第二次收到「启动失败」误导提示，
  实际已在检测）；顶栏短暂回退为「空闲」、按钮重新可点。
- 建议修法：加本地 pending ref/state 做重入锁；回写 telemetry 前比对 loadSeq，
  或触发后直接走 loadData() 的序号通道。
- 置信度：高。

### FRONTUI-3 P2 — 主题同步请求无超时、每次加载都发
- 位置：`frontend/src/auth/theme.ts:72-77`（App 调用点 `App.tsx:143-146`）
- 证据：`syncPreferenceToServer` 裸 `fetch('/admin/theme')`，无 AbortSignal/超时；
  App 的 effect 在挂载时即执行（依赖数组含初始值），故每次打开页面都打一发，
  不论偏好是否变化。
- 触发条件：服务端该端点挂起或页面频繁切换主题。
- 用户可见后果：悬挂 promise 不释放（每次切换攒一个）；服务端未登录场景下
  每次加载留一条无意义 401 日志。UI 不阻塞，故评 P2。
- 建议修法：改走 apiRequest 或加 `AbortSignal.timeout(5000)`；effect 跳过
  首次挂载、仅偏好真正变化时同步。
- 置信度：高。

### FRONTUI-4 P2 — InfoTooltip 键盘 Tab 越过浮层关闭钮后浮层永不收回
- 位置：`frontend/src/components/InfoTooltip.tsx:90-102,209-218`
- 证据：只有触发钮挂 onBlur/onFocus；移入浮层靠 blurHide 的 relatedTarget 检查
  放行，但浮层内关闭钮没有 blur 处理，Tab 从关闭钮继续向后时无人收起。
- 触发条件：键盘聚焦问号 → Tab 到「关闭说明」→ 再 Tab 到下一个控件。
- 用户可见后果：浮层滞留在原地遮住表单内容，触发钮 aria-expanded 仍为 true，
  焦点却已离开展示区；只能靠 Esc/外部 mousedown 偶然关掉。
- 建议修法：在浮层容器上做 focusout 判断（relatedTarget 离开 trigger+tip 子树时收起），
  或关闭钮 onBlur 同样走 blurHide 的子树判断。
- 置信度：高。

### FRONTUI-5 P2 — InfoTooltip 在任意位置 Esc / 点外部都强制回焦触发钮，抢焦点
- 位置：`frontend/src/components/InfoTooltip.tsx:109-113,118-139`
- 证据：keydown 监听挂在 document，浮层可见时任意 Escape 都执行
  closeAndRefocus()；mousedown 点外部（含点其它输入框）同样调用它。
- 触发条件：浮层打开时按 Esc 想取消别的操作；或点另一个表单控件编辑。
- 用户可见后果：焦点被夺回问号钮，与用户正在操作的目标错位；键盘用户多按一次 Tab 才能回来。
- 建议修法：Esc/外部关闭只在焦点位于 trigger/tip 子树内时回焦；外部点击关闭不回焦。
- 置信度：中高（mousedown 默认聚焦在合成事件之后执行，鼠标路径可能被浏览器覆盖；
  键盘 Esc 路径必现）。

### FRONTUI-6 P2 — WorldMap 的 rAF 循环会叠加泄漏（resize/切主题各多一条）
- 位置：`frontend/src/components/WorldMap.tsx:81-93,300-307,335-351`
- 证据：draw() 末尾无条件 `animId = requestAnimationFrame(draw)` 且不取消旧 id；
  resize 回调与主题 MutationObserver 都直接调 draw()；cleanup 只取消最后一个 id。
- 触发条件：拖动窗口尺寸变化、切换深浅主题任意一次以上。
- 用户可见后果：每帧被 draw 多次，CPU 占用随操作次数持续上涨，动画卡顿，
  长时间停留统计页后浏览器发热。
- 建议修法：draw 内续帧前先 cancelAnimationFrame(animId) 或用 rafRunning 守卫单入口调度。
- 置信度：高。

### FRONTUI-7 P2 — WorldMap 按国家数据仅鼠标悬停可达，键盘/触屏用户拿不到明细
- 位置：`frontend/src/components/WorldMap.tsx:38-41,141-160,406,408-425`
- 证据：canvas 无 tabIndex、只监听 mousemove；每国数量只在悬停 tooltip 显示；
  无障碍摘要只报总数与 Top5。
- 触发条件：键盘用户、触屏用户、读屏用户看第 6 位之后国家的节点数。
- 用户可见后果：地图对非鼠标用户是半残功能；文案「悬停可查看」对触屏用户是死路。
- 建议修法：canvas 加 tabIndex=0 与方向键逐点切换 tooltip，或把全量国家数做成
   visually-hidden 列表与地图并列；触屏补 click/tap 命中。
- 置信度：高。

### FRONTUI-8 P2 — `dialog:modal` 的抽屉布局被写成全局规则，劫持所有 modal 弹窗
- 位置：`frontend/src/styles/index.css:420-439`
- 证据：`dialog:modal { height:100dvh; width:min(820px,100vw); margin:0 0 0 auto; ... }`
  无类限定；任何 showModal 的非抽屉弹窗（导出底部片、分享面板）都继承整高右侧尺寸，
  只能靠各自内联样式逐项覆盖，漏一处就是整高空面板。
- 触发条件：新增或既有非抽屉形态弹窗忘记覆盖 height/margin。
- 用户可见后果：弹窗形态与设计意图不一致（底部片变通栏高柱），且逐个组件打补丁易漏。
- 建议修法：布局规则收进 `.drawer-dialog:modal`，dialog 基线只留背景/边框，
  各面板形态类自带尺寸。
- 置信度：中高。

### FRONTUI-9 P3 — skip-link 把焦点送往 main 后整块主区被画 3px 焦点环
- 位置：`frontend/src/App.tsx:313-319,469`；`frontend/src/styles/index.css:360-363`
- 证据：全局 `:where(...,[tabindex]):focus-visible` 对 tabIndex=-1 的 main 同样生效；
  键盘激活跳转链接后 main 获得焦点且处于键盘模态，环绕整个主内容区。
- 触发条件：键盘用户按 Tab 显示跳转链接并回车。
- 用户可见后果：满屏一圈粗边框，像选中了整页；读屏焦点正确但视觉困惑。
- 建议修法：`main:focus { outline:none }` 之外补一个替代指示（如首个标题不动画），
  或全局规则排除 main（程序化跳转目标不需要环）。
- 置信度：中（focus-visible 对 script.focus 的命中依浏览器启发式，Chrome 必现）。

### FRONTUI-10 P3 — GitHub 图标链接点击区约 16px，低于 24px 最小目标
- 位置：`frontend/src/App.tsx:391-401`；`frontend/src/styles/index.css:59-67,370-373`
- 证据：链接内联样式无 padding/min-size，图标 16px；触控目标规则只覆盖
  button/select/textarea/input，不含 a。
- 触发条件：触屏或精细操作困难的鼠标用户点侧栏底部 GitHub 标记。
- 用户可见后果：误触侧栏或点不到；WCAG 2.5.8（AA 24px）不达标。
- 建议修法：给该链接 padding 扩到至少 24x24（保持视觉 16px 图标居中）。
- 置信度：高。

### FRONTUI-11 P3 — 输入框/开关未聚焦边框用 --border，对比度远低于 3:1
- 位置：`frontend/src/styles/index.css:11,126,243-248,272-281`
- 证据：浅色 --border=#e4e4e7 在白底约 1.3:1，深色 rgba(255,255,255,.12)
  在黑底约 1.2:1；input、switch-track、表格线都直接用它作唯一边界。
- 触发条件：低视力用户辨认未聚焦表单控件边界；强光环境。
- 用户可见后果：输入框看起来「没有框」，开关轨道几乎不可见（仅靠滑块位置区分状态）。
- 建议修法：控件边框改用 --border-strong（浅色 #a1a1aa 约 2.9:1 仍临界，
  建议加深到 ≥3:1）；装饰分隔线可保留 --border。
- 置信度：中（数值可测，是否适用 1.4.11 视边框是否承载识别功能而定；
  input/switch 属识别性边界，故成立）。

### FRONTUI-12 P3 — `border-radius:0 !important` 使多处显式圆角声明全部无效
- 位置：`frontend/src/styles/index.css:153-158`；`frontend/src/components/InfoTooltip.tsx:167`
- 证据：全局通配 !important 压过行内非 !important 样式，InfoTooltip 触发钮
  borderRadius:'50%'、各面板圆角意图被静默抹掉，代码与渲染不一致，
  维护者改圆角不起作用会被误导。
- 触发条件：任何组件想用非零圆角。
- 用户可见后果：当前是「设计没生效」而非错位；长期是改样式的陷阱。
- 建议修法：通配 !important 改为在各基础控件上写 border-radius:0，
  或确需圆角处统一用 CSS 类并去掉 !important。
- 置信度：高。

### FRONTUI-13 P3 — Switch 组件不强制无障碍名称，漏传即成无名控件
- 位置：`frontend/src/components/Switch.tsx:3-10,20`
- 证据：`label?`、`ariaLabel?` 皆可选且不互斥校验；两者全省略时 input 无任何名称。
  现有两处调用点都传了 ariaLabel，故当前不触发，是组件契约缺口。
- 触发条件：后续新增行内开关时只传 checked/onChange。
- 用户可见后果：读屏只报「开关，未勾选」，用户不知道在切什么。
- 建议修法：把 ariaLabel/label 改为必填二选一（TS 联合类型），或 dev 下断言。
- 置信度：高（潜伏型）。

### FRONTUI-14 P3 — App 对 telemetry/报告拉取失败静默吞，顶栏把陈旧值当现状显示
- 位置：`frontend/src/App.tsx:207-223,256-273,422-457`
- 证据：getStatus/getAnalysisReport 的 catch 全部空处理，失败后保留旧 state；
  顶栏据此渲染「空闲/总数/可用/上次检测」不带任何失败标记。
- 触发条件：后端短暂不可达、反代抖动（非 401，前端收不到跳转信号）。
- 用户可见后果：用户以为数据实时，实际顶栏是几分钟前的值，据此判断是否在检测会误判。
- 建议修法：连续失败 N 次给顶栏加「状态更新失败」弱提示，或时间戳旁标数据新鲜度。
- 置信度：高。

### FRONTUI-15 P3 — 根容器 100vw + 100vh 布局在有滚动条/移动端必然溢出
- 位置：`frontend/src/App.tsx:309,329,407`
- 证据：根 div width:100vw（含竖滚动条宽度），侧栏与主列 height:100vh
  （移动浏览器含地址栏）；auth 页已用 dvh/safe-area，此处未对齐。
- 触发条件：Windows 有经典滚动条的桌面、移动端浏览器。
- 用户可见后果：横向滚动条/底部被地址栏遮挡，窄屏右侧裁掉几像素。
- 建议修法：width 改 100%，高度改 100dvh（回退 100vh）。
- 置信度：高。

### FRONTUI-16 P3 — ErrorBoundary 降级页不移焦点、生产无可复制错误信息
- 位置：`frontend/src/components/ErrorBoundary.tsx:20-38`
- 证据：渲染抛错时整棵子树被替换，但焦点留在已卸载节点上（回到 body），
  标题无 tabIndex 也未 autoFocus；生产仅一句「把控制台报错反馈给维护者」，
  无复制按钮，用户上报成本高。
- 触发条件：任意渲染异常（如历史上 GroupsView 下标越界那类）。
- 用户可见后果：键盘/读屏用户不知页面已切换到错误态；反馈漏关键信息。
- 建议修法：组件挂载时把焦点送到错误标题（tabIndex=-1），生产也给出可一键复制的
  message 摘要（不含堆栈）。
- 置信度：中。

### FRONTUI-17 P3 — 多请求并发 401 时全局处理器重复整页跳转；main.tsx 根节点缺失绕过 ErrorBoundary
- 位置：`frontend/src/api/client.ts:62-65`；`frontend/src/App.tsx:232-240`；
  `frontend/src/main.tsx:12`
- 证据：每个 401 都调用一次 onUnauthorized 执行 `location.href='/login'`
  （非 replace，后退回过期页面可再触发一轮）；main/login/share/setup 四入口
  均 `getElementById('root')!` 非空断言，root 不存在时在 ErrorBoundary
  之外抛错成为纯白屏。
- 触发条件：轮询与页面请求同时撞上会话过期；模板改版漏 #root。
- 用户可见后果：跳转抖动/历史栈污染（轻）；模板事故时零提示白屏（低概率）。
- 建议修法：401 处理加一次性守卫并用 location.replace；入口对 root 缺失做
  显式兜底文案或至少 console.error 后停。
- 置信度：中。

## 附：样式层观察（不单独立条）

- `.group-drawer-grid` 在 `index.css:334-352` 与 `448-465` 重复定义两遍；
  后者的 `@container (width<700px)`（459-461）无 container 祖先（container-type
  只在 .table-wrapper 上，抽屉不在其中），属死规则，实际靠前者的 media 兜住。
  建议删重复块，留一份并讲清以 viewport 还是容器宽为准。
- `App.tsx` 已修项之外未发现新的 dialog 卸载残留问题：App 本身无原生 dialog，
  密钥弹窗已随账号体系移除。

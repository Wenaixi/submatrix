# 前端 UI 只读代码审查发现清单（front-ui）

审查范围：frontend/src/styles/index.css、frontend/src/components/、frontend/src/auth/、frontend/src/views/ 的 JSX/CSS 交互。
条数：15（P1 3 / P2 9 / P3 3）。未修改任何源码。

## front-ui-01 · P1 · 组列表变短后 nodesIdx/sharesIdx 越界，getGroupName(undefined) 抛错导致整页白屏

- 文件：`frontend/src/views/groups/GroupsView.tsx` 第 290 行
- 置信度：high

原文：

```tsx
  const detailGroup = detailIdx !== null ? groups[detailIdx] : null;
  const nodesName = nodesIdx !== null ? getGroupName(groups[nodesIdx]) : '';
  // 面板始终挂载，关闭时用空组名，避免组被删后下标悬空导致面板显示陈旧组名
  const sharesName = sharesIdx !== null ? getGroupName(groups[sharesIdx]) : '';
```

为什么是缺陷：groups 是来自 App 的受控列表，App.loadData 会在挂载、visibilitychange 切回前台、保存成功后用服务端返回结果整体替换（App.tsx:151-158 的 setGroups、:216-218 的 onVisible、以及 GroupsView 自己的 onRefresh）。只要列表在「节点明细」或「分享」面板打开期间变短，nodesIdx/sharesIdx 就会越界：groups[nodesIdx] 是 undefined，getGroupName 读 g.Name 立刻抛 TypeError，React 卸载整棵树，页面全白且只能刷新恢复。同文件 handleDelete 的 realign（:218-225）已经专门防这类悬空下标，但刷新/外部变更这条路径完全没兜。

触发条件：打开某组的「节点明细」→ 另一个标签页或另一个会话删除靠前的组并保存 → 回到本页（visibilitychange 触发 loadData → setGroups 变短）→ 渲染即抛错白屏。

最小修复：

```tsx
const safeName = (i: number | null) => (i !== null && groups[i] ? getGroupName(groups[i]) : '');
const detailGroup = detailIdx !== null ? groups[detailIdx] ?? null : null;
const nodesName = safeName(nodesIdx);
const sharesName = safeName(sharesIdx);
```

## front-ui-02 · P1 · 导出面板底色用未定义的 --card 回退成深色，浅色主题下标题与选项文字不可读

- 文件：`frontend/src/views/groups/ExportDialog.tsx` 第 136 行
- 置信度：high

原文：

```tsx
      style={{
        width: '100%', maxWidth: '560px', background: 'var(--card, #151b26)',
        padding: '18px 20px 24px', border: '1px solid var(--border, #232b38)',
        // 底部 sheet 形态：贴底显示，圆角只在上面两角
        margin: 'auto 0 0 0', borderTopLeftRadius: '14px', borderTopRightRadius: '14px',
```

为什么是缺陷：--card 与 --accent 在 index.css（:root 只定义 surface/border/text/btn/log 系列）和 auth.css 中都没有定义，全仓 var() 扫描确认。所以 var(--card, #151b26) 恒等于 #151b26 深藏青底；而标题（:144）与未选中格式按钮的文字色是 var(--text-primary)，浅色主题下是 #09090b，对比度约 1.1:1。订阅链接框更糟：background '#0e131c' + color var(--text-secondary) #71717a。默认（浅色）主题下打开导出面板，标题、八个格式名、登录态链接文本基本看不清，只有选中项（#fff on #4f8cff）可读。

触发条件：浅色主题下在节点明细里点「导出订阅」。

最小修复：

```tsx
background: 'var(--surface-2)',                       // 替换 var(--card, #151b26)
background: selected === f.key ? 'var(--btn-primary-bg)' : 'transparent',  // 替换 var(--accent, #4f8cff)
background: 'var(--surface-1)',                     // 替换 #0e131c
```

## front-ui-03 · P1 · 选中单个组时存活率分母仍用全库总量，比例被算错一到两个数量级

- 文件：`frontend/src/views/AnalysisView.tsx` 第 67 行
- 置信度：high

原文：

```tsx
  // 节点总数与可用数
  const totalNodes = checkInfo?.check_count_raw || (checkInfo?.check_count ? parseInt(checkInfo.check_count) : 0);
  const aliveNodes = activeView.alive;
  const aliveRate = totalNodes > 0 ? ((aliveNodes / totalNodes) * 100).toFixed(2) : '0.00';
```

为什么是缺陷：totalNodes 只来自全局 check_info，而 aliveNodes 在选中具体组时来自 per_group_geography（:52-57）。于是「可用节点总数」卡片变成组内计数、「探测节点总数」仍是全书计数，第三张卡把组内可用除以全书总量：某组 100 可用 / 合计 15000 拉取量 → 显示 0.67% 而不是该组的真实存活比例。同一排四张卡口径不一致，用户据此判断某组质量会得到完全错误的结论（CLAUDE.md 第 17 节也明确「各组 alive 之和 > 全局去重 alive_count」，两个量本就不同口径）。

触发条件：在「查看范围」下拉里选择任一具体组。

最小修复：

```tsx
// 分组视图下没有该组的拉取总量，不能拿全局分母硬算
const aliveRate = selectedGroup ? '—'
  : (totalNodes > 0 ? ((aliveNodes / totalNodes) * 100).toFixed(2) : '0.00');
```

## front-ui-04 · P2 · InfoTooltip 触发器 blur 立刻卸载浮层，浮层内关闭按钮键盘不可达且焦点丢回 body

- 文件：`frontend/src/components/InfoTooltip.tsx` 第 77 行
- 置信度：high

原文：

```tsx
  const focusShow = () => {
    clearTimeout(timerRef.current);
    updatePosition();
    setVisible(true);
  };
  const blurHide = () => {
    clearTimeout(timerRef.current);
    setVisible(false);
  };
```

为什么是缺陷：浮层是触发按钮之后的兄弟节点，内部还有一个可聚焦的「关闭说明」按钮（:163-170）。Tab 从触发按钮离开时先触发 onBlur → setVisible(false)，浮层在焦点能落进去之前就被卸载，浏览器只好把焦点退回 body：键盘用户每按一次 Tab 就丢失位置。同时 aria-describedby 只在 visible 时挂上（:111），浮层一收起说明文本对读屏也不存在，而这里承载的是参数解释这类必须可达的信息。

触发条件：键盘 Tab 到任一「说明」按钮，再按一次 Tab。

最小修复：

```tsx
const tipRef = useRef<HTMLDivElement | null>(null);
const blurHide = (e: React.FocusEvent) => {
  clearTimeout(timerRef.current);
  if (e.relatedTarget && tipRef.current?.contains(e.relatedTarget as Node)) return;
  setVisible(false);
};
```

## front-ui-05 · P2 · 顶栏「检测中」指示点用未定义的 --danger 且无回退，检测进行时方块透明消失

- 文件：`frontend/src/App.tsx` 第 351 行
- 置信度：high

原文：

```tsx
            <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              <span style={{ width: '7px', height: '7px', background: telemetry?.checking ? 'var(--danger)' : '#10b981', display: 'inline-block' }} />
              <span style={{ color: 'var(--text-secondary)' }}>状态:</span>
```

为什么是缺陷：--danger 没有在 index.css 或 auth.css 定义（:root 只有 surface/border/text/btn/log/font 系列）。background 的 var() 引用失效时该声明按无效值处理，background 计算值回落为初始的 transparent，于是 7px 方块只在空闲（硬编码 #10b981 绿）时可见、一开始检测就整块消失。用户失去「任务正在跑」的最直观信号，而同一处其它状态色（#10b981）是硬编码的，说明这不是刻意设计。

触发条件：点顶栏「开始检测」，telemetry.checking 变 true。

最小修复：

```tsx
background: telemetry?.checking ? 'var(--danger, #dc2626)' : '#10b981',
```

## front-ui-06 · P2 · 运行日志轮询没有在途保护：接口变慢时请求叠加，旧响应覆盖新日志

- 文件：`frontend/src/views/MonitorView.tsx` 第 31 行
- 置信度：high

原文：

```tsx
    const poll = async () => {
      if (document.hidden) return;
      try {
        const s = await getStatus();
        setStatus(s);
        const l = await getLogs();
        setLogs(l.logs || []);
      } catch (e) {
        // 静默
      }
    };
    poll();
    timer = setInterval(poll, 2000);
```

为什么是缺陷：setInterval 每 2 秒无条件再起一轮 poll，而 poll 内部是两次串行 await，没有任何 inflight 标记或超时。单轮耗时超过 2 秒时，并发请求数随时间线性增长（检测中 /api/logs 正是最慢的时候）；各轮完成顺序不确定，先发起后返回的旧响应会把 setStatus/setLogs 改回旧值，表现为日志条数忽多忽少、进度百分比倒退。这个页面每 2 秒两次请求，出现抖动时对服务端压力也会叠加。

触发条件：检测进行中（日志量大、/api/logs 变慢）或本地网络抖动时停留在「运行日志」页。

最小修复：

```tsx
let inflight = false;
const poll = async () => {
  if (inflight || document.hidden) return;
  inflight = true;
  try { const s = await getStatus(); setStatus(s);
        const l = await getLogs(); setLogs(l.logs || []); }
  catch { /* 静默 */ } finally { inflight = false; }
};
```

## front-ui-07 · P2 · 节点明细切换分组存在响应竞态，慢的旧请求会覆盖新组数据

- 文件：`frontend/src/views/AnalysisView.tsx` 第 486 行
- 置信度：high

原文：

```tsx
  const load = async (g: string) => {
    setLoading(true);
    try {
      setData(await getNodesView(g));
    } catch (e: any) {
      showToast(`加载节点明细失败: ${e.message}`, true);
      setData(null);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => { load(selectedGroup); }, [selectedGroup]);
```

为什么是缺陷：load 直接 setData(await getNodesView(g))，没有请求序号也没有 cancelled 标记。在「查看范围」里从 A 快速切到 B 时，若 A 的响应后到，表格里就是 A 的节点，而标题、下拉、计数全是 B —— 用户会拿 A 的节点判断 B 的质量。同仓 ExportDialog.tsx:33/58 与 GroupSharesPanel.tsx:30 都为此加了 seq 守卫，这里漏了。

触发条件：在「查看范围」下拉里连续切换两个组，或组内节点多、接口返回慢时切换。

最小修复：

```tsx
const seqRef = useRef(0);
const load = async (g: string) => {
  const seq = ++seqRef.current;
  setLoading(true);
  try { const d = await getNodesView(g); if (seq === seqRef.current) setData(d); }
  catch { if (seq === seqRef.current) setData(null); }
  finally { if (seq === seqRef.current) setLoading(false); }
};
```

## front-ui-08 · P2 · 行内启用开关失败回滚按下标写回，重排/删除后会把错误的组改回原状

- 文件：`frontend/src/views/groups/GroupsView.tsx` 第 146 行
- 置信度：medium

原文：

```tsx
    setGroups((prev) => patchGroup(prev, idx, { enabled: checked }));
    markDirty();
    try {
      await toggleGroup(name, checked);
    } catch (err) {
      setGroups((prev) => patchGroup(prev, idx, { enabled: !checked }));
```

为什么是缺陷：乐观更新与失败回滚都用闭包里的 idx。toggleGroup 是立即落库的单字段请求，等待期间用户完全可能拖拽重排、点上下移、或删掉前面的组（这些操作都会重建数组）。此时回滚 patchGroup(prev, idx, {enabled: !checked}) 命中的是移位后的另一组：真正失败的那组仍是脏值，相邻组被无故改回，随后「保存配置」会把这次错位的启用状态写进配置。

触发条件：点某行「启用」开关后，在请求返回（尤其是失败）前拖拽该行或删除它上面的组。

最小修复：

```tsx
} catch (err) {
  // 按组名匹配回滚，而不是按会移动的下标
  setGroups((prev) => prev.map((g) =>
    getGroupName(g) === name ? patchGroup([g], 0, { enabled: !checked })[0] : g));
  setDirty((n) => (n > 0 ? n - 1 : 0));
```

## front-ui-09 · P2 · 登录页容器 overflow:hidden，矮视口下表单被裁切且无法滚动

- 文件：`frontend/src/auth/auth.css` 第 22 行
- 置信度：high

原文：

```tsx
.auth-page {
  position: relative;
  min-height: 100vh;
  margin: 0;
  background: var(--surface-1);
  color: var(--text-primary);
  /* 安全区：刘海屏与 Home Indicator 下不贴边 */
  padding: max(24px, env(safe-area-inset-top)) 24px max(24px, env(safe-area-inset-bottom));
  box-sizing: border-box;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
}
```

为什么是缺陷：整页是 min-height:100vh 的 flex 居中盒子并 overflow:hidden。品牌区高度是 clamp(40px,6vw,64px) 的字标 + 副标题，卡片在设置页还有强密码条与两行提示；当视口高度不够（手机横屏约 375px、桌面 200% 缩放、分享页文件列表很长），内容超出视口却既不滚动也看不到底部按钮，「进入控制台」「保存并重新登录」直接点不到。这里 overflow:hidden 原本只为裁掉 .auth-grid 漂移动画的溢出（.auth-grid 已是 position:fixed，本身不会撑出滚动条）。

触发条件：手机横屏（如 667×375）打开 /login，或 200% 缩放 / 分享页文件多时打开 /sub/xxx。

最小修复：

```tsx
  overflow-x: hidden;
  overflow-y: auto;
```

## front-ui-10 · P2 · 分享页订阅地址框的 focus 用未定义的 --accent，无效声明把 outline 变 none，键盘聚焦无指示

- 文件：`frontend/src/auth/auth.css` 第 338 行
- 置信度：high

原文：

```tsx
.share-sub-row input:focus {
  outline: 1px solid var(--accent);
  outline-offset: -1px;
}
```

为什么是缺陷：--accent 全仓未定义，var() 替换失败使整条 outline 声明按 unset 计算（outline-style 变 none），既没有自定义焦点环、也压掉了默认环；而这个只读 input 在 :focus 时连 border-color 都不变（对比 .auth-field > input:focus 至少改了 border）。登录/初始化/分享三页只加载 auth.css，没有 index.css 里 :where(...):focus-visible 的 3px 兜底，所以键盘用户 Tab 到「订阅地址」时完全看不出焦点位置，读屏之外无法确认自己在哪。

触发条件：在分享页按 Tab 移动到「订阅地址（填进 Clash / Mihomo 等客户端）」输入框。

最小修复：

```tsx
outline: 2px solid var(--text-primary);
outline-offset: -2px;
```

## front-ui-11 · P2 · 布尔开关的 <label htmlFor> 指向 <button>，关联无效导致开关没有可访问名称

- 文件：`frontend/src/views/ConfigView.tsx` 第 420 行
- 置信度：high

原文：

```tsx
                  <div style={{ display: 'flex', alignItems: 'center', gap: '2px', fontSize: '13px', color: 'var(--text-primary)' }}>
                    <label htmlFor={fieldId(item.key)} style={{ cursor: 'default' }}>
                      {item.label}
                    </label>
                    {item.unit && <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>({item.unit})</span>}
                    <InfoTooltip title={item.label} text={item.text} hint={item.hint} />
                  </div>

                  {item.type === 'boolean' ? (
                    <button
                      id={fieldId(item.key)}
                      aria-pressed={raw === 'true'}
```

为什么是缺陷：label 元素的 for 只对 labelable 元素（input/select/textarea 等）生效，button 不在其中。所以「启用 WebUI」这类布尔项的可访问名称只剩按钮自身文本「已开启/已关闭」，读屏无法知道是哪个配置项（三个布尔项都是这个结构），点标签文字也不会切换（label 还是 cursor:default）。带 unit 的文本项和布尔项共用同一段 JSX，文本分支是正确的，只有布尔分支坏掉。

触发条件：用屏幕阅读器逐个浏览「服务与访问」里的布尔项。

最小修复：

```tsx
// label 改成 span（for 对 button 无效），按钮自取名称
<span style={{ cursor: 'default' }}>{item.label}</span>
...
<button id={fieldId(item.key)} aria-label={item.label} aria-pressed={raw === 'true'}
```

## front-ui-12 · P2 · 世界地图的 canvas 动画不受 prefers-reduced-motion 约束，系统开关对它无效

- 文件：`frontend/src/components/WorldMap.tsx` 第 264 行
- 置信度：high

原文：

```tsx
      animId = requestAnimationFrame(render);
    };

    animId = requestAnimationFrame(render);

    return () => {
      cancelAnimationFrame(animId);
      ro.disconnect();
```

为什么是缺陷：render 每帧重绘大陆轮廓、航线、飞光点与脉冲（period 从 2.6s 起），循环只由卸载时的 cancelAnimationFrame 终止。index.css 的 reduced-motion 块把 CSS transition/animation 压到 0.01ms，但对 canvas 的 rAF 完全无效；组件内也没有 matchMedia 判断。前庭敏感用户开启「减少动态效果」后，节点统计页仍有整块 380px 高的持续运动，这是全站唯一无法关闭的长跑动画。

触发条件：系统开启「减少动态效果」后进入「节点统计」。

最小修复：

```tsx
const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
// render 末尾改成：只画一帧
if (!reduce) animId = requestAnimationFrame(render);
```

## front-ui-13 · P3 · NumericSpinner 键入负号被 clamp 成 min，优先级无法直接键入负数

- 文件：`frontend/src/views/groups/NumericSpinner.tsx` 第 38 行
- 置信度：high

原文：

```tsx
        onChange={(e) => {
          const raw = e.target.value;
          if (raw === '') { onChange(min); return; }
          const n = parseInt(raw, 10);
          onChange(clamp(n));
        }}
```

为什么是缺陷：组件完全受控于外部 value，每次按键都立刻回写。优先级单元格传的是 min={-999}（GroupsTable.tsx:92），想输 -1 时首字符 '-' 让 parseInt 得到 NaN，clamp(NaN) 返回 min，输入框瞬间变成 -999；接着敲 '1' 得到 '-9991'，又小于 min 被夹回 -999。负优先级只能靠减号按钮一格一格点（0 → -1 → …），而配置里优先级本来是允许负值的排序键，手输这条路等于坏了。

触发条件：在「优先级」单元格里键入 -1。

最小修复：

```tsx
const [text, setText] = React.useState(String(value));
React.useEffect(() => setText(String(value)), [value]);
// input 改为：
value={text}
onChange={(e) => { setText(e.target.value); const n = parseInt(e.target.value, 10);
  if (Number.isFinite(n)) onChange(clamp(n)); }}
onBlur={() => setText(String(value))}
```

## front-ui-14 · P3 · 分组行拖拽未调用 dataTransfer.setData，Firefox 下拖拽会话根本不会启动

- 文件：`frontend/src/views/groups/GroupsTable.tsx` 第 70 行
- 置信度：medium

原文：

```tsx
                onDragStart={(e) => {
                  const t = e.target as HTMLElement;
                  if (t.closest('input, button, select, textarea')) { e.preventDefault(); return; }
                  p.onDragStart(idx);
                  e.dataTransfer.effectAllowed = 'move';
                }}
```

为什么是缺陷：Firefox 要求 dragstart 内至少调用一次 dataTransfer.setData()，否则不建立拖放会话（Chrome/Edge 不要求）；这里只设了 effectAllowed。结果是同一份「拖拽排序」在 Firefox 里既不显示拖动影像也不触发 drop，onDrop 永不执行，用户只能看到行高亮一下。键盘上下移按钮（:120-125）可用，所以缺陷表现为「鼠标拖不动、又说不出为什么」。

触发条件：在 Firefox 中拖动任一分组行到另一行。

最小修复：

```tsx
p.onDragStart(idx);
e.dataTransfer.effectAllowed = 'move';
e.dataTransfer.setData('text/plain', String(idx)); // Firefox 必须写入数据才会启动拖拽
```

## front-ui-15 · P3 · 状态色 var(--success) 没有回退且变量未定义，节点「活跃」状态色失效

- 文件：`frontend/src/views/groups/GroupNodesPanel.tsx` 第 8 行
- 置信度：high

原文：

```tsx
const STATE_META: Record<string, { label: string; color: string; icon: string }> = {
  alive: { label: '活跃', color: 'var(--success)', icon: '✅' },
  skipped: { label: '禁用·协议', color: 'var(--warning, #d97706)', icon: '⏸' },
  slow: { label: '禁用·速度', color: 'var(--warning, #d97706)', icon: '⏸' },
};
```

为什么是缺陷：--success 与 --warning/--danger 都没有在任何 CSS 里定义，而这里只有 warning 写了回退。alive 行的 color 计算成继承值（--text-primary），与 skipped/slow 的 #d97706 并存，三种状态的颜色语义只剩「一个正常字色 + 一个橙色」，活跃状态没有独立的绿色标识，而它正是这张表最需要一眼分辨的状态。AnalysisView.tsx:466-470 有一份逐字相同的表，同样缺回退。

触发条件：打开任一分组的「节点明细」查看状态列。

最小修复：

```tsx
/* index.css: :root 与 html[data-theme="dark"] 各补一行 */
:root { --danger: #dc2626; --warning: #d97706; --success: #16a34a; }
html[data-theme="dark"] { --danger: #f87171; --warning: #fbbf24; --success: #4ade80; }
```


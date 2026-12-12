# 前端视图层代码审查发现（findings-front-views）

范围：`frontend/src/App.tsx`、`frontend/src/api/client.ts`、`frontend/src/views/`（AnalysisView / ConfigView / MonitorView / groups/*）。
方式：只读静态审查 + 全仓调用点交叉核对（含 `config/group.go` 的 JSON tag、`app/app.go` 与 `app/sub_info.go` 的 cron 优先级）。未改动任何源码。

合计 14 条：P1 5 · P2 7 · P3 2

## front-views-01 · P1 · 切回标签页触发 loadData 覆盖 groups，未保存的组改动被静默回滚且「未保存」标记仍留着

- 文件：`frontend/src/App.tsx:217`
- 置信度：high

原文：

```tsx
    // 页面从后台切回时立刻补一次数据。
    // 否则切回来的头 3 秒里顶栏还是离开前的旧值，看起来像「数据不是最新的」。
    const onVisible = () => {
      if (!document.hidden) loadData();
    };
    document.addEventListener('visibilitychange', onVisible);
```

**为什么是缺陷**：loadData 会执行 setGroups(gRes.groups || [])（App.tsx:154），把 groups 整份换成磁盘值；而 GroupsView 的所有编辑（启用/测活开关、优先级、拖拽顺序、抽屉里「保存本组」的草稿）只活在这个 props 数组里，GroupsView 的 dirty 只是个本地计数器。触发条件：在节点分组页改了任意字段但没点「保存配置」，切到别的浏览器标签或最小化再回来 → visibilitychange 必然触发 onVisible → loadData 覆盖 groups。错误后果：改动静默回到磁盘值，而 dirty 仍大于 0、页面继续显示「有未保存改动」；用户随后点「保存配置」提交的是已经回滚的内容，却收到「配置已保存并立即生效」，误以为改动生效。

**触发条件**：有未保存改动时切换浏览器标签/最小化再回来（或任何触发 visibilitychange 的动作）

**最小修复**：把 loadData 拆成两个函数：只刷 telemetry+report 的 refreshTelemetry()，和刷 groups 的 refreshGroups()。onVisible 改调 `const onVisible = () => { if (!document.hidden) refreshTelemetry(); };`，groups 只在首次挂载与保存成功后的 onRefresh 里刷新。

## front-views-02 · P1 · 切换侧栏标签直接卸载 ConfigView，系统设置里未保存的整份 YAML 编辑无声丢失

- 文件：`frontend/src/App.tsx:147`
- 置信度：high

原文：

```tsx
  const switchTab = (tabId: 'groups' | 'monitor' | 'analysis' | 'config') => {
    setActiveTab(tabId);
    window.location.hash = tabId === 'groups' ? '' : tabId;
  };
```

**为什么是缺陷**：ConfigView 的 yamlContent 与 dirty 都是组件内 state（ConfigView.tsx:234-238），App 用 `{activeTab === 'config' && <ConfigView />}` 条件渲染（App.tsx:406），切走即卸载。switchTab 没有任何未保存拦截，而 ConfigView 自己的「重载」按钮反而会 confirm（ConfigView.tsx:266-271），两处保守护级别相反。触发条件：在系统设置改了任意一项（含常用项与进阶 YAML 编辑器）后点侧栏任一标签。错误后果：改过的端口/密钥/调度全部消失，没有提示、没有确认，「有未保存的改动」也随组件一起消失，用户下次回到设置页看到的是磁盘值，会以为自己已经保存成功。

**触发条件**：系统设置页有未保存改动时点击侧栏「节点分组 / 运行日志 / 节点统计」

**最小修复**：给 ConfigView 加 onDirtyChange?: (d: boolean) => void，App 用 configDirty 保存；switchTab 开头加 `if (activeTab === 'config' && configDirty && !window.confirm('系统设置还有未保存的改动，切走会丢失，继续？')) return;`。

## front-views-03 · P1 · 自定义 cron 输入框每敲一个空格就被 trim 掉并写回 YAML，逐字输入永远拼不出表达式

- 文件：`frontend/src/views/ConfigView.tsx:331`
- 置信度：high

原文：

```tsx
  const applySchedule = (next: ScheduleState) => {
    setYamlContent(prev => {
      const cron = toCron(next).trim();
      let out = writeYamlValue(prev, 'cron-expression', cron, 'text');
      if (!cron) {
        out = writeYamlValue(out, 'check-interval', String(next.intervalMinutes), 'number');
      }
      return out;
    });
```

**为什么是缺陷**：toCron 的 custom 分支返回 s.expr.trim()（ConfigView.tsx:174），applySchedule 又 .trim() 一次，然后写进 YAML；输入框的 value={schedule.expr}（L626）来自 parseSchedule 对 YAML 的反推，parse 时还会再 trim。于是输入框的值每轮都经过「trim → 写 YAML → 读回 → trim」。触发条件：在「自定义表达式」框里逐字键入。错误后果：敲 0 → 值 "0"；敲空格 → 被 trim 回 "0"；再敲 2 → 变成 "02"。用户永远无法用键盘拼出 `0 2 * * *`（只有整段粘贴才能成功），而且这个写坏的字符串已经进了 YAML（dirty=true），保存后后端 cron 解析失败（app.go:383 打日志「解析失败，将使用检测间隔时间」）静默回退到 check-interval，用户以为已改成定时调度。

**触发条件**：自定义表达式模式下手动逐字键入空格分隔的 cron（最常见的输入方式）

**最小修复**：自定义模式不要走 YAML 往返：加 `const [exprDraft, setExprDraft] = useState('')`，input 用 `value={schedule.mode === 'custom' ? exprDraft : schedule.expr}`，onChange 里 `setExprDraft(v)` 后再 applySchedule；applySchedule 首行改成 `const cron = next.mode === 'custom' ? next.expr : toCron(next)`，去掉对 custom 的 trim。

## front-views-04 · P1 · 检测间隔输入每次按键即时钳到 ≥60，想填 30/120 会被静默改成 600/602 分钟

- 文件：`frontend/src/views/ConfigView.tsx:612`
- 置信度：high

原文：

```tsx
                    <input
                      type="number" min={MIN_INTERVAL_MINUTES} step={30}
                      value={schedule.intervalMinutes}
                      onChange={(e) => {
                        const v = parseInt(e.target.value, 10);
                        applySchedule({ ...schedule, intervalMinutes: Number.isNaN(v) ? MIN_INTERVAL_MINUTES : Math.max(MIN_INTERVAL_MINUTES, v) });
                      }}
```

**为什么是缺陷**：这是受控 input：onChange 里立刻 Math.max(MIN_INTERVAL_MINUTES, v) 并写回 YAML，值随即由 readYamlValue 反推回来，所以每敲一个字符都会对当前值重新钳制。触发条件：在「固定间隔」框里全选后键入任何一个首位小于 60 的数字。错误后果：想填 120 → 敲 `1` 立刻变 60（输入框显示 60）→ 再敲 `2` 拼成 602；想填 30 → 敲 `3` 变 60 → 敲 `0` 拼成 600。界面上没有任何提示说值被改写，保存后检测调度变成每 10 小时一次（而不是用户以为的 1 小时），且下次打开页面看到的就是 600，无从追溯。

**触发条件**：间隔模式下键入首位数字小于 60 的间隔值（含用户不知道下限为 60 的情况）

**最小修复**：输入阶段只存文本、失焦时才钳制：`const [intervalText, setIntervalText] = useState(String(schedule.intervalMinutes))`，input `value={intervalText}` + `onChange={e => setIntervalText(e.target.value)}` + `onBlur={() => { const v = parseInt(intervalText, 10); applySchedule({ ...schedule, intervalMinutes: Number.isNaN(v) ? MIN_INTERVAL_MINUTES : Math.max(MIN_INTERVAL_MINUTES, v) }); }}`。同屏的「时/分/每月几号」三个框是同一写法，一并改。

## front-views-05 · P1 · groups[nodesIdx] 越界时 getGroupName(undefined) 抛 TypeError，整页白屏

- 文件：`frontend/src/views/groups/GroupsView.tsx:290`
- 置信度：high

原文：

```tsx
  const detailGroup = detailIdx !== null ? groups[detailIdx] : null;
  const nodesName = nodesIdx !== null ? getGroupName(groups[nodesIdx]) : '';
  // 面板始终挂载，关闭时用空组名，避免组被删后下标悬空导致面板显示陈旧组名
  const sharesName = sharesIdx !== null ? getGroupName(groups[sharesIdx]) : '';
```

**为什么是缺陷**：getGroupName（model.ts:58-60）直接读 g.Name，传 undefined 就抛 TypeError，且 App 没有错误边界，渲染期异常会让整个 React 树白屏。nodesIdx/sharesIdx 只在 handleDelete（L218-225）里重对齐，但 groups 这个 prop 还会被 App.loadData 整份替换（可见性切回、保存后 onRefresh、另一个标签页删组）。L211-217 的注释只覆盖了「本页删除」这一条路径。触发条件：打开某组的节点面板或分享面板（nodesIdx 指向末位，例如 4），随后 groups 从别处变短。错误后果：groups[4] 为 undefined → 渲染期抛错 → 整页白屏，用户只能刷新，且刷新后未保存改动一并丢失。

**触发条件**：节点/分享面板打开时，组列表被外部刷新变短（另开标签页删组、CLI 改配置、保存后返回的列表更短）

**最小修复**：两处都先取出元素再判空：`const nodesGroup = nodesIdx !== null ? groups[nodesIdx] : undefined; const nodesName = nodesGroup ? getGroupName(nodesGroup) : '';`（sharesName 同改）；再加 `useEffect(() => { if (nodesIdx !== null && nodesIdx >= groups.length) setNodesIdx(null); }, [groups.length])`。

## front-views-06 · P2 · 选中单组后存活率用「组内可用数 ÷ 全局探测总数」，数值差两个数量级

- 文件：`frontend/src/views/AnalysisView.tsx:67`
- 置信度：high

原文：

```tsx
  const totalNodes = checkInfo?.check_count_raw || (checkInfo?.check_count ? parseInt(checkInfo.check_count) : 0);
  const aliveNodes = activeView.alive;
  const aliveRate = totalNodes > 0 ? ((aliveNodes / totalNodes) * 100).toFixed(2) : '0.00';
```

**为什么是缺陷**：activeView.alive 在 selectedGroup 非空时取自 per_group_geography[g].alive（L52-57，是该组自己的可用数），而 totalNodes 永远是全局 check_info.check_count_raw（L65）。触发条件：在「查看范围」下拉里选中任一组。错误后果：同一张卡片里「探测节点总数」显示全局 15000、「可用节点总数」显示组内 30、「存活率」算成 30/15000=0.20%，而该组真实存活率可能是 75%；同一屏的另外两张卡片与地区/协议分布都已是组内口径，只有存活率仍是混算，直接误导对单组质量的判断。

**触发条件**：在节点统计页把「查看范围」从「全部组」切换到任一具体组

**最小修复**：选中单组时不要用全局分母：`const aliveRate = selectedGroup ? '—' : (totalNodes > 0 ? ((aliveNodes / totalNodes) * 100).toFixed(2) : '0.00');`，并让该卡片副标题在选中组时提示「单组存活率需后端提供组内总量」；根治要给 per_group_geography 增加 total 字段。

## front-views-07 · P2 · writeYamlValue 转义而 readYamlValue 不反转义，文本项每击键反斜杠/引号翻倍，api-key 被静默改写

- 文件：`frontend/src/views/ConfigView.tsx:193`
- 置信度：high

原文：

```tsx
function readYamlValue(content: string, key: string): string {
  const lines = content.split('\n');
  for (const line of lines) {
    // 顶层键（不能有前导空格），形如 key: value 或 key: "value"
    const m = line.match(/^([A-Za-z0-9_-]+):\s*(.*?)\s*\r?$/);
    if (m && m[1] === key) {
      return m[2].replace(/^["']|["']$/g, '').replace(/\s+#.*$/, '').trim();
    }
  }
  return '';
}
```

**为什么是缺陷**：writeYamlValue 对 text 类型做 `raw.replace(/\\/g,'\\\\').replace(/"/g,'\\"')` 并加双引号（L210-212），readYamlValue 只 `.replace(/^["']|["']$/g,'')` 剥外层引号、不还原转义，两者不成对。由于输入框的值就是 readYamlValue 的结果，每按一个键都会「读出已转义的值 → 再转义一次写回」。触发条件：在「API 密钥」或「测速地址」这类 text 项里输入含反斜杠或双引号的字符（Windows 路径、带转义的正则、含引号的密钥）。错误后果：界面上反斜杠数量每击键翻倍（C:\ → C:\\ → C:\\\\），保存后 YAML 解析出的值与用户输入不一致；值里若含「 #」还会被 `.replace(/\s+#.*$/,'')` 截断。api-key 被改写后所有订阅直链与程序化接口立刻 401，而界面上看不出错在哪。

**触发条件**：在任意 text 类型设置项中输入反斜杠或双引号

**最小修复**：读取时补反转义，与写入对称：把 L193 的 return 改成 `let v = m[2]; if (/^".*"$/.test(v)) { v = v.slice(1, -1).replace(/\\"/g, '"').replace(/\\\\/g, '\\'); } else { v = v.replace(/^'|'$/g, ''); } return v.replace(/\s+#.*$/, '').trim();`

## front-views-08 · P2 · MonitorView 轮询无在途守卫，2 秒周期内串行两次请求，慢响应互相覆盖

- 文件：`frontend/src/views/MonitorView.tsx:31`
- 置信度：high

原文：

```tsx
    let timer: any = null;
    const poll = async () => {
      // 页面在后台时跳过：浏览器会节流定时器，但切回前台仍会堆积一次无用请求。
      // 直接跳过能省掉后台标签页每 2 秒两次 API 调用。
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

**为什么是缺陷**：poll 是 async 函数，setInterval 不等待上一轮完成，代码里也没有 in-flight 标记；单轮内部 getStatus 与 getLogs 还是串行 await（两次网络往返）。触发条件：检测运行中且 /api/logs 返回大量日志（本项目几千节点检测时日志可达上千行），一轮耗时很容易超过 2 秒。错误后果：多个 poll 并发在飞，setStatus/setLogs 按各自完成顺序落库，后到的旧响应覆盖新响应——进度百分比倒退、日志列表内容回退，页面在检测期间看起来「抽搐」；并发请求数还会随卡顿线性增长。

**触发条件**：检测进行中，日志量大或服务端响应慢于 2 秒

**最小修复**：加在途标记并并行取数：`let inflight = false; const poll = async () => { if (inflight || document.hidden) return; inflight = true; try { const [s, l] = await Promise.all([getStatus(), getLogs()]); setStatus(s); setLogs(l.logs || []); } catch {} finally { inflight = false; } };`

## front-views-09 · P2 · 节点明细无请求序号/竞态守卫，快速切组会用旧组数据覆盖新组表格

- 文件：`frontend/src/views/AnalysisView.tsx:495`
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

**为什么是缺陷**：load() 没有任何请求序号或卸载标记就 setData；同仓 GroupNodesPanel 用 cancelled（GroupNodesPanel.tsx:23-30）、ExportDialog 用 reqSeqRef（ExportDialog.tsx:58-71）都做了这层防护，这里漏了。触发条件：在「节点明细」的组下拉里快速切两次，或先失败后成功（401/500）。错误后果：先发的慢响应后到，setData 用旧组数据覆盖新组——表头统计（data.total）是新组的、表体节点是旧组的，用户会据此判断错组的存活情况；组件卸载后仍会 setState。

**触发条件**：节点明细区块内连续切换组筛选（或请求一慢一快）

**最小修复**：加序号：`const seq = useRef(0)`；load 开头 `const id = ++seq.current;`，`const d = await getNodesView(g); if (id !== seq.current) return; setData(d)`，catch/finally 里同样先判 `if (id !== seq.current) return;`。

## front-views-10 · P2 · 分享统计请求失败后把空数组写进缓存，该分享的拉取历史此后永远是「暂无记录」

- 文件：`frontend/src/views/groups/GroupSharesPanel.tsx:125`
- 置信度：high

原文：

```tsx
  const handleExpand = async (s: ShareItem) => {
    if (expanded === s.id) {
      setExpanded(null);
      return;
    }
    setExpanded(s.id);
    // 已有缓存不重复请求；统计会随时间变化，但展开动作足够频繁，不做额外失效策略。
    if (statsDetail[s.id]) return;
    try {
      const st = await getShareStats(s.id);
      setStatsDetail((prev) => ({ ...prev, [s.id]: st.ip_history || [] }));
    } catch {
      setStatsDetail((prev) => ({ ...prev, [s.id]: [] }));
    }
  };
```

**为什么是缺陷**：展开时用 `if (statsDetail[s.id]) return;` 判缓存，把「键存在」当成「已成功拉过」，而 catch 分支恰恰把 [] 写进同一个缓存（L129-131），空数组是 truthy。触发条件：首次展开某条分享的「统计」时请求失败（会话过期 401、后端 500、网络抖动）。错误后果：此后该分享永远走「已有缓存」直接 return，界面固定显示「暂无拉取记录」，且没有刷新/重试入口，只有整页刷新才能恢复；异常本身被 catch 完全吞掉（无 toast、无任何提示），用户会以为这条分享真的从未被拉取过。

**触发条件**：展开分享统计时请求失败一次（如会话过期、后端 5xx）

**最小修复**：只在成功时写缓存，失败时清掉键并提示：`catch (e: any) { showToast('加载拉取统计失败: ' + e.message, true); setStatsDetail(prev => { const n = { ...prev }; delete n[s.id]; return n; }); }`。

## front-views-11 · P2 · NumericSpinner 每次按键即时 clamp，负优先级根本输不进去（先变 -999 再变 -999）

- 文件：`frontend/src/views/groups/NumericSpinner.tsx:38`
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

**为什么是缺陷**：clamp 在 onChange 里同步执行，且 `clamp(NaN)` 返回 min；GroupsTable 给优先级传的是 min={-999}（GroupsTable.tsx:92），说明设计上允许负数。触发条件：在优先级列输入任何负数。错误后果：敲 `-` 时 parseInt('-') 为 NaN，值立刻被写成 -999，输入框显示 -999；再敲 `5` 拼成 -9995，clamp 又回到 -999。负优先级永远填不进去，且没有任何提示；清空输入框也会瞬间跳成 min，无法「先清空再重打」。

**触发条件**：在分组表格的优先级列键入负数，或想清空后重填

**最小修复**：存草稿文本、失焦才钳：`const [text, setText] = useState(String(value))`，input `value={text}` + `onChange={e => setText(e.target.value)}` + `onBlur={() => { const n = parseInt(text, 10); const v = Number.isFinite(n) ? clamp(n) : min; onChange(v); setText(String(v)); }}`，并在 value 受外部改动时用 effect 同步 text。

## front-views-12 · P2 · 无障碍跳过链接 href="#main" 会触发 hashchange 并把标签页重置回「节点分组」

- 文件：`frontend/src/App.tsx:249`
- 置信度：high

原文：

```tsx
  return (
    <div style={{ display: 'flex', minHeight: '100vh', width: '100vw', background: 'var(--surface-1)' }}>
      {/* 跳转链接：键盘用户可跳过侧边栏直达主内容 */}
      <a href="#main" className="visually-hidden skip-link">跳到主内容</a>
```

**为什么是缺陷**：点这个链接把 URL 的 hash 改成 #main，而 L134-144 注册的 hashchange 监听会调用 parseTab()；parseTab（L93-100）对任何不等于 analysis/monitor/config 的 hash 一律返回 'groups'。触发条件：键盘用户在「系统设置」或「节点统计」页按 Tab，第一个焦点就是这个跳过链接，回车激活。错误后果：视觉上只是滚到主内容，实际却把标签页切回「节点分组」——无障碍路径反而破坏了功能；同时 ConfigView 被卸载，未保存的配置编辑连带丢失（与 front-views-02 同一后果）。

**触发条件**：在非「节点分组」标签页用键盘激活「跳到主内容」链接

**最小修复**：在 handlePop 开头忽略纯锚点 hash：`const handlePop = () => { if (window.location.hash === '#main') return; setActiveTab(parseTab()); };`（或者让 parseTab 对未知 hash 返回当前 activeTab 而不是 'groups'）。

## front-views-13 · P3 · 「复制」日志在明文 HTTP 下完全无反应，clipboard 拒绝时也无 catch

- 文件：`frontend/src/views/MonitorView.tsx:78`
- 置信度：high

原文：

```tsx
  const copyLogs = () => {
    const text = logs.join("\n");
    if (navigator.clipboard) {
      navigator.clipboard.writeText(text).then(() => showToast("全部日志已复制"));
    }
  };
```

**为什么是缺陷**：非安全上下文（http 且非 localhost，本仓默认 :8199 明文部署正是这种）下 navigator.clipboard 是 undefined，函数直接走到结尾，什么都不做、不提示；同仓 GroupSharesPanel.copy（L145-160）与 ExportDialog.handleCopy 都有 execCommand 兜底，唯独这里没有。即使 clipboard 存在，writeText 被拒绝（权限/焦点策略）时也没有 .catch，产生未处理的 Promise rejection。触发条件：用 http://<内网IP>:8199 打开运行日志页并点「复制」。错误后果：按钮点击后毫无反应，用户以为日志已复制，粘贴出来是旧内容；失败无任何反馈。

**触发条件**：非安全上下文（明文 http 且非 localhost）下点击运行日志的「复制」

**最小修复**：补 else 兜底与 catch：`if (navigator.clipboard) { navigator.clipboard.writeText(text).then(() => showToast('全部日志已复制')).catch(() => showToast('复制失败，请手动选中', true)); return; }` 然后复用 GroupSharesPanel.copy 的 input + document.execCommand('copy') 分支并对返回值判假。

## front-views-14 · P3 · 总节点/可用节点用 || 兜底，真实的 0 被替换成上一轮的旧数字

- 文件：`frontend/src/views/MonitorView.tsx:110`
- 置信度：high

原文：

```tsx
          <div>
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>总节点数</div>
            <div style={{ fontSize: '15px', fontWeight: 500, fontFamily: 'var(--font-mono)' }}>
              {status?.proxyCount || status?.lastCheck?.total || 0}
            </div>
          </div>
          <div>
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>可用节点</div>
            <div style={{ fontSize: '15px', fontWeight: 500, fontFamily: 'var(--font-mono)' }}>
              {status?.available || status?.lastCheck?.available || 0}
            </div>
          </div>
```

**为什么是缺陷**：`||` 把 0 当成「缺失」。触发条件：一轮检测刚开始（proxyCount 尚未统计或确实为 0），或上一轮所有节点都不可用（available=0）。错误后果：卡片显示的是 lastCheck 的旧数字，与同一屏上「检测中」的状态自相矛盾；App.tsx:361-371 对同样的字段用的是 `??`，两处口径不一致，排查时容易误判是后端没下发。

**触发条件**：检测刚开始的瞬间，或本轮可用节点为 0

**最小修复**：两处都改成 `??`：`{status?.proxyCount ?? status?.lastCheck?.total ?? 0}`、`{status?.available ?? status?.lastCheck?.available ?? 0}`。


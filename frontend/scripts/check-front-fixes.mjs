#!/usr/bin/env node
// 前端修复回归检查。
//
// 为什么是脚本而不是测试框架：本仓没有前端测试依赖，这批缺陷的共同形态是
// 「某处少了一层保护」，断言源码里必须存在那层保护即可，引入框架只会增加负担。
// 每条检查对应一条审查发现 id，把修复改回去就会立刻失败。

import { readFileSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const read = (rel) => readFileSync(join(root, rel), 'utf8');

let failed = 0;

function assert(cond, msg) {
  if (!cond) throw new Error(msg);
}

async function check(id, desc, fn) {
  try {
    const detail = await fn();
    console.log('PASS ' + id + ' ' + desc + (detail ? ' -> ' + detail : ''));
  } catch (e) {
    failed += 1;
    console.log('FAIL ' + id + ' ' + desc + ' :: ' + (e && e.message ? e.message : e));
  }
}

// 取某个 CSS 块的正文（selector 后的 { 到第一个换行+} ）
function block(css, selector) {
  const start = css.indexOf(selector);
  assert(start >= 0, '找不到选择器 ' + selector);
  const open = css.indexOf('{', start);
  const close = css.indexOf('\n}', open);
  return css.slice(open, close);
}

// ---------- front-ui-01 / front-views-05 / front-views-16：面板下标与身份 ----------
await check('front-ui-01a', 'getGroupName 接收 undefined/null 且体内用可选链', async () => {
  const src = read('src/views/groups/model.ts');
  assert(/export function getGroupName\(g: GroupItem \| undefined \| null\)/.test(src), '签名未放宽到 undefined|null');
  assert(/g\?\.Name \?\? g\?\.name/.test(src), '函数体未使用可选链');
  // 运行时验证：从源码里取出 return 表达式直接执行，不依赖 typescript 包
  const m = src.match(/export function getGroupName\([^)]*\): string \{\s*return ([^;]+);\s*\}/);
  assert(m, '未能从源码里取出 getGroupName 的 return 表达式');
  const impl = (g) => new Function('g', 'return ' + m[1])(g);
  assert(impl(undefined) === '', 'getGroupName(undefined) 应返回空串');
  assert(impl(null) === '', 'getGroupName(null) 应返回空串');
  assert(impl({ Name: 'free-a' }) === 'free-a', '正常组名应原样返回');
  return 'undefined/null -> 空串';
});

await check('front-ui-01b', 'GroupsView 渲染期夹取三个面板下标', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  assert(/const clampIdx = \(i: number \| null\)/.test(src), '缺少 clampIdx');
  assert(/const dIdx = clampIdx\(detailIdx\)/.test(src), 'detailIdx 未夹取');
  assert(/const nIdx = clampIdx\(nodesIdx\)/.test(src), 'nodesIdx 未夹取');
  assert(/const sIdx = clampIdx\(sharesIdx\)/.test(src), 'sharesIdx 未夹取');
  // 注释里提到旧写法不算
  const code = src.replace(/\/\/.*$/gm, '');
  assert(!/groups\[nodesIdx\]/.test(code), '仍在裸读 groups[nodesIdx]');
  assert(!/groups\[sharesIdx\]/.test(code), '仍在裸读 groups[sharesIdx]');
  assert(!/groups\[detailIdx\]/.test(code), '仍在裸读 groups[detailIdx]');
});

await check('front-views-05/16', '面板身份按组名解析，组消失即关闭', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  assert(/const openName = useRef\(\{ detail: '', nodes: '', shares: '' \}\)/.test(src), '缺少 openName');
  assert(/const findByName = \(name: string\)/.test(src), '缺少 findByName');
  assert(/const alive = \(name: string\) => name !== '' && groups\.some/.test(src), '缺少 alive 校验');
  assert(/if \(detailIdx !== null && !alive\(openName\.current\.detail\)\)/.test(src), 'detailIdx 未按组名校验');
  assert(/if \(nodesIdx !== null && !alive\(openName\.current\.nodes\)\) setNodesIdx\(null\)/.test(src), 'nodesIdx 未 realign');
  assert(/if \(sharesIdx !== null && !alive\(openName\.current\.shares\)\) setSharesIdx\(null\)/.test(src), 'sharesIdx 未 realign');
  assert(/const detailPos = dIdx !== null \? findByName/.test(src), '抽屉未按组名定位');
  assert(/nIdx !== null && nodesName &&/.test(src), '空组名仍会挂载节点面板');
  const apply = src.slice(src.indexOf('const handleApplyDetail'), src.indexOf('const handleSave'));
  assert(/findIndex\(\(g\) => getGroupName\(g\) === prevName\)/.test(apply), '抽屉回写仍按下标');
  assert(!/copy\[detailIdx\] = next/.test(src), '仍存在 copy[detailIdx] = next');
});

// ---------- front-ui-02 / new-02：色板 ----------
await check('front-ui-02a', 'index.css 两套主题各补齐 5 个变量', async () => {
  const css = read('src/styles/index.css');
  const light = block(css, ':root {');
  const dark = block(css, 'html[data-theme="dark"] {');
  const pairs = [
    ['--card', '#ffffff', '#101012'],
    ['--accent', '#1d4ed8', '#60a5fa'],
    ['--danger', '#b91c1c', '#f87171'],
    ['--success', '#15803d', '#4ade80'],
    ['--warning', '#b45309', '#fbbf24'],
  ];
  for (const [name, lv, dv] of pairs) {
    assert(light.includes(name + ': ' + lv + ';'), '浅色主题缺少 ' + name + ': ' + lv);
    assert(dark.includes(name + ': ' + dv + ';'), '深色主题缺少 ' + name + ': ' + dv);
  }
  return '5 个变量 x 2 套主题';
});

await check('front-ui-02b', '导出面板不再用未定义的深色底', async () => {
  const src = read('src/views/groups/ExportDialog.tsx');
  assert(!src.includes('var(--card, #151b26)'), '仍有 --card 的深色回退 #151b26');
  assert(!src.includes('#0e131c'), '订阅链接框仍是硬编码 #0e131c');
  assert(/background: 'var\(--card\)'/.test(src), '面板底未改用 var(--card)');
  assert(/background: 'var\(--log-bg\)'/.test(src), '链接框未改用 var(--log-bg)');
});

await check('front-ui-new-02', '实心底配白字的两处改用 --btn-primary-*', async () => {
  const ex = read('src/views/groups/ExportDialog.tsx');
  assert(!ex.includes('var(--accent, #4f8cff)'), '导出面板仍有 --accent 的旧回退');
  assert(!ex.includes("color: '#fff'"), '导出面板仍有硬编码白字');
  assert(ex.includes("background: 'var(--btn-primary-bg)'"), '导出面板缺少 --btn-primary-bg 实心底');
  assert(ex.includes("color: 'var(--btn-primary-fg)'"), '导出面板缺少 --btn-primary-fg 文字色');
  const cfg = read('src/views/ConfigView.tsx');
  assert(!cfg.includes('var(--accent, #2563eb)'), '布尔开关仍用强调色做实心底');
  assert(cfg.includes("background: raw === 'true' ? 'var(--btn-primary-bg)' : 'var(--surface-1)'"), '布尔开关底色未改');
  assert(cfg.includes("color: raw === 'true' ? 'var(--btn-primary-fg)' : 'var(--text-secondary)'"), '布尔开关文字色未改');
});

// ---------- front-ui-03 / 07：节点统计 ----------
await check('front-ui-03', '选单组时存活率不拿全局分母硬算', async () => {
  const src = read('src/views/AnalysisView.tsx');
  assert(/const effectiveGroup = perGroup\[selectedGroup\] \? selectedGroup : ''/.test(src), '未派生 effectiveGroup(组消失回落全部)');
  assert(/const aliveRate = effectiveGroup\s*\n\s*\? '—'\s*\n\s*: \(totalNodes > 0 \? \(\(aliveNodes \/ totalNodes\) \* 100\)/.test(src), 'aliveRate 未按生效组分支(选组不显示比例)');
  assert(/\{aliveRate\}\{aliveRate === '—' \? '' : '%'\}/.test(src), '选组时仍拼 % 号');
});

await check('front-ui-07', '节点明细切换分组有请求序号守卫', async () => {
  const src = read('src/views/AnalysisView.tsx');
  assert(/const seqRef = useRef\(0\)/.test(src), '缺少 seqRef');
  assert(/const seq = \+\+seqRef\.current/.test(src), '未取请求序号');
  assert(/if \(seq === seqRef\.current\) setData\(d\)/.test(src), 'setData 未判序号');
  assert(!/setData\(await getNodesView\(g\)\)/.test(src), '仍在直接 setData(await ...)');
});

// ---------- front-ui-04：InfoTooltip 焦点 ----------
await check('front-ui-04', 'tooltip 浮层内焦点不被 blur 打断', async () => {
  const src = read('src/components/InfoTooltip.tsx');
  assert(/const tipRef = useRef<HTMLDivElement \| null>\(null\)/.test(src), '缺少 tipRef');
  assert(/const blurHide = \(e: React\.FocusEvent\)/.test(src), 'blurHide 未接事件');
  assert(/tipRef\.current\?\.contains\(e\.relatedTarget as Node\)/.test(src), '未判断焦点是否落在浮层内');
  assert(/ref=\{tipRef\}/.test(src), '浮层未挂 tipRef');
  assert(/onMouseDown=\{\(e\) => e\.preventDefault\(\)\}/.test(src), '关闭按钮按下时会抢焦点');
});

// ---------- front-ui-05：--danger 回退 ----------
await check('front-ui-05', '顶栏检测指示点带 --danger 回退', async () => {
  const src = read('src/App.tsx');
  assert(!src.includes("? 'var(--danger)' : '#10b981'"), '仍是裸 var(--danger)');
  assert(src.includes("? 'var(--danger, #dc2626)' : '#10b981'"), '缺少 --danger 回退');
});

// ---------- front-ui-06：运行日志轮询在途保护 ----------
await check('front-ui-06', '运行日志轮询有在途标记且并行取数', async () => {
  const src = read('src/views/MonitorView.tsx');
  assert(/const inflightRef = useRef\(false\)/.test(src), '缺少 inflightRef');
  assert(/if \(inflightRef\.current \|\| document\.hidden\) return/.test(src), '未在入口拦在途请求');
  assert(/inflightRef\.current = true/.test(src), '未置位');
  assert(/finally \{\s*inflightRef\.current = false;\s*\}/.test(src), '未复位');
  assert(/await Promise\.all\(\[getStatus\(\), getLogs\(\)\]\)/.test(src), '两次取数未并行');
});

// ---------- front-ui-08：行内开关失败回滚 ----------
await check('front-ui-08', '行内开关失败按组名回滚', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  assert(/getGroupName\(g\) === name \? patchGroup\(\[g\], 0, \{ enabled: !checked \}\)\[0\] : g/.test(src), '回滚未按组名匹配');
  assert(!/setGroups\(\(prev\) => patchGroup\(prev, idx, \{ enabled: !checked \}\)\)/.test(src), '仍按下标回滚');
});

// ---------- front-ui-10：分享页焦点环 ----------
await check('front-ui-10', '分享页地址框 focus 有可见轮廓', async () => {
  const css = read('src/auth/auth.css');
  const b = block(css, '.share-sub-row input:focus');
  assert(/outline: 2px solid var\(--text-primary\)/.test(b), '未改用 --text-primary');
  assert(/outline-offset: -2px/.test(b), '偏移未调整');
  assert(!/var\(--accent\)/.test(b), '仍引用未定义的 --accent');
});

// ---------- front-ui-11：布尔开关可访问名称 ----------
await check('front-ui-11', '布尔开关按钮有可访问名称', async () => {
  const src = read('src/views/ConfigView.tsx');
  assert(src.includes('fieldId(item.key)}-label'), '缺少 label 文本节点 id');
  assert(src.includes('aria-labelledby={'), 'button 缺少 aria-labelledby');
});

// ---------- front-views-01 / 02：未保存改动不再无声丢失 ----------
await check('front-views-01', '有未保存改动时 loadData 不覆盖 groups', async () => {
  const src = read('src/App.tsx');
  assert(/groupsDirtyRef/.test(src), '缺少 groupsDirtyRef');
  assert(/if \(!groupsDirtyRef\.current\) setGroups\(gRes\.groups \|\| \[\]\)/.test(src), 'groups 覆盖未受未保存改动保护');
  assert(!/^\s+setGroups\(gRes\.groups \|\| \[\]\);$/m.test(src), '仍存在无条件整份覆盖');
  assert(src.includes('onDirtyChange={handleGroupsDirty}'), 'GroupsView 未上报未保存状态');
  const gv = read('src/views/groups/GroupsView.tsx');
  assert(/const \[drawerDirty, setDrawerDirty\] = useState\(false\)/.test(gv), '抽屉 dirty 未并入本页状态');
  assert(/onDirtyChange\?\.\(dirty > 0 \|\| drawerDirty\)/.test(gv), 'GroupsView 未在组/抽屉 dirty 变化时上报');
  assert(/\}, \[dirty, drawerDirty\]\);/.test(gv), '上报 effect 未依赖 drawerDirty');
});

await check('front-views-02', '切标签不再卸载节点分组与系统设置', async () => {
  const src = read('src/App.tsx');
  assert(!src.includes("{activeTab === 'groups' && ("), 'GroupsView 仍条件渲染');
  assert(!src.includes("{activeTab === 'config' && <ConfigView />}"), 'ConfigView 仍条件渲染');
  assert(src.includes("display: activeTab === 'groups' ? 'block' : 'none'"), 'GroupsView 未改为常驻挂载');
  assert(src.includes("display: activeTab === 'config' ? 'block' : 'none'"), 'ConfigView 未改为常驻挂载');
});

// ---------- front-views-03：自定义 cron 草稿 ----------
await check('front-views-03', '自定义表达式草稿期间不写 YAML', async () => {
  const src = read('src/views/ConfigView.tsx');
  assert(/const \[exprDraft, setExprDraft\] = useState<string \| null>\(null\)/.test(src), '缺少 exprDraft');
  assert(/const commitExprDraft = \(\) =>/.test(src), '缺少失焦提交函数');
  assert(/onChange=\{\(e\) => setExprDraft\(e\.target\.value\)\}/.test(src), '输入仍在每键写 YAML');
  assert(/onBlur=\{commitExprDraft\}/.test(src), '输入框未在失焦时提交');
  assert(!/applySchedule\(\{ \.\.\.schedule, expr: e\.target\.value \}\)/.test(src), '仍直接 applySchedule(expr)');
  assert(/function isValidCron\(expr: string\): boolean/.test(src), '缺少 isValidCron 复用');
});

// ---------- front-views-04：间隔输入草稿 ----------
await check('front-views-04', '间隔输入失焦才钳制并提示', async () => {
  const src = read('src/views/ConfigView.tsx');
  assert(/const \[intervalText, setIntervalText\] = useState<string \| null>\(null\)/.test(src), '缺少 intervalText');
  assert(/value=\{intervalText \?\? String\(schedule\.intervalMinutes\)\}/.test(src), '间隔输入仍是受控数值');
  assert(/检测间隔最小/.test(src), '钳制时没有提示文案');
});

// ---------- front-views-07：YAML 读取与写入对称 ----------
await check('front-views-07', 'readYamlValue 还原写入的转义', async () => {
  const src = read('src/views/ConfigView.tsx');
  const fn = src.slice(src.indexOf('function readYamlValue'), src.indexOf('function writeYamlValue'));
  assert(fn.includes('slice(1, -1).replace('), '未按引号类型分别还原');
  assert(fn.includes("/^'.*'$"), '单引号串未单独处理');
  assert(!fn.includes('m[2].replace(/^["\']|["\']$/g'), '仍是旧的一刀切剥引号');
});

// ---------- front-views-11：NumericSpinner 草稿 ----------
await check('front-views-11', 'NumericSpinner 中间态不被立刻钳制', async () => {
  const src = read('src/views/groups/NumericSpinner.tsx');
  assert(/const \[text, setText\] = useState\(String\(value\)\)/.test(src), '缺少草稿 text');
  assert(/onChange=\{\(e\) => setText\(e\.target\.value\)\}/.test(src), '仍在 onChange 里 clamp');
  assert(/onBlur=\{/.test(src), '缺少失焦提交');
  assert(!/if \(raw === ''\) \{ onChange\(min\); return; \}/.test(src), '空串仍写 min');
});

// ---------- front-views-12：跳过链接不写 hash ----------
await check('front-views-12', '跳过链接用 focus 而非 hash 跳转', async () => {
  const src = read('src/App.tsx');
  assert(/const mainRef = useRef<HTMLElement \| null>\(null\)/.test(src), '缺少 mainRef');
  assert(/mainRef\.current\?\.focus\(\)/.test(src), '跳过链接未用 focus');
  assert(/e\.preventDefault\(\); mainRef\.current/.test(src), '跳过链接仍会写 hash');
  assert(/if \(!known\) return;/.test(src), '未知 hash 仍会回退到节点分组');
});

// ---------- front-views-15：空列表保存拦截 ----------
await check('front-views-15', '空分组列表不可保存且加载失败时禁用保存', async () => {
  const gv = read('src/views/groups/GroupsView.tsx');
  assert(/if \(groups\.length === 0\) \{/.test(gv), '保存前未拦空列表');
  assert(/至少保留一个分组/.test(gv), '空列表没有明确提示');
  assert(/groupsError/.test(gv), 'GroupsView 未接收加载失败状态');
  const app = read('src/App.tsx');
  assert(/setGroupsError\('分组列表加载失败/.test(app), 'loadData 失败未上报');
  assert(/groupsError=\{groupsError\}/.test(app), 'groupsError 未传给 GroupsView');
});

// ---------- front-views-17：请求超时 ----------
await check('front-views-17', 'apiRequest 有超时与 abort', async () => {
  const src = read('src/api/client.ts');
  assert(/REQUEST_TIMEOUT_MS/.test(src), '缺少超时常量');
  assert(/new AbortController\(\)/.test(src), '缺少 AbortController');
  assert(/controller\.abort\(\)/.test(src), '没有触发 abort');
  assert(/请求超时/.test(src), '超时未转成可读错误');
  assert(/finally \{\s*clearTimeout\(timer\);\s*cleanupForward\(\);\s*\}/.test(src), '定时器/信号转发未在 finally 清理');
});

// ---------- 本轮 6 条（fix-front-ui） ----------
await check('fix1-worldmap', 'canvas 可聚焦且 pointerdown 命中切换', async () => {
  const src = read('src/components/WorldMap.tsx');
  assert(/tabIndex=\{0\}/.test(src), 'canvas 无 tabIndex');
  assert(/addEventListener\('pointerdown', handlePointerDown\)/.test(src), '无 pointerdown 命中');
  assert(/removeEventListener\('pointerdown', handlePointerDown\)/.test(src), 'pointerdown 未清理');
});

await check('fix1b-worldmap-kb', 'canvas 键盘方向键轮显并 aria-live 播报', async () => {
  const src = read('src/components/WorldMap.tsx');
  assert(/addEventListener\('keydown', handleKeyDown\)/.test(src), '无键盘轮显监听');
  assert(/removeEventListener\('keydown', handleKeyDown\)/.test(src), 'keydown 未清理');
  assert(/e\.key !== 'ArrowRight'/.test(src) && /e\.key !== 'ArrowLeft'/.test(src), '未处理左右方向键');
  assert(/role="status" aria-live="polite"/.test(src), '缺 aria-live 播报区');
  assert(/kbAnnouncement/.test(src), '未同步播报当前国家计数');
  assert(/canvas\.dataset\.kbCode/.test(src), '画布未高亮键盘当前点位');
});

await check('fix2-quickcheck', 'handleQuickCheck 用独立序号守卫不碰 loadSeq 族', async () => {
  const src = read('src/App.tsx');
  const fn = src.slice(src.indexOf('const handleQuickCheck'), src.indexOf('// 人性化纯中文导航项'));
  const code = fn.replace(/\/\/.*$/gm, '');
  assert(/const quickCheckSeqRef = useRef\(0\)/.test(src), '缺少独立 quickCheckSeqRef');
  assert(/const seq = \+\+quickCheckSeqRef\.current/.test(code), '未取独立序号');
  assert(/if \(seq !== quickCheckSeqRef\.current\) return;/.test(code), '未校验独立序号');
  assert(!/loadSeqRef/.test(code), '仍共用 loadSeqRef，会作废在途 loadData 卡住轮询');
  assert(!/loadInflightRef/.test(code), '不应碰 loadInflightRef');
});

await check('fix3-dialog-shape', '抽屉形态收敛到专用类', async () => {
  const css = read('src/styles/index.css');
  const base = block(css, 'dialog:modal {');
  assert(/overscroll-behavior: contain/.test(base), 'dialog:modal 缺 overscroll');
  assert(!/margin: 0 0 0 auto/.test(base), '全局 dialog:modal 仍绑抽屉形态');
  assert(!/height: 100dvh/.test(base), '全局 dialog:modal 仍绑抽屉形态');
  assert(/dialog\.group-drawer-dialog:modal/.test(css), '缺少抽屉专用类');
  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/className="group-drawer-dialog"/.test(drawer), '抽屉 dialog 未挂专用类');
});

await check('fix4-github-target', 'GitHub 链接补触控目标尺寸', async () => {
  const css = read('src/styles/index.css');
  const b = block(css, '.github-mark-link {');
  assert(/min-block-size: var\(--target-size\)/.test(b), '缺 min-block-size');
  assert(/min-inline-size: var\(--target-size\)/.test(b), '缺 min-inline-size');
});

await check('fix5-tooltip-outside', '外部点击只关闭不回焦', async () => {
  const src = read('src/components/InfoTooltip.tsx');
  const fn = src.slice(src.indexOf('const handleOutsideClick'), src.indexOf('if (visible) {')).replace(/\/\/.*$/gm, '');
  assert(!/closeAndRefocus\(\)/.test(fn), '外部点击仍回焦');
  assert(/setVisible\(false\)/.test(fn), '外部点击未关闭');
  assert(/closeAndRefocus\(\)/.test(src), 'Esc/关闭钮回焦已丢失');
});

await check('fix6-timeout-passthrough', '错误体读取透传超时 AbortError', async () => {
  const src = read('src/api/client.ts');
  assert(/if \(timedOut \|\| \(bodyErr && bodyErr\.name === "AbortError"\)\) throw bodyErr/.test(src), '未透传 AbortError');
});

await check('probe-partial-three-state', '预检三态:纯绿/部分坏橙/全坏红', async () => {
  const client = read('src/api/client.ts');
  assert(/failKind\?: string/.test(client), 'client 缺 failKind');
  assert(/failedNodes\?: number/.test(client), 'client 缺 failedNodes');
  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/const partial = s\.ok && \(\(s\.failedNodes \?\? 0\) > 0 \|\| !!s\.error\?\.trim\(\)\)/.test(drawer), '缺部分坏判定');
  assert(/!s\.ok \? 'var\(--danger,#dc2626\)' : partial \? 'var\(--warning,#d97706\)'/.test(drawer), '缺三态颜色(红/橙/灰)');
  assert(/个节点失败/.test(drawer), '橙态缺失败数文案');
  assert(/s\.failKind/.test(drawer), '橙态缺 FailKind 文案');
  assert(/` — 可拉取 \$\{s\.nodes\} 节点`/.test(drawer), '灰态文案丢失(须保留裸可拉取)');
  assert(/!s\.ok\s*\n\s*\? ` — \$\{s\.error \?\? '失败'\}`/.test(drawer), '红态 error 文案丢失');
});

console.log('');
if (failed > 0) {
  console.log('结果：' + failed + ' 条检查失败');
  process.exit(1);
}
console.log('结果：全部检查通过');

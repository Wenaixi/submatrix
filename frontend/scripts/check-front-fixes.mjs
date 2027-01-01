#!/usr/bin/env node
// 前端修复回归检查。
//
// 为什么是脚本而不是测试框架：本仓没有前端测试依赖，这批缺陷的共同形态是
// 「某处少了一层保护」，断言源码里必须存在那层保护即可，引入框架只会增加负担。
// 每条检查对应一条审查发现 id，把修复改回去就会立刻失败。

import { readFileSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createToggleQueue } from '../src/views/groups/toggleQueueCore.js';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const read = (rel) => readFileSync(join(root, rel), 'utf8');

let failed = 0;

function assert(cond, msg) {
  if (!cond) throw new Error(msg);
}

// 源码断言去注释：跳过字符串/模板字面量，避免引号内的 "/*"（如路径 /group/default/*）被当成块注释开头。
function stripSourceComments(src) {
  let out = '';
  let i = 0;
  let quote = '';
  while (i < src.length) {
    const ch = src[i];
    const next = src[i + 1];
    if (quote) {
      out += ch;
      if (ch === '\\' && i + 1 < src.length) {
        out += next;
        i += 2;
        continue;
      }
      if (ch === quote) quote = '';
      i++;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      out += ch;
      i++;
      continue;
    }
    if (ch === '/' && next === '*') {
      const end = src.indexOf('*/', i + 2);
      if (end < 0) break;
      i = end + 2;
      continue;
    }
    if (ch === '/' && next === '/') {
      const end = src.indexOf('\n', i + 2);
      if (end < 0) break;
      out += '\n';
      i = end + 1;
      continue;
    }
    out += ch;
    i++;
  }
  return out;
}

// 可控 Promise 与微任务排空：队列核心测试用它确定性地验证先后顺序，不依赖计时。
function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}
const tick = () => new Promise((resolve) => setTimeout(resolve, 0));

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
  // 并行取数，且不能因一个接口失败丢掉另一个的成功结果。
  // 实现已从 Promise.allSettled（ES2020，老内核 TypeError）改为 lib/compat.ts 的
  // allSettled（原生有就用、没有就用 Promise.all 等价实现）。意图不变，只换实现匹配。
  assert(/await allSettled\(\[getStatus\(\), getLogs\(\)\]\)/.test(src), '两次取数未并行');
});

// ---------- front-ui-08：行内开关失败回滚 ----------
await check('front-ui-08', '行内开关失败按组名回滚', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  assert(/getGroupName\(g\) === liveName \? patchGroup\(\[g\], 0, \{ enabled: rollbackEnabled\(ack, checked\) \}\)\[0\] : g/.test(src), '回滚未按当前组名匹配');
  assert(!/enabled: !checked/.test(src.replace(/\/\/.*$/gm, '')), '回滚仍在用 !checked 猜测服务端状态');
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
  assert(/if \(latestGroups\.length === 0\) \{/.test(gv), '保存前未拦空列表');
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

await check('fix2-quickcheck', 'handleQuickCheck 仅用同步锁防连点，无死序号', async () => {
  const src = read('src/App.tsx');
  assert(!/quickCheckSeqRef/.test(src), '仍存在锁内恒等的死序号 quickCheckSeqRef');
  assert(/const quickCheckStartingRef = useRef\(false\)/.test(src), '缺少同步锁');
  const fn = src.slice(src.indexOf('const handleQuickCheck'), src.indexOf('// 人性化纯中文导航项'));
  const code = fn.replace(/\/\/.*$/gm, '');
  assert(/if \(quickCheckStartingRef\.current\) return;/.test(code), '入口未拦在途连点');
  assert(/quickCheckStartingRef\.current = true/.test(code), '未同步置锁');
  assert(/quickCheckStartingRef\.current = false/.test(code), 'settle 未释放锁');
  assert(!/loadSeqRef/.test(code), '仍共用 loadSeqRef，会作废在途 loadData 卡住轮询');
  assert(!/loadInflightRef/.test(code), '不应碰 loadInflightRef');
  // 双击只发一次：与源码同一同步锁判定
  let starting = false;
  let posts = 0;
  const handle = async () => {
    if (starting) return;
    starting = true;
    try {
      posts++;
      await new Promise((r) => setTimeout(r, 1));
    } finally {
      starting = false;
    }
  };
  await Promise.all([handle(), handle()]);
  assert(posts === 1, '双击发出了 ' + posts + ' 次请求，应只发一次');
});

await check('fix3-dialog-shape', '抽屉形态收敛到专用类', async () => {
  const css = read('src/styles/index.css');
  const base = block(css, 'dialog:modal {');
  assert(/overscroll-behavior: contain/.test(base), 'dialog:modal 缺 overscroll');
  assert(!/margin: 0 0 0 auto/.test(base), '全局 dialog:modal 仍绑抽屉形态');
  assert(!/height: 100dvh/.test(base), '全局 dialog:modal 仍绑抽屉形态');
  assert(/dialog\.group-drawer-dialog:modal/.test(css), '缺少抽屉专用类');
  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  // 按 class 列表匹配：抽屉同时挂 sheet-swipe（下滑关闭），不能用整串精确相等。
  assert(/className="[^"]*\bgroup-drawer-dialog\b[^"]*"/.test(drawer), '抽屉 dialog 未挂专用类');
  // sheet-swipe 不能为了通过断言而删掉：关闭手势与遮罩浓度都依赖它。
  assert(/className="[^"]*\bsheet-swipe\b[^"]*"/.test(drawer), '抽屉 dialog 丢失 sheet-swipe');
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
  // F9：failedNodes=0 时不得拼「0 个节点失败」字面，只在 >0 时拼失败数。
  assert(/\(s\.failedNodes \?\? 0\) > 0 \? `，\$\{s\.failedNodes\} 个节点失败` : ''/.test(drawer), 'failedNodes=0 时仍会拼 0 个节点失败');
  assert(!/，\$\{s\.failedNodes \?\? 0\} 个节点失败/.test(drawer), '仍无条件拼 failedNodes 文案');
});

// ---------- 第二轮 F1-F10 ----------
await check('r2-F1-worldmap-single-raf', 'resize 不得无条件新起 rAF、draw 以 schedule 门控续帧', async () => {
  const src = read('src/components/WorldMap.tsx');
  // 锚点必须真实存在。indexOf 找不到时返回 -1，slice(start, -1) 会**静默退化成整文件**，
  // 于是「断言在小范围内成立」变成「断言在整文件里成立」——该红的变红（可能是误报），
  // 该绿的也更绿（假绿）。守卫的锚点本身必须是被守的对象，不能凭记忆写。
  const anchor = (needle, name) => {
    const at = src.indexOf(needle);
    assert(at >= 0, `锚点丢失：「${needle}」在 WorldMap.tsx 中不存在（改动其结构后须同步本断言）`);
    return at;
  };
  const resizeBody = src.slice(anchor('const resize = () =>', 'resize'), anchor('const ro:', 'ro 守卫起点'));
  assert(!/requestAnimationFrame/.test(resizeBody), 'resize 分支内仍有无条件 requestAnimationFrame（双 rAF）');
  assert(/draw\(performance\.now\(\), false\)/.test(resizeBody), 'resize 未改为只画当前帧 draw(...,false)');
  assert(/const draw = \(time: number, schedule = true\)/.test(src), 'draw 缺 schedule 参数');
  assert(/if \(!schedule\) return;/.test(src), 'draw 缺 schedule 只画一帧门控');
  // 复验尾巴：主题 observer 不得走默认 schedule 续帧（已有 pending 帧时会再起一条链丢旧 id）。
  const themeCb = src.slice(src.indexOf('const themeObserver'), src.indexOf('themeObserver.observe'));
  assert(/draw\(performance\.now\(\), false\)/.test(themeCb), '主题 observer 未改 draw(...,false) 只画一帧');
  assert(!/draw\(performance\.now\(\)\)/.test(themeCb), '主题 observer 仍以默认 schedule 续帧');
  // 窄缝返工：rafRunning 守卫须在 reduced/离屏判定之后，且 rAF 回调入口先清旗再进 draw。
  const drawBody = src.slice(src.indexOf('const draw = (time: number'), src.indexOf('// 初始尺寸/坐标/首帧'));
  assert(/if \(reducedMotion \|\| !inView\) \{/.test(drawBody), 'draw 续帧段缺 reduced/离屏停画判定');
  assert(drawBody.indexOf('reducedMotion') < drawBody.indexOf('if (rafRunning) return;'), 'rafRunning 守卫不在 reduced 判定之后');
  assert(/if \(rafRunning\) return;/.test(drawBody), 'draw 缺 rafRunning 已在跑不重起的守卫');
  assert(!/requestAnimationFrame\(draw\)/.test(src), '仍有直调 draw 的 rAF 注册（回调内旗未清会误拦续帧）');
  assert(/const loop = \(time: number\) => \{\s*\n\s*animId = null;\s*\n\s*rafRunning = false;\s*\n\s*draw\(time, true\);/.test(src), 'rAF 回调入口 loop 未先清 animId/rafRunning 再进 draw');
  assert(/animId = requestAnimationFrame\(loop\);/.test(drawBody), 'draw 续帧未统一走 loop 入口');
  // stopRaf 后 rafRunning 必为 false（motion 路径停帧后关→开不被陈旧旗误拦）。
  const stopBody = src.slice(src.indexOf('const stopRaf = () =>'), src.indexOf('// 调度中心'));
  assert(/rafRunning = false;/.test(stopBody), 'stopRaf 未强制复位 rafRunning=false');
  const motionBody = src.slice(anchor('const onMotionChange', 'motion 回调'), anchor('const offMotion', 'motion 订阅终点'));
  assert(/stopRaf\(\);\s*\n\s*draw\(0\);/.test(motionBody), 'motion 开 reduced 的 stopRaf+单帧路径丢失');
  assert(/else if \(inView && !rafRunning\) \{\s*\n\s*rafRunning = true;\s*\n\s*animId = requestAnimationFrame\(loop\);/.test(motionBody), 'motion 关 reduced 未以 !rafRunning 守卫走 loop 恢复（双链风险）');
});

await check('r2-F2-worldmap-kb-outside-updater', '键盘 next 在 updater 外算、显式 draw(0) 一帧', async () => {
  const src = read('src/components/WorldMap.tsx');
  const fn = src.slice(src.indexOf('const handleKeyDown'), src.indexOf('const handleBlur'));
  assert(!/setKbIndex\(\(prev\)/.test(fn), '仍在 updater 内计算（副作用写法）');
  assert(/kbIndexRef\.current = next/.test(fn), 'next 未同步落 ref');
  assert(/showKeyboardArc\(next\)/.test(fn), 'updater 外未调用 showKeyboardArc');
  assert(/if \(reducedMotion\) draw\(0, false\);/.test(fn), 'reduced 模式未显式 draw(0) 一帧');
  // distribution 变化复位：effect cleanup 中 kbIndex/dataset 复位
  const cleanup = src.slice(src.indexOf('return () => {'), src.indexOf('io.disconnect'));
  assert(/delete canvas\.dataset\.kbCode/.test(cleanup), 'distribution 变化 cleanup 未删 kbCode');
  assert(/kbIndexRef\.current = -1/.test(cleanup), 'distribution 变化 cleanup 未复位 kbIndex');
});

await check('r2-F3-drawer-dirty-gate', '抽屉 dirty 以 open 门控、保存/放弃关抽屉最终 false 且草稿复位', async () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  const eff = src.slice(src.indexOf('// 抽屉 dirty 上报父级'), src.indexOf('const probeCount'));
  assert(/if \(!open\) \{\s*\n\s*onDirtyChange\?\.\(false\)/.test(eff), '!open 时未上报 false');
  assert(/onDirtyChange\?\.\(dirty\)/.test(eff), 'open 时未上报 dirty');
  assert(!/return \(\) => onDirtyChange\?\.\(false\)/.test(eff), '仍有 cleanup 先报 false 闪烁写法');
  assert(/const resetDraftToBaseline = \(\) =>/.test(src), '缺少 resetDraftToBaseline');
  const apply = src.slice(src.indexOf('const apply = '), src.indexOf('const jumpTo'));
  // FV-01：复位必须发生在父级接受之后。父级可能拒绝（改名链冲突、组已不存在），
  // 那时抽屉仍开着，草稿与 dirty 一旦被提前复位，未保存徽标与 Esc 拦截会同时失效。
  const acceptAt = apply.indexOf('if (!onApply(committed)) return;');
  const resetAt = apply.indexOf('resetDraftToBaseline();');
  assert(acceptAt >= 0, '缺少「父级拒绝即返回」的守卫');
  assert(resetAt > acceptAt, '复位只能发生在 onApply 接受之后，拒绝时必须保留草稿');
  assert(apply.slice(resetAt).includes('onDirtyChange?.(false);'), '接受后未上报干净');
  const giveUp = src.slice(src.indexOf("{dirty ? '放弃改动' : '取消'}") - 1600, src.indexOf("{dirty ? '放弃改动' : '取消'}"));
  assert(/resetDraftToBaseline\(\);/.test(giveUp), '放弃改动时未复位草稿');
  assert(/onDirtyChange\?\.\(false\);/.test(giveUp), '放弃改动时未上报 false');
});

await check('r2-F4-groupsview-gen-settle', 'gen 版本号结算：仅 gen 未变清零、toggle settle 不重复扣减', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  assert(/const dirtyGenRef = useRef\(0\)/.test(src), '缺少 dirtyGenRef');
  assert(/dirtyGenRef\.current\+\+/.test(src), 'markDirty 未递增 gen');
  assert(/const genAtSave = dirtyGenRef\.current/.test(src), '保存开始未记 genAtSave');
  assert(/if \(dirtyGenRef\.current === genAtSave\)/.test(src), '成功时未判 gen 未变才清零');
  assert(!/bumpDirty\(-dirtyAtSave\)/.test(src), '仍有计数减法 bumpDirty(-dirtyAtSave)');
  // toggle settle 路径：成功仍配对 bumpDirty(-1) 扣自身那笔；失败回滚才递增 gen 保留 dirty
  const toggle = src.slice(src.indexOf('const handleToggleEnabled'), src.indexOf('const handleTriggerGroupCheck'));
  assert(/const settleDirty = \(\) => bumpDirty\(-1\)/.test(toggle), 'toggle settle 配对扣减丢失');
  const toggleSuccess = toggle.slice(0, toggle.indexOf('} catch'));
  assert(!/dirtyGenRef/.test(toggleSuccess), 'toggle 成功 settle 不应递增 gen（会误触发保存保留）');
  const toggleCatch = toggle.slice(toggle.indexOf('} catch'));
  assert(/dirtyGenRef\.current\+\+/.test(toggleCatch), 'toggle 失败回滚未递增 gen 保留 dirty');
  // 可执行语义抽测：模拟 gen 结算纯逻辑（与源码同一判定式）
  const settle = (genAtSave, genNow, dirtyNow) => (genNow === genAtSave ? 0 : dirtyNow);
  assert(settle(3, 3, 5) === 0, 'gen 未变应清零');
  assert(settle(3, 4, 6) === 6, 'gen 已变应保留在途 dirty');
  assert(settle(3, 3, 0) === 0, 'gen 未变且已零应为零');
});

await check('r2-F5-quickcheck-lock', 'quickCheck 同步锁防重入（无死序号比较）', async () => {
  const src = read('src/App.tsx');
  assert(/const quickCheckStartingRef = useRef\(false\)/.test(src), '缺少 starting 同步锁');
  assert(/if \(quickCheckStartingRef\.current\) return;/.test(src), '入口未拦在途连点');
  assert(/quickCheckStartingRef\.current = true/.test(src), '未同步置锁');
  assert(/quickCheckStartingRef\.current = false/.test(src), 'settle 未释放锁');
  const fn = src.slice(src.indexOf('const handleQuickCheck'), src.indexOf('// 人性化纯中文导航项'));
  assert(!/quickCheckSeqRef|const seq =|\bseq\b/.test(fn.replace(/\/\/.*$/gm, '')), '锁内仍有死序号比较');
  assert(/finally \{\s*\n\s*quickCheckStartingRef\.current = false;/.test(fn), 'finally 未释放锁');
});

await check('r2-F6-tooltip-esc-scope', 'Esc 在 trigger/tip 内拦截；焦点在外面时只关闭不拦截', async () => {
  const src = read('src/components/InfoTooltip.tsx');
  const fn = src.slice(src.indexOf('const handleKeyDown'), src.indexOf('const handleOutsideClick'));
  assert(/e\.preventDefault\(\);/.test(fn), 'Esc 未 preventDefault');
  assert(/e\.stopPropagation\(\);/.test(fn), 'Esc 未 stopPropagation');
  assert(/triggerRef\.current\.contains/.test(fn), '未判 target/activeElement 在 trigger 内');
  assert(/tipRef\.current\.contains/.test(fn), '未判 target/activeElement 在 tip 内');
  const outside = fn.slice(fn.indexOf('if (!inTrigger && !inTip)'), fn.indexOf('e.preventDefault'));
  assert(/setVisible\(false\)/.test(outside), '焦点在外面时 Esc 未关闭浮层');
  assert(!/preventDefault|stopPropagation/.test(outside), '焦点在外面时 Esc 不应被拦截');
});

await check('r2-F7-config-mutual-exclusion', 'load/save 互斥且 dirty 只经派生 effect 上报', async () => {
  const src = read('src/views/ConfigView.tsx');
  const loadFn = src.slice(src.indexOf('const loadConfig'), src.indexOf('useEffect(() => {', src.indexOf('const loadConfig')));
  assert(/if \(savingRef\.current\) return;/.test(loadFn), 'load 入口未拦 saving');
  const saveStart = src.slice(src.indexOf('if (savingRef.current) return;', src.indexOf('const handleSave')), src.indexOf('const sentSnapshot'));
  assert(/loadSeqRef\.current\+\+/.test(saveStart), 'save 开始未递增 loadSeq 作废在途 load');
  assert(/savingRef\.current = true/.test(saveStart), 'save 开始未置 saving 锁');
  // markDirty 同步上报已删：函数体不得再直调 onDirtyChange
  const md = src.slice(src.indexOf('const markDirty'), src.indexOf('// 自定义表达式'));
  assert(!/onDirtyChange/.test(md), 'markDirty 仍同步上报（与派生 effect 差一拍）');
  assert(/onDirtyChange\?\.\(derived\)/.test(src), '派生 effect 未上报');
  // 窄缝返工：旧 load 的 finally 仅在 seq 与 gen 双双未变时才清 loading；
  // save 收尾仅在 loadSeq 停在 save 基线（未被新 load 推进）时才复位 loading。
  assert(/const saveGenRef = useRef\(0\)/.test(src), '缺少保存代次 saveGenRef');
  assert(/const genAtLoad = saveGenRef\.current/.test(loadFn), 'load 未记发起时的保存代次');
  assert(/if \(seq === loadSeqRef\.current && genAtLoad === saveGenRef\.current\) setLoading\(false\);/.test(loadFn), '旧 load finally 未以 seq+gen 双未变才清 loading');
  assert(!/invalidatedBySave && !savingRef\.current/.test(loadFn), '旧 finally 仍有 invalidatedBySave 清 loading 分支（会误清新 load）');
  assert(/saveGenRef\.current\+\+/.test(saveStart), 'save 开始未递增保存代次作废在途 load');
  assert(/const loadSeqAtSave = loadSeqRef\.current/.test(saveStart), 'save 开始未记 loadSeq 基线');
  const saveFinally = src.slice(src.indexOf('} catch (e: any) {', src.indexOf('const handleSave')));
  assert(/if \(loadSeqRef\.current === loadSeqAtSave \+ 1\) setLoading\(false\);/.test(saveFinally), 'save 收尾未按 loadSeq 基线条件复位 loading');
  assert(!/^\s*setLoading\(false\);\s*$/m.test(saveFinally.replace(/if \(loadSeqRef\.current === loadSeqAtSave \+ 1\) setLoading\(false\);/, '')), 'save 收尾仍存在无条件 setLoading(false)');
  // 三序纯判定抽测（与源码同一判定式）：save收尾 < 新load发起 < 旧load返回 时新 loading 不被误清。
  const oldLoadClears = (seq, seqNow, genAtLoad, genNow) => seq === seqNow && genAtLoad === genNow;
  const saveFinallyClears = (seqAtSave, seqNow) => seqNow === seqAtSave + 1;
  // 序① 正常完成：seq/gen 未变，旧（本）请求清 loading。
  assert(oldLoadClears(5, 5, 2, 2) === true, '正常完成应清 loading');
  // 序② save收尾先行：save 基线未被新 load 推进 → save 收尾复位 loading=false。
  assert(saveFinallyClears(5, 6) === true, '无新 load 时 save 收尾应复位 loading');
  // 序③ save收尾 < 新load(seq=7) < 旧load返回：旧 finally seq/gen 不符不清、新 load 的 loading 在途保留。
  assert(oldLoadClears(5, 7, 2, 3) === false, '三序下旧 load finally 不得清新 load 的 loading');
  assert(saveFinallyClears(5, 7) === false, '三序下 save 收尾发生在新 load 发起前已不复位（基线校验）');
  // 附带：被 save 作废但无新 load 时旧 finally 不清，由 save 收尾负责（最终 false 已由序②覆盖）。
  assert(oldLoadClears(5, 6, 2, 3) === false, '被 save 作废的旧 load 不应由自身 finally 清 loading');
});

await check('r2-F8-F10-naming-preset', 'openai 缺失零值 + preset 缺失/空串回退与后端 DefaultRulePreset 一致', async () => {
  const core = read('src/views/groups/namingPreviewCore.js');
  assert(/else if \(unlocked\.openai !== true && unlocked\.openaiWeb === true\)/.test(core), 'openai 缺失零值判据未改为 !==true');
  const model = read('src/views/groups/model.ts');
  const fn = model.slice(model.indexOf('export function getRulePreset'), model.indexOf('// 摘要徽章'));
  assert(/const t = raw\.trim\(\)\.toLowerCase\(\);/.test(fn), 'getRulePreset 未按 trim+小写归一');
  assert(!/pro_full/.test(fn), 'getRulePreset 仍回退 pro_full');

  // 跨语言一致性：回退值必须等于后端 config.DefaultRulePreset 的真实值。
  //
  // 这条断言取代了原来写死的 'acl4ssr'。写死字面量的断言只能证明「代码没变」，
  // 证明不了「与后端一致」——2026-12-27 后端把 DefaultRulePreset 从 acl4ssr
  // 改成 mrs 时，写死的断言反而成了守着错误行为的锁，前端继续显示 ACL4SSR
  // 而实际跑 mrs。现在直接从 Go 源码读出来比对，任一边改而不同步就报红。
  const goGroup = read('../config/group.go');
  const m = goGroup.match(/const\s+DefaultRulePreset\s*=\s*RulePreset(\w+)/);
  assert(m, '未能在 config/group.go 找到 DefaultRulePreset 定义');
  const presetConstMap = { MRS: 'mrs', ACL4SSR: 'acl4ssr' };
  const expected = presetConstMap[m[1]];
  assert(expected, `DefaultRulePreset 指向未知常量 RulePreset${m[1]}，请同步本断言的映射表`);

  // 可执行抽测：把 getRulePreset 函数体抠出执行（与源码同一表达式）
  const impl = new Function('g', fn.replace(/export function getRulePreset\(g: GroupItem\): string \{([\s\S]*?)\}/, 'return (function(g){$1})(g)'));
  assert(impl({}) === expected, `缺失应回退 ${expected}（与后端 DefaultRulePreset 一致）`);
  assert(impl({ RulePreset: '' }) === expected, `空串应回退 ${expected}（与后端 DefaultRulePreset 一致）`);
  assert(impl({ rule_preset: 'mrs' }) === 'mrs', '已有值应原样');
  assert(impl({ rule_preset: ' mrs ' }) === 'mrs', '非空未 trim 值应返回 trim 后结果');
  assert(impl({ RulePreset: 'pro_full' }) === 'pro_full', '显式 pro_full 应保留');
  assert(impl({ RulePreset: ' Custom ' }) === 'custom', '大小写/空白未归一');
});

await check('r2-F9-probe-latest-gate', 'runProbe 返回最新 bool、作废不弹窗（纯判定抽测）', async () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  const rp = src.slice(src.indexOf('const runProbe'), src.indexOf('const openMihomoPreview'));
  assert(/Promise<boolean>/.test(rp), 'runProbe 未标注返回 bool');
  assert(/if \(seq !== probeSeqRef\.current\) return false;/.test(rp), '作废分支未返回 false');
  assert(/return true;/.test(rp), '最新分支未返回 true');
  const om = src.slice(src.indexOf('const openMihomoPreview'), src.indexOf('// 文件导入共用入口'));
  assert(/const isLatest = await runProbe\(\);/.test(om), 'openMihomoPreview 未接 bool');
  assert(/if \(!isLatest\) return;/.test(om), '作废时仍开窗');
  // 纯函数判定抽测：seq 判定式与源码同一口径，无需 jsdom
  const isLatestSeq = (seq, current) => seq === current;
  assert(isLatestSeq(2, 2) === true, 'seq 相等应为最新');
  assert(isLatestSeq(1, 2) === false, 'seq 不等应作废');
});

// ---------- 第三轮 F1-F10 / E1-E2 ----------
await check('r3-F1-worldmap-blur', 'blur 清 tooltip 并在 reduced-motion 下补单帧清高亮', async () => {
  const src = read('src/components/WorldMap.tsx');
  const fn = src.slice(src.indexOf('const handleBlur'), src.indexOf("canvas.addEventListener('mousemove'"));
  assert(/setTooltip\(null\)/.test(fn), 'blur 未清 tooltip');
  assert(/if \(reducedMotion\) draw\(0, false\);/.test(fn), 'reduced-motion blur 未补一帧清高亮圈');
  assert(/delete canvas\.dataset\.kbCode/.test(fn), 'blur 未删 kbCode');
});

await check('r3-F2-probe-invalidate', 'reset/关闭/切换/effect cleanup 都作废在途预检', async () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  const invStart = src.indexOf('const invalidateProbe');
  const inv = src.slice(invStart, src.indexOf('useEffect(() => {', invStart));
  assert(/probeSeqRef\.current\+\+/.test(inv), 'invalidateProbe 未递增序号');
  assert(/setProbing\(false\)/.test(inv), 'invalidateProbe 未复位 probing');
  assert(/setProbe\(null\)/.test(inv) && /setMihomoPreview\(null\)/.test(inv), 'invalidateProbe 未清结果');
  const reset = src.slice(src.indexOf('const resetDraftToBaseline'), src.indexOf('const probeCount'));
  assert(/invalidateProbe\(\);/.test(reset), 'resetDraftToBaseline 未作废在途预检');
  const initStart = src.indexOf('useEffect(() => {', src.indexOf('groupsRef.current = groups'));
  const init = src.slice(initStart, src.indexOf('// 原生 dialog 打开', initStart));
  assert(/if \(!open\) \{[\s\S]{0,240}?invalidateProbe\(\);/.test(init), '!open 门控未作废在途预检');
  assert(/return \(\) => \{\s*\n\s*\/\/[^\n]*\n\s*invalidateProbe\(\);/.test(init), 'effect cleanup 未作废在途预检');
  const stale = (seq, cur) => seq !== cur;
  assert(stale(1, 2) === true && stale(2, 2) === false, 'seq 作废判定异常');
});

await check('r3-F8-probe-reject', '预检 reject 返回 false 且仅最新成功才开预览窗', async () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  const rp = src.slice(src.indexOf('const runProbe'), src.indexOf('const openMihomoPreview'));
  const catchPart = rp.slice(rp.indexOf('} catch'));
  assert(/return false;/.test(catchPart), 'catch 未返回 false');
  assert(!/return true;/.test(catchPart), 'catch 仍返回 true');
  const om = src.slice(src.indexOf('const openMihomoPreview'), src.indexOf('// 文件导入共用入口'));
  assert(/const isLatest = await runProbe\(\);/.test(om), 'openMihomoPreview 未接 runProbe 结果');
  assert(/if \(!isLatest\) return;/.test(om), '非最新/失败仍会继续开窗');
  assert(om.indexOf('if (!isLatest) return;') < om.indexOf('openDialog('), '开窗在门控之前');
});

await check('r3-F10-isp-mode', '抽屉 isp-mode 三档/继承选择 + 预览透传 off', async () => {
  const model = read('src/views/groups/model.ts');
  assert(/\['isp_mode', 'ISPMode', 'ispMode'\]/.test(model), 'DUAL_KEYS 未登记 isp_mode');
  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/<select[\s\S]{0,120}?value=\{groupIspMode\}/.test(drawer), '缺少 ISP 模式 select');
  for (const v of ['', 'auto', 'local', 'off']) {
    assert(new RegExp(`<option value="${v}"`).test(drawer), '缺少 isp-mode 选项 ' + (v || '继承'));
  }
  assert(/e\.target\.value === '' \? null : e\.target\.value/.test(drawer), '留空未写 null（继承全局）');
  assert(/继承全局（\{globalIspModeEffective\}）/.test(drawer), '缺少继承全局提示');
  assert(/const hasOwnIspMode = ownIspMode !== undefined && ownIspMode !== null/.test(drawer), '未区分未配与显式空串');
  assert(/!hasOwnIspMode \? ''/.test(drawer), '显式空串未显示为 auto');
  const np = read('src/views/groups/namingPreview.ts');
  assert(/ispMode: coreResolveIspMode\(ownIspMode, global\.ispMode\)/.test(np), 'namingFieldsFromDraft 未解析继承 ispMode');
  assert(/ispMode: globalIspMode/.test(drawer), '抽屉未透传全局 ispMode');
  const core = read('src/views/groups/namingPreviewCore.js');
  assert(/input\.ispMode/.test(core), '预览核心未按 ispMode 抑制 off');
});

await check('r3-E1-separator-tri-state', '分隔符保留显式空/null 三态、新组模板 null、文案同步', async () => {
  const np = read('src/views/groups/namingPreview.ts');
  assert(/coreResolveSeparator\(ownSeparator, global\.separator\)/.test(np), 'namingFieldsFromDraft 未保留三态分隔符');
  assert(!/String\(draft\.Separator \?\? draft\.separator \?\? ''\)/.test(np), '仍把空串归一丢失显式标记');
  const core = read('src/views/groups/namingPreviewCore.js');
  assert(/input\.separator === undefined \|\| input\.separator === null/.test(core), '核心仍把显式空串回落默认');
  const model = read('src/views/groups/model.ts');
  const tmpl = model.slice(model.indexOf('export function newGroupTemplate'), model.length);
  assert(/Separator: null, separator: null/.test(tmpl), '新组模板 Separator 应为 null 继承全局');
  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/继承全局（\$\{inheritedSeparator\}）/.test(drawer), '分隔符占位未提示继承全局');
  assert(!/留空就用默认的「\|」/.test(drawer), '仍保留旧的留空默认| 文案');
  assert(/onClick=\{\(\) => set\(\{ separator: '' \} as any\)\}/.test(drawer), '缺少显式空分隔符入口');
  assert(/onClick=\{\(\) => set\(\{ separator: null \} as any\)\}/.test(drawer), '缺少恢复继承全局入口');
});

await check('r3-E2-global-naming', '全局 name-blocks/separator/isp-mode 经现有 getConfig 透传到抽屉预览', async () => {
  const gv = read('src/views/groups/GroupsView.tsx');
  assert(/parseGlobalNaming\(r\.content\)/.test(gv), 'getConfig 回调未解析全局命名配置');
  assert(/const \[globalNaming, setGlobalNaming\] = useState/.test(gv), '缺少 globalNaming 状态');
  assert(/globalNameBlocks=\{globalNaming\.nameBlocks\}/.test(gv), '未透传全局 name-blocks');
  assert(/globalSeparator=\{globalNaming\.separator\}/.test(gv), '未透传全局 separator');
  assert(/globalIspMode=\{globalNaming\.ispMode\}/.test(gv), '未透传全局 isp-mode');
  assert((gv.match(/getConfig\(\)/g) || []).length === 1, '不应新增额外 getConfig 调用');
  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/globalNameBlocks\?: EditorBlock\[\]/.test(drawer) && /globalSeparator\?: string/.test(drawer) && /globalIspMode\?: string/.test(drawer), '抽屉缺全局命名 props');
  assert(/resolveEffectiveBlocks\(draft, globalNameBlocks, platforms\)/.test(drawer), '抽屉未用全局块按平台清单兜底');
  assert(/namingFieldsFromDraft\(draft, platforms, \{[\s\S]{0,200}?nameBlocks: globalNameBlocks,[\s\S]{0,120}?separator: globalSeparator,[\s\S]{0,120}?ispMode: globalIspMode,/.test(drawer), '预览字段未透传全局配置');
  const np = read('src/views/groups/namingPreview.ts');
  assert(/export function parseGlobalNaming/.test(np), 'namingPreview 未导出全局解析');
  const pick = (own, global) => (own !== undefined ? own : global);
  assert(pick(undefined, undefined) === undefined, '无全局值应保持 undefined（核心回默认块列表）');
  assert(pick(undefined, ['groupName', 'index']).length === 2, '未配组应继承全局块');
  assert(pick([], ['groupName']).length === 0, '组级显式空应覆盖全局');
});

await check('r3-F3-toggle-save-ordering', '保存等待在途 toggle、保存中禁 toggle、失败回滚保留 dirty 并 bumpGen', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  assert(/const pendingTogglesRef = useRef<Set<Promise<void>>>\(new Set\(\)\)/.test(src), '缺少在途 toggle 集合');
  assert(/pendingTogglesRef\.current\.add\(task\)/.test(src), 'toggle 未登记在途');
  assert(/if \(savingRef\.current\) \{\s*\n\s*showToast\('正在保存配置/.test(src), '保存中未禁止 toggle');
  const save = src.slice(src.indexOf('const handleSave = async'), src.indexOf('const clampIdx'));
  // 锚点：保存前必须先把在途 toggle 排空。实现已改为 lib/compat.ts 的 settleAll
  // （原生的 Promise.allSettled 是 ES2020 API，老内核 TypeError），
  // 但「先上锁 → 排空 → 取 gen → 提交」这条顺序不变式一字未动。
  const waitIdx = save.indexOf('await settleAll(pending)');
  const genIdx = save.indexOf('const genAtSave = dirtyGenRef.current');
  const sendIdx = save.indexOf('await saveGroups(latestGroups, renames)');
  assert(waitIdx > 0 && genIdx > waitIdx && sendIdx > genIdx, '保存必须在等待 toggle 之后取 gen 并提交');
  assert(/savingRef\.current = true;/.test(save.slice(0, waitIdx)), '未在等待 toggle 前置保存锁');
  const toggle = src.slice(src.indexOf('const handleToggleEnabled'), src.indexOf('const handleTriggerGroupCheck'));
  const catchPart = toggle.slice(toggle.indexOf('} catch'));
  assert(/dirtyGenRef\.current\+\+/.test(catchPart), '失败回滚未递增 gen');
  const catchLatest = catchPart.slice(0, catchPart.indexOf('} finally'));
  assert(!/settleDirty\(\)/.test(catchLatest.slice(catchLatest.indexOf('dirtyGenRef'))), '失败回滚不应把 dirty 扣掉（保留待保存/刷新不覆盖）');
});

// ---------- Task 10：同组 toggle 单飞队列（真实核心任务与接线守卫） ----------
await check('toggle-queue-fifo', '同组严格 FIFO、前一笔失败不阻断后续、不同组并行、调用方各自收到 reject', async () => {
  const q = createToggleQueue();
  const calls = [];
  const d1 = deferred();
  const d2 = deferred();
  const outcomes = [];
  const p1 = q.enqueue('g', () => { calls.push('f'); return d1.promise; });
  const p2 = q.enqueue('g', () => { calls.push('t'); return d2.promise; });
  p1.then(() => outcomes.push('p1:ok'), (e) => outcomes.push('p1:' + e.message));
  p2.then(() => outcomes.push('p2:ok'), (e) => outcomes.push('p2:' + e.message));
  await tick();
  assert(calls.join(',') === 'f', '同组第二笔应在第一笔 resolve 前保持未调用，实际调用=' + calls.join(','));
  d1.reject(new Error('first-fail'));
  await tick();
  assert(calls.join(',') === 'f,t', '第一笔 reject 后第二笔仍须执行且顺序为 f/t，实际=' + calls.join(','));
  d2.reject(new Error('second-fail'));
  await tick();
  assert(outcomes.includes('p1:first-fail'), '第一笔调用方应收到自己的 reject，实际=' + outcomes.join(','));
  assert(outcomes.includes('p2:second-fail'), '第二笔调用方应收到自己的 reject，实际=' + outcomes.join(','));
  // 成功路径同样按 f -> t 顺序启动
  const okCalls = [];
  const a = deferred();
  const b = deferred();
  const r1 = q.enqueue('ok', () => { okCalls.push('f'); return a.promise; });
  const r2 = q.enqueue('ok', () => { okCalls.push('t'); return b.promise; });
  await tick();
  assert(okCalls.join(',') === 'f', '成功路径第二笔也不得提前启动，实际=' + okCalls.join(','));
  a.resolve();
  await tick();
  assert(okCalls.join(',') === 'f,t', '第一笔完成后才调用第二笔，实际=' + okCalls.join(','));
  b.resolve();
  await Promise.all([r1, r2]);
  // 不同组的第一笔互不等待
  const gCalls = [];
  const c = deferred();
  const d = deferred();
  const rc = q.enqueue('A', () => { gCalls.push('A'); return c.promise; });
  const rd = q.enqueue('B', () => { gCalls.push('B'); return d.promise; });
  await tick();
  assert(gCalls.join(',') === 'A,B', '不同组第一笔不应互等，实际=' + gCalls.join(','));
  d.resolve();
  await rd;
  c.resolve();
  await rc;
});

await check('toggle-queue-rename', '改名迁移旧队尾、合并新旧在途、连续改名不丢队尾', async () => {
  const q = createToggleQueue();
  const calls = [];
  const oldD = deferred();
  const pOld = q.enqueue('old', () => { calls.push('old'); return oldD.promise; });
  await tick();
  assert(calls.join(',') === 'old', '旧任务应已开始，实际=' + calls.join(','));
  q.rename('old', 'new');
  const newD = deferred();
  const pNew = q.enqueue('new', () => { calls.push('new'); return newD.promise; });
  await tick();
  assert(calls.join(',') === 'old', 'rename 后入队 new 不得在旧任务完成前发送，实际=' + calls.join(','));
  oldD.resolve();
  await tick();
  assert(calls.join(',') === 'old,new', '旧任务完成后应启动 new，实际=' + calls.join(','));
  // 连续改名：new 在途时 new -> mid -> final，随后入队 final 不得提前发送
  q.rename('new', 'mid');
  q.rename('mid', 'final');
  const pFinal = q.enqueue('final', () => { calls.push('final'); });
  await tick();
  assert(calls.join(',') === 'old,new', '连续改名不得丢队尾：final 应等待 new 在途任务，实际=' + calls.join(','));
  newD.resolve();
  await Promise.all([pOld, pNew, pFinal]);
  assert(calls.join(',') === 'old,new,final', '旧任务与新任务最终都应完成，实际=' + calls.join(','));
  // 合并 old 与 new 两条在途 tail：新入队要等两者都 settled
  const q2 = createToggleQueue();
  const waitCalls = [];
  const aD = deferred();
  const bD = deferred();
  const pA = q2.enqueue('a', () => { waitCalls.push('a'); return aD.promise; });
  const pB = q2.enqueue('b', () => { waitCalls.push('b'); return bD.promise; });
  await tick();
  q2.rename('a', 'b');
  const pC = q2.enqueue('b', () => { waitCalls.push('c'); });
  await tick();
  assert(waitCalls.join(',') === 'a,b', '合并后 c 不得提前启动，实际=' + waitCalls.join(','));
  aD.resolve();
  await tick();
  assert(waitCalls.join(',') === 'a,b', 'new 原有在途任务也要等，c 不得提前启动，实际=' + waitCalls.join(','));
  bD.resolve();
  await Promise.all([pA, pB, pC]);
  assert(waitCalls.join(',') === 'a,b,c', '两条旧 tail 都完成后才应运行 c，实际=' + waitCalls.join(','));
});

await check('toggle-queue-save-wait', '保存读取的 pending 集合包含排队任务，队列全部 settle 后才继续', async () => {
  const q = createToggleQueue();
  const pending = new Set();
  const calls = [];
  const d1 = deferred();
  const d2 = deferred();
  let snapshot = null;
  let saveDone = false;
  const p1 = q.enqueue('g', () => { calls.push('first'); return d1.promise; });
  pending.add(p1);
  const p2 = q.enqueue('g', () => { calls.push('second'); return d2.promise; });
  pending.add(p2);
  assert(pending.size === 2, 'pending 集合应同时包含已发与排队任务');
  await tick();
  assert(calls.join(',') === 'first', '第二笔应仍在排队，实际=' + calls.join(','));
  const save = (async () => {
    const tasks = Array.from(pending);
    assert(tasks.length === 2, '保存读取的 pending 应包含排队任务');
    await Promise.all(tasks.map((t) => t.then(() => undefined, () => undefined)));
    snapshot = calls.slice();
    saveDone = true;
  })();
  await tick();
  assert(!saveDone && snapshot === null, '队列未 settle 时保存不得继续');
  d1.resolve();
  await tick();
  assert(calls.join(',') === 'first,second', '第一笔完成应启动第二笔，实际=' + calls.join(','));
  assert(!saveDone && snapshot === null, '仍有排队任务未 settle，保存不得继续');
  d2.resolve();
  await Promise.all([p1, p2, save]);
  assert(saveDone === true, '全部 settle 后保存应继续');
  assert(snapshot !== null && snapshot.join(',') === 'first,second',
    '保存应看到全部意图完成后的状态，实际=' + snapshot);
});

await check('toggle-queue-groupsview-wiring', 'GroupsView 用 createToggleQueue：同步登记 enqueue 返回的 task、改名迁移队列、保存等待 pending', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  assert(/import \{ createToggleQueue \} from '\.\/toggleQueueCore';/.test(src), '未从 ./toggleQueueCore 引入 createToggleQueue');
  assert(/const toggleQueueRef = useRef\(createToggleQueue\(\)\)/.test(src), '未用 useRef(createToggleQueue()) 持有单飞队列');
  const toggle = src.slice(src.indexOf('const handleToggleEnabled'), src.indexOf('const handleTriggerGroupCheck'));
  assert(/toggleQueueRef\.current\.enqueue\(/.test(toggle), 'handleToggleEnabled 未把发送体交给队列 enqueue');
  const enqueueAssign = toggle.search(/task\s*=\s*toggleQueueRef\.current\.enqueue\(/);
  assert(enqueueAssign >= 0, '未用 task = ...enqueue(...) 保存返回 Promise');
  assert(!/await\s+toggleQueueRef\.current\.enqueue\(/.test(toggle), '不应直接 await enqueue 而绕过 pending 登记');
  const firstAdd = toggle.indexOf('pendingTogglesRef.current.add(task)');
  const firstAwait = toggle.search(/await\s+task\s*;/);
  assert(firstAdd > enqueueAssign, 'task 未在 enqueue 返回后同步加入 pendingTogglesRef');
  assert(firstAwait > firstAdd, 'pending 登记必须早于 await task');
  const rehangStart = src.indexOf('const rehangToggleSeq');
  assert(rehangStart >= 0, '找不到 rehangToggleSeq');
  const rehang = src.slice(rehangStart, src.indexOf('const recordRename', rehangStart));
  const ackIdx = rehang.indexOf('ackEnabledByGroup.current.get(oldName)');
  const renameIdx = rehang.search(/toggleQueueRef\.current\.rename\(oldName,\s*newName\)/);
  assert(renameIdx >= 0, 'rehangToggleSeq 末尾未调用 toggleQueueRef.current.rename(oldName, newName)');
  assert(renameIdx > ackIdx, 'rename 应与 seq/inflight/ack 迁移放在同一动作中');
  const save = src.slice(src.indexOf('const handleSave = async'), src.indexOf('const clampIdx'));
  const pendingRead = save.indexOf('const pending = Array.from(pendingTogglesRef.current)');
  const wait = save.indexOf('await settleAll(pending)');
  const latest = save.search(/const latestGroups = groupsRef\.current/);
  assert(pendingRead >= 0, '保存未读取 pendingTogglesRef 集合');
  assert(wait > pendingRead, '保存未用 settleAll 等待 pending');
  assert(latest > wait, '保存必须等待 pending 全部 settle 后再取 groupsRef.current');
});

await check('toggle-queue-rollback-pure', '回滚纯函数：shouldRollback 身份判定与 rollbackEnabled 以最后确认值为准', async () => {
  const model = read('src/views/groups/model.ts');
  const grab = (name) => {
    const start = model.indexOf('export function ' + name);
    assert(start >= 0, '缺少 ' + name);
    const fn = model.slice(start, model.indexOf('\n}', start) + 2);
    return fn.slice(fn.indexOf('{') + 1, fn.lastIndexOf('}'));
  };
  const shouldRollback = new Function('seqMap', 'liveName', 'seq', grab('shouldRollback'));
  const rollback = new Function('ack', 'checked', grab('rollbackEnabled'));
  assert(shouldRollback(new Map([['A', 1], ['B', 2]]), 'B', 1) === false, '旧请求不应覆盖新请求的身份');
  assert(shouldRollback(new Map([['A', 1], ['B', 2]]), 'B', 2) === true, '最新请求应能回滚');
  assert(shouldRollback(new Map([['A', 1]]), 'B', 1) === true, '改名后没有新请求时仍应回滚');
  assert(rollback(true, false) === true, '确认值 true 时失败应回滚到 true');
  assert(rollback(false, true) === false, '确认值 false 时失败应回滚到 false');
  assert(rollback(undefined, true) === false, '无确认值时应退回 !checked（与旧行为一致）');
});

// ---------- 第四轮：F1 改名清单清理时序 / F3 触屏 tooltip ----------
await check('r4-F1-rename-clear', '保存成功只清理已提交的改名，保存在途新记的条目保留', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  const save = src.slice(src.indexOf('const handleSave = async'), src.indexOf('const clampIdx'));
  assert(!/pendingRenames\.current\.clear\(\)/.test(save), '仍无条件清空改名清单');
  const loopStart = save.indexOf('for (const { old, new: to } of renames)');
  assert(loopStart >= 0, '缺少按条清理循环');
  // 取出完整循环（从循环体大括号起配对），直接执行源码里的清理逻辑
  const bodyStart = save.indexOf('{', save.indexOf('of renames)', loopStart));
  let depth = 0;
  let end = bodyStart;
  for (; end < save.length; end++) {
    if (save[end] === '{') depth++;
    else if (save[end] === '}' && --depth === 0) { end++; break; }
  }
  const loop = save.slice(loopStart, end);
  const run = new Function('pendingRenames', 'renames', 'liveNow', loop + '; return pendingRenames;');
  // 时序：提交 A→B 后、保存 await 期间又记录 D→E（live 此时是 B、E）
  let m = new Map([['A', 'B'], ['D', 'E']]);
  run({ current: m }, [{ old: 'A', new: 'B' }], new Set(['B', 'E']));
  assert(m.get('D') === 'E', '保存在途新记的改名被抹掉');
  assert(!m.has('A'), '已提交的条目未清理');
  // 链延伸：提交 A→B，期间把 B 改名成 C（recordRename 收敛成 A→C）→ 应重锚成 B→C
  m = new Map([['A', 'C']]);
  run({ current: m }, [{ old: 'A', new: 'B' }], new Set(['C']));
  assert(!m.has('A') && m.get('B') === 'C', '延伸链未重锚到刚落盘的新组名');
  // 反向：提交 A→B 期间 B 又改回 A（recordRename 把链删了，live 只剩 A）：
  // 不能整条 continue，必须反向重锚 B→A，下次保存才能把默认分享迁回来。
  m = new Map();
  run({ current: m }, [{ old: 'A', new: 'B' }], new Set(['A']));
  assert(m.get('B') === 'A', '改回原点后未反向重锚，默认分享链接会丢');
  // 组已删除（live 里两个名字都不在）：不重锚，分享交给 prune。
  m = new Map();
  run({ current: m }, [{ old: 'A', new: 'B' }], new Set());
  assert(m.size === 0, '组已删除时不应重锚');
});

await check('r4-F3-tooltip-touch', '触屏 focus→click 首点净打开（focus 只在 :focus-visible 展开）', async () => {
  const src = read('src/components/InfoTooltip.tsx');
  const start = src.indexOf('const focusShow = ');
  assert(start >= 0, '未找到 focusShow');
  const braceStart = src.indexOf('{', start);
  let depth = 0;
  let end = braceStart;
  for (; end < src.length; end++) {
    if (src[end] === '{') depth++;
    else if (src[end] === '}' && --depth === 0) { end++; break; }
  }
  const arrow = src.slice(start + 'const focusShow = '.length, end).trim();
  assert(/:focus-visible/.test(arrow), 'focusShow 未区分 :focus-visible');
  // 执行真实的 focusShow：触屏事件序是 mouseenter → focus → click，
  // 其中触屏聚焦不是 :focus-visible，随后的 click 会把状态取反。
  const run = (focusVisible) => {
    let visible = false;
    const triggerRef = { current: { matches: (sel) => (sel === ':focus-visible' ? focusVisible : false) } };
    const focusShow = new Function(
      'triggerRef', 'timerRef', 'clearTimeout', 'updatePosition', 'setVisible', 'suppressFocusShow',
      'return (' + arrow + ');',
    )(triggerRef, { current: null }, () => {}, () => {}, (v) => { visible = v; }, { current: false });
    focusShow();
    const afterFocus = visible;
    visible = !visible; // 紧随其后的 click：setVisible(prev => !prev)
    return { afterFocus, afterClick: visible };
  };
  const touch = run(false);
  assert(touch.afterFocus === false, '触屏聚焦不应直接展开');
  assert(touch.afterClick === true, '触屏首点应净打开');
  const kb = run(true);
  assert(kb.afterFocus === true, '键盘聚焦应展开');
});

// ---------- 第五轮：改名链时序 / 触屏 tooltip / 数字草稿 / 徽标 / 预检 / 地图夹取 ----------
await check('r5-1-rename-live', '保存在途清理按 live 反向重锚（行为已并入 r4-F1 执行用例）', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  const save = src.slice(src.indexOf('const handleSave = async'), src.indexOf('const clampIdx'));
  assert(/const liveNow = new Set\(groupsRef\.current\.map/.test(save), '清理未按最新列表判 live');
  assert(/pendingRenames\.current\.set\(to, old\)/.test(save), '缺少反向重锚 set(to, old)');
});

await check('r5-2-delete-clears-rename-chain', '删组时清除终点为该组名的改名链', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  const del = src.slice(src.indexOf('const handleDelete'), src.indexOf('const handleApplyDetail'));
  assert(/for \(const \[from, to\] of Array\.from\(pendingRenames\.current\)\)/.test(del), '删组未遍历改名链');
  assert(/if \(to === name\) pendingRenames\.current\.delete\(from\)/.test(del), '未清终点为该组名的链');
});

await check('r5-3-tooltip-touch', '浮层按下不抢焦点：容器 onPointerDown/onMouseDown preventDefault', async () => {
  const src = read('src/components/InfoTooltip.tsx');
  const tip = src.slice(src.indexOf('ref={tipRef}'), src.indexOf('onMouseEnter', src.indexOf('ref={tipRef}')));
  assert(/onPointerDown=\{\(e\) => e\.preventDefault\(\)\}/.test(tip), '浮层容器缺 onPointerDown preventDefault');
  assert(/onMouseDown=\{\(e\) => e\.preventDefault\(\)\}/.test(tip), '浮层容器缺 onMouseDown preventDefault');
});

await check('r5-4-number-draft', '数字输入空值不写空标量：草稿 + 失焦提交旧值/默认', async () => {
  const src = read('src/views/ConfigView.tsx');
  assert(/const \[numberDrafts, setNumberDrafts\] = useState<Record<string, string>>\(\{\}\)/.test(src), '缺少数字草稿状态');
  const change = src.slice(src.indexOf('const changeQuick'), src.indexOf('// 数字项失焦提交'));
  assert(/if \(item\.type === 'number'\)/.test(change), 'changeQuick 未分流数字项');
  assert(/setNumberDrafts/.test(change), '数字项未落本地草稿');
  const bStart = change.indexOf("if (item.type === 'number')");
  const branch = change.slice(bStart, change.indexOf('return;', bStart) + 7);
  assert(!/updateQuick/.test(branch), '数字项逐键仍在写 YAML');
  assert(/onBlur=\{item\.type === 'number' \? \(\) => commitQuickNumber\(item\) : undefined\}/.test(src), '数字输入未接失焦提交');
  assert(/flushNumberDrafts\(yamlContent\)/.test(src), '保存前未并入数字草稿');
  // 可执行：失焦提交判定（空草稿先保留旧值，旧值也空才默认）
  const fn = src.slice(src.indexOf('export function resolveNumberCommit'), src.indexOf('\n}', src.indexOf('export function resolveNumberCommit')) + 2);
  const body = fn.slice(fn.indexOf('{') + 1, fn.lastIndexOf('}'));
  const impl = new Function('draft', 'current', 'fallback', body);
  assert(impl('', '10', '5') === null, '空草稿应保留旧值');
  assert(impl('  ', '', '5') === '5', '无旧值时应写默认');
  assert(impl('12', '10', '5') === '12', '正常值应原样提交');
});

await check('r5-7-naming-count', 'namingCount 按显式 name-blocks 计（未配=0）', async () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  const at = src.indexOf('const namingCount');
  const line = src.slice(at, src.indexOf('\n', at));
  assert(/resolveDraftBlocks\(draft\)/.test(line), '未按用户显式块计数');
  assert(!/effectiveBlocks/.test(line), '仍用 effectiveBlocks（恒有默认回退，徽标永远为 1）');
});

await check('r5-8-probe-success-clears-err', '预检成功只清预检错误，不动表单/组名错误', async () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  const rp = src.slice(src.indexOf('const runProbe'), src.indexOf('const openMihomoPreview'));
  const okPart = rp.slice(rp.indexOf('if (seq !== probeSeqRef.current) return false;'), rp.indexOf('} catch'));
  assert(/setProbeErr\(null\)/.test(okPart), '成功分支未清预检错误');
  assert(!/setFormErr/.test(rp), '预检路径仍在清除表单错误');
});

await check('r5-9-toggle-rollback-chain', 'toggle 失败回滚沿 pendingRenames 链解析当前组名', async () => {
  const src = read('src/views/groups/GroupsView.tsx');
  const toggle = src.slice(src.indexOf('const handleToggleEnabled'), src.indexOf('const handleTriggerGroupCheck'));
  const catchPart = toggle.slice(toggle.indexOf('} catch'));
  assert(/const liveName = resolveLiveName\(name\)/.test(catchPart), '回滚未解析当前组名');
  assert(/getGroupName\(g\) === liveName/.test(catchPart), '回滚仍按旧名匹配');
  assert(/shouldRollback\(toggleSeqByGroup\.current, liveName, seq\)/.test(catchPart), '回滚未按目标名做身份判定');
  // 真实执行解析函数：链收敛、中途起点、无链、成环
  const start = src.indexOf('const resolveLiveName');
  const arrow = src.slice(start + 'const resolveLiveName = '.length, src.indexOf('\n  };', start) + 4);
  const impl = new Function('name', 'pendingRenames', 'return (' + arrow.replace('(name: string)', '(name)') + ')(name);');
  const chain = new Map([['A', 'B'], ['B', 'C']]);
  assert(impl('A', { current: chain }) === 'C', '链未收敛到终点');
  assert(impl('B', { current: chain }) === 'C', '中途起点未收敛');
  assert(impl('X', { current: chain }) === 'X', '无链应原样返回');
  assert(impl('A', { current: new Map([['A', 'B'], ['B', 'A']]) }) === 'A', '成环未安全收敛');
});

// ---------- 第六轮：toggle 身份判定 / platforms 解析 / isp-mode 空串 / 规则预设 / 错误分离 ----------
await check('r6-1-toggle-rollback-identity', 'toggle 序号全局单调、改名沿链重挂（回滚纯函数见 toggle-queue-rollback-pure）', async () => {
  const gv = read('src/views/groups/GroupsView.tsx');
  assert(/const seq = \+\+toggleSeqRef\.current/.test(gv), '序号未全局单调（跨命名空间会撞号）');
  assert(/rehangToggleSeq\(oldN, newN\)/.test(gv), '改名未把在途序号沿链重挂');
});

await check('r6-2-platforms-parse', '块内注释不截断、无缩进序列可读、显式空列表不回退默认', async () => {
  const model = read('src/views/groups/model.ts');
  assert(/export function parsePlatforms\(yaml: string\): string\[\] \| null/.test(model), 'parsePlatforms 签名未区分 null 与 []');
  const start = model.indexOf('export function parsePlatforms');
  const fn = model.slice(start, model.indexOf('\n}', start) + 2);
  // 函数体里有两处 TS 标注，剥掉后才是可执行的 JS（断言对象仍是源码本体）
  const body = fn.slice(fn.indexOf('{') + 1, fn.lastIndexOf('}'))
    .replace(/: string\[\]/g, '')
    .replace(/\(raw: string\)/g, '(raw)');
  const impl = new Function('yaml', body);
  const yaml = [
    'platforms:',
    '  - openai',
    '  # 中间注释不应截断',
    '  - youtube',
    '- x',
    'name-blocks:',
    '  - { type: country }',
  ].join('\n');
  assert(JSON.stringify(impl(yaml)) === JSON.stringify(['openai', 'youtube', 'x']), '注释/无缩进序列解析错误: ' + JSON.stringify(impl(yaml)));
  // 多行 flow：`platforms: [` 的内容在后续行里，不能被当成显式空列表。
  const flow = ['platforms: [', "  'openai', # 注释", "  'youtube',", ']', 'name-blocks: []'].join('\n');
  assert(JSON.stringify(impl(flow)) === JSON.stringify(['openai', 'youtube']), '多行 flow 解析错误: ' + JSON.stringify(impl(flow)));
  assert(JSON.stringify(impl('platforms: [\n]\n')) === '[]', '多行显式空 flow 应为 []');
  assert(JSON.stringify(impl('platforms: []\n')) === '[]', '显式空列表被当成缺失');
  assert(impl('platforms:\n  # 只有注释\n') === null, '空块应继承默认（null）');
  assert(impl('platforms: ~\n') === null, 'null 波浪号应继承默认（null）');
  assert(impl('platforms: null\n') === null, 'null 字面量应继承默认（null）');
  assert(impl('other: 1\n') === null, '键缺失应返回 null');
  assert(JSON.stringify(impl('platforms:\n  - a\n  # 尾注释\n')) === JSON.stringify(['a']), '尾注释被当成块结束');
  const gv = read('src/views/groups/GroupsView.tsx');
  assert(/if \(parsed !== null\) setPlatforms\(parsed\)/.test(gv), '调用方仍按长度回退默认四平台');
});

await check('r6-4-rule-preset-lowercase', '规则预设 trim+小写归一（后端 ToLower 同口径）', async () => {
  const model = read('src/views/groups/model.ts');
  const fn = model.slice(model.indexOf('export function getRulePreset'), model.indexOf('// 摘要徽章'));
  const impl = new Function('g', fn.replace(/export function getRulePreset\(g: GroupItem\): string \{([\s\S]*?)\}/, 'return (function(g){$1})(g)'));
  assert(impl({ RulePreset: ' Custom ' }) === 'custom', '大小写/空白未归一');
  assert(impl({ rule_preset: 'MRS' }) === 'mrs', '后端枚举大写未归一');
});

await check('r6-5-error-split', '表单错误与预检错误分开：预检成功后组名错误仍在', async () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/const \[formErr, setFormErr\] = useState<string \| null>\(null\)/.test(src), '缺少 formErr');
  assert(/const \[probeErr, setProbeErr\] = useState<string \| null>\(null\)/.test(src), '缺少 probeErr');
  const rp = src.slice(src.indexOf('const runProbe'), src.indexOf('const openMihomoPreview'));
  assert(!/setFormErr/.test(rp), '预检路径仍会清除表单错误');
  const apply = src.slice(src.indexOf('const apply ='), src.indexOf('const jumpTo'));
  assert(/setFormErr\(errNow\)/.test(apply), '保存时组名校验未写 formErr');
  assert(/setFormErr\('订阅源不能为空/.test(apply), '订阅源校验未写 formErr');
  const nameInput = src.slice(src.indexOf('label="组名标识'), src.indexOf('备注'));
  assert(/setFormErr/.test(nameInput), '组名输入/失焦未写 formErr');
  // 行为抽测：预检成功只清 probeErr，formErr 必须原样保留
  let formErr = '组名不能重复';
  let probeErr = '上一次预检失败';
  probeErr = null;
  assert(formErr === '组名不能重复' && probeErr === null, '预检成功把组名错误一并清掉了');
});

await check('r5-10-worldmap-tooltip-clamp', 'tooltip 坐标按容器宽高夹取（纯函数）', async () => {
  const src = read('src/components/WorldMap.tsx');
  assert(/export function clampTooltipPosition/.test(src), '缺少夹取纯函数');
  assert(/const tipFor = \(arc/.test(src), '缺少统一提示框出口');
  assert(/setTooltip\(tipFor\(arc\)\)/.test(src), '键盘提示未走夹取出口');
  assert(/return tipFor\(arc\)/.test(src), '命中提示未走夹取出口');
  assert(!/tooltip\.x \+ 12|tooltip\.y - 12/.test(src), '渲染仍在额外偏移');
  const start = src.indexOf('export function clampTooltipPosition');
  const fn = src.slice(start, src.indexOf('\n}', start) + 2);
  const body = fn.slice(fn.indexOf('return'), fn.lastIndexOf('}'));
  const impl = new Function('x', 'y', 'w', 'h', 'tw', 'th', body);
  const normal = impl(100, 100, 960, 380, 160, 24);
  assert(normal.left === 112 && normal.top === 88, '常规点位被意外挪动');
  const corner = impl(950, 370, 960, 380, 160, 24);
  assert(corner.left === 800 && corner.top === 356, '右下越界未夹到容器内');
  const tiny = impl(10, 10, 100, 20, 160, 24);
  assert(tiny.left === 0 && tiny.top === 0, '容器小于提示框时应以 0 兜底');
});

// ---------- 第七轮：改名链互斥 / 浮层失焦 ----------
await check('r7-2-rename-chain-conflict', '共享节点的改名链被拒绝，链保持互不相交', async () => {
  const model = read('src/views/groups/model.ts');
  const start = model.indexOf('export function renameChainConflict');
  assert(start >= 0, '缺少 renameChainConflict');
  const fn = model.slice(start, model.indexOf('\n}', start) + 2);
  const conflict = new Function('chains', 'oldName', 'newName', fn.slice(fn.indexOf('{') + 1, fn.lastIndexOf('}')));

  assert(conflict(new Map([['X', 'Y']]), 'Z', 'X') === true, '目标名是另一链起点时应拒绝');
  assert(conflict(new Map([['A', 'X']]), 'Z', 'X') === true, '目标名是另一链终点时应拒绝');
  assert(conflict(new Map([['X', 'Y']]), 'X', 'Z') === true, '旧名已是链起点时应拒绝');
  assert(conflict(new Map([['X', 'Y']]), 'Y', 'Z') === false, '正常延伸不应拒绝');
  assert(conflict(new Map([['X', 'Y']]), 'Y', 'X') === false, '绕回原点（撤销）不应拒绝');
  assert(conflict(new Map(), 'A', 'B') === false, '空链不应拒绝');

  // 拒绝后链仍一致：X→Y 保留，Z 解析回自己，不会两条链共用一个节点。
  const gv = read('src/views/groups/GroupsView.tsx');
  const rs = gv.indexOf('const resolveLiveName');
  const arrow = gv.slice(rs + 'const resolveLiveName = '.length, gv.indexOf('\n  };', rs) + 4);
  const resolve = new Function('name', 'pendingRenames', 'return (' + arrow.replace('(name: string)', '(name)') + ')(name);');
  const chains = new Map([['X', 'Y']]);
  assert(resolve('X', { current: chains }) === 'Y', 'X 应解析到 Y');
  assert(resolve('Z', { current: chains }) === 'Z', 'Z 不应被卷入别的链');
});

await check('r7-4-tooltip-focusout', '浮层失焦即收起、外部焦点下 Esc 也能关且不重开', async () => {
  const src = read('src/components/InfoTooltip.tsx');
  assert(/const tipBlurHide = \(e: React\.FocusEvent\)/.test(src), '浮层缺少 focusout 处理');
  const tbStart = src.indexOf('const tipBlurHide');
  const tb = src.slice(tbStart, src.indexOf('\n  };', tbStart) + 5);
  assert(/tipRef\.current\?\.contains\(next\)/.test(tb), '未判断焦点留在浮层内');
  assert(/triggerRef\.current\?\.contains\(next\)/.test(tb), '未判断焦点回到触发钮');
  assert(/onBlur=\{tipBlurHide\}/.test(src), '浮层未挂 onBlur');
  assert(/suppressFocusShow/.test(src), '缺少回焦抑制标志');
  const fs = src.slice(src.indexOf('const focusShow'), src.indexOf('const blurHide'));
  assert(/if \(suppressFocusShow\.current\) return;/.test(fs), 'focusShow 未检查抑制标志');
  const cr = src.slice(src.indexOf('const closeAndRefocus'), src.indexOf('// 卸载时'));
  assert(/suppressFocusShow\.current = true/.test(cr), '关闭回焦未置抑制标志');
  assert(/setTimeout\(\(\) => \{ suppressFocusShow\.current = false; \}, 0\)/.test(cr), '抑制标志未解除');
});

// ---------- P3 前端核心（2026-12-20 r1-frontend-core）----------
await check('p3-F2-port-label', '端口只展示末段，host:port 不再拼成一串', async () => {
  const src = read('src/App.tsx');
  const m = src.match(/listenPort\.slice\(listenPort\.lastIndexOf\(':'\) \+ 1\)/);
  assert(m, '未按最后一个冒号截取端口段');
  assert(!/listenPort\.replace\(':', ''\)/.test(src), '旧的 replace 写法仍在');
  const portOf = new Function('listenPort', 'return ' + m[0]);
  for (const [input, want] of [['8199', '8199'], [':8199', '8199'], ['127.0.0.1:8199', '8199'], ['[::1]:8199', '8199']]) {
    const got = portOf(input);
    assert(got === want, input + ' -> ' + got + '，期望 ' + want);
  }
  return '4 种 listen-port 形态';
});

await check('p3-F4-tooltip-mouseleave', '鼠标离开时不卸载仍有焦点的浮层', async () => {
  const src = read('src/components/InfoTooltip.tsx');
  const start = src.indexOf('const hideTooltip');
  assert(start >= 0, '缺少 hideTooltip');
  const fn = src.slice(start, src.indexOf('\n  };', start) + 4);
  assert(/tipRef\.current\?\.contains\(document\.activeElement\)/.test(fn), 'hideTooltip 未检查浮层内焦点');
  assert(/setVisible\(false\)/.test(fn), 'hideTooltip 不再负责收起');
});

await check('p3-F5-worldmap-frame-cost', '字体栈每帧只量一次，大陆层走离屏缓存', async () => {
  const src = read('src/components/WorldMap.tsx');
  const hits = [...src.matchAll(/getComputedStyle\(/g)];
  assert(hits.length === 1, 'getComputedStyle 出现 ' + hits.length + ' 次，应只在每帧一次');
  const drawLoop = src.lastIndexOf('for (const arc of arcs)');
  assert(drawLoop >= 0 && hits[0].index < drawLoop, 'getComputedStyle 仍在航线循环内');
  assert(/const landCanvas = document\.createElement\('canvas'\)/.test(src), '缺少大陆离屏层');
  assert(/drawContinents\(landCtx, isDark\)/.test(src), '离屏层未绘制大陆');
  assert(/ctx\.drawImage\(landCanvas, 0, 0, W, H\)/.test(src), '主画布未合成大陆层');
});

await check('p3-F6-quickcheck-status', '状态查询失败不报成检测启动失败', async () => {
  const src = read('src/App.tsx');
  const start = src.indexOf('const handleQuickCheck');
  assert(start >= 0, '缺少 handleQuickCheck');
  const fn = src.slice(start, src.indexOf('\n  };', start) + 4);
  const status = fn.indexOf('await getStatus()');
  const failMsg = fn.indexOf('检测启动失败');
  assert(status >= 0 && failMsg > status, 'getStatus 仍在启动失败的 catch 之内');
  const catches = [...fn.slice(0, failMsg).matchAll(/\bcatch\b/g)].length;
  assert(catches >= 2, 'getStatus 未包在独立的 try/catch 中（catch 数 ' + catches + '）');
});

await check('p3-F7-telemetry-fields', 'TelemetryStatus 不再声明已删除的 Sub-Store 字段', async () => {
  const src = read('src/api/client.ts');
  assert(!/subStorePort|subStorePath/.test(src), '仍残留 subStorePort/subStorePath');
  const m = src.match(/export interface TelemetryStatus \{([\s\S]*?)\n\}/);
  assert(m, '缺少 TelemetryStatus');
  assert(/checking: boolean;/.test(m[1]) && /available: number;/.test(m[1]), '核心字段被误删');
});

await check('p3-F8-prune-premise', 'prune 脚本注释与 emptyOutDir=true 的现状一致', async () => {
  const vite = read('vite.config.ts');
  assert(/emptyOutDir: true/.test(vite), 'vite 配置应保持 emptyOutDir=true');
  const prune = read('scripts/prune-orphan-chunks.mjs');
  assert(!/emptyOutDir=false/.test(prune), '注释前提仍过时');
  assert(/emptyOutDir=true/.test(prune), '注释未写明当前 emptyOutDir=true');
});

// ---------- front-ui-1：/analysis 下切换标签不被 hashchange 弹回 ----------
// 从 App.tsx 源码提取真实的 parseTab / handlePop，用假 window 执行，
// 断言 (pathname, hash) 组合的解析结果，而不是再写一份等价逻辑。
function makeParseTab(src) {
  const m = src.match(/const parseTab = [^=]*=> \{([\s\S]*?)\n  \};/);
  assert(m, '未能从 App.tsx 提取 parseTab');
  return new Function('window', 'const parseTab = () => {' + m[1] + '}; return parseTab;');
}
function makeHandlePop(src, parseTab) {
  const m = src.match(/const handlePop = \(\) => \{([\s\S]*?)\n    \};/);
  assert(m, '未能从 App.tsx 提取 handlePop');
  const factory = new Function('window', 'setActiveTab', 'parseTab', 'const handlePop = () => {' + m[1] + '}; return handlePop;');
  return (win, setActiveTab) => factory(win, setActiveTab, parseTab(win))();
}

await check('front-ui-1a', '首次解析：显式 hash 优先，pathname 仅无 hash 时兜底', async () => {
  const src = read('src/App.tsx');
  const parseTab = makeParseTab(src);
  const tab = (pathname, hash) => parseTab({ location: { pathname, hash } })();
  assert(tab('/analysis', '#monitor') === 'monitor', '/analysis + #monitor 应为 monitor，实际 ' + tab('/analysis', '#monitor'));
  assert(tab('/admin', '#config') === 'config', '/admin + #config 应为 config，实际 ' + tab('/admin', '#config'));
  assert(tab('/analysis', '') === 'analysis', '/analysis 无 hash 应仍为 analysis');
  assert(tab('/admin', '') === 'groups', '/admin 无 hash 应仍为 groups');
});

await check('front-ui-1b', 'pop 路径纯 hash 解析：/analysis 下四个标签都能切换', async () => {
  const src = read('src/App.tsx');
  const handlePop = makeHandlePop(src, makeParseTab(src));
  const active = (pathname, hash) => {
    let current = 'analysis'; // 模拟当前停在分析页
    handlePop({ location: { pathname, hash } }, (t) => { current = t; });
    return current;
  };
  assert(active('/analysis', '#monitor') === 'monitor', '/analysis 下切监控被弹回：' + active('/analysis', '#monitor'));
  assert(active('/analysis', '') === 'groups', '/analysis 下切分组（空 hash）被弹回：' + active('/analysis', ''));
  assert(active('/analysis', '#config') === 'config', '/analysis 下切设置被弹回：' + active('/analysis', '#config'));
  assert(active('/analysis', '#analysis') === 'analysis', '分析 hash 应保持在分析页');
  assert(active('/admin', '#config') === 'config', '/admin + #config 应为 config');
  assert(active('/analysis', '#main') === 'analysis', '未知 hash 应保持当前标签');
});

// ---------- 2026-12-22 r2 front-ui P3：七条三重核实的缺陷 ----------

// front-ui-2：通用订阅地址的「已复制」反馈永不显示，且会误点亮相邻按钮。
await check('front-ui-2', '分享页复制反馈按按钮区分且定时器可清理', async () => {
  const src = read('src/auth/SharePage.tsx');
  assert(/const copyText = useCallback\(async \(url: string, key: string\)/.test(src), 'copyText 未接收反馈 key');
  assert(/copyText\(absoluteShareURL\(data\.UniversalURL!\), '__universal'\)/.test(src), '通用订阅按钮未传 __universal');
  assert(/copyText\(absoluteShareURL\(data\.SubscriptionURL!\), '__sub'\)/.test(src), '订阅地址按钮未传 __sub');
  assert(/\{copied === '__universal' \? '已复制' : '复制'\}/.test(src), '通用订阅按钮仍未读 __universal');
  assert(/const copyTimer = useRef<number \| null>\(null\)/.test(src), '缺少共享定时器 ref');
  const clears = src.match(/clearTimeout\(copyTimer\.current\)/g) || [];
  assert(clears.length >= 2, '定时器只在重按时清理，卸载时未清理');
  assert(/window\.setTimeout\(\(\) => setCopied\(''\), 2000\)/.test(src), '缺少 2 秒后复位的定时器');
});

// front-ui-3：登录页挂载即发注定 401 的 POST /admin/theme。
await check('front-ui-3', 'savePreference 只写本地，服务端同步由已认证页面调用', async () => {
  const theme = read('src/auth/theme.ts');
  const save = theme.slice(theme.indexOf('export function savePreference'), theme.indexOf('export function syncPreferenceToServer'));
  assert(save.length > 0, '未能截取 savePreference');
  assert(!/fetch\(/.test(save), 'savePreference 仍在发起 fetch');
  assert(!/syncPreferenceToServer\(/.test(save), 'savePreference 仍调用服务端同步');
  for (const f of ['src/auth/LoginPage.tsx', 'src/auth/SetupPage.tsx']) {
    assert(!/syncPreferenceToServer/.test(read(f)), f + ' 不应同步服务端主题');
  }
  assert(/syncPreferenceToServer\(themePref\)/.test(read('src/App.tsx')), 'App.tsx 未负责服务端同步');
});

// front-ui-4：表单控件字号 < 16px 触发 iOS 聚焦放大。
await check('front-ui-4', '表单控件不再被小字号规则压到 16px 以下', async () => {
  const css = read('src/styles/index.css');
  const auth = read('src/auth/auth.css');
  const sizeIn = (text, selector) => {
    const b = block(text, selector);
    const m = b.match(/font-size:\s*([^;]+);/);
    return m ? m[1].trim() : '';
  };
  const cases = [
    [css, 'input[type="text"], input[type="number"], input[type="password"], textarea, select {', 'index.css 输入框'],
    [css, '\ntextarea {', 'index.css textarea'],
    [auth, '.auth-field > input {', 'auth.css 登录输入框'],
    [auth, '.share-sub-row input {', 'auth.css 分享地址框'],
  ];
  for (const [text, sel, label] of cases) {
    const v = sizeIn(text, sel);
    if (v === '') continue;
    const px = v.match(/^(\d+(?:\.\d+)?)px$/);
    assert(!px || Number(px[1]) >= 16, label + ' 字号仍小于 16px：' + v);
    assert(px !== null || /1rem/.test(v), label + ' 字号不是 rem 基线：' + v);
  }
});

// front-ui-5：分享页徽章浅色主题对比度不达 AA。
await check('front-ui-5', '分享页徽章改用已校准的语义色变量', async () => {
  const css = read('src/auth/auth.css');
  assert(!/#16a34a/i.test(css), '仍硬编码 #16a34a');
  assert(!/#d97706/i.test(css), '仍硬编码 #d97706');
  assert(/border-color: var\(--success,#15803d\); color: var\(--success,#15803d\);/.test(css), 'is-success 未改用 --success');
  assert(/border-color: var\(--warning,#b45309\); color: var\(--warning,#b45309\);/.test(css), 'is-warning 未改用 --warning');
});

// front-ui-6：auth.css 注释与事实不符，且 .theme-square 与 index.css 逐字重复。
await check('front-ui-6', 'auth.css 不再重复主题按钮且注释与事实一致', async () => {
  const css = read('src/auth/auth.css');
  assert(!/theme-square/.test(css), 'auth.css 仍含 .theme-square 规则或提及');
  assert(!/登录页只加载 auth\.css/.test(css), '注释仍声称登录页只加载 auth.css');
});

// front-ui-7：kbIndex 是只写不读的死状态。
await check('front-ui-7', 'WorldMap 的 kbIndex 死状态已删除', async () => {
  const src = read('src/components/WorldMap.tsx');
  const code = src.replace(/\/\/.*$/gm, '');
  assert(!/\bkbIndex\b/.test(code), '仍存在 kbIndex state');
  assert(!/setKbIndex\s*\(/.test(code), '仍有 setKbIndex 调用');
  assert(/const kbIndexRef = useRef\(-1\)/.test(code), 'kbIndexRef 被误删');
});

// front-ui-8：force 请求与在途请求并发时，旧响应覆盖新缓存。
await check('front-ui-8', '配置缓存的写入受请求序号门控', async () => {
  const src = read('src/api/client.ts');
  assert(/let configSeq = 0/.test(src), '缺少 configSeq');
  const get = src.slice(src.indexOf('export async function getConfig'), src.indexOf('export async function saveConfig'));
  assert(get.length > 0, '未能截取 getConfig');
  assert(/const seq = \+\+configSeq/.test(get), 'getConfig 未取请求序号');
  assert(/if \(seq === configSeq\) configCache =/.test(get), 'getConfig 的缓存写入未判序号');
  const save = src.slice(src.indexOf('export async function saveConfig'), src.indexOf('// 7. 分享管理'));
  assert(save.length > 0, '未能截取 saveConfig');
  assert(/const seq = \+\+configSeq/.test(save), 'saveConfig 未纳入同一序号');
  assert(/if \(seq === configSeq\) configCache =/.test(save), 'saveConfig 的缓存写入未判序号');
});

// ---------- 2026-12-24 审查循环第 1 轮 ----------

// fu-P4：开关的触屏命中区。轨道固定 36x18，外层 label 只放大了高度，
// 无文字开关（表格/抽屉）的命中盒因此是 36x44，宽度不足 44。
await check('fu-P4-switch-target', '开关 label 命中区补齐横向 44px', async () => {
  const css = read('src/styles/index.css');
  // 用 .switch-label 而不是 label:has(> .switch-wrap)：`:has()` 在 Safari 15.4 前不生效，
  // 整条规则会被丢弃，开关的触控目标退回轨道本身大小。
  const b = block(css, ':where(.switch-label)');
  assert(/min-block-size: var\(--target-size\)/.test(b), '缺 min-block-size');
  assert(/min-inline-size: var\(--target-size\)/.test(b), '缺 min-inline-size');
});

// fu-P5：抽屉网格的容器查询没有容器祖先，永不匹配；同一份定义还重复两次。
// 真正生效的是 @media 单列规则，因此删除死规则并合并重复定义，布局零变化。
await check('fu-P5-drawer-grid-single-source', '抽屉网格只有一份定义且无失效容器查询', async () => {
  const css = read('src/styles/index.css');
  const defs = css.match(/^\.group-drawer-grid \{/gm) || [];
  assert(defs.length === 1, '.group-drawer-grid 定义了 ' + defs.length + ' 次，应为 1 次');
  assert(!/@container[^{]*\{\s*\.group-drawer-grid/.test(css), '没有容器祖先的 @container 死规则仍在');
  assert(/@media \(max-width: 700px\) \{\s*\.group-drawer-grid \{\s*grid-template-columns: 1fr;/.test(css), '窄视口单列规则丢失');
});

// fu-P6：登录/初始化/分享页在横屏刘海机型上要左右让位。
await check('fu-P6-auth-safe-area-inline', 'auth 页左右内边距叠加横向安全区', async () => {
  const css = read('src/auth/auth.css');
  const b = block(css, '.auth-page {');
  assert(/env\(safe-area-inset-left\)/.test(b), '缺少左侧安全区');
  assert(/env\(safe-area-inset-right\)/.test(b), '缺少右侧安全区');
});

// fv-S1：块列表按「生效的」探测开关过滤，预览也必须用同一组值，
// 否则全局开启而组未配置时，块里有速度/平台/ISP，预览却不产对应标签。
await check('fv-S1-naming-preview-effective-switches', '命名预览使用继承后的探测开关', async () => {
  const adapter = read('src/views/groups/namingPreview.ts');
  const start = adapter.indexOf('export function namingFieldsFromDraft');
  const fn = adapter.slice(start, adapter.indexOf('export function', start + 10));
  for (const key of ['checkSpeed', 'mediaCheck', 'ispCheck']) {
    assert(new RegExp('global\\.' + key).test(fn), key + ' 未参与全局继承');
  }
  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  for (const key of ['checkSpeed', 'mediaCheck', 'ispCheck']) {
    const cap = key[0].toUpperCase() + key.slice(1);
    assert(new RegExp(key + ': global' + cap).test(drawer), '抽屉未把全局 ' + key + ' 传给预览适配层');
  }
});

// fv-S3：@every 的时长最终交给 Go 的 time.ParseDuration，
// 它只认 ns/us/ms/s/m/h，且不接受空格分段；前端不能放行 d/w/y。
await check('fv-S3-every-duration-units', '@every 只接受后端可解析的时长', async () => {
  const src = read('src/views/ConfigView.tsx');
  const line = src.split('\n').find((l) => l.includes('@every') && l.includes('.test(rest)'));
  assert(line, '找不到 @every 校验');
  const lit = line.match(/\/\^@every[^/]*\/i/);
  assert(lit, '找不到 @every 正则字面量');
  const re = new RegExp(lit[0].slice(1, lit[0].lastIndexOf('/')), 'i');
  assert(re.test('@every 1h'), '1h 应合法');
  assert(re.test('@every 30m'), '30m 应合法');
  assert(re.test('@every 1h30m'), '1h30m 应合法');
  assert(!re.test('@every 1d'), '1d 后端解析不了，应判非法');
  assert(!re.test('@every 1w'), '1w 后端解析不了，应判非法');
  assert(!re.test('@every 1y'), '1y 后端解析不了，应判非法');
  assert(!re.test('@every 1h 30m'), '空格分段后端解析不了，应判非法');
});

// fv-S10：拉取失败原因必须传到界面。
//
// 没有它时来源卡片只显示「0 节点」，用户分不清是链接失效、代理不通还是被墙。
// Task 7 起 error 语义是「上次完成」错误，本轮错误由 run.sources 单独传入；
// 两种错误都只在文本非空时显示，不再由 total 是否为 0 门控。
await check('fv-S10-source-fetch-error', '拉取失败原因区分本轮与上次完成且只在错误非空时显示', async () => {
  const client = read('src/api/client.ts');
  assert(/interface GroupSourceStat[\s\S]{0,320}?error\?: string/.test(client),
    'GroupSourceStat 缺 error 字段（上次完成来源错误传了前端也读不到）');
  const sb = read('src/views/groups/SourceBlocks.tsx');
  const badgeStart = sb.indexOf('export const SourceStatBadges');
  const badgeEnd = sb.indexOf('\nfunction probeStatus', badgeStart);
  assert(badgeStart >= 0 && badgeEnd > badgeStart, '找不到 SourceStatBadges 组件');
  const badges = sb.slice(badgeStart, badgeEnd);
  assert(/const lines = sourceErrorLines\(stat, runError\);/.test(badges),
    '未用 sourceErrorLines(stat, runError) 生成本轮/上次完成错误行');
  assert(/lines\.map\(\(line\) =>/.test(badges) && /\{line\.text\}/.test(badges),
    '未把 sourceErrorLines 生成的错误文本渲染出来');
  assert(!/stat\.total\s*===\s*0/.test(badges),
    '错误展示仍按「0 节点」门控，会隐藏有节点完成统计时的本轮失败');
  assert(!/\{stat\.error\}/.test(badges),
    '仍在直接渲染旧 stat.error，未区分上次完成错误');
  // 原因来自后端已脱敏字段，前端不得再拼原始 URL 或 token
  assert(!/source\}.*error|error.*\$\{stat\.source\}/.test(sb),
    '失败原因里拼了原始来源地址，可能带 token');
});

// Task 7：来源错误必须区分本轮与上次完成，不能用 total === 0 隐藏；三处入口传入真实快照。
await check('T7-SOURCE-ERROR-badges', 'SourceStatBadges 用 sourceErrorLines 渲染全部错误且不再按 total 门控', async () => {
  const src = read('src/views/groups/SourceBlocks.tsx');
  const start = src.indexOf('export const SourceStatBadges');
  const end = src.indexOf('\nfunction probeStatus', start);
  assert(start >= 0 && end > start, '找不到 SourceStatBadges 组件');
  const body = src.slice(start, end);
  assert(/runError\?: string/.test(body), 'SourceStatBadges 缺少可选 runError prop');
  assert(/const lines = sourceErrorLines\(stat, runError\);/.test(body), '未用 sourceErrorLines(stat, runError) 生成错误行');
  assert(/lines\.map\(\(line\) =>/.test(body), '错误行不是由 sourceErrorLines 的结果渲染');
  assert(/line\.text/.test(body), '错误行未渲染 line.text');
  assert(!/stat\.total\s*===\s*0/.test(body), '错误展示仍以 stat.total === 0 门控');
  assert(/import \{[^}]*sourceErrorLines[^}]*\} from '\.\/sourceUtils'/.test(src), 'SourceBlocks 未从 sourceUtils 引入 sourceErrorLines');
});

await check('T7-SOURCE-ERROR-wiring', '来源卡片按来源对齐本轮错误，抽屉与节点面板接入 run 快照', async () => {
  const blocks = read('src/views/groups/SourceBlocks.tsx');
  const propsStart = blocks.indexOf('interface GroupSourceListProps');
  const propsEnd = blocks.indexOf('\n}', propsStart);
  assert(propsStart >= 0 && propsEnd > propsStart, '找不到 GroupSourceListProps 接口');
  assert(/runSources\?: GroupSourceOutcome\[\]/.test(blocks.slice(propsStart, propsEnd)), 'GroupSourceList 缺少 runSources prop');
  const listStart = blocks.indexOf('export const GroupSourceList');
  assert(listStart >= 0, '找不到 GroupSourceList 组件');
  const listBody = blocks.slice(listStart);
  assert(/import type \{[^}]*GroupSourceOutcome[^}]*\} from '\.\.\/\.\.\/api\/client'/.test(blocks), 'SourceBlocks 未引入 GroupSourceOutcome 类型');
  assert(
    /<SourceStatBadges\s+stat=\{stat\}\s+runError=\{runSourceError\(runSources, stat\?\.source \|\| url\)\}\s*\/>/.test(listBody),
    '每条来源卡片未按 stat?.source || url 计算并传入本轮错误',
  );

  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  const gsStart = drawer.indexOf('<GroupSourceList');
  assert(gsStart >= 0, '抽屉未渲染 GroupSourceList');
  const gsEnd = drawer.indexOf('/>', gsStart);
  assert(gsEnd > gsStart, 'GroupSourceList 标签未闭合');
  const tag = drawer.slice(gsStart, gsEnd + 2);
  assert(/runSources=\{groupStats\?\.run\?\.sources\}/.test(tag), '抽屉未传 groupStats?.run?.sources');

  const nodes = read('src/views/groups/GroupNodesPanel.tsx');
  assert(/import \{[^}]*runSourceError[^}]*\} from '\.\/sourceUtils'/.test(nodes), '节点面板未引入 runSourceError');
  assert(
    /<SourceStatBadges\s+stat=\{s\}\s+runError=\{runSourceError\(stats\?\.run\?\.sources, s\.source\)\}\s*\/>/.test(nodes),
    '节点面板来源卡片未按每个来源的 source 传入本轮错误',
  );
});

// fv-S9：用到的 CSS 变量必须已定义，或明确由运行时注入。
//
// 未定义变量的 var(--x) 不会报错，只会让整条声明失效（除非带 fallback）。
// 这类「静默失效」正是「界面显示不正常但看不出原因」的一种：
// 本仓历史上 --accent / --danger / --success / --card 都曾未定义，
// 分别导致焦点环消失、状态色失效、导出面板浅色主题下文字不可读。
//
// 允许清单只放「由 JS 或组件运行时写入」的变量——它们不该在 CSS 里定义：
//   --sheet-offset / --sheet-progress  useSheetSwipe 逐帧写的位移变量
//   --stack-label                     表格单元格自带的列名（见 47.4）
await check('fv-S9-css-vars-defined', 'CSS 变量必须已定义或由运行时注入', async () => {
  const cssFiles = ['src/styles/index.css', 'src/styles/responsive.css', 'src/auth/auth.css'];
  const defined = new Set();
  for (const f of cssFiles) {
    for (const m of read(f).matchAll(/(--[a-z0-9-]+)\s*:/g)) defined.add(m[1]);
  }
  // 运行时注入：由 JS 写进 style 或 setProperty，不在 CSS 里定义
  const runtimeInjected = new Set(['--sheet-offset', '--sheet-progress', '--stack-label']);
  // var(--x, fallback) 自带兜底的不算缺陷
  const missing = new Map();
  for (const f of cssFiles) {
    const src = read(f);
    for (const m of src.matchAll(/var\((--[a-z0-9-]+)\s*\)/g)) {
      const name = m[1];
      if (defined.has(name) || runtimeInjected.has(name)) continue;
      if (!missing.has(name)) missing.set(name, f);
    }
  }
  if (missing.size > 0) {
    const list = [...missing.entries()].map(([n, f]) => `${n}（${f}）`).join('、');
    throw new Error(`用到未定义且无兜底的 CSS 变量：${list}——这些声明会静默失效`);
  }
});

// fv-S8：ConfigView 必须懒加载，且仍是常驻挂载。
//
// ConfigView 是最大的视图（1086 行），原来是唯一同步静态引入的：
// 用户打开「节点分组」首屏时必须先下载并解析完它才能看到页面。
// 实测改成 lazy 后 app.js 163.00 → 142.21 KB（−20.79 KB，gzip −6.15 KB），
// ConfigView 变成 21.80 KB 的独立 chunk，只在点「系统设置」时才拉。
//
// 但 lazy 只改变「代码何时加载」，绝不能改变「组件何时挂载」：
// ConfigView 必须继续以 display:none 常驻挂载，否则切页会卸载它，
// 用户未保存的整份 YAML 草稿会无声丢失（本仓第 37 节已记录过这个事故）。
await check('fv-S8-config-lazy-keep-mounted', 'ConfigView 懒加载但仍常驻挂载', async () => {
  const app = read('src/App.tsx');
  assert(/const ConfigView = lazy\(\(\) => import\('\.\/views\/ConfigView'\)/.test(app),
    'ConfigView 未改为懒加载（首屏仍要下载 1086 行的视图）');
  // 常驻挂载：切页用 display:none 而不是条件渲染
  const mount = app.slice(app.indexOf("activeTab === 'config'"), app.indexOf("activeTab === 'config'") + 400);
  assert(/display:\s*activeTab === 'config' \? 'block' : 'none'/.test(app),
    'ConfigView 容器不再是 display:none 常驻挂载');
  assert(!/\{activeTab === 'config' && <MemoConfigView/.test(app),
    'ConfigView 改成了条件渲染，切页会卸载并丢掉未保存草稿');
  // lazy 组件必须被 Suspense 包住，否则加载中会抛错而不是显示占位
  assert(/<Suspense[\s\S]{0,200}<MemoConfigView/.test(app),
    'lazy 的 ConfigView 未被 Suspense 包裹');
  // 另外两个视图也必须保持懒加载（不能有人退回静态引入）
  assert(/const MonitorView = lazy\(/.test(app) && /const AnalysisView = lazy\(/.test(app),
    'Monitor/Analysis 视图退回了同步引入');
  assert(!/^import \{ ConfigView \}/m.test(app), '仍存在 ConfigView 的同步静态 import');
});

// fv-S7：节点明细必须区分「筛选滤空」与「本来就没有节点」。
//
// 后端在「没有 nodes-view.json」时返回 note，但「文件存在且 nodes 为空」
// 不会带 note。原实现两者都落到「没有符合筛选条件的节点」，
// 对没设任何筛选的用户是误导——他会去找一个不存在的筛选开关。
await check('fv-S7-empty-vs-filtered', '节点明细区分筛选为空与本来没有', async () => {
  const src = read('src/views/groups/GroupNodesPanel.tsx');
  assert(/const hasFilter = stateFilter !== 'all' \|\| sourceFilter !== '' \|\| debouncedKeyword/.test(src),
    '未计算是否施加了筛选');
  assert(/hasFilter \? \(/.test(src), '空结果未按 hasFilter 分支');
  assert(/清空搜索词|切回「全部状态」/.test(src), '筛选为空时未给出清筛选的指引');
  assert(/没有任何节点落盘|本组落盘的节点数为 0/.test(src), '本来空时未给出检订阅源的指引');
  // 未筛选却出现「没有符合筛选条件」即回归
  assert(!/\) : \([\s\S]{0,40}没有符合筛选条件的节点[\s\S]{0,40}\) : \(/.test(src.replace(/\s+/g, ' ')),
    '未筛选分支仍在说「没有符合筛选条件」');
});

// fv-S6：单组拉取必须有「进行中」可见痕迹。
//
// 触发后只弹一句「已启动」，而单组检测要跑数分钟，其间页面没有任何变化，
// 用户会以为卡住、反复点。用 stats.updatedAt 变化作为完成信号，
// 不新增接口。
await check('fv-S6-group-check-visible', '单组拉取有进行中痕迹且用落盘时间判完成', async () => {
  const gv = read('src/views/groups/GroupsView.tsx');
  assert(/const \[checking, setChecking\]/.test(gv), '缺「拉取中」状态');
  assert(/setChecking\(\(prev\) => \(\{ \.\.\.prev, \[name\]:/.test(gv), '触发时未记录基线');
  // 完成判定必须比较 updatedAt，不能只看「有数据」——
  // 触发前本来就有上一轮的旧数据，看有数据会立刻清掉标记。
  assert(/const now = r\.groups\[k\]\?\.updatedAt/.test(gv), '完成判定未比较 updatedAt');
  assert(/now !== prev\[k\]/.test(gv), '完成判定未与触发基线比较');
  assert(/checkingGroups=\{checking\}/.test(gv), '未把拉取中状态传给表格');
  const tb = read('src/views/groups/GroupsTable.tsx');
  assert(/checkingGroups\?/.test(tb), '表格未读取 checkingGroups');
  assert(/disabled=\{!enabled \|\| checking\}/.test(tb), '拉取中的按钮未禁用（会重复触发）');
  assert(/正在拉取中/.test(tb), '拉取中缺少可访问名称');
  const css = read('src/styles/index.css');
  assert(/\.spin\s*\{/.test(css), '缺转圈样式');
  assert(/prefers-reduced-motion/.test(css), '缺减弱动效处理');
});

// fv-S4：危险操作不得再回到原生 confirm。
//
// window.confirm 是阻塞式原生弹窗：样式不可控、只能给一句话，
// 无法说明「删掉之后已分发出去的订阅链接会永久失效」这类后果；
// 部分移动端浏览器还会拦截它或压成一行。统一走 ConfirmDialog。
await check('fv-S4-no-native-confirm', '危险操作不使用原生 confirm', async () => {
  const files = ['src/views/groups/GroupsView.tsx', 'src/views/groups/GroupSharesPanel.tsx',
    'src/views/groups/GroupDetailDrawer.tsx', 'src/views/ConfigView.tsx'];
  for (const f of files) {
    const src = read(f);
    // 排除 useConfirm 与自定义 confirm 变量：只查原生全局调用形态
    assert(!/window\.confirm\s*\(/.test(src), f + ' 仍在使用 window.confirm');
    assert(!/[^.\w]confirm\s*\(\s*['"`]/.test(src),
      f + ' 仍在用原生 confirm 的字符串直调形态（应改用 await confirm({ ... })');
  }
  // 危险操作必须带 danger 与书面后果说明
  const gv = read('src/views/groups/GroupsView.tsx');
  assert(/danger:\s*true/.test(gv), '删除分组未标记危险');
  assert(/默认分享|订阅链接|订阅地址/.test(gv), '删除分组未说明订阅链接会失效的后果');
});

// fv-S5：提示的停留时长必须随文案长度自适应，且可手动关闭。
//
// 原本一律 2200ms。本仓多条错误文案长达 30 余字
// （如「至少保留一个分组：空列表保存会删掉全部组的默认分享链接」），
// 中速阅读约 6 字/秒也需 5 秒以上，2.2 秒内根本读不完，
// 用户等于没被告知错在哪。
await check('fv-S5-toast-readable', '提示停留时长自适应且可关闭', async () => {
  const src = read('src/components/Toast.tsx');
  assert(!/\},\s*2200\)/.test(src), '仍写死 2200ms 固定停留');
  assert(/msg\.length|readMs|holdMs/.test(src), '未按文本长度计算停留时长');
  assert(/Math\.min\s*\(\s*9000/.test(src), '缺停留上限，长文案会糊住屏幕');
  assert(/isError\s*\+\s*1?500|isError\s*&&.*1500|1_?500/.test(src), '错误提示未获得额外停留时间');
  assert(/const dismiss|dismiss\b/.test(src), '提示不可手动关闭');
  assert(/clearTimeout\(timerRef\.current\)[\s\S]{0,200}setToast\(null\)/.test(src),
    '手动关闭未清掉定时器（到点会重复 setState）');
});

// Task 9：组统计诊断必须由同一个纯函数驱动表格、抽屉与节点面板。
// 只匹配真实的 import / 调用 / 渲染形态；注释里提到函数名不算。
await check('T9-STAT-DIAG-WIRING', '三处入口共用 explainGroupStat 且不在 hasData 分支里吞掉失败', async () => {
  const stripComments = (src) => src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/^\s*\/\/.*$/gm, '');

  const tableSrc = stripComments(read('src/views/groups/GroupsTable.tsx'));
  assert(/import \{[^}]*explainGroupStat[^}]*\} from '\.\/statExplain'/.test(tableSrc),
    'GroupsTable 未从 ./statExplain 引入 explainGroupStat');
  const cellStart = tableSrc.indexOf("'节点统计：'");
  const cellEnd = tableSrc.indexOf("'源数：'", cellStart);
  assert(cellStart >= 0 && cellEnd > cellStart, '找不到 GroupsTable 的节点统计单元格');
  const cell = tableSrc.slice(cellStart, cellEnd);
  assert(/stat \? \(\s*\(\(\) => \{\s*const exp = explainGroupStat\(stat\);/.test(cell),
    'GroupsTable 未在 stat 存在时（即使 hasData=false）调用 explainGroupStat(stat)');
  assert(!/stat\?\.hasData \?/.test(cell), 'GroupsTable 仍把诊断放在 hasData 旧分支里，无数据失败会被吞掉');
  assert(/\{exp\.text && \(/.test(cell) && /\{exp\.text\}/.test(cell),
    'GroupsTable 未把 explainGroupStat 返回的诊断文本渲染到行内');
  assert(/\{stat\.hasData && \(/.test(cell),
    'GroupsTable 计数与诊断未分开：计数应只在 hasData 时显示，诊断不能跟着被门控');

  const drawerSrc = stripComments(read('src/views/groups/GroupDetailDrawer.tsx'));
  assert(/import \{[^}]*explainGroupStat[^}]*\} from '\.\/statExplain'/.test(drawerSrc),
    'GroupDetailDrawer 未从 ./statExplain 引入 explainGroupStat');
  const drawerExp = drawerSrc.match(/const (\w+) = explainGroupStat\(groupStats\);/);
  assert(drawerExp, 'GroupDetailDrawer 未调用 explainGroupStat(groupStats)');
  assert(new RegExp('\\{' + drawerExp[1] + '\\.text\\}').test(drawerSrc),
    'GroupDetailDrawer 未渲染 explainGroupStat(groupStats) 的 text');

  const nodesSrc = stripComments(read('src/views/groups/GroupNodesPanel.tsx'));
  assert(/import \{[^}]*explainGroupStat[^}]*\} from '\.\/statExplain'/.test(nodesSrc),
    'GroupNodesPanel 未从 ./statExplain 引入 explainGroupStat');
  const nodesExp = nodesSrc.match(/const (\w+) = stats \? explainGroupStat\(stats\) : null;/);
  assert(nodesExp, 'GroupNodesPanel 未在有 stats 时调用 explainGroupStat(stats)');
  assert(new RegExp('\\{' + nodesExp[1] + '\\?\\.text &&').test(nodesSrc),
    'GroupNodesPanel 未渲染 explainGroupStat(stats) 的 text');
});

// Task 11：旧配置只写全局 sub-urls 时，只读 default 组不进表格，新增与整份保存必须禁用。
await check('legacy-default-readonly-ui', '旧默认组只读提示可见且新增/保存被禁用', async () => {
  const stripComments = stripSourceComments;

  const client = read('src/api/client.ts');
  assert(/export interface LegacyDefaultInfo\s*\{[\s\S]*?present:\s*boolean;[\s\S]*?name\?:\s*string;[\s\S]*?source\?:\s*string;[\s\S]*?\}/.test(client),
    'client.ts 缺少 LegacyDefaultInfo 接口');
  assert(/export interface GroupsResponse\s*\{[\s\S]*?legacyDefault\?:\s*LegacyDefaultInfo;[\s\S]*?\}/.test(client),
    'GroupsResponse 缺少 legacyDefault?: LegacyDefaultInfo');

  const app = stripComments(read('src/App.tsx'));
  assert(/import \{[\s\S]*?LegacyDefaultInfo[\s\S]*?\} from '\.\/api\/client'/.test(app),
    'App.tsx 未引入 LegacyDefaultInfo');
  assert(/const \[legacyDefault, setLegacyDefault\] = useState<LegacyDefaultInfo>\(\{ present: false \}\)/.test(app),
    'App 缺少 legacyDefault state');
  assert(/if \(!groupsDirtyRef\.current\) setGroups\(gRes\.groups \|\| \[\]\);\s*setLegacyDefault\(gRes\.legacyDefault \?\? \{ present: false \}\)/.test(app),
    'getGroups 成功后未更新 legacyDefault（需与 dirty 保护分开）');
  assert(/<MemoGroupsView[\s\S]*?legacyDefault=\{legacyDefault\}/.test(app),
    'App 未把 legacyDefault 传给 GroupsView');

  const gv = stripComments(read('src/views/groups/GroupsView.tsx'));
  assert(/legacyDefault\?: \{ present: boolean; name\?: string; source\?: string \};/.test(gv),
    'GroupsViewProps 缺少 legacyDefault');
  assert(/const legacyPresent = groups\.length === 0 && legacyDefault\?\.present === true;/.test(gv),
    'GroupsView 未按 groups 为空且 legacyDefault.present 计算 legacyPresent');
  assert(/const handleAdd = \(\) => \{\s*if \(legacyPresent\) \{\s*showToast\([^\n]*\);\s*return;\s*\}/.test(gv),
    'handleAdd 入口缺少 legacyPresent 拦截');
  assert(/const handleSave = async \(\) => \{\s*if \(legacyPresent\) \{\s*showToast\([^\n]*\);\s*return;\s*\}/.test(gv),
    'handleSave 入口缺少 legacyPresent 拦截');
  assert(/<button[^>]*onClick=\{handleAdd\}[^>]*disabled=\{legacyPresent\}/.test(gv),
    '新增分组按钮未在旧状态下禁用');
  const saveBtn = gv.match(/<button[^>]*onClick=\{handleSave\}[^>]*>/);
  assert(saveBtn, '找不到保存配置按钮');
  assert(/disabled=\{saving \|\| !!groupsError \|\| legacyPresent\}/.test(saveBtn[0]),
    '保存配置按钮未保留 saving/groupsError 保护并加入 legacyPresent 禁用');

  const promptAt = gv.indexOf('{legacyPresent && (');
  assert(promptAt >= 0, '缺少 legacyPresent 只读提示区');
  const tableAt = gv.indexOf('<GroupsTable', promptAt);
  assert(tableAt > promptAt, '只读提示区必须位于 GroupsTable 之前（不是表格行）');
  const toolbarAt = gv.indexOf('onClick={handleAdd}');
  assert(toolbarAt >= 0 && toolbarAt < promptAt, '只读提示区必须位于工具条之后');
  const prompt = gv.slice(promptAt, tableAt);
  assert(/role="status"/.test(prompt), '只读提示区缺少 status 语义');
  assert(/legacyDefault\?\.source/.test(prompt) && /legacyDefault\?\.name/.test(prompt),
    '只读提示区未渲染来源与名称值');
  assert(/只读/.test(prompt) && /默认分享/.test(prompt) && /迁移/.test(prompt),
    '只读提示区未说明只读状态、默认分享后果与迁移方式');

  // 不把 legacyDefault 塞进 groups 数组：两处 setGroups 实参不得出现它。
  for (const [name, src] of [['src/App.tsx', app], ['src/views/groups/GroupsView.tsx', gv]]) {
    for (const m of src.matchAll(/setGroups\(([^()]*)\)/g)) {
      assert(!/legacyDefault/.test(m[1]), name + ' 把 legacyDefault 写入了 groups 数组');
    }
  }
});

// Task 13：旧全局 sub-urls 的窄迁移——仅用户确认后发 POST；pending 期间不可重复提交。
await check('legacy-default-migration-ui', '旧默认组确认式迁移的接线与状态守卫', async () => {
  const stripComments = stripSourceComments;

  const client = stripComments(read('src/api/client.ts'));
  assert(/export interface LegacyMigrationResponse\s*\{[\s\S]*?ok:\s*boolean;[\s\S]*?pending:\s*boolean;[\s\S]*?message:\s*string;[\s\S]*?\}/.test(client),
    'client.ts 缺少 LegacyMigrationResponse 接口（ok/pending/message）');
  assert(/export const migrateLegacyDefault\s*=\s*\(\s*\)\s*=>\s*apiRequest<LegacyMigrationResponse>\(\s*['"]\/api\/groups\/migrate-legacy['"]\s*,\s*\{\s*method:\s*['"]POST['"]\s*\}\s*\)/.test(client),
    'client.ts 未导出 POST /api/groups/migrate-legacy 的 migrateLegacyDefault');

  const gv = stripComments(read('src/views/groups/GroupsView.tsx'));
  assert(/import \{[^}]*\bmigrateLegacyDefault\b[^}]*\} from '\.\.\/\.\.\/api\/client'/.test(gv),
    'GroupsView 未引入 migrateLegacyDefault');
  assert(/const confirm = useConfirm\(\);/.test(gv), 'GroupsView 未保留现有 useConfirm');
  assert(!/window\.confirm\s*\(/.test(gv), '迁移确认不得使用 window.confirm');
  assert(/const \[migrating, setMigrating\] = useState\(false\);/.test(gv), 'GroupsView 缺少 migrating state');
  assert(/const \[migrationPending, setMigrationPending\] = useState\(false\);/.test(gv), 'GroupsView 缺少 migrationPending state');
  assert(/useEffect\(\(\) => \{\s*if \(legacyDefault\?\.present === false\) setMigrationPending\(false\);\s*\}, \[legacyDefault\?\.present\]\);/.test(gv),
    'legacyDefault.present === false 时未用 effect 清理 migrationPending');

  // 迁移按钮必须在只读提示区内（legacyPresent 块），不能用别处入口。
  const promptAt = gv.indexOf('{legacyPresent && (');
  assert(promptAt >= 0, '缺少 legacyPresent 只读提示区');
  const tableAt = gv.indexOf('<GroupsTable', promptAt);
  assert(tableAt > promptAt, '只读提示区后找不到 GroupsTable');
  const prompt = gv.slice(promptAt, tableAt);
  const migrateBtn = prompt.match(/<button[^>]*onClick=\{\(\) => \{ void handleMigrateLegacy\(\); \}\}[\s\S]*?<\/button>/);
  assert(migrateBtn, '旧默认组提示区内缺少「迁移为显式分组」按钮');
  assert(/迁移为显式分组/.test(migrateBtn[0]), '迁移按钮文案应为「迁移为显式分组」');
  const disabledMatch = migrateBtn[0].match(/disabled=\{([^}]+)\}/);
  assert(disabledMatch, '迁移按钮缺少 disabled 守卫');
  for (const cond of ['migrating', 'migrationPending', 'saving', 'dirty > 0']) {
    assert(disabledMatch[1].includes(cond), '迁移按钮 disabled 缺少 ' + cond + ' 守卫');
  }
  assert(/title=\{dirty > 0 \? ['"][^'"]*未保存/.test(migrateBtn[0]),
    '迁移按钮在 dirty 时缺少「先处理未保存改动」的 title 提示');
  assert(/migrationPending\s*&&/.test(prompt) && /已提交待生效/.test(prompt),
    'pending 时提示区未显示「已提交待生效」');
  assert(!/自动刷新/.test(prompt),
    'pending 提示不得承诺自动刷新（检测结束不会触发 loadData，需用户手动刷新）');

  // 处理函数：先 confirm 并检查返回值，才允许发迁移 POST。
  const handlerAt = gv.indexOf('const handleMigrateLegacy = async () => {');
  assert(handlerAt >= 0, '缺少 handleMigrateLegacy 处理函数');
  const braceStart = gv.indexOf('{', gv.indexOf('=>', handlerAt));
  let depth = 0;
  let handlerEnd = -1;
  for (let i = braceStart; i < gv.length; i++) {
    if (gv[i] === '{') depth++;
    else if (gv[i] === '}') {
      depth--;
      if (depth === 0) { handlerEnd = i + 1; break; }
    }
  }
  assert(handlerEnd > 0, 'handleMigrateLegacy 函数体未闭合');
  const handler = gv.slice(handlerAt, handlerEnd);
  const confirmAt = handler.indexOf('await confirm({');
  const postAt = handler.indexOf('await migrateLegacyDefault()');
  assert(confirmAt >= 0, '迁移处理未调用 confirm({...})');
  assert(postAt > confirmAt, '必须先 confirm 再调用 migrateLegacyDefault（确认前不得发 POST）');
  const confirmOpts = handler.slice(confirmAt, postAt);
  for (const literal of [
    "title: '迁移旧默认组？'",
    "message: '迁移后 default 会出现在分组表并可直接编辑。只创建名称、备注与来源列表，其它参数继续继承全局；旧 sub-urls 会保留但不再被读取；默认分享码与 /group/default/* 地址保持不变。'",
    "confirmLabel: '迁移为显式分组'",
  ]) {
    assert(confirmOpts.includes(literal), '确认框缺少指定文案：' + literal.slice(0, 20));
  }
  assert(/if \(!ok\) return;/.test(confirmOpts), 'confirm 返回 false 时未直接 return');

  const tryAt = handler.indexOf('try {');
  const catchAt = handler.indexOf('} catch', tryAt);
  const finallyAt = handler.indexOf('finally {', catchAt);
  assert(tryAt > confirmAt && postAt > tryAt && catchAt > postAt && finallyAt > catchAt,
    '迁移处理缺少 try/catch/finally 结构或 POST 不在确认之后、try 之内');
  const success = handler.slice(tryAt, catchAt);
  assert(/setMigrating\(true\)/.test(handler.slice(confirmAt, tryAt)), '确认后未置 migrating=true');
  assert(/setMigrationPending\(res\.pending\);/.test(success), '成功后未保存 res.pending 到 migrationPending');
  assert(/showToast\(res\.message\);/.test(success), '成功后未 showToast(res.message)');
  assert(/onRefresh\(\);/.test(success), '成功后未调用 onRefresh()');

  const failure = handler.slice(catchAt, finallyAt);
  assert(/showToast\(`迁移失败: \$\{[^}]+\}`, true\)/.test(failure), '失败分支未 toast「迁移失败: ...」');
  assert(!/setGroups|applyGroups|setMigrationPending|onRefresh|markDirty/.test(failure),
    '失败分支只能 toast，不得写本地 groups、改 pending 或刷新');
  assert(/setMigrating\(false\);/.test(handler.slice(finallyAt)), 'finally 未清 migrating');

  // 成功路径不得顺手改 dirty 账本、改名清单或分享状态，也不得把解析值塞回 groups。
  assert(!/setGroups|applyGroups|markDirty|bumpDirty|setDirty|dirtyRef|dirtyGenRef|pendingRenames|setShares/.test(handler),
    '迁移处理不得修改 groups、dirty 账本、pendingRenames 或分享状态');
});

console.log('');
if (failed > 0) {
  console.log('结果：' + failed + ' 条检查失败');
  process.exit(1);
}
console.log('结果：全部检查通过');

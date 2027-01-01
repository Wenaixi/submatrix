#!/usr/bin/env node
// front-views P3 修复回归检查（2026-12-20 r1-frontend-views 的 FV-03 ~ FV-10）。
//
// 用法：node frontend/scripts/check-front-views-p3.mjs
//
// 与 check-front-fixes.mjs 同一形态：这些缺陷的共同点是「少了一层保护」，
// 没有独立的前端测试框架可用，因此直接断言源码里那层保护存在；
// 把修复改回去就会立刻失败。

import { readFileSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
// 纯逻辑直接 import 真实实现（Node 原生剥离 TS 类型），不复制第二份：
// 批量启停的最终集合与来源校验都在这里断言行为，组件结构仍按源码断言。
import * as model from '../src/views/groups/model.ts';
import * as sourceUtils from '../src/views/groups/sourceUtils.js';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const read = (rel) => readFileSync(join(root, rel), 'utf8');

let failed = 0;

function assert(cond, msg) {
  if (!cond) throw new Error(msg);
}

function check(id, desc, fn) {
  try {
    fn();
    console.log('PASS ' + id + ' ' + desc);
  } catch (e) {
    failed += 1;
    console.log('FAIL ' + id + ' ' + desc + ' :: ' + (e && e.message ? e.message : e));
  }
}

// FV-03：窄屏堆叠必须是显式声明，且只有带列名变量的表可以声明。
check('FV-03-stack-opt-in', '堆叠规则只作用于 .table-wrapper--stack', () => {
  const css = read('src/styles/index.css');
  const start = css.indexOf('@container (max-width: 720px)');
  assert(start >= 0, '找不到表格的容器查询');
  const open = css.indexOf('{', start);
  const close = css.indexOf('\n}', open);
  const cq = css.slice(open, close);
  assert(/\.table-wrapper--stack table/.test(cq), '堆叠规则未限定到 .table-wrapper--stack');
  assert(!/(^|\n)\s*\.table-wrapper table/.test(cq), '仍对所有 .table-wrapper 无条件堆叠');
  assert(/\.table-wrapper--stack thead \{ display: none; \}/.test(cq), '隐藏表头的规则未限定到显式堆叠');
});

check('FV-03-stack-consumers', '只有带列名变量的 GroupsTable 声明堆叠', () => {
  assert(/className="table-wrapper table-wrapper--stack"/.test(read('src/views/groups/GroupsTable.tsx')),
    'GroupsTable 未声明堆叠');
  for (const f of ['src/views/groups/GroupNodesPanel.tsx', 'src/views/groups/GroupSharesPanel.tsx']) {
    assert(!/table-wrapper--stack/.test(read(f)), f + ' 没有 --stack-label 却被声明为堆叠');
  }
});

// FV-04：proxyCount / available 的 0 是有效值，不能用 || 落到上一轮总数。
check('FV-04-zero-is-valid', '检测中的 0 不再被 || 换成上一轮旧值', () => {
  const src = read('src/views/MonitorView.tsx');
  assert(!/proxyCount \|\|/.test(src), 'proxyCount 仍用 || 取值');
  assert(!/available \|\|/.test(src), 'available 仍用 || 取值');
  assert(/status\?\.proxyCount \?\? 0/.test(src), '检测中未用 ?? 保留 0');
  assert(/\{totalShown\}/.test(src) && /\{availableShown\}/.test(src), 'HUD 未改用派生值');
});

// FV-S2：轮询失败不得静默吞掉，且两个接口各自处理（一个失败不丢另一个的成功结果）。
check('FV-S2-poll-allsettled', '轮询失败可见且不丢弃另一半成功结果', () => {
  const src = read('src/views/MonitorView.tsx');
  // 意图：两个接口并行、且一个失败不丢另一个的成功结果。
  // 实现改为 lib/compat.ts 的 allSettled（两者语义等价；原生的 ES2020 API
  // 在 Safari 13 / 旧 Android WebView 上不存在，走到那行就 TypeError）。
  assert(/allSettled\(\[getStatus\(\), getLogs\(\)\]\)/.test(src), '仍在用 Promise.all');
  assert(!/Promise\.allSettled\(/.test(src), '仍在直接调用 ES2020 的 Promise.allSettled');
  assert(!/catch \(e\) \{\s*\/\/ 静默/.test(src), '仍静默吞错');
  assert(/if \(sr\.status === 'fulfilled'\)/.test(src), '状态结果未单独处理');
  assert(/if \(lr\.status === 'fulfilled'\)/.test(src), '日志结果未单独处理');
  assert(/setPollFailed/.test(src), '没有失败提示状态');
});

// FV-05：fetch-proxy 三态在输入框里必须仍能表达。
check('FV-05-fetch-proxy-tristate', '清空输入回继承，强制直连有独立按钮', () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/set\(\{ fetch_proxy: v === '' \? null : v \}\)/.test(src), '清空输入未写回 null');
  assert(/set\(\{ fetch_proxy: '' \}\)/.test(src), '缺少强制直连按钮');
  assert(/set\(\{ fetch_proxy: null \}\)/.test(src), '缺少继承全局按钮');
});

// FV-06：页码渲染期夹取，筛选后不再出现「第 6 / 1 页」。
check('FV-06-page-clamp', 'page 在渲染期用 cur 夹取', () => {
  const src = read('src/views/AnalysisView.tsx');
  assert(/const cur = Math\.min\(page, pageCount - 1\)/.test(src), '缺少渲染期夹取');
  assert(/filtered\.slice\(cur \* PAGE/.test(src), '切片仍用未夹取的 page');
  assert(/第 \{cur \+ 1\} \/ \{pageCount\} 页/.test(src), '页码文案仍用未夹取的 page');
});

// FV-07：节点明细表的可访问名称与列关联。
check('FV-07-table-a11y', '节点明细表有 caption、列 scope 与 region', () => {
  const src = read('src/views/AnalysisView.tsx');
  assert(/<caption className="visually-hidden">/.test(src), '缺少 caption');
  assert(/scope="col"/.test(src), 'th 缺少 scope="col"');
  assert(/role="region" aria-label="节点明细"/.test(src), '外层缺少 region 与可访问名');
});

// FV-08：execCommand 兜底必须检查返回值。
check('FV-08-copy-fallback', '复制兜底失败时不再提示已复制', () => {
  const src = read('src/views/groups/GroupSharesPanel.tsx');
  const start = src.indexOf('const copy =');
  assert(start >= 0, '找不到 copy 函数');
  const fn = src.slice(start, src.indexOf('\n  };', start));
  assert(/if \(document\.execCommand\('copy'\)\)/.test(fn), '未检查 execCommand 返回值');
  assert(/showToast\('当前环境不支持自动复制，请手动选中', true\)/.test(fn), '失败分支未提示手动复制');
});

// FV-09：抽屉分区标题必须是标题元素。
check('FV-09-section-heading', 'Section 标题渲染为 h3', () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  const start = src.indexOf('function Section(');
  const end = src.indexOf('function Field(');
  assert(start >= 0 && end > start, '找不到 Section 组件');
  const section = src.slice(start, end);
  assert(/<h3/.test(section), '标题仍是 div');
  assert(/<\/h3>/.test(section), 'h3 未闭合');
});

// FV-10：注释不得声称代码会清空 check-interval。
check('FV-10-comment-matches-code', '调度注释与「保留间隔值」的实现一致', () => {
  const src = read('src/views/ConfigView.tsx');
  assert(!/并清空 check-interval/.test(src), '注释仍声称切时刻调度会清空 check-interval');
  const apply = src.slice(src.indexOf('const applySchedule'), src.indexOf('// 自定义模式显示草稿'));
  assert(/if \(!cron\)/.test(apply), '间隔只在 cron 为空时写回，注释应描述这一行为');
});

// front-views-2：批量启停必须与在途行内开关互斥；排空后在锁内应用结果并重建 ack 基线。
check('FV-BATCH-MUTEX-model', '批量启停的计划把所有组统一成目标值并重建 ack 基线', () => {
  const input = [
    { Name: 'a', Enabled: true },
    { name: 'b', enabled: false },
  ];
  const on = model.planBatchEnabled(input, true);
  assert(on.groups.every((g) => (g.Enabled ?? g.enabled) === true), '批量启用后仍有组是停用');
  assert(on.ack.size === 2 && [...on.ack.values()].every((v) => v === true), '启用后 ack 基线未按目标值重建');
  const off = model.planBatchEnabled(input, false);
  assert(off.groups.every((g) => (g.Enabled ?? g.enabled) === false), '批量停用后仍有组是启用');
  assert([...off.ack.values()].every((v) => v === false), '停用后 ack 基线不对');
  assert(input[0].Enabled === true, '纯函数不得原地修改入参');
});

check('FV-BATCH-MUTEX-source', '批量按钮先上锁再排空在途 toggle，锁内应用并重建 ack', () => {
  const src = read('src/views/groups/GroupsView.tsx');
  const start = src.indexOf('const handleBatchEnabled');
  assert(start >= 0, '缺少批量启停处理函数');
  const fn = src.slice(start, src.indexOf('\n  };', start));
  // 判据必须是「**赋值** savingRef.current = true」，不是「出现 savingRef.current」：
  // 函数开头的 `if (savingRef.current) { ... return }` 是一次读取，
  // 用 indexOf('savingRef.current') 会把它当成上锁，于是「上锁被挪到排空之后」
  // 这种真实顺序违规照样 PASS——本会话实测抓到过这个假绿。
  const lock = fn.search(/savingRef\.current\s*=\s*true/);
  // 排空在途 toggle 的锚点改用兼容层 settleAll（语义等价，避开 ES2020 API）。
  // 校验的仍是同一件事：先上锁、后等待。
  const drain = fn.indexOf('await settleAll(pending)');
  assert(lock >= 0, '批量处理未加保存锁');
  assert(drain > lock, '未先上锁再等待在途 toggle');
  assert(/const pending = Array\.from\(pendingTogglesRef\.current\)/.test(fn), '未取在途 toggle 快照');
  assert(/ackEnabledByGroup\.current = plan\.ack/.test(fn), '批量后未重建 ack 基线');
  assert(/applyGroups\(\(\) => plan\.groups\)/.test(fn), '批量结果未应用');
  assert(/handleBatchEnabled\(true\)/.test(src) && /handleBatchEnabled\(false\)/.test(src), '按钮未接到批量处理函数');
  assert(!/ackEnabledByGroup\.current\.clear\(\)/.test(src), '仍有「只清 ack 并本地改值」的旧写法');
});

// front-views-3：节点明细表补 caption，列名与表头一致。
check('FV-NODES-CAPTION', '节点明细表有与表头列名一致的 caption', () => {
  const src = read('src/views/groups/GroupNodesPanel.tsx');
  const cap = src.match(/<caption[^>]*>([^<]*)<\/caption>/);
  assert(cap, '缺少 caption');
  const head = src.match(/\{\[([^\]]+)\]\.map\(\(h\)/);
  assert(head, '找不到表头数组');
  const cols = [...head[1].matchAll(/'([^']+)'/g)].map((m) => m[1]);
  assert(cols.length >= 7, '表头列数异常');
  for (const col of cols) assert(cap[1].includes(col), `caption 缺列名 ${col}`);
});

// 按 JS/TS 词法剥离注释，保留普通/模板字符串与正则字面量的内容：
// 字符串里的 http://、/* ... */ 不是注释，注释掉的旧 const 与清单条目不得参与解析。
function stripTSComments(src) {
  let out = '';
  let i = 0;
  let prev = '';
  let prevWord = '';
  const regexPrefix = '([{,;:=!&|?+-*%^~';
  const regexWords = new Set([
    'return', 'case', 'in', 'of', 'typeof', 'instanceof', 'new',
    'delete', 'void', 'yield', 'await', 'else', 'do', 'throw',
  ]);
  while (i < src.length) {
    const ch = src[i];
    const next = src[i + 1];
    if (ch === '/' && next === '/') {
      const end = src.indexOf('\n', i + 2);
      if (end < 0) break;
      out += '\n';
      i = end + 1;
      continue;
    }
    if (ch === '/' && next === '*') {
      const end = src.indexOf('*/', i + 2);
      if (end < 0) break;
      out += ' ';
      i = end + 2;
      continue;
    }
    if (ch === '/' && (regexPrefix.includes(prev) || regexWords.has(prevWord))) {
      let j = i + 1;
      let inClass = false;
      let closed = false;
      while (j < src.length) {
        const c = src[j];
        if (c === '\\') { j += 2; continue; }
        if (c === '\n') break;
        if (c === '[') inClass = true;
        else if (c === ']') inClass = false;
        else if (c === '/' && !inClass) { j += 1; closed = true; break; }
        j += 1;
      }
      if (closed) {
        while (j < src.length && /[a-z]/i.test(src[j])) j += 1;
        out += src.slice(i, j);
        prev = 'x';
        prevWord = '';
        i = j;
        continue;
      }
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      const quote = ch;
      let j = i + 1;
      while (j < src.length) {
        if (src[j] === '\\') { j += 2; continue; }
        if (src[j] === quote) { j += 1; break; }
        j += 1;
      }
      out += src.slice(i, j);
      prev = quote;
      prevWord = '';
      i = j;
      continue;
    }
    out += ch;
    if (!/\s/.test(ch)) {
      if (/[A-Za-z0-9_$]/.test(ch)) {
        prevWord = /[A-Za-z0-9_$]/.test(prev) ? prevWord + ch : ch;
      } else {
        prevWord = '';
      }
      prev = ch;
    }
    i += 1;
  }
  return out;
}

// 剥离器自检：字符串里的注释样文本必须原样保留，真实注释必须移除。
{
  const probe = stripTSComments([
    "const a = 'http://label/*keep*/'; // drop-line",
    'const b = `//keep ${1}`;',
    'const c = /a\\/\\/b/; /* drop-block */',
  ].join('\n'));
  assert(probe.includes("'http://label/*keep*/'"), '注释剥离器误伤普通字符串');
  assert(probe.includes('`//keep ${1}`'), '注释剥离器误伤模板字符串');
  assert(probe.includes('/a\\/\\/b/'), '注释剥离器误伤正则字面量');
  assert(!probe.includes('drop-line') && !probe.includes('drop-block'), '注释剥离器未移除注释');
}

// 解析 TSX 中形如 const NAME = [ { key: '...', label: '...' }, ... ]; 的有序清单。
// 只提取真实的 { key, label } 对象，不靠整文件子串搜索，避免假通过。
function extractOrderedKeyLabels(rel, name) {
  const src = stripTSComments(read(rel));
  const start = src.match(new RegExp(`const\\s+${name}\\s*=\\s*\\[`));
  assert(start, `找不到 ${name}`);
  const begin = start.index + start[0].length;
  const end = src.indexOf('];', begin);
  assert(end >= 0, `${name} 缺少数组结束`);
  const body = src.slice(begin, end);
  const items = [...body.matchAll(/\{\s*key:\s*'([^']*)'\s*,\s*label:\s*'([^']*)'\s*\}/g)]
    .map((m) => ({ key: m[1], label: m[2] }));
  const declared = (body.match(/\bkey\s*:/g) || []).length;
  assert(items.length > 0 && items.length === declared,
    `${name} 解析不完整：key 声明 ${declared} 项，解析成功 ${items.length} 项`);
  return items;
}

function assertOrderedKeyLabels(id, actual, expected) {
  assert(actual.length === expected.length,
    `${id} 条目数不同：期望 ${expected.length}，实际 ${actual.length}`);
  const seen = new Set();
  for (const item of actual) {
    assert(!seen.has(item.key), `${id} 出现重复 key：${item.key}`);
    seen.add(item.key);
  }
  for (let i = 0; i < expected.length; i += 1) {
    const a = actual[i];
    const e = expected[i];
    assert(a.key === e.key, `${id} 第 ${i + 1} 项 key 不同：期望 ${e.key}，实际 ${a.key}`);
    assert(a.label === e.label,
      `${id} 第 ${i + 1} 项 ${e.key} 的 label 不同：期望「${e.label}」，实际「${a.label}」`);
  }
}

// front-views-4：导出清单必须与手写九项的顺序和 label 逐项一致。
check('FV-EXPORT-LIST', '前端导出清单 FORMATS 与手写九项顺序和 label 逐项一致', () => {
  const expected = [
    { key: 'mihomo.yaml', label: 'Clash / mihomo' },
    { key: 'all.yaml', label: '纯节点池' },
    { key: 'all-raw.yaml', label: '全量原始（含被过滤协议）' },
    { key: 'surge.conf', label: 'Surge' },
    { key: 'loon.conf', label: 'Loon' },
    { key: 'qx.conf', label: 'Quantumult X' },
    { key: 'singbox.json', label: 'sing-box' },
    { key: 'stash.yaml', label: 'Stash' },
    { key: 'egern.yaml', label: 'Egern' },
  ];
  const actual = extractOrderedKeyLabels('src/views/groups/ExportDialog.tsx', 'FORMATS');
  assertOrderedKeyLabels('FV-EXPORT-LIST', actual, expected);
  assert(!actual.some((x) => x.key === 'history.yaml'), 'FORMATS 不得列出 history.yaml');
});

// Task 19：分享清单必须与手写九项的顺序和 label 逐项一致，且拒绝 history.yaml。
check('FV-SHARE-LIST', '前端分享清单 SHARE_FILES 与手写九项顺序和 label 逐项一致', () => {
  const expected = [
    { key: 'mihomo.yaml', label: '规则 + 节点（Clash / Mihomo）' },
    { key: 'stash.yaml', label: 'Stash' },
    { key: 'all.yaml', label: '纯节点池（all.yaml）' },
    { key: 'all-raw.yaml', label: '全量原始（含被过滤协议）' },
    { key: 'surge.conf', label: 'Surge' },
    { key: 'loon.conf', label: 'Loon' },
    { key: 'qx.conf', label: 'Quantumult X' },
    { key: 'singbox.json', label: 'sing-box' },
    { key: 'egern.yaml', label: 'Egern' },
  ];
  const actual = extractOrderedKeyLabels('src/views/groups/GroupSharesPanel.tsx', 'SHARE_FILES');
  assertOrderedKeyLabels('FV-SHARE-LIST', actual, expected);
  assert(!actual.some((x) => x.key === 'history.yaml'), 'SHARE_FILES 不得列出 history.yaml');
});

// front-views-5：明文 HTTP 下复制必须判空并回退 execCommand，且检查返回值。
check('FV-CLIPBOARD-FALLBACK', 'SourceBlocks 复制有判空与 execCommand 兜底', () => {
  const src = read('src/views/groups/SourceBlocks.tsx');
  const start = src.indexOf('const copyUrl =');
  assert(start >= 0, '找不到 copyUrl');
  const fn = src.slice(start, src.indexOf('\n  };', start));
  const guard = fn.indexOf('if (navigator.clipboard)');
  const call = fn.indexOf('navigator.clipboard.writeText');
  assert(guard >= 0, '未判空 navigator.clipboard');
  assert(call > guard, '判空之前就调用了 clipboard');
  assert(/document\.createElement\('input'\)/.test(fn), '缺少隐藏 input 兜底');
  assert(/if \(document\.execCommand\('copy'\)\)/.test(fn), '未检查 execCommand 返回值');
  assert(/inp\.remove\(\)/.test(fn), '兜底 input 未清理');
  assert(/手动选中/.test(fn), '失败分支未提示手动复制');
});

// front-views-6：前端预校验必须覆盖后端的保留设备名、大小写判重与 URL scheme。
check('FV-VALIDATE-PARITY-name', '组名校验覆盖 Windows 保留名与大小写不敏感判重', () => {
  assert(model.validateGroupName('CON', [], 0), 'CON 未被拒绝');
  assert(model.validateGroupName('con', [], 0), '小写 con 未被拒绝');
  assert(model.validateGroupName('COM1', [], 0), 'COM1 未被拒绝');
  assert(model.validateGroupName('console', [], 0) === null, 'console 被误判为保留名');
  assert(model.validateGroupName('MTF', [{ Name: 'mtf' }], -1), '只有大小写不同的重名未被拒绝');
  assert(model.validateGroupName('ok-1', [], 0) === null, '合法组名被拒绝');
});

check('FV-VALIDATE-PARITY-url', '订阅链接校验复用 isValidSubUrl 并拦下必然 400 的行', () => {
  assert(sourceUtils.validateGroupUrlList(['ftp://x']), 'ftp:// 未被拒绝');
  assert(sourceUtils.validateGroupUrlList(['localhost:1234']), 'localhost:1234 未被拒绝');
  assert(sourceUtils.validateGroupUrlList(['https://example.com/sub?token=1']) === '', '合法 https 被拒绝');
  assert(sourceUtils.validateGroupUrlList(['/group/free-a/all.yaml']) === '', '合法站内引用被拒绝');
  assert(sourceUtils.validateGroupUrlList(['/group/free-a/history.yaml']), 'history.yaml 站内引用应被拒绝');
  const gv = read('src/views/groups/GroupsView.tsx');
  assert(/validateGroupUrlList\(getGroupUrls\(latestGroups\[i\]\)\)/.test(gv), '保存预校验未接 URL 校验');
  const drawer = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/validateGroupUrlList\(cleanUrls\)/.test(drawer), '抽屉保存未接 URL 校验');
});

check('FV-VALIDATE-PARITY-reserved', '前端保留名清单与 app/server.go 的权威清单一致', () => {
  const modelSrc = read('src/views/groups/model.ts');
  const s = modelSrc.indexOf('const WINDOWS_RESERVED_NAMES');
  assert(s >= 0, '找不到前端保留名常量');
  const farr = modelSrc.slice(s, modelSrc.indexOf(']);', s));
  const front = new Set([...farr.matchAll(/'([A-Z0-9]+)'/g)].map((m) => m[1]));
  const go = read('../app/server.go');
  const gs = go.indexOf('var windowsReservedNames = map[string]bool{');
  assert(gs >= 0, '找不到后端保留名清单');
  const garr = go.slice(gs, go.indexOf('\n}', gs));
  const back = new Set([...garr.matchAll(/"([A-Z0-9]+)":\s*true/g)].map((m) => m[1]));
  assert(back.size >= 20, '后端清单解析异常');
  for (const n of back) assert(front.has(n), `前端缺保留名 ${n}`);
  for (const n of front) assert(back.has(n), `前端多出保留名 ${n}`);
});

// front-views-7：默认块列表的注释不再写死数字，防止默认值调整后再次漂移。
check('FV-DEFAULT-BLOCKS-COMMENT', '默认块列表的注释不再写死「七块」', () => {
  const files = [
    'src/views/groups/namingPreviewCore.js',
    'src/views/groups/namingPreview.ts',
    'src/views/groups/model.ts',
    'src/views/groups/GroupDetailDrawer.tsx',
    'scripts/check-naming-preview.mjs',
    'scripts/check-front-fixes.mjs',
    '../app/config_migrate.go',
  ];
  for (const f of files) assert(!read(f).includes('七块'), f + ' 仍写「七块」');
});

// glue-10（前端部分）：全局探测参数的表单入口已删除，组级配置是唯一生效入口。
check('GLUE-10-global-probe-fields', 'ConfigView 不再提供全局探测参数表单项', () => {
  const src = read('src/views/ConfigView.tsx');
  for (const k of ['download-timeout', 'download-mb', 'media-check-timeout']) {
    assert(!src.includes(`key: '${k}'`), `仍有全局表单项 ${k}`);
  }
  assert(src.includes("key: 'concurrent'"), '误删了并发数表单项');
});

console.log('');
if (failed > 0) {
  console.log('结果：' + failed + ' 条检查失败');
  process.exit(1);
}
console.log('结果：全部检查通过');

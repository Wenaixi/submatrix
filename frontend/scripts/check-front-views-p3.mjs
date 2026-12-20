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
  const start = css.indexOf('@container (width < 720px)');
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

console.log('');
if (failed > 0) {
  console.log('结果：' + failed + ' 条检查失败');
  process.exit(1);
}
console.log('结果：全部检查通过');

#!/usr/bin/env node
// 前端性能回归检查（2026-12-20 perf1-front-views）。
//
// 用法：node frontend/scripts/check-perf-front-views.mjs
//
// 与 check-front-fixes.mjs / check-front-views-p3.mjs 同一形态：本仓没有前端
// 测试框架，这批改动的共同点是「少了一层缓存/门控」，直接断言源码里那层保护
// 存在即可；把 useMemo、防抖或空航线守卫改回去就会立刻失败。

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

// ---------- 抽屉派生值缓存 + 关闭态不渲染正文 ----------
check('perf-01-drawer-memo', '抽屉派生值走 useMemo，关闭态不渲染正文', () => {
  const src = read('src/views/groups/GroupDetailDrawer.tsx');
  assert(/const effectiveBlocks: EditorBlock\[\] = useMemo\(/.test(src), 'effectiveBlocks 未缓存');
  for (const v of ['previewNodes', 'editorLine', 'tagInfo', 'previewFields', 'baselineDraft', 'dirty']) {
    assert(new RegExp('const ' + v + '[^=]*= useMemo\\(').test(src), v + ' 未缓存');
  }
  assert(/JSON\.parse\(baseline\)/.test(src) && !/const baselineDraft: GroupItem \| null = baseline \?/.test(src),
    'JSON.parse(baseline) 仍在渲染期裸算');
  assert(/\{open && \(<>/.test(src), '正文未按 open 门控');
  // dialog 本体必须保留：门控只能在 dialog 内部，不能在组件出口 return null。
  assert(!/if \(!open\) return null/.test(src), '不得卸载 dialog 本体');
});

// ---------- 节点明细：聚合/筛选缓存 + 关键词防抖 ----------
check('perf-02-nodes-panel-memo', '组内节点面板过滤缓存且关键词防抖', () => {
  const src = read('src/views/groups/GroupNodesPanel.tsx');
  assert(/const aggregate[dD]?[sS]ources = useMemo\(/.test(src), '来源聚合未缓存');
  assert(/const filtered = useMemo\(/.test(src), '过滤未缓存');
  assert(/setTimeout\(\(\) => setDebouncedKeyword\(keyword\), 200\)/.test(src), '关键词未防抖 200ms');
  assert(/\[nodes, stateFilter, sourceFilter, debouncedKeyword\]/.test(src), '过滤依赖仍用未防抖的 keyword');
});

check('perf-03-analysis-nodes-memo', '分析页节点明细过滤缓存且关键词防抖', () => {
  const src = read('src/views/AnalysisView.tsx');
  assert(/const filtered = useMemo\(/.test(src), '过滤未缓存');
  assert(/setTimeout\(\(\) => setDebouncedKeyword\(keyword\), 200\)/.test(src), '关键词未防抖 200ms');
  assert(/\[selectedGroup, stateFilter, debouncedKeyword\]/.test(src), '翻页重置仍依赖未防抖的 keyword');
});

// ---------- 世界地图：字体/网格缓存 + 空航线不空转 ----------
check('perf-04-worldmap-frame-cost', '字体与网格各缓存一次，空航线不启动循环', () => {
  const src = read('src/components/WorldMap.tsx');
  assert(/const ensureGridLayer = \(isDark: boolean\) =>/.test(src), '缺少网格离屏缓存');
  assert(/ctx\.drawImage\(gridCanvas, 0, 0, W, H\)/.test(src), '主画布未合成网格层');
  assert(/const ensureFont = \(isDark: boolean\) =>/.test(src), '缺少字体栈缓存');
  assert(/ctx\.font = ensureFont\(isDark\)/.test(src), '绘制未使用缓存字体');
  // 字体只能在缓存函数里量一次，绝不能回到每帧/每航线。
  const hits = [...src.matchAll(/getComputedStyle\(/g)];
  assert(hits.length === 1, 'getComputedStyle 出现 ' + hits.length + ' 次，应只有缓存函数一处');
  assert(/if \(arcs\.length === 0\) \{\s*\n\s*animId = null;\s*\n\s*rafRunning = false;\s*\n\s*return;/.test(src),
    'draw 续帧段缺少空航线守卫');
  assert(/if \(!reducedMotion && arcs\.length > 0\) \{/.test(src), '启动时仍在空航线下起循环');
});

console.log('');
if (failed > 0) {
  console.log('结果：' + failed + ' 条检查失败');
  process.exit(1);
}
console.log('结果：全部检查通过');

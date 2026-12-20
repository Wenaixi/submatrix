#!/usr/bin/env node
// 前端性能回归检查（2026-12-20 perf1-front-core）。
//
// 用法：node frontend/scripts/check-perf-front-core.mjs
//
// 与 check-front-fixes.mjs / check-perf-front-views.mjs 同一形态：本仓没有前端
// 测试框架，这批改动的共同点是「少了一层拆分/缓存/门控」，直接断言源码里那层
// 保护存在即可；把懒加载、memo、active 门控或配置缓存改回去就会立刻失败。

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

// ---------- 1. Monitor/Analysis 懒加载 ----------
check('perf-core-01-lazy-views', 'Monitor/Analysis 走 React.lazy，不再静态进首屏', () => {
  const src = read('src/App.tsx');
  assert(/const MonitorView = lazy\(\(\) => import\('\.\/views\/MonitorView'\)/.test(src), 'MonitorView 未懒加载');
  assert(/const AnalysisView = lazy\(\(\) => import\('\.\/views\/AnalysisView'\)/.test(src), 'AnalysisView 未懒加载');
  assert(/import React, \{[^}]*lazy[^}]*Suspense[^}]*\} from 'react'/.test(src), '未从 react 引入 lazy/Suspense');
  assert(!/import \{ MonitorView \} from '\.\/views\/MonitorView'/.test(src), 'MonitorView 仍是静态导入');
  assert(!/import \{ AnalysisView \} from '\.\/views\/AnalysisView'/.test(src), 'AnalysisView 仍是静态导入');
  const render = src.slice(src.indexOf('<Suspense'), src.indexOf('</Suspense>'));
  assert(render.includes("{activeTab === 'monitor' && <MonitorView />}"), 'Monitor 未在 Suspense 内');
  assert(render.includes("{activeTab === 'analysis' && <AnalysisView />}"), 'Analysis 未在 Suspense 内');
});

// ---------- 2. 遥测轮询与常驻视图解耦 ----------
check('perf-core-02-memo-stable-callbacks', '常驻视图 memo 且回调 useCallback 稳定', () => {
  const src = read('src/App.tsx');
  assert(/const MemoGroupsView = React\.memo\(GroupsView\);/.test(src), 'GroupsView 未 memo');
  assert(/const MemoConfigView = React\.memo\(ConfigView\);/.test(src), 'ConfigView 未 memo');
  assert(/const loadData = useCallback\(async \(\) => \{/.test(src), 'loadData 未 useCallback');
  assert(/const handleGroupsDirty = useCallback\(/.test(src), 'handleGroupsDirty 未 useCallback');
  assert(/const handleConfigDirty = useCallback\(/.test(src), 'handleConfigDirty 未 useCallback');
  // 渲染必须用 memo 后的组件，否则 memo 白写
  assert(/<MemoGroupsView/.test(src) && /<MemoConfigView/.test(src), '渲染仍用未 memo 的组件');
});

// ---------- 3. 统计轮询只在当前页运行 ----------
check('perf-core-03-stats-active-gate', '非当前页暂停统计轮询，回到本页立即补一次', () => {
  const app = read('src/App.tsx');
  assert(/active=\{activeTab === 'groups'\}/.test(app), 'App 未把 active 传给 GroupsView');
  const src = read('src/views/groups/GroupsView.tsx');
  assert(/active: boolean;/.test(src), 'props 未声明 active');
  const start = src.indexOf('const loadStats');
  const effect = src.slice(src.lastIndexOf('useEffect', start), src.indexOf('}, [active]);', start));
  assert(/if \(!active\) return;/.test(effect), '非当前页仍会启动轮询');
  assert(/void loadStats\(\);/.test(effect), '回到本页未立即补一次');
  assert(/\}, \[active\]\);/.test(src), 'effect 未以 active 为依赖');
});

// ---------- 4. loadData 并行 ----------
check('perf-core-04-parallel-load', '三个互不依赖的接口并行发出，保留 seq 与脏保护', () => {
  const src = read('src/App.tsx');
  const start = src.indexOf('const loadData = useCallback');
  const fn = src.slice(start, src.indexOf('}, []);', start));
  assert(/await Promise\.all\(\[/.test(fn), '未使用 Promise.all');
  const all = fn.slice(fn.indexOf('Promise.all(['), fn.indexOf(']);', fn.indexOf('Promise.all([')));
  for (const call of ['getGroups()', 'getStatus()', 'getAnalysisReport()']) {
    assert(all.includes(call), call + ' 不在并行块内');
  }
  assert(/const isStale = \(\) => seq !== loadSeqRef\.current;/.test(fn), 'seq 判旧逻辑丢失');
  assert(/if \(!groupsDirtyRef\.current\) setGroups\(gRes\.groups \|\| \[\]\);/.test(fn), '脏保护被改掉');
  assert(/if \(!isStale\(\)\) loadInflightRef\.current = false;/.test(fn), '在途标记清理逻辑丢失');
});

// ---------- 5. /api/config 重复请求 ----------
check('perf-core-05-config-cache', '配置请求短缓存 + 并发合并，重载显式绕过', () => {
  const client = read('src/api/client.ts');
  assert(/const CONFIG_CACHE_TTL_MS = 30_000;/.test(client), '缺少缓存 TTL');
  assert(/let configCache: \{ content: string; at: number \} \| null = null;/.test(client), '缺少结果缓存');
  assert(/let configInflight: Promise<ConfigResponse> \| null = null;/.test(client), '缺少并发合并');
  assert(/if \(!opts\.force && configInflight\) return configInflight;/.test(client), '并发请求未合并');
  assert(/configCache = \{ content, at: Date\.now\(\) \};/.test(client), '保存成功后未更新缓存');
  // GroupsView 仍应只有一次 getConfig() 调用（缓存放在 client 层，不在视图里加逻辑）
  const gv = read('src/views/groups/GroupsView.tsx');
  assert((gv.match(/getConfig\(\)/g) || []).length === 1, 'GroupsView 的 getConfig 调用数变了');
  const cfg = read('src/views/ConfigView.tsx');
  assert(/const loadConfig = async \(force = false\) =>/.test(cfg), 'loadConfig 未支持 force');
  assert(/loadConfig\(true\);/.test(cfg), '「重载」未显式绕过缓存');
});

console.log('');
if (failed > 0) {
  console.log('结果：' + failed + ' 条检查失败');
  process.exit(1);
}
console.log('结果：全部检查通过');

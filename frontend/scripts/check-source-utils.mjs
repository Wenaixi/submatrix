// 订阅来源纯函数的真实断言：直接 import sourceUtils.js。
import {
  stripSourceKey, sourceMatches, findSourceStat, parseSourceImport,
  aggregateNodeSources, sourceShort, mergeSourceStats,
  runSourceError, sourceErrorLines,
} from '../src/views/groups/sourceUtils.js';

let passed = 0;
let failed = 0;
function check(label, actual, expected) {
  const a = JSON.stringify(actual);
  const e = JSON.stringify(expected);
  if (a === e) {
    passed++;
    console.log(`  ✓ ${label}`);
  } else {
    failed++;
    console.log(`  ✗ ${label}\n      期望: ${e}\n      实际: ${a}`);
  }
}

console.log('订阅来源对照纯函数检查');

check('stripSourceKey 去掉查询串与 userinfo、保留 fragment',
  stripSourceKey('https://user:pass@sub.example.com/a.yaml?token=secret#tag'),
  'https://sub.example.com/a.yaml#tag');
check('stripSourceKey 空白输入返回空串', stripSourceKey('   '), '');

check('sourceMatches：带 token 的绝对链接与净来源一致',
  sourceMatches('https://example.com/sub?token=secret', 'https://example.com/sub'), true);
check('sourceMatches：站内相对引用与公网产物地址一致',
  sourceMatches('/group/free-a/all.yaml', 'https://sub-s.example.com/group/free-a/all.yaml'), true);
check('sourceMatches：相对引用带 token 也能匹配',
  sourceMatches('/group/free-a/all.yaml?token=abc', 'https://sub-s.example.com/group/free-a/all.yaml'), true);
check('sourceMatches：不同组的相对引用不匹配',
  sourceMatches('/group/free-a/all.yaml', 'https://sub-s.example.com/group/free-b/all.yaml'), false);
check('sourceMatches：路径不同不匹配',
  sourceMatches('https://example.com/a', 'https://example.com/b'), false);
check('sourceMatches：主机不同不匹配',
  sourceMatches('https://a.example.com/sub', 'https://b.example.com/sub'), false);
check('sourceMatches：空值不匹配', [sourceMatches('', 'https://a'), sourceMatches('https://a', '')], [false, false]);
check('sourceMatches：local 来源不当作 URL 匹配',
  sourceMatches('https://example.com/sub', 'local://g1'), false);
check('sourceMatches：普通绝对链接忽略两端空白',
  sourceMatches('  https://example.com/sub  ', 'https://example.com/sub'), true);
check('sourceMatches：fragment 保持参与比对（后端 stripQuery 保留 fragment）',
  [sourceMatches('https://example.com/sub?a=1#tag', 'https://example.com/sub#tag'), sourceMatches('https://example.com/sub?a=1#other', 'https://example.com/sub#tag')],
  [true, false]);

const stats = [
  { source: 'https://example.com/sub', total: 3, alive: 2, skipped: 1, slow: 0 },
  { source: 'https://host.example/group/a/all.yaml', total: 1, alive: 1, skipped: 0, slow: 0 },
];
check('findSourceStat 按净地址匹配带 token 的配置链接',
  findSourceStat('https://example.com/sub?token=x', stats)?.alive, 2);
check('findSourceStat 支持相对引用匹配',
  findSourceStat('/group/a/all.yaml', stats)?.total, 1);
check('findSourceStat 未命中返回 undefined',
  findSourceStat('https://unknown.example/x', stats), undefined);

const emptyImport = parseSourceImport('  \n\n');
check('导入：全空输入报错且不添加',
  [emptyImport.error !== '', emptyImport.added.length], [true, 0]);
const oneImport = parseSourceImport('https://a.example/sub\n\nhttps://b.example/sub?token=x');
check('导入：每行一个，忽略空行',
  oneImport, { inputCount: 2, added: ['https://a.example/sub', 'https://b.example/sub?token=x'], duplicates: [], invalid: [], error: '' });
const dupImport = parseSourceImport('https://a.example/sub?token=1\nhttps://a.example/sub?token=2\n/group/g/all.yaml', ['https://a.example/sub']);
check('导入：按净来源去重（输入内重复与已存在都跳过）',
  [dupImport.added, dupImport.duplicates, dupImport.error],
  [['/group/g/all.yaml'], ['https://a.example/sub?token=1', 'https://a.example/sub?token=2'], '']);
const dupRel = parseSourceImport('/group/a/all.yaml', ['https://sub.example.com/group/a/all.yaml?token=x']);
check('导入：相对引用与已有绝对链接视为重复',
  [dupRel.added, dupRel.duplicates.length], [[], 1]);
const badImport = parseSourceImport('https://ok.example/sub\nftp://bad.example/x\nss://not-a-sub-url');
check('导入：含非法协议时整体拒绝并指出行号',
  [badImport.added.length, badImport.error.includes('第 2 行'), badImport.error.includes('第 3 行')], [0, true, true]);
const relativeBad = parseSourceImport('/other/path');
check('导入：站内引用只接受 /group/ 开头',
  [relativeBad.added.length, relativeBad.error !== ''], [0, true]);
const plainBad = parseSourceImport('example.com/sub');
check('导入：裸域名不是合法订阅链接',
  [plainBad.added.length, plainBad.error !== ''], [0, true]);
for (const [label, bad] of [
  ['无主机 https://', 'https://'],
  ['冒号端口无主机', 'http://:8199/x'],
  ['回环 127.0.0.1', 'http://127.0.0.1:8199/sub'],
  ['回环 localhost', 'http://localhost/sub'],
  ['回环 0.0.0.0', 'http://0.0.0.0/sub'],
  ['回环 ::1', 'http://[::1]/sub'],
  ['相对引用禁止 history', '/group/a/history.yaml'],
  ['相对引用缺组名', '/group//all.yaml'],
]) {
  const r = parseSourceImport(bad);
  check('导入校验拒绝：' + label, [r.added.length, r.error !== ''], [0, true]);
}
check('导入校验接受：站内合法产物引用（带查询与片段）',
  parseSourceImport('/group/a/all-raw.yaml?x=1#tag').added,
  ['/group/a/all-raw.yaml?x=1#tag']);
check('sourceMatches：相对引用的 fragment 不同不算同一来源',
  [
    sourceMatches('/group/a/all.yaml#one', 'https://sub.example.com/group/a/all.yaml#one'),
    sourceMatches('/group/a/all.yaml#two', 'https://sub.example.com/group/a/all.yaml#one'),
    sourceMatches('/group/a/all.yaml?token=x#two', 'https://sub.example.com/group/a/all.yaml#two'),
    sourceMatches('/group/a/all.yaml', 'https://sub.example.com/group/a/all.yaml#one'),
  ],
  [true, false, true, false]);
check('导入去重：相对引用不同 fragment 不判重复',
  parseSourceImport('/group/a/all.yaml#one\n/group/a/all.yaml#two', ['/group/a/all.yaml#one']).added,
  ['/group/a/all.yaml#two']);
const merged = mergeSourceStats(
  [{ source: 'https://a.example/sub', total: 2, alive: 1, skipped: 1, slow: 0, protocols: { vless: 2 } }],
  [
    { source: 'https://a.example/sub', total: 99, alive: 99, skipped: 0, slow: 0 },
    { source: 'https://zero.example/sub', total: 0, alive: 0, skipped: 0, slow: 0 },
  ],
);
check('mergeSourceStats：保留节点聚合统计在前，追加未出现的配置来源（含零节点）',
  merged.map(s => [s.source, s.total, s.alive]),
  [['https://a.example/sub', 2, 1], ['https://zero.example/sub', 0, 0]]);
check('mergeSourceStats：无配置来源时等于节点聚合', mergeSourceStats([], aggregateNodeSources([])), []);

const agg = aggregateNodeSources([
  { state: 'alive', type: 'vless', source: 'https://a.example/sub' },
  { state: 'alive', type: 'vless', source: 'https://a.example/sub' },
  { state: 'skipped', type: 'ss', source: 'https://a.example/sub' },
  { state: 'slow', type: 'trojan', source: 'https://b.example/sub' },
  { state: 'alive', type: 'ss' }, // 旧数据无 source：忽略
  { state: 'weird', type: 'ss', source: 'https://a.example/sub' }, // 未知状态归 skipped，保持 total
]);
check('aggregateNodeSources 按首现顺序汇总并保 total 不变式',
  agg, [
    {
      source: 'https://a.example/sub', total: 4, alive: 2, skipped: 2, slow: 0,
      protocols: { vless: 2, ss: 2 },
    },
    {
      source: 'https://b.example/sub', total: 1, alive: 0, skipped: 0, slow: 1,
      protocols: { trojan: 1 },
    },
  ]);
check('aggregateNodeSources 空输入返回空数组', aggregateNodeSources([]), []);
check('sourceShort：本地导入与 URL 简写',
  [sourceShort('local://g1'), sourceShort('https://sub.example.com/group/a/all.yaml?token=x'), sourceShort('')],
  ['本地导入', 'sub.example.com/group/a/all.yaml', '']);

// mergeSourceStats 必须把 extra 的 error 并进已有来源，且不能污染 primary。
//
// 实测过的缺口：primary 是按节点载荷聚合的，天然没有 error；extra 来自
// /api/groups/stats，拉取失败原因只在那里。原实现「已存在就整条跳过」，
// 于是节点面板的来源卡片永远看不到「拉取失败：连接超时」，而抽屉列表里有——
// 同一份数据两处表现不一致。
check('mergeSourceStats：已存在来源也要并上 extra 的 error', (() => {
  const nodes = [{ source: 'https://a.example/x', state: 'skipped' },
                 { source: 'https://a.example/x', state: 'skipped' }];
  const primary = aggregateNodeSources(nodes);
  const extra = [{ source: 'https://a.example/x', total: 0, alive: 0, skipped: 0, slow: 0, error: '连接超时' }];
  const out = mergeSourceStats(primary, extra);
  return { error: out[0].error, total: out[0].total };
})(), { error: '连接超时', total: 2 });

// 计数必须仍来自 primary：extra 的 0 不能把聚合出的真实总数覆盖掉。
check('mergeSourceStats：error 合并但不覆盖 primary 的计数', (() => {
  const primary = [{ source: 'https://a.example/x', total: 3, alive: 1, skipped: 2, slow: 0 }];
  const extra = [{ source: 'https://a.example/x', total: 0, alive: 0, skipped: 0, slow: 0, error: 'HTTP 404' }];
  const out = mergeSourceStats(primary, extra);
  return [out[0].total, out[0].alive, out[0].error];
})(), [3, 1, 'HTTP 404']);

// 写时复制：primary 不能被就地改写，否则 useMemo 缓存会残留旧 error。
// 场景：本轮失败 → 下一轮失败消失，同一份 primary 复用时不得再带 error。
check('mergeSourceStats：写时复制，primary 不被污染且失败消失后无残留', (() => {
  const primary = [{ source: 'https://a.example/x', total: 1, alive: 0, skipped: 1, slow: 0 }];
  const first = mergeSourceStats(primary, [{ source: 'https://a.example/x', error: '超时' }]);
  const second = mergeSourceStats(primary, [{ source: 'https://a.example/x' }]);
  return {
    primaryClean: primary[0].error === undefined,
    firstHasError: first[0].error === '超时',
    secondClean: second[0].error === undefined,
  };
})(), { primaryClean: true, firstHasError: true, secondClean: true });

// Task 7：本轮来源错误按净键对齐，且只读传入的这一组来源；上次完成错误由独立字段提供。
check('runSourceError：按净键匹配并忽略配置链接里的 token',
  runSourceError([{ source: 'https://a/x', error: '本轮超时' }], 'https://a/x?token=x'),
  '本轮超时');
check('runSourceError：相对引用与已展开的绝对来源仍能对齐',
  runSourceError([{ source: 'https://sub.example.com/group/a/all.yaml', error: 'HTTP 502' }], '/group/a/all.yaml?token=x'),
  'HTTP 502');
check('runSourceError：找不到来源、空错误或缺省输入都返回空串',
  [
    runSourceError([{ source: 'https://a/x', error: '本轮超时' }], 'https://b/x'),
    runSourceError([{ source: 'https://a/x', error: '   ' }], 'https://a/x'),
    runSourceError([{ source: 'https://a/x' }], 'https://a/x'),
    runSourceError(undefined, 'https://a/x'),
    runSourceError([{ source: 'https://a/x', error: '本轮超时' }], ''),
  ],
  ['', '', '', '', '']);
check('runSourceError：两个组同净键的输入互不引用，且不修改传入列表', (() => {
  const runA = [{ source: 'https://same.example/x', error: 'A 组本轮失败' }];
  const runB = [{ source: 'https://same.example/x', error: 'B 组本轮失败' }];
  const firstA = runSourceError(runA, 'https://same.example/x?token=a');
  const firstB = runSourceError(runB, 'https://same.example/x?token=b');
  const againA = runSourceError(runA, 'https://same.example/x');
  return [firstA, firstB, againA, runA[0].error, runB[0].error];
})(), ['A 组本轮失败', 'B 组本轮失败', 'A 组本轮失败', 'A 组本轮失败', 'B 组本轮失败']);

const bothErrorLines = [
  { kind: 'run', text: '本轮拉取失败：本轮失败' },
  { kind: 'completed', text: '上次完成拉取失败：上次失败' },
];
check('sourceErrorLines：本轮与上次完成错误同时给出，顺序固定为本轮在前',
  sourceErrorLines({ total: 5, error: '上次失败' }, '本轮失败'),
  bothErrorLines);
check('sourceErrorLines：total 为 0 或 5 都不隐藏两种错误',
  [
    sourceErrorLines({ total: 0, error: '上次失败' }, '本轮失败'),
    sourceErrorLines({ total: 5, error: '上次失败' }, '本轮失败'),
  ],
  [bothErrorLines, bothErrorLines]);
check('sourceErrorLines：只有本轮错误时也能单独显示（含尚无 stat）',
  [
    sourceErrorLines({ total: 0 }, '本轮失败'),
    sourceErrorLines(undefined, '本轮失败'),
  ],
  [
    [{ kind: 'run', text: '本轮拉取失败：本轮失败' }],
    [{ kind: 'run', text: '本轮拉取失败：本轮失败' }],
  ]);
check('sourceErrorLines：无错误、空白错误或空输入返回空数组',
  [
    sourceErrorLines({ total: 5 }, ''),
    sourceErrorLines({ total: 5, error: '   ' }, '   '),
    sourceErrorLines(undefined, undefined),
    sourceErrorLines(null, null),
  ],
  [[], [], [], []]);

console.log(`\n通过 ${passed} 项，失败 ${failed} 项`);
if (failed > 0) process.exit(1);

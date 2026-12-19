// 订阅来源纯函数的真实断言：直接 import sourceUtils.js。
import {
  stripSourceKey, sourceMatches, findSourceStat, parseSourceImport,
  aggregateNodeSources, sourceShort,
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

console.log(`\n通过 ${passed} 项，失败 ${failed} 项`);
if (failed > 0) process.exit(1);

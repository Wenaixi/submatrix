// 命名预览的真实断言：直接 import namingPreviewCore.js 并执行。
//
// 用法：node frontend/scripts/check-naming-preview.mjs
//
// 被测对象就是页面上真正会跑的那段代码（namingPreview.ts 只是类型包装层，
// 内部把调用原样转发给本模块）。因此这里不存在「第二份等价实现」，
// 断言失败即预览逻辑真的错了。

import { previewNodeNames, previewBranch } from '../src/views/groups/namingPreviewCore.js';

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

const base = {
  groupName: 'mtf',
  rawName: 'HK-hy2-01',
  country: 'HK',
  countryCodeTag: 'HK¹',
  unifyName: false,
  enhancedTag: false,
  nodePrefix: '',
  suffix: '',
  count: 3,
};

console.log('命名预览规则检查（直接执行 namingPreviewCore.js）');

// 一、全关：保持原始名，重名补 -N（模拟 RenameDuplicateNodes）
// 注意起点与后端一致：dedup.go 首次出现记 count=1，第二次重名从 i=1 起，
// 因此是 -1、-2，不是 -2、-3。改这里前先读 utils/dedup.go。
const allOff = previewNodeNames(base);
check('全关 → 首个节点为原始名', allOff[0], 'HK-hy2-01');
check('全关 → 第二个节点补 -1', allOff[1], 'HK-hy2-01-1');
check('全关 → 第三个节点补 -2', allOff[2], 'HK-hy2-01-2');
check('全关 → 分支为 raw', previewBranch(base), 'raw');

// 二、统一命名：基础名 = 组名，序号由 -N 补（本身不加 _N）
const unify = previewNodeNames({ ...base, unifyName: true });
check('统一命名 → 首个为组名', unify[0], 'mtf');
check('统一命名 → 第二个为 mtf-1', unify[1], 'mtf-1');
check('统一命名 → 分支为 unify', previewBranch({ ...base, unifyName: true }), 'unify');
check('统一命名 + 前缀 → 前缀优先',
  previewNodeNames({ ...base, unifyName: true, nodePrefix: 'Pro|' })[0], 'Pro|');
// 统一命名跳过后缀（后端 1506 行 if !UnifyName 的真实行为，不是预览的简化）
check('统一命名 → 后缀被跳过',
  previewNodeNames({ ...base, unifyName: true, suffix: '免费A' })[0], 'mtf');

// 三、增强角标：国旗 + 角标 + _N
const enhanced = previewNodeNames({ ...base, enhancedTag: true });
check('增强角标 → 国旗+角标+_1', enhanced[0], '🇭🇰HK¹_1');
check('增强角标 → 第二个为 _2', enhanced[1], '🇭🇰HK¹_2');
check('增强角标 → 分支为 enhanced', previewBranch({ ...base, enhancedTag: true }), 'enhanced');
check('增强角标 + 前缀 → 前缀在最前',
  previewNodeNames({ ...base, enhancedTag: true, nodePrefix: '专线|' })[0], '专线|🇭🇰HK¹_1');
// 无角标时回退「国家名 + ˣ」
check('增强角标无角标 → 国家代码+ˣ',
  previewNodeNames({ ...base, enhancedTag: true, countryCodeTag: '' })[0], '🇭🇰HKˣ_1');
// 两者皆无 → 海盗旗
check('增强角标全无 → 海盗旗',
  previewNodeNames({ ...base, enhancedTag: true, countryCodeTag: '', country: '' })[0], '🏴‍☠_1');

// 四、纯前缀：不改名、只加前缀
const prefixOnly = previewNodeNames({ ...base, nodePrefix: '专线|' });
check('纯前缀 → 前缀加在原始名前', prefixOnly[0], '专线|HK-hy2-01');
check('纯前缀 → 重复节点补 -1', prefixOnly[1], '专线|HK-hy2-01-1');
check('纯前缀 → 分支为 prefix', previewBranch({ ...base, nodePrefix: 'X|' }), 'prefix');

// 五、后缀独立叠加：非统一命名时拼 |后缀
check('非统一命名 → 拼接 |后缀',
  previewNodeNames({ ...base, suffix: '免费A' })[0], 'HK-hy2-01|免费A');

// 六、未登记国家 → 海盗旗（与后端 CountryCodeToFlag 对未知输入一致）
check('非两字母国家码 → 海盗旗 + 原角标',
  previewNodeNames({ ...base, enhancedTag: true, country: '火星', countryCodeTag: 'XX¹' })[0], '🏴‍☠XX¹_1');

// 七、数量上下限保护
check('count 上限 8', previewNodeNames({ ...base, count: 99 }).length, 8);
check('count 下限 1', previewNodeNames({ ...base, count: 0 }).length, 1);

// 八、同一节点名重复三次时序号连续（验证 k 的推进逻辑）
check('三个重名 → 序号连续',
  previewNodeNames({ ...base, count: 3 }), ['HK-hy2-01', 'HK-hy2-01-1', 'HK-hy2-01-2']);

console.log(`\n通过 ${passed} 项，失败 ${failed} 项`);
if (failed > 0) process.exit(1);

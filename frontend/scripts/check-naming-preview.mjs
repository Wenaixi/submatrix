// 命名预览的真实断言：直接 import namingPreviewCore.js 并执行。
//
// 用法：node frontend/scripts/check-naming-preview.mjs
//
// 被测对象就是页面上真正会跑的那段代码（namingPreview.ts 只是类型包装层，
// 内部把调用原样转发给本模块）。因此这里不存在「第二份等价实现」，
// 断言失败即预览逻辑真的错了。

import { previewNodeNames, previewBranch, sampleTags } from '../src/views/groups/namingPreviewCore.js';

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

// 六b、大洲码抑制：与后端 proxy/rename.go 的 isContinentCode 对齐
check('大洲码 AS（亚洲）→ 海盗旗，但角标保留 AS',
  previewNodeNames({ ...base, enhancedTag: true, country: 'AS', countryCodeTag: '' })[0], '🏴‍☠ASˣ_1');
check('大洲码 NA → 海盗旗而非纳米比亚旗',
  previewNodeNames({ ...base, enhancedTag: true, country: 'NA', countryCodeTag: '' })[0], '🏴‍☠NAˣ_1');
check('真国家码 HK 仍正常出旗',
  previewNodeNames({ ...base, enhancedTag: true, country: 'HK', countryCodeTag: '' })[0], '🇭🇰HKˣ_1');

// 七、数量上下限保护
check('count 上限 8', previewNodeNames({ ...base, count: 99 }).length, 8);
check('count 下限 1', previewNodeNames({ ...base, count: 0 }).length, 1);

// 八、同一节点名重复三次时序号连续（验证 k 的推进逻辑）
check('三个重名 → 序号连续',
  previewNodeNames({ ...base, count: 3 }), ['HK-hy2-01', 'HK-hy2-01-1', 'HK-hy2-01-2']);

// 九、质检标签：速度 / 平台 / ISP / 后缀的叠加顺序与形态
//
// 触发条件必须与后端 check/check.go 的 updateProxyName 一致：
//   速度：CheckSpeed && speed > 0，<100 用 KB/s，>=100 用 MB/s
//   平台：MediaCheck 为真时按 Platforms 顺序逐个判断
//   ISP ：ISPCheck && ISPTag != ""
//   顺序：速度 → 平台 → 后缀 → ISP

// 9.1 速度标签：KB/s 与 MB/s 两种形态
check('测速开启且速度 80KB/s → 追加 KB/s 标签',
  previewNodeNames({ ...base, checkSpeed: true, sample: { speed: 80 } })[0],
  'HK-hy2-01|80KB/s');

check('测速开启且速度 2560KB/s → 换算成 MB/s',
  previewNodeNames({ ...base, checkSpeed: true, sample: { speed: 2560 } })[0],
  'HK-hy2-01|2.5MB/s');

check('测速关闭 → 不追加任何速度标签',
  previewNodeNames({ ...base, checkSpeed: false, suffix: '' })[0],
  'HK-hy2-01');

// 9.2 平台标签：只对 Platforms 里列出的平台生效
check('流媒体开启 + platforms 含 openai → GPT⁺',
  previewNodeNames({ ...base, mediaCheck: true, platforms: ['openai'] })[0],
  'HK-hy2-01|GPT⁺');

check('流媒体开启但 platforms 为空 → 无平台标签',
  previewNodeNames({ ...base, mediaCheck: true, platforms: [] })[0],
  'HK-hy2-01');

check('流媒体关闭 → 即使 platforms 有值也不出标签',
  previewNodeNames({ ...base, mediaCheck: false, platforms: ['openai', 'netflix'] })[0],
  'HK-hy2-01');

// 9.3 多平台按配置顺序排列（后端 for 循环追加，不排序）
check('多平台按 platforms 顺序拼接',
  previewNodeNames({
    ...base, mediaCheck: true,
    platforms: ['openai', 'netflix', 'gemini'],
  })[0],
  'HK-hy2-01|GPT⁺|NF|GM');

// 9.4 平台标签触发条件：封锁的 gemini 不出标签
check('gemini 封锁 → 不生成 GM 标签',
  previewNodeNames({
    ...base, mediaCheck: true, platforms: ['gemini'],
    sample: { unlocked: { gemini: 'blocked' } },
  })[0],
  'HK-hy2-01');

// 9.5 youtube 跨地区才带地区后缀
check('youtube 地区与节点一致 → 只出 YT',
  previewNodeNames({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'HK' } },
  })[0],
  'HK-hy2-01|YT');

check('youtube 地区与节点不同 → YT-地区',
  previewNodeNames({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'US' } },
  })[0],
  'HK-hy2-01|YT-US');

// 9.6 ISP 标签
check('ISP 检测开启 → 追加 ISP 标签',
  previewNodeNames({ ...base, ispCheck: true, sample: { ispTag: '住宅' } })[0],
  'HK-hy2-01|住宅');

check('ISP 检测关闭 → 无 ISP 标签',
  previewNodeNames({ ...base, ispCheck: false, sample: { ispTag: '住宅' } })[0],
  'HK-hy2-01');

// 9.7 完整标签顺序：速度 → 平台 → 后缀 → ISP
check('四类标签按真实顺序叠加',
  previewNodeNames({
    ...base,
    checkSpeed: true,
    mediaCheck: true,
    platforms: ['youtube'],
    ispCheck: true,
    suffix: '免费A',
    sample: { speed: 2560, ispTag: 'VPS', unlocked: { youtube: 'US' } },
  })[0],
  'HK-hy2-01|2.5MB/s|YT-US|免费A|VPS');

// 9.8 统一命名时后缀被跳过，但速度/平台标签仍然叠加（后端行为）
check('统一命名 → 后缀跳过、速度标签仍叠加',
  previewNodeNames({
    ...base, unifyName: true, suffix: '免费A',
    checkSpeed: true, sample: { speed: 2560 },
  })[0],
  'mtf|2.5MB/s');

// 9.9 sampleTags 的 fromProbe 标记：配置值不是探测结果
const tagRes = sampleTags({ ...base, ispCheck: true, suffix: '免费A' });
check('sampleTags → 后缀标记为非探测来源',
  tagRes.fromProbe[tagRes.tags.indexOf('免费A')], false);
check('sampleTags → ISP 标记为探测来源',
  tagRes.fromProbe[tagRes.tags.indexOf('VPS')], true);

console.log(`\n通过 ${passed} 项，失败 ${failed} 项`);
if (failed > 0) process.exit(1);

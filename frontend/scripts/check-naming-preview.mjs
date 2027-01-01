// 命名预览的真实断言：直接 import namingPreviewCore.js 并执行。
//
// 用法：node frontend/scripts/check-naming-preview.mjs
//
// 被测对象就是页面上真正会跑的那段代码（namingPreview.ts 只是类型包装层，
// 内部把调用原样转发给本模块）。因此这里不存在「第二份等价实现」，
// 断言失败即预览逻辑真的错了。

import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  previewNodeNames, previewNodeNamesForNodes, previewBranch, sampleTags,
  previewNameFromBlocks, editorPreview, resolveBlocks,
  countryDisplay, countryCodeToFlag, speedLabel,
  resolveSeparator, resolveIspMode, parseGlobalNaming,
  DEFAULT_NAME_BLOCKS, BLOCK_LABELS, INDEX_PLACEHOLDER, PIRATE_FLAG,
  PLATFORM_VENDORS, PLATFORM_LABELS, platformBlockType, platformVendorOfBlock,
  countryTagSuffix, normalizeBlocksForEdit,
  insertBlocksByOrder, blocksWithCategory, quickAddBlockTypes,
  filterBlocksBySwitches,
} from '../src/views/groups/namingPreviewCore.js';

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

// 基础输入：示例节点固定为香港的一个原始名。
const base = {
  groupName: 'mtf',
  rawName: 'HK-hy2-01',
  country: 'HK',
  countryCodeTag: 'HK¹',
  count: 3,
};

console.log('命名预览规则检查（直接执行 namingPreviewCore.js）');

// 一、块类型表：基础 9 种 + 9 个平台厂商独立块，显示名与顺序表自洽
check('块标签共 18 种', Object.keys(BLOCK_LABELS).length, 18);
check('平台厂商共 9 个', PLATFORM_VENDORS.length, 9);
check('平台厂商块名与标签', [platformBlockType('openai'), platformVendorOfBlock('platform-netflix'), BLOCK_LABELS[platformBlockType('openai')], PLATFORM_LABELS.youtube], ['platform-openai', 'netflix', 'ChatGPT', 'YouTube']);
check('默认顺序块数', DEFAULT_NAME_BLOCKS.length, 6);
check('默认首位是国家',
  DEFAULT_NAME_BLOCKS[0], 'country');
check('默认顺序含序号',
  DEFAULT_NAME_BLOCKS.includes('index'), true);
check('默认顺序：国家→序号→速度→平台→ISP→自定义',
  DEFAULT_NAME_BLOCKS,
  ['country', 'index', 'speed', 'platform', 'isp', 'custom']);

// 二、国家块：国旗 + 中文名
check('country 块：HK → 🇭🇰 香港', countryDisplay('HK'), '🇭🇰 香港');
check('country 块：JP → 🇯🇵 日本', countryDisplay('JP'), '🇯🇵 日本');
check('country 块：未登记中文名回退成代码本身', countryDisplay('ZZ'), '🇿🇿 ZZ');
check('country 块：非两字母码走海盗旗', countryDisplay('火星'), '🏴‍☠ 火星');
check('country 块：空输入不产出', countryDisplay(''), '');
// 大洲码与国家码撞车（SA 既是南美洲也是沙特）：后端 CountryDisplay 按「无位置信息」
// 处理，产出海盗旗 + 代码而不是海盗旗 + 沙特。预览必须同口径，否则前后端预览漂移。
check('country 块：SA 大洲码 → 海盗旗 + SA（不查中文名）', countryDisplay('SA'), PIRATE_FLAG + ' SA');
check('country 块：小写 sa 同样按大洲码处理', countryDisplay('sa'), PIRATE_FLAG + ' SA');
check('country 块：AS 大洲码 → 海盗旗 + AS', countryDisplay('AS'), PIRATE_FLAG + ' AS');
check('非法国家码 → 海盗旗', countryCodeToFlag('USA'), '🏴‍☠');
check('大洲码 AS → 海盗旗', countryCodeToFlag('AS'), '🏴‍☠');
// 单一常量：三个码点（黑旗 + ZWJ + 骷髅），不含变体选择符 VS16。
// 生产侧与消费侧同形，X 抑制才不会因码点差异永不命中。
check('海盗旗常量码点', Array.from(PIRATE_FLAG).map(ch => ch.codePointAt(0).toString(16)), ['1f3f4', '200d', '2620']);
check('海盗旗常量不含 VS16', /\uFE0F/.test(PIRATE_FLAG), false);

// 三、速度块：KB/s 与 MB/s 两种形态
check('速度 80 → 80KB/s', speedLabel(80), '80KB/s');
check('速度 2560 → 2.5MB/s', speedLabel(2560), '2.5MB/s');
check('速度 0 → 不产出', speedLabel(0), '');
// 舍入口径必须与后端 strconv.FormatFloat('f',1) 一致：中间值取偶，不是一律进位。
// 期望值由 Go 的 speedLabel 实测得出（1280→1.2、1792→1.8、2304→2.2）。
check('速度 1280 → 1.2MB/s（半偶，非 1.3）', speedLabel(1280), '1.2MB/s');
check('速度 2304 → 2.2MB/s（半偶，非 2.3）', speedLabel(2304), '2.2MB/s');
check('速度 1792 → 1.8MB/s（奇数位进位）', speedLabel(1792), '1.8MB/s');
check('速度 99 → 99KB/s（分支边界）', speedLabel(99), '99KB/s');
check('速度 100 → 0.1MB/s（分支边界）', speedLabel(100), '0.1MB/s');
check('速度 1023 → 1.0MB/s', speedLabel(1023), '1.0MB/s');
// 后端入参是 int：小数必须先截断再判分支，否则 99.6 会变成 100KB/s。
check('速度 99.6 → 99KB/s（与后端 int 入参一致）', speedLabel(99.6), '99KB/s');
check('速度 0.5 → 不产出（截断为 0）', speedLabel(0.5), '');

// 四、块顺序决定名字形态
const blocksCountryFirst = [
  { type: 'country' }, { type: 'rawName' },
];
check('国家→原名',
  previewNameFromBlocks({ ...base, blocks: blocksCountryFirst }, 1, false),
  '🇭🇰 香港|HK-hy2-01');

const blocksRawFirst = [
  { type: 'rawName' }, { type: 'country' },
];
check('原名→国家（顺序反过来结果也反过来）',
  previewNameFromBlocks({ ...base, blocks: blocksRawFirst }, 1, false),
  'HK-hy2-01|🇭🇰 香港');

// 五、index 块位置：序号必须落在 index 块所在位置
// 组名→序号→自定义，首个节点是裸名，第二、三个补 -1/-2
const indexMiddle = [
  { type: 'groupName' }, { type: 'index' }, { type: 'custom', text: '免费A' },
];
check('组名→序号→自定义：首个是 mtf|免费A',
  previewNameFromBlocks({ ...base, blocks: indexMiddle }, 1, false),
  'mtf|免费A');
check('组名→序号→自定义：第二个是 mtf-1|免费A',
  previewNameFromBlocks({ ...base, blocks: indexMiddle }, 2, false),
  'mtf-1|免费A');
check('组名→序号→自定义：第三个是 mtf-2|免费A',
  previewNameFromBlocks({ ...base, blocks: indexMiddle }, 3, false),
  'mtf-2|免费A');

// 序号在末尾时，仍紧贴上一段，而不是独立成段
const indexTail = [
  { type: 'custom', text: '免费A' }, { type: 'index' },
];
check('自定义→序号：第二个是 免费A-1',
  previewNameFromBlocks({ ...base, blocks: indexTail }, 2, false),
  '免费A-1');

// 没有 index 块时，去重仍在名字末尾补 -N（旧行为）
const noIndex = [{ type: 'rawName' }];
check('无序号块：第二个仍是 rawName-1',
  previewNodeNames({ ...base, blocks: noIndex })[1],
  'HK-hy2-01-1');

// 六、空块自动跳过，不产生 || 这种连续分隔符
const emptyHoles = [
  { type: 'countryTag' }, { type: 'rawName' }, { type: 'speed' }, { type: 'isp' },
];
check('空块全部跳过 → 只剩原名',
  previewNameFromBlocks({ ...base, countryCodeTag: '', blocks: emptyHoles }, 1, false),
  'HK-hy2-01');
check('空块不产生连续分隔符',
  previewNameFromBlocks({ ...base, countryCodeTag: '', blocks: emptyHoles }, 1, false).includes('||'),
  false);

// 七、custom 块文本正确插入（首尾空白去掉，内部原样）
check('custom 文本插入（空白被裁掉）',
  previewNameFromBlocks({
    ...base,
    blocks: [{ type: 'custom', text: '  免费 A  ' }, { type: 'groupName' }],
  }, 1, false),
  '免费 A|mtf');

// 八、编辑器形态用方括号标识未替换位置，最终名字里没有方括号
const editorLine = editorPreview({ ...base, blocks: indexMiddle }, 1);
check('编辑器形态含方括号', editorLine.includes('['), true);
check('编辑器形态：原名块显示方括号',
  editorPreview({ ...base, blocks: [{ type: 'rawName' }] }, 1),
  '[HK-hy2-01]');
check('最终名字不含方括号',
  previewNodeNames({ ...base, blocks: indexMiddle })[0].includes('['),
  false);

// 九、自定义分隔符
check('自定义分隔符生效',
  previewNameFromBlocks({
    ...base, separator: '-',
    blocks: [{ type: 'country' }, { type: 'rawName' }],
  }, 1, false),
  '🇭🇰 香港-HK-hy2-01');

// 十、默认块顺序（不传 blocks）应当产出完整形态
// 默认顺序里 speed/platform/isp 关闭、custom 无文本；角标默认关闭，开启后附在国家上。
check('默认顺序：国家→序号',
  previewNodeNames({ ...base, count: 2 })[0],
  '🇭🇰 香港');
check('默认顺序：第二个节点序号紧贴国家段',
  previewNodeNames({ ...base, count: 2 })[1],
  '🇭🇰 香港-1');
check('默认顺序 + 开启角标：序号的短横线贴在角标之后',
  previewNodeNames({ ...base, enhancedTag: true, count: 2 })[1],
  '🇭🇰 香港¹-1');

// 十一、数量上下限保护
check('count 上限 8', previewNodeNames({ ...base, count: 99 }).length, 8);
check('count 下限 1', previewNodeNames({ ...base, count: 0 }).length, 1);

// 十二、探测类块：速度 / 平台 / ISP 的触发条件
check('测速开启且速度 80KB/s → 速度块产出',
  previewNameFromBlocks({
    ...base, checkSpeed: true, sample: { speed: 80 },
    blocks: [{ type: 'rawName' }, { type: 'speed' }],
  }, 1, false),
  'HK-hy2-01|80KB/s');

check('测速关闭 → 速度块不产出',
  previewNameFromBlocks({
    ...base, checkSpeed: false,
    blocks: [{ type: 'rawName' }, { type: 'speed' }],
  }, 1, false),
  'HK-hy2-01');

check('显式 unlocked.openai=true → 平台块产出 GPT⁺',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['openai'],
    sample: { unlocked: { openai: true, openaiWeb: false } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|GPT⁺');

check('流媒体关闭 → 平台块不产出',
  previewNameFromBlocks({
    ...base, mediaCheck: false, platforms: ['openai', 'netflix'],
    sample: { unlocked: { openai: true, netflix: true } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');

check('F4 未知（无 sample）+ 流媒体开启 → 不虚构任何平台标签',
  previewNameFromBlocks({
    ...base, mediaCheck: true,
    platforms: ['openai', 'copilot', 'x', 'netflix', 'disney', 'youtube', 'gemini', 'iprisk', 'tiktok'],
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');

check('F4 显式 false/空 → 后端零值不产标签',
  previewNameFromBlocks({
    ...base, mediaCheck: true,
    platforms: ['openai', 'copilot', 'x', 'netflix', 'disney', 'youtube', 'gemini', 'iprisk', 'tiktok'],
    sample: { unlocked: { openai: false, openaiWeb: false, copilot: false, x: false, netflix: false, disney: false, youtube: '', gemini: '', geminiRegion: '', ipRisk: '', tiktok: '' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');

check('F4 X 前缀含 ⁻¹ 时不产出',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['x'],
    countryCodeTag: 'HK⁻¹',
    sample: { unlocked: { x: true } },
    blocks: [{ type: 'country' }, { type: 'custom', text: 'HK⁻¹' }, { type: 'platform' }],
  }, 1, false),
  '🇭🇰 香港|HK⁻¹');

check('F4 gemini normal 无显式 region → 不产出（后端 Region 空 continue）',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['gemini'],
    sample: { unlocked: { gemini: 'normal' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');

check('多平台按 platforms 顺序拼接',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['openai', 'netflix', 'gemini'],
    sample: { unlocked: { openai: true, netflix: true, gemini: 'normal', geminiRegion: 'HK' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|GPT⁺|NF|GM');

check('gemini 封锁 → 不生成 GM 标签',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['gemini'],
    sample: { unlocked: { gemini: 'blocked' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');

check('youtube 地区与节点不同 → YT-地区',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'US' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|YT-US');

check('ISP 检测开启 → ISP 块产出',
  previewNameFromBlocks({
    ...base, ispCheck: true, sample: { ispTag: '住宅' },
    blocks: [{ type: 'rawName' }, { type: 'isp' }],
  }, 1, false),
  'HK-hy2-01|住宅');

check('ISP 检测关闭 → ISP 块不产出',
  previewNameFromBlocks({
    ...base, ispCheck: false, sample: { ispTag: '住宅' },
    blocks: [{ type: 'rawName' }, { type: 'isp' }],
  }, 1, false),
  'HK-hy2-01');

// 十三、完整顺序 + 全部探测项：验证块顺序与产物顺序一致（角标由开关作用到国家）
check('全块顺序：国家（带角标）→序号→速度→平台→ISP→自定义',
  previewNameFromBlocks({
    ...base,
    enhancedTag: true, checkSpeed: true, mediaCheck: true, platforms: ['youtube'], ispCheck: true,
    sample: { speed: 2560, ispTag: '机房', unlocked: { youtube: 'US' } },
    blocks: [
      { type: 'country' }, { type: 'index' }, { type: 'speed' },
      { type: 'platform' }, { type: 'isp' },
      { type: 'custom', text: '免费A' },
    ],
  }, 2, false),
  '🇭🇰 香港¹-1|2.5MB/s|YT-US|机房|免费A');

// 十四、sampleTags 的 fromProbe 标记：预览编造的示例值一律标 false，不得假装来自探测
const tagRes = sampleTags({ ...base, ispCheck: true, checkSpeed: true, sample: { speed: 2560, ispTag: '机房' } });
check('sampleTags 含显式速度与 ISP',
  tagRes.tags, ['2.5MB/s', '机房']);
check('sampleTags 示例值全部标记为非探测来源',
  tagRes.fromProbe, [false, false]);

// 十五、resolveBlocks 与分支判断
check('resolveBlocks 返回类型数组',
  resolveBlocks({ blocks: [{ type: 'country' }, 'rawName'] }),
  ['country', 'rawName']);
check('块模式分支标识', previewBranch({ ...base }), 'blocks');

// 十六、角标并入国家块：旧 countryTag 块被忽略，开关作用到 country 块
check('未开角标开关：国家块不带角标',
  previewNameFromBlocks({
    ...base, enhancedTag: false,
    blocks: [{ type: 'country' }, { type: 'countryTag' }],
  }, 1, false),
  '🇭🇰 香港');
check('开启角标开关：国家块尾部带上标，旧角标块不重复输出',
  previewNameFromBlocks({
    ...base, enhancedTag: true,
    blocks: [{ type: 'country' }, { type: 'countryTag' }],
  }, 1, false),
  '🇭🇰 香港¹');
check('角标后缀函数：去掉两位国家码只留上标',
  [countryTagSuffix('HK²'), countryTagSuffix('HK⁻¹'), countryTagSuffix('HK¹⁺'), countryTagSuffix('HK'), countryTagSuffix('')],
  ['²', '⁻¹', '¹⁺', '', '']);
check('开启角标时中间隔别的块也不影响（角标已属于国家块）',
  previewNameFromBlocks({
    ...base, country: 'HK', countryCodeTag: 'HK¹', enhancedTag: true, checkSpeed: true,
    sample: { speed: 2560 },
    blocks: [{ type: 'country' }, { type: 'speed' }, { type: 'countryTag' }],
  }, 1, false),
  '🇭🇰 香港¹|2.5MB/s');
check('国家为空时开启角标也不得输出孤立角标',
  previewNameFromBlocks({
    ...base, country: '', countryCodeTag: 'HK¹', enhancedTag: true,
    blocks: [{ type: 'country' }, { type: 'countryTag' }, { type: 'custom', text: '免费A' }],
  }, 1, false),
  '免费A');

// 十七、显式空块列表走旧规则（FU-05 三态）：
// undefined 未配 → 默认块列表；[] 显式空 → 旧 switch 等价预览，绝不回填默认块列表。
check('显式空块 [] + 全关开关 → 保持原始名',
  previewNameFromBlocks({ ...base, blocks: [] }, 1, false),
  'HK-hy2-01');
check('显式空块 [] 第二个节点去重补序号（旧行为）',
  previewNodeNames({ ...base, blocks: [], count: 2 })[1],
  'HK-hy2-01-1');
check('显式空块 [] + unifyName → 组名基础名',
  previewNameFromBlocks({ ...base, blocks: [], unifyName: true }, 1, false),
  'mtf');
check('显式空块 [] + unifyName 第二个 → mtf-1',
  previewNameFromBlocks({ ...base, blocks: [], unifyName: true }, 2, false),
  'mtf-1');
check('显式空块 [] + enhancedTag → 国旗角标_序号',
  previewNameFromBlocks({ ...base, blocks: [], enhancedTag: true }, 1, false),
  '🇭🇰HK¹_1');
check('显式空块 [] + nodePrefix → 前缀加原始名',
  previewNameFromBlocks({ ...base, blocks: [], nodePrefix: 'P-' }, 1, false),
  'P-HK-hy2-01');
check('显式空块不应命中默认块（无国家段）',
  previewNameFromBlocks({ ...base, blocks: [] }, 1, false).startsWith('🇭🇰'),
  false);
check('显式空块：score 分支标记为 legacy（不回退默认块）',
  resolveBlocks({ blocks: [] }),
  []);
check('未配块（无 blocks 字段）仍回退默认块',
  resolveBlocks({ ...base }),
  DEFAULT_NAME_BLOCKS);

// 十七之一、平台厂商独立块与编辑器归一（2026-12-20）
check('厂商块只输出自己厂商的标签（按块所在位置）',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['openai'],
    sample: { unlocked: { openai: true, netflix: true } },
    blocks: [{ type: 'rawName' }, { type: 'platform-netflix' }, { type: 'platform-openai' }],
  }, 1, false),
  'HK-hy2-01|NF|GPT⁺');
check('厂商块顺序决定标签顺序',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: [],
    sample: { unlocked: { openai: true, netflix: true } },
    blocks: ['platform-openai', 'rawName', 'platform-netflix'],
  }, 1, false),
  'GPT⁺|HK-hy2-01|NF');
check('流媒体检测关闭：厂商块不产出',
  previewNameFromBlocks({
    ...base, mediaCheck: false,
    sample: { unlocked: { netflix: true } },
    blocks: [{ type: 'rawName' }, { type: 'platform-netflix' }],
  }, 1, false),
  'HK-hy2-01');
check('未解锁的厂商块跳过且不留空段',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: [],
    sample: { unlocked: { openai: true } },
    blocks: [{ type: 'rawName' }, { type: 'platform-netflix' }, { type: 'platform-openai' }],
  }, 1, false),
  'HK-hy2-01|GPT⁺');
check('归一：默认块按 platforms 展开为厂商块',
  normalizeBlocksForEdit(undefined, ['openai', 'netflix']),
  [
    { type: 'country' }, { type: 'index' }, { type: 'speed' },
    { type: 'platform-openai' }, { type: 'platform-netflix' },
    { type: 'isp' }, { type: 'custom', text: '' },
  ]);
check('归一：显式空块保持为空（不展开默认）',
  normalizeBlocksForEdit([], ['openai']), []);
check('归一：旧角标块丢弃、旧聚合按平台展开',
  normalizeBlocksForEdit([{ type: 'country' }, { type: 'countryTag' }, { type: 'platform' }, { type: 'index' }], ['iprisk', 'openai']),
  [{ type: 'country' }, { type: 'platform-iprisk' }, { type: 'platform-openai' }, { type: 'index' }]);
check('归一：已有厂商块时移除聚合块并去重',
  normalizeBlocksForEdit([{ type: 'platform-netflix' }, { type: 'platform' }, { type: 'platform-openai' }, { type: 'platform-netflix' }], ['openai']),
  [{ type: 'platform-netflix' }, { type: 'platform-openai' }]);
check('归一：已有厂商块时不按 platforms 追加其他厂商',
  normalizeBlocksForEdit([{ type: 'rawName' }, { type: 'platform-netflix' }], ['openai', 'netflix']),
  [{ type: 'rawName' }, { type: 'platform-netflix' }]);
check('归一：平台清单为空时旧聚合块不产出任何厂商块',
  normalizeBlocksForEdit([{ type: 'country' }, { type: 'platform' }, { type: 'index' }], []),
  [{ type: 'country' }, { type: 'index' }]);
check('归一：未知厂商块被丢弃',
  normalizeBlocksForEdit([{ type: 'rawName' }, { type: 'platform-unknown' }], ['openai']),
  [{ type: 'rawName' }]);

// 十七之一之二、开关联动纯函数（抽屉与断言共用同一份真实实现）
check('同级按钮：全部关闭时只有国家/组名/序号/原名/自定义',
  quickAddBlockTypes({}),
  ['country', 'groupName', 'index', 'rawName', 'custom']);
check('同级按钮：测速开启只多出速度',
  quickAddBlockTypes({ checkSpeed: true }),
  ['country', 'groupName', 'index', 'rawName', 'speed', 'custom']);
check('同级按钮：ISP 开启多出 ISP（在自定义之前）',
  quickAddBlockTypes({ ispCheck: true }),
  ['country', 'groupName', 'index', 'rawName', 'isp', 'custom']);
check('同级按钮：流媒体开启出现全部 9 个厂商按钮',
  quickAddBlockTypes({ mediaCheck: true }),
  [
    'country', 'groupName', 'index', 'rawName',
    'platform-openai', 'platform-copilot', 'platform-x', 'platform-netflix',
    'platform-disney', 'platform-youtube', 'platform-gemini', 'platform-tiktok',
    'platform-iprisk', 'custom',
  ]);
check('同级按钮：三类开关全开 16 个按钮（4+测速+9厂商+ISP+自定义）',
  quickAddBlockTypes({ checkSpeed: true, mediaCheck: true, ispCheck: true }).length, 16);
check('开关联动：打开测速按默认位置补速度块且不改已有相对顺序',
  blocksWithCategory([{ type: 'country' }, { type: 'custom', text: 'A' }], 'speed', true),
  [{ type: 'country' }, { type: 'speed' }, { type: 'custom', text: 'A' }]);
check('开关联动：重复打开测速不产生第二个速度块',
  blocksWithCategory([{ type: 'speed' }], 'speed', true),
  [{ type: 'speed' }]);
check('开关联动：关闭测速移除速度块',
  blocksWithCategory([{ type: 'country' }, { type: 'speed' }, { type: 'custom', text: 'A' }], 'speed', false),
  [{ type: 'country' }, { type: 'custom', text: 'A' }]);
check('开关联动：打开 ISP 补在自定义之前',
  blocksWithCategory([{ type: 'country' }, { type: 'custom', text: 'A' }], 'isp', true),
  [{ type: 'country' }, { type: 'isp' }, { type: 'custom', text: 'A' }]);
check('开关联动：关闭 ISP 移除 ISP 块',
  blocksWithCategory([{ type: 'country' }, { type: 'isp' }], 'isp', false),
  [{ type: 'country' }]);
check('开关联动：打开流媒体按全局 platforms 补齐厂商块',
  blocksWithCategory([{ type: 'rawName' }, { type: 'custom', text: 'A' }], 'media', true, ['openai', 'netflix', 'unknown']),
  [{ type: 'rawName' }, { type: 'platform-openai' }, { type: 'platform-netflix' }, { type: 'custom', text: 'A' }]);
check('开关联动：已存在的厂商块不重复补',
  blocksWithCategory([{ type: 'platform-netflix' }, { type: 'custom', text: 'A' }], 'media', true, ['netflix', 'openai']),
  [{ type: 'platform-openai' }, { type: 'platform-netflix' }, { type: 'custom', text: 'A' }]);
check('开关联动：关闭流媒体移除聚合块与全部厂商块，保留其它块',
  blocksWithCategory([
    { type: 'country' }, { type: 'platform-openai' }, { type: 'platform-netflix' },
    { type: 'platform' }, { type: 'isp' }, { type: 'custom', text: 'A' },
  ], 'media', false),
  [{ type: 'country' }, { type: 'isp' }, { type: 'custom', text: 'A' }]);
check('同级加块：单例块已存在时跳过，custom 可追加多个',
  [
    insertBlocksByOrder([{ type: 'rawName' }], [{ type: 'rawName' }, { type: 'custom', text: 'A' }]),
    insertBlocksByOrder([{ type: 'rawName' }, { type: 'custom', text: 'A' }], [{ type: 'custom', text: 'B' }]),
  ],
  [[{ type: 'rawName' }, { type: 'custom', text: 'A' }], [{ type: 'rawName' }, { type: 'custom', text: 'A' }, { type: 'custom', text: 'B' }]]);
check('可见块过滤：开关全关时速度/厂商/ISP 块都不展示，只留其它块',
  filterBlocksBySwitches(
    [{ type: 'country' }, { type: 'speed' }, { type: 'platform-openai' }, { type: 'platform' }, { type: 'isp' }, { type: 'custom', text: 'A' }],
    {},
  ),
  [{ type: 'country' }, { type: 'custom', text: 'A' }]);
check('可见块过滤：对应开关打开时保留对应块',
  filterBlocksBySwitches(
    [{ type: 'country' }, { type: 'speed' }, { type: 'platform-netflix' }, { type: 'isp' }],
    { checkSpeed: true, mediaCheck: true, ispCheck: true },
  ).map(b => b.type),
  ['country', 'speed', 'platform-netflix', 'isp']);
check('可见块过滤：只开测速时只保留速度块',
  filterBlocksBySwitches(
    [{ type: 'speed' }, { type: 'platform-openai' }, { type: 'isp' }],
    { checkSpeed: true, mediaCheck: false, ispCheck: false },
  ).map(b => b.type),
  ['speed']);

// 十七之二、与后端 Rename 的共享契约：同一份 fixture 也被
// proxy/rename_preview_contract_test.go 读取，两边不再各自硬编码期望值。
// enhanced=false 的产物只由后端测试覆盖：前端在关闭 enhancedTag 时表达的是
// 「不改名」，本就不产出国旗+代码，不是同一契约。
const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const renameContract = JSON.parse(
  readFileSync(path.join(scriptDir, '../../proxy/testdata/naming_contract.json'), 'utf8'));
let renameContractChecked = 0;
for (const c of renameContract) {
  if (!c.enhanced) continue;
  renameContractChecked++;
  check(`Rename 契约：${c.desc}`,
    previewNameFromBlocks({
      country: c.country, countryCodeTag: c.tag, enhancedTag: true, blocks: [],
    }, 1, false),
    c.want);
}
check('Rename 契约至少执行 7 条增强角标用例', renameContractChecked >= 7, true);

// 十八、F5 块模式空名兜底：与后端 fallbackEmptyName（raw_name → 组名，保留 index 占位）对齐
check('F5 块全空 → 回退 raw_name',
  previewNameFromBlocks({
    ...base, country: '', rawName: 'RAW-9',
    blocks: [{ type: 'country' }, { type: 'custom', text: '' }],
  }, 1, false),
  'RAW-9');
check('F5 块全空且 rawName 空 → 回退组名',
  previewNameFromBlocks({
    ...base, country: '', rawName: '', groupName: 'mtf',
    blocks: [{ type: 'country' }, { type: 'custom', text: '' }],
  }, 1, false),
  'mtf');
check('F5 空名+index 块：第二个节点兜底名后带序号',
  previewNameFromBlocks({
    ...base, country: '', rawName: 'RAW-9',
    blocks: [{ type: 'country' }, { type: 'index' }],
  }, 2, false),
  'RAW-9-1');
check('F5 编辑器形态空名+index → 兜底名带 [n]',
  editorPreview({
    ...base, country: '', rawName: 'RAW-9',
    blocks: [{ type: 'country' }, { type: 'index' }],
  }, 2),
  'RAW-9[2]');
check('F5 含真实段时不回退',
  previewNameFromBlocks({
    ...base, country: '', rawName: 'RAW-9',
    blocks: [{ type: 'custom', text: 'X' }],
  }, 1, false),
  'X');

// 十九、speed/isp 缺失按后端零值（undefined 与显式 0/"" 一致），不虚构 2560/机房
check('speed=undefined 与 speed=0 一致（不产标签）',
  [
    previewNameFromBlocks({ ...base, checkSpeed: true, blocks: [{ type: 'rawName' }, { type: 'speed' }] }, 1, false),
    previewNameFromBlocks({ ...base, checkSpeed: true, sample: { speed: 0 }, blocks: [{ type: 'rawName' }, { type: 'speed' }] }, 1, false),
  ],
  ['HK-hy2-01', 'HK-hy2-01']);
check('ispTag=undefined 与 ispTag="" 一致（不产标签）',
  [
    previewNameFromBlocks({ ...base, ispCheck: true, blocks: [{ type: 'rawName' }, { type: 'isp' }] }, 1, false),
    previewNameFromBlocks({ ...base, ispCheck: true, sample: { ispTag: '' }, blocks: [{ type: 'rawName' }, { type: 'isp' }] }, 1, false),
  ],
  ['HK-hy2-01', 'HK-hy2-01']);
check('仅 speed 块且无速度 → 回退 raw_name',
  previewNameFromBlocks({
    ...base, checkSpeed: true, rawName: 'RAW-9',
    blocks: [{ type: 'speed' }],
  }, 1, false),
  'RAW-9');
check('仅 speed 块无速度且 rawName 空 → 回退组名',
  previewNameFromBlocks({
    ...base, checkSpeed: true, rawName: '', groupName: 'mtf',
    blocks: [{ type: 'speed' }],
  }, 1, false),
  'mtf');
check('sampleTags 无 speed/isp 时不虚构',
  sampleTags({ ...base, checkSpeed: true, ispCheck: true }).tags, []);
check('sampleTags X 受 ⁻¹ 前缀抑制（实际 baseName）',
  sampleTags({ ...base, mediaCheck: true, platforms: ['x'], countryCodeTag: 'HK⁻¹', sample: { unlocked: { x: true } } }).tags, []);
check('sampleTags X 受 🏴‍☠️ 前缀抑制',
  sampleTags({ ...base, mediaCheck: true, platforms: ['x'], rawName: '🏴‍☠️', countryCodeTag: '', sample: { unlocked: { x: true } } }).tags, []);
check('sampleTags X 受无 VS16 海盗旗抑制',
  sampleTags({ ...base, mediaCheck: true, platforms: ['x'], rawName: PIRATE_FLAG, countryCodeTag: '', sample: { unlocked: { x: true } } }).tags, []);
check('legacy 全名口径：标记在首|之后仍抑制 X',
  previewNameFromBlocks({
    ...base, blocks: [], rawName: 'A|HK⁻¹',
    mediaCheck: true, platforms: ['x'], sample: { unlocked: { x: true } },
  }, 1, false),
  'A|HK⁻¹');
check('gemini 未知字符串不产 GM（后端枚举外）',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['gemini'],
    sample: { unlocked: { gemini: 'weird', geminiRegion: 'HK' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');

// 二十、openai 缺失零值：字段缺失(===undefined)与后端 bool 零值同构，openaiWeb===true 即产 GPT
check('openai 缺失 + openaiWeb=true → GPT（后端零值口径）',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['openai'],
    sample: { unlocked: { openaiWeb: true } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|GPT');
check('openai 缺失 + openaiWeb 缺失 → 不产（双零值）',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['openai'],
    sample: { unlocked: {} },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');
check('openai 缺失 + openaiWeb=false → 不产',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['openai'],
    sample: { unlocked: { openaiWeb: false } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');
// copilot 现行判据与后端等价（copilot===true && copilotAPI 真值 → CP，否则 CP⁻）：缺失 copilotAPI 不产 CP
check('copilot=true 且 copilotAPI 缺失 → CP⁻（与后端 CopilotAPI 零值一致）',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['copilot'],
    sample: { unlocked: { copilot: true } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|CP⁻');

// 二十一、F7 YouTube 标记：region 空/CN 不产；异地 YT-<region>；noPremium 才带 ⁻
check('YT 同地区 → YT',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'HK' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|YT');
check('YT 同地区无 Premium → YT⁻',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'HK⁻' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|YT⁻');
check('YT 异地无 Premium 保留 ⁻ → YT-US⁻',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'US⁻' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|YT-US⁻');
check('YT CN → 不产标签',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'CN' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');
check('YT CN⁻ → 不产标签',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'CN⁻' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');
check('YT 孤立 ⁻（region 空）→ 不产标签',
  previewNameFromBlocks({
    ...base, mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: '⁻' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01');

// 二十二、E1 分隔符三态：显式空串不产分隔符，null/undefined 回落默认 "|"
check('separator 三态解析：null/undefined 继承全局，显式空串覆盖全局',
  [
    resolveSeparator(undefined, undefined),
    resolveSeparator(null, '-'),
    resolveSeparator('', '-'),
    resolveSeparator(undefined, '-'),
    resolveSeparator(undefined, ''),
  ],
  [undefined, '-', '', '-', undefined]);
check('preview 显式空分隔符 → 各段直接相连',
  previewNameFromBlocks({
    ...base, separator: '',
    blocks: [{ type: 'country' }, { type: 'rawName' }],
  }, 1, false),
  '🇭🇰 香港HK-hy2-01');
check('preview 未传 separator → 默认 |',
  previewNameFromBlocks({
    ...base,
    blocks: [{ type: 'country' }, { type: 'rawName' }],
  }, 1, false),
  '🇭🇰 香港|HK-hy2-01');
check('preview separator=null → 默认 |',
  previewNameFromBlocks({
    ...base, separator: null,
    blocks: [{ type: 'country' }, { type: 'rawName' }],
  }, 1, false),
  '🇭🇰 香港|HK-hy2-01');

// 二十三、F10 ISP 模式：只有 null/undefined 继承全局，显式空串是覆盖（后端 ISPModeOf("")=auto）
check('组级显式空串覆盖全局（后端 ISPModeOf("")=auto）',
  resolveIspMode('', 'off'), 'auto');
check('组级未配（undefined）才继承全局',
  resolveIspMode(undefined, 'off'), 'off');
check('isp-mode 其余解析',
  [resolveIspMode('auto', 'off'), resolveIspMode('', ''), resolveIspMode(' OFF ', undefined), resolveIspMode(null, 'local')],
  ['auto', 'auto', 'off', 'local']);
check('ispMode=off 时 ISP 块不产标签',
  previewNameFromBlocks({
    ...base, ispCheck: true, ispMode: 'off', sample: { ispTag: '机房' },
    blocks: [{ type: 'rawName' }, { type: 'isp' }],
  }, 1, false),
  'HK-hy2-01');
check('ispMode=local 等价 auto，仍产 ISP 标签',
  previewNameFromBlocks({
    ...base, ispCheck: true, ispMode: 'local', sample: { ispTag: '机房' },
    blocks: [{ type: 'rawName' }, { type: 'isp' }],
  }, 1, false),
  'HK-hy2-01|机房');
check('ispMode=off 时 legacy 分支也不产 ISP 标签',
  previewNameFromBlocks({
    ...base, blocks: [], ispCheck: true, ispMode: 'off', sample: { ispTag: '机房' },
  }, 1, false),
  'HK-hy2-01');
check('ispMode=off 时 sampleTags 不产 ISP',
  sampleTags({ ...base, ispCheck: true, ispMode: 'off', sample: { ispTag: '机房' } }).tags,
  []);

// 二十四、E2 全局 name-blocks / separator / isp-mode 解析（只认顶层键）
check('未配全局 name-blocks → undefined（预览仍回默认块）',
  parseGlobalNaming('').nameBlocks, undefined);
check('组内缩进的 name-blocks 不误当全局',
  parseGlobalNaming('groups:\n  - name: a\n    name-blocks:\n      - { type: rawName }\n').nameBlocks,
  undefined);
const globalYaml = [
  'platforms:',
  '  - openai',
  'name-blocks:',
  '  - { type: country }',
  '  - { type: custom, text: "免费A" }',
  '  - type: index',
  '  - type: custom',
  '    text: "尾块"',
  'separator: "-"',
  'isp-mode: "OFF"',
  'enhanced-tag: true',
  'min-speed: 0',
  'success-limit: 50',
  'speed-test-url: "random"',
  'media-check: true',
  'isp-check: false',
].join('\n');
const parsedGlobal = parseGlobalNaming(globalYaml);
check('全局 name-blocks 两种写法都能解析',
  parsedGlobal.nameBlocks,
  [
    { type: 'country' },
    { type: 'custom', text: '免费A' },
    { type: 'index' },
    { type: 'custom', text: '尾块' },
  ]);
check('全局 separator 解析',
  parsedGlobal.separator, '-');
check('全局 isp-mode 归一小写',
  parsedGlobal.ispMode, 'off');
check('全局 enhanced-tag / min-speed / success-limit 解析',
  [parsedGlobal.enhancedTag, parsedGlobal.minSpeed, parsedGlobal.successLimit],
  [true, 0, 50]);
check('全局探测开关默认值：speed-test-url / media-check / isp-check',
  [parsedGlobal.checkSpeed, parsedGlobal.mediaCheck, parsedGlobal.ispCheck],
  [true, true, false]);
const globalSwitchOff = parseGlobalNaming("speed-test-url: ''\nmedia-check: false\nisp-check: true\n");
check('全局探测开关默认值：空 speed-test-url 关闭测速，media/isp 按值解析',
  [globalSwitchOff.checkSpeed, globalSwitchOff.mediaCheck, globalSwitchOff.ispCheck],
  [false, false, true]);
check('全局 enhanced-tag=false 与缺省区分',
  [parseGlobalNaming('enhanced-tag: false\n').enhancedTag, parseGlobalNaming('').enhancedTag],
  [false, undefined]);
check('全局 name-blocks + separator 喂给预览',
  previewNameFromBlocks({
    ...base, blocks: parsedGlobal.nameBlocks, separator: parsedGlobal.separator,
  }, 1, false),
  '🇭🇰 香港-免费A-尾块');
const emptyGlobal = parseGlobalNaming('name-blocks: []\nseparator: ""\nisp-mode: auto\n');
check('全局显式空块列表保留 []，空 separator 视作未配',
  [emptyGlobal.nameBlocks, emptyGlobal.separator, emptyGlobal.ispMode],
  [[], undefined, 'auto']);

// 二十五、第四轮：name-blocks 的无缩进序列与注释头（goccy 落盘风格）
const unindentedYaml = `name-blocks:
- { type: country }
- { type: index }
separator: "|"
`;
check('全局 name-blocks 无缩进序列也能解析',
  parseGlobalNaming(unindentedYaml).nameBlocks,
  [{ type: 'country' }, { type: 'index' }]);
check('无缩进序列后的顶层键不被吞进块',
  parseGlobalNaming(unindentedYaml).separator, '|');
const commentYaml = `name-blocks: # 注释
  - { type: country }
  - type: custom
    text: "尾"
`;
check('name-blocks: # 注释 后的缩进序列不被当成内联值',
  parseGlobalNaming(commentYaml).nameBlocks,
  [{ type: 'country' }, { type: 'custom', text: '尾' }]);
// 空段不是显式空列表：只有注释/空行/~ 时等同未配（undefined，上层继承全局/默认），
// 只有显式 [] 才表示「走旧规则」。此前空段被解析成 []，预览会退回旧命名。
check('name-blocks: 只有注释的空段 → undefined',
  parseGlobalNaming('name-blocks:\n  # 只有注释\nseparator: "|"').nameBlocks, undefined);
check('name-blocks: 空段后的顶层键仍被解析',
  parseGlobalNaming('name-blocks:\n  # 只有注释\nseparator: "|"').separator, '|');
check('name-blocks: ~ → undefined（等同未配）',
  parseGlobalNaming('name-blocks: ~\n').nameBlocks, undefined);
check('name-blocks: 显式 [] 仍为 []（旧规则）',
  parseGlobalNaming('name-blocks: []\n').nameBlocks, []);

// 二十六、第四轮：F4 地区比较与后端 EqualFold 等价
check('F4 country 小写 hk 与 region HK 等价 → YT',
  previewNameFromBlocks({
    ...base, country: 'hk', mediaCheck: true, platforms: ['youtube'],
    sample: { unlocked: { youtube: 'HK' } },
    blocks: [{ type: 'rawName' }, { type: 'platform' }],
  }, 1, false),
  'HK-hy2-01|YT');

// 二十七、第四轮：index 居首时的纯 JS 形状单测
//
// backendIndexFirstNames 只是按历史形状生成期望的本地辅助函数，不是后端真源；
// 权威对齐由 check/naming_pipeline_contract_test.go（Go runner）与共享样本
// testdata/naming_pipeline_contract.json 承担。这里保留既有预览形状断言。
function backendIndexFirstNames(groupName, sep, count) {
  const ph = INDEX_PLACEHOLDER;
  const seen = new Map();
  const out = [];
  for (let i = 0; i < count; i++) {
    const name = ph + sep + groupName;
    const key = name.slice(0, name.indexOf(ph));
    const cur = seen.get(key) ?? 0;
    seen.set(key, cur + 1);
    if (cur === 0) {
      let v = name.split(ph).join('');
      if (sep && v.startsWith(sep)) v = v.slice(sep.length);
      if (sep && v.endsWith(sep)) v = v.slice(0, -sep.length);
      out.push(v);
    } else {
      out.push(name.split(ph).join('-' + cur));
    }
  }
  return out;
}
const indexFirst = previewNodeNames({ blocks: ['index', 'groupName'], groupName: 'g', count: 3 });
check('index 居首：预览与后端回填逐名一致',
  indexFirst, backendIndexFirstNames('g', '|', 3));
check('index 居首：三个名字互异',
  new Set(indexFirst).size, 3);
check('index 居首：与后端实测产物对齐',
  indexFirst, ['g', '-1|g', '-2|g']);

// 二十八、legacy UnifyName 的序号位置：与 Go 最终化对齐，序号在所有标签之后
check('legacy UnifyName + 速度标签：序号在整串末尾',
  previewNodeNames({
    ...base, blocks: [], unifyName: true, checkSpeed: true,
    suffix: '免费A', sample: { speed: 80 }, count: 2,
  }),
  ['mtf|80KB/s', 'mtf|80KB/s-1']);

// 二十八之二、legacy EnhancedTag 的 _N 编号：与 Go proxy/rename.go 的 key 计数器一致。
// key 优先 countryCodeTag，否则国家标签 country+"ˣ"；同 key 依次 _1/_2，
// 最终重名去重只处理完全重名，不会把 _1-1 变成 _2。
const enhancedBase = {
  ...base, blocks: [], enhancedTag: true, checkSpeed: true,
};
check('legacy EnhancedTag 同 key 同速度：_1/_2，不是 _1-1',
  previewNodeNames({ ...enhancedBase, sample: { speed: 80 }, count: 2 }),
  ['🇭🇰HK¹_1|80KB/s', '🇭🇰HK¹_2|80KB/s']);
check('legacy EnhancedTag 逐节点同 key 同速度：_1/_2',
  previewNodeNamesForNodes(enhancedBase, [
    { rawName: 'HK-hy2-01', country: 'HK', countryCodeTag: 'HK¹', speed: 80, ispTag: '' },
    { rawName: 'HK-hy2-01', country: 'HK', countryCodeTag: 'HK¹', speed: 80, ispTag: '' },
  ]),
  ['🇭🇰HK¹_1|80KB/s', '🇭🇰HK¹_2|80KB/s']);
check('legacy EnhancedTag 逐节点同 key 不同速度：_1/_2 且无重复 _1',
  previewNodeNamesForNodes(enhancedBase, [
    { rawName: 'HK-hy2-01', country: 'HK', countryCodeTag: 'HK¹', speed: 80, ispTag: '' },
    { rawName: 'HK-hy2-01', country: 'HK', countryCodeTag: 'HK¹', speed: 90, ispTag: '' },
  ]),
  ['🇭🇰HK¹_1|80KB/s', '🇭🇰HK¹_2|90KB/s']);
check('legacy EnhancedTag 无角标按国家标签计数：HKˣ_1/_2',
  previewNodeNamesForNodes({ ...enhancedBase, countryCodeTag: '' }, [
    { rawName: 'HK-hy2-01', country: 'HK', countryCodeTag: '', speed: 80, ispTag: '' },
    { rawName: 'HK-hy2-01', country: 'HK', countryCodeTag: '', speed: 90, ispTag: '' },
  ]),
  ['🇭🇰HKˣ_1|80KB/s', '🇭🇰HKˣ_2|90KB/s']);
check('legacy EnhancedTag 不同 key 各自从 _1 计数',
  previewNodeNamesForNodes(enhancedBase, [
    { rawName: 'HK-hy2-01', country: 'HK', countryCodeTag: 'HK¹', speed: 80, ispTag: '' },
    { rawName: 'JP-hy2-01', country: 'JP', countryCodeTag: 'JP¹', speed: 90, ispTag: '' },
  ]),
  ['🇭🇰HK¹_1|80KB/s', '🇯🇵JP¹_1|90KB/s']);

// 二十九、跨语言最终化契约：直接读共享样本，Go runner 读同一份文件
const namingPipelineContract = JSON.parse(
  readFileSync(path.join(scriptDir, '../../testdata/naming_pipeline_contract.json'), 'utf8'));
check('共享命名契约样本非空', namingPipelineContract.cases.length > 0, true);
for (const c of namingPipelineContract.cases) {
  const g = c.group;
  check(`共享命名契约：${c.id}`,
    previewNodeNamesForNodes({
      groupName: g.name,
      blocks: g.blocks,
      separator: g.separator,
      enhancedTag: g.enhancedTag,
      unifyName: g.unifyName,
      nodePrefix: g.nodePrefix,
      suffix: g.suffix,
      checkSpeed: g.checkSpeed,
      mediaCheck: g.mediaCheck,
      ispCheck: g.ispCheck,
      ispMode: g.ispMode,
      platforms: g.platforms,
    }, c.nodes),
    c.want);
}

console.log(`\n通过 ${passed} 项，失败 ${failed} 项`);
if (failed > 0) process.exit(1);

// 节点命名的纯函数实现（纯 JS，无类型、无依赖）。
//
// 【为什么是 .js 而不是 .ts】
// 这个文件要被两处消费：
//   1. namingPreview.ts 直接 re-export 给 React 组件用；
//   2. frontend/scripts/check-naming-preview.mjs 直接 import 做断言。
// 写成纯 JS 后断言脚本无需剥类型、无需构建，直接装载，验证的就是真实代码。
//
// 【与后端的关系】
// 复刻 check/check.go 的 buildNameFromBlocks 链路。
// 那边有一条反向注释指回本文件。改任何一方的命名规则，另一方必须同步，
// 否则预览会开始「说谎」——界面显示的名字与实际落盘不一致。
//
// 【模型】
// 名字由一串「有序块」拼成，块放在哪，产物就落在哪个位置。
// index 块特殊：它接在上一段后面（用短横线），序号本身由去重逻辑决定，
// 所以预览只能展示形态，不能展示真值。

// 块类型常量，与后端 config/group.go 的 NameBlock* 逐项对齐。
export const BLOCK_TYPES = {
  country: 'country',
  countryTag: 'countryTag',
  groupName: 'groupName',
  rawName: 'rawName',
  speed: 'speed',
  platform: 'platform',
  isp: 'isp',
  index: 'index',
  custom: 'custom',
};

// 平台检测厂商清单与展示名。与后端 config.KnownPlatforms 对齐；
// 展示顺序按界面习惯（AI/流媒体在前，IP 风险在后），检测顺序仍以平台清单/块顺序为准。
export const PLATFORM_VENDORS = [
  'openai', 'copilot', 'x', 'netflix', 'disney', 'youtube', 'gemini', 'tiktok', 'iprisk',
];
export const PLATFORM_LABELS = {
  openai: 'ChatGPT',
  copilot: 'Copilot',
  x: 'X',
  netflix: 'Netflix',
  disney: 'Disney+',
  youtube: 'YouTube',
  gemini: 'Gemini',
  tiktok: 'TikTok',
  iprisk: 'IP 风险',
};

// 厂商独立平台块的类型前缀：platform-<厂商>。与后端 config.PlatformNameBlockType 对齐。
export const PLATFORM_BLOCK_PREFIX = 'platform-';

export function platformBlockType(vendor) {
  return PLATFORM_BLOCK_PREFIX + String(vendor || '').trim().toLowerCase();
}

export function platformVendorOfBlock(type) {
  const t = String(type || '');
  if (!t.startsWith(PLATFORM_BLOCK_PREFIX)) return '';
  const v = t.slice(PLATFORM_BLOCK_PREFIX.length);
  return PLATFORM_VENDORS.includes(v) ? v : '';
}

// 默认顺序，与后端 OriginDefaultConfig 全局默认一致。
// 角标已并入 country 块（由 enhanced-tag 驱动），平台默认是旧聚合块：
// 展示/编辑时由 normalizeBlocksForEdit 按 platforms 展开为厂商独立块。
export const DEFAULT_NAME_BLOCKS = [
  BLOCK_TYPES.country,
  BLOCK_TYPES.index,
  BLOCK_TYPES.speed,
  BLOCK_TYPES.platform,
  BLOCK_TYPES.isp,
  BLOCK_TYPES.custom,
];

// 块在编辑器里的显示名。
export const BLOCK_LABELS = {
  country: '国家',
  countryTag: '角标（旧）',
  groupName: '组名',
  rawName: '原名',
  speed: '速度',
  platform: '平台（全部）',
  isp: 'ISP',
  index: '序号',
  custom: '自定义',
};
for (const vendor of PLATFORM_VENDORS) {
  BLOCK_LABELS[platformBlockType(vendor)] = PLATFORM_LABELS[vendor];
}

// 块分隔符三态解析：组级显式值（含空串 ""）优先，null/undefined 才继承全局；
// 全局为空/未配时返回 undefined，由预览核心回落默认 "|"。
export function resolveSeparator(ownSeparator, globalSeparator) {
  if (ownSeparator !== undefined && ownSeparator !== null) return String(ownSeparator);
  if (typeof globalSeparator === 'string' && globalSeparator !== '') return globalSeparator;
  return undefined;
}

// ISP 判定模式：组级非 null/undefined 即覆盖（显式空串归一 auto，
// 后端 ISPModeOf("")=auto），只有 null/undefined 才继承全局；两处都空默认 auto。
// local 与 auto 等价，仅 off 关闭 ISP 标签产出。
export function resolveIspMode(groupMode, globalMode) {
  if (groupMode !== undefined && groupMode !== null) {
    const g = String(groupMode).trim().toLowerCase();
    return g || 'auto';
  }
  const gl = String(globalMode ?? '').trim().toLowerCase();
  return gl || 'auto';
}

// YAML 标量去引号与行尾注释（只覆盖配置里实际会出现的简单形态）。
function yamlScalar(raw) {
  let v = String(raw ?? '').trim();
  if (!v) return '';
  const q = v[0];
  if (q === '"' || q === "'") {
    let out = '';
    for (let i = 1; i < v.length; i++) {
      const ch = v[i];
      if (q === "'" && ch === "'") {
        if (v[i + 1] === "'") {
          out += "'";
          i++;
          continue;
        }
        return out;
      }
      if (q === '"' && ch === '\\' && i + 1 < v.length) {
        const n = v[++i];
        out += n === 'n' ? '\n' : n === 't' ? '\t' : n;
        continue;
      }
      if (q === '"' && ch === '"') return out;
      out += ch;
    }
    return v.slice(1);
  }
  const hash = v.indexOf(' #');
  if (hash >= 0) v = v.slice(0, hash);
  return v.trim();
}

function pushFlowBlock(out, raw) {
  const item = String(raw || '');
  const typeM = item.match(/\btype\s*:\s*([^,}]+)/);
  if (!typeM) return;
  const block = { type: yamlScalar(typeM[1]) };
  const textM = item.match(/\btext\s*:\s*([^}]+)/);
  if (textM) block.text = yamlScalar(textM[1]);
  out.push(block);
}

// 从全局 config.yaml 原文解析命名预览需要的全局配置：
//   name-blocks：未写该键或只有空段（注释/空行/~）→ undefined（等同未配，
//                后端 OriginDefaultConfig 默认块列表）；
//                显式 [] → []（回退旧命名规则）；非空 → 有序块列表。
//   separator/isp-mode：只认顶层键，不碰 groups 里缩进的同名键。
export function parseGlobalNaming(yaml) {
  const lines = String(yaml || '').split(/\r?\n/);
  let nameBlocks;
  let separator;
  let ispMode;
  let enhancedTag;
  let minSpeed;
  let successLimit;
  let checkSpeed;
  let mediaCheck;
  let ispCheck;
  for (let i = 0; i < lines.length; i++) {
    const top = lines[i].match(/^([A-Za-z0-9_-]+)\s*:\s*(.*)$/);
    if (!top) continue;
    const key = top[1];
    const rawVal = top[2];
    if (key === 'separator') {
      const v = yamlScalar(rawVal);
      separator = v === '' ? undefined : v;
      continue;
    }
    if (key === 'isp-mode') {
      ispMode = yamlScalar(rawVal).toLowerCase();
      continue;
    }
    if (key === 'enhanced-tag') {
      const v = yamlScalar(rawVal).toLowerCase();
      if (v === 'true') enhancedTag = true;
      else if (v === 'false') enhancedTag = false;
      continue;
    }
    if (key === 'min-speed' || key === 'success-limit') {
      const v = Number(yamlScalar(rawVal));
      if (Number.isFinite(v)) {
        const n = Math.max(0, Math.trunc(v));
        if (key === 'min-speed') minSpeed = n;
        else successLimit = n;
      }
      continue;
    }
    if (key === 'speed-test-url') {
      // 全局默认测速开关 = speed-test-url 非空（与后端 CheckSpeed 口径一致）。
      checkSpeed = yamlScalar(rawVal).trim() !== '';
      continue;
    }
    if (key === 'media-check' || key === 'isp-check') {
      const v = yamlScalar(rawVal).toLowerCase();
      if (v === 'true' || v === 'yes' || v === '1' || v === 'on') {
        if (key === 'media-check') mediaCheck = true; else ispCheck = true;
      } else if (v === 'false' || v === 'no' || v === '0' || v === 'off') {
        if (key === 'media-check') mediaCheck = false; else ispCheck = false;
      }
      continue;
    }
    if (key !== 'name-blocks') continue;
    // 行尾注释不是值：`name-blocks: # 注释` 之后若跟着序列，必须按块解析，
    // 否则注释被当成内联标量、块列表被判成 []，预览退回旧规则。
    const inlineRaw = rawVal.trim();
    const inline = inlineRaw.startsWith('#') ? '' : yamlScalar(inlineRaw);
    if (inline === '[]') {
      nameBlocks = [];
      continue;
    }
    if (inline !== '' && inline !== '~' && inline.toLowerCase() !== 'null') {
      const blocks = [];
      const re = /\{[^}]*\}/g;
      let m;
      while ((m = re.exec(rawVal)) !== null) pushFlowBlock(blocks, m[0]);
      nameBlocks = blocks;
      continue;
    }
    const blocks = [];
    let cur = null;
    let j = i + 1;
    for (; j < lines.length; j++) {
      const rawLine = lines[j];
      if (!rawLine.trim() || rawLine.trim().startsWith('#')) continue;
      // goccy 落盘的序列项与键同缩进（`name-blocks:\n- { type: country }`），
      // 所以「无缩进」不能直接当块结束；只有无缩进且不是序列项才是下一个顶层键。
      if (!/^\s/.test(rawLine) && !/^\s*-(?:\s|$)/.test(rawLine)) break;
      const t = rawLine.trim();
      const dash = t.match(/^-\s*(.*)$/);
      if (dash) {
        if (cur) blocks.push(cur);
        cur = null;
        const item = dash[1].trim();
        if (!item) continue;
        if (item.startsWith('{')) {
          pushFlowBlock(blocks, item);
          continue;
        }
        const kv = item.match(/^([A-Za-z0-9_-]+)\s*:\s*(.*)$/);
        if (kv && kv[1] === 'type') cur = { type: yamlScalar(kv[2]) };
        else if (kv && kv[1] === 'text' && cur) cur.text = yamlScalar(kv[2]);
        continue;
      }
      const kv = t.match(/^([A-Za-z0-9_-]+)\s*:\s*(.*)$/);
      if (kv && cur) {
        if (kv[1] === 'type') cur.type = yamlScalar(kv[2]);
        else if (kv[1] === 'text') cur.text = yamlScalar(kv[2]);
      }
    }
    if (cur) blocks.push(cur);
    // 空段不是显式的空列表：`name-blocks:` 后只有注释/空行等价于没配，
    // 返回 undefined 让上层继承全局/默认；只有显式 `[]` 才表示「旧规则」。
    nameBlocks = blocks.length > 0 ? blocks : undefined;
    i = j - 1;
  }
  return { nameBlocks, separator, ispMode, enhancedTag, minSpeed, successLimit, checkSpeed, mediaCheck, ispCheck };
}

// 国家代码 → 国旗 emoji。与后端 proxy/rename.go 的 CountryCodeToFlag 对齐。
//
// 【输入必须是两个 ASCII 字母，不是中文国家名】
// 后端 res.Country 来自位置查询 API，是 "HK"/"JP"/"SG" 这种代码
// （真实产物里是 🇮🇹IT²_1、🇹🇭TH²_1）。预览沿用同一契约，不额外做
// 「中文名 → 代码」的映射——那层映射后端没有，加了反而会在某天骗人。
//
// 【为什么判据是正则而不是 code.length !== 2】
// 后端 Go 的 CountryCodeToFlag 用 `len(code) != 2` 判非法，而 Go 的 len
// 对字符串是**字节数**：'火星' 的 len 是 6，落进海盗旗分支。
// JS 的 '火星'.length 却是 2（按 UTF-16 码元算），直接照抄后端写法会把
// 中文名误判成合法代码并算出乱码（实测产出 𦈐𥟄）。
// 因此这里用「必须两个 ASCII 字母」表达后端真正想要的语义。
const TWO_LETTERS = /^[A-Za-z]{2}$/;

// 海盗旗（未知地区占位）：U+1F3F4 U+200D U+2620，不含变体选择符 VS16。
// 与后端 proxy/rename.go 的 PirateFlag 是同一序列；比较前两侧都剥 VS16，
// 不做「带/不带 VS16 各 contains 一次」的双形态判断。
export const PIRATE_FLAG = '\u{1F3F4}\u200D\u2620';
const stripVS16 = (s) => String(s ?? '').replace(/\uFE0F/g, '');

// 大洲码集合，与后端 proxy/rename.go 的 continentCodes 逐项对齐。
const CONTINENT_CODES = new Set(['AS', 'EU', 'AF', 'NA', 'SA', 'OC', 'AN']);

export function countryCodeToFlag(code) {
  if (!TWO_LETTERS.test(code)) return PIRATE_FLAG;
  const up = code.toUpperCase();
  // 大洲码按「无位置信息」处理，与后端一致
  if (CONTINENT_CODES.has(up)) return PIRATE_FLAG;
  const base = 0x1f1e6;
  const r1 = base + (up.charCodeAt(0) - 'A'.charCodeAt(0));
  const r2 = base + (up.charCodeAt(1) - 'A'.charCodeAt(0));
  return String.fromCodePoint(r1, r2);
}

// 国家代码 → 简体中文地区名。
// 必须与后端 proxy/rename.go 的 countryNames 表保持一致：
// 只收常见地区，未登记的回退成代码本身，与后端同一个口径。
const COUNTRY_NAMES = {
  HK: '香港', TW: '台湾', MO: '澳门',
  JP: '日本', KR: '韩国', KP: '朝鲜',
  SG: '新加坡', MY: '马来西亚', TH: '泰国', VN: '越南',
  PH: '菲律宾', ID: '印尼', IN: '印度', PK: '巴基斯坦',
  US: '美国', CA: '加拿大', MX: '墨西哥', BR: '巴西',
  AR: '阿根廷', CL: '智利', PE: '秘鲁', CO: '哥伦比亚',
  GB: '英国', IE: '爱尔兰', FR: '法国', DE: '德国',
  NL: '荷兰', BE: '比利时', LU: '卢森堡', CH: '瑞士',
  AT: '奥地利', IT: '意大利', ES: '西班牙', PT: '葡萄牙',
  SE: '瑞典', NO: '挪威', DK: '丹麦', FI: '芬兰',
  IS: '冰岛', PL: '波兰', CZ: '捷克', SK: '斯洛伐克',
  HU: '匈牙利', RO: '罗马尼亚', BG: '保加利亚', GR: '希腊',
  UA: '乌克兰', RU: '俄罗斯', TR: '土耳其', IL: '以色列',
  AE: '阿联酋', SA: '沙特', QA: '卡塔尔', KW: '科威特',
  EG: '埃及', ZA: '南非', NG: '尼日利亚', KE: '肯尼亚',
  AU: '澳大利亚', NZ: '新西兰', CN: '中国',
};

// country 块产物：国旗 + 中文地区名。与后端 proxy.CountryDisplay 对齐。
export function countryDisplay(code) {
  const raw = String(code || '').trim();
  if (!raw) return '';
  const up = raw.toUpperCase();
  // 大洲码与国家码字面撞车（SA 既是南美洲也是沙特）。与后端一致：
  // 无法区分时按「无位置信息」处理，只给海盗旗 + 代码，不查中文名表，
  // 否则会产出「海盗旗 + 沙特」这种旗说不认识、名字却断言是沙特的自相矛盾产物。
  if (CONTINENT_CODES.has(up)) return PIRATE_FLAG + ' ' + up;
  const flag = countryCodeToFlag(raw);
  const name = COUNTRY_NAMES[up] || up;
  return flag + ' ' + name;
}

// 角标（如 HK² / HK⁻¹ / HK¹⁺）挂在国家段后的尾缀：与后端 countryTagSuffix 同口径，
// 以两位 ASCII 字母开头时去掉国家码只留上标；否则原样返回。
export function countryTagSuffix(tag) {
  const t = String(tag ?? '').trim();
  if (!t) return '';
  if (/^[A-Za-z]{2}/.test(t)) return t.slice(2).trim();
  return t;
}

// 把块列表归一为「编辑器可见」的形态（不修改入参）：
//   - undefined/null：用默认六块；显式 [] 保持空（走旧规则）。
//   - 丢弃旧 countryTag 块（角标已由 enhanced-tag 作用到 country 块）。
//   - 厂商块去重；出现厂商块时移除旧聚合 platform 块。
//   - 没有厂商块时，把旧聚合 platform 块按 platforms 清单展开成厂商独立块。
// 统一返回新数组，元素为 { type, text? }。
export function normalizeBlocksForEdit(blocks, platforms) {
  const src = (blocks === undefined || blocks === null)
    ? DEFAULT_NAME_BLOCKS.map(t => ({ type: t }))
    : (Array.isArray(blocks) ? blocks : []);
  const out = [];
  const seenVendor = new Set();
  let hasVendor = false;
  for (const raw of src) {
    const type = typeof raw === 'string' ? raw : (raw && typeof raw.type === 'string' ? raw.type : '');
    if (!type || type === 'countryTag') continue;
    const vendor = platformVendorOfBlock(type);
    if (vendor) {
      hasVendor = true;
      if (seenVendor.has(vendor)) continue;
      seenVendor.add(vendor);
      out.push({ type });
      continue;
    }
    if (type === 'custom') {
      out.push({ type, text: raw && typeof raw === 'object' && raw.text !== undefined ? String(raw.text) : '' });
      continue;
    }
    if (type === 'country' || type === 'groupName' || type === 'rawName' ||
        type === 'speed' || type === 'isp' || type === 'index' || type === 'platform') {
      out.push({ type });
    }
  }
  if (hasVendor) {
    return out.filter(b => b.type !== 'platform');
  }
  const list = [];
  const seen = new Set();
  const platList = Array.isArray(platforms) ? platforms : [];
  for (const b of out) {
    if (b.type !== 'platform') {
      list.push(b);
      continue;
    }
    for (const raw of platList) {
      const vendor = String(raw ?? '').trim().toLowerCase();
      if (!PLATFORM_VENDORS.includes(vendor) || seen.has(vendor)) continue;
      seen.add(vendor);
      list.push({ type: platformBlockType(vendor) });
    }
  }
  return list;
}

// 块默认排列顺序：只用于自动补块/按钮加块决定插入位置，不重排用户已摆好的块。
function blockRank(type) {
  if (type === 'country') return 0;
  if (type === 'groupName') return 1;
  if (type === 'rawName') return 2;
  if (type === 'index') return 3;
  if (type === 'speed') return 4;
  if (type === 'platform') return 5;
  const vendor = platformVendorOfBlock(type);
  if (vendor) return 5 + PLATFORM_VENDORS.indexOf(vendor);
  if (type === 'isp') return 20;
  if (type === 'custom') return 21;
  return 30;
}

function blockTypeOf(b) {
  return typeof b === 'string' ? b : (b && typeof b.type === 'string' ? b.type : '');
}

// 把 additions 插入 base 的默认位置（不重排 base 已有块）。
// 非 custom 的同类型块（含同一厂商块）已存在则跳过，永不产生重复块。
export function insertBlocksByOrder(base, additions) {
  const out = (Array.isArray(base) ? base : []).map(b => (typeof b === 'string' ? { type: b } : { ...b }));
  for (const raw of (Array.isArray(additions) ? additions : [])) {
    const add = typeof raw === 'string' ? { type: raw } : { ...raw };
    if (!add.type) continue;
    if (add.type !== 'custom' && out.some(b => b.type === add.type)) continue;
    const rank = blockRank(add.type);
    let at = out.findIndex(b => blockRank(b.type) > rank);
    if (at < 0) at = out.length;
    out.splice(at, 0, add);
  }
  return out;
}

// 块归属：speed 归「带宽测速」，isp 归「ISP 类型打标」，
// 旧聚合 platform 与全部厂商块归「流媒体AI检测」。
export function blockCategory(type) {
  if (type === 'speed') return 'speed';
  if (type === 'isp') return 'isp';
  if (type === 'platform' || platformVendorOfBlock(type)) return 'media';
  return '';
}

// 探测开关切换后应得到的新块列表：
//   on=true  → 补齐归属块（媒体检测按 platforms 清单补厂商块；缺哪个补哪个）；
//   on=false → 移除归属块（媒体检测连同旧聚合块与全部厂商块一起移除）。
export function blocksWithCategory(base, category, on, platforms) {
  const list = (Array.isArray(base) ? base : []).map(b => (typeof b === 'string' ? { type: b } : { ...b }));
  if (!on) return list.filter(b => blockCategory(b.type) !== category);
  if (category === 'speed') return insertBlocksByOrder(list, [{ type: 'speed' }]);
  if (category === 'isp') return insertBlocksByOrder(list, [{ type: 'isp' }]);
  if (category === 'media') {
    const seen = new Set();
    const adds = [];
    for (const raw of (Array.isArray(platforms) ? platforms : [])) {
      const vendor = String(raw ?? '').trim().toLowerCase();
      if (!PLATFORM_VENDORS.includes(vendor) || seen.has(vendor)) continue;
      seen.add(vendor);
      adds.push({ type: platformBlockType(vendor) });
    }
    return insertBlocksByOrder(list, adds);
  }
  return list;
}

// 按探测开关过滤可见块：关闭的开关对应块不展示、也不随其它编辑写回配置。
// 用于初始草稿与预览（继承来的默认块可能包含尚未开启的类别）；
// 开关打开时由 blocksWithCategory 按默认位置补回。
export function filterBlocksBySwitches(blocks, input) {
  const { checkSpeed = false, mediaCheck = false, ispCheck = false } = input || {};
  const out = [];
  for (const raw of (Array.isArray(blocks) ? blocks : [])) {
    const b = typeof raw === 'string' ? { type: raw } : { ...raw };
    const category = blockCategory(b.type);
    if (category === 'speed' && !checkSpeed) continue;
    if (category === 'media' && !mediaCheck) continue;
    if (category === 'isp' && !ispCheck) continue;
    out.push(b);
  }
  return out;
}

// 同级添加按钮的显示清单：开关决定对应类别是否出现。
export function quickAddBlockTypes(input) {
  const { checkSpeed = false, mediaCheck = false, ispCheck = false } = input || {};
  const types = ['country', 'groupName', 'index', 'rawName'];
  if (checkSpeed) types.push('speed');
  if (mediaCheck) {
    for (const vendor of PLATFORM_VENDORS) types.push(platformBlockType(vendor));
  }
  if (ispCheck) types.push('isp');
  types.push('custom');
  return types;
}

// 一位小数的十进制舍入，口径与 Go 的 strconv.FormatFloat(x, 'f', 1, 64) 相同：
// 恰好落在中间值时取偶数（1.25 -> 1.2），而 JS 的 Math.round / toFixed 是
// 一律进位（1.25 -> 1.3）。用整数拼串，避免 n/10 再引入一次浮点误差。
function fixed1(x) {
  const scaled = x * 10;
  const floor = Math.floor(scaled);
  const diff = scaled - floor;
  let n;
  if (diff > 0.5) n = floor + 1;
  else if (diff < 0.5) n = floor;
  else n = floor % 2 === 0 ? floor : floor + 1;
  return `${Math.floor(n / 10)}.${n % 10}`;
}

// 速度标签：<100 用 KB/s，>=100 用 MB/s。与后端 speedLabel 对齐。
// 后端入参是 int，这里先截断再判分支：99.6 在后端是 99KB/s，
// 若先按浮点判 <100 再四舍五入会得到 100KB/s。
export function speedLabel(speed) {
  const kb = Math.trunc(speed);
  if (!(kb > 0)) return '';
  if (kb < 100) return String(kb) + 'KB/s';
  return fixed1(kb / 1024) + 'MB/s';
}

// ISP 标签是否产出：isp-check 关闭或 isp-mode=off 时不产标签；
// local 与 auto 等价（后端 ISPModeOf 口径）。
function ispLabelFor(input) {
  if (!input.ispCheck) return '';
  if (String(input.ispMode ?? '').trim().toLowerCase() === 'off') return '';
  const s = input.sample || {};
  return typeof s.ispTag === 'string' ? s.ispTag.trim() : '';
}

// 生成示例标签（速度 / 平台 / ISP）。这些是编造的示例值，不是探测结果。
//
// 返回值 { tags: string[], fromProbe: boolean[] }，后者标记每个标签是否来自真实探测。
// 预览没有真实探测数据，编造的示例值一律标 false，避免界面把示意值当真值展示；
// 调用方再用总括文案（「速度、平台、ISP 是探测结果，预览里是示例值」）统一说明来源。
export function sampleTags(input) {
  const s = input.sample || {};
  const tags = [];
  const fromProbe = [];

  // 速度/ISP 缺失按后端零值：speedLabel(<=0)=''、ISPCheck 无标签则不产。
  // 显式 DEMO_SAMPLE 仍带示例值（fromProbe=false 披露），此处不虚构缺失项。
  if (input.checkSpeed) {
    const speed = typeof s.speed === 'number' ? s.speed : 0;
    const label = speedLabel(speed);
    if (label) {
      tags.push(label);
      fromProbe.push(false);
    }
  }

  // 平台标签：baseName 取预览实际前缀（sample.baseName 缺省用 countryCodeTag/rawName 兜底），
  // 使 X 的 ⁻¹/海盗旗 抑制与真正拼块路径一致，而不是空串恒不抑制。
  if (input.mediaCheck) {
    const baseName = typeof s.baseName === 'string' ? s.baseName
      : (input.countryCodeTag || input.rawName || '');
    for (const t of platformTagsFor(input, baseName)) {
      tags.push(t);
      fromProbe.push(false);
    }
  }

  const isp = ispLabelFor(input);
  if (isp) {
    tags.push(isp);
    fromProbe.push(false);
  }

  return { tags, fromProbe };
}

// 地区码等价比较：后端在 YT / Gemini / TikTok 分支一律用 strings.EqualFold
// （check/check.go:2049,2099,2103,2122），前端用 === 会在 country 为小写
// （如 'hk'）时多产出 YT-hk 这类标签。
function sameRegion(a, b) {
  return String(a ?? '').toUpperCase() === String(b ?? '').toUpperCase();
}

// 只算平台块产出的标签（不含速度与 ISP）。
// 与后端 platformTagsFor 对齐：MediaCheck 关闭时不产出任何平台标签；
// sample.unlocked 未明确给出的项按后端零值处理（false/空），不虚构解锁。
// baseName 须为「拼平台块之前的已拼前缀」：后端 X 标签在 baseName 含
// 「⁻¹」或「海盗旗」时不产出（国家角标为封锁标记、或未知地区占位）。
export function platformTagsFor(input, baseName = '') {
  if (!input.mediaCheck) return [];
  const tags = [];
  const s = input.sample || {};
  const unlocked = s.unlocked || {};
  const list = (input.platforms || []).map(p => String(p).toLowerCase());

  for (const plat of list) {
    switch (plat) {
      case 'openai':
        // 后端 Res.Openai/OpenaiWeb 是 bool 零值：字段缺失即 false。
        // JS 侧 openai 缺失(===undefined)与后端零值同构，只认 openai!==true 且 openaiWeb===true 产 GPT；
        // 此前要求 openai===false 显式给出才产，缺失字段的样例会漏标。
        if (unlocked.openai === true) tags.push('GPT⁺');
        else if (unlocked.openai !== true && unlocked.openaiWeb === true) tags.push('GPT');
        break;
      case 'copilot':
        if (unlocked.copilot === true && unlocked.copilotAPI) tags.push('CP');
        else if (unlocked.copilot === true) tags.push('CP⁻');
        break;
      case 'x':
        if (unlocked.x === true && !baseName.includes('⁻¹') && !stripVS16(baseName).includes(PIRATE_FLAG)) tags.push('X');
        break;
      case 'netflix':
        if (unlocked.netflix === true) tags.push('NF');
        break;
      case 'disney':
        if (unlocked.disney === true) tags.push('D+');
        break;
      case 'youtube': {
        const yt = typeof unlocked.youtube === 'string' ? unlocked.youtube : '';
        if (yt === '') break;
        const noPremium = yt.endsWith('⁻');
        const region = noPremium ? yt.slice(0, -1) : yt;
        // 无地区或 CN（封锁）不产出标签；异地输出 YT-<region>，noPremium 才追加 ⁻。
        if (region === '' || sameRegion(region, 'CN')) break;
        const suffix = noPremium ? '⁻' : '';
        const tag = !sameRegion(region, input.country) ? 'YT-' + region + suffix : 'YT' + suffix;
        tags.push(tag);
        break;
      }
      case 'gemini': {
        const g = typeof unlocked.gemini === 'string' ? unlocked.gemini : '';
        // 后端只认 AccessNormal/Blocked/Suspect；样例枚举外（含未知串）不产。
        if (g !== 'normal' && g !== 'eu' && g !== 'suspect' && g !== 'blocked') break;
        if (g === 'blocked') break;
        const gRegion = typeof unlocked.geminiRegion === 'string' ? unlocked.geminiRegion : '';
        // 后端：g.Region 为空直接 continue，此样例入参等价：显式 region 缺失则不产出。
        if (!gRegion) break;
        if (g === 'suspect') { tags.push('GMˀ'); break; }
        const tag = g === 'eu' ? 'GM⁻' : 'GM';
        tags.push(!sameRegion(gRegion, input.country) ? tag + '-' + gRegion : tag);
        break;
      }
      case 'iprisk': {
        const risk = typeof unlocked.ipRisk === 'string' ? unlocked.ipRisk : '';
        if (risk) tags.push(risk);
        break;
      }
      case 'tiktok': {
        const tk = typeof unlocked.tiktok === 'string' ? unlocked.tiktok : '';
        if (tk) tags.push(sameRegion(tk, input.country) ? 'TK' : 'TK-' + tk);
        break;
      }
    }
  }
  return tags;
}

// 索引占位符。真实序号由去重逻辑决定，预览只展示它的位置。
export const INDEX_PLACEHOLDER = '\u0000index\u0000';

// 按块拼装渲染段。indexToken 为 null 时 index 块不产出内容；
// editor 控制 rawName 是否显示为 [原名]（编辑器形态）。
function renderBlockSegments(input, blocks, sep, indexToken, editor) {
  const sample = input.sample || {};
  const segments = [];
  const join = (seg) => {
    const v = String(seg === undefined || seg === null ? '' : seg).trim();
    if (v) segments.push(v);
  };

  for (const b of blocks) {
    const type = typeof b === 'string' ? b : b.type;
    const text = typeof b === 'string' ? '' : (b.text || '');

    switch (type) {
      case 'country': {
        let display = String(countryDisplay(input.country) || '').trim();
        // 角标已并入国家块：开关打开时直接接在国家段尾部（如 🇭🇰 香港²）。
        // 国家取不到值时 display 为空，角标不会孤立输出（与后端同口径）。
        if (display && input.enhancedTag) display += countryTagSuffix(input.countryCodeTag);
        join(display);
        continue;
      }
      case 'countryTag':
        // 旧独立角标块已并入 country 块；配置归一后不会出现，出现也忽略。
        break;
      case 'groupName':
        join(input.groupName);
        break;
      case 'rawName':
        join(editor ? '[' + (input.rawName || '节点原名') + ']' : input.rawName);
        break;
      case 'speed': {
        if (input.checkSpeed) {
          const speed = typeof sample.speed === 'number' ? sample.speed : 0;
          join(speedLabel(speed));
        }
        break;
      }
      case 'platform': {
        const prefix = segments.join(sep);
        for (const t of platformTagsFor(input, prefix)) join(t);
        break;
      }
      default: {
        // 厂商独立平台块：只在自身位置输出该厂商的标签，不依赖全局平台清单。
        const vendor = platformVendorOfBlock(type);
        if (vendor) {
          const prefix = segments.join(sep);
          for (const t of platformTagsFor({ ...input, platforms: [vendor] }, prefix)) join(t);
        }
        break;
      }
      case 'isp':
        join(ispLabelFor(input));
        break;
      case 'index':
        // 占位符接在 index 前已有段之后；index 位于首段时占位符自成基名段，
        // 后续用原 separator 连接后面的段（与 Go buildNameFromBlocks 同口径）。
        if (indexToken !== null && indexToken !== undefined) {
          if (segments.length > 0) segments[segments.length - 1] += indexToken;
          else segments.push(indexToken);
        }
        break;
      case 'custom':
        join(text);
        break;
    }
  }
  return segments;
}

// 块模式的占位符名：index 位置写入 NUL 占位符；空名兜底与后端 fallbackEmptyName 同口径
// （raw_name → 组名；含 index 时在兜底名后保留占位符）。
function blockNameWithPlaceholder(input, blocks, sep) {
  const joined = renderBlockSegments(input, blocks, sep, INDEX_PLACEHOLDER, false).join(sep);
  if (joined.split(INDEX_PLACEHOLDER).join('').trim()) return joined;
  const hasIndex = blocks.some(b => (typeof b === 'string' ? b : b.type) === 'index');
  let fb = String(input.rawName || '').trim();
  if (!fb) fb = String(input.groupName || '').trim();
  if (!fb) return joined;
  return hasIndex ? fb + INDEX_PLACEHOLDER : fb;
}

// 单个节点按组内第 num 个（从 1 起）回填占位符：
// 首个节点去掉占位符并处理暴露的分隔符，后续节点替换成 -序号。
function resolveSingleNodePlaceholder(name, num, separator) {
  if (!name.includes(INDEX_PLACEHOLDER)) return name;
  if (num > 1) return name.split(INDEX_PLACEHOLDER).join('-' + (num - 1));
  return dropIndexPlaceholder(name, separator);
}

// 删除名字里的全部 index 占位符，并按占位符位置处理因删除暴露的分隔符。
// 与 utils.dropIndexPlaceholder 逐条对齐：占位符在开头或居中且两侧有分隔符时裁掉右侧一个，
// 在结尾或其余位置不动（rawName 自带的分隔符属于节点名本身）。
function dropIndexPlaceholder(name, separator) {
  const ph = INDEX_PLACEHOLDER;
  for (;;) {
    const i = name.indexOf(ph);
    if (i < 0) return name;
    const before = name.slice(0, i);
    let after = name.slice(i + ph.length);
    const atStart = i === 0;
    const atEnd = i + ph.length === name.length;
    const leftSep = separator !== '' && before.endsWith(separator);
    const rightSep = separator !== '' && after.startsWith(separator);
    if ((atStart && rightSep) || (!atStart && !atEnd && leftSep && rightSep)) {
      after = after.slice(separator.length);
    }
    name = before + after;
  }
}

// 把逐节点占位符名按「占位符左侧文本」分组回填：
// 首节点去占位符，后续节点替换 -1/-2…，与 utils.ResolveIndexPlaceholders 同口径。
function resolveIndexPlaceholdersForNodes(names, separator) {
  const seen = new Map();
  const out = [];
  for (const name of names) {
    if (!name.includes(INDEX_PLACEHOLDER)) {
      out.push(name);
      continue;
    }
    const left = name.slice(0, name.indexOf(INDEX_PLACEHOLDER));
    const cur = seen.get(left) ?? 0;
    seen.set(left, cur + 1);
    if (cur === 0) {
      out.push(dropIndexPlaceholder(name, separator));
    } else {
      out.push(name.split(INDEX_PLACEHOLDER).join('-' + cur));
    }
  }
  return out;
}

// 最终重名去重：与 utils.RenameDuplicateNodes 等价（首现保留，重名从 -1 起找空位；
// 空白名兜底为 node）。序号追加到最终名字末尾，不参与任何块拼接。
function dedupeFinalNames(names) {
  const nameCount = new Map();
  const out = [];
  for (let name of names) {
    if (typeof name !== 'string') {
      out.push(name);
      continue;
    }
    if (name.trim() === '') name = 'node';
    if (nameCount.has(name)) {
      let i = nameCount.get(name);
      let next;
      for (;; i++) {
        next = name + '-' + i;
        if (!nameCount.has(next)) break;
      }
      nameCount.set(name, i + 1);
      nameCount.set(next, 1);
      out.push(next);
    } else {
      nameCount.set(name, 1);
      out.push(name);
    }
  }
  return out;
}

/**
 * 按块列表拼装预览用的名字（尚未补序号）。
 *
 * 编辑器里块用 [方括号] 标识，最终名字里不出现方括号：
 * 方括号只是「这块还没换成真实数据」的占位显示，由调用方决定展示还是消掉。
 *
 * 参数 showPlaceholders=true 时返回编辑器形态（[节点原名]、[序号]），
 * false 时返回接近真实产物的形态（序号已按组内次序填入）。
 */
export function previewNameFromBlocks(input, n, showPlaceholders) {
  // 三态：undefined 未配置 → 默认块；显式 [] → 旧规则等价预览（不回填默认块）。
  const blocks = (input.blocks === undefined || input.blocks === null)
    ? DEFAULT_NAME_BLOCKS.map(t => ({ type: t }))
    : input.blocks;
  const num = n || 1;
  if (blocks.length === 0) {
    return legacyName(input, num, showPlaceholders);
  }

  // 未配置（undefined/null）回退默认 "|"，显式空串 "" 表示不使用分隔符。
  const sep = (input.separator === undefined || input.separator === null)
    ? '|'
    : String(input.separator);

  if (!showPlaceholders) {
    // 内部一律先生成 NUL 占位符名，再按组内第 n 个回填；逐节点 API 直接用占位符名分组。
    return resolveSingleNodePlaceholder(blockNameWithPlaceholder(input, blocks, sep), num, sep);
  }

  const joined = renderBlockSegments(input, blocks, sep, '[' + num + ']', true).join(sep);
  const hasIndexBlock = blocks.some(b => (typeof b === 'string' ? b : b.type) === 'index');
  // 空名判定剥掉「无段 index」的裸占位 [n]（编辑器形态）：普通形态无段时本为空串。
  const isBareIndexPlaceholder = /^\[\d+\]$/.test(joined.trim());
  const effectiveName = isBareIndexPlaceholder ? '' : joined;
  return fallbackEmptyName(effectiveName, input.rawName, input.groupName, true, num, hasIndexBlock);
}

// 块模式空名兜底：与后端 fallbackEmptyName 对齐（raw_name → 组名，保留 index 占位）。
// 预览形态：showPlaceholders=true 时 index 块已渲染为 [n]，无段时补在兜底名后；
function fallbackEmptyName(name, rawName, groupName, showPlaceholders, n, hasIndex) {
  if (name.trim()) return name;
  let fb = String(rawName || '').trim();
  if (!fb) fb = String(groupName || '').trim();
  if (!fb) return name;
  if (showPlaceholders) {
    return hasIndex ? fb + '[' + (n || 1) + ']' : fb;
  }
  if (hasIndex && n > 1) return fb + '-' + (n - 1);
  return fb;
}

/**
 * 逐节点预览最终名字。
 *
 * 每个节点用自身的 rawName/country/countryCodeTag/speed/ispTag 覆盖 input 的对应输入，
 * 其余（组名、块、开关、平台等）沿用现有规则。块模式按 index 占位符左侧基名分组回填；
 * legacy 的 EnhancedTag 按 Go proxy/rename.go 的 key 计数器生成 _N，其余 legacy 分支
 * 每节点以 n=1 生成基础名与标签；最后由重名去重补 -1/-2。
 */
export function previewNodeNamesForNodes(input, nodes) {
  const list = Array.isArray(nodes) ? nodes : [];
  const legacy = input.blocks !== undefined && input.blocks !== null && input.blocks.length === 0;
  const blocks = (input.blocks === undefined || input.blocks === null)
    ? DEFAULT_NAME_BLOCKS.map(t => ({ type: t }))
    : input.blocks;
  const sep = (input.separator === undefined || input.separator === null)
    ? '|'
    : String(input.separator);

  const rawNames = [];
  const legacyEnhancedCounters = new Map();
  for (const node of list) {
    const perNode = previewInputForNode(input, node);
    if (legacy || blocks.length === 0) {
      // EnhancedTag 与 Go Rename 对齐：同 key 依次 _1/_2，计数发生在标签拼接之前；
      // UnifyName 优先于 EnhancedTag，仍走 n=1 + 最终重名去重。
      let legacyNum = 1;
      if (perNode.enhancedTag && !perNode.unifyName) {
        const key = enhancedTagCounterKey(perNode);
        const next = (legacyEnhancedCounters.get(key) ?? 0) + 1;
        legacyEnhancedCounters.set(key, next);
        legacyNum = next;
      }
      rawNames.push(legacyName(perNode, legacyNum, false));
    } else {
      rawNames.push(blockNameWithPlaceholder(perNode, blocks, sep));
    }
  }
  return dedupeFinalNames(resolveIndexPlaceholdersForNodes(rawNames, sep));
}

// legacy EnhancedTag 的计数器 key，与 Go proxy/rename.go 的 Rename 对齐：
// countryCodeTag 非空用角标，否则用国家标签 country+"ˣ"，再否则空串。
function enhancedTagCounterKey(input) {
  const tag = input.countryCodeTag === undefined || input.countryCodeTag === null
    ? ''
    : String(input.countryCodeTag);
  if (tag !== '') return tag;
  const country = input.country === undefined || input.country === null
    ? ''
    : String(input.country);
  if (country !== '') return country + 'ˣ';
  return country;
}

// 逐节点字段覆盖：只覆盖 rawName/country/countryCodeTag/sample.speed/sample.ispTag。
function previewInputForNode(input, node) {
  const n = node && typeof node === 'object' ? node : {};
  const sample = { ...(input.sample || {}) };
  if (n.speed !== undefined) sample.speed = n.speed;
  if (n.ispTag !== undefined) sample.ispTag = n.ispTag;
  return {
    ...input,
    rawName: n.rawName !== undefined ? n.rawName : input.rawName,
    country: n.country !== undefined ? n.country : input.country,
    countryCodeTag: n.countryCodeTag !== undefined ? n.countryCodeTag : input.countryCodeTag,
    sample,
  };
}

/**
 * 预览最终节点的名字（返回纯字符串数组）。
 *
 * 保留兼容包装：按 input.count（默认 3，上下限 1..8）展开重复节点，
 * 复用逐节点 API 的最终化（index 位置回填与重名去重）。
 */
export function previewNodeNames(input) {
  const count = Math.max(1, Math.min(input.count ?? 3, 8));
  const sample = input.sample || {};
  const nodes = [];
  for (let i = 0; i < count; i++) {
    nodes.push({
      rawName: input.rawName,
      country: input.country,
      countryCodeTag: input.countryCodeTag,
      speed: sample.speed,
      ispTag: sample.ispTag,
    });
  }
  return previewNodeNamesForNodes(input, nodes);
}

// 把块配置统一成类型字符串数组（编辑器与断言脚本都可能传入两种形态）。
export function resolveBlocks(input) {
  // 三态：undefined/null 未配置 → 默认块；显式 [] → 空（走旧规则，由 previewNameFromBlocks 处理）。
  const blocks = (input.blocks === undefined || input.blocks === null)
    ? DEFAULT_NAME_BLOCKS
    : input.blocks;
  return blocks.map(b => (typeof b === 'string' ? b : b.type));
}

// 把块列表渲染成编辑器显示形态：块之间用分隔符，缺少数据的块显示方括号占位。
export function editorPreview(input, n) {
  return previewNameFromBlocks({ ...input, count: 1 }, n || 1, true);
}

// 判断当前是否走块模式（供界面做说明文案）。
export function previewBranch(input) {
  if (input.blocks !== undefined && input.blocks !== null && input.blocks.length === 0) return 'legacy';
  return resolveBlocks(input).length > 0 ? 'blocks' : 'raw';
}

// 旧规则等价预览（与后端 check/check.go 的 switch + 标签拼接对齐）。
// 后端三态：显式空块 → 走旧 switch；未配块 → 继承 OriginDefaultConfig 默认块列表（迁移已写块的配置整体覆盖）。
// 前端 undefined 未配 → 默认块预览；[] 显式空 → 本函数，绝不回填默认块列表。
// legacy 字段（unifyName/enhancedTag/nodePrefix/suffix）由 namingFieldsFromDraft 从草稿补齐；
// 直接调用本模块的脚本未传时按全关处理（保持原始名）。
export function legacyName(input, n, showPlaceholders) {
  const num = n || 1;
  let name = '';
  const prefix = String(input.nodePrefix || '').trim();
  if (input.unifyName) {
    const base = prefix || String(input.groupName || '').trim();
    if (showPlaceholders) {
      name = '[' + base + ']';
    } else {
      name = base;
    }
  } else if (input.enhancedTag) {
    // 与后端 Rename(country, countryTag, true) 对齐；预览序号从 1 起算（后缀 _N）。
    let label = '';
    if (input.countryCodeTag) label = String(input.countryCodeTag);
    else if (input.country) label = String(input.country) + 'ˣ';
    const flag = countryCodeToFlag(input.country || '');
    const core = flag + label + '_' + num;
    name = showPlaceholders ? prefix + '[' + core + ']' : prefix + core;
  } else if (prefix) {
    name = showPlaceholders ? prefix + '[' + (input.rawName || '节点原名') + ']' : prefix + (input.rawName || '');
  } else {
    name = showPlaceholders ? '[' + (input.rawName || '节点原名') + ']' : (input.rawName || '');
  }
  if (name === '' || name === '[]') {
    return showPlaceholders ? '（空名占位：后端旧规则在无组名/原始名时产出空名）' : '';
  }
  // 标签拼接：速度 → 平台 → suffix（统一命名跳过）→ ISP，与后端顺序一致
  const tags = [];
  const sample = input.sample || {};
  if (input.checkSpeed) {
    const speed = typeof sample.speed === 'number' ? sample.speed : 0;
    const label = speedLabel(speed);
    if (label) tags.push(label);
  }
  if (input.mediaCheck) {
    for (const t of platformTagsFor(input, name)) tags.push(t);
  }
  if (!input.unifyName && input.suffix) {
    const s = String(input.suffix).trim();
    if (s) tags.push(s);
  }
  const _isp = ispLabelFor(input);
  if (_isp) tags.push(_isp);
  if (tags.length > 0) name += '|' + tags.join('|');
  // UnifyName 的序号与后端最终化一致：所有标签拼接完成后再追加到整串末尾。
  // 编辑器形态只显示 [基础名] 占位，不追加真实序号。
  if (input.unifyName && !showPlaceholders && num > 1) name += '-' + (num - 1);
  return name;
}

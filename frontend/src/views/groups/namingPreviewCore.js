// 节点命名的纯函数实现（纯 JS，无类型、无依赖）。
//
// 【为什么是 .js 而不是 .ts】
// 这个文件要被两处消费：
//   1. namingPreview.ts 直接 re-export 给 React 组件用；
//   2. frontend/scripts/check-naming-preview.mjs 直接 import 做断言。
// 写成纯 JS 后断言脚本无需剥类型、无需构建，直接装载，验证的就是真实代码。
//
// 【与后端的关系】
// 复刻 check/check.go 的 updateProxyName 链路（约 1425-1630 行）。
// 那边有一条反向注释指回本文件。改任何一方的命名规则，另一方必须同步，
// 否则预览会开始「说谎」——界面显示的名字与实际落盘不一致。
//
// 优先级：UnifyName ＞ EnhancedTag ＞ NodePrefix ＞ 保持原名（后端 switch 的真实顺序）。
// 标签拼接顺序：速度 → 平台 → 后缀 → ISP（后端 tags 数组的真实追加顺序）。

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

// 大洲码集合，与后端 proxy/rename.go 的 continentCodes 逐项对齐。
//
// 为什么预览也必须抑制：上游 checkip 对 CN 节点返回的是**大洲码** "AS"（亚洲），
// 而 ISO 里 AS 是美属萨摩亚。后端 isContinentCode 命中时把国旗置空走海盗旗；
// 预览若不做同样处理，中国节点会显示 🇦🇸 而实际产物是 🏴‍☠ ——
// 这正是项目定性的「预览说谎比不预览更糟」。
const CONTINENT_CODES = new Set(['AS', 'EU', 'AF', 'NA', 'SA', 'OC', 'AN']);

export function countryCodeToFlag(code) {
  if (!TWO_LETTERS.test(code)) return '🏴‍☠';
  const up = code.toUpperCase();
  // 大洲码按「无位置信息」处理，与后端一致
  if (CONTINENT_CODES.has(up)) return '🏴‍☠';
  const base = 0x1f1e6;
  const r1 = base + (up.charCodeAt(0) - 'A'.charCodeAt(0));
  const r2 = base + (up.charCodeAt(1) - 'A'.charCodeAt(0));
  return String.fromCodePoint(r1, r2);
}

// 生成第 n 个节点的基础名（不含后缀标签与去重序号）。
export function baseName(input, n) {
  const prefix = input.nodePrefix.trim();
  const groupName = input.groupName.trim();
  const rawName = input.rawName.trim();

  // 分支一：统一命名。基础名 = node-prefix ‖ 组英文名（不是 Remark）。
  if (input.unifyName) {
    return prefix || groupName;
  }

  // 分支二：增强位置角标。node-prefix + 国旗 + (角标 ‖ 国家代码+"ˣ") + _序号
  // 两者都没有时后端走 Rename("","",true) → 海盗旗_N。
  //
  // 注意「国家代码 + ˣ」这一支：后端用的是 name（即 res.Country，两字母代码），
  // 所以回退产物是 🇭🇰HKˣ_1 而不是「🇭🇰香港ˣ_1」。
  if (input.enhancedTag) {
    const tag = input.countryCodeTag.trim();
    // 与后端 Rename 完全对齐：国旗单独抑制大洲码，但角标 label 用的是**原始代码**。
    // 后端产出形如 🏴‍☠ASˣ_1（国旗是海盗旗，角标仍是 AS），不是 🏴‍☠_1。
    if (tag) {
      return prefix + countryCodeToFlag(input.country) + tag + '_' + n;
    }
    if (input.country.trim()) {
      return prefix + countryCodeToFlag(input.country) + input.country.trim() + 'ˣ_' + n;
    }
    return prefix + '🏴‍☠' + '_' + n;
  }

  // 分支三：纯前缀。不改名、不查位置，只在原始名前加前缀。
  if (prefix) {
    return prefix + rawName;
  }

  // 全部关闭：保持原始名。
  return rawName;
}

// 判断当前走的是哪条命名分支，供界面做说明文案。
export function previewBranch(input) {
  if (input.unifyName) return 'unify';
  if (input.enhancedTag) return 'enhanced';
  if (input.nodePrefix.trim()) return 'prefix';
  return 'raw';
}

/**
 * 生成示例标签。
 *
 * 预览无法知道真实探测结果（速度多少、解锁了哪几个平台、出口是机房还是住宅），
 * 这里用固定的示例值展示「形态」，并用 sameAsReal 标出哪些是确定可知的。
 *
 * 参数探测（probe）字段说明：
 *   checkSpeed  —— 是否测速。开启且速度达标才会追加 |xxxKB/s 或 |x.xMB/s。
 *   speed       —— 示例速度值（KB/s）。用于展示 KB/s 与 MB/s 两种形态。
 *   mediaCheck  —— 是否开启流媒体检测。它与 platforms 共同决定平台标签。
 *   platforms   —— 全局平台清单（openai/copilot/x/netflix/disney/youtube/gemini/iprisk/tiktok）。
 *   ispCheck    —— 是否开启出口 ISP 检测，开启才追加 ISP 标签。
 *   sample      —— 示例数据（解锁情况、ISP 类型、地区），由调用方按需覆盖。
 *
 * 返回 { tags: string[], fromProbe: boolean[] }，后者标记每个标签是否来自真实探测结果，
 * 供界面在示例值旁加「示意」提示，避免用户误以为预览知道他自己的节点数据。
 */
export function sampleTags(input) {
  const s = input.sample || {};
  const tags = [];
  const fromProbe = [];

  // ① 速度标签。后端：if (pc.grp.CheckSpeed && speed > 0)
  if (input.checkSpeed) {
    const speed = typeof s.speed === 'number' ? s.speed : 2560; // 默认 2.5MB/s 示例
    if (speed > 0) {
      const speedStr =
        speed < 100
          ? String(Math.round(speed)) + 'KB/s'
          : (Math.round((speed / 1024) * 10) / 10).toFixed(1) + 'MB/s';
      tags.push(speedStr);
      fromProbe.push(true);
    }
  }

  // ② 平台标签。后端在 MediaCheck 打开时按 Platforms 顺序逐个追加。
  // 注意：后端对每个平台单独判断，这里同样逐个处理，不合并。
  if (input.mediaCheck) {
    const list = (input.platforms || []).map(p => String(p).toLowerCase());
    const unlocked = s.unlocked || {};

    for (const plat of list) {
      switch (plat) {
        case 'openai':
          // 后端：res.Openai → GPT⁺；仅 Web 可用 → GPT
          if (unlocked.openai === true) {
            tags.push('GPT⁺');
          } else if (unlocked.openai === false && unlocked.openaiWeb === true) {
            tags.push('GPT');
          } else if (unlocked.openai === undefined) {
            tags.push('GPT⁺'); // 未提供示例值时按「解锁」展示
          }
          // 只有真的产出了标签才记录来源
          if (tags.length > 0 && tags[tags.length - 1].startsWith('GPT')) fromProbe.push(true);
          break;
        case 'copilot':
          if (unlocked.copilot && unlocked.copilotAPI) tags.push('CP');
          else if (unlocked.copilot) tags.push('CP⁻');
          else if (unlocked.copilot === undefined) tags.push('CP');
          if (unlocked.copilot !== false) fromProbe.push(true);
          break;
        case 'x':
          // 后端有条件：name 含 ⁻¹ 或海盗旗时不出 X。预览按基础名判断。
          if (unlocked.x !== false) {
            tags.push('X');
            fromProbe.push(true);
          }
          break;
        case 'netflix':
          if (unlocked.netflix !== false) {
            tags.push('NF');
            fromProbe.push(true);
          }
          break;
        case 'disney':
          if (unlocked.disney !== false) {
            tags.push('D+');
            fromProbe.push(true);
          }
          break;
        case 'youtube': {
          // 后端：空串 = 不可达/封锁，不生成标签（预览给个可见形态作示意）
          const yt = typeof unlocked.youtube === 'string' ? unlocked.youtube : '';
          if (yt === '') {
            tags.push('YT');
            fromProbe.push(true);
            break;
          }
          const noPremium = yt.endsWith('⁻');
          const region = noPremium ? yt.slice(0, -1) : yt;
          let tag = 'YT';
          if (noPremium) tag += '⁻';
          // 后端：解锁地区与节点地区不一致才带地区后缀
          if (region && region !== input.country) tag = 'YT-' + region;
          tags.push(tag);
          fromProbe.push(true);
          break;
        }
        case 'gemini': {
          const g = typeof unlocked.gemini === 'string' ? unlocked.gemini : 'normal';
          if (g === 'blocked') break; // 明确封锁不生成标签
          if (g === 'suspect') {
            tags.push('GMˀ');
            fromProbe.push(true);
            break;
          }
          let tag = g === 'eu' ? 'GM⁻' : 'GM';
          const gRegion = typeof unlocked.geminiRegion === 'string' ? unlocked.geminiRegion : '';
          // 后端：解锁地区与节点地区不一致才追加地区
          if (gRegion && gRegion !== input.country) tag += '-' + gRegion;
          tags.push(tag);
          fromProbe.push(true);
          break;
        }
        case 'iprisk': {
          const risk = typeof unlocked.ipRisk === 'string' ? unlocked.ipRisk : '';
          tags.push(risk || '0%'); // 未提供示例值时按 0% 展示
          fromProbe.push(true);
          break;
        }
        case 'tiktok': {
          const tk = typeof unlocked.tiktok === 'string' ? unlocked.tiktok : '';
          // 后端：节点地区与 TikTok 地区不一致才带地区
          if (!tk || tk === input.country) tags.push('TK');
          else tags.push('TK-' + tk);
          fromProbe.push(true);
          break;
        }
      }
    }
  }

  // ③ 后缀。后端在 !UnifyName 时追加。
  if (!input.unifyName) {
    const suf = (input.suffix || '').trim();
    if (suf) {
      tags.push(suf);
      fromProbe.push(false); // 后缀是配置值，不是探测结果
    }
  }

  // ④ ISP 标签。后端：if (pc.grp.ISPCheck && res.ISPTag != "")
  if (input.ispCheck) {
    const isp = typeof s.ispTag === 'string' && s.ispTag ? s.ispTag : 'VPS';
    tags.push(isp);
    fromProbe.push(true);
  }

  return { tags, fromProbe };
}

/**
 * 预览最终节点的名字（返回纯字符串数组）。
 *
 * 序号只能展示形态，不能展示真值——真实序号来自检测时的全局计数器
 * （每组开始前 ResetRenameCounter），这里假定从 1 起算。
 *
 * 标签部分用 sampleTags 生成的示例值。速度、解锁、ISP 都是探测结果，
 * 预览显示的是「开启这些开关后名字会长成什么样」，不是「你的节点实际会得到什么」。
 * 界面必须把这一点说清楚，否则就成了假装知道。
 */
export function previewNodeNames(input) {
  const count = Math.max(1, Math.min(input.count ?? 3, 8));
  const out = [];
  const used = new Map();

  // 标签对所有节点相同（示例数据固定），先算一次
  const { tags } = sampleTags(input);

  for (let i = 1; i <= count; i++) {
    const base = baseName(input, i);
    // 后缀已并入 tags（sampleTags 里按 !UnifyName 处理），此处不再单独拼接
    const withSuffix = tags.length > 0 ? base + '|' + tags.join('|') : base;

    // 去重序号：模拟 utils.RenameDuplicateNodes 的同名加 -N。
    //
    // 起点必须与后端一致：dedup.go 里首次出现记 nameCount[name] = 1，
    // 第二次重名时 `for i := count` 从 1 开始，因此产出的是 `name-1`、`name-2`。
    // 此前这里写 seen + 1（从 -2 起），导致预览显示 mtf-2 而实际落盘是 mtf-1。
    let finalName = withSuffix;
    const seen = used.get(withSuffix) ?? 0;
    if (seen > 0) {
      let k = seen;
      while (used.has(`${withSuffix}-${k}`)) k++;
      finalName = `${withSuffix}-${k}`;
      used.set(finalName, 1);
    }
    used.set(withSuffix, seen + 1);

    out.push(finalName);
  }
  return out;
}

// 节点命名的纯函数实现（纯 JS，无类型、无依赖）。
//
// 【为什么是 .js 而不是 .ts】
// 这个文件要被两处消费：
//   1. namingPreview.ts 直接 re-export 给 React 组件用；
//   2. frontend/scripts/check-naming-preview.mjs 直接 import 做断言。
// 写成纯 JS 后断言脚本无需剥类型、无需构建，直接装载，验证的就是真实代码。
//
// 【与后端的关系】
// 复刻 check/check.go 的 updateProxyName 链路。那边有一条反向注释指回本文件。
// 改任何一方的命名规则，另一方必须同步，否则预览会开始「说谎」。
//
// 优先级：UnifyName ＞ EnhancedTag ＞ NodePrefix ＞ 保持原名（后端 switch 的真实顺序）。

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

export function countryCodeToFlag(code) {
  if (!TWO_LETTERS.test(code)) return '🏴‍☠';
  const up = code.toUpperCase();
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
 * 预览最终节点的名字（返回纯字符串数组）。
 *
 * 序号只能展示形态，不能展示真值——真实序号来自检测时的全局计数器
 * （每组开始前 ResetRenameCounter），这里假定从 1 起算。
 *
 * 不展示速度/平台/ISP 标签：那些是探测结果，预览无法知道，
 * 假装知道比不展示更糟。
 */
export function previewNodeNames(input) {
  const count = Math.max(1, Math.min(input.count ?? 3, 8));
  const out = [];
  const used = new Map();

  for (let i = 1; i <= count; i++) {
    const base = baseName(input, i);
    // 后缀：统一命名时跳过（后端 1506 行 `if !UnifyName` 的真实行为）。
    const suffix = input.suffix.trim();
    const withSuffix = !input.unifyName && suffix ? base + '|' + suffix : base;

    // 去重序号：模拟 utils.RenameDuplicateNodes 的同名加 -N。
    //
    // 起点必须与后端一致：dedup.go 里首次出现记 nameCount[name] = 1，
    // 第二次重名时 `for i := count` 从 1 开始，因此产出的是 `name-1`、`name-2`。
    // 此前这里写 seen + 1（从 -2 起），导致预览显示 mtf-2 而实际落盘是 mtf-1，
    // 用户按预览去引用节点会找不到。后端产物约定见 CLAUDE.md 第 19 节的「组-1、组-2」。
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

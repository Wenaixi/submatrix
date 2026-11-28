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

// 国家名 → 两字母国家代码，给国旗用。
// 只覆盖常见地区：预览取不到就退回海盗旗，与后端 CountryCodeToFlag 一致。
const COUNTRY_TO_CODE = {
  香港: 'HK', 台湾: 'TW', 新加坡: 'SG', 日本: 'JP', 韩国: 'KR',
  美国: 'US', 英国: 'GB', 德国: 'DE', 法国: 'FR', 荷兰: 'NL',
  加拿大: 'CA', 澳大利亚: 'AU', 俄罗斯: 'RU', 印度: 'IN',
  泰国: 'TH', 越南: 'VN', 马来西亚: 'MY', 菲律宾: 'PH',
  印度尼西亚: 'ID', 土耳其: 'TR', 巴西: 'BR', 阿根廷: 'AR',
  南非: 'ZA', 意大利: 'IT', 西班牙: 'ES', 瑞士: 'CH',
  瑞典: 'SE', 挪威: 'NO', 芬兰: 'FI', 丹麦: 'DK', 波兰: 'PL',
  乌克兰: 'UA', 阿联酋: 'AE', 以色列: 'IL', 埃及: 'EG',
  澳门: 'MO', 中国: 'CN',
};

// 国家代码 → 国旗 emoji。与后端 CountryCodeToFlag 同一算法：
// 两字母转区域指示符（U+1F1E6 + 字母序号）。非法输入返回海盗旗。
export function countryCodeToFlag(code) {
  if (code.length !== 2) return '🏴‍☠';
  const up = code.toUpperCase();
  const base = 0x1f1e6;
  const r1 = base + (up.charCodeAt(0) - 'A'.charCodeAt(0));
  const r2 = base + (up.charCodeAt(1) - 'A'.charCodeAt(0));
  return String.fromCodePoint(r1, r2);
}

export function flagFor(country) {
  const code = COUNTRY_TO_CODE[country.trim()];
  return countryCodeToFlag(code ?? '');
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

  // 分支二：增强位置角标。node-prefix + 国旗 + (角标 ‖ 国家名+"ˣ") + _序号
  // 两者都没有时后端走 Rename("","",true) → 海盗旗_N。
  if (input.enhancedTag) {
    const tag = input.countryCodeTag.trim();
    if (tag) {
      return prefix + flagFor(input.country) + tag + '_' + n;
    }
    if (input.country.trim()) {
      return prefix + flagFor(input.country) + input.country.trim() + 'ˣ_' + n;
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

    // 去重序号：模拟 utils.RenameDuplicateNodes 的同名加 -N（从 -2 起）。
    let finalName = withSuffix;
    const seen = used.get(withSuffix) ?? 0;
    if (seen > 0) {
      let k = seen + 1;
      while (used.has(`${withSuffix}-${k}`)) k++;
      finalName = `${withSuffix}-${k}`;
      used.set(finalName, 1);
    }
    used.set(withSuffix, seen + 1);

    out.push(finalName);
  }
  return out;
}

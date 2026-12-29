/**
 * 浏览器兼容性守卫：产物里不得残留 ES2020 及更新的语法。
 *
 * 为什么需要它：vite 不写 build.target 时按 modules 默认（约 es2020）产出，
 * `??` 与 `?.` 会原样留在产物里。只支持到 ES2017 的内核在**解析阶段**抛
 * SyntaxError，整份入口 JS 不执行，页面表现为纯白屏——这种失败不报任何日志，
 * 本地用新浏览器也永远复现不出来，只能靠静态扫描守住。
 *
 * 判定方式：先剥离字符串、模板字符串与注释，再扫语法符号。
 * 不剥离的话 `"a ?? b"` 这种文案会误报；剥离后剩下的 `??` 一定是运算符。
 */
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';

const DIST = new URL('../../webui/static/dist/', import.meta.url).pathname.replace(/^\//, '');
const VITE_CONFIG = new URL('../vite.config.ts', import.meta.url).pathname.replace(/^\//, '');

/** 目标基线。改这个值等于改兼容承诺，必须同步 README 与 CLAUDE.md。 */
const REQUIRED_TARGET = 'es2017';

const failures = [];
const fail = (msg) => failures.push(msg);

/**
 * 剥离 JS 里的字符串、模板字符串与注释，只留代码结构。
 * 状态机而非正则：正则处理不了 `'it\'s'` 与嵌套模板。
 */
function stripLiterals(src) {
  let out = '';
  let i = 0;
  const n = src.length;
  while (i < n) {
    const ch = src[i];
    // 行注释
    if (ch === '/' && src[i + 1] === '/') {
      while (i < n && src[i] !== '\n') i++;
      continue;
    }
    // 块注释
    if (ch === '/' && src[i + 1] === '*') {
      i += 2;
      while (i < n && !(src[i] === '*' && src[i + 1] === '/')) i++;
      i += 2;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      const quote = ch;
      i++;
      while (i < n) {
        if (src[i] === '\\') { i += 2; continue; }
        if (src[i] === quote) { i++; break; }
        i++;
      }
      out += '""'; // 占位，保持相邻符号不被粘连
      continue;
    }
    out += ch;
    i++;
  }
  return out;
}

/** 禁用的语法。每条形如 { name, re, hint }。 */
const FORBIDDEN = [
  { name: '空值合并 ??', re: /[^?]\?\?[^?=]/g, hint: '用 || 或显式判空替代' },
  { name: '可选链 ?.', re: /\?\./g, hint: '用 && 链或显式判空替代（注意区分三元 ? .5 : 1）' },
  { name: '逻辑赋值 ||=', re: /\|\|=|&&=|\?\?=/g, hint: '用显式 if 赋值替代' },
];

/** 递归收集产物 JS。 */
function collectJs(dir) {
  const files = [];
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) files.push(...collectJs(p));
    else if (name.endsWith('.js')) files.push(p);
  }
  return files;
}

/** 递归收集指定扩展名的产物文件。 */
function collectByExt(dir, ext) {
  const files = [];
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) files.push(...collectByExt(p, ext));
    else if (name.endsWith(ext)) files.push(p);
  }
  return files;
}

// 1) 构建目标必须显式声明且不低于承诺基线
if (!statSync(VITE_CONFIG, { throwIfNoEntry: false })) {
  fail(`缺少 vite.config.ts：${VITE_CONFIG}`);
} else {
  const cfg = readFileSync(VITE_CONFIG, 'utf8');
  const m = cfg.match(/target:\s*['"`]([^'"`]+)['"`]/);
  if (!m) {
    fail(`vite.config.ts 未显式声明 build.target；兼容基线必须是 ${REQUIRED_TARGET}`);
  } else if (m[1] !== REQUIRED_TARGET) {
    fail(`build.target = ${m[1]}，与声明的兼容基线 ${REQUIRED_TARGET} 不一致`);
  }
}

// 2) 产物不得残留不可降级的语法
const entries = collectJs(DIST);
if (entries.length === 0) fail(`产物目录里没有 JS：${DIST}`);

for (const file of entries) {
  const code = stripLiterals(readFileSync(file, 'utf8'));
  for (const { name, re, hint } of FORBIDDEN) {
    re.lastIndex = 0;
    let hit;
    let count = 0;
    let firstAt = -1;
    while ((hit = re.exec(code)) !== null) {
      count++;
      if (firstAt < 0) firstAt = hit.index;
    }
    if (count > 0) {
      const line = code.slice(0, firstAt).split('\n').length;
      fail(`${relative(DIST, file)}:${line} 残留 ${name}（${count} 处）；${hint}`);
    }
  }
}

// 3) CSS：动态视口单位必须带静态兜底，容器查询必须用兼容语法
//
// dvh 在 Safari 15.4 / Chromium 108 之前不被识别，整条声明被丢弃。
// 没有同属性的 vh 兜底时，高度会退回 auto，抽屉与整页布局直接塌掉——
// 这正是「某些浏览器显示不正常」的形态之一，且不产生任何控制台报错。
const cssFiles = collectByExt(DIST, '.css');
if (cssFiles.length === 0) fail(`产物目录里没有 CSS：${DIST}`);

for (const file of cssFiles) {
  const css = readFileSync(file, 'utf8');
  const name = relative(DIST, file);

  // 逐个 dvh 声明，回溯到所在规则块的开头，要求块内先有一条同属性的 vh 兜底。
  // 注意 d 前面是数字，`\bdvh\b` 匹配不到——单位必须写成 \d+dvh。
  for (const m of css.matchAll(/([a-z-]+):([^;{}]*\d+dvh[^;{}]*);/g)) {
    const prop = m[1];
    const blockStart = css.lastIndexOf('{', m.index);
    const head = css.slice(blockStart, m.index);
    if (!new RegExp(`${prop}:[^;{}]*\\d+vh[^;{}]*;`).test(head)) {
      fail(
        `${name}: \`${prop}: ${m[2].trim()}\` 缺少 vh 兜底` +
          `；不支持 dvh 的内核丢弃整条声明，布局塌陷且无报错`,
      );
    }
    // 兜底后紧跟新值：压缩器若合并/删掉兜底同样要报
    if (/(?:^|;)${prop}:\d+dvh/.test(head)) {
      fail(`${name}: \`${prop}\` 有两条连续 dvh 声明，兜底已被压缩器删掉`);
    }
  }

  // 范围语法 (width < N) 在 Safari 16.4 前不被解析，整块规则被丢弃
  for (const m of css.matchAll(/@container\s*\(\s*(?:width|height|inline-size|block-size)\s*[<>]/g)) {
    fail(`${name}: 容器查询使用范围语法 @container ${m[0].trim()}；改用 (max-width: N)`);
  }
}

// 4) 分包契约：React 运行时必须独立成块
//
// 不拆时 Vite 按「谁被最多入口共享」挑一个业务 chunk 当公共容器，
// 实测把整份 react + react-dom（约 147 KB）塞进了 ErrorBoundary 块。
// 后果是任何业务改动都让这 147 KB 换新名，用户每次升级都要重下整份运行时。
// 实测结论：业务改动时 vendor-react 的 hash 必须不变，否则长期缓存失效。
const hasVendorReact = cssFiles.length >= 0 && readdirSync(DIST)
  ? collectByExt(DIST, '.js').some((f) => /vendor-react\.[\w-]+\.js$/.test(f))
  : false;
if (!hasVendorReact) {
  fail('产物缺少独立的 vendor-react 块；React 运行时被塞进业务 chunk 会让长期缓存失效');
}

// 5) 结论
if (failures.length > 0) {
  console.error('浏览器兼容性检查失败：');
  for (const f of failures) console.error('  - ' + f);
  process.exit(1);
}
console.log(
  `浏览器兼容性检查通过：target=${REQUIRED_TARGET}，` +
    `${entries.length} 个 JS、${cssFiles.length} 个 CSS 均满足兼容基线`,
);

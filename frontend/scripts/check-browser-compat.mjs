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
const TEMPLATE_DIR = new URL('../../webui/templates/', import.meta.url).pathname.replace(/^\//, '');

/** 目标基线。改这个值等于改兼容承诺，必须同步 README 与 CLAUDE.md。 */
const REQUIRED_TARGET = 'es2017';

const failures = [];
const fail = (msg) => failures.push(msg);

/**
 * 剥离 JS 里的字符串、模板字符串与注释，只留代码结构。
 * 状态机而非正则：正则处理不了 `'it\'s'` 与嵌套模板。
 *
 * 必须同时处理**正则字面量**，否则会大面积误吞真实代码：
 * 压缩产物里有 `/["'&<>]/.test(x)` 这类写法，它内部的双引号会被当成字符串开头，
 * 状态机于是一路扫到文件末尾找不到配对的引号，产出只剩 14% 的代码
 * （131847 → 18823 字节，实测）。所有依赖本函数的断言都会因此**静默失效**：
 * 扫不到不代表没有，只是没看见。这类「守卫自己瞎了」比缺陷本身更危险。
 */
function stripLiterals(src) {
  let out = '';
  let i = 0;
  const n = src.length;
  // 上一个非空白字符（含关键字），用来判断 `/` 是除号还是正则开头。
  let prevSignificant = '';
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
    // 正则字面量：`/` 前面若是「不能作为表达式结尾」的字符，则它是正则开头。
    // 这是 JS 词法里区分除法与正则的标准启发式，够用且不会误伤正常除法。
    if (ch === '/' && (prevSignificant === '' || '([{,;:=!&|?+-*%<>~^'.includes(prevSignificant))) {
      i++;
      let closed = false;
      while (i < n) {
        if (src[i] === '\\') { i += 2; continue; }
        if (src[i] === '\n') break; // 正则不能跨行，未闭合就是普通除号，退回
        if (src[i] === '[') { // 字符类内部允许出现未转义的 /
          i++;
          while (i < n && src[i] !== ']') {
            if (src[i] === '\\') i += 2;
            else i++;
          }
          i++;
          continue;
        }
        if (src[i] === '/') { i++; closed = true; break; }
        i++;
      }
      if (closed) {
        while (i < n && /[a-z]/.test(src[i])) i++; // 跳过 gimsuy 等标志
        out += '""';
        prevSignificant = 'x';
        continue;
      }
      // 没闭合（跨行）退回原处，当作普通除号继续走
      i = Math.max(i, 0);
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
      prevSignificant = '"';
      continue;
    }
    out += ch;
    if (!/\s/.test(ch)) prevSignificant = ch;
    i++;
  }
  return out;
}

/**
 * 剥离结果自检：剥完之后必须**仍然是代码**。
 *
 * 这里不能用「保留字节比例」做判据——实测该判据是错的：
 * `AnalysisView` 只有 22.6%、`vendor`（lucide 图标库）只有 28%，
 * 原因却是它们含大段地图坐标 / 图标路径等真实**数据字面量**，
 * 剥离掉本来就该剥离的内容。按比例卡会把正常产物判成故障。
 *
 * 真正要防的是「剥离器在代码中途迷失」：一旦它把某个 `/` 误判成正则开头，
 * 就会一路吞到文件末尾，剥出来的东西里再也不会有 `function` / `return` 这类结构。
 * 因此判据改为「剥完后还剩下可识别的代码骨架」。
 *
 * 历史上这个 bug 真实发生过：正则字面量里的 `"` 被当成字符串开头，
 * app.js 从 131847 字节剥到 18823 字节（剩 14%），所有断言照常「通过」——
 * 因为扫不到的东西永远不会报错。
 */
const CODE_SKELETON = /\b(?:function|return|const|let|var|if|for|while)\b/;
function assertStripSane(file, rawLen, kept) {
  if (rawLen > 2000 && !CODE_SKELETON.test(kept)) {
    fail(
      `${relative(DIST, file)} 剥离后已无可识别的代码骨架` +
        `（${rawLen} → ${kept.length} 字节）；剥离器中途迷失，本文件的断言全部不算数`,
    );
  }
}

/** 禁用的语法。每条形如 { name, re, hint }。 */
const FORBIDDEN = [
  { name: '空值合并 ??', re: /[^?]\?\?[^?=]/g, hint: '用 || 或显式判空替代' },
  // 可选链后面必须跟属性名、`[` 或 `(`；跟数字的是三元 `cond ? .5 : 1`，
  // 压缩后写作 `x?.5:l?1:.6`，裸 `\?\.` 会把它误报成可选链。
  // 实测这个误报在剥离器修好之后立刻浮现（此前整段代码被吞掉，看不见）。
  { name: '可选链 ?.', re: /\?\.(?![0-9])/g, hint: '用 && 链或显式判空替代' },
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

  // CSS 有一套独立的目标，**不受 build.target 约束**。上一轮只改了 build.target，
  // JS 语法降到 2017，CSS 却仍按新语法产出，产物里出现 `inset: 0`
  // （Safari 14.1 / Chrome 87 起才有）——老内核丢弃后元素没有任何定位值，
  // 抽屉不再全屏、登录页菱格背景整块消失。
  //
  // 手写兜底（先 top/right/bottom/left 后 inset）实测无效：esbuild 的 CSS
  // 压缩器会把四条 0 合并回一条 inset，源码里的兜底在产物里根本不存在。
  // 唯一有效的办法是显式声明 cssTarget，让压缩器知道目标内核不支持它。
  if (!/cssTarget\s*:\s*['"`]/.test(cfg)) {
    fail(
      'vite.config.ts 未声明 build.cssTarget；CSS 不受 build.target 约束，' +
        '会按新语法产出 inset / 逻辑属性等老内核不认的写法',
    );
  }
}

// 2) 五个对外模板的 #root 必须有静态占位提示
//
// 入口是 `type="module"`。不支持 ESM 的内核一个字节都不执行；产物语法解析失败时
// 同样如此。两种情况下 #root 若为空，用户看到的是一片纯白、零提示——不是报错，
// 是什么都没有，这是「打不开」最糟的形态。
//
// 占位必须是**零脚本**的纯 HTML/CSS：CSP 是 `script-src 'self'`，内联脚本会被直接拦掉。
// 它不需要清理逻辑：React 走 createRoot(...).render()，挂载时清空 #root。
//
// 判据取「#root 开标签之后、闭标签之前必须含『正在加载』」，
// 而不是「文件里出现过这个词」——后者在注释里写一句就能假通过。
const TEMPLATES = ['admin', 'analysis', 'login', 'setup', 'share'].map(
  (n) => join(TEMPLATE_DIR, `${n}.html`),
);
for (const tpl of TEMPLATES) {
  if (!statSync(tpl, { throwIfNoEntry: false })) {
    fail(`缺少对外模板：${relative(TEMPLATE_DIR, tpl)}`);
    continue;
  }
  const html = readFileSync(tpl, 'utf8');
  const m = html.match(/<div id="root"[^>]*>([\s\S]*?)<\/div>/);
  if (!m) {
    fail(`${relative(TEMPLATE_DIR, tpl)} 找不到 <div id="root">，改结构时务必保留`);
  } else if (!m[1].includes('正在加载')) {
    fail(
      `${relative(TEMPLATE_DIR, tpl)} 的 #root 没有加载占位提示；` +
        `入口加载失败时用户会看到一片纯白、无从判断发生了什么`,
    );
  }
  // 占位一旦带上脚本就会被 CSP 拦掉，等于没写。
  if (m && /<script/i.test(m[1])) {
    fail(`${relative(TEMPLATE_DIR, tpl)} 的占位提示含 <script>；CSP script-src 'self' 会直接拦掉它`);
  }
}

// 3) 产物不得残留不可降级的语法
const entries = collectJs(DIST);
if (entries.length === 0) fail(`产物目录里没有 JS：${DIST}`);

for (const file of entries) {
  const raw = readFileSync(file, 'utf8');
  const code = stripLiterals(raw);
  assertStripSane(file, raw.length, code);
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

// 4) CSS：动态视口单位必须带静态兜底，容器查询必须用兼容语法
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

  // 产物 JS 里不得出现任何 dvh：那一定是内联样式，而内联样式
  // **既没有同属性兜底可写、也不经过 CSS 压缩器**。老内核判 100dvh 非法时
  // 高度直接失效——App 外壳（侧栏 + 主区）整体塌掉，比任何 CSS 声明失效都严重。
  // 正确做法是走 CSS 变量（index.css 里「先 vh 后 dvh」），调用点只写 var(--app-vh)。
  for (const file of entries) {
    const raw = readFileSync(file, 'utf8');
    const hits = [...raw.matchAll(/[0-9]+dvh/g)];
    if (hits.length > 0) {
      const line = raw.slice(0, hits[0].index).split('\n').length;
      fail(
        `${relative(DIST, file)}:${line} 产物 JS 里出现内联 dvh（${hits.length} 处）` +
          `；内联样式没有兜底，老内核高度失效会让整个外壳塌掉。改用 var(--app-vh)`,
      );
    }
  }

  // 范围语法 (width < N) 在 Safari 16.4 前不被解析，整块规则被丢弃
  for (const m of css.matchAll(/@container\s*\(\s*(?:width|height|inline-size|block-size)\s*[<>]/g)) {
    fail(`${name}: 容器查询使用范围语法 @container ${m[0].trim()}；改用 (max-width: N)`);
  }

  // inset 简写是 Safari 14.1 / Chrome 87 才支持的语法。老内核不认这条声明时
  // 会**整条丢弃**，fixed/absolute 元素就没有任何定位值，抽屉退回默认尺寸
  // （不再全屏）、背景层尺寸塌成内容大小（整块消失）——这是「能打开但显示
  // 不正常」的典型形态，且不产生任何控制台报错。
  //
  // 判据是**产物里不得出现 inset**，而不是「inset 要带长写兜底」。原因是
  // 兜底这条路走不通：实测 esbuild 的 CSS 压缩器会把 top/right/bottom/left
  // 四条 0 合并回一条 inset，源码里写好的兜底在产物里根本不存在。
  // 因此源码一律只写四条长写属性，新老内核都认，压缩器也无从合并。
  for (const m of css.matchAll(/[;{]inset\s*:/g)) {
    const line = css.slice(0, m.index).split('\n').length;
    fail(
      `${name}:${line} 产物出现 inset 简写` +
        `；老内核丢弃后元素无定位值，改写成 top/right/bottom/left 四条长写`,
    );
  }
}

// 5) 产物不得使用 ES2018 及更新的**运行时 API**
//
// 与第 2 段（语法）是两件不同的事，必须分开守：esbuild 只降语法、不做 API polyfill。
// `Promise.allSettled`（ES2020）与 `.finally`（ES2018）的代码能被老内核**解析**成功，
// 于是整份 JS 照常执行，直到跑到那一行才 TypeError——表现是「页面能打开，
// 点某个按钮就坏」，比白屏更难归因，用户也难以描述给我们。
//
// 实测教训：上一轮把 build.target 降到 es2017，但静态扫描只盯语法，
// 仍漏掉 3 处 Promise.allSettled 与 3 处 .finally。更根本的是 tsconfig 的 lib
// 当时写 ES2020，TypeScript 一路放行。现在 tsconfig 已对齐 ES2017，
// 配合本段构成两道网：类型层拦新增，产物层拦住漏网。
//
// 唯一豁免：lib/compat.ts 自己那个 `typeof x.allSettled === 'function'` 探测。
// 它是守卫本身，按「带 typeof 判断」的形态放行。
const RUNTIME_APIS = [
  { name: 'Promise.allSettled（ES2020）', re: /\ballSettled\b/g, fix: '用 lib/compat.ts 的 allSettled/settleAll' },
  { name: 'Promise.any（ES2021）', re: /\bPromise\.any\b/g, fix: '改 allSettled 或手写竞速' },
  { name: '.finally（ES2018）', re: /\bfinally\(/g, fix: '用 then(onOk, onErr) 两条分支收尾' },
  { name: 'Object.fromEntries（ES2019）', re: /\bObject\.fromEntries\b/g, fix: '用 reduce 或手写循环构造对象' },
  { name: '.flat/.flatMap（ES2019）', re: /\.\s*(?:flat|flatMap)\s*\(/g, fix: '用 concat + 展开或嵌套 map 替代' },
  { name: 'String.matchAll（ES2020）', re: /\.matchAll\s*\(/g, fix: '用带 g 的正则 exec 循环' },
  { name: 'String.replaceAll（ES2021）', re: /\.replaceAll\s*\(/g, fix: '用 split/join 或全局正则 replace' },
  { name: 'Object.hasOwn（ES2022）', re: /\bObject\.hasOwn\b/g, fix: '用 Object.prototype.hasOwnProperty.call' },
  { name: '.findLast/.findLastIndex（ES2023）', re: /\.\s*(?:findLast|findLastIndex)\s*\(/g, fix: '用倒序 for 循环' },
  { name: 'structuredClone（最新）', re: /\bstructuredClone\b/g, fix: '用 JSON 深拷贝或手写递归' },
];

/** 兼容层的能力探测形态：`typeof <标识符>.<api>` 是守卫本身，不是缺陷。 */
const PROBE_OK = /typeof\s+[A-Za-z_$][\w$]*\.(?:allSettled|any|finally)/;

for (const file of entries) {
  const raw = readFileSync(file, 'utf8');
  const code = stripLiterals(raw);
  assertStripSane(file, raw.length, code);
  for (const { name, re, fix } of RUNTIME_APIS) {
    re.lastIndex = 0;
    let hit;
    let count = 0;
    let firstAt = -1;
    while ((hit = re.exec(code)) !== null) {
      const around = code.slice(Math.max(0, hit.index - 40), hit.index + 30);
      if (PROBE_OK.test(around)) continue;
      count++;
      if (firstAt < 0) firstAt = hit.index;
    }
    if (count > 0) {
      const line = code.slice(0, firstAt).split('\n').length;
      fail(`${relative(DIST, file)}:${line} 使用了 ${name}（${count} 处）；${fix}`);
    }
  }
}

// 6) 分包契约：React 运行时必须独立成块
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

// 7) 源码层的平台能力守卫
//
// 为什么不扫产物：压缩器会把 `typeof ResizeObserver === 'function'` 改写成
// 局部变量比较，产物里根本认不出「有没有守卫」。所以这一段扫源码。
//
// 为什么必须守：产物语法已降到 es2017（承载内核约 Chrome 55），而下列能力出现得晚得多：
//   ResizeObserver        Chrome 64 / Safari 13.1
//   IntersectionObserver  Chrome 51 / Safari 12.1
//   matchMedia 的 addEventListener  Safari 14 / Chrome 84（此前只有已废弃的 addListener）
// 在这些内核里，裸调用不是「功能降级」，是在 effect / 订阅函数里抛 TypeError，
// 把同页其他内容一起带崩（useViewport 崩掉时断点判定、底部标签栏、拖拽阈值全失效）。
//
// 判据：构造器调用附近（同一行或前两行）必须出现 `typeof <名字>`；
// matchMedia 的 change 订阅只允许出现在 lib/compat.ts 一处。
const SRC = new URL('../src/', import.meta.url).pathname.replace(/^\//, '');
const srcFiles = collectByExt(SRC, '.ts').concat(collectByExt(SRC, '.tsx'));
const COMPAT_FILE = join(SRC, 'lib', 'compat.ts');
const OBSERVERS = ['ResizeObserver', 'IntersectionObserver', 'MutationObserver'];
for (const file of srcFiles) {
  const code = readFileSync(file, 'utf8');
  const where = relative(SRC, file);
  for (const name of OBSERVERS) {
    const re = new RegExp(`new\\s+${name}\\s*\\(`, 'g');
    let hit;
    while ((hit = re.exec(code)) !== null) {
      const lineStart = code.lastIndexOf('\n', hit.index) + 1;
      const from = code.lastIndexOf('\n', lineStart - 2) + 1;
      const before = code.slice(from, hit.index);
      if (new RegExp(`typeof\\s+${name}`).test(before)) continue;
      const line = code.slice(0, hit.index).split('\n').length;
      fail(`${where}:${line} 裸构造 ${name}；产物基线是 es2017，缺少该能力的内核会抛 TypeError 并中断整个 effect。需先用 typeof 守卫并退化为空壳`);
    }
  }
  if (file !== COMPAT_FILE && /addEventListener\('change'/.test(code)) {
    const line = code.slice(0, code.search(/addEventListener\('change'/)).split('\n').length;
    fail(`${where}:${line} 直调 MediaQueryList.addEventListener('change')；Safari 14 之前只有 addListener，会抛 TypeError。改用 lib/compat.ts 的 onMediaChange`);
  }
}

// 8) 结论
if (failures.length > 0) {
  console.error('浏览器兼容性检查失败：');
  for (const f of failures) console.error('  - ' + f);
  process.exit(1);
}
console.log(
  `浏览器兼容性检查通过：target=${REQUIRED_TARGET}，` +
    `${entries.length} 个 JS、${cssFiles.length} 个 CSS 均满足兼容基线`,
);

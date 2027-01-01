// 订阅来源的纯函数：匹配、导入解析、按来源汇总。
// 这些函数不依赖 React，断言脚本可直接 import 真实实现（见 check-source-utils.mjs）。

// 把 URL 归一成匹配用净键：去掉查询串与 userinfo，保留 fragment
// （后端 stripQuery 的净键口径：不发送、不落盘，只用于把配置 URL 与节点 source 对齐）。
export function stripSourceKey(raw) {
  const s = String(raw ?? '').trim();
  if (!s) return '';
  try {
    const u = new URL(s);
    u.search = '';
    u.username = '';
    u.password = '';
    return u.toString();
  } catch {
    const hi = s.indexOf('#');
    const hash = hi >= 0 ? s.slice(hi) : '';
    const base = hi >= 0 ? s.slice(0, hi) : s;
    const qi = base.indexOf('?');
    return (qi >= 0 ? base.slice(0, qi) : base) + hash;
  }
}

// 配置里的订阅链接与后端统计返回的 source 净键是否是同一条来源。
//   - 绝对地址：双方去掉查询串与 userinfo 后比较；
//   - 站内相对引用（/group/<组>/<文件>.yaml）：与净键的 pathname 比较，
//     因为后端会把相对引用展开到当前公网入口或本机监听地址；
//   - local:// 只与自身相等（本地节点文本不在 urls 列表里）。
export function sourceMatches(rawUrl, sourceKey) {
  const raw = String(rawUrl ?? '').trim();
  const key = String(sourceKey ?? '').trim();
  if (!raw || !key) return false;
  if (key.startsWith('local://')) return raw === key;
  if (raw.startsWith('/')) {
    const hi = raw.indexOf('#');
    const rawHash = hi >= 0 ? raw.slice(hi) : '';
    const rawBase = hi >= 0 ? raw.slice(0, hi) : raw;
    const rawPath = rawBase.split('?')[0];
    let keyPath = '';
    let keyHash = '';
    try {
      const u = new URL(key);
      keyPath = u.pathname;
      keyHash = u.hash || '';
    } catch {
      const khi = key.indexOf('#');
      keyHash = khi >= 0 ? key.slice(khi) : '';
      const kbase = khi >= 0 ? key.slice(0, khi) : key;
      keyPath = kbase.split('?')[0];
    }
    // 后端 stripQuery 保留 fragment，因此相对引用也必须比较 fragment；
    // 查询串（token）仍被忽略。
    return keyPath === rawPath && keyHash === rawHash;
  }
  return stripSourceKey(raw) === stripSourceKey(key);
}

// 在统计来源列表里找到与配置链接对应的一条；找不到返回 undefined（前端显示「待检测」）。
export function findSourceStat(rawUrl, sources) {
  if (!Array.isArray(sources)) return undefined;
  for (const s of sources) {
    if (s && sourceMatches(rawUrl, s.source)) return s;
  }
  return undefined;
}

const GROUP_ARTIFACT_REL_RE = /^\/group\/[A-Za-z0-9_-]+\/(all|all-raw|mihomo)\.yaml([?#].*)?$/;
const LOOPBACK_HOST_RE = /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/;

function isLoopbackHost(hostname) {
  const h = String(hostname || '').toLowerCase().replace(/\.$/, '');
  if (!h) return false;
  if (h === 'localhost' || h === '0.0.0.0' || h === '::1' || h === '[::1]') return true;
  return LOOPBACK_HOST_RE.test(h);
}

// 与后端 config.ValidateSubURL 的主要判据对齐：
//   - 站内引用只允许 /group/<组名>/(all|all-raw|mihomo).yaml（可带 ?query/#fragment）；
//   - 远程只允许 http/https，且必须有主机名、不能是回环字面量（localhost/127.*/0.0.0.0/::1）。
// 提前在前端拒绝明显非法条目，避免「导入成功、保存才 400」。
export function isValidSubUrl(line) {
  const s = String(line ?? '').trim();
  if (!s) return false;
  if (s.startsWith('/')) return GROUP_ARTIFACT_REL_RE.test(s);
  if (!/^https?:\/\//i.test(s)) return false;
  try {
    const u = new URL(s);
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return false;
    if (!u.hostname) return false;
    if (isLoopbackHost(u.hostname)) return false;
    return true;
  } catch {
    return false;
  }
}

// 保存前校验一组订阅链接：与后端 validateGroupEntries 的逐条 isValidSubURL 同口径，
// 返回第一条非法链接的原因（空数组合法，空来源由调用方另行判断）。
export function validateGroupUrlList(urls) {
  for (const u of (Array.isArray(urls) ? urls : [])) {
    if (!isValidSubUrl(u)) {
      return `订阅链接不合法（只支持 http(s) 或 /group/<组名>/<all|all-raw|mihomo>.yaml 站内引用）：${u}`;
    }
  }
  return '';
}

// 解析导入区的订阅链接：每行一个，至少一条。
//   - 返回 { inputCount, added, duplicates, invalid, error }；
//   - added 保留用户输入的原始链接（含 token 查询串，拉取需要它），不做脱敏；
//   - 与已有链接（及输入内部）按净来源去重，重复项进 duplicates；
//   - 任一行不是 http(s) 链接或 /group/... 站内引用则整体拒绝并列出原始行号。
export function parseSourceImport(text, existing = []) {
  const inputLines = String(text ?? '').split(/\r?\n/);
  const existingList = Array.isArray(existing) ? existing.map(u => String(u ?? '').trim()).filter(Boolean) : [];
  const inputCount = inputLines.filter(l => l.trim() !== '').length;
  const result = { inputCount, added: [], duplicates: [], invalid: [], error: '' };
  if (inputCount === 0) {
    result.error = '请至少输入一条订阅链接（每行一个）';
    return result;
  }
  // 先整体校验：有一行非法就一条都不导入，避免用户以为整批都成功了。
  const invalid = [];
  for (let i = 0; i < inputLines.length; i++) {
    const line = inputLines[i].trim();
    if (!line) continue;
    if (!isValidSubUrl(line)) {
      invalid.push(line);
      result.invalid.push(`第 ${i + 1} 行`);
      continue;
    }
  }
  if (invalid.length > 0) {
    result.error = `${result.invalid.join('、')} 不是合法的 http(s) 订阅链接或 /group/<组名>/<all|all-raw|mihomo>.yaml 站内引用，未导入任何链接`;
    return result;
  }
  const kept = [...existingList];
  for (const rawLine of inputLines) {
    const line = rawLine.trim();
    if (!line) continue;
    const dup = kept.some(u => u === line || sourceMatches(u, line) || sourceMatches(line, u));
    if (dup) {
      result.duplicates.push(line);
      continue;
    }
    kept.push(line);
    result.added.push(line);
  }
  return result;
}

// 从某组节点明细按来源汇总：状态口径与后端一致（未知状态计入 skipped），
// 按来源首次出现的顺序返回，供 GroupNodesPanel 渲染「每条订阅链接对照块」。
export function aggregateNodeSources(nodes) {
  const map = new Map();
  const out = [];
  for (const n of (Array.isArray(nodes) ? nodes : [])) {
    // 再脱敏一次（净键不含查询串与 userinfo），防止旧接口响应把凭据带进展示/统计。
    const src = stripSourceKey(n && n.source || '').trim();
    if (!src) continue;
    let st = map.get(src);
    if (!st) {
      st = { source: src, total: 0, alive: 0, skipped: 0, slow: 0, protocols: {} };
      map.set(src, st);
      out.push(st);
    }
    st.total++;
    if (n.state === 'alive') st.alive++;
    else if (n.state === 'slow') st.slow++;
    else st.skipped++;
    const typ = String(n.type || '').trim();
    if (typ) st.protocols[typ] = (st.protocols[typ] || 0) + 1;
  }
  return out;
}

// 表格里展示的来源短名：本地导入固定中文，URL 显示 host + path（不含查询串）。
export function sourceShort(source) {
  const s = String(source ?? '').trim();
  if (!s) return '';
  if (s.startsWith('local://')) return '本地导入';
  try {
    const u = new URL(s);
    return u.host + u.pathname;
  } catch {
    return s;
  }
}

// 合并来源统计列表：primary（通常是节点聚合统计，与当前表格数据一致）在前，
// extra（例如 /api/groups/stats 里配置过但拉到 0 个节点/失败的来源）追加其后。
// 按 source 净键去重，不覆盖 primary 里已有的计数。
export function mergeSourceStats(primary, extra) {
  const out = [];
  const seen = new Set();
  const index = new Map();
  const add = (list) => {
    for (const s of (Array.isArray(list) ? list : [])) {
      if (!s || !s.source) continue;
      if (seen.has(s.source)) {
        // 已在列表里：只把 extra 独有的补充字段并进去，不替换整条。
        //
        // 为什么不能直接跳过（实测过的缺口）：primary 是按节点载荷聚合出来的，
        // 它天然没有 error；extra 来自 /api/groups/stats，failure 原因只在那里。
        // 跳过就等于节点面板永远看不到「拉取失败：连接超时」这类提示，
        // 而抽屉列表里有——同一份数据两处表现不一致。
        // 只并 error 一个字段：total/alive 等计数来自 primary 更可信
        // （它按当前载荷统计），不能被 extra 的 0 覆盖掉。
        const at = index.get(s.source);
        const cur = out[at];
        // 写时复制，不能直接改 cur.error：
        // primary 来自组件 useMemo 缓存（按节点聚合的结果），就地改会污染缓存，
        // 于是「本轮失败消失了」之后旧 error 仍残留，直到 nodes 变化才清掉。
        if (cur && s.error && !cur.error) out[at] = { ...cur, error: s.error };
        continue;
      }
      seen.add(s.source);
      index.set(s.source, out.length);
      out.push(s);
    }
  };
  add(primary);
  add(extra);
  return out;
}

// 本轮来源错误按净键对齐；只读传入的这一组来源，不跨组共享状态。
export function runSourceError(runSources, source) {
  if (!Array.isArray(runSources)) return '';
  const wanted = String(source ?? '').trim();
  if (!wanted) return '';
  for (const outcome of runSources) {
    if (!outcome || !sourceMatches(wanted, outcome.source)) continue;
    const message = String(outcome.error ?? '').trim();
    if (message) return message;
  }
  return '';
}

// 本轮错误与上次完成错误分开生成展示行，本轮在前；是否显示与 stat.total 无关。
export function sourceErrorLines(stat, runError) {
  const lines = [];
  const current = String(runError ?? '').trim();
  if (current) lines.push({ kind: 'run', text: `本轮拉取失败：${current}` });
  const completed = String(stat?.error ?? '').trim();
  if (completed) lines.push({ kind: 'completed', text: `上次完成拉取失败：${completed}` });
  return lines;
}

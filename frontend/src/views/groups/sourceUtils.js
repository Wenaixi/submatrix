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
    const rawPath = raw.split('#')[0].split('?')[0];
    let keyPath = '';
    try {
      keyPath = new URL(key).pathname;
    } catch {
      keyPath = key.split('#')[0].split('?')[0];
    }
    return keyPath === rawPath;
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

function looksLikeSubUrl(line) {
  return /^https?:\/\//i.test(line) || /^\/group\//.test(line);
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
    if (!looksLikeSubUrl(line)) {
      invalid.push(line);
      result.invalid.push(`第 ${i + 1} 行`);
      continue;
    }
  }
  if (invalid.length > 0) {
    result.error = `${result.invalid.join('、')} 不是 http(s) 订阅链接或 /group/... 站内引用，未导入任何链接`;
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
    const src = String(n && n.source || '').trim();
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

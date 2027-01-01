/**
 * 把一组节点统计翻译成一句人能看懂的结论。
 *
 * 诊断只依据结构化事实：hasData / total / alive / skipped / slow /
 * skipReasons / run / completed。不从 total 差额推算死亡数，不读取中文
 * reason，也不把旧产物或上次完成的数字当成本轮完成。
 * 纯函数、无 React 依赖：断言脚本直接 import 真实实现来测。
 */

const REASON_KEYS = ['protocol_filter', 'region_filter', 'port_invalid', 'unknown'];

const REASON_LABELS = {
  protocol_filter: '协议过滤（排除协议）',
  region_filter: '地区过滤',
  port_invalid: '端口非法',
  unknown: '原因未记录',
};

const REASON_HINTS = {
  protocol_filter: '可按需放宽「排除协议」规则。',
  region_filter: '请检查地区过滤设置，按地区原因处理，而不是放宽协议规则。',
  port_invalid: '请检查这些订阅源的端口配置。',
  unknown: '原因未记录的部分无法判断具体原因。',
};

function count(value) {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0;
}

/** 本轮尝试原因：run.error 优先，其次首个非空 run.sources[].error。 */
function failureReason(run) {
  if (!run) return '';
  const direct = String(run.error ?? '').trim();
  if (direct) return direct;
  const outcomes = Array.isArray(run.sources) ? run.sources : [];
  for (const item of outcomes) {
    const message = String(item?.error ?? '').trim();
    if (message) return message;
  }
  return '';
}

function isCurrentCompleted(stat) {
  const run = stat?.run;
  const completed = stat?.completed;
  return !!(
    completed && run && run.state === 'completed' &&
    typeof run.round === 'number' && typeof completed.round === 'number' &&
    run.round === completed.round
  );
}

function noDataStatus(stat) {
  const run = stat?.run;
  const state = run?.state;
  const reason = failureReason(run);
  if (state === 'failed') {
    return { level: 'bad', text: `本轮检测失败：${reason || '失败原因未记录'}。尚未读到已落盘结果。` };
  }
  if (state === 'aborted') {
    return { level: 'bad', text: `本轮检测已中止${reason ? `：${reason}` : ''}。尚未读到已落盘结果。` };
  }
  if (state === 'completed') {
    return { level: 'bad', text: '本轮检测完成，但尚未读到已落盘结果，完成状态未知。' };
  }
  if (state === 'running') {
    return { level: 'warn', text: '正在检测新一轮，尚未读到已落盘结果。' };
  }
  return { level: 'bad', text: '尚无检测结果，运行状态未知。' };
}

/** 有数据但不是本轮完成时的状态前缀，先说明数字来源，再描述已落盘清单。 */
function stalePrefix(stat) {
  const run = stat?.run;
  const completed = stat?.completed;
  const hasOld = !!completed;
  const state = run?.state;
  const reason = failureReason(run);
  if (state === 'running') {
    return hasOld
      ? '正在检测新一轮，当前数字来自上次完成。'
      : '正在检测新一轮，当前数字来自旧产物，运行状态未知。';
  }
  if (state === 'failed') {
    const base = `本轮检测失败：${reason || '失败原因未记录'}。`;
    return base + (hasOld ? '当前数字来自上次完成。' : '当前数字来自旧产物，运行状态未知。');
  }
  if (state === 'aborted') {
    const base = `本轮检测已中止${reason ? `：${reason}` : ''}。`;
    return base + (hasOld ? '当前数字来自上次完成。' : '当前数字来自旧产物，运行状态未知。');
  }
  return '当前数字来自旧产物/上次完成，运行状态未知。';
}

function reasonCounts(stat, skipped) {
  const raw = stat?.skipReasons && typeof stat.skipReasons === 'object' ? stat.skipReasons : {};
  const counts = { protocol_filter: 0, region_filter: 0, port_invalid: 0, unknown: 0 };
  let recorded = 0;
  for (const key of REASON_KEYS) {
    counts[key] = count(raw[key]);
    recorded += counts[key];
  }
  // 旧 API/字段缺失时原因码之和小于 skipped，差额只能当作未知。
  if (recorded < skipped) counts.unknown += skipped - recorded;
  return counts;
}

function skippedSentence(counts) {
  const parts = [];
  const hints = [];
  for (const key of REASON_KEYS) {
    if (!(counts[key] > 0)) continue;
    parts.push(`${REASON_LABELS[key]} ${counts[key]} 个`);
    hints.push(REASON_HINTS[key]);
  }
  if (parts.length === 0) return '';
  return `跳过原因：${parts.join('、')}。${hints.join('')}`;
}

function slowSentence(slow) {
  if (!(slow > 0)) return '';
  return `低于「最低速度」被排除 ${slow} 个，可调低该阈值。`;
}

/**
 * @param {{
 *   hasData?: boolean,
 *   total?: number,
 *   alive?: number,
 *   skipped?: number,
 *   slow?: number,
 *   skipReasons?: Record<string, number>,
 *   run?: {round?: number, state?: string, error?: string, candidates?: number, sources?: Array<{error?: string}>},
 *   completed?: {round?: number},
 * }} stat
 * @returns {{level: 'ok'|'warn'|'bad', text: string}}
 */
export function explainGroupStat(stat) {
  const s = stat || {};
  if (!stat || s.hasData === false) return noDataStatus(s);

  const total = count(s.total);
  const alive = count(s.alive);
  const skipped = count(s.skipped);
  const slow = count(s.slow);
  const isCurrent = isCurrentCompleted(s);
  const prefix = isCurrent ? '' : stalePrefix(s);

  if (total === 0) {
    if (isCurrent) {
      const candidates = s.run?.candidates;
      if (typeof candidates === 'number' && Number.isFinite(candidates) && candidates > 0) {
        return {
          level: 'bad',
          text: `本轮检测完成：候选 ${candidates} 个，但没有留下可用节点。可能因测活失败、CF 淘汰、建连或客户端创建失败等前置判定未留下，无法给出失败数。`,
        };
      }
      if (candidates === 0) {
        return { level: 'bad', text: '本轮检测完成：没有候选节点，本次没有可检测的对象。' };
      }
      return { level: 'bad', text: '本轮检测完成，但候选数未知，完成状态未知。' };
    }
    return { level: 'bad', text: `${prefix}当前没有已落盘节点，完成状态未知。` };
  }

  // 健康且本轮对应时才静默；健康但状态未知仍要说明数字来源。
  if (isCurrent && alive > 0 && skipped === 0 && slow === 0) {
    return { level: 'ok', text: '' };
  }

  const counts = reasonCounts(s, skipped);
  const skipPart = skippedSentence(counts);
  const slowPart = slowSentence(slow);
  let body = alive > 0 ? `有 ${alive} 个可用节点。` : '没有可用节点。';
  if (skipPart) body += skipPart;
  if (slowPart) body += slowPart;
  if (alive === 0 && !skipPart && !slowPart) {
    body += '没有记录跳过或慢速原因。';
  }
  let level = 'warn';
  if (alive === 0) level = 'bad';
  return { level, text: prefix + body };
}

/** 统计格的短标签：正常态返回空串，异常态返回极短标记，避免撑破列宽。 */
export function statBadge(stat) {
  const alive = stat?.alive ?? 0;
  const total = stat?.total ?? 0;
  if (total === 0) return '无节点';
  if (alive === 0) return '全不可用';
  return '';
}

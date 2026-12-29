/**
 * 把一组节点统计翻译成一句人能看懂的结论。
 *
 * 为什么需要：界面只显示「总节点 30 · 可用 0」，用户无从判断该改什么。
 * 「可用 0」至少有四种成因，修法完全不同：
 *   1. 订阅源一条都没拉到   → 查网络/代理/订阅地址
 *   2. 全部被协议规则过滤   → 放宽「排除协议」
 *   3. 全部被速度阈值挡掉   → 调低「最低速度」
 *   4. 真的全部测活失败     → 节点已失效，换源
 * 这四种里前三种都能从现有统计直接区分，第四种由排除法得出。
 *
 * 纯函数、无 React 依赖：断言脚本直接 import 真实实现来测。
 */

/**
 * @param {{total:number,alive:number,skipped:number,slow:number}} stat
 * @returns {{level: 'ok'|'warn'|'bad', text: string}}
 */
export function explainGroupStat(stat) {
  const total = stat?.total ?? 0;
  const alive = stat?.alive ?? 0;
  const skipped = stat?.skipped ?? 0;
  const slow = stat?.slow ?? 0;

  if (total === 0) {
    return {
      level: 'bad',
      text: '没拉到任何节点。先确认订阅链接能打开（可用「测试导入」试拉），再检查拉取代理是否生效。',
    };
  }

  if (alive > 0) {
    // 有可用节点：只在异常情况给提示，正常态不打扰
    if (skipped > 0) {
      return {
        level: 'warn',
        text: `有 ${skipped} 个节点被「排除协议」规则跳过，放宽规则后可重新参与检测。`,
      };
    }
    if (slow > 0) {
      return {
        level: 'warn',
        text: `有 ${slow} 个节点因低于「最低速度」被排除，调低该阈值可捞出它们。`,
      };
    }
    return { level: 'ok', text: '' };
  }

  // alive === 0：按占比从大到小给出一条最可能的原因，避免一次抛四个可能。
  const parts = [];
  if (skipped > 0) parts.push(`被排除协议跳过 ${skipped}`);
  if (slow > 0) parts.push(`低于最低速度 ${slow}`);
  if (skipped === 0 && slow === 0) {
    return {
      level: 'bad',
      text: '节点全部测活失败。多半是这些节点已失效，或本机网络无法直连它们的落地；换订阅源或检查检测代理。',
    };
  }

  // zero = 真正参与了测活但失败的数量，用于指出剩余成因
  const zero = total - skipped - slow;
  const hint = zero > 0 ? `；另有 ${zero} 个测活失败` : '';
  let advice;
  if (skipped > 0 && slow === 0) advice = '可按需放宽「排除协议」。';
  else if (slow > 0 && skipped === 0) advice = '可调低「最低速度」。';
  else advice = '上述两条规则可分别放宽。';
  return {
    level: 'bad',
    text: `没有可用节点：${parts.join('，')}${hint}。${advice}`,
  };
}

/** 统计格的短标签：正常态返回空串，异常态返回极短标记，避免撑破列宽。 */
export function statBadge(stat) {
  const alive = stat?.alive ?? 0;
  const total = stat?.total ?? 0;
  if (total === 0) return '无节点';
  if (alive === 0) return '全不可用';
  return '';
}

/**
 * statExplainCore 的断言脚本。
 *
 * 被测对象是真实实现（直接 import src/views/groups/statExplain.js），
 * 不是第二份等价逻辑——否则两边一起漂移时测试仍会绿。
 *
 * 核心契约：用户看到「可用 0」时必须能知道该改什么，
 * 且不同成因给出不同建议，不能一句「失败了」糊过去。
 */
import { explainGroupStat, statBadge } from '../src/views/groups/statExplain.js';

let pass = 0;
let fail = 0;
const check = (name, descOrFn, maybeFn) => {
  // 兼容两种调用：check(name, fn) 与 check(name, 描述, fn)
  const fn = typeof descOrFn === 'function' ? descOrFn : maybeFn;
  const label = typeof descOrFn === 'string' ? `${name} ${descOrFn}` : name;
  try {
    fn();
    pass++;
    console.log('PASS ' + label);
  } catch (e) {
    fail++;
    console.log('FAIL ' + label + ' :: ' + e.message);
  }
};
const eq = (actual, expected, label) => {
  if (actual !== expected) throw new Error(`${label}: 期望 ${JSON.stringify(expected)}，实际 ${JSON.stringify(actual)}`);
};

// 成因一：一条都没拉到 —— 指向订阅源/代理，而不是节点
check('fx-E1-zero-total', '总节点 0 指向订阅源与拉取代理', () => {
  const r = explainGroupStat({ total: 0, alive: 0, skipped: 0, slow: 0 });
  eq(r.level, 'bad', 'level');
  if (!/订阅链接/.test(r.text)) throw new Error('未提到订阅链接：' + r.text);
  if (!/拉取代理/.test(r.text)) throw new Error('未提到拉取代理：' + r.text);
  if (/排除协议|最低速度/.test(r.text)) throw new Error('总节点 0 不该归因到过滤规则：' + r.text);
});

// 成因二：全被协议过滤
check('fx-E2-all-skipped', '全部被协议跳过时指向放宽排除协议', () => {
  const r = explainGroupStat({ total: 8, alive: 0, skipped: 8, slow: 0 });
  eq(r.level, 'bad', 'level');
  if (!/排除协议/.test(r.text)) throw new Error('未指向排除协议：' + r.text);
  if (!/跳过 8|8/.test(r.text)) throw new Error('未给出数量：' + r.text);
  if (/最低速度/.test(r.text)) throw new Error('不该同时提最低速度：' + r.text);
});

// 成因三：全被速度阈值挡掉
check('fx-E3-all-slow', '全部低于速度时指向调低阈值', () => {
  const r = explainGroupStat({ total: 5, alive: 0, skipped: 0, slow: 5 });
  eq(r.level, 'bad', 'level');
  if (!/最低速度/.test(r.text)) throw new Error('未指向最低速度：' + r.text);
  if (/排除协议/.test(r.text)) throw new Error('不该同时提排除协议：' + r.text);
});

// 成因四：真全死 —— 排除法，不能归因到过滤规则
check('fx-E4-all-dead', '全死时说明是测活失败而非规则过滤', () => {
  const r = explainGroupStat({ total: 6, alive: 0, skipped: 0, slow: 0 });
  eq(r.level, 'bad', 'level');
  if (!/测活失败/.test(r.text)) throw new Error('未指出测活失败：' + r.text);
  if (/排除协议|最低速度/.test(r.text)) throw new Error('全死不该归因到过滤规则：' + r.text);
});

// 混合成因：必须同时给出两种计数，并指出剩余测活失败的数量
check('fx-E5-mixed', '混合成因同时给两种计数与剩余失败数', () => {
  const r = explainGroupStat({ total: 10, alive: 0, skipped: 4, slow: 3 });
  if (!/跳过 4/.test(r.text)) throw new Error('缺跳过计数：' + r.text);
  if (!/最低速度 3/.test(r.text)) throw new Error('缺慢速计数：' + r.text);
  if (!/另有 3 个/.test(r.text)) throw new Error('缺剩余测活失败数（10-4-3=3）：' + r.text);
});

// 正常态不打扰
check('fx-E6-healthy-silent', '有可用节点且无异常时不产生提示', () => {
  const r = explainGroupStat({ total: 20, alive: 20, skipped: 0, slow: 0 });
  eq(r.level, 'ok', 'level');
  eq(r.text, '', 'text 应为空');
});

// 有可用但有跳过：只提示，不吓人
check('fx-E7-alive-with-skip', '有可用但存在跳过时用 warn 提示', () => {
  const r = explainGroupStat({ total: 20, alive: 15, skipped: 5, slow: 0 });
  eq(r.level, 'warn', 'level');
  if (!/5/.test(r.text)) throw new Error('未给出跳过数量：' + r.text);
  if (/没有可用/.test(r.text)) throw new Error('有可用节点时不该说没有可用：' + r.text);
});

// 空值健壮性：接口字段缺失不能崩
check('fx-E8-null-safe', '统计字段缺失时不崩', () => {
  const r = explainGroupStat({});
  eq(r.level, 'bad', 'level');
  eq(statBadge({}), '无节点', 'badge');
  const r2 = explainGroupStat(undefined);
  if (typeof r2.text !== 'string') throw new Error('undefined 输入未返回文本');
});

// 短标签：只在异常态出现，避免撑破列宽
check('fx-E9-badge', '短标签只在异常态出现', () => {
  eq(statBadge({ total: 0, alive: 0 }), '无节点', '0 节点');
  eq(statBadge({ total: 9, alive: 0 }), '全不可用', '全不可用');
  eq(statBadge({ total: 9, alive: 9 }), '', '正常态应为空');
  eq(statBadge({ total: 9, alive: 3, skipped: 6 }), '', '有可用即为空');
});

console.log('');
if (fail > 0) {
  console.log(`结果：${fail} 条失败`);
  process.exit(1);
}
console.log(`结果：全部通过（${pass} 条）`);

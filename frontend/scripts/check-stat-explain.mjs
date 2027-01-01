/**
 * statExplain 的断言脚本。
 *
 * 被测对象是真实实现（直接 import src/views/groups/statExplain.js），
 * 不是第二份等价逻辑。诊断只依据结构化事实：
 * hasData / total / alive / skipped / slow / skipReasons / run / completed。
 * 不从 total 差额推算失败数，不读取中文原因，不把旧统计当成当前完成。
 */
import { explainGroupStat, statBadge } from '../src/views/groups/statExplain.js';

let pass = 0;
let fail = 0;
const check = (name, descOrFn, maybeFn) => {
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
const assert = (cond, msg) => {
  if (!cond) throw new Error(msg);
};
const has = (text, needle, label) => {
  if (!text.includes(needle)) throw new Error(`${label}：文本缺少「${needle}」：${text}`);
};
const lacks = (text, re, label) => {
  if (re.test(text)) throw new Error(`${label}：文本不应命中 ${re}：${text}`);
};
const reasons = (protocol = 0, region = 0, port = 0, unknown = 0) => ({
  protocol_filter: protocol,
  region_filter: region,
  port_invalid: port,
  unknown,
});

// 新夹具必须守恒：total == alive + skipped + slow（死亡节点不会进入 nodes-view）。
// run 存在时必须是完整形状；旧文件用例故意不提供 run/completed，由用例本身说明。
const invariant = (stat) => {
  eq(
    (stat.alive || 0) + (stat.skipped || 0) + (stat.slow || 0),
    stat.total || 0,
    '夹具必须满足 total == alive+skipped+slow',
  );
  if (stat.run) {
    assert(typeof stat.run.round === 'number', '夹具 run 缺 round');
    assert(typeof stat.run.state === 'string', '夹具 run 缺 state');
    assert(typeof stat.run.candidates === 'number', '夹具 run 缺 candidates');
  }
  if (stat.completed) {
    assert(typeof stat.completed.round === 'number', '夹具 completed 缺 round');
  }
};

// 1. 当前完成、地区过滤：必须说地区，不能把地区过滤误诊成协议过滤。
check('fx-T1-region-filter', '当前完成且全部是地区过滤时按地区原因处理', () => {
  const stat = {
    hasData: true,
    total: 2,
    alive: 0,
    skipped: 2,
    slow: 0,
    skipReasons: reasons(0, 2, 0, 0),
    run: { round: 1, state: 'completed', candidates: 2 },
    completed: { round: 1 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  has(r.text, '地区', '地区过滤');
  has(r.text, '按地区原因处理', '处理建议');
  has(r.text, '而不是放宽协议', '处理建议');
  lacks(r.text, /排除协议|协议过滤/, '地区过滤');
});

// 2. 当前完成、协议过滤：数量来自原因码。
check('fx-T2-protocol-filter', '当前完成且全部是协议过滤时给出协议原因与数量 2', () => {
  const stat = {
    hasData: true,
    total: 2,
    alive: 0,
    skipped: 2,
    slow: 0,
    skipReasons: reasons(2, 0, 0, 0),
    run: { round: 1, state: 'completed', candidates: 2 },
    completed: { round: 1 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  has(r.text, '排除协议', '协议过滤');
  has(r.text, '协议过滤', '协议过滤');
  assert(/协议过滤[^。；]*2/.test(r.text), '未给出协议过滤数量 2：' + r.text);
  lacks(r.text, /地区/, '协议过滤');
});

// 3. 当前完成、混合原因：五类计数分别列出，不输出差额失败数。
check('fx-T3-mixed-reasons', '混合原因分别给出五类计数且不出现差额失败数', () => {
  const stat = {
    hasData: true,
    total: 5,
    alive: 0,
    skipped: 4,
    slow: 1,
    skipReasons: reasons(1, 1, 1, 1),
    run: { round: 2, state: 'completed', candidates: 5 },
    completed: { round: 2 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  assert(/协议过滤[^。；]*1/.test(r.text), '缺协议过滤 1：' + r.text);
  assert(/地区过滤[^。；]*1/.test(r.text), '缺地区过滤 1：' + r.text);
  assert(/端口非法[^。；]*1/.test(r.text), '缺端口非法 1：' + r.text);
  assert(/原因未记录[^。；]*1/.test(r.text), '缺原因未记录 1：' + r.text);
  assert(/最低速度[^。；]*1/.test(r.text), '缺最低速度 1：' + r.text);
  lacks(r.text, /另有\s*\d+/, '混合原因');
  lacks(r.text, /测活失败/, '混合原因');
});

// 4. 本轮完成、零节点且有候选：只能说没留下与可能的前置原因，不能给失败数。
check('fx-T4-completed-zero-with-candidates', '本轮完成零节点有 5 个候选时说明没有留下且无法给出失败数', () => {
  const stat = {
    hasData: true,
    total: 0,
    alive: 0,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 3, state: 'completed', candidates: 5 },
    completed: { round: 3 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  has(r.text, '本轮检测完成', '零节点有候选');
  has(r.text, '没有留下', '零节点有候选');
  assert(/候选\s*5|5\s*个候选/.test(r.text), '未说明候选数 5：' + r.text);
  has(r.text, '测活失败', '前置原因');
  has(r.text, 'CF 淘汰', '前置原因');
  has(r.text, '建连', '前置原因');
  has(r.text, '客户端创建失败', '前置原因');
  has(r.text, '无法给出失败数', '零节点有候选');
  lacks(r.text, /没拉到|订阅链接|拉取代理/, '零节点有候选');
  lacks(r.text, /测活失败\s*5/, '零节点有候选');
  lacks(r.text, /另有\s*\d+/, '零节点有候选');
  lacks(r.text, /死亡/, '零节点有候选');
});

// 5. 本轮完成、零候选：只说没有候选，不建议放宽协议或换源。
check('fx-T5-completed-zero-no-candidates', '本轮完成零候选时只说没有候选且不建议放宽协议或换源', () => {
  const stat = {
    hasData: true,
    total: 0,
    alive: 0,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 4, state: 'completed', candidates: 0 },
    completed: { round: 4 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  has(r.text, '本轮检测完成', '零候选');
  has(r.text, '没有候选', '零候选');
  lacks(r.text, /放宽协议|换源/, '零候选');
  lacks(r.text, /排除协议|订阅链接|拉取代理|死亡/, '零候选');
});

// 6a. 旧文件且 skipped 无原因码：原因未记录，运行状态未知，不能猜成协议过滤。
check('fx-T6a-old-file-no-reasons', '旧文件无运行状态且无原因码时标未知与原因未记录', () => {
  const stat = {
    hasData: true,
    total: 2,
    alive: 0,
    skipped: 2,
    slow: 0,
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  has(r.text, '原因未记录', '旧文件无原因码');
  has(r.text, '运行状态未知', '旧文件无原因码');
  lacks(r.text, /排除协议|协议过滤/, '旧文件无原因码');
  lacks(r.text, /另有\s*\d+|死亡/, '旧文件无原因码');
});

// 6b. 旧文件有明确原因码：可以给原因，但状态仍必须标未知/旧。
check('fx-T6b-old-file-with-reasons', '旧文件有明确原因码时给对应原因但状态仍标未知/旧', () => {
  const stat = {
    hasData: true,
    total: 2,
    alive: 0,
    skipped: 2,
    slow: 0,
    skipReasons: reasons(0, 2, 0, 0),
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  assert(/地区过滤[^。；]*2/.test(r.text), '未给出地区过滤数量 2：' + r.text);
  assert(/未知|旧/.test(r.text), '未标运行状态未知/旧：' + r.text);
  lacks(r.text, /排除协议|协议过滤/, '旧文件有原因码');
});

// 6c. 旧 API/字段缺失：已知原因码之和小于 skipped 时，差额并入原因未记录。
check('fx-T6c-partial-reasons-fill-unknown', '原因码少于 skipped 时差额并入原因未记录且忽略未知键', () => {
  const stat = {
    hasData: true,
    total: 3,
    alive: 0,
    skipped: 3,
    slow: 0,
    skipReasons: { protocol_filter: 1, stray_key: 99 },
    run: { round: 1, state: 'completed', candidates: 3 },
    completed: { round: 1 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  assert(/协议过滤[^。；]*1/.test(r.text), '缺协议过滤 1：' + r.text);
  assert(/原因未记录[^。；]*2/.test(r.text), '差额 2 应并入原因未记录：' + r.text);
  lacks(r.text, /99|stray_key/, '未登记的键');
  lacks(r.text, /另有\s*\d+/, '只按原因码陈述');
});

// 7. 有旧完成、当前失败：本轮失败与上次完成同时说明，不把旧错误当本轮。
check('fx-T7-failed-after-completed', '旧完成后本轮失败时同时说明本轮错误与上次完成', () => {
  const stat = {
    hasData: true,
    total: 4,
    alive: 2,
    skipped: 1,
    slow: 1,
    skipReasons: reasons(1, 0, 0, 0),
    sources: [{ source: 'https://a.example/sub', error: '上次连接重置' }],
    run: {
      round: 2,
      state: 'failed',
      candidates: 0,
      sources: [{ source: 'https://b.example/sub', error: '本轮连接超时' }],
    },
    completed: { round: 1 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  has(r.text, '本轮检测失败', '本轮失败');
  has(r.text, '本轮连接超时', '本轮失败');
  has(r.text, '上次完成', '本轮失败');
  lacks(r.text, /上次连接重置/, '旧错误不得当本轮');
  eq(r.level, 'warn', '仍有可用节点时为 warn');
});

// 7b. 失败原因优先级：run.error > 首个非空 run.sources[].error > 失败原因未记录。
check('fx-T7b-failed-reason-precedence', '失败原因按 run.error、来源错误、未记录的顺序回落', () => {
  const base = {
    hasData: true,
    total: 0,
    alive: 0,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    completed: { round: 1 },
  };
  const direct = {
    ...base,
    run: {
      round: 2,
      state: 'failed',
      error: '本轮显式错误',
      sources: [{ source: 'a', error: '来源错误不应替代 run.error' }],
      candidates: 0,
    },
  };
  invariant(direct);
  let r = explainGroupStat(direct);
  has(r.text, '本轮显式错误', '优先 run.error');
  lacks(r.text, /来源错误不应替代/, '优先 run.error');

  const fromSource = {
    ...base,
    run: {
      round: 2,
      state: 'failed',
      sources: [{ source: 'a', error: ' ' }, { source: 'b', error: '第一条来源错误' }, { source: 'c', error: '第二条来源错误' }],
      candidates: 0,
    },
  };
  invariant(fromSource);
  r = explainGroupStat(fromSource);
  has(r.text, '第一条来源错误', '首个非空来源错误');
  lacks(r.text, /第二条来源错误/, '首个非空来源错误');

  const none = {
    ...base,
    run: { round: 2, state: 'failed', candidates: 0 },
  };
  invariant(none);
  r = explainGroupStat(none);
  has(r.text, '本轮检测失败', '无原因');
  has(r.text, '失败原因未记录', '无原因');
});

// 8a. 无数据且当前失败：只陈述本轮失败与来源错误，不推断没拉到。
check('fx-T8a-no-data-failed', '无数据当前失败时说明本轮失败与本轮来源错误', () => {
  const stat = {
    hasData: false,
    total: 0,
    alive: 0,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: {
      round: 2,
      state: 'failed',
      candidates: 0,
      sources: [{ source: 'https://a.example/sub', error: '连接被拒绝' }],
    },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  has(r.text, '本轮检测失败', '无数据当前失败');
  has(r.text, '连接被拒绝', '无数据当前失败');
  lacks(r.text, /没拉到|订阅链接|拉取代理/, '无数据当前失败');
  lacks(r.text, /没有留下|另有\s*\d+|死亡/, '无数据当前失败');
});

// 8b. 无数据且无 run：只说未知/尚无结果。
check('fx-T8b-no-data-no-run', '无数据且无运行时只说明尚无结果与运行状态未知', () => {
  const stat = {
    hasData: false,
    total: 0,
    alive: 0,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'bad', 'level');
  assert(/尚无检测结果|运行状态未知/.test(r.text), '只说明尚无结果或未知：' + r.text);
  lacks(r.text, /没拉到|订阅链接|拉取代理|排除协议|测活失败|死亡/, '无数据且无 run');
});

// 8c. 无数据时 running/completed/aborted 各有事实句，不能兜底成没拉到。
check('fx-T8c-no-data-run-states', '无数据时 running/completed/aborted 各有对应事实句', () => {
  const running = {
    hasData: false,
    total: 0,
    alive: 0,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 2, state: 'running', candidates: 0 },
  };
  invariant(running);
  let r = explainGroupStat(running);
  has(r.text, '正在检测新一轮', '无数据运行中');
  lacks(r.text, /没拉到|订阅链接|拉取代理/, '无数据运行中');

  const completed = {
    hasData: false,
    total: 0,
    alive: 0,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 2, state: 'completed', candidates: 0 },
    completed: { round: 2 },
  };
  invariant(completed);
  r = explainGroupStat(completed);
  has(r.text, '本轮检测完成', '无数据已完成');
  lacks(r.text, /没拉到|订阅链接|拉取代理/, '无数据已完成');

  const aborted = {
    hasData: false,
    total: 0,
    alive: 0,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 2, state: 'aborted', candidates: 0 },
  };
  invariant(aborted);
  r = explainGroupStat(aborted);
  has(r.text, '本轮检测已中止', '无数据已中止');
  lacks(r.text, /没拉到|订阅链接|拉取代理/, '无数据已中止');
});

// 9a. 健康且本轮完成：静默 ok。
check('fx-T9a-healthy-silent', '本轮完成且有可用节点且无异常时 level ok 且文本为空', () => {
  const stat = {
    hasData: true,
    total: 20,
    alive: 20,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 5, state: 'completed', candidates: 20 },
    completed: { round: 5 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'ok', 'level');
  eq(r.text, '', 'text 应为空');
});

// 9b. 有可用但存在地区过滤：只给地区提示，warn。
check('fx-T9b-alive-region-warn', '有可用节点但存在地区过滤时只给地区提示', () => {
  const stat = {
    hasData: true,
    total: 20,
    alive: 18,
    skipped: 2,
    slow: 0,
    skipReasons: reasons(0, 2, 0, 0),
    run: { round: 5, state: 'completed', candidates: 20 },
    completed: { round: 5 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'warn', 'level');
  has(r.text, '地区', '地区提示');
  assert(/地区过滤[^。；]*2/.test(r.text), '未给出地区过滤数量 2：' + r.text);
  lacks(r.text, /排除协议|协议过滤|端口非法|原因未记录|最低速度/, '只给地区提示');
});

// 9c. 有可用但存在 slow：只给最低速度提示，warn。
check('fx-T9c-alive-slow-warn', '有可用节点但存在慢速时只给最低速度提示', () => {
  const stat = {
    hasData: true,
    total: 20,
    alive: 18,
    skipped: 0,
    slow: 2,
    skipReasons: reasons(),
    run: { round: 5, state: 'completed', candidates: 20 },
    completed: { round: 5 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  eq(r.level, 'warn', 'level');
  has(r.text, '最低速度', '慢速提示');
  assert(/最低速度[^。；]*2/.test(r.text), '未给出慢速数量 2：' + r.text);
  lacks(r.text, /地区|排除协议|协议过滤|端口非法|原因未记录/, '只给最低速度提示');
});

// 9d. 只有 completed 存在且 run.state=completed 且 round 相等才是本轮视图。
check('fx-T9d-round-mismatch-is-not-current', 'round 不匹配时不得把旧统计当本轮完成', () => {
  const stat = {
    hasData: true,
    total: 20,
    alive: 20,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 6, state: 'completed', candidates: 20 },
    completed: { round: 5 },
  };
  invariant(stat);
  const r = explainGroupStat(stat);
  assert(r.level !== 'ok', 'round 不匹配不能返回 ok');
  assert(/未知|旧/.test(r.text), 'round 不匹配必须标未知/旧：' + r.text);
  assert(r.text.length > 0, 'round 不匹配必须产生状态说明');
});

// 9e. 运行中/已中止但仍有旧数字：加状态前缀，不返回 ok。
check('fx-T9e-running-aborted-prefixes', '运行中与已中止的旧数字都带状态前缀', () => {
  const running = {
    hasData: true,
    total: 20,
    alive: 20,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 6, state: 'running', candidates: 0 },
    completed: { round: 5 },
  };
  invariant(running);
  let r = explainGroupStat(running);
  has(r.text, '正在检测新一轮', '运行中');
  has(r.text, '上次完成', '运行中');
  eq(r.level, 'warn', '运行中 level');

  const aborted = {
    hasData: true,
    total: 20,
    alive: 20,
    skipped: 0,
    slow: 0,
    skipReasons: reasons(),
    run: { round: 6, state: 'aborted', candidates: 0 },
    completed: { round: 5 },
  };
  invariant(aborted);
  r = explainGroupStat(aborted);
  has(r.text, '本轮检测已中止', '已中止');
  has(r.text, '上次完成', '已中止');
  eq(r.level, 'warn', '已中止 level');
});

// 10. 短标签保持既有语义：无节点 / 全不可用 / 正常态空串。
check('fx-T10-badge', '短标签保持无节点、全不可用与正常态空串语义', () => {
  eq(statBadge({ total: 0, alive: 0 }), '无节点', '0 节点');
  eq(statBadge({}), '无节点', '字段缺失');
  eq(statBadge({ hasData: false, total: 0, alive: 0 }), '无节点', '无数据');
  eq(statBadge({ total: 9, alive: 0 }), '全不可用', '全不可用');
  eq(statBadge({ total: 9, alive: 9 }), '', '正常态应为空');
  eq(statBadge({ total: 9, alive: 3, skipped: 6 }), '', '有可用即为空');
});

// 空值健壮性：字段缺失不能崩，也不能回到没拉到的旧推断。
check('fx-T11-null-safe', '统计字段缺失时不崩且不推断没拉到', () => {
  const r = explainGroupStat({});
  eq(r.level, 'bad', 'level');
  assert(typeof r.text === 'string' && r.text.length > 0, '空对象未返回文本');
  lacks(r.text, /没拉到|订阅链接|拉取代理/, '空对象');
  const r2 = explainGroupStat(undefined);
  eq(r2.level, 'bad', 'undefined level');
  assert(typeof r2.text === 'string' && r2.text.length > 0, 'undefined 输入未返回文本');
  lacks(r2.text, /没拉到|订阅链接|拉取代理/, 'undefined 输入');
});

console.log('');
if (fail > 0) {
  console.log(`结果：${fail} 条失败`);
  process.exit(1);
}
console.log(`结果：全部通过（${pass} 条）`);

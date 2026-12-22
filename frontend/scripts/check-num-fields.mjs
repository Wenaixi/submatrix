#!/usr/bin/env node
// 数字字段回归检查。
//
// 直接 import 真实实现（Node 22.18+ 原生剥离 TS 类型），不复制第二份逻辑。
// 契约：min-speed 默认自动填 0（不过滤），清空或非法输入回落 0；
// success-limit 仍是三态（未配置 null = 继承全局，0 是显式值不限）。

import { readFileSync } from 'node:fs';
import { numTextsFromDraft, parseNumField, resolveNumCommit } from '../src/views/groups/numFields.ts';
// 新函数用命名空间引用：它尚不存在时是可读的断言失败，而不是模块加载期崩溃。
import * as numFields from '../src/views/groups/numFields.ts';

let failed = 0;

function assert(cond, msg) {
  if (!cond) throw new Error(msg);
}

function eq(actual, expected, msg) {
  const a = JSON.stringify(actual);
  const b = JSON.stringify(expected);
  if (a !== b) throw new Error(`${msg}：期望 ${b}，实际 ${a}`);
}

function check(id, desc, fn) {
  try {
    const detail = fn();
    console.log(`PASS ${id} ${desc}${detail ? ' -> ' + detail : ''}`);
  } catch (e) {
    failed += 1;
    console.log(`FAIL ${id} ${desc} :: ${e && e.message ? e.message : e}`);
  }
}

check('num-01', 'min-speed 未配置时自动填 0', () => {
  const t = numTextsFromDraft({});
  assert(t.minSpeed === '0', `实际为 "${t.minSpeed}"，应默认填 0`);
  return '0';
});

check('num-01b', 'min-speed 未配置时显示全局生效值，显式 0 不被覆盖', () => {
  const inherited = numTextsFromDraft({}, 128);
  assert(inherited.minSpeed === '128', `继承全局时应显示 128，实际 "${inherited.minSpeed}"`);
  const explicitZero = numTextsFromDraft({ MinSpeed: 0 }, 128);
  assert(explicitZero.minSpeed === '0', `显式 0 应保留，实际 "${explicitZero.minSpeed}"`);
  return '128 / 0';
});

check('num-02', 'success-limit 未配置时文本留空（继承），不回填全局值', () => {
  const t = numTextsFromDraft({});
  assert(t.successLimit === '', `实际为 "${t.successLimit}"，继承态被显示成了具体值`);
  return '空文本';
});

check('num-03', 'min-speed 空文本解析为显式 0（不过滤）', () => {
  eq(parseNumField('minSpeed', ''), { value: 0, text: '0' }, '空文本');
});

check('num-03b', 'min-speed 非法/负数输入回落 0', () => {
  eq(parseNumField('minSpeed', 'abc'), { value: 0, text: '0' }, '非法文本');
  eq(parseNumField('minSpeed', '-5'), { value: 0, text: '0' }, '负数');
});

check('num-04', 'success-limit 空文本解析为 null（继承），不是 0（不限）', () => {
  eq(parseNumField('successLimit', ''), { value: null, text: '' }, '空文本');
});

check('num-05', 'min-speed 显式 0 仍解析为 0（不过滤）', () => {
  eq(parseNumField('minSpeed', '0'), { value: 0, text: '0' }, '显式 0');
});

check('num-06', 'success-limit 显式 0 仍解析为 0（不限）', () => {
  eq(parseNumField('successLimit', '0'), { value: 0, text: '0' }, '显式 0');
});

check('num-07', 'min-speed 已配置值原样显示', () => {
  const t = numTextsFromDraft({ MinSpeed: 128 });
  assert(t.minSpeed === '128', `实际为 "${t.minSpeed}"`);
  return '128';
});

check('num-08', 'timeout 空文本行为不变：回落 0', () => {
  eq(parseNumField('timeout', ''), { value: 0, text: '0' }, '超时默认值');
});

check('num-09', '下载超时空文本行为不变：回落 10 秒', () => {
  eq(parseNumField('downloadTimeout', ''), { value: 10, text: '10' }, '下载超时默认值');
});

check('num-10', '文本等于基线时不提交：min-speed 0 对 0、success-limit 空对空都不写', () => {
  assert(resolveNumCommit('minSpeed', '0', '0') === null, 'minSpeed 0 对 0 应返回 null');
  assert(resolveNumCommit('successLimit', '', '') === null, 'successLimit 空对空应返回 null');
  return '不写';
});

check('num-11', '文本等于基线时不提交：已有值原样失焦也不重写', () => {
  assert(resolveNumCommit('minSpeed', '128', '128') === null, '未改动不应写');
  assert(resolveNumCommit('timeout', '8000', '8000') === null, '未改动不应写');
});

check('num-12', '清空已配置值：min-speed 回落显式 0，success-limit 仍提交 null（继承）', () => {
  eq(resolveNumCommit('minSpeed', '', '128'), { value: 0, text: '0' }, '清空 minSpeed');
  eq(resolveNumCommit('successLimit', '', '50'), { value: null, text: '' }, '清空 successLimit');
});

check('num-13', '显式输入数值提交显式值（用户主动覆盖）', () => {
  eq(resolveNumCommit('minSpeed', '128', '0'), { value: 128, text: '128' }, '显式输入');
  eq(resolveNumCommit('successLimit', '0', ''), { value: 0, text: '0' }, '显式 0');
});

check('num-14', '非法文本：min-speed 回落 0，success-limit 回到继承', () => {
  eq(resolveNumCommit('minSpeed', 'abc', '50'), { value: 0, text: '0' }, '非法 minSpeed');
  eq(resolveNumCommit('successLimit', 'abc', '50'), { value: null, text: '' }, '非法 successLimit');
});

check('num-15', '新建分组模板显式写入 min-speed 0', () => {
  const src = readFileSync(new URL('../src/views/groups/model.ts', import.meta.url), 'utf8');
  const tmpl = src.slice(src.indexOf('export function newGroupTemplate'));
  assert(/MinSpeed:\s*0,\s*min_speed:\s*0,\s*minSpeed:\s*0/.test(tmpl), 'newGroupTemplate 未显式写入 MinSpeed 0');
  return 'MinSpeed=0';
});

check('num-16', '全局门槛迟到：未触碰的 min-speed 文本与基线一起同步', () => {
  const sync = numFields.syncMinSpeedGlobal;
  assert(typeof sync === 'function', 'numFields.ts 缺少 syncMinSpeedGlobal');
  const r = sync({}, '0', '0', 128);
  assert(r, '未触碰字段应返回同步结果');
  assert(r.text === '128' && r.baseline === '128', `期望 128/128，实际 ${r && r.text}/${r && r.baseline}`);
  return '0/0 -> 128/128';
});

check('num-17', '全局门槛迟到：已触碰的 min-speed 保持不变', () => {
  const sync = numFields.syncMinSpeedGlobal;
  assert(typeof sync === 'function', 'numFields.ts 缺少 syncMinSpeedGlobal');
  const r = sync({}, '50', '0', 128);
  assert(r === null, '已触碰字段不应被同步覆盖');
  return '50/0 不动';
});

check('num-18', '全局门槛迟到：已相等或组级显式值时不操作', () => {
  const sync = numFields.syncMinSpeedGlobal;
  assert(typeof sync === 'function', 'numFields.ts 缺少 syncMinSpeedGlobal');
  assert(sync({}, '128', '128', 128) === null, '已相等应返回 null');
  assert(sync({ MinSpeed: 50 }, '50', '50', 128) === null, '组级显式值不应被全局值覆盖');
  return '无操作';
});

if (failed > 0) {
  console.log(`\n${failed} 项失败`);
  process.exitCode = 1;
} else {
  console.log('\n全部通过');
}

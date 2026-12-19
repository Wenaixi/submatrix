#!/usr/bin/env node
// 数字字段三态回归检查（FV-02）。
//
// 直接 import 真实实现（Node 22.18+ 原生剥离 TS 类型），不复制第二份逻辑。
// 断言的是后端契约：min-speed / success-limit 是 *int32 三态，
// 未配置（null）= 继承全局，0 是显式值（不过滤 / 不限）。

import { numTextsFromDraft, parseNumField, resolveNumCommit } from '../src/views/groups/numFields.ts';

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

check('num-01', 'min-speed 未配置时文本留空（继承），不回填全局值', () => {
  const t = numTextsFromDraft({});
  assert(t.minSpeed === '', `实际为 "${t.minSpeed}"，继承态被显示成了具体值`);
  return '空文本';
});

check('num-02', 'success-limit 未配置时文本留空（继承），不回填全局值', () => {
  const t = numTextsFromDraft({});
  assert(t.successLimit === '', `实际为 "${t.successLimit}"，继承态被显示成了具体值`);
  return '空文本';
});

check('num-03', 'min-speed 空文本解析为 null（继承），不是 0（不限）', () => {
  eq(parseNumField('minSpeed', ''), { value: null, text: '' }, '空文本');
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

check('num-10', '文本等于基线时不提交：空对空不写（继承态不被失焦固化）', () => {
  assert(resolveNumCommit('minSpeed', '', '') === null, 'minSpeed 空对空应返回 null');
  assert(resolveNumCommit('successLimit', '', '') === null, 'successLimit 空对空应返回 null');
  return '不写';
});

check('num-11', '文本等于基线时不提交：已有值原样失焦也不重写', () => {
  assert(resolveNumCommit('minSpeed', '128', '128') === null, '未改动不应写');
  assert(resolveNumCommit('timeout', '8000', '8000') === null, '未改动不应写');
});

check('num-12', '清空已配置值提交 null（继承），不是 0', () => {
  eq(resolveNumCommit('minSpeed', '', '128'), { value: null, text: '' }, '清空 minSpeed');
  eq(resolveNumCommit('successLimit', '', '50'), { value: null, text: '' }, '清空 successLimit');
});

check('num-13', '继承态下显式输入数值仍提交显式值（用户主动覆盖）', () => {
  eq(resolveNumCommit('minSpeed', '128', ''), { value: 128, text: '128' }, '显式输入');
  eq(resolveNumCommit('successLimit', '0', ''), { value: 0, text: '0' }, '显式 0');
});

check('num-14', '非法文本按清空处理：回到继承', () => {
  eq(resolveNumCommit('successLimit', 'abc', '50'), { value: null, text: '' }, '非法文本');
});

if (failed > 0) {
  console.log(`\n${failed} 项失败`);
  process.exitCode = 1;
} else {
  console.log('\n全部通过');
}

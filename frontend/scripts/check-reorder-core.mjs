// 指针重排核心逻辑的断言脚本。
// 被测对象是真实代码（直接 import reorderCore.js），不是第二份等价实现。
// 运行：cd frontend && node scripts/check-reorder-core.mjs
import assert from 'node:assert/strict';
import { moveItem, decideActivation, autoscrollStep } from '../src/views/groups/reorderCore.js';

// ── moveItem：纯重排，越界钳制，不修改入参 ──────────────────────────
assert.deepEqual(moveItem(['a', 'b', 'c'], 0, 2), ['b', 'c', 'a']);
assert.deepEqual(moveItem(['a', 'b', 'c'], 2, 0), ['c', 'a', 'b']);
assert.deepEqual(moveItem(['a'], 0, 5), ['a']);      // 目标越界钳到末尾
assert.deepEqual(moveItem(['a', 'b'], 5, 0), ['a', 'b']); // 来源越界原样返回
const src = ['a', 'b', 'c'];
moveItem(src, 0, 2);
assert.deepEqual(src, ['a', 'b', 'c']);              // 入参不被修改

// ── decideActivation：鼠标立即激活，触摸需长按，移动超阈值取消 ─────
assert.equal(decideActivation({ pointerType: 'mouse', holdMs: 0, movedPx: 0 }), 'arm');
assert.equal(decideActivation({ pointerType: 'touch', holdMs: 100, movedPx: 0 }), 'pending');
assert.equal(decideActivation({ pointerType: 'touch', holdMs: 260, movedPx: 0 }), 'arm');
assert.equal(decideActivation({ pointerType: 'touch', holdMs: 260, movedPx: 12 }), 'cancel');
assert.equal(decideActivation({ pointerType: 'pen', holdMs: 260, movedPx: 0 }), 'arm');

// ── autoscrollStep：近边缘时向对应方向滚动且不超过上限，中间不动 ──
assert.equal(autoscrollStep(0, 0, 800), -8);      // 顶部：向上满速
assert.equal(autoscrollStep(800, 0, 800), 8);     // 底部：向下满速
assert.equal(autoscrollStep(400, 0, 800), 0);     // 中间：不动
assert.ok(autoscrollStep(30, 0, 800) < 0);        // 接近顶部：向上减速
assert.ok(Math.abs(autoscrollStep(30, 0, 800)) <= 8);
assert.ok(Math.abs(autoscrollStep(770, 0, 800)) <= 8);
assert.equal(autoscrollStep(-50, 0, 800), -8);    // 超出视口仍钳在上限

console.log('reorder core: all assertions passed');

// 弹层下滑关闭判定逻辑的断言脚本。
// 被测对象是真实代码（直接 import sheetSwipeCore.js）。
// 运行：cd frontend && node scripts/check-sheet-swipe.mjs
import assert from 'node:assert/strict';
import { decideRelease } from '../src/hooks/sheetSwipeCore.js';

// 小幅慢速：回弹
assert.equal(decideRelease({ dy: 10, velocityY: 0.1 }), 'settle');
// 超过距离阈值：关闭
assert.equal(decideRelease({ dy: 130, velocityY: 0.1 }), 'dismiss');
// 距离不够但速度够（快速甩动）：关闭
assert.equal(decideRelease({ dy: 40, velocityY: 0.8 }), 'dismiss');
// 内容没滚到顶：手势让位给内容滚动
assert.equal(decideRelease({ dy: 200, velocityY: 1, scrollTop: 80 }), 'ignore');
// 内容在顶部：正常判定
assert.equal(decideRelease({ dy: 130, velocityY: 0.1, scrollTop: 0 }), 'dismiss');
// 向上拖（负位移）：回弹
assert.equal(decideRelease({ dy: -50, velocityY: -0.5 }), 'settle');
// 自定义阈值
assert.equal(decideRelease({ dy: 90, velocityY: 0, distanceThreshold: 80 }), 'dismiss');

console.log('sheet swipe core: all assertions passed');

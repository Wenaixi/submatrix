// 指针重排的纯逻辑内核：无 React、无 DOM，node 断言脚本可直接测试。
// 改这里的规则必须同步 scripts/check-reorder-core.mjs 与 usePointerReorder 的注释。

/**
 * 把 list 中 from 位置的元素移动到 to 位置，返回新数组。
 * 目标越界钳制到合法范围；来源越界时原样返回副本；永远不修改入参。
 * @template T
 * @param {T[]} list
 * @param {number} from
 * @param {number} to
 * @returns {T[]}
 */
export function moveItem(list, from, to) {
  const copy = [...list];
  if (from < 0 || from >= copy.length) return copy;
  const target = Math.min(Math.max(to, 0), copy.length - 1);
  if (from === target) return copy;
  const [moved] = copy.splice(from, 1);
  copy.splice(target, 0, moved);
  return copy;
}

/**
 * 决定一次按下是否进入拖拽。
 * 鼠标立即生效；触摸与笔需要长按 250ms；任何指针移动超过 8px 都取消，
 * 这样手指在行上滑动时仍然是正常的页面滚动。
 * @param {{ pointerType: string, holdMs: number, movedPx: number }} input
 * @returns {'arm' | 'cancel' | 'pending'}
 */
export function decideActivation({ pointerType, holdMs, movedPx }) {
  if (movedPx > 8) return 'cancel';
  if (pointerType === 'mouse') return 'arm';
  return holdMs >= 250 ? 'arm' : 'pending';
}

/**
 * 拖拽到视口上下边缘时每帧的滚动步长（正数向下）。
 * 距边缘 edge 像素内线性加速到 maxStep，其余情况返回 0。
 */
export function autoscrollStep(pointerY, top, bottom, edge = 64, maxStep = 8) {
  if (pointerY < top + edge) {
    const ramp = Math.min(1, Math.max(0, 1 - (pointerY - top) / edge));
    return -Math.round(maxStep * ramp);
  }
  if (pointerY > bottom - edge) {
    const ramp = Math.min(1, Math.max(0, 1 - (bottom - pointerY) / edge));
    return Math.round(maxStep * ramp);
  }
  return 0;
}

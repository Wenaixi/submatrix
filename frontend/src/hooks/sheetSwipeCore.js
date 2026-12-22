// 弹层下滑关闭的纯判定逻辑：无 React、无 DOM，node 断言脚本可直接测试。
// 改这里的规则必须同步 scripts/check-sheet-swipe.mjs 与 useSheetSwipe 的注释。

/**
 * 手指松开时是否关闭弹层。
 * - 内容尚未滚到顶（scrollTop > 0）时让位给内容滚动，返回 ignore；
 * - 下拉距离超过阈值，或虽距离不足但速度够快（快速甩动），返回 dismiss；
 * - 其余情况回弹，返回 settle。
 * @param {{ dy: number, velocityY: number, scrollTop?: number, distanceThreshold?: number, velocityThreshold?: number }} input
 * @returns {'ignore' | 'dismiss' | 'settle'}
 */
export function decideRelease({ dy, velocityY, scrollTop = 0, distanceThreshold = 120, velocityThreshold = 0.5 }) {
  if (scrollTop > 0) return 'ignore';
  if (dy > distanceThreshold) return 'dismiss';
  if (velocityY > velocityThreshold) return 'dismiss';
  return 'settle';
}

import React, { useCallback, useEffect, useRef, useState } from 'react';
import { decideRelease } from './sheetSwipeCore';

/**
 * 弹层下滑关闭（B 档手势：只在弹层内部，主内容区不受影响）。
 *
 * 用法：
 *   const swipe = useSheetSwipe<HTMLDialogElement>({ panelRef: dialogRef, onDismiss: close, scrollRef });
 *   <dialog ref={dialogRef} className="sheet-swipe">
 *     <div {...swipe.handleProps} />   // 把手或标题栏
 *     <div ref={scrollBox}> ... </div>
 *   </dialog>
 *
 * 拖动位移与遮罩进度写在面板的 CSS 变量上（--sheet-offset / --sheet-progress），
 * 不逐帧 setState：1500 行的抽屉按 60fps 重渲染会卡，CSS 变量只触发样式重算。
 * 纯判定逻辑在 sheetSwipeCore.js，可用 node 断言脚本测试。
 */
export interface SheetSwipe {
  /** 展开到把手元素上；它自带 touch-action:none 与 pointer 处理器。 */
  handleProps: React.HTMLAttributes<HTMLElement>;
  /** 手势进行中（用于给面板加 grabbing 光标等）。 */
  active: boolean;
}

interface SwipeState {
  pointerId: number;
  startY: number;
  lastY: number;
  lastT: number;
  velocityY: number;
}

export function useSheetSwipe<T extends HTMLElement>(opts: {
  /** 弹层自身的 ref（调用方通常已有 dialogRef，不必再挂第二个 ref）。 */
  panelRef: React.RefObject<T | null>;
  onDismiss: () => void;
  /** 面板内部滚动区：未滚到顶时手势让位给内容滚动 */
  scrollRef?: React.RefObject<HTMLElement | null>;
  enabled?: boolean;
}): SheetSwipe {
  const { onDismiss, scrollRef, enabled = true, panelRef } = opts;
  const drag = useRef<SwipeState | null>(null);
  const [active, setActive] = useState(false);
  // 回调放 ref：拖动期间父组件重渲染不会换掉正在使用的处理器
  const onDismissRef = useRef(onDismiss);
  onDismissRef.current = onDismiss;

  /** 把位移写成 CSS 变量；负值钳到 0（向上拖不移动面板）。 */
  const applyProgress = (dy: number) => {
    const el = panelRef.current;
    if (!el) return;
    const clamped = Math.max(0, dy);
    el.style.setProperty('--sheet-offset', `${clamped}px`);
    el.style.setProperty('--sheet-progress', String(Math.min(1, clamped / 240)));
  };

  /** 清掉内联变量与类名，回到静止态。中断（Esc、弹层关闭、丢失捕获）也必须走到这里。 */
  const reset = useCallback(() => {
    const el = panelRef.current;
    if (el) {
      el.style.removeProperty('--sheet-offset');
      el.style.removeProperty('--sheet-progress');
      el.classList.remove('dragging');
    }
    drag.current = null;
    setActive(false);
  }, [panelRef]);

  // 弹层被外部关闭（Esc、按钮、遮罩）时把手可能已卸载，pointerup 永远收不到：
  // 由 enabled 变 false 兜底清掉位移变量，避免下次打开时面板带着旧位移出现。
  useEffect(() => {
    if (!enabled) reset();
  }, [enabled, reset]);

  const onPointerDown = (e: React.PointerEvent<HTMLElement>) => {
    if (!enabled) return;
    if (e.pointerType === 'mouse' && e.button !== 0) return;
    // 内容没滚到顶时不接管手势，避免和内部滚动打架
    if (scrollRef?.current && scrollRef.current.scrollTop > 0) return;
    drag.current = {
      pointerId: e.pointerId,
      startY: e.clientY,
      lastY: e.clientY,
      lastT: performance.now(),
      velocityY: 0,
    };
    try {
      e.currentTarget.setPointerCapture(e.pointerId);
    } catch {
      // 合成事件（自动化测试）没有真实活动指针，捕获会抛错；不影响元素上的后续事件
    }
    panelRef.current?.classList.add('dragging');
    setActive(true);
  };

  const onPointerMove = (e: React.PointerEvent<HTMLElement>) => {
    const d = drag.current;
    if (!d || e.pointerId !== d.pointerId) return;
    const now = performance.now();
    const dt = Math.max(1, now - d.lastT);
    d.velocityY = (e.clientY - d.lastY) / dt;
    d.lastY = e.clientY;
    d.lastT = now;
    applyProgress(e.clientY - d.startY);
  };

  const finish = (e: React.PointerEvent<HTMLElement>, canceled: boolean) => {
    const d = drag.current;
    if (!d || e.pointerId !== d.pointerId) return;
    const dy = Math.max(0, d.lastY - d.startY);
    const scrollTop = scrollRef?.current?.scrollTop ?? 0;
    // 取消（pointercancel）一律回弹，不关闭
    const decision = canceled ? 'settle' : decideRelease({ dy, velocityY: d.velocityY, scrollTop });
    reset();
    if (decision === 'dismiss') onDismissRef.current();
  };

  const handleProps: React.HTMLAttributes<HTMLElement> = {
    onPointerDown,
    onPointerMove,
    onPointerUp: (e) => finish(e, false),
    onPointerCancel: (e) => finish(e, true),
    // 元素被卸载或捕获被系统收回时唯一还会到达的事件
    onLostPointerCapture: () => reset(),
    // 触摸从把手开始时永远是手势候选，不会被浏览器判成滚动
    style: { touchAction: 'none', cursor: 'grab' },
  };

  return { handleProps, active };
}

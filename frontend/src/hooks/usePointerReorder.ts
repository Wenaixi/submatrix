import React, { useCallback, useEffect, useRef, useState } from 'react';
import { autoscrollStep, decideActivation } from '../views/groups/reorderCore';

/**
 * 指针重排：鼠标直接拖，触摸长按后拖；一套 Pointer Events 同时服务两者。
 * 纯判定逻辑在 views/groups/reorderCore.js，可用 node 断言脚本测试。
 *
 * 使用方式：行上标 data-reorder-row，把 gripProps(idx) 挂到拖拽把手上。
 * 把手必须带 touch-action: none（gripProps 会内联给出），否则触摸拖动会被当成滚动。
 */
export interface PointerReorder {
  draggingIdx: number | null;
  overIdx: number | null;
  gripProps: (idx: number) => React.HTMLAttributes<HTMLElement>;
}

interface DragState {
  from: number;
  pointerId: number;
  pointerType: string;
  startedAt: number;
  startX: number;
  startY: number;
  lastY: number;
  armed: boolean;
  holdTimer: number | null;
  raf: number | null;
  scroller: HTMLElement | null;
  rows: HTMLElement[];
}

/** 从把手向上找第一个可纵向滚动的祖先，作为边缘自动滚动的对象。 */
function findScrollParent(el: HTMLElement | null): HTMLElement | null {
  let cur = el?.parentElement ?? null;
  while (cur) {
    const s = getComputedStyle(cur);
    if (/(auto|scroll)/.test(s.overflowY) && cur.scrollHeight > cur.clientHeight) return cur;
    cur = cur.parentElement;
  }
  return null;
}

export function usePointerReorder(opts: {
  count: number;
  onCommit: (from: number, to: number) => void;
}): PointerReorder {
  const [draggingIdx, setDraggingIdx] = useState<number | null>(null);
  const [overIdx, setOverIdx] = useState<number | null>(null);
  const drag = useRef<DragState | null>(null);
  const overRef = useRef<number | null>(null);
  // 回调与数量放进 ref：拖拽期间父组件重渲染不会换掉正在使用的处理器
  const onCommitRef = useRef(opts.onCommit);
  onCommitRef.current = opts.onCommit;

  /** 根据指针纵坐标算目标行：越过某行中线即落在该行。 */
  const computeOver = (clientY: number): number | null => {
    const d = drag.current;
    if (!d || d.rows.length === 0) return null;
    for (let i = 0; i < d.rows.length; i++) {
      const r = d.rows[i].getBoundingClientRect();
      if (clientY < r.top + r.height / 2) return i;
    }
    return d.rows.length - 1;
  };

  const cleanup = useCallback(() => {
    const d = drag.current;
    if (d) {
      if (d.holdTimer !== null) window.clearTimeout(d.holdTimer);
      if (d.raf !== null) cancelAnimationFrame(d.raf);
    }
    drag.current = null;
    overRef.current = null;
    setDraggingIdx(null);
    setOverIdx(null);
  }, []);

  // 拖拽中按 Esc 取消，行顺序保持原样
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && drag.current?.armed) cleanup();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [cleanup]);

  // 卸载时清掉定时器与动画帧，避免对已卸载组件 setState
  useEffect(() => cleanup, [cleanup]);

  const tick = useCallback(() => {
    const d = drag.current;
    if (!d || !d.armed) return;
    if (d.scroller) {
      const rect = d.scroller.getBoundingClientRect();
      const step = autoscrollStep(d.lastY, rect.top, rect.bottom);
      if (step !== 0) d.scroller.scrollTop += step;
    }
    d.raf = requestAnimationFrame(tick);
  }, []);

  const arm = useCallback((d: DragState) => {
    d.armed = true;
    if (d.holdTimer !== null) { window.clearTimeout(d.holdTimer); d.holdTimer = null; }
    setDraggingIdx(d.from);
    overRef.current = d.from;
    setOverIdx(d.from);
    d.raf = requestAnimationFrame(tick);
  }, [tick]);

  const onPointerDown = (idx: number) => (e: React.PointerEvent<HTMLElement>) => {
    // 只响应主键；右键与中键不进入拖拽
    if (e.pointerType === 'mouse' && e.button !== 0) return;
    const el = e.currentTarget;
    const tbody = el.closest('tbody');
    const d: DragState = {
      from: idx,
      pointerId: e.pointerId,
      pointerType: e.pointerType,
      startedAt: performance.now(),
      startX: e.clientX,
      startY: e.clientY,
      lastY: e.clientY,
      armed: false,
      holdTimer: null,
      raf: null,
      scroller: findScrollParent(el),
      rows: tbody ? Array.from(tbody.querySelectorAll<HTMLElement>('tr[data-reorder-row]')) : [],
    };
    drag.current = d;
    try {
      el.setPointerCapture(e.pointerId);
    } catch {
      // 合成事件（自动化测试）没有真实活动指针，捕获会抛错；直接监听元素上的后续事件即可
    }
    if (decideActivation({ pointerType: d.pointerType, holdMs: 0, movedPx: 0 }) === 'arm') {
      arm(d);
    } else {
      d.holdTimer = window.setTimeout(() => {
        const cur = drag.current;
        if (!cur) return;
        const act = decideActivation({
          pointerType: cur.pointerType,
          holdMs: performance.now() - cur.startedAt,
          movedPx: 0,
        });
        if (act === 'arm') arm(cur);
      }, 250);
    }
  };

  const onPointerMove = (e: React.PointerEvent<HTMLElement>) => {
    const d = drag.current;
    if (!d || e.pointerId !== d.pointerId) return;
    d.lastY = e.clientY;
    if (!d.armed) {
      const movedPx = Math.abs(e.clientY - d.startY) + Math.abs(e.clientX - d.startX);
      const act = decideActivation({
        pointerType: d.pointerType,
        holdMs: performance.now() - d.startedAt,
        movedPx,
      });
      // 手指在长按阈值内滑走：放弃拖拽，交还给页面滚动
      if (act === 'cancel') cleanup();
      return;
    }
    e.preventDefault();
    const over = computeOver(e.clientY);
    if (over !== overRef.current) {
      overRef.current = over;
      setOverIdx(over);
    }
  };

  const onPointerUp = (e: React.PointerEvent<HTMLElement>) => {
    const d = drag.current;
    if (!d || e.pointerId !== d.pointerId) return;
    const to = overRef.current;
    if (d.armed && to !== null && to !== d.from) onCommitRef.current(d.from, to);
    cleanup();
  };

  const onPointerCancel = () => cleanup();

  const gripProps = useCallback((idx: number): React.HTMLAttributes<HTMLElement> => ({
    onPointerDown: onPointerDown(idx),
    onPointerMove,
    onPointerUp,
    onPointerCancel,
    // 长按在触屏上会弹系统菜单，拖拽把手不需要它
    onContextMenu: (e) => e.preventDefault(),
    // 把手自身不参与滚动：触摸从这里开始永远是拖拽候选，不会被浏览器判成滚动
    style: { touchAction: 'none', cursor: 'grab' },
  }), [arm, cleanup]); // eslint-disable-line react-hooks/exhaustive-deps -- 处理器只依赖 ref 与稳定回调

  return { draggingIdx, overIdx, gripProps };
}

import React, { useState, useRef, useEffect } from 'react';
import { HelpCircle, X } from 'lucide-react';

export interface InfoTooltipProps {
  /** 参数名，同时用于按钮的无障碍标签 */
  title: string;
  /** 这个参数做什么、怎么起作用，一两句白话 */
  text: string;
  /** 可选的一句实用提示，只在真有可操作的建议时才写 */
  hint?: string;
}

export const InfoTooltip: React.FC<InfoTooltipProps> = ({
  title,
  text,
  hint,
}) => {
  const [visible, setVisible] = useState(false);
  // 浮层用 position: fixed 按视口坐标定位，而不是 relative 父级里的 absolute。
  //
  // 此前是 absolute + z-index: 1000，被抽屉 body 的 overflow: hidden 裁掉左边一截：
  // absolute 子元素超出祖先的裁剪边界只会被裁，z-index 再高也画不出去。
  // fixed 相对视口定位，脱离所有祖先的 overflow 与层叠上下文，这是 Tooltip 的标准解法。
  const [coords, setCoords] = useState<{ top?: number; bottom?: number; left: number }>({ left: 0 });
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const tipRef = useRef<HTMLDivElement | null>(null);
  const timerRef = useRef<any>(null);
  const reactId = React.useId();

  const TIP_WIDTH = 270;
  const VIEWPORT_MARGIN = 8;

  // 视口边界碰撞检测：上下翻转 + 水平夹取到视口内。
  const updatePosition = () => {
    if (!triggerRef.current) return;
    const rect = triggerRef.current.getBoundingClientRect();
    const spaceAbove = rect.top;
    const spaceBelow = window.innerHeight - rect.bottom;

    // 水平：默认与触发按钮居中对齐，贴近左右边界时夹取
    let left = rect.left + rect.width / 2 - TIP_WIDTH / 2;
    left = Math.max(VIEWPORT_MARGIN, Math.min(left, window.innerWidth - TIP_WIDTH - VIEWPORT_MARGIN));

    // 垂直：上方空间不足且下方更宽裕时向下展开
    const openDownward = spaceAbove < 160 && spaceBelow > spaceAbove;
    if (openDownward) {
      setCoords({ top: rect.bottom + 6, left });
    } else {
      // 用 bottom 定位向上展开：浮层高度不定，用 bottom 才能贴着按钮底边
      setCoords({ bottom: window.innerHeight - rect.top + 6, left });
    }
  };

  // 滚动与缩放时重新定位。capture 阶段监听，能捕获抽屉内部滚动容器的滚动事件。
  useEffect(() => {
    if (!visible) return;
    const reposition = () => updatePosition();
    window.addEventListener('scroll', reposition, true);
    window.addEventListener('resize', reposition);
    return () => {
      window.removeEventListener('scroll', reposition, true);
      window.removeEventListener('resize', reposition);
    };
  }, [visible]);

  const showTooltip = () => {
    clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => {
      updatePosition();
      setVisible(true);
    }, 100);
  };

  const hideTooltip = () => {
    clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => {
      setVisible(false);
    }, 200);
  };

  const toggleClick = (e: React.MouseEvent) => {
    e.stopPropagation();
    if (!visible) updatePosition();
    setVisible(prev => !prev);
  };

  // 键盘路径：聚焦即展开、离焦即收起。
  // 只有 hover 的话键盘用户看不到说明，而 InfoTooltip 承载的是参数解释，
  // 属于必须可达的信息，不能只对鼠标用户开放。
  const focusShow = () => {
    clearTimeout(timerRef.current);
    updatePosition();
    setVisible(true);
  };
  // 浮层里有可聚焦的「关闭说明」按钮，Tab 从触发按钮移进浮层时先触发 blur。
  // 无条件收起会把浮层卸载掉，焦点只能退回 body，键盘用户每按一次 Tab 就丢位置；
  // 焦点落在浮层内部时不收起。
  const blurHide = (e: React.FocusEvent) => {
    clearTimeout(timerRef.current);
    if (e.relatedTarget && tipRef.current?.contains(e.relatedTarget as Node)) return;
    setVisible(false);
  };

  // 浮层的 id 用于按钮的 aria-describedby，让读屏在聚焦时能把说明读出来。
  // 用 React.useId 稳定生成：此前每次渲染随机拼新 id，aria-describedby 与浮层 id 对不齐。
  const tooltipId = `tooltip-${reactId.replace(/:/g, '')}-${title.replace(/\s+/g, '-')}`;

  // 点击外部自动关闭
  useEffect(() => {
    const handleOutsideClick = (e: MouseEvent) => {
      if (triggerRef.current && !triggerRef.current.contains(e.target as Node)) {
        setVisible(false);
      }
    };
    if (visible) {
      document.addEventListener('mousedown', handleOutsideClick);
    }
    return () => {
      document.removeEventListener('mousedown', handleOutsideClick);
    };
  }, [visible]);

  return (
    <span style={{ position: 'relative', display: 'inline-flex', alignItems: 'center', marginLeft: '4px' }}>
      <button
        ref={triggerRef}
        type="button"
        onClick={toggleClick}
        onMouseEnter={showTooltip}
        onMouseLeave={hideTooltip}
        onFocus={focusShow}
        onBlur={blurHide}
        aria-label={`说明: ${title}`}
        aria-describedby={visible ? tooltipId : undefined}
        style={{
          background: 'transparent',
          border: 'none',
          padding: '2px',
          margin: 0,
          cursor: 'pointer',
          display: 'inline-flex',
          alignItems: 'center',
          justifyContent: 'center',
          color: visible ? 'var(--text-primary)' : 'var(--text-secondary)',
          opacity: visible ? 1 : 0.65,
          transition: 'all 0.15s ease',
          verticalAlign: 'middle',
          borderRadius: '50%'
        }}
      >
        <HelpCircle size={12} strokeWidth={2} aria-hidden="true" />
      </button>

      {visible && (
        <div
          ref={tipRef}
          id={tooltipId}
          role="tooltip"
          onMouseEnter={() => clearTimeout(timerRef.current)}
          onMouseLeave={hideTooltip}
          style={{
            position: 'fixed',
            ...(coords.top !== undefined ? { top: coords.top } : { bottom: coords.bottom }),
            left: coords.left,
            width: `${TIP_WIDTH}px`,
            maxWidth: `calc(100vw - ${VIEWPORT_MARGIN * 2}px)`,
            background: 'var(--surface-0)',
            color: 'var(--text-primary)',
            border: '1px solid var(--border-black)',
            boxShadow: '0 4px 18px rgba(0, 0, 0, 0.16)',
            padding: '10px 12px',
            fontSize: '11px',
            lineHeight: 1.5,
            zIndex: 1000,
            pointerEvents: 'auto',
            textAlign: 'left'
          }}
        >
          {/* 标题 */}
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', borderBottom: '1px solid var(--border)', paddingBottom: '6px', marginBottom: '6px' }}>
            <span style={{ fontWeight: 600, fontSize: '12px', color: 'var(--text-primary)' }}>
              {title}
            </span>
            <button
              type="button"
              // 按下鼠标会先抢走焦点触发上面的 blurHide，这里拦住，让点击正常生效
              onMouseDown={(e) => e.preventDefault()}
              onClick={(e) => { e.stopPropagation(); setVisible(false); triggerRef.current?.focus(); }}
              aria-label={`关闭说明：${title}`}
              style={{ background: 'transparent', border: 'none', padding: '1px', cursor: 'pointer', color: 'var(--text-secondary)' }}
            >
              <X size={11} aria-hidden="true" />
            </button>
          </div>

          <div style={{ marginBottom: hint ? '6px' : 0, color: 'var(--text-primary)' }}>
            {text}
          </div>

          {hint && (
            <div style={{ color: 'var(--text-secondary)', fontSize: '10.5px' }}>
              {hint}
            </div>
          )}
        </div>
      )}
    </span>
  );
};

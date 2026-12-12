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
  const [position, setPosition] = useState<'top' | 'bottom'>('top');
  const [align, setAlign] = useState<'center' | 'left' | 'right'>('center');
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const tipRef = useRef<HTMLDivElement | null>(null);
  const timerRef = useRef<any>(null);

  // 视口边界碰撞检测，确保浮层不被屏幕边缘裁切
  const updatePosition = () => {
    if (!triggerRef.current) return;
    const rect = triggerRef.current.getBoundingClientRect();
    const spaceAbove = rect.top;
    const spaceBelow = window.innerHeight - rect.bottom;

    // 默认上方，如果上方空间小于 160px 且下方空间充裕，自动向下翻转
    if (spaceAbove < 160 && spaceBelow > spaceAbove) {
      setPosition('bottom');
    } else {
      setPosition('top');
    }

    // 水平方向：靠右边界时向左对齐，靠左边界时向右对齐
    if (rect.left < 140) {
      setAlign('left');
    } else if (window.innerWidth - rect.right < 140) {
      setAlign('right');
    } else {
      setAlign('center');
    }
  };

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
  const tooltipId = `tooltip-${title.replace(/\s+/g, '-')}-${Math.random().toString(36).slice(2, 8)}`;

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
            position: 'absolute',
            [position === 'top' ? 'bottom' : 'top']: 'calc(100% + 6px)',
            ...(align === 'center'
              ? { left: '50%', transform: 'translateX(-50%)' }
              : align === 'left'
              ? { left: 0 }
              : { right: 0 }),
            width: '270px',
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
              onClick={(e) => { e.stopPropagation(); setVisible(false); }}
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

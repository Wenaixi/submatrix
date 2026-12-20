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
  // 关闭时把焦点送回触发钮会再触发一次 focus：不压住就会立刻重开浮层。
  const suppressFocusShow = useRef(false);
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
      // 焦点在浮层内（如刚 Tab 到「关闭说明」）时不卸载：卸载会把焦点丢回 body，
      // 与 blurHide 的保留判据一致。鼠标离开只表示不再悬停，不代表要收起。
      if (tipRef.current?.contains(document.activeElement)) return;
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
  //
  // 但触屏点「?」的事件序是 mouseenter → focus → click：focus 若直接展开，
  // 紧随其后的 click 取反会把首点净关掉（Android Chromium 实测；iOS 不聚焦，
  // 所以只在 Android 上坏）。因此只在键盘聚焦（:focus-visible）时展开，
  // 指针聚焦交给 click 决定。
  const focusShow = () => {
    if (suppressFocusShow.current) return;
    const el = triggerRef.current;
    let focusVisible = true;
    try {
      focusVisible = !!el && el.matches(':focus-visible');
    } catch {
      // 旧浏览器不认该选择器：退回「聚焦即展开」，保住键盘可达性。
    }
    if (!focusVisible) return;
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
  // 浮层自己的 focusout（React 的 onBlur 会冒泡）：Tab 从浮层离开时焦点既不在
  // 浮层也不在触发钮，必须收起——否则浮层留着，Esc 又因焦点已离开而失效。
  const tipBlurHide = (e: React.FocusEvent) => {
    clearTimeout(timerRef.current);
    const next = e.relatedTarget as Node | null;
    if (next && (tipRef.current?.contains(next) || triggerRef.current?.contains(next))) return;
    setVisible(false);
  };

  // 浮层的 id 用于按钮的 aria-describedby，让读屏在聚焦时能把说明读出来。
  // 用 React.useId 稳定生成：此前每次渲染随机拼新 id，aria-describedby 与浮层 id 对不齐。
  const tooltipId = `tooltip-${reactId.replace(/:/g, '')}-${title.replace(/\s+/g, '-')}`;

  // 关闭浮层并把焦点送回触发钮。卸载路径只清定时器、不回焦（回焦会抢别的焦点）。
  const closeAndRefocus = () => {
    clearTimeout(timerRef.current);
    suppressFocusShow.current = true;
    setVisible(false);
    triggerRef.current?.focus();
    // focus 事件同步派发，下一拍即可解除抑制；定时器兜住「本来就没失焦」的情形。
    setTimeout(() => { suppressFocusShow.current = false; }, 0);
  };

  // 卸载时清掉未触发的显隐定时器，避免卸载后 setState。
  useEffect(() => () => clearTimeout(timerRef.current), []);

  // 点击外部自动关闭；浮层本身内的点击不算外部（里面的关闭按钮要能正常工作）。
  useEffect(() => {
    // Escape 关闭并回焦：键盘路径关闭浮层后焦点不能留在已卸载的节点上。
    // 仅当焦点在 trigger 或浮层内时才处理：hover 已可见但焦点在他处时按 Esc
    // 不应被本组件抢去回焦（那是给别处的 Esc）。外部点击只关不回焦保持不变。
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      const target = e.target as Node | null;
      const active = document.activeElement as Node | null;
      const inTrigger = !!triggerRef.current && (!!target && triggerRef.current.contains(target) || !!active && triggerRef.current.contains(active));
      const inTip = !!tipRef.current && (!!target && tipRef.current.contains(target) || !!active && tipRef.current.contains(active));
      if (!inTrigger && !inTip) {
        // 焦点已不在浮层里（如 Tab 离开后）：仍要能收起，但不拦截事件、不回焦，
        // 这一下 Esc 可能属于别处（抽屉/对话框），本组件只顺手关掉自己的浮层。
        clearTimeout(timerRef.current);
        setVisible(false);
        return;
      }
      e.preventDefault();
      e.stopPropagation();
      closeAndRefocus();
    };
    const handleOutsideClick = (e: MouseEvent) => {
      const target = e.target as Node;
      if (tipRef.current?.contains(target)) return;
      if (triggerRef.current && !triggerRef.current.contains(target)) {
        // 外部点击只关闭、不回焦：用户点的是别处元素，焦点应落去向处；
        // Esc 与关闭钮才走 closeAndRefocus 把焦点送回触发钮。
        clearTimeout(timerRef.current);
        setVisible(false);
      }
    };
    if (visible) {
      document.addEventListener('mousedown', handleOutsideClick);
      document.addEventListener('keydown', handleKeyDown);
    }
    return () => {
      document.removeEventListener('mousedown', handleOutsideClick);
      document.removeEventListener('keydown', handleKeyDown);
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
        aria-expanded={visible}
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
        // 取舍（r8frontui-1）：浮层主语义用 role=tooltip 而非 dialog——内容是触发钮的说明文本，
        // 经 aria-describedby 关联，读屏聚焦时可读到；tooltip 规范上不承载焦点元素，而浮层内
        // 的「关闭说明」钮是键盘用户必须能 Tab 到的关闭入口，故保留为可聚焦按钮：它不进
        // tooltip 描述文本（读屏朗读说明时不会把按钮名混进去），仅靠自身 aria-label 命名；
        // 触发钮 blur 时若焦点落在该按钮上不收起（见 blurHide），按钮可达性优先于
        // tooltip「不可交互」的纯形态。若以后改原生 Popover 可连此取舍一并去掉。
        <div
          ref={tipRef}
          id={tooltipId}
          role="tooltip"
          // 触屏点浮层正文时，浏览器会先把焦点从触发钮移走并触发 blurHide，
          // 表现为「点一下说明就消失」。按下阶段拦住默认行为，焦点留在原处。
          onPointerDown={(e) => e.preventDefault()}
          onMouseDown={(e) => e.preventDefault()}
          onBlur={tipBlurHide}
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
              onClick={(e) => { e.stopPropagation(); closeAndRefocus(); }}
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

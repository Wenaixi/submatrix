import React, { useEffect, useState } from 'react';
import { Minus, Plus } from 'lucide-react';

interface NumericSpinnerProps {
  value: number;
  onChange: (next: number) => void;
  min?: number;
  placeholder?: string;
  width?: number;
  // 表格行内使用时没有可见标签，必须提供可访问名称
  ariaLabel?: string;
}

// 受控数字微调器：不自己做落库，落库时机由使用方决定。
// 左右按钮以 1 为步长（以当前文本草稿解析值为基，未失焦的输入不丢弃）；
// 输入框允许直接键入，非法输入保留原值、低于 min 时钳到 min（既有语义不变）。
export const NumericSpinner: React.FC<NumericSpinnerProps> = ({ value, onChange, min = 0, placeholder, width = 84, ariaLabel }) => {
  const clamp = (n: number) => (Number.isFinite(n) && n >= min ? n : min);
  // 输入中间态（空串、单独的负号）不能立刻钳制：受控 input 每键回写会让「-1」变成
  // -999、「清空」变成 min，并随「保存配置」落进 config.yaml。草稿只在失焦时提交。
  const [text, setText] = useState(String(value));
  // 外部改动（拖拽/键盘重排会重编号优先级）时同步草稿
  useEffect(() => { setText(String(value)); }, [value]);
  // 步进基值：当前文本草稿的解析值，草稿为空/非法时回退 prop value（F-10）
  const parsedDraft = (): number | null => {
    const raw = text.trim();
    if (raw === '') return null;
    const n = parseInt(raw, 10);
    return Number.isFinite(n) ? n : null;
  };
  const stepBase = parsedDraft() ?? value;
  const step = (delta: number) => {
    const next = clamp(stepBase + delta);
    setText(String(next));
    if (next !== value) onChange(next);
  };
  // 提交草稿：失焦与 Enter 共用同一路径（F-10）
  const commit = () => {
    const raw = text.trim();
    // 清空时保留上一个有效值，不写 min：-999 这种脏值不该由一次退格产生
    if (raw === '') { setText(String(value)); return; }
    const n = parseInt(raw, 10);
    const next = Number.isFinite(n) ? clamp(n) : value;
    setText(String(next));
    if (next !== value) onChange(next);
  };
  return (
    <div style={{ display: 'inline-flex', alignItems: 'stretch', border: '1px solid var(--border)', background: 'var(--surface-1)', width }}>
      <button
        type="button"
        onClick={() => step(-1)}
        disabled={stepBase <= min}
        style={{ padding: '0 6px', border: 'none', background: 'transparent', color: 'var(--text-secondary)', cursor: stepBase <= min ? 'not-allowed' : 'pointer' }}
        aria-label="减小"
      >
        <Minus size={12} aria-hidden="true" />
      </button>
      <input
        type="text"
        inputMode="numeric"
        pattern="-?[0-9]*"
        aria-label={ariaLabel}
        value={text}
        placeholder={placeholder}
        onChange={(e) => setText(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); commit(); } }}
        style={{ width: '100%', minInlineSize: 0, border: 'none', background: 'transparent', textAlign: 'center', fontFamily: 'var(--font-mono)', fontSize: '12px' }}
      />
      <button
        type="button"
        onClick={() => step(1)}
        style={{ padding: '0 6px', border: 'none', background: 'transparent', color: 'var(--text-secondary)', cursor: 'pointer' }}
        aria-label="增大"
      >
        <Plus size={12} aria-hidden="true" />
      </button>
    </div>
  );
};

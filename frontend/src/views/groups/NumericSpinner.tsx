import React from 'react';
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
// 左右按钮以 1 为步长；输入框允许直接键入，非法输入回退到 min。
export const NumericSpinner: React.FC<NumericSpinnerProps> = ({ value, onChange, min = 0, placeholder, width = 84, ariaLabel }) => {
  const clamp = (n: number) => (Number.isFinite(n) && n >= min ? n : min);
  return (
    <div style={{ display: 'inline-flex', alignItems: 'stretch', border: '1px solid var(--border)', background: 'var(--surface-1)', width }}>
      <button
        type="button"
        onClick={() => onChange(clamp(value - 1))}
        disabled={value <= min}
        style={{ padding: '0 6px', border: 'none', background: 'transparent', color: 'var(--text-secondary)', cursor: value <= min ? 'not-allowed' : 'pointer' }}
        aria-label="减小"
      >
        <Minus size={12} aria-hidden="true" />
      </button>
      <input
        type="text"
        inputMode="numeric"
        pattern="-?[0-9]*"
        aria-label={ariaLabel}
        value={Number.isFinite(value) ? value : min}
        placeholder={placeholder}
        onChange={(e) => {
          const raw = e.target.value;
          if (raw === '') { onChange(min); return; }
          const n = parseInt(raw, 10);
          onChange(clamp(n));
        }}
        style={{ width: '100%', minInlineSize: 0, border: 'none', background: 'transparent', textAlign: 'center', fontFamily: 'var(--font-mono)', fontSize: '12px' }}
      />
      <button
        type="button"
        onClick={() => onChange(clamp(value + 1))}
        style={{ padding: '0 6px', border: 'none', background: 'transparent', color: 'var(--text-secondary)', cursor: 'pointer' }}
        aria-label="增大"
      >
        <Plus size={12} aria-hidden="true" />
      </button>
    </div>
  );
};

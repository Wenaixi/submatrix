import React from 'react';

interface SwitchProps {
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  label?: string;
  // 没有可见文字标签时（例如表格行内的开关），必须提供可访问名称
  ariaLabel?: string;
}

export const Switch: React.FC<SwitchProps> = ({ checked, onChange, disabled, label, ariaLabel }) => {
  return (
    <label className="switch-label" style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', cursor: disabled ? 'not-allowed' : 'pointer', userSelect: 'none' }}>
      <span className="switch-wrap">
        <input
          type="checkbox"
          checked={checked}
          disabled={disabled}
          aria-label={ariaLabel}
          // 显式声明为开关而非普通复选框，读屏会播报「开/关」而不是「已勾选」。
          // aria-checked 虽可由 checked 隐式推导，这里写出以免被某些辅助技术漏掉。
          role="switch"
          aria-checked={checked}
          onChange={(e) => onChange(e.target.checked)}
        />
        <span className="switch-track">
          <span className="switch-thumb" />
        </span>
      </span>
      {label && <span style={{ fontSize: '13px', color: checked ? 'var(--text-primary)' : 'var(--text-secondary)' }}>{label}</span>}
    </label>
  );
};

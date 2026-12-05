/**
 * ThemeSwitch —— 三态主题切换（浅色 / 深色 / 跟随系统）
 *
 * 用三段式分段控件而不是一个来回翻的按钮：
 * 「自动」不是浅色和深色的中间态，而是第三种明确的选择，
 * 用按钮翻页永远表达不了它。三段控件让三个选项同时可见，
 * 当前选中项一目了然。
 *
 * 无障碍：整体作为一个单选组（radiogroup），方向键可在段间移动，
 * 与原生单选组的行为一致。
 */
import { KeyboardEvent } from 'react'
import { Monitor, Moon, Sun } from 'lucide-react'
import { ThemePreference, THEME_LABELS } from '../auth/theme'

const ORDER: ThemePreference[] = ['light', 'auto', 'dark']

const ICONS: Record<ThemePreference, typeof Sun> = {
  light: Sun,
  auto: Monitor,
  dark: Moon,
}

interface ThemeSwitchProps {
  value: ThemePreference
  onChange: (next: ThemePreference) => void
  /** 紧凑模式：用于登录页等空间有限处 */
  compact?: boolean
}

export function ThemeSwitch({ value, onChange, compact = false }: ThemeSwitchProps) {
  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const idx = ORDER.indexOf(value)
    if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
      e.preventDefault()
      onChange(ORDER[(idx + 1) % ORDER.length])
    } else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
      e.preventDefault()
      onChange(ORDER[(idx - 1 + ORDER.length) % ORDER.length])
    }
  }

  return (
    <div
      className={`theme-switch${compact ? ' is-compact' : ''}`}
      role="radiogroup"
      aria-label="主题"
      tabIndex={0}
      onKeyDown={onKeyDown}
    >
      {ORDER.map(id => {
        const Icon = ICONS[id]
        const active = value === id
        return (
          <button
            key={id}
            type="button"
            role="radio"
            aria-checked={active}
            title={THEME_LABELS[id]}
            className={`theme-switch-item${active ? ' is-active' : ''}`}
            onClick={() => onChange(id)}
          >
            <Icon size={compact ? 14 : 15} aria-hidden="true" />
            {!compact && <span>{THEME_LABELS[id]}</span>}
          </button>
        )
      })}
    </div>
  )
}

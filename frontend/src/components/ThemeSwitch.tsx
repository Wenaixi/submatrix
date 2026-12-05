/**
 * ThemeSwitch —— 三态主题切换的圆形按钮
 *
 * 为什么是圆按钮而不是三段式长条：
 * 三段式在侧栏顶栏里占横向空间，且视觉上像三个独立开关，与其它图标按钮不同类。
 * 圆按钮与附近的图标按钮（GitHub、检测）同一形态，点一下循环切换三种状态，
 * 当前状态用图标本身表达 —— 不需要额外的文字或高亮块。
 *
 * 三态的循环顺序：浅色 → 跟随系统 → 深色 → 浅色。
 * 「跟随系统」用显示器图标，与太阳、月亮并列时语义清楚。
 *
 * 无障碍：用 aria-label 播报当前状态与下一次会切到什么，
 * 键盘可直接空格/回车触发（原生 button 已支持）。
 */
import { ThemePreference, THEME_LABELS } from '../auth/theme'

const ORDER: ThemePreference[] = ['light', 'auto', 'dark']

/** 三态的图标。内联 SVG 而非图标库：只有三个，且需要 18px 下依然清晰。 */
function SunIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
         strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="12" cy="12" r="4" />
      <path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" />
    </svg>
  )
}

function AutoIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
         strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="2" y="4" width="20" height="13" rx="2" />
      <path d="M8 21h8M12 17v4" />
    </svg>
  )
}

function MoonIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
         strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
    </svg>
  )
}

const ICONS: Record<ThemePreference, () => JSX.Element> = {
  light: SunIcon,
  auto: AutoIcon,
  dark: MoonIcon,
}

interface ThemeSwitchProps {
  value: ThemePreference
  onChange: (next: ThemePreference) => void
  /** 紧凑模式保留兼容，圆按钮本身尺寸已固定 */
  compact?: boolean
}

export function ThemeSwitch({ value, onChange }: ThemeSwitchProps) {
  const next = ORDER[(ORDER.indexOf(value) + 1) % ORDER.length]
  const Icon = ICONS[value]

  return (
    <button
      type="button"
      className="theme-square"
      onClick={() => onChange(next)}
      title={`当前：${THEME_LABELS[value]}，点击切换为${THEME_LABELS[next]}`}
      aria-label={`主题：${THEME_LABELS[value]}。点击切换为${THEME_LABELS[next]}`}
    >
      <Icon />
    </button>
  )
}

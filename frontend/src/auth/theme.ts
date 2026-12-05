/**
 * 主题管理：三态（浅色 / 深色 / 跟随系统）。
 *
 * 为什么要三态而不是简单开关：白天用浅色、晚上用深色是多数人的习惯，
 * 但手动切换后忘了切回来，第二天打开就是刺眼的深色。多一个「自动」
 * 让偏好交给系统，用户不必记得来回切。
 *
 * 分工：
 * - 偏好值（"light" | "dark" | "auto"）存在 localStorage，代表用户的选择
 * - 实际生效的主题由偏好 + 系统设置共同决定，写到 html[data-theme]
 * - 「自动」下必须监听系统变化，否则用户在系统里切了深浅，页面不会跟随
 */

export type ThemePreference = 'light' | 'dark' | 'auto'
/** 实际渲染的主题，只有两种 */
export type EffectiveTheme = 'light' | 'dark'

const KEY = 'submatrix_theme'
const LEGACY_KEY = 'scp_theme'
const DARK_QUERY = '(prefers-color-scheme: dark)'

/** 读取用户偏好。旧数据只有 light/dark，迁移时保持原样；没存过则默认「跟随系统」。 */
export function readPreference(): ThemePreference {
  try {
    const v = localStorage.getItem(KEY)
    if (v === 'light' || v === 'dark' || v === 'auto') return v
    // 迁移旧键：较早的登录页把偏好写在 scp_theme
    const legacy = localStorage.getItem(LEGACY_KEY)
    if (legacy === 'light' || legacy === 'dark' || legacy === 'auto') {
      localStorage.setItem(KEY, legacy)
      return legacy
    }
  } catch {
    // 隐私模式下 localStorage 不可读，按「跟随系统」处理
  }
  return 'auto'
}

/** 系统当前是深色还是浅色 */
export function systemTheme(): EffectiveTheme {
  return window.matchMedia?.(DARK_QUERY).matches ? 'dark' : 'light'
}

/** 把偏好折算成实际主题 */
export function resolveTheme(pref: ThemePreference): EffectiveTheme {
  return pref === 'auto' ? systemTheme() : pref
}

/** 写入实际主题，触发 CSS 变量切换 */
export function applyTheme(t: EffectiveTheme) {
  document.documentElement.setAttribute('data-theme', t)
}

/** 保存偏好并立即应用。会同步到服务端，让分享页等其它入口跟随。 */
export function savePreference(pref: ThemePreference) {
  try {
    localStorage.setItem(KEY, pref)
  } catch {
    // 写不进去只影响下次打开，当前页面已生效
  }
  applyTheme(resolveTheme(pref))
  syncPreferenceToServer(pref)
}

/**
 * 把偏好推给服务端。
 *
 * 分享页面向未登录访客，POST /admin/theme 必然 401。虽然失败会被 catch
 * 吞掉、本地照样生效，但每次切换都在服务端访问日志里留下一条 401，
 * 既污染审计记录也没有意义。所以分享页不调用这个函数。
 */
export function syncPreferenceToServer(pref: ThemePreference) {
  fetch('/admin/theme', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ theme: pref }),
  }).catch(() => {})
}

/**
 * 监听系统主题变化，返回取消订阅函数。
 *
 * 只在偏好为「auto」时把新值写进 data-theme —— 用户手动选了浅色，
 * 不该因为系统切到深色就被覆盖。调用方负责判断当前偏好。
 */
export function watchSystemTheme(onChange: (t: EffectiveTheme) => void): () => void {
  const mq = window.matchMedia?.(DARK_QUERY)
  if (!mq) return () => {}
  const handler = (e: MediaQueryListEvent) => onChange(e.matches ? 'dark' : 'light')
  mq.addEventListener('change', handler)
  return () => mq.removeEventListener('change', handler)
}

/** 三态的展示文案，主应用与登录页共用，保证措辞一致 */
export const THEME_LABELS: Record<ThemePreference, string> = {
  light: '浅色',
  dark: '深色',
  auto: '跟随系统',
}

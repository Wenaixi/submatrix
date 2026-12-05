/**
 * 主题读写。
 *
 * 项目里曾并存两个键：主应用用 submatrix_theme，登录页用 scp_theme，
 * 导致在登录页切换主题后进入主界面不会跟随。此处统一读写 submatrix_theme，
 * 并顺带读取一次旧键做迁移，让已有用户的偏好不丢。
 */

export type Theme = 'light' | 'dark'

const KEY = 'submatrix_theme'
const LEGACY_KEY = 'scp_theme'

export function readTheme(): Theme {
  try {
    const v = localStorage.getItem(KEY)
    if (v === 'light' || v === 'dark') return v
    // 迁移旧键：登录页历史版本写的是 scp_theme
    const legacy = localStorage.getItem(LEGACY_KEY)
    if (legacy === 'light' || legacy === 'dark') {
      localStorage.setItem(KEY, legacy)
      return legacy
    }
  } catch {
    // 隐私模式下 localStorage 可能不可读，退回系统偏好
  }
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

export function applyTheme(t: Theme) {
  document.documentElement.setAttribute('data-theme', t)
}

export function saveTheme(t: Theme) {
  applyTheme(t)
  try {
    localStorage.setItem(KEY, t)
  } catch {
    // 写不进去只影响下次打开，当前页面已经生效
  }
  // 已登录时同步到服务端，让分享页等其它入口跟随；未登录会 401，属预期
  fetch('/admin/theme', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ theme: t }),
  }).catch(() => {})
}

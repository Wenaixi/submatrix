/**
 * LoginPage —— 账号密码登录
 *
 * 网络与安全分支逐条沿用原 login.js 的行为：
 * 401 清空密码并聚焦、429 提示限流与等待时长、503 提示凭据未加载、
 * needSetup 跳初始化页、登录成功后仅允许站内相对路径跳转（防开放重定向）。
 */
import { FormEvent, useEffect, useMemo, useRef, useState } from 'react'
import { AuthShell } from './AuthShell'
import { ThemeSwitch } from '../components/ThemeSwitch'
import {
  ThemePreference,
  applyTheme,
  readPreference,
  resolveTheme,
  savePreference,
  watchSystemTheme,
} from './theme'

/** 校验跳转目标是否安全：仅允许同源相对路径，拒绝协议相对与反斜杠绕过 */
function safeRedirect(raw: string | null): string {
  const fallback = '/admin'
  if (!raw) return fallback
  if (raw.startsWith('//') || raw.startsWith('\\')) return fallback
  try {
    const u = new URL(raw, window.location.origin)
    return u.origin === window.location.origin ? raw : fallback
  } catch {
    return fallback
  }
}

export function LoginPage() {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [version, setVersion] = useState('')
  const [themePref, setThemePref] = useState<ThemePreference>(() => readPreference())

  const userRef = useRef<HTMLInputElement>(null)
  const passRef = useRef<HTMLInputElement>(null)

  // 登录页也要跟随主题偏好；「自动」时监听系统变化
  useEffect(() => {
    applyTheme(resolveTheme(themePref))
    if (themePref !== 'auto') return
    return watchSystemTheme(t => applyTheme(t))
  }, [themePref])

  useEffect(() => {
    savePreference(themePref)
  }, [themePref])

  const redirectTarget = useMemo(
    () => safeRedirect(new URLSearchParams(window.location.search).get('redirect')),
    []
  )

  useEffect(() => {
    userRef.current?.focus()
  }, [])

  // 版本号仅作展示；取不到时保持空白，不打断登录流程
  useEffect(() => {
    let live = true
    const ctrl = new AbortController()
    const timer = setTimeout(() => ctrl.abort(), 15000)
    fetch('/admin/version', { signal: ctrl.signal })
      .then(r => r.json())
      .then(d => {
        if (live && d && d.version) setVersion(String(d.version))
      })
      .catch(() => {
        /* 版本号取不到不影响登录 */
      })
        .then(
          () => clearTimeout(timer),
          () => clearTimeout(timer),
        )
    return () => {
      live = false
      ctrl.abort()
    }
  }, [])

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return

    const name = username.trim()
    if (!name || !password) {
      setError('请填写用户名和密码')
      return
    }

    setBusy(true)
    setError('')

    const ctrl = new AbortController()
    const timer = setTimeout(() => ctrl.abort(), 15000)
    try {
      const resp = await fetch('/api/auth/login', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'same-origin',
        body: JSON.stringify({ username: name, password }),
        signal: ctrl.signal,
      })

      // 每个失败分支都给用户一句可行动的说明，不用泛化的「登录失败」
      if (resp.status === 401) {
        setError('用户名或密码错误')
        setPassword('')
        passRef.current?.focus()
        return
      }
      if (resp.status === 429) {
        // 限流窗口 5 次 / 10 分钟。必须说明等待时长，否则用户会继续重试而不断刷新冷却起点
        setError('尝试次数过多，请 5 分钟后再试（上限 5 次 / 10 分钟）')
        setPassword('')
        passRef.current?.focus()
        return
      }
      if (resp.status === 503) {
        setError('凭据未加载，请检查服务端日志')
        return
      }
      if (!resp.ok) {
        setError(`登录失败（${resp.status}）`)
        return
      }

      const data = await resp.json()

      // 首次登录必须先设置管理员账号
      if (data.needSetup) {
        window.location.replace('/setup')
        return
      }

      window.location.replace(redirectTarget)
    } catch {
      setError('网络请求失败')
    } finally {
      clearTimeout(timer)
      setBusy(false)
    }
  }

  return (
    <AuthShell
      title="SubMatrix"
      subtitle="订阅检测与分发管理"
      footer={version || undefined}
      topRight={<ThemeSwitch value={themePref} onChange={setThemePref} />}
    >
      <form className="auth-form" onSubmit={submit} noValidate>
        <div className="auth-field">
          <label htmlFor="username">用户名</label>
          <input
            ref={userRef}
            id="username"
            type="text"
            autoComplete="username"
            value={username}
            onChange={e => setUsername(e.target.value)}
            onKeyDown={e => {
              // 用户名框回车前进到密码框，符合表单习惯
              if (e.key === 'Enter') {
                e.preventDefault()
                passRef.current?.focus()
              }
            }}
          />
        </div>

        <div className="auth-field">
          <label htmlFor="password">密码</label>
          <input
            ref={passRef}
            id="password"
            type={showPassword ? 'text' : 'password'}
            autoComplete="current-password"
            value={password}
            onChange={e => setPassword(e.target.value)}
          />
        </div>

        <label className="auth-check">
          <input
            type="checkbox"
            checked={showPassword}
            onChange={e => setShowPassword(e.target.checked)}
          />
          显示密码
        </label>

        {error && (
          <div className="auth-error" role="alert">
            {error}
          </div>
        )}

        <button className="auth-submit" type="submit" disabled={busy}>
          {busy ? '验证中…' : '进入控制台'}
        </button>
      </form>
    </AuthShell>
  )
}

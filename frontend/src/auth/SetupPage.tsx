/**
 * SetupPage —— 首次初始化管理员账号
 *
 * 沿用原 login.js 的 doSetup 行为：校验用户名非空、两次密码一致、长度至少 12 位
 * （与服务端 app/auth.go 的 MinPasswordLength 一致，前端不再先于服务端放行 8-11 位）；
 * 401 说明会话失效并跳回登录页；成功后提示改密码并用新密码重新登录。
 *
 * 密码强度条与生成强密码是原页面已有的便利功能，保留。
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

/** 密码强度：长度、字母数字混合、是否含符号，四档各占 25% */
function strengthOf(v: string): number {
  let score = 0
  if (v.length >= 8) score++
  if (v.length >= 12) score++
  if (/[A-Za-z]/.test(v) && /[0-9]/.test(v)) score++
  if (/[^A-Za-z0-9]/.test(v)) score++
  return score
}

/** 生成 16 位随机密码。纯前端便利功能，用于让用户拿到一个足够熵的值。 */
function generatePassword(): string {
  const chars = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789'
  const arr = new Uint8Array(16)
  crypto.getRandomValues(arr)
  let out = ''
  for (let i = 0; i < arr.length; i++) out += chars[arr[i] % chars.length]
  return out
}

export function SetupPage() {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [themePref, setThemePref] = useState<ThemePreference>(() => readPreference())

  const userRef = useRef<HTMLInputElement>(null)
  const confirmRef = useRef<HTMLInputElement>(null)

  const strength = useMemo(() => strengthOf(password), [password])

  useEffect(() => {
    applyTheme(resolveTheme(themePref))
    if (themePref !== 'auto') return
    return watchSystemTheme(t => applyTheme(t))
  }, [themePref])

  useEffect(() => {
    savePreference(themePref)
  }, [themePref])

  useEffect(() => {
    userRef.current?.focus()
  }, [])

  function useGenerated() {
    const pw = generatePassword()
    setPassword(pw)
    setConfirm(pw)
    setError('')
    setNotice('已生成，请先复制保存再提交')
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return

    const name = username.trim()
    if (!name) {
      setError('请填写用户名')
      return
    }
    if (password !== confirm) {
      setError('两次输入的密码不一致')
      return
    }
    if (password.length < 12) {
      setError('密码长度至少 12 位')
      return
    }

    setBusy(true)
    setError('')
    setNotice('')

    const ctrl = new AbortController()
    const timer = setTimeout(() => ctrl.abort(), 15000)
    try {
      const resp = await fetch('/api/auth/setup', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'same-origin',
        body: JSON.stringify({ username: name, password }),
        signal: ctrl.signal,
      })

      if (resp.status === 401) {
        setError('会话已失效，请重新登录')
        setTimeout(() => window.location.replace('/login'), 1200)
        return
      }

      let data: { error?: string } | null = null
      try {
        data = await resp.json()
      } catch {
        /* 非 JSON 响应时按状态码报错 */
      }

      if (!resp.ok) {
        setError(data?.error || `保存失败（${resp.status}）`)
        return
      }

      setNotice('账号已更新，请用新密码重新登录')
      setTimeout(() => window.location.replace('/login'), 1200)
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
      subtitle="初始化管理员账号"
      topRight={<ThemeSwitch value={themePref} onChange={setThemePref} />}
    >
      <p className="auth-hint">
        首次登录必须先设置管理员账号。保存后当前会话会失效，需要用新密码重新登录。
      </p>

      <form className="auth-form" onSubmit={submit} noValidate>
        <div className="auth-field">
          <label htmlFor="setup-username">用户名</label>
          <input
            ref={userRef}
            id="setup-username"
            type="text"
            autoComplete="username"
            placeholder="3-32 位，字母数字下划线连字符"
            value={username}
            onChange={e => setUsername(e.target.value)}
          />
        </div>

        <div className="auth-field">
          <label htmlFor="setup-password">新密码</label>
          <input
            id="setup-password"
            type="password"
            autoComplete="new-password"
            placeholder="至少 12 位"
            value={password}
            onChange={e => setPassword(e.target.value)}
            onKeyDown={e => {
              if (e.key === 'Enter') {
                e.preventDefault()
                confirmRef.current?.focus()
              }
            }}
          />
          <div className="auth-strength" aria-hidden="true">
            <i style={{ width: `${strength * 25}%` }} />
          </div>
        </div>

        <div className="auth-field">
          <label htmlFor="setup-confirm">确认密码</label>
          <input
            ref={confirmRef}
            id="setup-confirm"
            type="password"
            autoComplete="new-password"
            placeholder="再次输入新密码"
            value={confirm}
            onChange={e => setConfirm(e.target.value)}
          />
        </div>

        {error && (
          <div className="auth-error" role="alert">
            {error}
          </div>
        )}
        {notice && (
          <div className="auth-notice" role="status">
            {notice}
          </div>
        )}

        <button className="auth-ghost" type="button" onClick={useGenerated}>
          生成强密码
        </button>
        <button className="auth-submit" type="submit" disabled={busy}>
          {busy ? '保存中…' : '保存并重新登录'}
        </button>
      </form>
    </AuthShell>
  )
}

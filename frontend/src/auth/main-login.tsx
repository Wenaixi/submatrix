/**
 * 登录页入口。
 *
 * 主题必须在首帧前应用，否则会先闪一下浅色再切深色。
 * 放在模块顶部而非页面内联脚本：全站 CSP 是 script-src 'self'（不含 unsafe-inline），
 * 内联脚本会被浏览器直接拒绝执行。
 */
import React from 'react'
import ReactDOM from 'react-dom/client'
import { LoginPage } from './LoginPage'
import { ErrorBoundary } from '../components/ErrorBoundary'
import { applyTheme, readPreference, resolveTheme } from './theme'
import './auth.css'

applyTheme(resolveTheme(readPreference()))

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ErrorBoundary>
      <LoginPage />
    </ErrorBoundary>
  </React.StrictMode>
)

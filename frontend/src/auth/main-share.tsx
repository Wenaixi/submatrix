/** 分享页入口 */
import React from 'react'
import ReactDOM from 'react-dom/client'
import { SharePage } from './SharePage'
import { ErrorBoundary } from '../components/ErrorBoundary'
import { applyTheme, readPreference, resolveTheme } from './theme'
import './auth.css'

// 分享页面向未登录访客：优先用本地偏好，没有则跟随系统
applyTheme(resolveTheme(readPreference()))

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ErrorBoundary>
      <SharePage />
    </ErrorBoundary>
  </React.StrictMode>
)

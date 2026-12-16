/** 初始化页入口 */
import React from 'react'
import ReactDOM from 'react-dom/client'
import { SetupPage } from './SetupPage'
import { ErrorBoundary } from '../components/ErrorBoundary'
import { applyTheme, readPreference, resolveTheme } from './theme'
import './auth.css'

applyTheme(resolveTheme(readPreference()))

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ErrorBoundary>
      <SetupPage />
    </ErrorBoundary>
  </React.StrictMode>
)

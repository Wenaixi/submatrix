import React from 'react';
import ReactDOM from 'react-dom/client';
import { App } from './App';
import { ToastProvider } from './components/Toast';
import { applyTheme, readPreference, resolveTheme } from './auth/theme';
import './styles/index.css';

// 渲染前同步定主题，避免深色偏好首帧闪浅色
applyTheme(resolveTheme(readPreference()));

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ToastProvider>
      <App />
    </ToastProvider>
  </React.StrictMode>
);

import React from 'react';

interface ErrorBoundaryState {
  error: Error | null;
}

// 根错误边界：任一子组件渲染抛错时显示降级提示页，而不是整页白屏。
// 必须是类组件（错误边界只能用类组件实现）；不做自动重试，刷新是最稳的恢复方式。
export class ErrorBoundary extends React.Component<{ children: React.ReactNode }, ErrorBoundaryState> {
  state: ErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  componentDidCatch(error: Error, info: React.ErrorInfo) {
    console.error('渲染异常，已进入降级页', error, info.componentStack);
  }

  render() {
    if (!this.state.error) return this.props.children;
    return (
      <div role="alert" style={{ padding: '48px 24px', textAlign: 'center', fontFamily: 'var(--font-sans)' }}>
        <h1 style={{ fontSize: '18px', color: 'var(--text-primary)' }}>页面出了点问题</h1>
        <p style={{ color: 'var(--text-secondary)', marginTop: '8px' }}>界面渲染时发生异常，已停止显示。可以刷新页面重试；若反复出现，请把控制台报错反馈给维护者。</p>
        {/* r8frontui-4：展示错误信息便于定位；message 可含内部细节，故仅开发环境展开。
            生产只显示上面的描述文案，不渲染 message 也不含堆栈（堆栈本就只在控制台）。 */}
        {import.meta.env.DEV && this.state.error.message && (
          <details style={{ marginTop: '12px', textAlign: 'left', display: 'inline-block', maxWidth: '640px' }}>
            <summary style={{ cursor: 'pointer', color: 'var(--text-secondary)' }}>错误详情</summary>
            <pre style={{ marginTop: '8px', whiteSpace: 'pre-wrap', wordBreak: 'break-all', fontSize: '12px', color: 'var(--danger,#dc2626)' }}>{this.state.error.message}</pre>
          </details>
        )}
        <button type="button" className="btn-primary" onClick={() => window.location.reload()} style={{ marginTop: '16px', padding: '8px 20px', cursor: 'pointer' }}>
          刷新页面
        </button>
      </div>
    );
  }
}

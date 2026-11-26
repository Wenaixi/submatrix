import React, { useState, useEffect } from 'react';
import {
  GroupItem,
  TelemetryStatus,
  getGroups,
  getStatus,
  triggerCheck,
  setUnauthorizedHandler
} from './api/client';
import { GroupsView } from './views/groups';
import { MonitorView } from './views/MonitorView';
import { AnalysisView } from './views/AnalysisView';
import { ConfigView } from './views/ConfigView';
import { SharesView } from './views/SharesView';
import { useToast } from './components/Toast';
import {
  Layers,
  Activity,
  BarChart2,
  Settings,
  Play,
  Github,
  Sun,
  Moon,
  Share2 } from 'lucide-react';

export const App: React.FC = () => {
  const { showToast } = useToast();

  const parseTab = (): 'groups' | 'monitor' | 'analysis' | 'shares' | 'config' => {
    const p = window.location.pathname;
    const h = window.location.hash;
    if (p.includes('/analysis') || h === '#analysis') return 'analysis';
    if (h === '#shares') return 'shares';
    if (h === '#monitor') return 'monitor';
    if (h === '#config') return 'config';
    return 'groups';
  };

  const [activeTab, setActiveTab] = useState<'groups' | 'monitor' | 'analysis' | 'shares' | 'config'>(parseTab);

  const [theme, setTheme] = useState<'light' | 'dark'>(() => {
    return (localStorage.getItem('submatrix_theme') as 'light' | 'dark') || 'light';
  });

  const [groups, setGroups] = useState<GroupItem[]>([]);
  const [telemetry, setTelemetry] = useState<TelemetryStatus | null>(null);
  const [listenPort, setListenPort] = useState('8199');

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    localStorage.setItem('submatrix_theme', theme);
  }, [theme]);

  // 监听浏览器前进/后退/Hash变化
  useEffect(() => {
    const handlePop = () => {
      setActiveTab(parseTab());
    };
    window.addEventListener('popstate', handlePop);
    window.addEventListener('hashchange', handlePop);
    return () => {
      window.removeEventListener('popstate', handlePop);
      window.removeEventListener('hashchange', handlePop);
    };
  }, []);

  const switchTab = (tabId: 'groups' | 'monitor' | 'analysis' | 'shares' | 'config') => {
    setActiveTab(tabId);
    window.location.hash = tabId === 'groups' ? '' : tabId;
  };

  const toggleTheme = () => {
    setTheme(prev => prev === 'light' ? 'dark' : 'light');
    showToast(theme === 'light' ? "已切换至全黑深色模式" : "已切换至纯白极简模式");
  };

  const loadData = async () => {
    try {
      const gRes = await getGroups();
      setGroups(gRes.groups || []);
      if (gRes.listenPort) setListenPort(gRes.listenPort);
    } catch {
      // 401 由 client.ts 的全局回调统一跳登录，这里不再单独处理
    }

    try {
      const s = await getStatus();
      setTelemetry(s);
    } catch {
      // 静默待命
    }
  };

  // 注册全局 401 处理：会话失效时跳转登录页。
  // 已在登录页或初始化页时不再跳，避免登录失败时反复重定向自己。
  useEffect(() => {
    setUnauthorizedHandler(() => {
      const p = window.location.pathname;
      if (p !== '/login' && p !== '/setup') {
        window.location.href = '/login';
      }
    });
    return () => setUnauthorizedHandler(null);
  }, []);

  useEffect(() => {
    loadData();
    const interval = setInterval(() => {
      // 页面隐藏时跳过轮询，避免后台标签页持续请求
      if (document.hidden) return;
      getStatus().then(setTelemetry).catch(() => {});
    }, 3000);
    return () => clearInterval(interval);
  }, []);

  const handleQuickCheck = async () => {
    try {
      await triggerCheck();
      showToast("已启动节点测活任务");
      const s = await getStatus();
      setTelemetry(s);
    } catch (e: any) {
      showToast(`检测启动失败: ${e.message}`, true);
    }
  };

  // 人性化纯中文导航项
  const navItems = [
    { id: 'groups', label: '节点分组', icon: Layers },
    { id: 'monitor', label: '运行日志', icon: Activity },
    { id: 'analysis', label: '节点统计', icon: BarChart2 },
    { id: 'shares', label: '分享管理', icon: Share2 },
    { id: 'config', label: '系统设置', icon: Settings },
  ] as const;

  return (
    <div style={{ display: 'flex', minHeight: '100vh', width: '100vw', background: 'var(--surface-1)' }}>
      {/* 跳转链接：键盘用户可跳过侧边栏直达主内容 */}
      <a href="#main" className="visually-hidden skip-link">跳到主内容</a>
      {/* 1. 左侧纯白/全黑侧边栏 */}
      <aside style={{
        width: '260px',
        flexShrink: 0,
        background: 'var(--surface-0)',
        borderRight: '1px solid var(--border)',
        display: 'flex',
        flexDirection: 'column',
        justifyContent: 'space-between',
        height: '100vh',
        position: 'sticky',
        top: 0
      }}>
        <div>
          {/* 品牌标识 */}
          <div style={{ padding: '24px 20px', borderBottom: '1px solid var(--border)', display: 'flex', alignItems: 'center', gap: '12px' }}>
            <svg width="26" height="26" viewBox="0 0 100 100" fill="none" aria-hidden="true">
              <rect width="100" height="100" fill="#000000" />
              <path d="M25 25 H75 M25 50 H75 M25 75 H75 M25 25 V75 M50 25 V75 M75 25 V75" stroke="#FFFFFF" strokeWidth="5" strokeLinecap="square"/>
              <rect x="17" y="17" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
              <rect x="42" y="17" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
              <rect x="67" y="17" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
              <rect x="17" y="42" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
              <rect x="42" y="42" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
              <rect x="67" y="42" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
              <rect x="17" y="67" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
              <rect x="42" y="67" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
              <rect x="67" y="67" width="16" height="16" fill="#000000" stroke="#FFFFFF" strokeWidth="5" />
            </svg>
            <div>
              <h1 style={{ fontSize: '18px', fontWeight: 500, color: 'var(--text-primary)', letterSpacing: '0.04em' }}>SubMatrix</h1>
              <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>节点分组与订阅管理</div>
            </div>
          </div>

          {/* 导航菜单 */}
          <nav aria-label="主导航" style={{ padding: '12px 10px', display: 'flex', flexDirection: 'column', gap: '3px' }}>
            {navItems.map(item => {
              const Icon = item.icon;
              const isActive = activeTab === item.id;
              return (
                <button
                  key={item.id}
                  onClick={() => switchTab(item.id)}
                  aria-current={isActive ? 'page' : undefined}
                  style={{
                    width: '100%',
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'flex-start',
                    gap: '10px',
                    padding: '9px 12px',
                    background: isActive ? 'var(--btn-primary-bg)' : 'transparent',
                    color: isActive ? 'var(--btn-primary-fg)' : 'var(--text-secondary)',
                    borderColor: 'transparent',
                    textAlign: 'left'
                  }}
                >
                  <Icon size={16} strokeWidth={1.7} aria-hidden="true" />
                  <span style={{ fontSize: '13px', fontWeight: 500, color: isActive ? 'var(--btn-primary-fg)' : 'var(--text-primary)' }}>{item.label}</span>
                </button>
              );
            })}
          </nav>
        </div>

        {/* 底部信息 */}
        <div style={{ padding: '16px 20px', borderTop: '1px solid var(--border)', display: 'flex', flexDirection: 'column', gap: '8px' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: '12px' }}>
            <span style={{ color: 'var(--text-secondary)' }}>端口: {listenPort.replace(':', '')}</span>
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', alignItems: 'center' }}>
            <a
              href="https://github.com/Wenaixi/submatrix"
              target="_blank"
              rel="noopener noreferrer"
              aria-label="打开 SubMatrix 项目主页（在新窗口打开）"
              style={{ color: 'var(--text-secondary)' }}
            >
              <Github size={15} aria-hidden="true" />
            </a>
          </div>
        </div>
      </aside>

      {/* 2. 主工作区 */}
      <div style={{ flex: 1, display: 'flex', flexDirection: 'column', minWidth: 0, height: '100vh', overflowY: 'auto' }}>
        {/* 顶栏状态监控 */}
        <header style={{
          position: 'sticky',
          top: 0,
          zIndex: 10,
          background: 'var(--surface-0)',
          borderBottom: '1px solid var(--border)',
          padding: '12px 24px',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          flexWrap: 'wrap',
          gap: '12px'
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '20px', fontSize: '13px' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              <span style={{ width: '7px', height: '7px', background: telemetry?.checking ? '#000000' : '#10b981', display: 'inline-block' }} />
              <span style={{ color: 'var(--text-secondary)' }}>状态:</span>
              <span style={{ fontWeight: 500 }}>{telemetry?.checking ? `检测中 (${telemetry.stepName || '处理中'})` : '空闲'}</span>
            </div>
            <div>
              <span style={{ color: 'var(--text-secondary)' }}>总节点: </span>
              <span style={{ fontFamily: 'var(--font-mono)', fontWeight: 500 }}>{telemetry?.proxyCount || telemetry?.lastCheck?.total || 0}</span>
            </div>
            <div>
              <span style={{ color: 'var(--text-secondary)' }}>可用: </span>
              <span style={{ fontFamily: 'var(--font-mono)', fontWeight: 500 }}>{telemetry?.available || telemetry?.lastCheck?.available || 0}</span>
            </div>
            {telemetry?.lastCheck?.time && (
              <div style={{ color: 'var(--text-secondary)', fontSize: '12px' }}>
                上次检测: {telemetry.lastCheck.time}
              </div>
            )}
          </div>

          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <button
              onClick={toggleTheme}
              className="btn-ghost"
              aria-label={theme === 'light' ? '切换到深色模式' : '切换到浅色模式'}
              style={{ padding: '6px 10px' }}
            >
              {theme === 'light' ? <Moon size={15} aria-hidden="true" /> : <Sun size={15} aria-hidden="true" />}
            </button>
            <button onClick={handleQuickCheck} className="btn-primary" disabled={telemetry?.checking}>
              <Play size={13} aria-hidden="true" /> {telemetry?.checking ? '正在测活...' : '开始检测'}
            </button>
          </div>
        </header>

        {/* 主内容区域 */}
        <main id="main" tabIndex={-1} style={{ padding: '24px', flex: 1 }}>
          {activeTab === 'groups' && (
            <GroupsView
              groups={groups}
              setGroups={setGroups}
              onRefresh={loadData}
            />
          )}
          {activeTab === 'monitor' && <MonitorView />}
          {activeTab === 'analysis' && <AnalysisView />}
          {activeTab === 'shares' && <SharesView groups={groups} />}
          {activeTab === 'config' && <ConfigView />}
        </main>
      </div>
    </div>
  );
};

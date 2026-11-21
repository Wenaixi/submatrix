import React, { useState, useEffect, useRef } from 'react';
import {
  GroupItem,
  TelemetryStatus,
  getGroups,
  getStatus,
  triggerCheck,
  getApiKey,
  setApiKey,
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
  ExternalLink,
  Play,
  KeyRound,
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
  const [apiKey, setKey] = useState(getApiKey());
  const [keyModalOpen, setKeyModalOpen] = useState(false);
  const [tempKey, setTempKey] = useState(apiKey);
  const keyDialogRef = useRef<HTMLDialogElement | null>(null);

  // 每次打开密钥弹窗时，把编辑框重置为当前已保存的密钥。
  // 否则 tempKey 只在挂载时初始化一次，后续打开会显示上一次的旧值，
  // 用户点保存就会把新密钥覆盖回旧值。
  const openKeyModal = () => {
    setTempKey(apiKey);
    setKeyModalOpen(true);
  };

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    localStorage.setItem('submatrix_theme', theme);
  }, [theme]);

  // 密钥弹窗走原生 dialog 模态：自带背景 inert、焦点限制与 Esc 关闭
  useEffect(() => {
    const d = keyDialogRef.current;
    if (!d) return;
    if (keyModalOpen && !d.open) d.showModal();
    if (!keyModalOpen && d.open) d.close();
  }, [keyModalOpen]);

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
      if (gRes.apiKey) setKey(gRes.apiKey);
    } catch (e: any) {
      // 401 由 client.ts 的全局回调统一弹密钥框，这里不再单独处理，避免重复弹窗
    }

    try {
      const s = await getStatus();
      setTelemetry(s);
    } catch {
      // 静默待命
    }
  };

  // 注册全局 401 处理：任何视图的 API 请求鉴权失败都会弹密钥框
  useEffect(() => {
    setUnauthorizedHandler(openKeyModal);
    return () => setUnauthorizedHandler(null);
  }, [apiKey]);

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

  const handleSaveKey = () => {
    setApiKey(tempKey.trim());
    setKey(tempKey.trim());
    setKeyModalOpen(false);
    showToast("访问凭证已保存");
    loadData();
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

            {/* Sub-Store 入口：面板页面挂在根路径 /subs（面板路由是根绝对路径，
                不能挂子路径），接口地址走 /sub-store/<随机串> 反向代理。
                带 ?token= 首次进入时主程序会种下面板专用 Cookie，后续 XHR 才能过闸。 */}
            <a
              href={
                telemetry?.subStorePort
                  ? `/subs?api=${encodeURIComponent('/sub-store' + (telemetry.subStorePath || ''))}&token=${encodeURIComponent(apiKey)}`
                  : '/subs'
              }
              target="_blank"
              rel="noopener noreferrer"
              aria-label="打开 Sub-Store 转换（在新窗口打开）"
              style={{ textDecoration: 'none' }}
            >
              <button
                style={{
                  width: '100%',
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  padding: '9px 12px',
                  background: 'transparent',
                  color: 'var(--text-secondary)',
                  borderColor: 'transparent',
                  marginTop: '8px'
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
                  <ExternalLink size={15} aria-hidden="true" />
                  <span style={{ fontSize: '13px' }}>Sub-Store 转换</span>
                </div>
                <span className="badge">:8199</span>
              </button>
            </a>
          </nav>
        </div>

        {/* 底部信息 */}
        <div style={{ padding: '16px 20px', borderTop: '1px solid var(--border)', display: 'flex', flexDirection: 'column', gap: '8px' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: '12px' }}>
            <span style={{ color: 'var(--text-secondary)' }}>端口: {listenPort.replace(':', '')}</span>
            <button onClick={openKeyModal} className="btn-ghost" aria-label="修改 API 密钥" style={{ padding: '2px 6px', fontSize: '11px' }}>
              <KeyRound size={12} aria-hidden="true" /> API 密钥
            </button>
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
              apiKey={apiKey}
              onRefresh={loadData}
            />
          )}
          {activeTab === 'monitor' && <MonitorView />}
          {activeTab === 'analysis' && <AnalysisView />}
          {activeTab === 'shares' && <SharesView groups={groups} />}
          {activeTab === 'config' && <ConfigView />}
        </main>
      </div>

      {/* 密钥弹窗：原生 dialog，自带顶层渲染、背景 inert 与 Esc 关闭，无需手写遮罩 */}
      <dialog
        ref={keyDialogRef}
        aria-labelledby="key-modal-title"
        onClose={() => setKeyModalOpen(false)}
        style={{ width: 'min(420px, 92vw)', padding: '24px', border: '1px solid var(--border-black)' }}
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
          <h3 id="key-modal-title" style={{ fontSize: '16px', fontWeight: 500, color: 'var(--text-primary)' }}>管理访问密钥 (API Key)</h3>
          <label htmlFor="api-key-input" style={{ fontSize: '13px', color: 'var(--text-secondary)' }}>
            请输入 config.yaml 中配置的 API Key 凭证：
          </label>
          <input
            id="api-key-input"
            type="text"
            autoFocus
            autoComplete="off"
            spellCheck={false}
            autoCapitalize="none"
            aria-describedby="api-key-hint"
            value={tempKey}
            onChange={(e) => setTempKey(e.target.value)}
          />
          <p id="api-key-hint" style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>
            凭证会保存在本机浏览器，用于携带请求鉴权。
          </p>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" onClick={() => setKeyModalOpen(false)} className="btn-ghost">取消</button>
            <button type="button" onClick={handleSaveKey} className="btn-primary">保存凭证</button>
          </div>
        </div>
      </dialog>
    </div>
  );
};

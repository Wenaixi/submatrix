import React, { useState, useEffect, useLayoutEffect, useRef, useCallback, lazy, Suspense } from 'react';
import {
  GroupItem,
  LegacyDefaultInfo,
  TelemetryStatus,
  ReportData,
  getGroups,
  getStatus,
  getAnalysisReport,
  triggerCheck,
  setUnauthorizedHandler
} from './api/client';
import { GroupsView } from './views/groups';
// ConfigView 用 lazy：它是最大的视图（1086 行），却原来是唯一同步静态引入的。
// 用户打开「节点分组」首屏时必须先下载并解析完整个 ConfigView 才能看到页面。
// 改成 lazy 只改变「代码何时加载」，不影响「组件何时挂载」——
// 它仍以 display:none 常驻挂载，未保存的整份 YAML 草稿照旧保留。
const ConfigView = lazy(() => import('./views/ConfigView').then((m) => ({ default: m.ConfigView })));
import { useToast } from './components/Toast';
import { ThemeSwitch } from './components/ThemeSwitch';
import {
  ThemePreference,
  applyTheme,
  readPreference,
  resolveTheme,
  savePreference,
  syncPreferenceToServer,
  watchSystemTheme,
} from './auth/theme';
import {
  Layers,
  Activity,
  BarChart2,
  Settings,
  Play } from 'lucide-react';

// Monitor/Analysis 只在切到对应标签时才需要。AnalysisView 静态引入 WorldMap，
// WorldMap 又静态引入 world-land.json（65KB），静态导入会让它们全部进首屏 app.js。
// 用 lazy 拆成按需 chunk；Groups/Config 保持常驻（见下方渲染段的说明）。
const MonitorView = lazy(() => import('./views/MonitorView').then((m) => ({ default: m.MonitorView })));
const AnalysisView = lazy(() => import('./views/AnalysisView').then((m) => ({ default: m.AnalysisView })));

// 常驻视图在遥测轮询期间 props 不变：memo 后 3 秒一次的 setTelemetry 不再带着
// GroupsView（含关闭态抽屉）与 ConfigView 整树重渲染。回调在 App 内用 useCallback 稳定。
const MemoGroupsView = React.memo(GroupsView);
// 包一层 memo：lazy 组件本身已是稳定引用，memo 作用在内层组件上，
// 让遥测轮询的 setTelemetry 不带着 ConfigView 整树重渲染（与 GroupsView 同口径）。
const MemoConfigView = React.memo(ConfigView);

/**
 * GitHub 品牌图标。
 *
 * 为什么不从 lucide-react 引入：lucide 刻意不收录第三方品牌标志。
 * 这里用 GitHub 官方 mark 的标准路径，currentColor 描色以便跟随主题。
 */
const GitHubMark: React.FC<{ size?: number }> = ({ size = 16 }) => (
  <svg
    width={size}
    height={size}
    viewBox="0 0 16 16"
    fill="currentColor"
    aria-hidden="true"
    focusable="false"
  >
    <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.57-.16 1.18-.24 1.8-.24.61 0 1.22.08 1.8.24 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0 0 16 8c0-4.42-3.58-8-8-8z" />
  </svg>
);

/**
 * 朝向右上的外链箭头。
 *
 * 「高级艺术」在这里的具体做法：不用常见的实心箭头符号，
 * 而是一条细描边的斜线加一条短横线构成的方向指示 —— 线宽 1.25px、
 * 端点是圆角，在 9px 下仍然干净不糊。它跟在 GitHub 标记右侧，
 * 说明「点了会离开当前页面、新窗口打开」，这正是 offset 语义。
 *
 * 用 currentColor 描色，因此会跟随链接的悬停提亮一起变色。
 */
/**
 * 朝向右上的外链指示。
 *
 * 设计取向是「几乎不存在」：它只是一个附注，不是第二个图标。
 * 因此用单笔路径而非双笔箭尖 —— 双笔在各处都拼接时容易显得突兀，
 * 单笔的斜线加一个小折角本身就是最简的心智模型：「往右上去」。
 *
 * 默认透明度压低，悬停时随链接一起提亮并轻微外移，
 * 只在用户把注意力放到这个链接上时才被看见。
 */
const OutboundArrow: React.FC<{ size?: number }> = ({ size = 10 }) => (
  <svg
    width={size}
    height={size}
    viewBox="0 0 10 10"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.1"
    strokeLinecap="round"
    strokeLinejoin="round"
    aria-hidden="true"
    focusable="false"
  >
    <path d="M2.5 7.5 L7.5 2.5 M4 2.5 H7.5 V6" />
  </svg>
);

export const App: React.FC = () => {
  const { showToast } = useToast();

  // 分享已并入「节点分组」页的行内面板，旧的 #shares 书签统一回落到分组页。
  // 首次解析：显式 hash 优先，pathname 只在无 hash 时兜底。
  // 不能先判 pathname：/analysis 下页内切标签写出的 hash 会被路径弹回分析页。
  const parseTab = (): 'groups' | 'monitor' | 'analysis' | 'config' => {
    const h = window.location.hash;
    if (h === '#monitor') return 'monitor';
    if (h === '#analysis') return 'analysis';
    if (h === '#config') return 'config';
    if (h !== '') return 'groups';
    return window.location.pathname.includes('/analysis') ? 'analysis' : 'groups';
  };

  const [activeTab, setActiveTab] = useState<'groups' | 'monitor' | 'analysis' | 'config'>(parseTab);

  // 主题偏好三态：浅色 / 深色 / 跟随系统。实际渲染主题由偏好折算得出。
  const [themePref, setThemePref] = useState<ThemePreference>(() => readPreference());

  const [groups, setGroups] = useState<GroupItem[]>([]);
  // 旧配置只写全局 sub-urls 时后端合成的只读 default 组事实；它不进 groups 数组。
  const [legacyDefault, setLegacyDefault] = useState<LegacyDefaultInfo>({ present: false });
  // 分组列表是否加载成功。失败时 groups 是空数组，界面上看不出异常，
  // 用户一旦点保存就会把磁盘上的组全删了（GroupsView 会据此禁用保存）。
  const [groupsError, setGroupsError] = useState('');
  // 节点分组页是否有未保存的改动。轮询与 visibilitychange 的回调在挂载时闭包住
  // 当时的变量，所以用 ref 保存最新值，供 loadData 判断能不能覆盖 groups。
  const groupsDirtyRef = useRef(false);
  // useCallback 稳定引用：GroupsView/ConfigView 被 memo 包裹，回调每次渲染都换新
  // 会让 memo 完全失效，遥测轮询照样把常驻视图整树重渲染。
  const handleGroupsDirty = useCallback((value: boolean) => { groupsDirtyRef.current = value; }, []);
  const configDirtyRef = useRef(false);
  const handleConfigDirty = useCallback((value: boolean) => { configDirtyRef.current = value; }, []);
  // loadData 序号与在途标记：慢的旧响应只准被更新的请求取代，
  // 否则后到的陈旧数据会盖掉先到的新数据；轮询期间新一轮直接跳过。
  const loadSeqRef = useRef(0);
  const loadInflightRef = useRef(false);
  // 快速检测同步锁：saving 类 state 是异步的，连点第二次在重渲染前仍会进函数发出第二个 POST。
  // ref 同步置位，settle（成功或失败）才释放，保证在途只发一次。
  const quickCheckStartingRef = useRef(false);
  const [telemetry, setTelemetry] = useState<TelemetryStatus | null>(null);
  // 顶栏状态的读屏播报：aria-live 每 2 秒最多更新一次，
  // 避免 3 秒一次的遥测轮询反复打断读屏。视觉文本与播报文本分离。
  const statusText = telemetry?.checking ? `检测中 (${telemetry.stepName || '处理中'})` : '空闲';
  const [announcedStatus, setAnnouncedStatus] = useState(statusText);
  useEffect(() => {
    if (statusText === announcedStatus) return;
    const t = window.setTimeout(() => setAnnouncedStatus(statusText), 2000);
    return () => window.clearTimeout(t);
  }, [statusText, announcedStatus]);
  /**
   * 上次检测的落盘结果。
   *
   * 为什么要单独维护这份数据：telemetry 里的 proxyCount / available 是
   * 「本轮检测的实时计数器」，进程重启后归零，与磁盘上的产物完全脱节。
   * 顶栏若只读它，就会出现「产物里有 219 个节点、顶栏显示 0」的矛盾。
   * 这份数据来自 /api/analysis-report，反映的是上一次检测真正落盘的结果。
   */
  const [lastResult, setLastResult] = useState<ReportData | null>(null);
  const [listenPort, setListenPort] = useState('8199');
  // 主内容区域，供「跳到主内容」直接把焦点移过去（不写 hash）
  const mainRef = useRef<HTMLElement | null>(null);

  // 滚动位置按标签记忆：滚动事件里持续记录当前标签的位置，
  // 切换标签（按钮、前进后退、hash 变化）后统一恢复。
  // 不挂在某个切换入口上，是因为标签可能由 popstate 改变，入口不止一个。
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const scrollMemo = useRef<Record<string, number>>({});
  const activeTabRef = useRef(activeTab);
  activeTabRef.current = activeTab;

  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (el) scrollMemo.current[activeTabRef.current] = el.scrollTop;
  }, []);

  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (el) el.scrollTop = scrollMemo.current[activeTab] ?? 0;
  }, [activeTab]);

  // 应用主题；「自动」时跟随系统，并在系统变化时实时响应
  useEffect(() => {
    applyTheme(resolveTheme(themePref));
    if (themePref !== 'auto') return
    // 只在 auto 下监听：用户手动选了浅/深色，不该被系统切换覆盖
    return watchSystemTheme(t => applyTheme(t))
  }, [themePref]);

  // 把偏好写回存储，并同步到服务端（分享页等入口跟随）；同步失败不影响本地生效
  useEffect(() => {
    savePreference(themePref)
    syncPreferenceToServer(themePref)
  }, [themePref]);

  // 监听浏览器前进/后退/Hash变化
  useEffect(() => {
    const handlePop = () => {
      // 纯 hash 解析，不再看 pathname：/analysis 下切标签写出的 hash 不能被路径弹回。
      // 未知 hash（页内锚点、旧书签）保持当前标签。
      const h = window.location.hash;
      const known = h === '#analysis' || h === '#monitor' || h === '#config' || h === '';
      if (!known) return;
      setActiveTab(h === '#analysis' ? 'analysis' : h === '#monitor' ? 'monitor' : h === '#config' ? 'config' : 'groups');
    };
    window.addEventListener('popstate', handlePop);
    window.addEventListener('hashchange', handlePop);
    return () => {
      window.removeEventListener('popstate', handlePop);
      window.removeEventListener('hashchange', handlePop);
    };
  }, []);

  const switchTab = (tabId: 'groups' | 'monitor' | 'analysis' | 'config') => {
    setActiveTab(tabId);
    window.location.hash = tabId === 'groups' ? '' : tabId;
    // 切换标签后把焦点移到主内容区（main 已有 tabIndex=-1），
    // 读屏用户不会停留在旧标签的按钮上继续听到过期内容。
    requestAnimationFrame(() => mainRef.current?.focus());
  };

  // 页面级 dirty 保护：有未保存改动时刷新/关页先拦一道，
  // 不加这道的话脏草稿只在点「保存」时才被发现，静默丢数据。
  useEffect(() => {
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      if (!groupsDirtyRef.current && !configDirtyRef.current) return;
      e.preventDefault();
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => window.removeEventListener('beforeunload', onBeforeUnload);
  }, []);

  const loadData = useCallback(async () => {
    // 调用方显式刷新（保存后/切回前台）时递增序号取代在途旧轮，
    // 定时轮询走同一 inflight 守卫、不会与之重叠
    loadSeqRef.current++;
    loadInflightRef.current = true;
    const seq = loadSeqRef.current;
    const isStale = () => seq !== loadSeqRef.current;
    try {
      // 三个接口互不依赖：并行发出，总耗时取最慢的一个而不是三者相加。
      // 各自 catch 成 null，任一失败只影响自己那块状态，不拖累另外两个。
      const [gRes, s, r] = await Promise.all([
        getGroups().catch(() => null),
        getStatus().catch(() => null),
        getAnalysisReport().catch(() => null),
      ]);
      if (isStale()) return;
      if (gRes) {
        setGroupsError('');
        // 有未保存的改动时不覆盖：否则用户的编辑被静默回滚、而「有未保存改动」还亮着，
        // 点保存提交的是磁盘值却收到「已保存」；pendingRenames 也会与列表脱节，
        // 改名记录的旧组消失后后端会当成「删旧组 + 加新组」，默认分享被剪除。
        if (!groupsDirtyRef.current) setGroups(gRes.groups || []);
        // 只读事实不受 dirty 保护：有未保存改动时也要跟上服务端状态。
        setLegacyDefault(gRes.legacyDefault ?? { present: false });
        if (gRes.listenPort) setListenPort(gRes.listenPort);
      } else {
        // 401 由 client.ts 的全局回调统一跳登录，这里不再单独处理。
        // 其它失败必须让用户知道列表没加载到，而不是静默渲染成 0 个组。
        setGroupsError('分组列表加载失败，请刷新页面后重试');
      }
      if (s) setTelemetry(s);
      // 上次检测的落盘结果。与 telemetry 分开取：前者可能没有产物，
      // 后者在进程重启后归零，两者互补才能让顶栏既不显示 0 也不显示陈旧值。
      // 没跑过检测时该接口可能返回空数据，忽略即可。
      if (r?.report_data) setLastResult(r.report_data);
    } finally {
      // 只有仍是本轮（seq 未被更新的请求取代）时才清在途标记，
      // 否则会把新 loadData 刚置起的标记误清掉，失去防重叠
      if (!isStale()) loadInflightRef.current = false;
    }
  }, []);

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
    // 记录上一次轮询看到的检测状态，用于识别「检测刚刚结束」这个边沿。
    // 不这么做的话：轮询只更新 telemetry，而顶栏在空闲时读的是 lastResult，
    // 于是本轮刚跑完时顶栏显示的还是上一轮的数字，却配着本轮的时间 —— 自相矛盾。
    let wasChecking = false;
    const interval = setInterval(() => {
      // 页面隐藏时跳过轮询，避免后台标签页持续请求
      if (document.hidden) return;
      // 与 loadData 共用在途标记：上一轮没回来就跳过本轮，避免慢旧响应盖新值
      if (loadInflightRef.current) return;
      loadInflightRef.current = true;
      loadSeqRef.current++;
      const seq = loadSeqRef.current;
      (async () => {
        try {
          const s = await getStatus();
          if (seq !== loadSeqRef.current) return;
          setTelemetry(s);
          // 检测由运行转为结束：重新拉一次分析报告，让顶栏立刻反映本轮结果
          if (wasChecking && !s.checking) {
            try {
              const r = await getAnalysisReport();
              if (seq !== loadSeqRef.current) return;
              if (r.report_data) setLastResult(r.report_data);
            } catch { /* 静默 */ }
          }
          wasChecking = s.checking;
        } catch { /* 静默 */ } finally {
          if (seq === loadSeqRef.current) loadInflightRef.current = false;
        }
      })();
    }, 3000);

    // 页面从后台切回时立刻补一次数据。
    // 否则切回来的头 3 秒里顶栏还是离开前的旧值，看起来像「数据不是最新的」。
    const onVisible = () => {
      if (!document.hidden) loadData();
    };
    document.addEventListener('visibilitychange', onVisible);

    return () => {
      clearInterval(interval);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, []);

  const handleQuickCheck = async () => {
    // 同步锁防连点双 POST：settle 前再次点击直接忽略。
    if (quickCheckStartingRef.current) return;
    quickCheckStartingRef.current = true;
    try {
      await triggerCheck();
      showToast("已启动节点测活任务");
      // 启动已成功：状态查询失败（超时/网络抖动）不能报成「启动失败」，否则用户会再点一次。
      // 查询失败交给下方 3 秒轮询补齐，这里只静默。
      try {
        const s = await getStatus();
        setTelemetry(s);
      } catch { /* 轮询会补齐 */ }
    } catch (e: any) {
      showToast(`检测启动失败: ${e.message}`, true);
    } finally {
      quickCheckStartingRef.current = false;
    }
  };

  // 人性化纯中文导航项
  const navItems = [
    { id: 'groups', label: '节点分组', icon: Layers },
    { id: 'monitor', label: '运行日志', icon: Activity },
    { id: 'analysis', label: '节点统计', icon: BarChart2 },
    { id: 'config', label: '系统设置', icon: Settings },
  ] as const;

  // width 用 100% 而不是 100vw：100vw 包含滚动条宽度，桌面经典滚动条下会撑出水平溢出
  return (
    // 高度走 var(--app-vh)：内联样式没有同属性兜底可写，老内核判 100dvh 非法时
    // 高度直接失效、整个外壳塌掉。变量里是「先 vh 后 dvh」，兜底收在一处。
    <div style={{ display: 'flex', minHeight: 'var(--app-vh)', width: '100%', background: 'var(--surface-1)' }}>
      {/* 跳转链接：键盘用户可跳过侧边栏直达主内容 */}
      {/* 跳转链接只作兜底，实际用 focus() 平移焦点：写 hash 会触发 hashchange，
          而标签页由 hash 反推，无障碍路径反而会把用户从设置页踢回分组页。 */}
      <a
        href="#main"
        className="visually-hidden skip-link"
        onClick={(e) => { e.preventDefault(); mainRef.current?.focus(); }}
      >
        跳到主内容
      </a>
      {/* 1. 左侧纯白/全黑侧边栏：窄屏由 responsive.css 的 @media (max-width: 1023px) 折叠为图标条 */}
      <aside className="app-sidebar" style={{
        width: '260px',
        flexShrink: 0,
        background: 'var(--surface-0)',
        borderRight: '1px solid var(--border)',
        display: 'flex',
        flexDirection: 'column',
        justifyContent: 'space-between',
        height: 'var(--app-vh)',
        position: 'sticky',
        top: 0
      }}>
        <div>
          {/* 品牌标识。标志是透明底折纸图形，深色主题下由 CSS 反转为白色，
              与登录页、分享页共用同一份资源，避免各处硬编码出现不一致。 */}
          <div className="app-sidebar-brand" style={{ padding: '24px 20px', borderBottom: '1px solid var(--border)', display: 'flex', alignItems: 'center', gap: '12px' }}>
            <img
              src="/static/icon/brand-mark.png"
              alt=""
              width={26}
              height={26}
              className="brand-mark-sm"
              aria-hidden="true"
            />
            <div className="app-sidebar-brand-text">
              <h1 style={{ fontSize: '18px', fontWeight: 500, color: 'var(--text-primary)', letterSpacing: '0.04em' }}>SubMatrix</h1>
              <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>节点分组与订阅管理</div>
            </div>
          </div>

          {/* 导航菜单 */}
          <nav aria-label="主导航" className="app-sidebar-nav" style={{ padding: '12px 10px', display: 'flex', flexDirection: 'column', gap: '3px' }}>
            {navItems.map(item => {
              const Icon = item.icon;
              const isActive = activeTab === item.id;
              return (
                <button
                  key={item.id}
                  className="app-sidebar-nav-item"
                  title={item.label}
                  onClick={() => switchTab(item.id)}
                  aria-current={isActive ? 'page' : undefined}
                  aria-label={item.label}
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
                  <span className="app-sidebar-label" style={{ fontSize: '13px', fontWeight: 500, color: isActive ? 'var(--btn-primary-fg)' : 'var(--text-primary)' }}>{item.label}</span>
                </button>
              );
            })}
          </nav>
        </div>

        {/* 底部信息 */}
        <div className="app-sidebar-footer" style={{ padding: '16px 20px', borderTop: '1px solid var(--border)', display: 'flex', flexDirection: 'column', gap: '8px' }}>
          <div className="app-sidebar-port" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: '12px' }}>
            {/* listen-port 允许 "8199" / ":8199" / "host:8199"（后端 ParseListenPort 三种都收），只展示端口段 */}
            <span style={{ color: 'var(--text-secondary)' }}>端口: {listenPort.slice(listenPort.lastIndexOf(':') + 1)}</span>
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', alignItems: 'center' }}>
            <a
              href="https://github.com/Wenaixi/submatrix"
              target="_blank"
              rel="noopener noreferrer"
              aria-label="打开 SubMatrix 项目主页（在新窗口打开）"
              title="GitHub 项目主页"
              className="github-mark-link"
            >
              <GitHubMark size={16} />
              <OutboundArrow size={10} />
            </a>
          </div>
        </div>
      </aside>

      {/* 底部标签栏：只在 compact 档显示（CSS 控制），与侧栏共用同一份 navItems，
          不复制菜单定义。拇指可达，是手机上的一级导航。 */}
      <nav className="app-tabbar" aria-label="主导航">
        {navItems.map((item) => {
          const Icon = item.icon;
          const isActive = activeTab === item.id;
          return (
            <button
              key={item.id}
              type="button"
              className="app-tabbar-item"
              onClick={() => switchTab(item.id)}
              aria-current={isActive ? 'page' : undefined}
            >
              <Icon size={18} strokeWidth={1.7} aria-hidden="true" />
              <span>{item.label}</span>
            </button>
          );
        })}
      </nav>

      {/* 2. 主工作区 */}
      <div ref={scrollRef} onScroll={handleScroll} style={{ flex: 1, display: 'flex', flexDirection: 'column', minWidth: 0, height: 'var(--app-vh)', overflowY: 'auto' }}>
        {/* 顶栏状态监控 */}
        <header className="app-header" style={{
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
          <div className="app-header-status" style={{ display: 'flex', alignItems: 'center', gap: '20px', fontSize: '13px' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              <span style={{ width: '7px', height: '7px', background: telemetry?.checking ? 'var(--danger, #dc2626)' : '#10b981', display: 'inline-block' }} />
              <span style={{ color: 'var(--text-secondary)' }}>状态:</span>
              <span style={{ fontWeight: 500 }} aria-hidden="true">{statusText}</span>
              {/* 读屏播报节流后的状态；视觉文本已 aria-hidden，避免重复播报 */}
              <span className="visually-hidden" aria-live="polite">{announcedStatus}</span>
            </div>
            {/* 总量与可用数：检测中显示实时进度，空闲时显示上次落盘的真实结果。
                两者分开取值，避免进程重启后实时计数器归零导致顶栏显示 0，
                而磁盘产物其实有几百个节点。 */}
            <div>
              <span style={{ color: 'var(--text-secondary)' }}>总节点: </span>
              <span style={{ fontFamily: 'var(--font-mono)', fontWeight: 500 }}>
                {telemetry?.checking
                  ? (telemetry.proxyCount ?? 0)
                  : (lastResult?.check_info?.check_count_raw ?? telemetry?.lastCheck?.total ?? 0)}
              </span>
            </div>
            <div>
              <span style={{ color: 'var(--text-secondary)' }}>可用: </span>
              <span style={{ fontFamily: 'var(--font-mono)', fontWeight: 500 }}>
                {telemetry?.checking
                  ? (telemetry.available ?? 0)
                  : (lastResult?.global_analysis?.alive_count ?? telemetry?.lastCheck?.available ?? 0)}
              </span>
            </div>
            {(() => {
              // 检测中显示实时进度；空闲时用上次检测的落盘时间。
              // 优先 lastCheck.time（本轮进程的），回退分析报告的 check_time。
              const time = telemetry?.checking ? '' : (telemetry?.lastCheck?.time || lastResult?.check_info?.check_time || '')
              if (!time) return null
              return (
                <div style={{ color: 'var(--text-secondary)', fontSize: '12px' }}>
                  上次检测: {time}
                </div>
              )
            })()}
          </div>

          <div className="app-header-actions" style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <ThemeSwitch value={themePref} onChange={setThemePref} />
            <button onClick={handleQuickCheck} className="btn-primary" disabled={telemetry?.checking}>
              <Play size={13} aria-hidden="true" /> {telemetry?.checking ? '正在测活...' : '开始检测'}
            </button>
          </div>
        </header>

        {/* 主内容区域 */}
        <main id="main" tabIndex={-1} ref={mainRef} className="app-main" style={{ flex: 1 }}>
          {/* 节点分组与系统设置常驻挂载，切标签只隐藏。
              卸载会丢掉 GroupsView 的 dirty 与 pendingRenames、以及 ConfigView 的整份
              YAML 草稿，两处都没有「撤销」入口：改名记录丢失后后端会把「A 消失、B 出现」
              当成删旧组加新组，默认分享被剪除、已发出的直链失效，界面上看不出损失。 */}
          <div style={{ display: activeTab === 'groups' ? 'block' : 'none' }}>
            <MemoGroupsView
              groups={groups}
              setGroups={setGroups}
              legacyDefault={legacyDefault}
              onRefresh={loadData}
              onDirtyChange={handleGroupsDirty}
              groupsError={groupsError}
              active={activeTab === 'groups'}
            />
          </div>
          {/* 懒加载视图只在切到时挂载；chunk 加载期间显示占位，不阻塞常驻视图。 */}
          <Suspense fallback={<div style={{ padding: '24px 0', fontSize: '13px', color: 'var(--text-secondary)' }}>正在加载视图...</div>}>
            {activeTab === 'monitor' && <MonitorView />}
            {activeTab === 'analysis' && <AnalysisView />}
          </Suspense>
          <div style={{ display: activeTab === 'config' ? 'block' : 'none' }}>
            <Suspense fallback={<div style={{ padding: '24px 0', fontSize: '13px', color: 'var(--text-secondary)' }}>正在加载设置视图...</div>}>
              <MemoConfigView onDirtyChange={handleConfigDirty} />
            </Suspense>
          </div>
        </main>
      </div>
    </div>
  );
};

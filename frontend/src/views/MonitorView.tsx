import React, { useState, useEffect, useRef } from 'react';
import { TelemetryStatus, getStatus, getLogs, clearLogs, triggerCheck, forceClose } from '../api/client';
import { Play, Square, Trash2, Copy, RefreshCw } from 'lucide-react';
import { useToast } from '../components/Toast';
import { allSettled } from '../lib/compat';

export const MonitorView: React.FC = () => {
  const { showToast } = useToast();
  const [status, setStatus] = useState<TelemetryStatus | null>(null);
  const [logs, setLogs] = useState<string[]>([]);
  const [autoScroll, setAutoScroll] = useState(true);
  const [filter, setFilter] = useState('');
  const logBoxRef = useRef<HTMLDivElement>(null);

  // 在途标记：setInterval 不等待上一轮结束，单轮慢于 2 秒时请求会叠加，
  // 先发后到的旧响应还会把进度与日志改回旧值（看起来像检测倒退了）。
  // 在途期间新的 tick 直接丢弃，定时器与 visibilitychange 共用同一个 poll。
  const inflightRef = useRef(false);
  // 清屏轮次：清屏后递增，在途 poll 的响应若是清屏前那轮就丢弃，
  // 否则清完的日志会被刚回来的旧请求又写回来。
  const epochRef = useRef(0);
  // 触发/停止/清屏重入保护：上一操作没返回前按钮禁用，避免连点双发。
  const busyRef = useRef(false);
  const [actionBusy, setActionBusy] = useState(false);
  // 轮询失败：连续失败时在 HUD 给一条轻提示。只在第一次失败时 warn 一次，
  // 否则 2 秒一轮会把控制台刷满。
  const pollFailRef = useRef(0);
  const [pollFailed, setPollFailed] = useState(false);

  // 轮询状态与日志
  useEffect(() => {
    let timer: any = null;
    const poll = async () => {
      // 页面在后台时跳过：浏览器会节流定时器，但切回前台仍会堆积一次无用请求。
      // 直接跳过能省掉后台标签页每 2 秒两次 API 调用。
      if (inflightRef.current || document.hidden) return;
      inflightRef.current = true;
      const epoch = epochRef.current;
      try {
        // 两个接口互不依赖，并行取以避免两次串行往返把单轮时间翻倍。
        // 用 allSettled 而不是 all：一个失败不能把另一个已成功的结果一起丢掉，
        // 否则日志接口挂了连检测进度都跟着停更。
        // 用本地 allSettled 而不是 Promise.allSettled：后者是 ES2020 才有的 API，
        // 构建目标 es2017 不补 API，老内核走到这里 TypeError，监控页每 2 秒轮询就整页崩。
        const [sr, lr] = await allSettled([getStatus(), getLogs()]);
        if (epoch !== epochRef.current) return;
        if (sr.status === 'fulfilled') setStatus(sr.value);
        if (lr.status === 'fulfilled') setLogs(lr.value.logs || []);
        const firstErr = sr.status === 'rejected'
          ? sr.reason
          : lr.status === 'rejected' ? lr.reason : null;
        if (firstErr) {
          pollFailRef.current += 1;
          if (pollFailRef.current === 1) console.warn('监控轮询失败', firstErr);
          setPollFailed(true);
        } else {
          pollFailRef.current = 0;
          setPollFailed(false);
        }
      } finally {
        inflightRef.current = false;
      }
    };
    poll();
    timer = setInterval(poll, 2000);
    // 切回前台立刻刷新一次，避免等待下一个 2 秒周期
    const onVisible = () => { if (!document.hidden) poll(); };
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, []);

  // 自动滚屏
  useEffect(() => {
    if (autoScroll && logBoxRef.current) {
      logBoxRef.current.scrollTop = logBoxRef.current.scrollHeight;
    }
  }, [logs, autoScroll]);

  // 滚动感知：用户手动滚离底部即暂停自动滚屏，回到底部附近自动恢复。
  // 距离底部 24px 内算「在底部」，避免亚像素误差把正常滚屏判成手动上滚。
  const handleLogScroll = () => {
    const el = logBoxRef.current;
    if (!el) return;
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight <= 24;
    if (autoScroll !== nearBottom) setAutoScroll(nearBottom);
  };

  const runAction = async (fn: () => Promise<void>) => {
    if (busyRef.current) return;
    busyRef.current = true;
    setActionBusy(true);
    try { await fn(); } finally { busyRef.current = false; setActionBusy(false); }
  };

  const handleTrigger = () => runAction(async () => {
    try {
      await triggerCheck();
      showToast("已触发节点检测任务");
    } catch (e: any) {
      showToast(`触发失败: ${e.message}`, true);
    }
  });

  const handleStop = () => runAction(async () => {
    try {
      await forceClose();
      showToast("已发送强制终止信号");
    } catch (e: any) {
      showToast(`终止失败: ${e.message}`, true);
    }
  });

  const handleClear = () => runAction(async () => {
    epochRef.current++;
    try {
      await clearLogs();
      setLogs([]);
      showToast("控制台日志已清空");
    } catch (e: any) {
      showToast(`清空失败: ${e.message}`, true);
    }
  });

  const copyLogs = () => {
    const text = logs.join("\n");
    if (navigator.clipboard) {
      navigator.clipboard.writeText(text)
        .then(() => showToast("全部日志已复制"))
        .catch(() => showToast("复制失败，请手动选中", true));
    } else {
      const inp = document.createElement("input");
      inp.value = text;
      document.body.appendChild(inp);
      inp.select();
      try {
        if (document.execCommand("copy")) {
          showToast("全部日志已复制");
        } else {
          showToast("当前环境不支持自动复制，请手动选中", true);
        }
      } catch {
        showToast("当前环境不支持自动复制，请手动选中", true);
      } finally {
        inp.remove();
      }
    }
  };

  const filteredLogs = filter
    ? logs.filter(l => l.toLowerCase().includes(filter.toLowerCase()))
    : logs;

  // proxyCount / available 是检测中的实时量，后端每轮开始时把它置 0，0 是有效状态。
  // 检测中必须用 ??（用 || 会把 0 换成上一轮的旧总数）；空闲时才显示上一轮汇总。
  const checking = status?.checking === true;
  const totalShown = checking
    ? (status?.proxyCount ?? 0)
    : (status?.lastCheck?.total ?? status?.proxyCount ?? 0);
  const availableShown = checking
    ? (status?.available ?? 0)
    : (status?.lastCheck?.available ?? status?.available ?? 0);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      {/* 遥测 HUD 状态卡片 */}
      <div style={{
        background: 'var(--surface-2)',
        border: '1px solid var(--border)',
        padding: '16px 20px',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'space-between',
        flexWrap: 'wrap',
        gap: '12px'
      }}>
        <div style={{ display: 'flex', gap: '24px', flexWrap: 'wrap' }}>
          <div>
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>检测状态</div>
            <div style={{ fontSize: '15px', fontWeight: 500, color: status?.checking ? 'var(--text-primary)' : 'var(--text-secondary)' }}>
              {status?.checking ? `检测中: ${status.stepName || '处理中'}` : '空闲待命'}
            </div>
          </div>
          <div>
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>总节点数</div>
            <div style={{ fontSize: '15px', fontWeight: 500, fontFamily: 'var(--font-mono)' }}>
              {totalShown}
            </div>
          </div>
          <div>
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>可用节点</div>
            <div style={{ fontSize: '15px', fontWeight: 500, fontFamily: 'var(--font-mono)' }}>
              {availableShown}
            </div>
          </div>
          <div>
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>当前进度</div>
            <div style={{ fontSize: '15px', fontWeight: 500, fontFamily: 'var(--font-mono)' }}>
              {(() => {
                // 后端 progress 字段是“已完成个数”，总数在 proxyCount，须在此换算成百分比。
                // 阶段切换时两者会同步变化（测活阶段是总订阅数，测速阶段是存活数），因此分母一致。
                const done = status?.progress || 0;
                const total = status?.proxyCount ?? 0;
                if (total <= 0) return '0%';
                const pct = Math.min(100, Math.max(0, (done / total) * 100));
                return `${pct.toFixed(1)}%`;
              })()}
            </div>
          </div>
          {status?.eta !== undefined && status.eta > 0 && (
            <div>
              <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>预估剩余</div>
              <div style={{ fontSize: '15px', fontWeight: 500, fontFamily: 'var(--font-mono)' }}>
                {status.eta} 秒
              </div>
            </div>
          )}
        </div>

        {pollFailed && (
          <span
            title="状态与日志可能不是最新值，接口恢复后会自动清除"
            style={{ fontSize: '11px', color: 'var(--danger, #dc2626)' }}
          >
            最近刷新失败，显示的是上次成功的数据
          </span>
        )}

        <div style={{ display: 'flex', gap: '8px' }}>
          {status?.checking ? (
            <button onClick={handleStop} className="btn-danger" disabled={actionBusy}>
              <Square size={13} /> 强制停止
            </button>
          ) : (
            <button onClick={handleTrigger} className="btn-primary" disabled={actionBusy}>
              <Play size={13} /> 手动触发检测
            </button>
          )}
        </div>
      </div>

      {/* 终端控制栏与日志容器 */}
      <div style={{
        background: 'var(--surface-2)',
        border: '1px solid var(--border)',
        display: 'flex',
        flexDirection: 'column'
      }}>
        {/* 工具条 */}
        <div style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          padding: '10px 16px',
          borderBottom: '1px solid var(--border)',
          background: 'var(--surface-1)',
          flexWrap: 'wrap',
          gap: '8px'
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '12px' }}>
            <span style={{ fontSize: '13px', fontWeight: 500 }}>运行日志 (Terminal Logs)</span>
            <span className="badge">{logs.length} 行</span>
          </div>

          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <input
              type="search"
              placeholder="过滤日志..."
              aria-label="过滤运行日志"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              style={{ width: '160px', padding: '4px 8px', fontSize: '12px' }}
            />
            <button
              onClick={() => setAutoScroll(!autoScroll)}
              className="btn-ghost"
              style={{ fontSize: '12px', padding: '4px 8px' }}
            >
              {autoScroll ? "自动滚屏: 开" : "自动滚屏: 关"}
            </button>
            <button onClick={copyLogs} className="btn-ghost" style={{ fontSize: '12px', padding: '4px 8px' }}>
              <Copy size={12} aria-hidden="true" /> 复制
            </button>
            <button onClick={handleClear} className="btn-ghost" disabled={actionBusy} style={{ fontSize: '12px', padding: '4px 8px' }}>
              <Trash2 size={12} aria-hidden="true" /> 清屏
            </button>
          </div>
        </div>

        {/* 日志输出区。底色与文字跟随主题反转：
            深色主题下是白字黑底，浅色主题下是黑字白底，两边都保持高对比，
            且不会在深色界面里突兀地出现一块白色区域。 */}
        <div
          ref={logBoxRef}
          className="monitor-log"
          onScroll={handleLogScroll}
          style={{
            overflowY: 'auto',
            padding: '12px 16px',
            background: 'var(--log-bg)',
            fontFamily: 'var(--font-mono)',
            fontSize: '12px',
            lineHeight: '1.6',
            color: 'var(--log-fg)',
            whiteSpace: 'pre-wrap',
            wordBreak: 'break-all',
            border: '1px solid var(--border)'
          }}
        >
          {filteredLogs.length === 0 ? (
            <div style={{ color: 'var(--text-muted)' }}>暂无日志输出...</div>
          ) : (
            filteredLogs.map((line, i) => (
              <div key={i} style={{ borderBottom: '1px solid var(--log-rule)', padding: '1px 0' }}>
                {line}
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  );
};

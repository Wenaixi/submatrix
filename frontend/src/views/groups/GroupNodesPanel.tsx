import React, { useState } from 'react';
import { getNodesView, NodesViewResponse } from '../../api/client';
import { useToast } from '../../components/Toast';

// ---------- 组内节点明细面板 ----------
// 就地展开在组卡片下方，不遮挡上方的组配置——用户改完配置能立刻对比节点变化。
const STATE_META: Record<string, { label: string; color: string; icon: string }> = {
  alive: { label: '活跃', color: 'var(--success)', icon: '✅' },
  skipped: { label: '禁用·协议', color: 'var(--warning, #d97706)', icon: '⏸' },
  slow: { label: '禁用·速度', color: 'var(--warning, #d97706)', icon: '⏸' },
};

export const GroupNodesPanel: React.FC<{ groupName: string }> = ({ groupName }) => {
  const { showToast } = useToast();
  const [data, setData] = useState<NodesViewResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [stateFilter, setStateFilter] = useState<'all' | 'alive' | 'skipped' | 'slow'>('all');
  const [keyword, setKeyword] = useState('');
  const [page, setPage] = useState(0);
  const PAGE = 50;

  React.useEffect(() => {
    let cancelled = false;
    setKeyword('');
    setStateFilter('all');
    setPage(0);
    // r8frontviews-11：切组先清数据，loading 期间不显示上一组计数。
    setData(null);
    setLoading(true);
    getNodesView(groupName)
      .then((d) => { if (!cancelled) setData(d); })
      .catch((e: any) => { if (!cancelled) { showToast(`加载节点失败: ${e.message}`, true); setData(null); } })
      .finally(() => { if (!cancelled) setLoading(false); });
    return () => { cancelled = true; };
  }, [groupName]);

  const nodes = data?.nodes || [];
  const filtered = nodes.filter((n) => {
    if (stateFilter !== 'all' && n.state !== stateFilter) return false;
    if (keyword) {
      const k = keyword.toLowerCase();
      const hit = n.name.toLowerCase().includes(k) || (n.server || '').toLowerCase().includes(k) || (n.raw_name || '').toLowerCase().includes(k);
      if (!hit) return false;
    }
    return true;
  });
  const pageCount = Math.max(1, Math.ceil(filtered.length / PAGE));
  const cur = Math.min(page, pageCount - 1);
  const pageNodes = filtered.slice(cur * PAGE, (cur + 1) * PAGE);

  return (
    <div style={{ marginTop: '12px', borderTop: '1px solid var(--border)', paddingTop: '12px' }}>
      {/* 控制条 */}
      <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap', marginBottom: '10px' }}>
        <span style={{ fontSize: '12px', color: 'var(--text-secondary)' }}>
          {!loading && data ? `共 ${data.total} 个 · 活跃 ${data.alive} · 禁用 ${data.skipped + data.slow}` : '加载中…'}
        </span>
        <div style={{ marginLeft: 'auto', display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
          <select value={stateFilter} aria-label="按状态筛选" onChange={(e) => { setStateFilter(e.target.value as any); setPage(0); }}
            style={{ padding: '4px 8px', fontSize: '12px', background: 'var(--surface-1)', color: 'var(--text-primary)', border: '1px solid var(--border)', borderRadius: '4px' }}>
            <option value="all">全部状态</option>
            <option value="alive">仅活跃</option>
            <option value="skipped">仅协议禁用</option>
            <option value="slow">仅速度禁用</option>
          </select>
          <input placeholder="搜索名称/原始名/服务器" aria-label="搜索节点名称或服务器" type="search" value={keyword}
            onChange={(e) => { setKeyword(e.target.value); setPage(0); }}
            style={{ padding: '4px 8px', fontSize: '12px', background: 'var(--surface-1)', color: 'var(--text-primary)', border: '1px solid var(--border)', borderRadius: '4px', width: '190px' }} />
        </div>
      </div>

      {loading ? (
        <div style={{ padding: '16px', textAlign: 'center', fontSize: '12px', color: 'var(--text-secondary)' }}>加载中…</div>
      ) : !data || data.note ? (
        <div style={{ padding: '16px', textAlign: 'center', fontSize: '12px', color: 'var(--text-secondary)' }}>
          {data?.note || '暂无节点数据'}
        </div>
      ) : filtered.length === 0 ? (
        <div style={{ padding: '16px', textAlign: 'center', fontSize: '12px', color: 'var(--text-secondary)' }}>没有符合筛选条件的节点</div>
      ) : (
        <>
          <div className="table-wrapper" tabIndex={0} role="region" aria-label={`分组 ${groupName} 的节点明细`}>
            <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '11px' }}>
              <thead>
                <tr style={{ background: 'var(--surface-1)', color: 'var(--text-secondary)' }}>
                  {['状态', '名称', '原始名', '协议', '服务器', '速度'].map((h) => (
                    <th key={h} scope="col" style={{ textAlign: 'left', padding: '6px 10px', fontWeight: 500, whiteSpace: 'nowrap' }}>{h}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {pageNodes.map((n, i) => {
                  const meta = STATE_META[n.state] || STATE_META.alive;
                  return (
                    <tr key={i} style={{ borderTop: '1px solid var(--border)' }}>
                      <td style={{ padding: '5px 10px', whiteSpace: 'nowrap', color: meta.color }}>
                        {meta.icon} {meta.label}
                        {n.reason && <div style={{ fontSize: '10px', color: 'var(--text-secondary)' }}>{n.reason}</div>}
                      </td>
                      <td style={{ padding: '5px 10px', wordBreak: 'break-all', maxWidth: '260px' }}>{n.name}</td>
                      <td style={{ padding: '5px 10px', wordBreak: 'break-all', maxWidth: '260px', color: 'var(--text-secondary)' }}>{n.raw_name || '—'}</td>
                      <td style={{ padding: '5px 10px', whiteSpace: 'nowrap' }}>{n.type}</td>
                      <td style={{ padding: '5px 10px', wordBreak: 'break-all', maxWidth: '200px', color: 'var(--text-secondary)' }}>{n.server}{n.port ? `:${n.port}` : ''}</td>
                      <td style={{ padding: '5px 10px', whiteSpace: 'nowrap', color: 'var(--text-secondary)' }}>{n.speed ? `${n.speed} KB/s` : '—'}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          {pageCount > 1 && (
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginTop: '8px', fontSize: '11px', color: 'var(--text-secondary)' }}>
              <span>第 {cur + 1} / {pageCount} 页 · 共 {filtered.length} 条</span>
              <div style={{ display: 'flex', gap: '6px' }}>
                <button className="btn-ghost" disabled={cur === 0} onClick={() => setPage(cur - 1)}>上一页</button>
                <button className="btn-ghost" disabled={cur >= pageCount - 1} onClick={() => setPage(cur + 1)}>下一页</button>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  );
};

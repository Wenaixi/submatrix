import React, { useMemo, useState } from 'react';
import { getNodesView, GroupStat, NodesViewResponse } from '../../api/client';
import { useToast } from '../../components/Toast';
import { SourceStatBadges } from './SourceBlocks';
import { aggregateNodeSources, mergeSourceStats, runSourceError, sourceShort } from './sourceUtils';
import { explainGroupStat } from './statExplain';

// ---------- 组内节点明细面板 ----------
// 就地展开在组卡片下方，不遮挡上方的组配置——用户改完配置能立刻对比节点变化。
const STATE_META: Record<string, { label: string; color: string; icon: string }> = {
  alive: { label: '活跃', color: 'var(--success)', icon: '✅' },
  skipped: { label: '禁用·协议', color: 'var(--warning, #d97706)', icon: '⏸' },
  slow: { label: '禁用·速度', color: 'var(--warning, #d97706)', icon: '⏸' },
};

// 来源对照卡片：同时是筛选按钮，选中后用边框高亮（不依赖未定义的 --accent）。
const sourceCardStyle = (selected: boolean): React.CSSProperties => ({
  display: 'flex', flexDirection: 'column', gap: '6px', alignItems: 'stretch', textAlign: 'left',
  padding: '10px 12px', minWidth: 0, cursor: 'pointer', font: 'inherit', color: 'var(--text-primary)',
  border: selected ? '1px solid var(--border-black)' : '1px solid var(--border)',
  background: selected ? 'var(--surface-1)' : 'var(--surface-2)',
});

export const GroupNodesPanel: React.FC<{ groupName: string; stats?: GroupStat }> = ({ groupName, stats }) => {
  const { showToast } = useToast();
  const [data, setData] = useState<NodesViewResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [stateFilter, setStateFilter] = useState<'all' | 'alive' | 'skipped' | 'slow'>('all');
  const [keyword, setKeyword] = useState('');
  // 关键词防抖值：大组上万节点时，每个击键都全量过滤会卡住输入框；
  // 200ms 内的连续输入只跑最后一次过滤，清空时立即生效。
  const [debouncedKeyword, setDebouncedKeyword] = useState('');
  const [sourceFilter, setSourceFilter] = useState('');
  const [page, setPage] = useState(0);
  const PAGE = 50;

  React.useEffect(() => {
    let cancelled = false;
    setKeyword('');
    setDebouncedKeyword('');
    setStateFilter('all');
    setSourceFilter('');
    setPage(0);
    // r8frontviews-11：切组先清数据，loading 期间不显示上一组计数。
    setData(null);
    setLoading(true);
      getNodesView(groupName)
        .then((d) => { if (!cancelled) setData(d); })
        .catch((e: any) => { if (!cancelled) { showToast(`加载节点失败: ${e.message}`, true); setData(null); } })
        // 不用 .finally（ES2018）：Safari 13 / 旧 Android WebView 上没有它，
        // 到这里会 TypeError，节点面板永远停在加载态。改用 then 的两个分支覆盖成败。
        .then(
          () => { if (!cancelled) setLoading(false); },
          () => { if (!cancelled) setLoading(false); },
        );
    return () => { cancelled = true; };
  }, [groupName]);

  React.useEffect(() => {
    if (keyword === '') { setDebouncedKeyword(''); return; }
    const timer = window.setTimeout(() => setDebouncedKeyword(keyword), 200);
    return () => window.clearTimeout(timer);
  }, [keyword]);

  const nodes = useMemo(() => data?.nodes || [], [data]);
  // 按来源汇总：每条订阅链接一个对照块，来源顺序为节点中首次出现的顺序。
  // 配置过但拉到 0 节点/失败的来源在 nodes 里没有归属，从分组统计补进来（仅当来源归属已知，
  // 旧版 nodes-view 没有 source 字段时仍显示「重新检测」提示而不是一堆零块）。
  const aggregatedSources = useMemo(() => aggregateNodeSources(nodes), [nodes]);
  const configuredSources = stats && stats.hasData && stats.sourcesKnown ? stats.sources : undefined;
  const sourceStats = useMemo(() => mergeSourceStats(aggregatedSources, configuredSources), [aggregatedSources, configuredSources]);
  const statExp = stats ? explainGroupStat(stats) : null;
  const filtered = useMemo(() => {
    const k = debouncedKeyword.toLowerCase();
    return nodes.filter((n) => {
      if (stateFilter !== 'all' && n.state !== stateFilter) return false;
      if (sourceFilter && n.source !== sourceFilter) return false;
      if (k) {
        const hit = n.name.toLowerCase().includes(k) || (n.server || '').toLowerCase().includes(k) || (n.raw_name || '').toLowerCase().includes(k);
        if (!hit) return false;
      }
      return true;
    });
  }, [nodes, stateFilter, sourceFilter, debouncedKeyword]);
  // 是否真的施加了筛选。用于区分「筛选滤空」与「本来就没有节点」——
  // 两者对用户的含义和下一步动作完全不同。
  const hasFilter = stateFilter !== 'all' || sourceFilter !== '' || debouncedKeyword.trim() !== '';
  const pageCount = Math.max(1, Math.ceil(filtered.length / PAGE));
  const cur = Math.min(page, pageCount - 1);
  const pageNodes = filtered.slice(cur * PAGE, (cur + 1) * PAGE);

  return (
    <div style={{ marginTop: '12px', borderTop: '1px solid var(--border)', paddingTop: '12px' }}>
      {/* 与表格、抽屉共用同一份诊断；有 stats 时显示，逐节点原因表与来源卡片保持原样 */}
      {statExp?.text && (
        <div
          style={{
            marginBottom: '10px',
            fontSize: '11px',
            lineHeight: 1.45,
            color: statExp.level === 'bad' ? 'var(--danger, #dc2626)' : 'var(--text-secondary)',
          }}
        >
          {statExp.text}
        </div>
      )}
      {/* 订阅链接对照：每条订阅来源独立成块，点选即筛选该来源节点 */}
      {!loading && data && nodes.length > 0 && (
        sourceStats.length > 0 ? (
          <div style={{ marginBottom: '12px' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', marginBottom: '6px', flexWrap: 'wrap' }}>
              <span style={{ fontSize: '12px', fontWeight: 600 }}>订阅链接对照</span>
              <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>
                共 {sourceStats.length} 条来源；点某个来源只看它拉取的节点
              </span>
              {sourceFilter && (
                <button
                  type="button"
                  className="btn-ghost"
                  style={{ padding: '2px 8px', fontSize: '11px' }}
                  onClick={() => { setSourceFilter(''); setPage(0); }}
                >
                  显示全部来源
                </button>
              )}
            </div>
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(230px, 1fr))', gap: '8px' }}>
              <button
                type="button"
                aria-pressed={sourceFilter === ''}
                title="显示全部来源的节点"
                onClick={() => { setSourceFilter(''); setPage(0); }}
                style={sourceCardStyle(sourceFilter === '')}
              >
                <div style={{ display: 'flex', justifyContent: 'space-between', gap: '8px', fontSize: '11px' }}>
                  <strong>全部来源</strong>
                  <span style={{ color: 'var(--text-secondary)' }}>{data.total} 个节点</span>
                </div>
                <SourceStatBadges stat={{ source: '', total: data.total, alive: data.alive, skipped: data.skipped, slow: data.slow }} />
              </button>
              {sourceStats.map((s, i) => {
                const selected = sourceFilter === s.source;
                const protocols = s.protocols ? Object.entries(s.protocols).sort((a, b) => b[1] - a[1]) : [];
                return (
                  <button
                    key={s.source}
                    type="button"
                    aria-pressed={selected}
                    title={`${s.source}（点击只看该来源拉取的节点）`}
                    onClick={() => { setSourceFilter(selected ? '' : s.source); setPage(0); }}
                    style={sourceCardStyle(selected)}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', gap: '8px', fontSize: '11px', minWidth: 0 }}>
                      <strong style={{ flexShrink: 0 }}>来源 {i + 1}</strong>
                      <span style={{ color: 'var(--text-secondary)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {sourceShort(s.source)}
                      </span>
                    </div>
                    <div style={{ fontSize: '11px', color: 'var(--text-secondary)', wordBreak: 'break-all', lineHeight: 1.4 }}>
                      {s.source.startsWith('local://') ? '本地导入的节点文本' : s.source}
                    </div>
                    <SourceStatBadges
                      stat={s}
                      runError={runSourceError(stats?.run?.sources, s.source)}
                    />
                    {protocols.length > 0 && (
                      <div style={{ fontSize: '10px', color: 'var(--text-secondary)' }}>
                        协议：{protocols.slice(0, 5).map(([k, v]) => `${k} ${v}`).join(' · ')}
                      </div>
                    )}
                  </button>
                );
              })}
            </div>
          </div>
        ) : (
          <div style={{
            marginBottom: '10px', fontSize: '11px', color: 'var(--text-secondary)',
            background: 'var(--surface-1)', border: '1px solid var(--border)', padding: '8px 10px',
          }}>
            该组节点明细来自旧版产物，缺少订阅来源信息；重新检测一次后这里会出现每条订阅链接的独立对照块。
          </div>
        )
      )}

      {/* 控制条 */}
      <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap', marginBottom: '10px' }}>
        <span style={{ fontSize: '12px', color: 'var(--text-secondary)' }}>
          {!loading && data ? `共 ${data.total} 个 · 活跃 ${data.alive} · 禁用 ${data.skipped + data.slow}${sourceFilter ? ` · 当前来源 ${filtered.length} 个` : ''}` : '加载中…'}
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
        // 必须区分「节点本身就是空」与「筛选把结果滤空了」。
        // 产物存在但 nodes 为空时 note 不会出现，原来会落到这一支，
        // 对没有任何筛选条件的用户显示「没有符合筛选条件的节点」——
        // 人会以为自己误设了筛选，反复去找根本不存在的开关。
        hasFilter ? (
          <div style={{ padding: '16px', textAlign: 'center', fontSize: '12px', color: 'var(--text-secondary)' }}>
            没有符合当前筛选条件的节点。可以试试清空搜索词、把状态切回「全部状态」，
            或取消来源卡片上的筛选。
          </div>
        ) : (
          <div style={{ padding: '16px', textAlign: 'center', fontSize: '12px', color: 'var(--text-secondary)' }}>
            {data.total === 0
              ? '本组这一轮没有任何节点落盘。请到抽屉里确认订阅链接能拉到节点，或查看「运行日志」里的拉取错误。'
              : '本组落盘的节点数为 0，但统计显示有总量，可能产物正在更新。稍后刷新或重跑一次检测。'}
          </div>
        )
      ) : (
        <>
          <div className="table-wrapper" tabIndex={0} role="region" aria-label={`分组 ${groupName} 的节点明细`}>
            <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '11px' }}>
              {/* 列名与表头保持一致：读屏用户先听到表格用途，再逐列导航 */}
              <caption className="visually-hidden">
                分组 {groupName} 的节点明细：状态、名称、原始名、协议、服务器、速度、来源
              </caption>
              <thead>
                <tr style={{ background: 'var(--surface-1)', color: 'var(--text-secondary)' }}>
                  {['状态', '名称', '原始名', '协议', '服务器', '速度', '来源'].map((h) => (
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
                      <td title={n.source || ''} style={{ padding: '5px 10px', wordBreak: 'break-all', maxWidth: '180px', color: 'var(--text-secondary)' }}>{n.source ? sourceShort(n.source) : '—'}</td>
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

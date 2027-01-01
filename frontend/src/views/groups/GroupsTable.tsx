import React from 'react';
import { Pencil, Eye, Trash2, ArrowUp, ArrowDown, Link2, Play, GripVertical, RefreshCw } from 'lucide-react';
import { GroupItem, GroupStat } from '../../api/client';
import { Switch } from '../../components/Switch';
import { NumericSpinner } from './NumericSpinner';
import { usePointerReorder } from '../../hooks/usePointerReorder';
import { explainGroupStat, statBadge } from './statExplain';
import {
  getGroupName, isGroupEnabled, getGroupUrls, hasLocalContent, getCheckAlive, getPriority, describeGroup,
} from './model';

interface GroupsTableProps {
  groups: GroupItem[];
  /** 每组最近一轮的统计（总节点 / 可用 / 跳过 / 慢速），按组名索引 */
  stats?: Record<string, GroupStat>;
  /** 保存进行中：行内启用开关暂时禁用，避免与保存请求交错 */
  saving?: boolean;
  onToggleEnabled: (idx: number, checked: boolean) => void;
  onToggleCheckAlive: (idx: number, checked: boolean) => void;
  onPriorityChange: (idx: number, next: number) => void;
  onOpenDetail: (idx: number) => void;
  onOpenNodes: (idx: number) => void;
  onOpenShares: (idx: number) => void;
  onTriggerGroupCheck: (idx: number) => void;
  onDelete: (idx: number) => void;
  /** 正在拉取的组名集合：这些行显示「拉取中」并禁用重复触发 */
  checkingGroups?: Record<string, unknown>;
  // 键盘可达的重排出口：与拖拽共用同一重编号逻辑
  onMove: (from: number, to: number) => void;
}

const TH: React.CSSProperties = {
  textAlign: 'left', padding: '8px 12px', fontSize: '11px', fontWeight: 500,
  color: 'var(--text-secondary)', borderBottom: '1px solid var(--border)', whiteSpace: 'nowrap',
};
const TD: React.CSSProperties = { padding: '8px 12px', fontSize: '12px', verticalAlign: 'middle' };

export const GroupsTable: React.FC<GroupsTableProps> = (p) => {
  // 指针重排：鼠标直接拖、触摸长按后拖；提交统一走 onMove，
  // 与键盘上移/下移是同一个重编号出口，不会写出两套顺序语义。
  const reorder = usePointerReorder({ count: p.groups.length, onCommit: p.onMove });
  return (
    <div className="table-wrapper table-wrapper--stack" tabIndex={0} role="region" aria-labelledby="groups-table-caption">
      <table>
        {/* 表格必须有可访问名称；caption 视觉隐藏但保留在无障碍树中 */}
        <caption id="groups-table-caption" className="visually-hidden">节点分组列表，可横向滚动</caption>
        <thead>
          <tr>
            <th scope="col" style={TH}>组名</th>
            <th scope="col" style={TH}>备注</th>
            <th scope="col" style={TH}>启用</th>
            <th scope="col" style={TH}>优先级</th>
            <th scope="col" style={TH}>测活总控</th>
            <th scope="col" style={TH}>摘要</th>
            <th scope="col" style={TH}>节点统计</th>
            <th scope="col" style={TH}>源数</th>
            <th scope="col" style={{ ...TH, textAlign: 'right' }}>操作</th>
          </tr>
        </thead>
        <tbody>
          {p.groups.map((g, idx) => {
            const name = getGroupName(g);
            const remark = g.Remark ?? g.remark ?? '';
            const enabled = isGroupEnabled(g);
            // 正在拉取：按钮换成转圈图标并禁用，让用户看到「它在跑」。
            // 单组检测要数分钟，原来只弹一句「已启动」就再无痕迹。
            const checking = !!p.checkingGroups?.[name];
            const urls = getGroupUrls(g);
            const stat = p.stats?.[name];
            const isDrag = reorder.draggingIdx === idx;
            const isOver = reorder.overIdx === idx && reorder.draggingIdx !== null && reorder.draggingIdx !== idx;
            // key 优先用组名（稳定且语义清晰）；空名或异常重名时退回带下标的兜底，避免冲突。
            const rowKey = name ? (p.groups.filter((x) => getGroupName(x) === name).length > 1 ? `${name}__${idx}` : name) : `__empty__${idx}`;
            return (
              <tr
                key={rowKey}
                className="groups-row"
                data-reorder-row
                style={{
                  borderBottom: '1px solid var(--border)',
                  opacity: isDrag ? 0.5 : enabled ? 1 : 0.6,
                  // --accent 在全仓未定义，用已定义且深浅主题都有值的 --border-black 保证高亮可见
                  outline: isOver ? '2px dashed var(--border-black)' : 'none',
                  outlineOffset: '-2px',
                }}
              >
                {/* 行表头：桌面上粘性置左，窄屏堆叠时成为卡片标题 */}
                <th scope="row" style={{ ...TD, fontFamily: 'var(--font-mono)', fontWeight: 500 }}>
                  {/* 拖拽把手：只服务指针用户（键盘用户用上移/下移按钮），
                      因此对无障碍树隐藏，不伪装成按钮。 */}
                  <span className="row-grip" {...reorder.gripProps(idx)} aria-hidden="true" title="拖动排序">
                    <GripVertical size={14} aria-hidden="true" />
                  </span>
                  {/* 组名合法字符集没有空格，长串无法靠 break-word 换行；
                      必须自己省略，否则卡片被撑出横向滚动，且全名靠 title 仍可查看 */}
                  <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={name}>
                    {name}
                  </span>
                </th>
                <td className="stack-label" style={{ ...TD, color: 'var(--text-secondary)', ['--stack-label' as any]: "'备注：'" }}>{remark || '—'}</td>
                <td className="stack-label" style={{ ...TD, ['--stack-label' as any]: "'启用：'" }}>
                  <Switch checked={enabled} disabled={p.saving} ariaLabel={`启用分组 ${name}`} onChange={(c) => p.onToggleEnabled(idx, c)} />
                </td>
                <td className="stack-label" style={{ ...TD, ['--stack-label' as any]: "'优先级：'" }}>
                  <NumericSpinner value={getPriority(g)} ariaLabel={`分组 ${name} 的优先级`} onChange={(n) => p.onPriorityChange(idx, n)} min={-999} />
                </td>
                <td className="stack-label" style={{ ...TD, ['--stack-label' as any]: "'测活总控：'" }}>
                  <Switch checked={getCheckAlive(g)} ariaLabel={`分组 ${name} 的连通测活`} onChange={(c) => p.onToggleCheckAlive(idx, c)} />
                </td>
                <td className="stack-label" style={{ ...TD, ['--stack-label' as any]: "'摘要：'" }}>
                  <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                    {describeGroup(g).map((tag) => (
                      <span key={tag} className="badge">{tag}</span>
                    ))}
                  </div>
                </td>
                <td className="stack-label" style={{ ...TD, ['--stack-label' as any]: "'节点统计：'" }}>
                  {stat ? (
                    (() => {
                      const exp = explainGroupStat(stat);
                      const badge = statBadge(stat);
                      // 诊断只看结构化事实：即使 hasData=false 也要调用，不能只在有数据时才显示。
                      return (
                        <div
                          style={{ display: 'flex', flexDirection: 'column', gap: '2px', whiteSpace: 'nowrap' }}
                          title={stat.hasData
                            ? `总节点 ${stat.total} · 可用 ${stat.alive} · 跳过 ${stat.skipped} · 慢速 ${stat.slow}${stat.updatedAt ? ` · 更新于 ${stat.updatedAt}` : ''}${exp.text ? `\n${exp.text}` : ''}`
                            : exp.text}
                        >
                          {stat.hasData && (
                            <>
                              <span style={{ fontFamily: 'var(--font-mono)', fontSize: '11px' }}>
                                总节点 <strong>{stat.total}</strong> · 可用 <strong>{stat.alive}</strong>
                                {badge && (
                                  <span
                                    style={{
                                      marginLeft: '6px',
                                      fontSize: '10px',
                                      color: exp.level === 'bad' ? 'var(--danger, #dc2626)' : 'var(--text-secondary)',
                                    }}
                                  >
                                    {badge}
                                  </span>
                                )}
                              </span>
                              <span style={{ fontSize: '10px', color: 'var(--text-secondary)' }}>
                                跳过 {stat.skipped} · 慢速 {stat.slow}
                              </span>
                            </>
                          )}
                          {/* 异常态把成因直接写在行里：只靠 title 悬停对触屏与键盘用户不可达；无数据时同样显示 */}
                          {exp.text && (
                            <span
                              style={{
                                fontSize: '10px',
                                lineHeight: 1.45,
                                whiteSpace: 'normal',
                                maxWidth: '34ch',
                                color: exp.level === 'bad' ? 'var(--danger, #dc2626)' : 'var(--text-secondary)',
                              }}
                            >
                              {exp.text}
                            </span>
                          )}
                        </div>
                      );
                    })()
                  ) : (
                    <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>未检测</span>
                  )}
                </td>
                <td className="stack-label" style={{ ...TD, color: urls.length === 0 && !hasLocalContent(g) ? 'var(--danger, #dc2626)' : 'var(--text-secondary)', ['--stack-label' as any]: "'源数：'" }}>
                  {urls.length === 0 ? (hasLocalContent(g) ? '本地' : '0（保存会被拒绝）') : urls.length}
                </td>
                <td className="stack-label row-actions" style={{ ...TD, textAlign: 'right', whiteSpace: 'nowrap', ['--stack-label' as any]: "'操作：'" }}>
                  {/* 图标按钮必须有可访问名称，且重名按钮要用分组名消歧 */}
                  <button className="btn-ghost" style={{ padding: '4px 6px' }} onClick={() => p.onOpenDetail(idx)} aria-label={`详细编辑分组 ${name}`}>
                    <Pencil size={13} aria-hidden="true" />
                  </button>
                  <button className="btn-ghost" style={{ padding: '4px 6px', marginLeft: '4px' }} onClick={() => p.onOpenNodes(idx)} aria-label={`查看分组 ${name} 的节点`}>
                    <Eye size={13} aria-hidden="true" />
                  </button>
                  {/* 分享入口：点开底部面板管理该组的分享码，取代原侧栏「分享管理」页 */}
                  <button className="btn-ghost" style={{ padding: '4px 6px', marginLeft: '4px' }} onClick={() => p.onOpenShares(idx)} aria-label={`管理分组 ${name} 的分享链接`}>
                    <Link2 size={13} aria-hidden="true" />
                  </button>
                  {/* 单组拉取：只重跑这一组，不等整轮全量；禁用组灰掉不可点 */}
                  <button
                    className="btn-ghost"
                    style={{ padding: '4px 6px', marginLeft: '4px', opacity: enabled ? 1 : 0.4 }}
                    onClick={() => p.onTriggerGroupCheck(idx)}
                    disabled={!enabled || checking}
                    aria-label={checking ? `分组 ${name} 正在拉取中` : `拉取分组 ${name}`}
                    title={
                      !enabled
                        ? '分组已禁用'
                        : checking
                          ? '本组正在拉取检测，完成后统计会自动更新'
                          : '单独启动本组拉取节点检测'
                    }
                  >
                    {checking
                      ? <RefreshCw size={13} aria-hidden="true" className="spin" />
                      : <Play size={13} aria-hidden="true" />}
                  </button>
                  {/* 键盘可达的重排：替代不可访问的双击与拖拽 */}
                  <button className="btn-ghost" style={{ padding: '4px 6px', marginLeft: '4px' }} onClick={() => p.onMove(idx, idx - 1)} disabled={idx === 0} aria-label={`上移分组 ${name}`}>
                    <ArrowUp size={13} aria-hidden="true" />
                  </button>
                  <button className="btn-ghost" style={{ padding: '4px 6px', marginLeft: '4px' }} onClick={() => p.onMove(idx, idx + 1)} disabled={idx === p.groups.length - 1} aria-label={`下移分组 ${name}`}>
                    <ArrowDown size={13} aria-hidden="true" />
                  </button>
                  <button className="btn-danger" style={{ padding: '4px 6px', marginLeft: '4px' }} onClick={() => p.onDelete(idx)} aria-label={`删除分组 ${name}`}>
                    <Trash2 size={13} aria-hidden="true" />
                  </button>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
};

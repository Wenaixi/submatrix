import React from 'react';
import { Pencil, Eye, Trash2 } from 'lucide-react';
import { GroupItem } from '../../api/client';
import { Switch } from '../../components/Switch';
import { NumericSpinner } from './NumericSpinner';
import {
  getGroupName, isGroupEnabled, getGroupUrls, getCheckAlive, getPriority, describeGroup,
} from './model';

interface GroupsTableProps {
  groups: GroupItem[];
  draggingIdx: number | null;
  overIdx: number | null;
  onToggleEnabled: (idx: number, checked: boolean) => void;
  onToggleCheckAlive: (idx: number, checked: boolean) => void;
  onPriorityChange: (idx: number, next: number) => void;
  onOpenDetail: (idx: number) => void;
  onOpenNodes: (idx: number) => void;
  onDelete: (idx: number) => void;
  onDragStart: (idx: number) => void;
  onDragEnter: (idx: number) => void;
  onDrop: (idx: number) => void;
  onDragEnd: () => void;
}

const TH: React.CSSProperties = {
  textAlign: 'left', padding: '8px 12px', fontSize: '11px', fontWeight: 500,
  color: 'var(--text-secondary)', borderBottom: '1px solid var(--border)', whiteSpace: 'nowrap',
};
const TD: React.CSSProperties = { padding: '8px 12px', fontSize: '12px', verticalAlign: 'middle' };

export const GroupsTable: React.FC<GroupsTableProps> = (p) => {
  return (
    <div style={{ border: '1px solid var(--border)', background: 'var(--surface-2)', overflowX: 'auto' }}>
      <table style={{ width: '100%', borderCollapse: 'collapse' }}>
        <thead>
          <tr>
            <th style={TH}>组名</th>
            <th style={TH}>备注</th>
            <th style={TH}>启用</th>
            <th style={TH}>优先级</th>
            <th style={TH}>测活总控</th>
            <th style={TH}>摘要</th>
            <th style={TH}>源数</th>
            <th style={{ ...TH, textAlign: 'right' }}>操作</th>
          </tr>
        </thead>
        <tbody>
          {p.groups.map((g, idx) => {
            const name = getGroupName(g);
            const remark = g.Remark ?? g.remark ?? '';
            const enabled = isGroupEnabled(g);
            const urls = getGroupUrls(g);
            const isDrag = p.draggingIdx === idx;
            const isOver = p.overIdx === idx && p.draggingIdx !== null && p.draggingIdx !== idx;
            return (
              <tr
                key={idx}
                className="groups-row"
                draggable
                onDragStart={(e) => {
                  const t = e.target as HTMLElement;
                  if (t.closest('input, button, select, textarea')) { e.preventDefault(); return; }
                  p.onDragStart(idx);
                  e.dataTransfer.effectAllowed = 'move';
                }}
                onDragOver={(e) => { e.preventDefault(); e.dataTransfer.dropEffect = 'move'; }}
                onDragEnter={() => p.onDragEnter(idx)}
                onDrop={(e) => { e.preventDefault(); p.onDrop(idx); }}
                onDragEnd={p.onDragEnd}
                onDoubleClick={() => p.onOpenDetail(idx)}
                style={{
                  borderBottom: '1px solid var(--border)',
                  opacity: isDrag ? 0.5 : enabled ? 1 : 0.6,
                  // --accent 在全仓未定义，用已定义且深浅主题都有值的 --border-black 保证高亮可见
                  outline: isOver ? '2px dashed var(--border-black)' : 'none',
                  outlineOffset: '-2px',
                  cursor: 'grab',
                }}
              >
                <td style={{ ...TD, fontFamily: 'var(--font-mono)', fontWeight: 500 }}>{name}</td>
                <td style={{ ...TD, color: 'var(--text-secondary)' }}>{remark || '—'}</td>
                <td style={TD}>
                  <Switch checked={enabled} onChange={(c) => p.onToggleEnabled(idx, c)} />
                </td>
                <td style={TD}>
                  <NumericSpinner value={getPriority(g)} onChange={(n) => p.onPriorityChange(idx, n)} min={-999} />
                </td>
                <td style={TD}>
                  <Switch checked={getCheckAlive(g)} onChange={(c) => p.onToggleCheckAlive(idx, c)} />
                </td>
                <td style={TD}>
                  <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                    {describeGroup(g).map((tag) => (
                      <span key={tag} className="badge">{tag}</span>
                    ))}
                  </div>
                </td>
                <td style={{ ...TD, color: urls.length === 0 ? 'var(--danger, #dc2626)' : 'var(--text-secondary)' }}>
                  {urls.length === 0 ? '0（保存会被拒绝）' : urls.length}
                </td>
                <td style={{ ...TD, textAlign: 'right', whiteSpace: 'nowrap' }}>
                  <button className="btn-ghost" style={{ padding: '4px 6px' }} onClick={() => p.onOpenDetail(idx)} title="详细编辑">
                    <Pencil size={13} />
                  </button>
                  <button className="btn-ghost" style={{ padding: '4px 6px', marginLeft: '4px' }} onClick={() => p.onOpenNodes(idx)} title="查看节点">
                    <Eye size={13} />
                  </button>
                  <button className="btn-danger" style={{ padding: '4px 6px', marginLeft: '4px' }} onClick={() => p.onDelete(idx)} title="删除分组">
                    <Trash2 size={13} />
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

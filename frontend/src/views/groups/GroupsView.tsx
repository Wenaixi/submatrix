import React, { useState } from 'react';
import { Plus, Save } from 'lucide-react';
import { GroupItem, saveGroups, toggleGroup } from '../../api/client';
import { useToast } from '../../components/Toast';
import { GroupsTable } from './GroupsTable';
import { GroupDetailDrawer } from './GroupDetailDrawer';
import { GroupNodesPanel } from './GroupNodesPanel';
import {
  patchGroup, getGroupName, getGroupUrls, newGroupTemplate, validateGroupName,
} from './model';

interface GroupsViewProps {
  groups: GroupItem[];
  setGroups: React.Dispatch<React.SetStateAction<GroupItem[]>>;
  apiKey: string;
  onRefresh: () => void;
}

// 订阅直链只在非标准端口时拼接端口：从 443/80 打开时 location.port 为空。
function groupLinks(name: string, apiKey: string) {
  const portStr = location.port ? ':' + location.port : '';
  const base = `${location.protocol}//${location.hostname}${portStr}/group/${encodeURIComponent(name)}`;
  const token = apiKey ? `?token=${encodeURIComponent(apiKey)}` : '';
  return {
    mihomo: `${base}/mihomo.yaml${token}`,
    all: `${base}/all.yaml${token}`,
  };
}

export const GroupsView: React.FC<GroupsViewProps> = ({ groups, setGroups, apiKey, onRefresh }) => {
  const { showToast } = useToast();
  const [saving, setSaving] = useState(false);
  const [dragIdx, setDragIdx] = useState<number | null>(null);
  const [overIdx, setOverIdx] = useState<number | null>(null);
  const [detailIdx, setDetailIdx] = useState<number | null>(null);
  const [nodesIdx, setNodesIdx] = useState<number | null>(null);
  const [dirty, setDirty] = useState(0);

  const markDirty = () => setDirty((n) => n + 1);

  const copyLink = (url: string) => {
    if (navigator.clipboard) {
      navigator.clipboard.writeText(url).then(() => showToast('订阅链接已复制'));
      return;
    }
    const inp = document.createElement('input');
    inp.value = url;
    document.body.appendChild(inp);
    inp.select();
    document.execCommand('copy');
    inp.remove();
    showToast('订阅链接已复制');
  };

  const handleToggleEnabled = async (idx: number, checked: boolean) => {
    const g = groups[idx];
    const name = getGroupName(g);
    setGroups((prev) => patchGroup(prev, idx, { enabled: checked }));
    markDirty();
    try {
      await toggleGroup(name, checked);
    } catch (err) {
      setGroups((prev) => patchGroup(prev, idx, { enabled: !checked }));
      showToast(`切换失败: ${err instanceof Error ? err.message : String(err)}`, true);
    }
  };

  const handleToggleCheckAlive = (idx: number, checked: boolean) => {
    setGroups((prev) => patchGroup(prev, idx, { check_alive: checked }));
    markDirty();
  };

  const handlePriorityChange = (idx: number, next: number) => {
    setGroups((prev) => patchGroup(prev, idx, { priority: next }));
    markDirty();
  };

  const handleDrop = (to: number) => {
    if (dragIdx === null || dragIdx === to) { setDragIdx(null); setOverIdx(null); return; }
    setGroups((prev) => {
      const copy = [...prev];
      const [moved] = copy.splice(dragIdx, 1);
      copy.splice(to, 0, moved);
      // 拖拽重排统一把优先级重编号为连续整数，覆盖先前的手填值。
      const renumbered = copy.map((g, i) => {
        const one = [{ ...g }];
        return patchGroup(one, 0, { priority: i })[0];
      });
      return renumbered;
    });
    markDirty();
    setDragIdx(null);
    setOverIdx(null);
    showToast('顺序已调整，点击「保存配置」生效');
  };

  // 键盘重排：与拖拽共用同一出口（统一重编号优先级），保证两条路径不会写出两套顺序语义。
  const handleMove = (from: number, to: number) => {
    if (to < 0 || to >= groups.length || from === to) return;
    setGroups((prev) => {
      const copy = [...prev];
      const [moved] = copy.splice(from, 1);
      copy.splice(to, 0, moved);
      return copy.map((g, i) => patchGroup([{ ...g }], 0, { priority: i })[0]);
    });
    markDirty();
    showToast(`已${to < from ? '上移' : '下移'}分组，点击「保存配置」生效`);
  };

  const handleAdd = () => {
    let i = groups.length + 1;
    while (groups.some((g) => getGroupName(g) === 'group-' + i)) i++;
    setGroups((prev) => [...prev, newGroupTemplate('group-' + i)]);
    markDirty();
    showToast('已创建新分组，请在详情中补齐订阅源');
  };

  const handleDelete = (idx: number) => {
    const name = getGroupName(groups[idx]);
    if (!confirm(`确定删除分组 [${name}] 吗？`)) return;
    setGroups((prev) => prev.filter((_, i) => i !== idx));
    setDetailIdx(null);
    markDirty();
    showToast('分组已移除，点击「保存配置」写入配置');
  };

  const handleApplyDetail = (next: GroupItem) => {
    if (detailIdx === null) return;
    setGroups((prev) => {
      const copy = [...prev];
      copy[detailIdx] = next;
      return copy;
    });
    setDetailIdx(null);
    markDirty();
    showToast('已更新该组，点击「保存配置」生效');
  };

  const handleSave = async () => {
    // 提交前本地校验，避免必然的 400。
    for (let i = 0; i < groups.length; i++) {
      const nameErr = validateGroupName(getGroupName(groups[i]), groups, i);
      if (nameErr) { showToast(`第 ${i + 1} 组：${nameErr}`, true); return; }
      if (getGroupUrls(groups[i]).length === 0) {
        showToast(`第 ${i + 1} 组：订阅源不能为空，至少保留一条`, true);
        return;
      }
    }
    setSaving(true);
    try {
      await saveGroups(groups);
      setDirty(0);
      showToast('配置已保存并立即生效');
      onRefresh();
    } catch (err) {
      // 保存失败时保留未保存状态，不清 dirty。
      showToast(`保存失败: ${err instanceof Error ? err.message : String(err)}`, true);
    } finally {
      setSaving(false);
    }
  };

  const detailGroup = detailIdx !== null ? groups[detailIdx] : null;
  const nodesName = nodesIdx !== null ? getGroupName(groups[nodesIdx]) : '';

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      <div style={{
        display: 'flex', alignItems: 'center', justifyContent: 'space-between',
        padding: '16px 20px', background: 'var(--surface-2)', border: '1px solid var(--border)',
        flexWrap: 'wrap', gap: '12px',
      }}>
        <div>
          <h2 style={{ fontSize: '18px', fontWeight: 500, color: 'var(--text-primary)' }}>节点分组</h2>
          <p style={{ fontSize: '13px', color: 'var(--text-secondary)', marginTop: '2px' }}>
            管理节点分组与测活改名规则，分流或聚合订阅。
            {dirty > 0 && <span style={{ color: 'var(--accent, #2563eb)', marginLeft: '8px' }}>有未保存改动</span>}
          </p>
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <button className="btn-ghost" onClick={() => { setGroups((prev) => prev.map((g) => patchGroup([g], 0, { enabled: true })[0])); markDirty(); }}>全部启用</button>
          <button className="btn-ghost" onClick={() => { setGroups((prev) => prev.map((g) => patchGroup([g], 0, { enabled: false })[0])); markDirty(); }}>全部停用</button>
          <button onClick={handleAdd}><Plus size={14} aria-hidden="true" /> 新增分组</button>
          <button onClick={handleSave} className="btn-primary" disabled={saving}>
            <Save size={14} aria-hidden="true" /> {saving ? '正在保存...' : '保存配置'}
          </button>
        </div>
      </div>

      <GroupsTable
        groups={groups}
        draggingIdx={dragIdx}
        overIdx={overIdx}
        onToggleEnabled={handleToggleEnabled}
        onToggleCheckAlive={handleToggleCheckAlive}
        onPriorityChange={handlePriorityChange}
        onOpenDetail={(i) => setDetailIdx(i)}
        onOpenNodes={(i) => setNodesIdx(nodesIdx === i ? null : i)}
        onDelete={handleDelete}
        onMove={handleMove}
        onDragStart={setDragIdx}
        onDragEnter={setOverIdx}
        onDrop={handleDrop}
        onDragEnd={() => { setDragIdx(null); setOverIdx(null); }}
      />

      {nodesIdx !== null && (
        <div style={{ border: '1px solid var(--border)', background: 'var(--surface-2)', padding: '12px 16px' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px', marginBottom: '8px', flexWrap: 'wrap' }}>
            <span style={{ fontSize: '13px' }}>节点明细：{nodesName}</span>
            <button className="btn-primary" style={{ padding: '4px 8px' }} onClick={() => copyLink(groupLinks(nodesName, apiKey).mihomo)}>复制完整订阅</button>
            <button className="btn-ghost" style={{ padding: '4px 8px' }} onClick={() => copyLink(groupLinks(nodesName, apiKey).all)}>复制纯节点池</button>
          </div>
          <GroupNodesPanel groupName={nodesName} />
        </div>
      )}

      {/* 抽屉始终挂载：原生 dialog 的模态状态由浏览器持有，
          卸载节点会让 close() 无处调用而残留遮罩。 */}
      <GroupDetailDrawer
        open={detailIdx !== null}
        groups={groups}
        selfIdx={detailIdx ?? 0}
        onClose={() => setDetailIdx(null)}
        onApply={handleApplyDetail}
        onDelete={() => detailIdx !== null && handleDelete(detailIdx)}
      />
    </div>
  );
};

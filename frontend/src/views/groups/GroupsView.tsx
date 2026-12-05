import React, { useEffect, useRef, useState } from 'react';
import { Plus, Save } from 'lucide-react';
import { GroupItem, getConfig, saveGroups, toggleGroup } from '../../api/client';
import { useToast } from '../../components/Toast';
import { GroupsTable } from './GroupsTable';
import { GroupDetailDrawer } from './GroupDetailDrawer';
import { GroupNodesPanel } from './GroupNodesPanel';
import { GroupSharesPanel } from './GroupSharesPanel';
import { ExportDialog } from './ExportDialog';
import {
  patchGroup, getGroupName, getGroupUrls, newGroupTemplate, validateGroupName,
} from './model';

interface GroupsViewProps {
  groups: GroupItem[];
  setGroups: React.Dispatch<React.SetStateAction<GroupItem[]>>;
  onRefresh: () => void;
}

/**
 * 后端 config.go 里 platforms 的默认清单。
 * 配置未写该项或写成空值时，后端就用这四个，预览必须与之一致。
 */
const DEFAULT_PLATFORMS = ['iprisk', 'openai', 'gemini', 'youtube'];

/**
 * 从 config.yaml 原文里解析 platforms 列表。
 *
 * 为什么手写行解析而不是引入 YAML 库：这里只需要读一个已知形态的
 * 二级列表（`platforms:` 后跟若干 `  - xxx`），引入解析库会让前端包体
 * 增加几十 KB，且要处理任意 YAML 的所有边界情况，收益不成比例。
 * 解析失败或该项不存在都返回空数组，调用方回退到默认清单。
 */
function parsePlatforms(yaml: string): string[] {
  const lines = yaml.split('\n');
  const out: string[] = [];
  let inBlock = false;
  for (const raw of lines) {
    const line = raw.replace(/\r$/, '');
    if (/^platforms\s*:/.test(line)) {
      inBlock = true;
      continue;
    }
    if (!inBlock) continue;
    // 块内的列表项：允许 2~4 空格缩进
    const m = line.match(/^\s{2,4}-\s+(.+)$/);
    if (m) {
      // 去掉行尾注释与引号
      const v = m[1].split('#')[0].trim().replace(/^['"]|['"]$/g, '');
      if (v) out.push(v);
      continue;
    }
    // 遇到空行继续；遇到非列表项（下一个顶层键）则结束
    if (line.trim() === '') continue;
    break;
  }
  return out;
}

export const GroupsView: React.FC<GroupsViewProps> = ({ groups, setGroups, onRefresh }) => {
  const { showToast } = useToast();
  const [saving, setSaving] = useState(false);
  const [dragIdx, setDragIdx] = useState<number | null>(null);
  const [overIdx, setOverIdx] = useState<number | null>(null);
  const [detailIdx, setDetailIdx] = useState<number | null>(null);
  const [nodesIdx, setNodesIdx] = useState<number | null>(null);
  // 分享面板当前瞄准的组下标，null 表示面板关闭
  const [sharesIdx, setSharesIdx] = useState<number | null>(null);
  const [dirty, setDirty] = useState(0);
  // 导出面板当前瞄准的组名，null 表示面板关闭
  const [exportGroup, setExportGroup] = useState<string | null>(null);
  /**
   * 全局平台清单，供命名预览生成流媒体标签。
   *
   * platforms 是全局配置项（不在组内），且配成空值时后端会回退到默认清单。
   * 这里同样如此：配置里没写该项就用后端默认的四个，保证预览与落盘一致。
   */
  const [platforms, setPlatforms] = useState<string[]>(DEFAULT_PLATFORMS);

  useEffect(() => {
    let live = true;
    getConfig()
      .then(r => {
        if (!live) return;
        const parsed = parsePlatforms(r.content);
        if (parsed.length) setPlatforms(parsed);
      })
      .catch(() => {
        // 取不到配置时沿用默认清单，不影响预览的基础功能
      });
    return () => {
      live = false;
    };
  }, []);

  const markDirty = () => setDirty((n) => n + 1);

  // 改名清单：旧组名 → 新组名。
  //
  // 只在「抽屉里确认改名」这一刻捕获，而不是保存时靠比对前后列表来推断。
  // 后一种做法分不清「删掉 A、加了 B」与「A 改名为 B」，猜错会把 A 的
  // 默认分享链接改挂到无关的 B 上，已发出去的链接就指向了错误的组。
  //
  // 用旧组名做 key 而非下标：删组会让下标移位，组名在改名之前是稳定的。
  // 链式改名 A→B→C 时把 A 的值更新成 C，保持「起点 → 终点」一对。
  const pendingRenames = useRef<Map<string, string>>(new Map());

  // 保存重入锁。saving 是异步 state，第一次点击后到重新渲染前按钮仍可点，
  // 光靠 disabled 拦不住连点导致的并发保存。ref 是同步的，判定立即生效。
  const savingRef = useRef(false);

  // 记录一次改名（含链式收敛与「改一圈回原点即整条撤销」）。
  const recordRename = (oldName: string, newName: string) => {
    const oldN = oldName.trim();
    const newN = newName.trim();
    if (!oldN || !newN) return;
    if (oldN === newN) {
      // 原地改名（名字没变）：撤销从这个名字出发的任何记录。
      pendingRenames.current.delete(oldN);
      return;
    }
    // 链式改名 A→B→C：找到终点是 oldN 的那条，把它续成 newN。
    // 若续上之后起点恰好等于 newN（A→B→A，绕了一圈回到原点），
    // 整条链路等于没改，必须删除而不是留下 A→A 这种无效记录。
    for (const [start, end] of pendingRenames.current) {
      if (end === oldN) {
        if (start === newN) {
          pendingRenames.current.delete(start);
        } else {
          pendingRenames.current.set(start, newN);
        }
        return;
      }
    }
    pendingRenames.current.set(oldN, newN);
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
      // 回滚字段的同时也要撤销这次改动记下的 dirty，否则磁盘状态没变
      // 界面却一直显示「有未保存改动」，用户会反复点保存却什么也不会发生。
      // 用函数式更新并夹到 0，避免与其它并发改动叠加后减成负数。
      setDirty((n) => (n > 0 ? n - 1 : 0));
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

    // 删除会让下标整体前移，所有以「数组下标」定位的面板都必须重新对齐。
    //
    // 此前只清了 detailIdx，nodesIdx / sharesIdx 保持原值，于是：
    // 删掉的若是靠前的组，这两个下标会越过新数组长度，groups[nodesIdx] 得到
    // undefined，getGroupName 读 .Name 抛 TypeError，整页白屏（L192-194）。
    // 即便没越界，面板也会静默指向相邻的另一组，显示错误的组名与节点。
    // 统一规则：指向被删组的下标清空；指向删除位置之后的下标前移一位。
    const realign = (cur: number | null): number | null => {
      if (cur === null) return null;
      if (cur === idx) return null;
      if (cur > idx) return cur - 1;
      return cur;
    };
    setNodesIdx(realign);
    setSharesIdx(realign);

    markDirty();
    showToast('分组已移除，点击「保存配置」写入配置');
  };

  const handleApplyDetail = (next: GroupItem) => {
    if (detailIdx === null) return;
    const prevName = getGroupName(groups[detailIdx]);
    const nextName = getGroupName(next);
    if (prevName !== nextName) recordRename(prevName, nextName);
    setGroups((prev) => {
      const copy = [...prev];
      copy[detailIdx] = next;
      return copy;
    });
    setDetailIdx(null);
    markDirty();
    showToast(prevName !== nextName
      ? `已更新该组，默认分享链接将随改名迁移到 ${nextName}（链接码不变），点击「保存配置」生效`
      : '已更新该组，点击「保存配置」生效');
  };

  const handleSave = async () => {
    // 重入保护：保存期间忽略再次点击。
    // 只靠按钮 disabled 不够——saving 是异步 state，第一次点击后到重新渲染之前
    // 按钮仍可点，连点会并发发出两次保存，重复写盘并重复触发刷新。
    if (savingRef.current) return;

    // 提交前本地校验，避免必然的 400。
    for (let i = 0; i < groups.length; i++) {
      const nameErr = validateGroupName(getGroupName(groups[i]), groups, i);
      if (nameErr) { showToast(`第 ${i + 1} 组：${nameErr}`, true); return; }
      if (getGroupUrls(groups[i]).length === 0) {
        showToast(`第 ${i + 1} 组：订阅源不能为空，至少保留一条`, true);
        return;
      }
    }
    // 收集本次改名清单，判据与后端 validRename（app/share_store.go）严格对齐：
    //   ① 新组必须存在      —— 改完又删的条目丢弃，分享该随组消失，不该迁移到任何地方
    //   ② 旧组必须已消失    —— 旧组仍在配置里说明这不是改名；放行会让后端把
    //      A 还在用的默认分享改挂到 B，造成跨组内容泄漏（后端已拒绝，前端少这层属
    //      纵深防御缺口，这里补齐，两侧口径一致）
    const liveNames = new Set(groups.map((g) => getGroupName(g).trim()));
    const renames = Array.from(pendingRenames.current.entries())
      .filter(([old, to]) => liveNames.has(to) && !liveNames.has(old.trim()))
      .map(([old, next]) => ({ old, new: next }));
    savingRef.current = true;
    setSaving(true);
    try {
      await saveGroups(groups, renames);
      pendingRenames.current.clear();
      setDirty(0);
      showToast('配置已保存并立即生效');
      onRefresh();
    } catch (err) {
      // 保存失败时保留未保存状态，不清 dirty，也不清 renames（下次重试还要用）。
      showToast(`保存失败: ${err instanceof Error ? err.message : String(err)}`, true);
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  const detailGroup = detailIdx !== null ? groups[detailIdx] : null;
  const nodesName = nodesIdx !== null ? getGroupName(groups[nodesIdx]) : '';
  // 面板始终挂载，关闭时用空组名，避免组被删后下标悬空导致面板显示陈旧组名
  const sharesName = sharesIdx !== null ? getGroupName(groups[sharesIdx]) : '';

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
        onOpenShares={(i) => setSharesIdx(i)}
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
            <button className="btn-primary" style={{ padding: '4px 8px' }} onClick={() => setExportGroup(nodesName)}>导出订阅</button>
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
        platforms={platforms}
      />

      {/* 导出面板同样始终挂载：卸载节点会让 dialog 的 close() 无处调用，
          模态遮罩永久残留。关闭时把组名传空串，避免显示上一组的陈旧名字。 */}
      <ExportDialog
        open={exportGroup !== null}
        groupName={exportGroup ?? ''}
        onClose={() => setExportGroup(null)}
      />

      {/* 分享面板：始终挂载，避免 dialog 卸载后遮罩残留 */}
      <GroupSharesPanel
        open={sharesIdx !== null}
        groupName={sharesName}
        onClose={() => setSharesIdx(null)}
      />
    </div>
  );
};

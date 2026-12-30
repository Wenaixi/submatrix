import React, { useEffect, useRef, useState } from 'react';
import { useSheetSwipe } from '../../hooks/useSheetSwipe';
import { X, Plus, Link2, ExternalLink, ChevronDown, ChevronRight, Power, Trash2 } from 'lucide-react';
import { ShareItem, ShareIPHit, getShares, createShare, toggleShare, deleteShare, getShareStats } from '../../api/client';
import { absoluteShareURL } from '../../shareUrl';
import { useToast } from '../../components/Toast';
import { useConfirm } from '../../components/ConfirmDialog';
import { openDialog, closeDialog } from '../../lib/dialog';

// 可选分享文件必须与后端白名单 app/share_handler.go 的 shareAllowedFiles 完全一致
//（9 项，顺序同 shares_api.go 的 shareFileOrder）。app 包的
// TestSharePanelFileCatalogMatchesBackend 会解析本数组并与后端集合双向比对，
// 任何一侧增删都会让测试变红。
//
// mihomo.yaml 自 2026-12-13 恢复可分享：落盘已剥离 provider token，且新规则预设
// 骨架不含 proxy-providers，产物不再内嵌 api-key。
// history.yaml 仍然拒绝：它保留节点的 sub_url，即上游机场的完整订阅地址（含 token），
// 比本地订阅凭据更值钱，这里不得放开。
const SHARE_FILES = [
  { key: 'mihomo.yaml', label: '规则 + 节点（Clash / Mihomo）' },
  { key: 'stash.yaml', label: 'Stash' },
  { key: 'all.yaml', label: '纯节点池（all.yaml）' },
  { key: 'all-raw.yaml', label: '全量原始（含被过滤协议）' },
  { key: 'surge.conf', label: 'Surge' },
  { key: 'loon.conf', label: 'Loon' },
  { key: 'qx.conf', label: 'Quantumult X' },
  { key: 'singbox.json', label: 'sing-box' },
  { key: 'egern.yaml', label: 'Egern' },
];

interface GroupSharesPanelProps {
  // 关闭态由父组件用 open 控制；组件始终挂载，避免卸载后 dialog 遮罩残留。
  open: boolean;
  groupName: string;
  onClose: () => void;
}

export const GroupSharesPanel: React.FC<GroupSharesPanelProps> = ({ open, groupName, onClose }) => {
  const { showToast } = useToast();
  const confirm = useConfirm();
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const bodyRef = useRef<HTMLDivElement | null>(null);
  // 下滑关闭：把手在面板顶部；内容未滚到顶时手势让位给内部滚动
  const swipe = useSheetSwipe<HTMLDialogElement>({ panelRef: dialogRef, onDismiss: onClose, scrollRef: bodyRef, enabled: open });

  const [shares, setShares] = useState<ShareItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [showCreate, setShowCreate] = useState(false);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [statsDetail, setStatsDetail] = useState<Record<string, ShareIPHit[]>>({});
  // 请求序号：快速连续切换组时，只接受最后一次发起的那轮响应，防止旧组数据覆盖新组。
  const reqSeq = useRef(0);
  // 最新组名的 ref：操作发起时记组名，await 后用它校验当前组名未变才写状态/刷新。
  // groupName prop 在闭包里是发起那一刻的旧值，直接拿它刷新会污染已切换到的新组面板。
  const groupNameRef = useRef(groupName);
  groupNameRef.current = groupName;
  const isCurrentGroup = (name: string) => groupNameRef.current === name;

  // 新建表单：三项全留空即「全部文件、永不过期、无备注」，最省事的默认值。
  const [newNote, setNewNote] = useState('');
  const [newExpires, setNewExpires] = useState('');
  const [newFiles, setNewFiles] = useState<string[]>([]);

  // 打开时清空上一组的残留状态，重新拉取列表。
  useEffect(() => {
    if (!open) return;
    // r8frontviews-07：切组先清旧列表，loading 期间不渲染上一组的分享。
    setShares([]);
    setShowCreate(false);
    setExpanded(null);
    setStatsDetail({});
    setNewNote('');
    setNewExpires('');
    setNewFiles([]);
    load();
  }, [open, groupName]);

  // 原生 dialog 生命周期：始终挂载，只用 openDialog/closeDialog 控制显隐。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d) return;
    if (open) openDialog(d);
    else closeDialog(d);
  }, [open]);

  const load = async () => {
    const seq = ++reqSeq.current;
    const targetGroup = groupName;
    setLoading(true);
    try {
      const res = await getShares();
      // 只接受本次发起的响应；组名也再校验一次，双保险。
      if (seq !== reqSeq.current) return;
      if (!isCurrentGroup(targetGroup)) return;
      // /api/shares 返回全部分享，这里按组名过滤；后端无需新增按组查询接口。
      setShares((res.shares || []).filter((s) => s.group === targetGroup));
    } catch (e: any) {
      if (seq !== reqSeq.current) return;
      showToast(`加载分享失败: ${e.message}`, true);
    } finally {
      if (seq === reqSeq.current) setLoading(false);
    }
  };

  const handleCreate = async () => {
    const targetGroup = groupNameRef.current;
    try {
      await createShare({
        group: targetGroup,
        note: newNote.trim() || undefined,
        // datetime-local 输出 2026-11-26T18:30（无秒、无时区），
        // 后端 ExpiresAt 是 time.Time，只认 RFC3339，原样发会 400。
        // 这里按浏览器本地时区补齐秒与偏移量。
        expires_at: newExpires ? new Date(newExpires).toISOString() : undefined,
        files: newFiles.length > 0 ? newFiles : undefined,
      });
      if (!isCurrentGroup(targetGroup)) return;
      showToast(`已为 ${targetGroup} 创建分享`);
      setShowCreate(false);
      setNewNote('');
      setNewExpires('');
      setNewFiles([]);
      load();
    } catch (e: any) {
      showToast(`创建失败: ${e.message}`, true);
    }
  };

  const handleToggle = async (s: ShareItem) => {
    const targetGroup = groupNameRef.current;
    try {
      await toggleShare(s.id, !s.enabled);
      if (!isCurrentGroup(targetGroup)) return;
      showToast(s.enabled ? `分享 ${s.id} 已停用` : `分享 ${s.id} 已启用`);
      load();
    } catch (e: any) {
      if (!isCurrentGroup(targetGroup)) return;
      showToast(`操作失败: ${e.message}`, true);
    }
  };

  const handleDelete = async (s: ShareItem) => {
    const ok = await confirm({
      title: `删除分享 [${s.id}]？`,
      message: '该链接会立即失效，已分发出去的地址将无法再拉取；该分享的拉取统计也会一并清除。',
      confirmLabel: '删除',
      danger: true,
    });
    if (!ok) return;
    const targetGroup = groupNameRef.current;
    try {
      await deleteShare(s.id);
      if (!isCurrentGroup(targetGroup)) return;
      showToast('分享已删除');
      load();
    } catch (e: any) {
      if (!isCurrentGroup(targetGroup)) return;
      showToast(`删除失败: ${e.message}`, true);
    }
  };

  const handleExpand = async (s: ShareItem) => {
    if (expanded === s.id) {
      setExpanded(null);
      return;
    }
    setExpanded(s.id);
    // 已有缓存不重复请求；统计会随时间变化，但展开动作足够频繁，不做额外失效策略。
    if (statsDetail[s.id]) return;
    const targetGroup = groupNameRef.current;
    try {
      const st = await getShareStats(s.id);
      if (!isCurrentGroup(targetGroup)) return;
      setStatsDetail((prev) => ({ ...prev, [s.id]: st.ip_history || [] }));
    } catch (e: any) {
      if (!isCurrentGroup(targetGroup)) return;
      // 失败不写缓存：空数组也是 truthy，写了会让展开守卫永远不再重试。
      showToast(`加载拉取统计失败: ${e?.message ?? e}`, true);
    }
  };

  const copy = (text: string) => {
    // http 明文访问下 navigator.clipboard 为 undefined，直接调用会抛 TypeError。
    if (navigator.clipboard) {
      navigator.clipboard.writeText(text)
        .then(() => showToast('分享链接已复制'))
        .catch(() => showToast('复制失败，请手动复制', true));
      return;
    }
    const inp = document.createElement('input');
    inp.value = text;
    document.body.appendChild(inp);
    inp.select();
    // execCommand 会返回布尔值：不支持的环境里它是 false 而不是抛错，
    // 不检查就会把「没复制成功」也提示成已复制，用户粘出来的是剪贴板里的旧内容。
    try {
      if (document.execCommand('copy')) {
        showToast('分享链接已复制');
      } else {
        showToast('当前环境不支持自动复制，请手动选中', true);
      }
    } catch {
      showToast('当前环境不支持自动复制，请手动选中', true);
    } finally {
      inp.remove();
    }
  };

  const toggleFile = (key: string) => {
    setNewFiles((prev) => (prev.includes(key) ? prev.filter((f) => f !== key) : [...prev, key]));
  };

  const fmtTime = (t: string) => (t && t !== '0001-01-01T00:00:00Z' ? new Date(t).toLocaleString() : '—');
  const fmtExpiry = (s: ShareItem) => (s.expires_at && s.expires_at !== '0001-01-01T00:00:00Z' ? fmtTime(s.expires_at) : '永不过期');

  return (
    <dialog
      ref={dialogRef}
      className="app-sheet sheet-swipe"
      closedby="any"
      aria-labelledby="share-panel-title"
      // 关闭由 onClose 事件驱动，Esc / 点击遮罩都走浏览器自带语义
      onClose={onClose}
      style={{
        display: open ? 'flex' : 'none',
        width: 'min(640px, 100vw)',
        margin: 'auto',
        // 不写 inset 简写（Safari 14.1 起才有）：内联样式不经过 CSS 压缩器，
        // 老内核会直接把这条忽略掉，面板失去定位值、居中与高度约束一起失效。
        // 四条长写属性与 inset: 0 等价，新老内核都认。
        top: 0,
        right: 0,
        bottom: 0,
        left: 0,
        height: 'auto',
        // 同上：内联样式的老内核兜底走变量（index.css 里「先 80vh 后 80dvh」）。
        maxHeight: 'var(--sheet-max-vh)',
        border: '1px solid var(--border)',
        background: 'var(--surface-2)',
        padding: 0,
        flexDirection: 'column',
      }}
      onClick={(e) => {
        // 仅当点击落在 dialog 自身（遮罩区域）时关闭，避免点内容误关
        if (e.target === dialogRef.current) onClose();
      }}
    >
      <div {...swipe.handleProps} className="sheet-handle" aria-hidden="true" />
      <div style={{
        display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '12px',
        padding: '16px 20px', borderBottom: '1px solid var(--border)',
      }}>
        <div style={{ minWidth: 0 }}>
          <h2 id="share-panel-title" style={{ fontSize: '15px', fontWeight: 500 }}>
            分享链接 · <span style={{ fontFamily: 'var(--font-mono)' }}>{groupName}</span>
          </h2>
          <div style={{ fontSize: '11px', color: 'var(--text-secondary)', marginTop: '2px' }}>
            每组自动拥有一条「永久 · 默认」链接，随组改名迁移、随组删除清理；默认项只能停用不能删除。
          </div>
        </div>
        <div style={{ display: 'flex', gap: '8px', flexShrink: 0 }}>
          <button type="button" className="btn-primary" onClick={() => setShowCreate((v) => !v)}>
            <Plus size={14} aria-hidden="true" /> 新建分享
          </button>
          <button type="button" className="btn-ghost" onClick={onClose} aria-label="关闭分享面板">
            <X size={15} aria-hidden="true" />
          </button>
        </div>
      </div>

      <div ref={bodyRef} style={{ overflowY: 'auto', padding: '16px 20px', paddingBottom: 'max(16px, env(safe-area-inset-bottom))', display: 'flex', flexDirection: 'column', gap: '12px' }}>
        {/* 新建表单：内联展开，三项全部可选 */}
        {showCreate && (
          <div style={{ border: '1px solid var(--border)', background: 'var(--surface-1)', padding: '14px 16px' }}>
            <div style={{ fontSize: '13px', fontWeight: 500, marginBottom: '10px' }}>新建分享</div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
              <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                <label htmlFor="share-note" style={{ fontSize: '12px' }}>备注（给谁，可留空）</label>
                <input
                  id="share-note"
                  autoComplete="off"
                  value={newNote}
                  onChange={(e) => setNewNote(e.target.value)}
                  placeholder="例如：给朋友的免费节点"
                  style={{ padding: '6px 9px', border: '1px solid var(--border)', background: 'var(--surface-2)', color: 'var(--text-primary)' }}
                />
              </div>
              <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                <label htmlFor="share-expires" style={{ fontSize: '12px' }}>过期时间（留空 = 永不过期）</label>
                <input
                  id="share-expires"
                  type="datetime-local"
                  value={newExpires}
                  onChange={(e) => setNewExpires(e.target.value)}
                  style={{ padding: '6px 9px', border: '1px solid var(--border)', background: 'var(--surface-2)', color: 'var(--text-primary)' }}
                />
              </div>
              <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                <span style={{ fontSize: '12px' }}>分享哪些文件（都不勾 = 全部）</span>
                <div style={{ display: 'flex', gap: '14px', flexWrap: 'wrap' }}>
                  {SHARE_FILES.map((f) => (
                    <label key={f.key} style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '12px', cursor: 'pointer' }}>
                      <input
                        type="checkbox"
                        checked={newFiles.includes(f.key)}
                        onChange={() => toggleFile(f.key)}
                      />
                      {f.label}
                    </label>
                  ))}
                </div>
              </div>
              <div style={{ display: 'flex', gap: '8px' }}>
                <button type="button" className="btn-primary" onClick={handleCreate}>创建</button>
                <button type="button" className="btn-ghost" onClick={() => setShowCreate(false)}>取消</button>
              </div>
            </div>
          </div>
        )}

        {loading && <div style={{ fontSize: '12px', color: 'var(--text-secondary)' }}>加载中...</div>}

        {!loading && shares.length === 0 && !showCreate && (
          <div style={{
            padding: '28px', textAlign: 'center', fontSize: '13px',
            color: 'var(--text-secondary)', border: '1px dashed var(--border)',
          }}>
            该组暂无分享。点右上角「新建分享」开始分发。
          </div>
        )}

        {!loading && shares.map((s) => {
          const isExpanded = expanded === s.id;
          return (
            <div key={s.id} style={{ border: '1px solid var(--border)', background: 'var(--surface-1)', padding: '12px 14px' }}>
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '10px', flexWrap: 'wrap' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap', minWidth: 0 }}>
                  <span style={{ fontFamily: 'var(--font-mono)', fontWeight: 600, fontSize: '13px' }}>{s.id}</span>
                  <span className="badge">{s.enabled ? '已启用' : '已停用'}</span>
                  {/* 默认分享：每组一条永久链接，随组改名迁移、随组删除清理，只能停用不能删除 */}
                  {s.default && <span className="badge" style={{ borderColor: 'var(--accent, #2563eb)', color: 'var(--accent, #2563eb)' }}>永久 · 默认</span>}
                  {s.note && <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>备注: {s.note}</span>}
                </div>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                  {/* 两个不同的东西，分开给，避免用户把网页入口当订阅地址粘贴进客户端 */}
                  <button
                    type="button"
                    className="btn-primary"
                    onClick={() => copy(absoluteShareURL(s.subscription_link))}
                    title="填进 Clash / Mihomo 等客户端的订阅地址"
                    aria-label={`复制分组 ${groupName} 的分享 ${s.id} 订阅地址`}
                  >
                    <Link2 size={13} aria-hidden="true" /> 订阅链接
                  </button>
                  <button
                    type="button"
                    className="btn-ghost"
                    onClick={() => copy(absoluteShareURL(s.link))}
                    title="给人用浏览器打开的分享页，不是订阅地址"
                    aria-label={`复制分组 ${groupName} 的分享 ${s.id} 网页入口`}
                  >
                    <ExternalLink size={13} aria-hidden="true" /> 网页入口
                  </button>
                  <button type="button" className="btn-ghost" onClick={() => handleExpand(s)} aria-expanded={isExpanded} aria-label={`查看分组 ${groupName} 的分享 ${s.id} 拉取统计`}>
                    {isExpanded ? <ChevronDown size={13} aria-hidden="true" /> : <ChevronRight size={13} aria-hidden="true" />}
                    统计
                  </button>
                  <button type="button" className="btn-ghost" onClick={() => handleToggle(s)} aria-label={`${s.enabled ? '停用' : '启用'}分组 ${groupName} 的分享 ${s.id}`}>
                    <Power size={13} aria-hidden="true" /> {s.enabled ? '停用' : '启用'}
                  </button>
                  <button
                    type="button"
                    className="btn-ghost"
                    style={{ color: s.default ? 'var(--text-secondary)' : 'var(--danger, #dc2626)' }}
                    onClick={() => handleDelete(s)}
                    disabled={s.default}
                    title={s.default ? '默认分享只能停用，不能删除' : undefined}
                    aria-label={s.default
                      ? `默认分享 ${s.id} 不可删除，请使用停用开关`
                      : `删除分组 ${groupName} 的分享 ${s.id}`}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                  </button>
                </div>
              </div>

              <div style={{ display: 'flex', gap: '16px', flexWrap: 'wrap', marginTop: '8px', fontSize: '11px', color: 'var(--text-secondary)' }}>
                <span>拉取 {s.total_hits} 次</span>
                <span>唯一 IP {s.unique_ips}</span>
                <span>最近命中: {fmtTime(s.last_hit)}</span>
                <span>过期: {fmtExpiry(s)}</span>
              </div>

              {isExpanded && (
                <div style={{ marginTop: '10px', borderTop: '1px solid var(--border)', paddingTop: '10px' }}>
                  <div style={{ fontSize: '12px', marginBottom: '6px' }}>拉取历史（IP 已脱敏）</div>
                  {(statsDetail[s.id] || []).length === 0 ? (
                    <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>暂无拉取记录</div>
                  ) : (
                    <div className="table-wrapper" tabIndex={0} role="region" aria-label={`分享 ${s.id} 的拉取历史`}>
                      <table>
                        <caption className="visually-hidden">分享 {s.id} 的拉取历史，IP 已脱敏</caption>
                        <thead>
                          <tr>
                            <th scope="col">时间</th>
                            <th scope="col">IP</th>
                            <th scope="col">文件</th>
                            <th scope="col">UA</th>
                          </tr>
                        </thead>
                        <tbody>
                          {(statsDetail[s.id] || []).slice().reverse().map((h, i) => (
                            <tr key={i}>
                              <td>{fmtTime(h.time)}</td>
                              <td style={{ fontFamily: 'var(--font-mono)' }}>{h.ip}</td>
                              <td style={{ fontFamily: 'var(--font-mono)' }}>{h.file}</td>
                              <td style={{ maxWidth: '220px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={h.ua}>{h.ua || '—'}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>
              )}
            </div>
          );
        })}
      </div>
    </dialog>
  );
};

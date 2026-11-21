import React, { useEffect, useState } from 'react';
import { X } from 'lucide-react';
import { GroupItem } from '../../api/client';
import { Switch } from '../../components/Switch';
import { InfoTooltip } from '../../components/InfoTooltip';
import {
  getGroupName, getGroupUrls, validateGroupName, patchGroup,
} from './model';

interface GroupDetailDrawerProps {
  open: boolean;
  groups: GroupItem[];
  selfIdx: number;
  onClose: () => void;
  onApply: (next: GroupItem) => void;
  onDelete: () => void;
}

const SECTION: React.CSSProperties = {
  borderTop: '1px solid var(--border)', padding: '16px 20px',
  display: 'flex', flexDirection: 'column', gap: '10px',
};
const LABEL: React.CSSProperties = { fontSize: '11px', color: 'var(--text-secondary)', display: 'flex', alignItems: 'center', gap: '6px' };

function Row({ label, tip, children }: { label: string; tip?: React.ReactNode; children: React.ReactNode }) {
  return (
    <div style={{ display: 'grid', gridTemplateColumns: '1fr auto', gap: '12px', alignItems: 'center' }}>
      <span style={LABEL}>{label}{tip}</span>
      {children}
    </div>
  );
}

const RULE_PRESETS = [
  { id: 'pro_full', name: '最详分流矩阵' },
  { id: 'pro_lite', name: '精简分流矩阵' },
  { id: 'acl4ssr', name: 'ACL4SSR 经典' },
  { id: 'direct_pure', name: '纯节点直通' },
  { id: 'custom', name: '自定义外部直链' },
];

export const GroupDetailDrawer: React.FC<GroupDetailDrawerProps> = ({ open, groups, selfIdx, onClose, onApply, onDelete }) => {
  const [draft, setDraft] = useState<GroupItem>({ Name: '', name: '' });
  const [err, setErr] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      setDraft(JSON.parse(JSON.stringify(groups[selfIdx] ?? { Name: '', name: '' })));
      setErr(null);
    }
  }, [open, selfIdx, groups]);

  if (!open) return null;

  const set = (patch: Partial<GroupItem>) => {
    // 抽屉内只改草稿；双键同步复用 patchGroup 的映射逻辑（ESM 顶层 import，不能用 require）。
    setDraft((d) => patchGroup([{ ...d }], 0, patch)[0]);
  };

  const name = getGroupName(draft);
  const urls = getGroupUrls(draft);
  const urlsText = urls.join('\n');
  const preset = draft.RulePreset ?? draft.rule_preset ?? 'pro_full';
  const checkAlive = (draft.CheckAlive ?? draft.check_alive ?? draft.checkAlive) !== false;

  const apply = () => {
    const nameErr = validateGroupName(name, groups, selfIdx);
    if (nameErr) { setErr(nameErr); return; }
    if (getGroupUrls(draft).length === 0) { setErr('订阅源不能为空，至少保留一条'); return; }
    setErr(null);
    onApply(draft);
  };

  return (
    <div style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.35)', zIndex: 90000 }} onClick={onClose}>
      <div
        onClick={(e) => e.stopPropagation()}
        style={{
          position: 'absolute', right: 0, top: 0, bottom: 0, width: 'min(560px, 100vw)',
          background: 'var(--surface-2)', borderLeft: '1px solid var(--border)',
          display: 'flex', flexDirection: 'column',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', padding: '16px 20px', borderBottom: '1px solid var(--border)' }}>
          <div>
            <div style={{ fontSize: '15px', fontWeight: 500, fontFamily: 'var(--font-mono)' }}>{name || '未命名分组'}</div>
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>详细编辑</div>
          </div>
          <button className="btn-ghost" onClick={onClose} aria-label="关闭"><X size={15} /></button>
        </div>

        <div style={{ flex: 1, overflowY: 'auto' }}>
          <div style={SECTION}>
            <div style={{ fontSize: '12px', fontWeight: 600 }}>基本</div>
            <div>
              <span style={LABEL}>组名标识（英文）</span>
              <input type="text" value={name} onChange={(e) => set({ name: e.target.value.trim() })} />
            </div>
            <div>
              <span style={LABEL}>备注（中文说明）</span>
              <input type="text" value={draft.Remark ?? draft.remark ?? ''} onChange={(e) => set({ remark: e.target.value })} />
            </div>
            <div>
              <span style={LABEL}>测活超时（毫秒，0 表示继承全局）</span>
              <input type="number" value={draft.Timeout ?? draft.timeout ?? 0} onChange={(e) => set({ timeout: parseInt(e.target.value, 10) || 0 })} />
            </div>
          </div>

          <div style={SECTION}>
            <div style={{ fontSize: '12px', fontWeight: 600 }}>探测与质检</div>
            <Row label="连通测活总控" tip={<InfoTooltip title="连通测活总控" desc="决定此组节点是否发起真实连通性握手测试。" principle="向目标建立真实 TCP/TLS 握手并测算 RTT。" recommend="主力节点务必开启。" />}>
              <Switch checked={checkAlive} onChange={(c) => set({ check_alive: c })} />
            </Row>
            <Row label="带宽测速">
              <Switch checked={(draft.CheckSpeed ?? draft.check_speed ?? draft.checkSpeed) === true} onChange={(c) => set({ check_speed: c })} />
            </Row>
            <Row label="失败丢弃">
              <Switch checked={(draft.DropOnFail ?? draft.drop_on_fail ?? draft.dropOnFail) !== false} onChange={(c) => set({ drop_on_fail: c })} />
            </Row>
            <Row label="流媒体AI检测">
              <Switch checked={(draft.MediaCheck ?? draft.media_check ?? draft.mediaCheck) === true} onChange={(c) => set({ media_check: c })} />
            </Row>
            <Row label="ISP 类型打标">
              <Switch checked={(draft.ISPCheck ?? draft.isp_check ?? draft.ispCheck) === true} onChange={(c) => set({ isp_check: c })} />
            </Row>
            <div>
              <span style={LABEL}>最低下载速度门槛（KB/s，留空继承全局，0 表示不过滤）</span>
              <input
                type="number"
                value={draft.MinSpeed ?? draft.min_speed ?? ''}
                onChange={(e) => {
                  const raw = e.target.value.trim();
                  set({ min_speed: raw === '' ? null : parseInt(raw, 10) });
                }}
              />
            </div>
            <div>
              <span style={LABEL}>单节点测速流量上限（MB）</span>
              <input type="number" value={draft.DownloadMB ?? draft.download_mb ?? ''} onChange={(e) => set({ download_mb: parseInt(e.target.value, 10) || 0 })} />
            </div>
            <div>
              <span style={LABEL}>单组最大保留节点数（0 表示不限）</span>
              <input type="number" value={draft.SuccessLimit ?? draft.success_limit ?? ''} onChange={(e) => set({ success_limit: parseInt(e.target.value, 10) || 0 })} />
            </div>
          </div>

          <div style={SECTION}>
            <div style={{ fontSize: '12px', fontWeight: 600 }}>命名与打标</div>
            <Row label="统一命名">
              <Switch checked={(draft.UnifyName ?? draft.unify_name ?? draft.unifyName) === true} onChange={(c) => set({ unify_name: c })} />
            </Row>
            <Row label="增强位置角标">
              <Switch checked={(draft.EnhancedTag ?? draft.enhanced_tag ?? draft.enhancedTag) === true} onChange={(c) => set({ enhanced_tag: c })} />
            </Row>
            <div>
              <span style={LABEL}>节点名前缀</span>
              <input type="text" value={draft.NodePrefix ?? draft.node_prefix ?? ''} onChange={(e) => set({ node_prefix: e.target.value })} />
            </div>
            <div>
              <span style={LABEL}>节点名后缀</span>
              <input type="text" value={draft.Suffix ?? draft.suffix ?? ''} onChange={(e) => set({ suffix: e.target.value })} />
            </div>
          </div>

          <div style={SECTION}>
            <div style={{ fontSize: '12px', fontWeight: 600 }}>分流模板</div>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
              {RULE_PRESETS.map((r) => {
                const sel = preset === r.id;
                return (
                  <button
                    key={r.id}
                    type="button"
                    onClick={() => set({ rule_preset: r.id })}
                    style={{
                      padding: '4px 10px', fontSize: '12px', cursor: 'pointer', fontFamily: 'var(--font-mono)',
                      border: sel ? '1px solid var(--border-black)' : '1px solid var(--border)',
                      background: sel ? 'var(--btn-primary-bg)' : 'var(--surface-1)',
                      color: sel ? 'var(--btn-primary-fg)' : 'var(--text-secondary)',
                      fontWeight: sel ? 500 : 400,
                    }}
                  >
                    {r.name}
                  </button>
                );
              })}
            </div>
            {preset === 'custom' && (
              <div>
                <span style={LABEL}>自定义规则模板链接</span>
                <input type="text" value={draft.OverwriteURL ?? draft.overwrite_url ?? ''} onChange={(e) => set({ overwrite_url: e.target.value.trim() })} />
              </div>
            )}
          </div>

          <div style={SECTION}>
            <div style={{ fontSize: '12px', fontWeight: 600 }}>订阅源与代理</div>
            <div>
              <span style={LABEL}>订阅源清单（每行一个，至少一条）</span>
              <textarea
                rows={5}
                value={urlsText}
                onChange={(e) => {
                  const lines = e.target.value.split('\n').map((s) => s.trim()).filter(Boolean);
                  set({ urls: lines });
                }}
              />
            </div>
            <div>
              <span style={LABEL}>检测代理（选填）</span>
              <input type="text" value={draft.Proxy ?? draft.proxy ?? ''} onChange={(e) => set({ proxy: e.target.value.trim() })} />
            </div>
            <div>
              <span style={LABEL}>拉取代理（选填）</span>
              <input type="text" value={draft.FetchProxy ?? draft.fetch_proxy ?? ''} onChange={(e) => set({ fetch_proxy: e.target.value.trim() })} />
            </div>
            <div>
              <span style={LABEL}>已过滤协议</span>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px', marginTop: '4px' }}>
                {['http', 'socks5', 'vless', 'ss', 'anytls', 'trojan', 'ssr', 'hysteria2', 'tuic'].map((proto) => {
                  const list = (draft.FilterProtocols ?? draft.filter_protocols ?? ['http']).map((p) => p.toLowerCase());
                  const on = list.includes(proto);
                  return (
                    <button
                      key={proto}
                      type="button"
                      onClick={() => {
                        const next = on ? list.filter((p) => p !== proto) : [...list, proto];
                        set({ filter_protocols: next });
                      }}
                      style={{
                        padding: '3px 8px', fontSize: '11px', cursor: 'pointer', fontFamily: 'var(--font-mono)',
                        border: on ? '1px solid var(--border-black)' : '1px solid var(--border)',
                        background: on ? 'var(--btn-primary-bg)' : 'var(--surface-1)',
                        color: on ? 'var(--btn-primary-fg)' : 'var(--text-secondary)',
                      }}
                    >
                      {proto.toUpperCase()}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>

          <div style={SECTION}>
            <div style={{ fontSize: '12px', fontWeight: 600, color: 'var(--danger, #dc2626)' }}>危险区</div>
            <button className="btn-danger" onClick={onDelete} style={{ alignSelf: 'flex-start' }}>删除本组</button>
          </div>
        </div>

        {err && (
          <div style={{ padding: '8px 20px', color: 'var(--danger, #dc2626)', fontSize: '12px', borderTop: '1px solid var(--border)' }}>{err}</div>
        )}

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', padding: '14px 20px', borderTop: '1px solid var(--border)' }}>
          <button className="btn-ghost" onClick={onClose}>取消</button>
          <button className="btn-primary" onClick={apply}>保存本组</button>
        </div>
      </div>
    </div>
  );
};

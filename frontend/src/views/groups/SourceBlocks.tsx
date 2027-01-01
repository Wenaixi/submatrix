import React, { useState } from 'react';
import { Copy, Plus, Trash2 } from 'lucide-react';
import type { GroupSourceOutcome, GroupSourceStat, ProbeSourceResult } from '../../api/client';
import { useToast } from '../../components/Toast';
import { findSourceStat, parseSourceImport, runSourceError, sourceErrorLines, sourceMatches } from './sourceUtils';

interface GroupSourceListProps {
  /** 当前草稿里的订阅链接（顺序即界面顺序） */
  urls: string[];
  /** 修改订阅链接列表（导入、编辑、删除共用同一出口） */
  onChange: (next: string[]) => void;
  /** 当前组最近一轮的按来源统计（来自 /api/groups/stats） */
  sourceStats?: GroupSourceStat[];
  /** 当前组最近一次检测尝试的按来源结果（用于区分本轮失败与上次完成错误） */
  runSources?: GroupSourceOutcome[];
  /** 当前草稿的「测试导入」逐条结果（null=尚未测试） */
  probe?: ProbeSourceResult[] | null;
}

const SMALL_BTN: React.CSSProperties = {
  padding: '3px 8px', fontSize: 11, display: 'inline-flex', alignItems: 'center', gap: '4px',
};

// 单条来源的统计徽章：总节点 / 可用 / 跳过 / 慢速 + 可用率。
// stat 为 undefined 表示配置里有这条链接，但最近一轮检测还没有它的来源归属（新导入或尚未检测）。
export const SourceStatBadges: React.FC<{ stat?: GroupSourceStat | null; runError?: string }> = ({ stat, runError }) => {
  const lines = sourceErrorLines(stat, runError);
  if (!stat) {
    return (
      <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', fontSize: 11 }}>
        <span style={{ color: 'var(--warning, #d97706)' }}>
          待检测（尚无这条链接的节点统计）
        </span>
        {lines.map((line) => (
          <span key={line.kind} style={{ color: 'var(--danger, #dc2626)', whiteSpace: 'normal', lineHeight: 1.5 }}>
            {line.text}
          </span>
        ))}
      </div>
    );
  }
  const rate = stat.total > 0 ? `${Math.round((stat.alive / stat.total) * 1000) / 10}%` : '—';
  const chips: Array<[string, number]> = [
    ['总节点', stat.total],
    ['可用', stat.alive],
    ['跳过', stat.skipped],
    ['慢速', stat.slow],
  ];
  return (
    <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px', fontSize: 11 }}>
      {chips.map(([label, value]) => (
        <span key={label} style={{
          padding: '1px 8px', border: '1px solid var(--border)',
          background: 'var(--surface-2)', whiteSpace: 'nowrap',
        }}>
          <span style={{ color: 'var(--text-secondary)' }}>{label} </span>
          <strong style={{ fontFamily: 'var(--font-mono)' }}>{value}</strong>
        </span>
      ))}
      <span style={{ color: 'var(--text-secondary)' }}>可用率 {rate}</span>
      {/* 本轮错误来自 run.sources，上次完成错误来自完成快照；两者都显示，且不受 total 影响。
          原因写入侧已脱敏（不含 token）。 */}
      {lines.map((line) => (
        <span
          key={line.kind}
          style={{
            flexBasis: '100%',
            color: 'var(--danger, #dc2626)',
            whiteSpace: 'normal',
            lineHeight: 1.5,
          }}
        >
          {line.text}
        </span>
      ))}
    </div>
  );
};

// 测试结果的单行描述：与抽屉原本对预检结果的分类口径一致
// （ok=false 红；ok=true 但有失败节点或错误提示为部分失败，橙；否则正常）。
function probeStatus(p: ProbeSourceResult): { text: string; color: string } {
  if (!p.ok) {
    return { text: `测试失败：${p.error?.trim() || '无法拉取'}`, color: 'var(--danger, #dc2626)' };
  }
  const partial = (p.failedNodes ?? 0) > 0 || !!p.error?.trim();
  if (!partial) return { text: `可拉取 ${p.nodes} 节点`, color: 'var(--text-secondary)' };
  let text = `可拉取 ${p.nodes} 节点`;
  if ((p.failedNodes ?? 0) > 0) text += `，${p.failedNodes} 个节点失败`;
  if (p.failKind) text += `（${p.failKind}）`;
  if (p.error) text += `：${p.error}`;
  return { text, color: 'var(--warning, #d97706)' };
}

/**
 * 订阅链接导入 + 每条链接独立成块。
 *
 * 导入区遵守「每行一个，至少一条」：空输入与非法链接整体拒绝并说明原因；
 * 合法链接按净来源去重后追加到草稿，原样保留 token 查询串（拉取需要）。
 * 每条链接一个块：可单独编辑/复制/删除，展示最近一轮检测的节点统计与测试结果。
 */
export const GroupSourceList: React.FC<GroupSourceListProps> = ({ urls, onChange, sourceStats = [], runSources, probe }) => {
  const { showToast } = useToast();
  const [importText, setImportText] = useState('');
  const [importErr, setImportErr] = useState('');
  const [importMsg, setImportMsg] = useState('');

  const doImport = () => {
    const res = parseSourceImport(importText, urls);
    if (res.error) {
      setImportErr(res.error);
      setImportMsg('');
      return;
    }
    if (res.added.length === 0) {
      setImportErr(res.duplicates.length > 0 ? '这些链接都已经在列表里了，没有新增' : '没有可导入的链接');
      setImportMsg('');
      return;
    }
    onChange([...urls, ...res.added]);
    setImportText('');
    setImportErr('');
    setImportMsg(`已导入 ${res.added.length} 条订阅链接${res.duplicates.length > 0 ? `，跳过 ${res.duplicates.length} 条重复` : ''}`);
  };

  const copyUrl = async (url: string) => {
    // http 明文访问下 navigator.clipboard 为 undefined，直接调用是同步 TypeError，
    // 不在 Promise 里，try/catch 捕不到。本仓默认明文 HTTP 部署，这是常态路径。
    if (navigator.clipboard) {
      try {
        await navigator.clipboard.writeText(url);
        showToast('订阅链接已复制');
      } catch {
        showToast('复制失败，请手动选择文本复制', true);
      }
      return;
    }
    // 非安全上下文兜底：临时隐藏 input + execCommand。
    const inp = document.createElement('input');
    inp.value = url;
    inp.setAttribute('readonly', '');
    inp.style.position = 'fixed';
    inp.style.opacity = '0';
    document.body.appendChild(inp);
    inp.select();
    // execCommand 返回布尔值：不支持的环境里它是 false 而不是抛错，
    // 不检查就会把「没复制成功」也提示成已复制，用户粘出来的是旧内容。
    try {
      if (document.execCommand('copy')) {
        showToast('订阅链接已复制');
      } else {
        showToast('当前环境不支持自动复制，请手动选中', true);
      }
    } catch {
      showToast('当前环境不支持自动复制，请手动选中', true);
    } finally {
      inp.remove();
    }
  };

  const updateAt = (idx: number, next: string) => {
    onChange(urls.map((u, i) => (i === idx ? next : u)));
  };
  const removeAt = (idx: number) => {
    onChange(urls.filter((_, i) => i !== idx));
    setImportMsg('');
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
      {/* 导入区：每行一个，至少一条 */}
      <div style={{
        border: '1px solid var(--border)', background: 'var(--surface-1)',
        padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: '8px',
      }}>
        <label htmlFor="group-source-import" style={{ fontSize: 11, color: 'var(--text-secondary)' }}>
          导入订阅链接（每行一个，至少一条）
        </label>
        <textarea
          id="group-source-import"
          rows={3}
          value={importText}
          spellCheck={false}
          wrap="off"
          placeholder={'https://example.com/sub?token=...\n/group/free-a/all.yaml'}
          onChange={(e) => {
            setImportText(e.target.value);
            if (importErr) setImportErr('');
            if (importMsg) setImportMsg('');
          }}
          style={{ whiteSpace: 'pre', overflowX: 'auto', width: '100%', fontFamily: 'var(--font-mono)', fontSize: 12 }}
        />
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <button
            type="button"
            className="btn-primary"
            onClick={doImport}
            style={{ padding: '5px 10px', fontSize: 12, display: 'inline-flex', alignItems: 'center', gap: '4px' }}
          >
            <Plus size={13} aria-hidden="true" /> 导入订阅
          </button>
          <span style={{ fontSize: 11, color: 'var(--text-secondary)' }}>
            导入后每条链接独立成块，自动显示最近一轮检测的节点数与可用数；重复链接会自动跳过。
          </span>
        </div>
        {importErr && <div role="alert" style={{ fontSize: 12, color: 'var(--danger, #dc2626)' }}>{importErr}</div>}
        {importMsg && <div role="status" style={{ fontSize: 12, color: 'var(--text-secondary)' }}>{importMsg}</div>}
      </div>

      <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
        <span style={{ fontSize: 12, fontWeight: 600 }}>已导入的订阅链接</span>
        <span className="badge">{urls.length} 条</span>
      </div>

      {urls.length === 0 && (
        <div style={{
          fontSize: 12, color: 'var(--text-secondary)', background: 'var(--surface-1)',
          border: '1px solid var(--border)', padding: '10px 12px',
        }}>
          还没有订阅链接。在上方粘贴链接（每行一个，至少一条）后点「导入订阅」；只使用本地节点文本时也可以不添加订阅链接。
        </div>
      )}

      {urls.map((url, i) => {
        const stat = findSourceStat(url, sourceStats);
        const pr = (probe || []).find((p) => p.kind === 'url' && (p.ref === url.trim() || sourceMatches(url, p.ref)));
        const ps = pr ? probeStatus(pr) : null;
        const statusText = stat ? (stat.total > 0 ? '已检测' : '0 节点') : '待检测';
        const statusColor = stat && stat.total > 0 ? 'var(--text-secondary)' : 'var(--warning, #d97706)';
        const protocols = stat?.protocols ? Object.entries(stat.protocols).sort((a, b) => b[1] - a[1]) : [];
        return (
          <div
            key={i}
            style={{
              border: '1px solid var(--border)', background: 'var(--surface-1)',
              padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: '8px', minWidth: 0,
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
              <span style={{ fontSize: 11, color: 'var(--text-secondary)' }}>订阅链接 {i + 1}</span>
              <span style={{ fontSize: 11, color: statusColor }}>{statusText}</span>
              <div style={{ marginLeft: 'auto', display: 'flex', gap: '4px' }}>
                <button
                  type="button"
                  className="btn-ghost"
                  style={SMALL_BTN}
                  onClick={() => copyUrl(url)}
                  aria-label={`复制第 ${i + 1} 条订阅链接`}
                >
                  <Copy size={12} aria-hidden="true" /> 复制
                </button>
                <button
                  type="button"
                  className="btn-ghost"
                  style={SMALL_BTN}
                  onClick={() => removeAt(i)}
                  aria-label={`删除第 ${i + 1} 条订阅链接`}
                >
                  <Trash2 size={12} aria-hidden="true" /> 删除
                </button>
              </div>
            </div>
            <input
              type="text"
              value={url}
              spellCheck={false}
              aria-label={`第 ${i + 1} 条订阅链接`}
              placeholder="https://example.com/sub 或 /group/<组名>/all.yaml"
              onChange={(e) => updateAt(i, e.target.value)}
              style={{ width: '100%', fontFamily: 'var(--font-mono)', fontSize: 12 }}
            />
            <SourceStatBadges
              stat={stat}
              runError={runSourceError(runSources, stat?.source || url)}
            />
            {ps && <div style={{ fontSize: 11, color: ps.color }}>测试结果：{ps.text}</div>}
            {stat && stat.total === 0 && !pr && (
              <div style={{ fontSize: 11, color: 'var(--text-secondary)' }}>
                最近一轮没有从这条链接拉到节点（或尚未检测）。可以点下方「测试导入」确认它现在是否能拉取。
              </div>
            )}
            {protocols.length > 0 && (
              <div style={{ fontSize: 11, color: 'var(--text-secondary)' }}>
                协议分布：{protocols.map(([k, v]) => `${k} ${v}`).join(' · ')}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
};

import React, { useEffect, useRef, useState } from 'react';
import { useSheetSwipe } from '../../hooks/useSheetSwipe';
import { X } from 'lucide-react';
import { apiRequest } from '../../api/client';
import { useToast } from '../../components/Toast';
import { openDialog, closeDialog } from '../../lib/dialog';

// 九个可导出格式。文件名与后端 exportableFiles 白名单必须一一对应，
// 任何一侧新增都要同步改另一侧，否则下载会 400
//（防漂移断言见 check-front-views-p3.mjs 的 FV-EXPORT-LIST）。
const FORMATS = [
  { key: 'mihomo.yaml', label: 'Clash / mihomo' },
  { key: 'all.yaml', label: '纯节点池' },
  { key: 'all-raw.yaml', label: '全量原始（含被过滤协议）' },
  { key: 'surge.conf', label: 'Surge' },
  { key: 'loon.conf', label: 'Loon' },
  { key: 'qx.conf', label: 'Quantumult X' },
  { key: 'singbox.json', label: 'sing-box' },
  { key: 'stash.yaml', label: 'Stash' },
  { key: 'egern.yaml', label: 'Egern' },
];

interface LinkInfo { base: string; token: string }

interface ExportDialogProps {
  open: boolean;
  groupName: string;
  onClose: () => void;
}

export const ExportDialog: React.FC<ExportDialogProps> = ({ open, groupName, onClose }) => {
  const { showToast } = useToast();
  const [selected, setSelected] = useState(FORMATS[0].key);
  const [linkInfo, setLinkInfo] = useState<LinkInfo | null>(null);
  const [loading, setLoading] = useState(false);
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  // 底部 sheet 的下滑关闭；导出面板没有内部滚动区，整块内容都可见
  const swipe = useSheetSwipe<HTMLDialogElement>({ panelRef: dialogRef, onDismiss: onClose, enabled: open });
  // 请求序号：切组时只接受最后一次响应，避免慢请求覆盖新组的数据。
  const reqSeqRef = useRef(0);
  const titleId = React.useId();

  // 显隐一律走 lib/dialog 的 openDialog/closeDialog（内部按内核能力选择模态或
  // 普通显示），组件始终挂载。
  // 不能写成 if (!open) return null：那样 dialogRef.current 会变 null，
  // effect 里的 close() 无处调用，模态遮罩永久残留（本仓踩过的真实事故）。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d) return;
    if (open) openDialog(d);
    else closeDialog(d);
  }, [open]);

  useEffect(() => {
    if (!open) return;
    // 【修复 2026-11-30】先清空上一组的链接信息，再发请求。
    //
    // 此前这里只 setLoading(true)，不清 linkInfo。而下面的渲染分支是
    // `{linkInfo && (...)}`，与 loading 分支互相独立，于是切组后新请求返回前，
    // 面板标题已是新组、链接区显示的还是上一组的 base，点「复制链接」复制出去
    // 的是**上一组**的订阅地址。buildURL 只用 linkInfo.base 拼装，不会自我纠正。
    setLinkInfo(null);
    setLoading(true);
    // 请求序号：只接受最后一次响应，避免慢请求覆盖新组的数据。
    const seq = ++reqSeqRef.current;
    apiRequest<Record<string, LinkInfo>>('/api/export/links')
      .then((data) => {
        if (seq !== reqSeqRef.current) return; // 已有更新的请求，丢弃本次结果
        setLinkInfo(data[groupName] || null);
      })
      .catch((e: any) => {
        if (seq !== reqSeqRef.current) return;
        setLinkInfo(null);
        showToast(`获取链接信息失败: ${e?.message || '请稍后重试'}`, true);
      })
      // 收尾放在 then 的第二参而不是 .finally：ES2018 才有的 .finally
      // 在 Safari 13 / 旧 Android WebView 上不存在，走到这里会 TypeError，
      // 表现为「导出面板一直转圈」。成功与失败两条路都要走到这里。
      .then(
        () => { if (seq === reqSeqRef.current) setLoading(false); },
        () => { if (seq === reqSeqRef.current) setLoading(false); },
      );
  }, [open, groupName]);

  // 链接由 base + 文件名 + token + #组名 拼成。
  // # 后为碎片段，不会发给服务器，仅用于客户端显示订阅名称。
  const buildURL = () => {
    if (!linkInfo) return '';
    const token = linkInfo.token ? `?token=${encodeURIComponent(linkInfo.token)}` : '';
    // 组名已被后端 groupNamePattern 限制为 ASCII，无需再编码。
    return `${linkInfo.base}/${selected}${token}#${groupName}`;
  };

  const handleCopy = () => {
    const url = buildURL();
    if (!url) { showToast('链接尚未就绪'); return; }
    // 【修复 2026-11-30】必须判空 navigator.clipboard。
    //
    // 非安全上下文（http 且非 localhost）下 navigator.clipboard 为 undefined，
    // 直接访问 .writeText 是**同步 Type​Error**，不在 Promise 里，后面的 .catch 捕不到。
    // 本仓默认 :8199 明文 HTTP 部署，这条路径是常态而非边缘。
    // 同仓 GroupSharesPanel.copy（:145-160）已有判空 + execCommand 兜底，这里对齐。
    if (navigator.clipboard) {
      navigator.clipboard.writeText(url)
        .then(() => showToast('订阅链接已复制'))
        .catch(() => showToast('复制失败，请手动选中', true));
      return;
    }
    // 明文 HTTP 兜底：用隐藏 input + execCommand 复制
    const inp = document.createElement('input');
    inp.value = url;
    document.body.appendChild(inp);
    inp.select();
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

  const handleDownload = () => {
    if (!linkInfo) { showToast('链接尚未就绪'); return; }
    // 走会话鉴权的后端端点，避免把 token 作为下载 URL 暴露给浏览器历史记录
    const href = `/api/export/${encodeURIComponent(groupName)}/${selected}`;
    const a = document.createElement('a');
    a.href = href;
    a.download = `${groupName}-${selected}`;
    document.body.appendChild(a);
    a.click();
    a.remove();
  };

  return (
    <dialog
      ref={dialogRef}
      className="app-sheet sheet-swipe"
      aria-labelledby={titleId}
      closedby="any"
      // 原生 dialog 的 cancel 事件先于关闭触发，用它把 onClose 交回父组件，
      // 从而让 Esc 与点击遮罩这两条关闭路径都能生效（此前是手写遮罩 + 无 Esc）。
      onCancel={(e) => { e.preventDefault(); onClose(); }}
      onClick={(e) => {
        if (e.target === dialogRef.current) onClose();
      }}
      style={{
        width: '100%', maxWidth: '560px', background: 'var(--card)',
        padding: '18px 20px', paddingBottom: 'max(24px, env(safe-area-inset-bottom))', border: '1px solid var(--border, #232b38)',
        // 底部 sheet 形态：贴底显示，圆角只在上面两角
        margin: 'auto 0 0 0', borderTopLeftRadius: '14px', borderTopRightRadius: '14px',
        borderBottomLeftRadius: 0, borderBottomRightRadius: 0,
      }}
    >
        <div {...swipe.handleProps} className="sheet-handle" aria-hidden="true" />
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <div id={titleId} style={{ fontSize: '14px', fontWeight: 600, color: 'var(--text-primary)' }}>
            导出订阅 · {groupName}
          </div>
          <button onClick={onClose} aria-label="关闭导出面板" style={{ background: 'transparent', border: 'none', cursor: 'pointer', color: 'var(--text-secondary)' }}>
            <X size={16} />
          </button>
        </div>

        {loading && <div style={{ marginTop: '16px', fontSize: '12px', color: 'var(--text-secondary)' }}>正在获取链接信息...</div>}

        {!loading && !linkInfo && (
          <div style={{ marginTop: '16px', fontSize: '12px', color: 'var(--danger, #dc2626)' }}>
            无法获取链接信息。请确认该组已启用，且服务端已配置订阅凭据。
          </div>
        )}

        {linkInfo && (
          <>
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '8px', marginTop: '16px' }}>
              {FORMATS.map((f) => (
                <button
                  key={f.key}
                  onClick={() => setSelected(f.key)}
                  style={{
                    padding: '10px 12px', textAlign: 'left', cursor: 'pointer',
                    background: selected === f.key ? 'var(--btn-primary-bg)' : 'transparent',
                    border: '1px solid var(--border, #232b38)', borderRadius: '8px',
                    color: selected === f.key ? 'var(--btn-primary-fg)' : 'var(--text-primary)',
                  }}
                >
                  <div style={{ fontSize: '13px', fontWeight: 500 }}>{f.label}</div>
                  <div style={{ fontSize: '11px', color: 'var(--text-secondary)', marginTop: '2px' }}>{f.key}</div>
                </button>
              ))}
            </div>

            <div style={{ marginTop: '16px' }}>
              <div style={{ fontSize: '11px', color: 'var(--text-secondary)', marginBottom: '6px' }}>订阅链接</div>
              <div style={{
                padding: '10px', background: 'var(--log-bg)', border: '1px solid var(--border, #232b38)',
                borderRadius: '8px', fontSize: '11px', wordBreak: 'break-all', color: 'var(--text-primary)',
              }}>
                {buildURL()}
              </div>
            </div>

            <div style={{ display: 'flex', gap: '8px', marginTop: '14px' }}>
              <button onClick={handleCopy} style={{ flex: 1, padding: '9px', cursor: 'pointer', border: '1px solid var(--accent)', background: 'transparent', color: 'var(--accent)', borderRadius: '8px', fontSize: '13px' }}>
                复制链接
              </button>
              {/* 实心底配白字用中性主色：--accent 是文字色，深色主题下作实心底白字只有 3.2:1 */}
              <button onClick={handleDownload} style={{ flex: 1, padding: '9px', cursor: 'pointer', border: 'none', background: 'var(--btn-primary-bg)', color: 'var(--btn-primary-fg)', borderRadius: '8px', fontSize: '13px' }}>
                下载文件
              </button>
            </div>
          </>
        )}
    </dialog>
  );
};

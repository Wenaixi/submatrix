/**
 * 危险操作的确认框。
 *
 * 为什么不用 window.confirm：它是阻塞式原生弹窗，样式不可控、无法说明后果，
 * 且在部分移动端浏览器里会被拦截或显示为极窄的一行。删除分组会连带让
 * 「每组都有默认分享链接」的承诺失效——已发出去的订阅链接永久失效，
 * 这个后果必须写在弹窗正文里，原生 confirm 做不到。
 *
 * 语义依 modern-web-guidance 的 dialog 指南：
 * - 原生 `<dialog>` 模态，不写 role="dialog" / aria-modal / 手写焦点陷阱；
 * - aria-labelledby 指向标题；
 * - 危险确认的初始焦点放在「安全动作」（取消），避免误按回车即执行；
 * - 用 `<form method="dialog">` 关闭，从 returnValue 读取选择并复位。
 */
import React, { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { closeDialog, openDialog, supportsModalDialog } from '../lib/dialog';

export interface ConfirmOptions {
  title: string;
  /** 正文：要说清「会发生什么」，不只是一句「确定吗」。 */
  message?: string;
  /** 确认按钮文案，默认「确定」。危险操作用动词，如「删除」。 */
  confirmLabel?: string;
  /** 危险操作：确认按钮走危险色，且初始焦点强制落在取消。 */
  danger?: boolean;
}

type ConfirmFn = (opts: ConfirmOptions) => Promise<boolean>;

const ConfirmContext = createContext<ConfirmFn>(async () => false);

/** 在组件里取确认函数：`const ok = await confirm({...}); if (!ok) return;` */
export const useConfirm = () => useContext(ConfirmContext);

export const ConfirmProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const [pending, setPending] = useState<ConfirmOptions | null>(null);
  // 当前等待结算的 Promise；关闭时结算它并清空。
  const pendingResolverRef = useRef<((ok: boolean) => void) | null>(null);
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const cancelRef = useRef<HTMLButtonElement | null>(null);
  const titleId = React.useId();
  const messageId = React.useId();

  const confirm = useCallback<ConfirmFn>((opts) => {
    // 同一时刻只允许一个确认框：新请求先结算上一个为「取消」，
    // 否则它的 Promise 永远不会 settle，调用方会一直挂着。
    // 结算必须在这里做（不是在 setPending 的 updater 里），
    // updater 可能被 React 重复调用，在里面结算会出错。
    pendingResolverRef.current?.(false);
    return new Promise<boolean>((resolve) => {
      pendingResolverRef.current = resolve;
      setPending({ ...opts });
    });
  }, []);

  // 显隐与原生 dialog 同步。不支持模态的内核由 openDialog 退化（面板仍显示）。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d) return;
    if (pending) openDialog(d);
    else closeDialog(d);
  }, [pending]);

  // 初始焦点：安全动作优先。指南要求危险确认把焦点给「取消」，
  // 避免用户按回车就直接执行不可逆操作。
  useEffect(() => {
    if (!pending) return;
    if (!supportsModalDialog()) return;
    const t = setTimeout(() => cancelRef.current?.focus(), 0);
    return () => clearTimeout(t);
  }, [pending]);

  // 关闭时读取选择。Esc / 点遮罩都不产生 returnValue，一律视为取消；
  // 读完立刻复位，避免上一次的值残留到下一次。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d) return;
    const onClose = () => {
      const v = d.returnValue;
      d.returnValue = '';
      pendingResolverRef.current?.(v === 'ok');
      pendingResolverRef.current = null;
      setPending(null);
    };
    d.addEventListener('close', onClose);
    return () => d.removeEventListener('close', onClose);
  }, []);

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      <dialog
        ref={dialogRef}
        aria-labelledby={titleId}
        aria-describedby={pending?.message ? messageId : undefined}
        style={{ width: 'min(440px, 92vw)', padding: 0 }}
      >
        {pending && (
          <form method="dialog" style={{ padding: '18px 20px' }}>
            <h2 id={titleId} style={{ margin: '0 0 10px', fontSize: '15px', fontWeight: 600 }}>
              {pending.title}
            </h2>
            {pending.message && (
              <p
                id={messageId}
                style={{
                  margin: '0 0 18px',
                  fontSize: '13px',
                  lineHeight: 1.6,
                  color: 'var(--text-secondary)',
                }}
              >
                {pending.message}
              </p>
            )}
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
              {/* autofocus 落在取消上：危险操作的默认动作必须是「不做」。 */}
              <button ref={cancelRef} type="submit" value="cancel" autoFocus className="btn-ghost">
                取消
              </button>
              <button
                type="submit"
                value="ok"
                className="btn-primary"
                style={pending.danger ? { background: '#dc2626', borderColor: '#dc2626' } : undefined}
              >
                {pending.confirmLabel ?? '确定'}
              </button>
            </div>
          </form>
        )}
      </dialog>
    </ConfirmContext.Provider>
  );
};

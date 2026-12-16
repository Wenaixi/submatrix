import React, { createContext, useContext, useState, useCallback, useEffect, useRef } from 'react';
import { Check, AlertCircle } from 'lucide-react';

interface ToastContextType {
  showToast: (msg: string, isError?: boolean) => void;
}

const ToastContext = createContext<ToastContextType>({ showToast: () => {} });

export const useToast = () => useContext(ToastContext);

export const ToastProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const [toast, setToast] = useState<{ msg: string; isError: boolean } | null>(null);
  // 播报文本与视觉 toast 分开保存：视觉 toast 2.2 秒后移除，
  // 但 live region 需要把文本留在 DOM 里才能被读屏软件可靠播报。
  const [statusMsg, setStatusMsg] = useState('');
  const [errorMsg, setErrorMsg] = useState('');
  // 【修复 2026-11-30】保存定时器 id，连发时清掉上一个。
  //
  // 原先每次 showToast 都新建 setTimeout 却不清旧值：连发两条提示时，
  // 第一条的 2.2 秒定时器会到点把**第二条**提前清掉（实测第二条只显示约 0.2 秒）。
  // 典型场景：拖拽重排的「顺序已调整」紧跟「配置已保存」，后者几乎看不见。
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const showToast = useCallback((msg: string, isError = false) => {
    setToast({ msg, isError });
    // 普通状态用 polite，错误用 assertive；先清空再写入，确保重复文本也会被重新播报
    if (isError) {
      setErrorMsg('');
      requestAnimationFrame(() => setErrorMsg(msg));
    } else {
      setStatusMsg('');
      requestAnimationFrame(() => setStatusMsg(msg));
    }
    if (timerRef.current !== null) {
      clearTimeout(timerRef.current);
    }
    timerRef.current = setTimeout(() => {
      setToast(null);
      timerRef.current = null;
    }, 2200);
  }, []);

  // 卸载时清掉未触发的定时器，避免卸载后 setState（r8frontui-8）。
  useEffect(() => () => {
    if (timerRef.current !== null) clearTimeout(timerRef.current);
  }, []);

  return (
    <ToastContext.Provider value={{ showToast }}>
      {children}
      {toast && (
        // 视觉提示对读屏软件隐藏，避免与下方 live region 重复播报
        <div className="matrix-toast-center" aria-hidden="true" style={
          toast.isError ? { borderColor: 'var(--danger,#dc2626)' } : undefined
        }>
          {toast.isError ? <AlertCircle size={15} color="currentColor" /> : <Check size={15} color="currentColor" />}
          <span>{toast.msg}</span>
        </div>
      )}
      <div className="visually-hidden" role="status" aria-live="polite" aria-atomic="true">{statusMsg}</div>
      <div className="visually-hidden" role="alert" aria-atomic="true">{errorMsg}</div>
    </ToastContext.Provider>
  );
};

import React, { createContext, useContext, useState, useCallback } from 'react';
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
    setTimeout(() => {
      setToast(null);
    }, 2200);
  }, []);

  return (
    <ToastContext.Provider value={{ showToast }}>
      {children}
      {toast && (
        // 视觉提示对读屏软件隐藏，避免与下方 live region 重复播报
        <div className="matrix-toast-center" aria-hidden="true" style={{
          backgroundColor: toast.isError ? '#18181b' : '#000000',
          borderColor: toast.isError ? '#dc2626' : '#000000'
        }}>
          {toast.isError ? <AlertCircle size={15} color="#ef4444" /> : <Check size={15} color="#ffffff" />}
          <span>{toast.msg}</span>
        </div>
      )}
      <div className="visually-hidden" role="status" aria-live="polite" aria-atomic="true">{statusMsg}</div>
      <div className="visually-hidden" role="alert" aria-atomic="true">{errorMsg}</div>
    </ToastContext.Provider>
  );
};

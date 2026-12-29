import React, { createContext, useContext, useState, useCallback, useEffect, useRef } from 'react';
import { Check, AlertCircle, X } from 'lucide-react';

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
    // 停留时长按文本长度自适应：固定 2.2 秒只够读 10 来个汉字，
    // 而本仓多条错误文案长达 30 余字（如「至少保留一个分组：空列表保存
    // 会删掉全部组的默认分享链接」），一条提示看不完就消失，用户等于没被告知。
    //
    // 中文按 ~6 字/秒的中速阅读估算，再留 1 秒反应时间；
    // 错误额外加 1.5 秒（要留时间判断怎么处理）。上限 9 秒，避免长文案把屏幕糊住。
    const readMs = msg.length * 165 + 1000 + (isError ? 1500 : 0);
    const holdMs = Math.min(9000, Math.max(2200, readMs));
    timerRef.current = setTimeout(() => {
      setToast(null);
      timerRef.current = null;
    }, holdMs);
  }, []);

  // 卸载时清掉未触发的定时器，避免卸载后 setState（r8frontui-8）。
  useEffect(() => () => {
    if (timerRef.current !== null) clearTimeout(timerRef.current);
  }, []);

  // 手动关闭：长文案可能一次读不完，且提示会盖住页面内容。
  // 只让 toast 可点掉，live region 的文本保留（读屏已播报过，清掉反而会让
  // 用户想回看时找不到）。关闭时同时清掉定时器，避免它到点再 setToast(null)。
  const dismiss = useCallback(() => {
    if (timerRef.current !== null) {
      clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    setToast(null);
  }, []);

  return (
    <ToastContext.Provider value={{ showToast }}>
      {children}
      {toast && (
        // 视觉提示对读屏软件隐藏，避免与下方 live region 重复播报。
        // 点击关闭是给视觉用户的额外便利，刻意不放进 Tab 序列：
        // aria-hidden 的子树若不进无障碍树却能获得焦点，焦点会落到一个
        // 读屏念不出来的元素上，属无障碍反模式。键盘用户不受影响——
        // 提示本来就会自动消失，且内容已由下方 live region 播报过。
        <div
          className="matrix-toast-center"
          aria-hidden="true"
          title="点击关闭"
          onClick={dismiss}
          style={{
            cursor: 'pointer',
            ...(toast.isError ? { borderColor: 'var(--danger,#dc2626)' } : undefined),
          }}
        >
          {toast.isError ? <AlertCircle size={15} color="currentColor" /> : <Check size={15} color="currentColor" />}
          <span>{toast.msg}</span>
          <X size={14} aria-hidden style={{ opacity: 0.6, flexShrink: 0 }} />
        </div>
      )}
      <div className="visually-hidden" role="status" aria-live="polite" aria-atomic="true">{statusMsg}</div>
      <div className="visually-hidden" role="alert" aria-atomic="true">{errorMsg}</div>
    </ToastContext.Provider>
  );
};

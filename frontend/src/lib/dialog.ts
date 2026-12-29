/**
 * 原生 dialog 的安全封装。
 *
 * 不用原生 dialog 的问题：`<dialog>` 在不支持它的内核里只是一个未知元素，
 * `showModal` 与 `close` 都不存在，直接调用会抛 TypeError（抽屉永远打不开）。
 * 更隐蔽的是 `HTMLDialogElement.prototype` 本身可能未定义——模块顶层一旦访问它，
 * 整个 chunk 在加载阶段就崩，页面直接白屏。
 *
 * 因此本仓所有 dialog 显隐、关闭与能力探测都必须经这三个函数，
 * 不得直接写 `d.showModal()` / `d.close()` / `HTMLDialogElement.prototype`。
 */

/** 内核是否支持 `<dialog>` 的模态能力。 */
export function supportsModalDialog(): boolean {
  return (
    typeof HTMLDialogElement !== 'undefined' &&
    typeof HTMLDialogElement.prototype.showModal === 'function'
  )
}

/**
 * 打开模态。不支持时退化为 `open` 属性：面板仍显示，但失去背景 inert 与焦点限制。
 * 这是「能显示」优于「完美语义」的降级，不做手写遮罩（手写遮罩是本仓明令禁止的反模式）。
 */
export function openDialog(d: HTMLDialogElement | null | undefined): void {
  if (!d || d.open) return
  if (supportsModalDialog()) {
    d.showModal()
    return
  }
  // 降级路径：非模态显示，Esc 与遮罩点击由各自组件已有的监听兜住。
  d.setAttribute('open', '')
}

/** 关闭。不支持的显隐模式下 `open` 是手动加的属性，必须手动摘掉。 */
export function closeDialog(d: HTMLDialogElement | null | undefined): void {
  if (!d) return
  if (supportsModalDialog()) {
    if (d.open) d.close()
    return
  }
  d.removeAttribute('open')
}

/** 当前是否处于打开状态；不依赖 `d.open` 反射（部分降级环境不维护它）。 */
export function isDialogOpen(d: HTMLDialogElement | null | undefined): boolean {
  if (!d) return false
  return d.hasAttribute('open')
}

/** `closedby` 能力探测，供「点击外部关闭」的补丁判断是否需要安装。 */
export function supportsClosedBy(): boolean {
  return typeof HTMLDialogElement !== 'undefined' && 'closedBy' in HTMLDialogElement.prototype
}

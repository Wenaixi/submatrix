/**
 * 老内核的运行时 API 兜底。
 *
 * 为什么需要这个文件（和为什么会漏）：
 * Vite 的 `build.target` 只降**语法**，esbuild 不做 API polyfill。
 * 把 target 设成 es2017 之后，`??` 与 `?.` 会消失，产物语法能被老内核解析——
 * 但 `Promise.allSettled`（ES2020）与 `Promise.prototype.finally`（ES2018）
 * 仍然是运行时才炸的东西：语法解析通过、整份 JS 照常执行，直到跑到那一行才抛
 * TypeError。表现与「白屏」不同，是「页面能开、点某个按钮就坏」，更难归因。
 *
 * 更根本的原因在 tsconfig：它的 `lib` 曾写 ES2020，所以 TypeScript 一路放行
 * ES2018 及以上的 API，而构建目标是 es2017 —— 两处口径不一致，编译器不会报错。
 * 现在 tsconfig 的 target/lib 已对齐 es2017，新写的这类调用会在 `tsc --noEmit`
 * 阶段立刻被点名（TS2550），不必等到真机跑。
 *
 * 因此本文件的函数是「对齐之后仍然保留」的兼容层：老内核得到等价行为，
 * 新内核走原生实现，没有额外开销。
 */

/** 把 `Promise.prototype.finally` 写成对 ES2017 也成立的等价形态。 */
export function always<T>(p: Promise<T>, fn: () => void): Promise<T> {
  return p.then(
    (v) => { fn(); return v },
    (e) => { fn(); throw e },
  )
}

/**
 * `Promise.allSettled` 的等价实现：等全部结束，永不 reject。
 *
 * 只保留调用点真正用到的 `status` / `value` / `reason` 三字段，
 * 不实现完整规范里的其它细节——本仓只需要「全等到、能分辨成败」。
 */
export type SettledResult<T> =
  | { status: 'fulfilled'; value: T }
  | { status: 'rejected'; reason: unknown }

export function allSettled<T>(
  promises: Array<Promise<T>>,
): Promise<Array<SettledResult<T>>>
/**
 * 元组形态：逐个位置保留各自的类型，调用方才能写
 * `const [a, b] = await allSettled([getA(), getB()])` 并分别读 a.value / b.value。
 * 只给一个 `T` 会让异构的两个请求退化成联合类型，`a.value` 无法直接赋值。
 */
export function allSettled<T extends readonly unknown[]>(
  promises: [...T],
): Promise<{ [K in keyof T]: SettledResult<Awaited<T[K]>> }>
export function allSettled(promises: Array<Promise<unknown>>): Promise<unknown> {
  const n: any = Promise as any
  if (typeof n.allSettled === 'function') {
    return n.allSettled(promises)
  }
  return Promise.all(
    promises.map((p) =>
      Promise.resolve(p).then(
        (value) => ({ status: 'fulfilled', value }),
        (reason) => ({ status: 'rejected', reason }),
      ),
    ),
  )
}

/** 只需「等全部结束、不关心成败」时的简写，避免调用点各自写一遍空 map。 */
export function settleAll(promises: Array<Promise<unknown>>): Promise<void> {
  return allSettled(promises).then(() => undefined)
}

/**
 * 订阅 `matchMedia` 的变化，兼容只提供 `addListener` 的旧内核。
 *
 * `MediaQueryList.addEventListener` 到 Safari 14 / Chrome 84 才有；
 * 在那之前同一功能叫 `addListener`（已废弃但仍在所有浏览器里）。而本仓的
 * 产物基线是 es2017，命中「能解析产物、但只有 addListener」的内核是真实存在的。
 *
 * 这行代码原本分散在 useViewport / WorldMap / theme 三处各自直调 addEventListener。
 * 收敛到一处，是因为它一旦抛 TypeError，最坏情况不是「某个功能失灵」而是
 * `useViewport` 的订阅链崩掉——断点判定、底部标签栏、拖拽阈值全部失效。
 *
 * 返回取消订阅函数；两者都不存在时退化为空函数，调用方无需再判空。
 */
export function onMediaChange(mq: MediaQueryList, handler: (e: MediaQueryListEvent) => void): () => void {
  const anyMq = mq as any
  if (typeof anyMq.addEventListener === 'function') {
    mq.addEventListener('change', handler)
    return () => mq.removeEventListener('change', handler)
  }
  if (typeof anyMq.addListener === 'function') {
    anyMq.addListener(handler)
    return () => anyMq.removeListener(handler)
  }
  return () => {}
}

// 同组 toggle 单飞队列的纯逻辑内核：无 React、无 DOM，node 断言脚本可直接测试。
// 只用 ES2017 运行时能力（不用 Promise.prototype.finally / Promise.allSettled）。

/**
 * 创建一个按组名隔离的串行队列。
 *
 * enqueue 对同组严格 FIFO，一次只运行一个 send：前一笔成功或失败都继续启动下一笔，
 * 返回给调用方的 Promise 保留本次 send 的成败；内部另存永不 reject 的尾 Promise
 * 供后续排队，并在它仍是该组当前尾时清理。不同组的 tail 互不相干，可以并行。
 *
 * rename 把旧的队尾迁移/合并到新组名，使之后 enqueue(newName) 等待旧任务；
 * 没有旧队尾时什么也不做，已排队任务不会丢弃。
 */
export function createToggleQueue() {
  /** @type {Map<string, Promise<void>>} */
  const tails = new Map();

  const forget = (name, tail) => {
    if (tails.get(name) === tail) tails.delete(name);
  };

  const enqueue = (name, send) => {
    const prev = tails.get(name) || Promise.resolve();
    const run = prev.then(() => send());
    // 尾 Promise 永不 reject，保证前一笔失败不阻断后续；run 本身保留失败给调用方。
    const tail = run.then(() => undefined, () => undefined);
    tails.set(name, tail);
    tail.then(() => forget(name, tail));
    return run;
  };

  const rename = (oldName, newName) => {
    if (oldName === newName) return;
    const oldTail = tails.get(oldName);
    if (!oldTail) return;
    const newTail = tails.get(newName);
    tails.delete(oldName);
    // 两条 tail 都永不 reject，合并后的 tail 只在两者都 settled 后完成。
    const merged = Promise.all(newTail ? [oldTail, newTail] : [oldTail])
      .then(() => undefined, () => undefined);
    tails.set(newName, merged);
    merged.then(() => forget(newName, merged));
  };

  return { enqueue, rename };
}

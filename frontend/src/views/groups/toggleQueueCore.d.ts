// toggleQueueCore.js 的类型声明。
// 实现在 .js 里是为了让 node 断言脚本零构建直接 import（同 reorderCore 的先例）。

export interface ToggleQueue {
  enqueue(name: string, send: () => Promise<void>): Promise<void>;
  rename(oldName: string, newName: string): void;
}

export function createToggleQueue(): ToggleQueue;

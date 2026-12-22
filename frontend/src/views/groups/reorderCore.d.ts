// reorderCore.js 的类型声明。
// 实现在 .js 里是为了让 node 断言脚本零构建直接 import（同 namingPreviewCore 的先例）。

export declare function moveItem<T>(list: T[], from: number, to: number): T[];

export declare function decideActivation(input: {
  pointerType: string;
  holdMs: number;
  movedPx: number;
}): 'arm' | 'cancel' | 'pending';

export declare function autoscrollStep(
  pointerY: number,
  top: number,
  bottom: number,
  edge?: number,
  maxStep?: number,
): number;

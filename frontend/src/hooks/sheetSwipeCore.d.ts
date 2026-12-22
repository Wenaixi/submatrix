// sheetSwipeCore.js 的类型声明。
// 实现在 .js 里是为了让 node 断言脚本零构建直接 import（同 reorderCore 的先例）。

export declare function decideRelease(input: {
  dy: number;
  velocityY: number;
  scrollTop?: number;
  distanceThreshold?: number;
  velocityThreshold?: number;
}): 'ignore' | 'dismiss' | 'settle';

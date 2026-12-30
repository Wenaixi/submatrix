import { useSyncExternalStore } from 'react';
import { onMediaChange } from '../lib/compat';

/** 视口能力标记。断点数值的唯一文档来源是 styles/responsive.css 顶部注释。 */
export interface ViewportFlags {
  compact: boolean;       // 窄屏手机：(max-width: 639px)
  medium: boolean;        // 平板、大手机横屏：(min-width: 640px) and (max-width: 1023px)
  expanded: boolean;      // 桌面：(min-width: 1024px)
  micro: boolean;         // 折叠屏外屏、大缩放：(max-width: 359px)
  short: boolean;         // 横屏矮屏：(orientation: landscape) and (max-height: 480px)
  coarse: boolean;        // 触屏：(pointer: coarse)
  reducedMotion: boolean; // 系统减弱动效：(prefers-reduced-motion: reduce)
}

// 查询字符串集中于此，修改时必须同步 responsive.css 顶部的断点注释。
const QUERIES = {
  compact: '(max-width: 639px)',
  medium: '(min-width: 640px) and (max-width: 1023px)',
  expanded: '(min-width: 1024px)',
  micro: '(max-width: 359px)',
  short: '(orientation: landscape) and (max-height: 480px)',
  coarse: '(pointer: coarse)',
  reducedMotion: '(prefers-reduced-motion: reduce)',
} as const;

type FlagKey = keyof typeof QUERIES;
const KEYS = Object.keys(QUERIES) as FlagKey[];

const EMPTY: ViewportFlags = {
  compact: false,
  medium: false,
  expanded: false,
  micro: false,
  short: false,
  coarse: false,
  reducedMotion: false,
};

// useSyncExternalStore 用 Object.is 比较快照，每次返回新对象会无限重渲染。
// 因此按「查询结果位串」缓存：结果不变时必须返回同一个引用。
let cachedKey = '';
let cachedFlags: ViewportFlags = EMPTY;

function hasMedia(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function';
}

function subscribe(onChange: () => void): () => void {
  if (!hasMedia()) return () => {};
  const lists = KEYS.map((k) => window.matchMedia(QUERIES[k]));
  // 必须走 compat 的 onMediaChange：旧内核只有 addListener，没有 addEventListener。
  // 这行若抛错，整条订阅链断掉，断点判定与底栏全部失效。
  const offs = lists.map((l) => onMediaChange(l, onChange));
  return () => offs.forEach((off) => off());
}

function getSnapshot(): ViewportFlags {
  if (!hasMedia()) return EMPTY;
  const next: ViewportFlags = { ...EMPTY };
  let key = '';
  for (const k of KEYS) {
    const matched = window.matchMedia(QUERIES[k]).matches;
    next[k] = matched;
    key += matched ? '1' : '0';
  }
  if (key !== cachedKey) {
    cachedKey = key;
    cachedFlags = next;
  }
  return cachedFlags;
}

// 无 DOM 环境（服务端渲染、测试）一律返回全 false 的稳定快照。
function getServerSnapshot(): ViewportFlags {
  return EMPTY;
}

/** 订阅视口能力变化。纯 CSS 能表达的布局不要用它，只有需要在 JS 里分支时才用。 */
export function useViewport(): ViewportFlags {
  return useSyncExternalStore(subscribe, getSnapshot, getServerSnapshot);
}

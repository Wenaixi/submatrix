import type { GroupItem } from '../../api/client';

// 数字字段的纯逻辑：输入框文本草稿与数值互转。
//
// 单独成模块只为可断言：scripts/check-num-fields.mjs 直接 import 真实实现
// （Node 22.18+ 原生剥离 TS 类型），不复制第二份逻辑。
// 此前这类逻辑埋在组件里，只能正则抠源码再求值，写法一变就假失败。

export type NumKey = 'timeout' | 'downloadTimeout' | 'mediaTimeout' | 'minSpeed' | 'downloadMb' | 'successLimit';
export interface NumTexts { timeout: string; downloadTimeout: string; mediaTimeout: string; minSpeed: string; downloadMb: string; successLimit: string }
export const NUM_FIELD_PATCH: Record<NumKey, string> = {
  timeout: 'timeout', downloadTimeout: 'download_timeout', mediaTimeout: 'media_check_timeout',
  minSpeed: 'min_speed', downloadMb: 'download_mb', successLimit: 'success_limit',
};

// 三个探测参数的默认值。
//
// 它们没有「留空就沿用别处配置」的语义：输入框永远给具体值，
// 用户看到什么就是什么。此前留空要靠后端再走一次回退，多一层口径就多一处不一致。
//   - 测速下载超时 10 秒（够慢速免费节点读完测试文件）
//   - 流媒体检测超时 10 秒（与 check 层 mediaTimeout 的兜底值一致）
//   - 测速流量上限 0 = 不限制（speed.go 的 networkLimitedReader 对 0 不做限速）
export const DEFAULT_DOWNLOAD_TIMEOUT_SEC = 10;
export const DEFAULT_MEDIA_TIMEOUT_SEC = 10;
export const DEFAULT_DOWNLOAD_MB = 0;
// min-speed / success-limit 是三态（空 = 继承全局），这两个值只作 placeholder
// 的兜底显示，绝不写进草稿：0 在它们身上是「不过滤 / 不限」的显式语义。
export const DEFAULT_MIN_SPEED = 0;
export const DEFAULT_SUCCESS_LIMIT = 0;

export function numTextsFromDraft(d: GroupItem): NumTexts {
  const s = (v: number | null | undefined) => (v === null || v === undefined ? '' : String(v));
  return {
    timeout: s(d.Timeout ?? d.timeout ?? 0),
    downloadTimeout: s(d.DownloadTimeout ?? d.download_timeout ?? DEFAULT_DOWNLOAD_TIMEOUT_SEC),
    mediaTimeout: s(d.MediaCheckTimeout ?? d.media_check_timeout ?? DEFAULT_MEDIA_TIMEOUT_SEC),
    // 三态字段（后端是 *int32，nil = 继承全局）：未配时文本留空，
    // 由输入框的 placeholder 展示当前生效的全局值。
    // 不能把全局值填进文本框：那会让「继承」与「显式等于全局」长得一样，
    // 一次失焦就把继承态钉成显式值。
    minSpeed: s(d.MinSpeed ?? d.min_speed),
    downloadMb: s(d.DownloadMB ?? d.download_mb ?? DEFAULT_DOWNLOAD_MB),
    successLimit: s(d.SuccessLimit ?? d.success_limit),
  };
}

export function parseNumField(key: NumKey, rawText: string): { value: number | null; text: string } {
  const raw = rawText.trim();
  // 最低速度门槛与单组最大保留节点数是三态：空文本 = null（继承全局），
  // 0 是显式值（不过滤 / 不限）。后端 config/group.go 用 *int32 区分两者，
  // 这里若把空解析成 0，就等于把「继承」改写成「不限」。
  if (key === 'minSpeed' || key === 'successLimit') {
    if (raw === '') return { value: null, text: '' };
    const v = parseInt(raw, 10);
    // 非法文本按「清空」处理：回到继承态，而不是悄悄写成 0。
    if (!Number.isFinite(v)) return { value: null, text: '' };
    const next = Math.max(0, v);
    return { value: next, text: String(next) };
  }
  const fallback = key === 'timeout' ? 0 : key === 'downloadTimeout' ? DEFAULT_DOWNLOAD_TIMEOUT_SEC : key === 'mediaTimeout' ? DEFAULT_MEDIA_TIMEOUT_SEC : DEFAULT_DOWNLOAD_MB;
  if (raw === '') return { value: fallback, text: String(fallback) };
  const v = parseInt(raw, 10);
  const next = Number.isFinite(v) ? Math.max(0, v) : fallback;
  return { value: next, text: String(next) };
}

// 提交判据：文本与基线一致视为「用户没改」，返回 null 表示不写字段。
// commitNum（失焦）与 buildCommittedDraft（保存/预检）共用这一条，
// 避免两条路径各有一套口径：失焦写一次、保存又写一次，
// 最终把 null 继承态固化成显式值。
export function resolveNumCommit(key: NumKey, rawText: string, baseText: string): { value: number | null; text: string } | null {
  if (rawText === baseText) return null;
  return parseNumField(key, rawText);
}

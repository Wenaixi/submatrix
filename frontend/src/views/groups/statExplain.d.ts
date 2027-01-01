/**
 * statExplain.js 的类型声明。
 *
 * 纯 JS 核心（便于断言脚本直接 import 真实实现）+ 本声明，
 * 与本仓 namingPreviewCore / sourceUtils 同一范式。
 */

export interface GroupStatRunLike {
  round?: number;
  state?: string;
  error?: string;
  candidates?: number;
  sources?: Array<{ error?: string }>;
}

export interface GroupStatCompletedLike {
  round?: number;
}

export interface GroupStatLike {
  hasData?: boolean;
  total?: number;
  alive?: number;
  skipped?: number;
  slow?: number;
  skipReasons?: Record<string, number>;
  run?: GroupStatRunLike;
  completed?: GroupStatCompletedLike;
}

export type ExplainLevel = 'ok' | 'warn' | 'bad';

export function explainGroupStat(stat?: GroupStatLike): { level: ExplainLevel; text: string };

export function statBadge(stat?: GroupStatLike): string;

/**
 * statExplain.js 的类型声明。
 *
 * 纯 JS 核心（便于断言脚本直接 import 真实实现）+ 本声明，
 * 与本仓 namingPreviewCore / sourceUtils 同一范式。
 */

export interface GroupStatLike {
  total?: number;
  alive?: number;
  skipped?: number;
  slow?: number;
}

export type ExplainLevel = 'ok' | 'warn' | 'bad';

export function explainGroupStat(stat?: GroupStatLike): { level: ExplainLevel; text: string };

export function statBadge(stat?: GroupStatLike): string;

// sourceUtils.js 的类型声明（纯 JS 核心供断言脚本直接 import）。
import type { GroupSourceOutcome, GroupSourceStat, NodeViewItem } from '../../api/client';

export interface SourceImportResult {
  inputCount: number;
  added: string[];
  duplicates: string[];
  invalid: string[];
  error: string;
}

export function stripSourceKey(raw: string): string;
export function sourceMatches(rawUrl: string, sourceKey: string): boolean;
export function findSourceStat(rawUrl: string, sources?: GroupSourceStat[]): GroupSourceStat | undefined;
/** 与后端 config.ValidateSubURL 主要判据对齐的前端导入校验。 */
export function isValidSubUrl(line: string): boolean;
/** 保存前逐条校验订阅链接，返回第一条非法链接的原因；空串表示全部合法。 */
export function validateGroupUrlList(urls: string[]): string;
export function parseSourceImport(text: string, existing?: string[]): SourceImportResult;
export function aggregateNodeSources(nodes: NodeViewItem[]): GroupSourceStat[];
export function sourceShort(source: string): string;
export function mergeSourceStats(
  primary: GroupSourceStat[],
  extra: GroupSourceStat[] | undefined,
): GroupSourceStat[];
export function runSourceError(runSources: GroupSourceOutcome[] | undefined, source: string): string;
export function sourceErrorLines(
  stat: GroupSourceStat | null | undefined,
  runError?: string,
): Array<{ kind: 'run' | 'completed'; text: string }>;

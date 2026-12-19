// sourceUtils.js 的类型声明（纯 JS 核心供断言脚本直接 import）。
import type { GroupSourceStat, NodeViewItem } from '../../api/client';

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
export function parseSourceImport(text: string, existing?: string[]): SourceImportResult;
export function aggregateNodeSources(nodes: NodeViewItem[]): GroupSourceStat[];
export function sourceShort(source: string): string;

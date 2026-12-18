import { GroupItem } from '../../api/client';
// 核心逻辑在纯 JS 文件里，这样断言脚本可以直接 import 真实代码，无需剥类型。
// 本文件只负责类型声明与「从抽屉草稿取值」这一层适配。
import {
  previewNodeNames as corePreviewNodeNames,
  previewBranch as corePreviewBranch,
  sampleTags as coreSampleTags,
  previewNameFromBlocks as corePreviewNameFromBlocks,
  editorPreview as coreEditorPreview,
  resolveBlocks as coreResolveBlocks,
  legacyName as coreLegacyName,
  resolveSeparator as coreResolveSeparator,
  resolveIspMode as coreResolveIspMode,
  parseGlobalNaming as coreParseGlobalNaming,
  BLOCK_LABELS,
  BLOCK_TYPES,
  DEFAULT_NAME_BLOCKS,
  NameBlockShape,
  NameBlockType,
  PreviewSample,
  SampleTagsResult,
} from './namingPreviewCore.js';

// 节点命名结果预览：照着后端 check/check.go 的 buildNameFromBlocks 复刻。
//
// 【改命名规则必须同步三处】
//   1. check/check.go 的 buildNameFromBlocks（后端真实实现，有反向注释指回本文件）
//   2. namingPreviewCore.js（真正的纯函数实现）
//   3. 本文件的类型声明（若字段有增减）
// 只改后端不改前端，预览会开始「说谎」——界面显示的名字与实际落盘不一致。
//
// 【模型】
// 名字由一串有序块拼成。块放在哪，产物就落在哪个位置；
// index 块接在上一段后面（短横线），真实序号由去重逻辑决定，预览只展示形态。

export type { NameBlockShape, NameBlockType, PreviewSample };
export { BLOCK_LABELS, BLOCK_TYPES, DEFAULT_NAME_BLOCKS };

/** 节点名块类型（编辑器用的联合类型）。 */
export type NameBlockKind = NameBlockType;

/** 编辑器里的一个块。 */
export interface EditorBlock {
  type: NameBlockKind;
  text?: string;
}

/** 预览用的示例节点，模拟一次检测结束时的输入。 */
export interface PreviewInput {
  /** 组英文标识 */
  groupName: string;
  /** 示例原始节点名（相当于 raw_name） */
  rawName: string;
  /** 两字母国家代码（如「HK」）。后端 res.Country 就是这个形态，不是中文名。 */
  country: string;
  /** 示例地区码标签（如「HK¹」） */
  countryCodeTag: string;
  /** 有序块列表 */
  blocks?: Array<EditorBlock | NameBlockKind>;
  /** 旧规则开关（显式空块走旧规则时使用） */
  unifyName?: boolean;
  enhancedTag?: boolean;
  nodePrefix?: string;
  suffix?: string;
  /** 块之间的分隔符，默认 "|"；显式空串表示不使用分隔符 */
  separator?: string;
  /** ISP 判定模式（auto/local/off）；off 时预览不产 ISP 标签 */
  ispMode?: string;
  /** 预览展示几个节点，默认 3 */
  count?: number;

  // ── 影响标签的检测开关 ──
  checkSpeed?: boolean;
  mediaCheck?: boolean;
  platforms?: string[];
  ispCheck?: boolean;
  sample?: PreviewSample;
}

/** 全局命名配置（config.yaml 顶层 name-blocks / separator / isp-mode）。 */
export interface NamingGlobalConfig {
  nameBlocks?: EditorBlock[];
  separator?: string;
  ispMode?: string;
}

/** 解析全局 config.yaml 原文里的命名配置（无全局值时 nameBlocks 为 undefined，预览回默认七块）。 */
export function parseGlobalNaming(yaml: string): NamingGlobalConfig {
  return coreParseGlobalNaming(yaml);
}

/** 命名分支标识。与 namingPreviewCore.d.ts 的 PreviewBranch 对齐。 */
export type PreviewBranch = 'blocks' | 'legacy' | 'raw';

/** 预览最终节点的名字。 */
export function previewNodeNames(input: PreviewInput): string[] {
  return corePreviewNodeNames(input);
}

/** 判断当前草稿走的是哪条分支。 */
export function previewBranch(input: PreviewInput): PreviewBranch {
  return corePreviewBranch(input);
}

/** 生成示例标签与来源标记，供界面分辨哪些是探测结果。 */
export function sampleTags(input: PreviewInput): SampleTagsResult {
  return coreSampleTags(input);
}

/** 按块拼装单节点预览（showPlaceholders 控制是否显示方括号占位）。 */
export function previewNameFromBlocks(input: PreviewInput, n = 1, showPlaceholders = false): string {
  return corePreviewNameFromBlocks(input, n, showPlaceholders);
}

/** 编辑器显示形态：块用 [方括号] 标识未替换的占位。 */
export function editorPreview(input: PreviewInput, n = 1): string {
  return coreEditorPreview(input, n);
}

/** 块列表规范化：接受字符串或对象，统一成类型数组。undefined 未配 → 默认七块；[] 显式空 → 空（走旧规则）。 */
export function resolveBlockTypes(blocks: Array<EditorBlock | NameBlockKind> | undefined): NameBlockKind[] {
  if (blocks === undefined || blocks === null) {
    return coreResolveBlocks({ groupName: '', rawName: '', country: '', countryCodeTag: '', blocks: undefined });
  }
  return coreResolveBlocks({ groupName: '', rawName: '', country: '', countryCodeTag: '', blocks });
}

/** 旧规则等价预览（显式空块时与后端 switch 对齐）。 */
export function legacyName(input: PreviewInput, n = 1, showPlaceholders = false): string {
  return coreLegacyName(input, n, showPlaceholders);
}

/** 解析生效块列表：组级配置优先（含显式 []），未配则继承全局，全局也没有时返回 undefined（核心回默认七块）。 */
export function resolveEffectiveBlocks(draft: GroupItem, globalBlocks?: EditorBlock[]): EditorBlock[] | undefined {
  const own = resolveDraftBlocks(draft);
  return own !== undefined ? own : globalBlocks;
}

/** 从抽屉草稿里取出预览需要的全部字段（走双键兜底链，并合并全局命名配置）。 */
export function namingFieldsFromDraft(
  draft: GroupItem,
  platforms: string[] = [],
  global: NamingGlobalConfig = {},
): Pick<
  PreviewInput,
  | 'groupName'
  | 'blocks'
  | 'separator'
  | 'ispMode'
  | 'checkSpeed'
  | 'mediaCheck'
  | 'platforms'
  | 'ispCheck'
  | 'unifyName'
  | 'enhancedTag'
  | 'nodePrefix'
  | 'suffix'
> {
  const blocks = resolveEffectiveBlocks(draft, global.nameBlocks);
  // 显式空串 "" 必须保留（组级不使用分隔符），只有 null/undefined 才继承全局/默认。
  const ownSeparator = draft.Separator !== undefined && draft.Separator !== null
    ? draft.Separator
    : draft.separator;
  const ownIspMode = draft.ISPMode ?? draft.isp_mode ?? draft.ispMode;
  return {
    groupName: String(draft.Name ?? draft.name ?? '').trim() || 'group',
    blocks,
    separator: coreResolveSeparator(ownSeparator, global.separator),
    ispMode: coreResolveIspMode(ownIspMode, global.ispMode),
    checkSpeed: (draft.CheckSpeed ?? draft.check_speed ?? draft.checkSpeed) === true,
    mediaCheck: (draft.MediaCheck ?? draft.media_check ?? draft.mediaCheck) === true,
    platforms,
    ispCheck: (draft.ISPCheck ?? draft.isp_check ?? draft.ispCheck) === true,
    unifyName: (draft.UnifyName ?? draft.unify_name ?? draft.unifyName) === true,
    enhancedTag: (draft.EnhancedTag ?? draft.enhanced_tag ?? draft.enhancedTag) === true,
    nodePrefix: String(draft.NodePrefix ?? draft.node_prefix ?? draft.nodePrefix ?? ''),
    suffix: String(draft.Suffix ?? draft.suffix ?? ''),
  };
}

/**
 * 从草稿里取块列表，双键兜底。
 *
 * 三态：字段缺失（undefined/null）→ 返回 undefined（未配，预览走默认七块）；
 * 显式 [] → 返回 []（显式空，预览走旧规则，绝不回填默认块）；
 * 非空数组 → 规范化后的块列表。
 */
export function resolveDraftBlocks(draft: GroupItem): EditorBlock[] | undefined {
  const raw = (draft.NameBlocks ?? draft.name_blocks ?? draft.nameBlocks) as
    | Array<EditorBlock | NameBlockKind>
    | null
    | undefined;
  if (raw === undefined || raw === null) return undefined;
  if (!Array.isArray(raw)) return undefined;
  const out: EditorBlock[] = [];
  for (const item of raw) {
    if (typeof item === 'string') {
      out.push({ type: item as NameBlockKind });
      continue;
    }
    if (item && typeof item === 'object' && typeof item.type === 'string') {
      out.push({ type: item.type as NameBlockKind, text: item.text });
    }
  }
  return out;
}

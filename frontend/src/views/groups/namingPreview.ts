import { GroupItem } from '../../api/client';
// 核心逻辑在纯 JS 文件里，这样断言脚本可以直接 import 真实代码，无需剥类型。
// 本文件只负责类型声明与「从抽屉草稿取值」这一层适配。
import {
  previewNodeNames as corePreviewNodeNames,
  previewNodeNamesForNodes as corePreviewNodeNamesForNodes,
  previewBranch as corePreviewBranch,
  sampleTags as coreSampleTags,
  previewNameFromBlocks as corePreviewNameFromBlocks,
  editorPreview as coreEditorPreview,
  resolveBlocks as coreResolveBlocks,
  legacyName as coreLegacyName,
  resolveSeparator as coreResolveSeparator,
  resolveIspMode as coreResolveIspMode,
  parseGlobalNaming as coreParseGlobalNaming,
  normalizeBlocksForEdit as coreNormalizeBlocksForEdit,
  insertBlocksByOrder as coreInsertBlocksByOrder,
  blocksWithCategory as coreBlocksWithCategory,
  quickAddBlockTypes as coreQuickAddBlockTypes,
  blockCategory as coreBlockCategory,
  filterBlocksBySwitches as coreFilterBlocksBySwitches,
  BLOCK_LABELS,
  BLOCK_TYPES,
  DEFAULT_NAME_BLOCKS,
  PLATFORM_VENDORS,
  PLATFORM_LABELS,
  platformBlockType,
  platformVendorOfBlock,
  countryTagSuffix,
  NameBlockShape,
  NameBlockType,
  PreviewSample,
  PreviewNodeShape,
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
export type { PreviewNodeShape };
export {
  BLOCK_LABELS, BLOCK_TYPES, DEFAULT_NAME_BLOCKS,
  PLATFORM_VENDORS, PLATFORM_LABELS, platformBlockType, platformVendorOfBlock, countryTagSuffix,
};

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
  /** 全局国家角标开关（config.yaml 顶层 enhanced-tag） */
  enhancedTag?: boolean;
  /** 全局最低速度门槛（KB/s，0 表示不过滤） */
  minSpeed?: number;
  /** 全局单组最大保留节点数（0 表示不限） */
  successLimit?: number;
  /** 全局默认是否测速（speed-test-url 非空） */
  checkSpeed?: boolean;
  /** 全局默认是否开启流媒体 AI 检测 */
  mediaCheck?: boolean;
  /** 全局默认是否开启 ISP 类型打标 */
  ispCheck?: boolean;
}

/** 解析全局 config.yaml 原文里的命名配置（无全局值时 nameBlocks 为 undefined，预览回默认块列表）。 */
export function parseGlobalNaming(yaml: string): NamingGlobalConfig {
  return coreParseGlobalNaming(yaml);
}

/** 命名分支标识。与 namingPreviewCore.d.ts 的 PreviewBranch 对齐。 */
export type PreviewBranch = 'blocks' | 'legacy' | 'raw';

/** 预览最终节点的名字。 */
export function previewNodeNames(input: PreviewInput): string[] {
  return corePreviewNodeNames(input);
}

/** 逐节点预览最终名字：节点覆盖 rawName/country/countryCodeTag/sample.speed/sample.ispTag。 */
export function previewNodeNamesForNodes(input: PreviewInput, nodes: PreviewNodeShape[]): string[] {
  return corePreviewNodeNamesForNodes(input, nodes);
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

/** 块列表规范化：接受字符串或对象，统一成类型数组。undefined 未配 → 默认块列表；[] 显式空 → 空（走旧规则）。 */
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

/** 把块列表归一为编辑器可见形态（默认块/旧聚合块展开为厂商块、旧角标块忽略）。 */
export function normalizeBlocksForEdit(blocks: unknown, platforms: string[] = []): EditorBlock[] {
  return coreNormalizeBlocksForEdit(blocks as any, platforms) as EditorBlock[];
}

/** 按默认顺序插入缺失块（不重排已有块；非 custom 同类型已存在则跳过）。 */
export function insertBlocksByOrder(base: EditorBlock[], additions: EditorBlock[]): EditorBlock[] {
  return coreInsertBlocksByOrder(base as any, additions as any) as EditorBlock[];
}

/** 块所属探测类别：speed / media / isp；无归属返回空串。 */
export function blockCategory(type: string): 'speed' | 'media' | 'isp' | '' {
  return coreBlockCategory(type) as 'speed' | 'media' | 'isp' | '';
}

/** 探测开关切换后的块列表：打开补块、关闭移除归属块（媒体类连同聚合块与全部厂商块）。 */
export function blocksWithCategory(
  base: EditorBlock[],
  category: 'speed' | 'media' | 'isp',
  on: boolean,
  platforms: string[] = [],
): EditorBlock[] {
  return coreBlocksWithCategory(base as any, category, on, platforms) as EditorBlock[];
}

/** 同级添加按钮的显示清单：国家/组名/序号/原名始终有，其余由探测开关决定。 */
export function quickAddBlockTypes(input: { checkSpeed?: boolean; mediaCheck?: boolean; ispCheck?: boolean }): NameBlockKind[] {
  return coreQuickAddBlockTypes(input) as NameBlockKind[];
}

/** 按探测开关过滤可见块：关闭的开关对应块不展示、不随其它编辑写回。 */
export function filterBlocksBySwitches(
  blocks: EditorBlock[],
  input: { checkSpeed?: boolean; mediaCheck?: boolean; ispCheck?: boolean },
): EditorBlock[] {
  return coreFilterBlocksBySwitches(blocks as any, input) as EditorBlock[];
}

/**
 * 解析编辑器实际展示的块列表：组级配置优先（含显式 []），未配则继承全局，
 * 全局也没有时用默认块；旧聚合 platform 块按 platforms 展开为厂商独立块。
 * 显式空 [] 原样返回 []（由预览核心走旧规则）。
 */
export function resolveEffectiveBlocks(
  draft: GroupItem,
  globalBlocks?: EditorBlock[],
  platforms: string[] = [],
): EditorBlock[] {
  const own = resolveDraftBlocks(draft);
  const raw = own !== undefined ? own : globalBlocks;
  return coreNormalizeBlocksForEdit(raw as any, platforms) as EditorBlock[];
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
  const ownBlocks = resolveDraftBlocks(draft);
  const rawBlocks = ownBlocks !== undefined ? ownBlocks : global.nameBlocks;
  const hasLegacyBadge = Array.isArray(rawBlocks) && rawBlocks.some((b) => b.type === 'countryTag');
  const explicitEnhanced = draft.EnhancedTag ?? draft.enhanced_tag ?? draft.enhancedTag;
  const inheritedEnhanced = explicitEnhanced !== undefined && explicitEnhanced !== null
    ? explicitEnhanced === true
    : global.enhancedTag === true;
  // 探测开关与后端 ResolveGroup 同口径：组级显式 true/false 优先，null/缺省继承全局。
  // 块列表已经按生效值过滤，预览若只读草稿原始值，会在「全局开启、组未配置」时
  // 块里有速度/平台/ISP 却不产对应标签——预览就开始说谎。
  const ownCheckSpeed = draft.CheckSpeed ?? draft.check_speed ?? draft.checkSpeed;
  const checkSpeed = ownCheckSpeed !== undefined && ownCheckSpeed !== null
    ? ownCheckSpeed === true
    : global.checkSpeed === true;
  const ownMediaCheck = draft.MediaCheck ?? draft.media_check ?? draft.mediaCheck;
  const mediaCheck = ownMediaCheck !== undefined && ownMediaCheck !== null
    ? ownMediaCheck === true
    : global.mediaCheck === true;
  const ownIspCheck = draft.ISPCheck ?? draft.isp_check ?? draft.ispCheck;
  const ispCheck = ownIspCheck !== undefined && ownIspCheck !== null
    ? ownIspCheck === true
    : global.ispCheck === true;
  return {
    groupName: String(draft.Name ?? draft.name ?? '').trim() || 'group',
    blocks,
    separator: coreResolveSeparator(ownSeparator, global.separator),
    ispMode: coreResolveIspMode(ownIspMode, global.ispMode),
    checkSpeed,
    mediaCheck,
    platforms,
    ispCheck,
    unifyName: (draft.UnifyName ?? draft.unify_name ?? draft.unifyName) === true,
    // 与后端 ResolveGroup 同口径：先组级覆盖全局，再由旧 countryTag 块强制置真。
    enhancedTag: hasLegacyBadge || inheritedEnhanced,
    nodePrefix: String(draft.NodePrefix ?? draft.node_prefix ?? draft.nodePrefix ?? ''),
    suffix: String(draft.Suffix ?? draft.suffix ?? ''),
  };
}

/**
 * 从草稿里取块列表，双键兜底。
 *
 * 三态：字段缺失（undefined/null）→ 返回 undefined（未配，预览走默认块列表）；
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

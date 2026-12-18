// namingPreviewCore.js 的类型声明。
//
// 这个 .d.ts 的存在原因：核心逻辑刻意写成纯 JS（让断言脚本能直接 import 真实代码，
// 无需剥类型或构建），而项目开启了 strict + allowJs=false，所以必须提供声明文件。

/** 节点名的块类型，与后端 config/group.go 对齐。 */
export type NameBlockType =
  | 'country'
  | 'countryTag'
  | 'groupName'
  | 'rawName'
  | 'speed'
  | 'platform'
  | 'isp'
  | 'index'
  | 'custom';

/** 一个块。custom 块额外带 text。 */
export interface NameBlockShape {
  type: NameBlockType;
  text?: string;
}

/** 示例探测数据。预览不知道真实结果，用这些值展示形态。 */
export interface PreviewSample {
  /** 示例速度（KB/s）。<100 显示 KB/s，>=100 显示 MB/s。 */
  speed?: number;
  /** 供 sampleTags 判 X 抑制的实际块前缀；缺省用 countryCodeTag/rawName。 */
  baseName?: string;
  /** 示例解锁情况。未提供的项按后端零值（未解锁）处理，不虚构标签；
   *  演示样例须显式给出 true 的项才产出标签。 */
  unlocked?: {
    openai?: boolean;
    openaiWeb?: boolean;
    copilot?: boolean;
    copilotAPI?: boolean;
    x?: boolean;
    netflix?: boolean;
    disney?: boolean;
    youtube?: string;
    gemini?: 'normal' | 'eu' | 'suspect' | 'blocked' | string;
    geminiRegion?: string;
    tiktok?: string;
    ipRisk?: string;
  };
  /** 示例 ISP 类型（机房/住宅/移动等）。 */
  ispTag?: string;
}

/** 预览输入：与 namingPreview.ts 的 PreviewInput 保持一致。 */
export interface PreviewInputShape {
  groupName: string;
  rawName: string;
  /** 两字母国家代码（如 "HK"），不是中文国家名——见实现文件的说明。 */
  country: string;
  /** 地区码角标（如 "HK¹"），后端位置 API 给出的原样值。 */
  countryCodeTag: string;
  /** 有序块列表。为空时回退默认顺序。 */
  /** 有序块列表。三态：undefined 未配 → 默认七块；[] 显式空 → 旧规则等价预览。 */
  blocks?: Array<NameBlockShape | NameBlockType>;
  /** 块之间的分隔符，默认 "|"。 */
  separator?: string | null;
  count?: number;

  /** 是否测速。开启且有速度时才追加速度标签。 */
  checkSpeed?: boolean;
  /** 是否开启流媒体检测。与 platforms 共同决定平台标签。 */
  mediaCheck?: boolean;
  /** 全局平台清单（openai/copilot/x/netflix/disney/youtube/gemini/iprisk/tiktok）。 */
  platforms?: string[];
  /** 是否开启出口 ISP 检测。 */
  ispCheck?: boolean;
  /** ISP 判定模式：auto/local/off；off 时不产 ISP 标签（local 与 auto 等价）。 */
  ispMode?: string;
  /** 示例探测数据，覆盖默认的示意值。 */
  sample?: PreviewSample;

  /** 旧规则四字段：显式空块走旧规则预览时由 namingFieldsFromDraft 补齐（r8frontui-6）。 */
  unifyName?: boolean;
  enhancedTag?: boolean;
  nodePrefix?: string;
  suffix?: string;
}

/** 命名分支标识。blocks = 块模式；legacy = 显式空块走旧规则；raw 保留兼容。 */
export type PreviewBranch = 'blocks' | 'legacy' | 'raw';

/** 旧四个命名开关（显式空块走旧规则时预览所需）。 */
export interface LegacyNameInput extends PreviewInputShape {
  unifyName?: boolean;
  enhancedTag?: boolean;
  nodePrefix?: string;
  suffix?: string;
}

/** sampleTags 的返回值。 */
export interface SampleTagsResult {
  /** 拼接好的标签列表（不含分隔符，调用方自行 join）。 */
  tags: string[];
  /** 每个标签是否来自探测结果（true）还是配置值（false）。 */
  fromProbe: boolean[];
}

/** 块类型常量表。 */
export const BLOCK_TYPES: Record<NameBlockType, NameBlockType>;

/** 块在编辑器里的显示名。 */
export const BLOCK_LABELS: Record<NameBlockType, string>;

/** 块分隔符三态解析：组级显式值（含空串）优先，null/undefined 继承全局，全空返回 undefined。 */
export function resolveSeparator(ownSeparator?: string | null, globalSeparator?: string | null): string | undefined;

/** ISP 模式解析：组级非空覆盖全局，两处为空默认 auto。 */
export function resolveIspMode(groupMode?: string | null, globalMode?: string | null): string;

/** 全局命名配置解析结果。 */
export interface GlobalNamingShape {
  /** undefined=未配（默认七块）；[]=显式回退旧规则；非空=块列表。 */
  nameBlocks?: NameBlockShape[];
  separator?: string;
  ispMode?: string;
}

/** 从 config.yaml 原文解析顶层 name-blocks / separator / isp-mode。 */
export function parseGlobalNaming(yaml: string): GlobalNamingShape;

/** 默认块顺序。 */
export const DEFAULT_NAME_BLOCKS: NameBlockType[];

/** 索引占位符。 */
export const INDEX_PLACEHOLDER: string;

/** 国家代码 → 国旗 emoji（非两字母输入返回海盗旗）。 */
export function countryCodeToFlag(code: string): string;

/** 国家代码 → 国旗 + 中文地区名。 */
export function countryDisplay(code: string): string;

/** 速度值（KB/s）→ 标签文本。 */
export function speedLabel(speed: number): string;

/** 生成示例标签，供界面展示与标注。 */
export function sampleTags(input: PreviewInputShape): SampleTagsResult;

/** 只算平台块产出的标签（不含速度与 ISP）。baseName 为拼平台块前的实际前缀，判 X 抑制。 */
export function platformTagsFor(input: PreviewInputShape, baseName?: string): string[];

/** 按块拼装预览名（showPlaceholders 控制是否显示 [方括号] 占位）。 */
export function previewNameFromBlocks(
  input: PreviewInputShape,
  n: number,
  showPlaceholders: boolean,
): string;

/** 编辑器显示形态的单节点预览。 */
export function editorPreview(input: PreviewInputShape, n?: number): string;

/** 预览最终节点的名字列表。 */
export function previewNodeNames(input: PreviewInputShape): string[];

/** 把块配置统一成类型字符串数组。 */
export function resolveBlocks(input: PreviewInputShape): NameBlockType[];

/** 判断当前走的是哪条分支。 */
export function previewBranch(input: PreviewInputShape): PreviewBranch;

/** 旧规则等价预览（显式空块列表时调用）。 */
export function legacyName(input: LegacyNameInput, n: number, showPlaceholders: boolean): string;

// namingPreviewCore.js 的类型声明。
//
// 这个 .d.ts 的存在原因：核心逻辑刻意写成纯 JS（让断言脚本能直接 import 真实代码，
// 无需剥类型或构建），而项目开启了 strict + allowJs=false，所以必须提供声明文件。

/** 示例探测数据。预览不知道真实结果，用这些值展示形态。 */
export interface PreviewSample {
  /** 示例速度（KB/s）。<100 显示 KB/s，>=100 显示 MB/s。 */
  speed?: number;
  /** 示例解锁情况。未提供的项按「已解锁」生成示例标签。 */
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
  unifyName: boolean;
  enhancedTag: boolean;
  nodePrefix: string;
  suffix: string;
  count?: number;

  /** 是否测速。开启且有速度时才追加速度标签。 */
  checkSpeed?: boolean;
  /** 是否开启流媒体检测。与 platforms 共同决定平台标签。 */
  mediaCheck?: boolean;
  /** 全局平台清单（openai/copilot/x/netflix/disney/youtube/gemini/iprisk/tiktok）。 */
  platforms?: string[];
  /** 是否开启出口 ISP 检测。 */
  ispCheck?: boolean;
  /** 示例探测数据，覆盖默认的示意值。 */
  sample?: PreviewSample;
}

/** 命名分支标识。 */
export type PreviewBranch = 'unify' | 'enhanced' | 'prefix' | 'raw';

/** sampleTags 的返回值。 */
export interface SampleTagsResult {
  /** 拼接好的标签列表（不含分隔符，调用方自行 join）。 */
  tags: string[];
  /** 每个标签是否来自探测结果（true）还是配置值（false）。 */
  fromProbe: boolean[];
}

/** 国家代码 → 国旗 emoji（非两字母输入返回海盗旗）。 */
export function countryCodeToFlag(code: string): string;

/** 生成第 n 个节点的基础名。 */
export function baseName(input: PreviewInputShape, n: number): string;

/** 判断当前走的是哪条命名分支。 */
export function previewBranch(input: PreviewInputShape): PreviewBranch;

/** 生成示例标签，供界面展示与标注。 */
export function sampleTags(input: PreviewInputShape): SampleTagsResult;

/** 预览最终节点的名字列表。 */
export function previewNodeNames(input: PreviewInputShape): string[];

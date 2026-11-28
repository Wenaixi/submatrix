// namingPreviewCore.js 的类型声明。
//
// 这个 .d.ts 的存在原因：核心逻辑刻意写成纯 JS（让断言脚本能直接 import 真实代码，
// 无需剥类型或构建），而项目开启了 strict + allowJs=false，所以必须提供声明文件。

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
}

/** 命名分支标识。 */
export type PreviewBranch = 'unify' | 'enhanced' | 'prefix' | 'raw';

/** 国家代码 → 国旗 emoji（非两字母输入返回海盗旗）。 */
export function countryCodeToFlag(code: string): string;

/** 生成第 n 个节点的基础名。 */
export function baseName(input: PreviewInputShape, n: number): string;

/** 判断当前走的是哪条命名分支。 */
export function previewBranch(input: PreviewInputShape): PreviewBranch;

/** 预览最终节点的名字列表。 */
export function previewNodeNames(input: PreviewInputShape): string[];

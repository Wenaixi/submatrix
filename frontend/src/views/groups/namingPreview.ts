import { GroupItem } from '../../api/client';
// 核心逻辑在纯 JS 文件里，这样断言脚本可以直接 import 真实代码，无需剥类型。
// 本文件只负责类型声明与「从抽屉草稿取值」这一层适配。
import {
  previewNodeNames as corePreviewNodeNames,
  previewBranch as corePreviewBranch,
  sampleTags as coreSampleTags,
  PreviewSample,
  SampleTagsResult,
} from './namingPreviewCore.js';

// 节点命名结果预览：照着后端 check/check.go 的 updateProxyName 链路复刻。
//
// 【改命名规则必须同步三处】
//   1. check/check.go 的 updateProxyName（后端真实实现，有反向注释指回本文件）
//   2. namingPreviewCore.js（真正的纯函数实现）
//   3. 本文件的类型声明（若字段有增减）
// 只改后端不改前端，预览会开始「说谎」——界面显示的名字与实际落盘不一致。
//
// 【覆盖范围】
// 基础名分支（unify / enhanced / prefix / raw）与标签拼接（速度 / 平台 / 后缀 / ISP）
// 全部复刻。标签部分依赖探测结果，预览用示例值展示形态，
// 界面必须明确标注哪些是示意值，不能假装知道用户的真实节点数据。

/** 预览用的示例节点，模拟一次检测结束时的输入。 */
export interface PreviewInput {
  /** 组英文标识（UnifyName 分支在没有 node-prefix 时用它做基础名） */
  groupName: string;
  /** 示例原始节点名（相当于 raw_name） */
  rawName: string;
  /** 两字母国家代码（如「HK」）。后端 res.Country 就是这个形态，不是中文名。 */
  country: string;
  /** 示例地区码标签（如「HK¹」），EnhancedTag 分支优先用它做角标 */
  countryCodeTag: string;
  unifyName: boolean;
  enhancedTag: boolean;
  nodePrefix: string;
  suffix: string;
  /** 预览展示几个节点，默认 3（够看出序号规则，又不占屏幕） */
  count?: number;

  // ── 影响标签的检测开关 ──
  /** 是否测速。开启且有速度时才追加速度标签。 */
  checkSpeed?: boolean;
  /** 是否开启流媒体检测。与 platforms 共同决定平台标签。 */
  mediaCheck?: boolean;
  /** 全局平台清单，来自 config.yaml 的 platforms 项。 */
  platforms?: string[];
  /** 是否开启出口 ISP 检测。 */
  ispCheck?: boolean;
  /** 示例探测数据，覆盖默认的示意值。 */
  sample?: PreviewSample;
}

/** 命名分支标识，供界面做说明文案。 */
export type PreviewBranch = 'unify' | 'enhanced' | 'prefix' | 'raw';

/** 预览最终节点的名字。 */
export function previewNodeNames(input: PreviewInput): string[] {
  return corePreviewNodeNames(input);
}

/** 判断当前草稿走的是哪条命名分支。 */
export function previewBranch(input: PreviewInput): PreviewBranch {
  return corePreviewBranch(input) as PreviewBranch;
}

/** 生成示例标签与来源标记，供界面分辨哪些是探测结果。 */
export function sampleTags(input: PreviewInput): SampleTagsResult {
  return coreSampleTags(input);
}

/** 从抽屉草稿里取出预览需要的全部字段（走双键兜底链）。 */
export function namingFieldsFromDraft(draft: GroupItem, platforms: string[] = []): Pick<
  PreviewInput,
  | 'groupName'
  | 'unifyName'
  | 'enhancedTag'
  | 'nodePrefix'
  | 'suffix'
  | 'checkSpeed'
  | 'mediaCheck'
  | 'platforms'
  | 'ispCheck'
> {
  return {
    groupName: String(draft.Name ?? draft.name ?? '').trim() || 'group',
    unifyName: (draft.UnifyName ?? draft.unify_name ?? draft.unifyName) === true,
    enhancedTag: (draft.EnhancedTag ?? draft.enhanced_tag ?? draft.enhancedTag) === true,
    nodePrefix: String(draft.NodePrefix ?? draft.node_prefix ?? draft.nodePrefix ?? ''),
    suffix: String(draft.Suffix ?? draft.suffix ?? ''),
    // 质检开关：这三项决定标签是否出现，是本次新增的覆盖范围
    checkSpeed: (draft.CheckSpeed ?? draft.check_speed ?? draft.checkSpeed) === true,
    mediaCheck: (draft.MediaCheck ?? draft.media_check ?? draft.mediaCheck) === true,
    platforms,
    ispCheck: (draft.ISPCheck ?? draft.isp_check ?? draft.ispCheck) === true,
  };
}

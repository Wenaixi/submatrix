import { GroupItem } from '../../api/client';
// 核心逻辑在纯 JS 文件里，这样断言脚本可以直接 import 真实代码，无需剥类型。
// 本文件只负责类型声明与「从抽屉草稿取值」这一层适配。
import {
  previewNodeNames as corePreviewNodeNames,
  previewBranch as corePreviewBranch,
} from './namingPreviewCore.js';

// 节点命名结果预览：照着后端 check/check.go 的 updateProxyName 链路复刻。
//
// 【改命名规则必须同步三处】
//   1. check/check.go 的 updateProxyName（后端真实实现，有反向注释指回本文件）
//   2. namingPreviewCore.js（真正的纯函数实现）
//   3. 本文件的类型声明（若字段有增减）
// 只改后端不改前端，预览会开始「说谎」——界面显示的名字与实际落盘不一致。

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

/** 从抽屉草稿里取出预览需要的命名字段（走双键兜底链）。 */
export function namingFieldsFromDraft(draft: GroupItem): Pick<
  PreviewInput, 'groupName' | 'unifyName' | 'enhancedTag' | 'nodePrefix' | 'suffix'
> {
  return {
    groupName: String(draft.Name ?? draft.name ?? '').trim() || 'group',
    unifyName: (draft.UnifyName ?? draft.unify_name ?? draft.unifyName) === true,
    enhancedTag: (draft.EnhancedTag ?? draft.enhanced_tag ?? draft.enhancedTag) === true,
    nodePrefix: String(draft.NodePrefix ?? draft.node_prefix ?? draft.nodePrefix ?? ''),
    suffix: String(draft.Suffix ?? draft.suffix ?? ''),
  };
}

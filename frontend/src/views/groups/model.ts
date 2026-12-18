import { GroupItem } from '../../api/client';

// 双键映射：后端 JSON tag 为下划线风格，Pascal 键会被 ShouldBindJSON 丢弃。
// 写入必须同时覆盖三种键，读取走 ?? 兜底链。
// 每项：[规范 snake_case 键, Pascal 键, camel 键]
const DUAL_KEYS: Array<[keyof GroupItem, keyof GroupItem, keyof GroupItem]> = [
  ['name', 'Name', 'name'],
  ['remark', 'Remark', 'remark'],
  ['enabled', 'Enabled', 'enabled'],
  ['check_alive', 'CheckAlive', 'checkAlive'],
  ['check_speed', 'CheckSpeed', 'checkSpeed'],
  ['min_speed', 'MinSpeed', 'minSpeed'],
  ['media_check', 'MediaCheck', 'mediaCheck'],
  ['drop_on_fail', 'DropOnFail', 'dropOnFail'],
  ['overwrite_url', 'OverwriteURL', 'overwriteUrl'],
  ['timeout', 'Timeout', 'timeout'],
  ['urls', 'URLs', 'urls'],
  ['local_content', 'LocalContent', 'localContent'],
  ['proxy', 'Proxy', 'proxy'],
  ['fetch_proxy', 'FetchProxy', 'fetchProxy'],
  ['filter_protocols', 'FilterProtocols', 'filterProtocols'],
  ['rule_preset', 'RulePreset', 'rulePreset'],
  ['rule_overrides', 'RuleOverrides', 'ruleOverrides'],
  ['success_limit', 'SuccessLimit', 'successLimit'],
  ['download_mb', 'DownloadMB', 'downloadMB'],
  ['download_timeout', 'DownloadTimeout', 'downloadTimeout'],
  ['media_check_timeout', 'MediaCheckTimeout', 'mediaCheckTimeout'],
  ['enhanced_tag', 'EnhancedTag', 'enhancedTag'],
  ['node_prefix', 'NodePrefix', 'nodePrefix'],
  ['suffix', 'Suffix', 'suffix'],
  ['unify_name', 'UnifyName', 'unifyName'],
  ['isp_check', 'ISPCheck', 'ispCheck'],
  ['isp_mode', 'ISPMode', 'ispMode'],
  ['use_history_result', 'UseHistoryResult', 'useHistoryResult'],
  ['name_blocks', 'NameBlocks', 'nameBlocks'],
  ['separator', 'Separator', 'separator'],
  ['priority', 'Priority', 'priority'],
];

// 映射表按「任意别名 -> 该字段的全部别名」建立索引，调用方传 snake、Pascal 还是 camel
// 都能定位到同一组键，避免只承认规范键导致 Pascal 调用在运行时抛错。
const ALIAS_MAP: Record<string, Array<keyof GroupItem>> = {};
for (const [snake, pascal, camel] of DUAL_KEYS) {
  const list = [snake, pascal, camel].filter((k, i, a) => i === 0 || a.indexOf(k) === i);
  for (const alias of list) {
    ALIAS_MAP[alias as string] = list;
  }
}

export function patchGroup(list: GroupItem[], idx: number, patch: Partial<GroupItem>): GroupItem[] {
  const next = [...list];
  const target: any = { ...next[idx] };
  for (const [key, value] of Object.entries(patch)) {
    const aliases = ALIAS_MAP[key];
    if (!aliases) {
      throw new Error(`patchGroup: 字段 ${key} 未在双键映射表登记，无法写入`);
    }
    for (const alias of aliases) {
      target[alias] = value;
    }
  }
  next[idx] = target as GroupItem;
  return next;
}

// 接收 undefined/null 是刻意的：面板下标在列表被整体替换后可能越界，
// 这时手里只有 undefined，直接读 .Name 会抛 TypeError 让整页白屏。
export function getGroupName(g: GroupItem | undefined | null): string {
  return g?.Name ?? g?.name ?? '';
}

export function isGroupEnabled(g: GroupItem): boolean {
  return (g.Enabled ?? g.enabled) !== false;
}

export function getGroupUrls(g: GroupItem): string[] {
  const urls = g.URLs ?? g.urls ?? [];
  return Array.isArray(urls) ? urls : [];
}

export function getLocalContent(g: GroupItem): string {
  return g.LocalContent ?? g.local_content ?? g.localContent ?? '';
}

export function hasLocalContent(g: GroupItem): boolean {
  return getLocalContent(g).trim() !== '';
}

export function getCheckAlive(g: GroupItem): boolean {
  return (g.CheckAlive ?? g.check_alive ?? g.checkAlive) !== false;
}

export function getPriority(g: GroupItem): number {
  return g.Priority ?? g.priority ?? 0;
}

/** 规则预设读取：三键兜底，缺失或空串回退 acl4ssr（与后端 DefaultRulePreset 一致，r8frontui-7）。 */
export function getRulePreset(g: GroupItem): string {
  const raw = g.RulePreset ?? g.rule_preset ?? g.rulePreset ?? '';
  const t = raw.trim();
  return t || 'acl4ssr';
}

// 摘要徽章：由若干布尔与枚举推导，不含副作用。
export function describeGroup(g: GroupItem): string[] {
  const out: string[] = [];
  const alive = getCheckAlive(g);
  out.push(alive ? '测活' : '免检');
  if (alive && (g.CheckSpeed ?? g.check_speed ?? g.checkSpeed) === true) out.push('测速');
  if ((g.MediaCheck ?? g.media_check ?? g.mediaCheck) === true) out.push('流媒体');
  if ((g.ISPCheck ?? g.isp_check ?? g.ispCheck) === true) out.push('ISP');
  if ((g.UnifyName ?? g.unify_name ?? g.unifyName) === true) out.push('统一命名');
  if ((g.EnhancedTag ?? g.enhanced_tag ?? g.enhancedTag) === true) out.push('角标');
  if ((g.DropOnFail ?? g.drop_on_fail ?? g.dropOnFail) !== false) out.push('丢失败');
  const preset = getRulePreset(g);
  out.push(
    preset === 'mrs' ? 'MRS' :
    preset === 'sukka' ? 'SukkA' :
    preset === 'minimal' ? '极简' :
    preset === 'acl4ssr' ? 'ACL4SSR' :
    preset === 'pro_lite' ? 'PRO-Lite' :
    preset === 'direct_pure' ? '纯节点' :
    preset === 'custom' ? '自定义模板' :
    preset === 'pro_full' ? 'PRO全量' : preset
  );
  return out;
}

const NAME_PATTERN = /^[A-Za-z0-9_-]+$/;

export function validateGroupName(name: string, list: GroupItem[], selfIdx: number): string | null {
  const trimmed = name.trim();
  if (!trimmed) return '组名不能为空';
  if (!NAME_PATTERN.test(trimmed)) return '组名只允许字母、数字、下划线和连字符';
  for (let i = 0; i < list.length; i++) {
    if (i === selfIdx) continue;
    if (getGroupName(list[i]) === trimmed) return '组名不能重复';
  }
  return null;
}

export function newGroupTemplate(name: string): GroupItem {
  const remark = '新分组 ' + name.replace('group-', '');
  // r8frontviews-10：补齐全部 31 字段三键。取值口径：
  //   - 本地生效默认（ResolveGroup）：CheckAlive=true, DropOnFail=true,
  //     Timeout=8000(GroupDefaultTimeout), DownloadTimeout=10, MediaCheckTimeout=10,
  //     DownloadMB=0(GroupDefaultDownloadMB), UseHistoryResult=true。
  //   - 全局继承类（ResolveGroup 取 global，OriginDefaultConfig 零值即默认）：
  //     CheckSpeed/MediaCheck/EnhancedTag/UnifyName/ISPCheck=false,
  //     MinSpeed/SuccessLimit=null(继承全局), ISPMode=null,
  //     NodePrefix/Suffix='' (全局默认空), Separator=null (继承全局，避免被当成显式空分隔符),
  //     NameBlocks=undefined(继承全局, null 与 undefined 在保存 JSON 里
  //     同样省略/变 null, 后端 nil 继承——不写默认七块免得把全局块压死)。
  //   其余字符串/列表按后端零值默认显式写满，避免保存后组级字段缺键回落不一致。
  // 注：RulePreset 取 'pro_full' 与既有行为一致（ResolveGroup 空值回落 acl4ssr，
  // 此处显式 pro_full 是产品默认选择，不是后端默认）。
  return {
    Name: name, name,
    Remark: remark, remark,
    Enabled: true, enabled: true,
    CheckAlive: true, check_alive: true, checkAlive: true,
    CheckSpeed: false, check_speed: false, checkSpeed: false,
    MinSpeed: null, min_speed: null, minSpeed: undefined,
    MediaCheck: false, media_check: false, mediaCheck: false,
    EnhancedTag: false, enhanced_tag: false, enhancedTag: false,
    NodePrefix: '', node_prefix: '', nodePrefix: '',
    Suffix: '', suffix: '',
    UnifyName: false, unify_name: false, unifyName: false,
    ISPCheck: false, isp_check: false, ispCheck: false,
    ISPMode: null, isp_mode: null, ispMode: null,
    DropOnFail: true, drop_on_fail: true, dropOnFail: true,
    OverwriteURL: '', overwrite_url: '', overwriteUrl: '',
    // 测活超时默认值必须与后端 config.GroupDefaultTimeout 一致（8000ms）。
    Timeout: 8000, timeout: 8000,
    DownloadTimeout: 10, download_timeout: 10, downloadTimeout: 10,
    MediaCheckTimeout: 10, media_check_timeout: 10, mediaCheckTimeout: 10,
    URLs: [], urls: [],
    LocalContent: '', local_content: '', localContent: '',
    Proxy: '', proxy: '',
    // FetchProxy 后端是 *string 三态：新组用 undefined 表示未触碰，避免空串被当成显式直连。
    FetchProxy: undefined, fetch_proxy: undefined, fetchProxy: undefined,
    FilterProtocols: ['http'], filter_protocols: ['http'], filterProtocols: ['http'],
    RulePreset: 'pro_full', rule_preset: 'pro_full', rulePreset: 'pro_full',
    RuleOverrides: null, rule_overrides: null, ruleOverrides: null,
    SuccessLimit: null, success_limit: null, successLimit: undefined,
    DownloadMB: 0, download_mb: 0, downloadMB: 0,
    UseHistoryResult: true, use_history_result: true, useHistoryResult: true,
    Priority: 0, priority: 0,
    // NameBlocks 故意留空：undefined 表示继承全局块列表（后端 nil 语义）。
    NameBlocks: undefined, name_blocks: undefined, nameBlocks: undefined,
    // null 表示继承全局（后端 *string nil 语义）；显式空串 '' 才是组级「不使用分隔符」。
    Separator: null, separator: null,
  };
}

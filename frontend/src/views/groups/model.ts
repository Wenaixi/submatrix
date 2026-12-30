// GroupItem 只作类型使用：写成 import type 后本模块无运行时依赖，
// 断言脚本（check-front-views-p3.mjs）可直接 import 真实实现。
import type { GroupItem } from '../../api/client';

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

/**
 * 从 config.yaml 原文解析顶层 platforms 列表。
 *
 * 三态返回值（调用方不可只看长度）：
 * - null：键缺失、空块/只有注释、null 标量（`~`/`null`）或无法解析
 *   → 回退后端默认清单（goccy 反序列化 null 时保留默认值，后端仍是四平台）；
 * - []：显式空列表（`platforms: []`）→ 后端此时零平台，不得回退默认；
 * - 非空：解析出的平台名。
 *
 * 手写行解析而非引入 YAML 库：只需要读一个已知形态的字符串列表，
 * 引库会让前端包体多出几十 KB，收益不成比例。
 */
export function parsePlatforms(yaml: string): string[] | null {
  const lines = yaml.split('\n');
  const clean = (raw: string) => raw.split('#')[0].trim().replace(/^['"]|['"]$/g, '');
  let found = false;
  let inBlock = false;
  const out: string[] = [];
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].replace(/\r$/, '');
    const trimmed = line.trim();
    if (!inBlock) {
      const key = line.match(/^platforms\s*:\s*(.*)$/);
      if (!key) continue;
      found = true;
      inBlock = true;
      const inline = key[1].replace(/#.*$/, '').trim();
      if (inline === '[]') return [];
      if (inline.startsWith('[')) {
        // 多行 flow 序列：`platforms: [` 的内容在后续行里，只按本行 slice 会得到空串，
        // 再被当成「显式空列表」把后端默认平台压成零平台。拼到 `]` 出现为止再解析。
        let buf = inline;
        while (!buf.includes(']') && i + 1 < lines.length) {
          buf += ' ' + lines[++i].replace(/\r$/, '').replace(/#.*$/, '').trim();
        }
        const end = buf.lastIndexOf(']');
        return buf.slice(1, end > 0 ? end : undefined).split(',').map(clean).filter(Boolean);
      }
      // YAML 的 null 标量与空块同义：goccy 反序列化 null 时保留字段旧值，
      // 后端仍用默认四平台，前端必须同样返回 null 走继承，而不是当成 '~' 字符串。
      if (inline === '~' || inline.toLowerCase() === 'null') return null;
      if (inline) {
        const v = clean(inline);
        return v ? [v] : null;
      }
      continue;
    }
    // 块内空行与注释行不是列表结束：注释夹在中间时 youtube/x 曾被整段丢掉。
    if (trimmed === '' || trimmed.startsWith('#')) continue;
    // 序列项不要求缩进：goccy 落盘的列表与顶层键同缩进。
    const item = trimmed.match(/^-\s+(.+)$/);
    if (item) {
      const v = clean(item[1]);
      if (v) out.push(v);
      continue;
    }
    // 非序列项即下一个顶层键，块结束。
    break;
  }
  // 空块不是显式空列表：只有真的解析出元素才算覆盖，否则继承默认。
  return found && out.length > 0 ? out : null;
}

export function getCheckAlive(g: GroupItem): boolean {
  return (g.CheckAlive ?? g.check_alive ?? g.checkAlive) !== false;
}

export function getPriority(g: GroupItem): number {
  return g.Priority ?? g.priority ?? 0;
}

/**
 * 行内开关失败回滚前的身份判定。
 *
 * 序号是请求发起时记在「当时的组名」下的；组在途中改名后，回滚目标是
 * resolveLiveName(旧名)。若目标名下已有更新的在途请求（cur 存在且不等于本请求），
 * 这笔旧请求的失败必须让位，否则会把新请求已落地的开关改回去。
 * 目标名下没有记录（改名后还没人切换过）时仍应回滚。
 */
export function shouldRollback(seqMap: Map<string, number>, liveName: string, seq: number): boolean {
  const cur = seqMap.get(liveName);
  return cur === undefined || cur === seq;
}

/**
 * 行内开关失败时应回滚到的值：以服务端最后一次确认为准。
 *
 * 不能用 !checked 猜：连点 f/t/f 且首笔成功、后两笔失败时，磁盘停在首笔
 * 成功后的 false，而 !checked 会把开关写回 true，UI 与磁盘就此相反。
 * 没有确认值时退回 !checked（与旧行为一致，仅作兜底）。
 */
export function rollbackEnabled(ack: boolean | undefined, checked: boolean): boolean {
  return ack === undefined ? !checked : ack;
}

/**
 * 批量启停的最终集合：全部组统一成目标值，并重建 ack 基线。
 *
 * 调用方必须先在 savingRef 锁内排空在途 toggle 再调用：在途请求的 finally
 * 会按旧 ack 重写 UI，批量结果若先落地就会被静默反转。
 * ack 不能只清空：它是失败回滚的基线，排空后重建为目标值，
 * 后续单组切换失败才有确定的回滚目标。
 */
export function planBatchEnabled(list: GroupItem[], enabled: boolean): {
  groups: GroupItem[];
  ack: Map<string, boolean>;
} {
  const groups = list.map((g) => patchGroup([g], 0, { enabled })[0]);
  const ack = new Map<string, boolean>();
  for (const g of groups) {
    const name = getGroupName(g);
    if (name) ack.set(name, enabled);
  }
  return { groups, ack };
}

/**
 * 判断一条新改名是否与已记录的改名链共享节点。
 *
 * 链以「起点 → 终点」存储，正常延伸（终点等于旧名）会合并成一条。
 * 但若目标名已是另一条链的起点或终点，两条链就会共用同一个组名：
 * 保存时前端按「旧名必须已消失」过滤会丢掉一条，后端 MigrateGroupName
 * 又会把两份默认分享迁到同一组。返回 true 表示冲突，调用方应提示先保存。
 *
 * 例外：A→B 之后改回 B→A 是整条撤销，不构成共享。
 */
export function renameChainConflict(chains: Map<string, string>, oldName: string, newName: string): boolean {
  const oldN = oldName.trim();
  const newN = newName.trim();
  if (!oldN || !newN || oldN === newN) return false;
  let extendStart = '';
  for (const [start, end] of chains) {
    if (end === oldN) { extendStart = start; break; }
  }
  if (!extendStart) {
    // 起点已被另一条链占用：再记一条会覆盖旧链的迁移记录。
    if (chains.has(oldN)) return true;
  } else if (newN === extendStart) {
    return false;
  }
  // 目标名已是任何链的起点或终点：两条链共用节点。
  if (chains.has(newN)) return true;
  for (const end of chains.values()) {
    if (end === newN) return true;
  }
  return false;
}

/**
 * 规则预设读取：三键兜底，缺失或空串回退 mrs。
 *
 * 回退值必须与后端 config.DefaultRulePreset 一致。2026-12-27 起后端已从
 * acl4ssr 改为 mrs（config/group.go 的 DefaultRulePreset = RulePresetMRS），
 * 而这里曾停留 acl4ssr —— 后果是「没配预设的组」摘要徽章显示 ACL4SSR、
 * 实际跑的却是 mrs，用户看到的与真正生效的分叉。注释当时还写着
 * 「与后端 DefaultRulePreset 一致」，属于注释描述了一个正确意图、值没跟上。
 *
 * 两者的一致性由 check-front-fixes.mjs 的 r2-F8-F10 断言锁死：
 * 改任何一边而不同步，该断言立刻报红。
 */
export function getRulePreset(g: GroupItem): string {
  const raw = g.RulePreset ?? g.rule_preset ?? g.rulePreset ?? '';
  // 后端按 trim + ToLower 归一（config/group.go），前端只 trim 会让「MRS」
  // 这类写法在摘要徽章里显示成原样、与真正生效的预设判断分叉。
  const t = raw.trim().toLowerCase();
  return t || 'mrs';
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

// Windows 保留设备名（不区分大小写）。
// 权威清单在 app/server.go 的 windowsReservedNames：后端负责拒绝，前端只做提前提示，
// 避免用户填完必然 400 的组名。Go 与 TS 无法共用常量，两处必须一同维护；
// 清单一致性由 check-front-views-p3.mjs 的 FV-VALIDATE-PARITY-reserved 断言。
const WINDOWS_RESERVED_NAMES = new Set([
  'CON', 'PRN', 'AUX', 'NUL',
  'COM1', 'COM2', 'COM3', 'COM4', 'COM5', 'COM6', 'COM7', 'COM8', 'COM9',
  'LPT1', 'LPT2', 'LPT3', 'LPT4', 'LPT5', 'LPT6', 'LPT7', 'LPT8', 'LPT9',
]);

export function validateGroupName(name: string, list: GroupItem[], selfIdx: number): string | null {
  const trimmed = name.trim();
  if (!trimmed) return '组名不能为空';
  if (!NAME_PATTERN.test(trimmed)) return '组名只允许字母、数字、下划线和连字符';
  if (WINDOWS_RESERVED_NAMES.has(trimmed.toUpperCase())) return '组名不能使用 Windows 保留设备名';
  // 判重与后端一致：大小写不敏感（output/groups 在 Windows 上不分大小写）。
  const lower = trimmed.toLowerCase();
  for (let i = 0; i < list.length; i++) {
    if (i === selfIdx) continue;
    if (getGroupName(list[i]).trim().toLowerCase() === lower) return '组名不能重复（大小写不敏感）';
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
  //     MinSpeed=0(默认不过滤，自动填具体值), SuccessLimit=null(继承全局), ISPMode=null,
  //     NodePrefix/Suffix='' (全局默认空), Separator=null (继承全局，避免被当成显式空分隔符),
  //     NameBlocks=undefined(继承全局, null 与 undefined 在保存 JSON 里
  //     同样省略/变 null, 后端 nil 继承——不写默认块列表免得把全局块压死)。
  //   其余字符串/列表按后端零值默认显式写满，避免保存后组级字段缺键回落不一致。
  // 注：新建组显式写 RulePreset='pro_full'（产品默认选择，让新组开箱即有完整规则），
  // 与后端 DefaultRulePreset（现为 mrs）不是同一件事——后者是「配置里没这个键时」
  // 的回落，前者是「新建组时主动写入」的值。两者不必相等，但 getRulePreset 的
  // 空值回落值必须与后端一致（见该函数注释）。
  return {
    Name: name, name,
    Remark: remark, remark,
    Enabled: true, enabled: true,
    CheckAlive: true, check_alive: true, checkAlive: true,
    CheckSpeed: false, check_speed: false, checkSpeed: false,
    MinSpeed: 0, min_speed: 0, minSpeed: 0,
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

import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { X } from 'lucide-react';
import { GroupItem, GroupStat, ProbeSourceResult, previewGroup } from '../../api/client';
import { Switch } from '../../components/Switch';
import { InfoTooltip } from '../../components/InfoTooltip';
import { useToast } from '../../components/Toast';
import { useConfirm } from '../../components/ConfirmDialog';
import { GroupSourceList } from './SourceBlocks';
import { useSheetSwipe } from '../../hooks/useSheetSwipe';
import { closeDialog, openDialog, supportsClosedBy } from '../../lib/dialog';
import {
  getGroupName, getGroupUrls, getLocalContent, hasLocalContent, validateGroupName, patchGroup, getRulePreset,
} from './model';
import { validateGroupUrlList } from './sourceUtils';
import { explainGroupStat } from './statExplain';
import {
  previewNodeNames, namingFieldsFromDraft, sampleTags,
  editorPreview, resolveEffectiveBlocks, resolveDraftBlocks, BLOCK_LABELS,
  PLATFORM_LABELS, platformVendorOfBlock,
  insertBlocksByOrder, blocksWithCategory, quickAddBlockTypes, filterBlocksBySwitches,
  EditorBlock, NameBlockKind, PreviewSample,
} from './namingPreview';
import {
  NUM_FIELD_PATCH, numTextsFromDraft, resolveNumCommit, syncMinSpeedGlobal,
  DEFAULT_DOWNLOAD_TIMEOUT_SEC, DEFAULT_MEDIA_TIMEOUT_SEC, DEFAULT_DOWNLOAD_MB,
  DEFAULT_MIN_SPEED, DEFAULT_SUCCESS_LIMIT,
} from './numFields';
import type { NumKey, NumTexts } from './numFields';

interface GroupDetailDrawerProps {
  open: boolean;
  groups: GroupItem[];
  selfIdx: number;
  /** 本次打开的组名（父组件 GroupsView 的 openName.detail）；用它判初始化而非下标 */
  openName?: string;
  onClose: () => void;
  /** 返回父级是否接受：false 表示抽屉必须保持打开且草稿不得复位（如改名链冲突） */
  onApply: (next: GroupItem) => boolean;
  onDelete: () => void;
  /** 抽屉草稿 dirty 上报父级（并进 App 的 loadData 覆盖门） */
  onDirtyChange?: (dirty: boolean) => void;
  /** 全局平台清单（config.yaml 的 platforms），供命名预览生成平台标签 */
  platforms?: string[];
  /** 演示用示例探测数据（sample.unlocked 须显式给出已解锁项）；未传时预览不虚构平台标签 */
  sample?: PreviewSample;
  /** 全局 name-blocks（config.yaml 顶层）；组未配置块时继承 */
  globalNameBlocks?: EditorBlock[];
  /** 全局 separator（config.yaml 顶层）；组未配置分隔符时继承 */
  globalSeparator?: string;
  /** 全局 isp-mode（config.yaml 顶层）；组留空时继承 */
  globalIspMode?: string;
  /** 全局 enhanced-tag（config.yaml 顶层）；组留空时继承 */
  globalEnhancedTag?: boolean;
  /** 全局 min-speed（config.yaml 顶层）；组留空时作为默认显示值 */
  globalMinSpeed?: number;
  /** 全局 success-limit（config.yaml 顶层）；组留空时作为默认显示值 */
  globalSuccessLimit?: number;
  /** 当前打开组最近一轮的节点统计（汇总 + 每条订阅链接对照） */
  groupStats?: GroupStat;
  /** 全局默认测速开关（顶层 speed-test-url 非空）；组值留空时继承 */
  globalCheckSpeed?: boolean;
  /** 全局默认流媒体 AI 检测开关；组值留空时继承 */
  globalMediaCheck?: boolean;
  /** 全局默认 ISP 类型打标开关；组值留空时继承 */
  globalIspCheck?: boolean;
}

const LABEL: React.CSSProperties = {
  fontSize: '11px', color: 'var(--text-secondary)', display: 'flex', alignItems: 'center', gap: '6px',
};

// 在子树里找首个真实可聚焦控件并给它写 id/aria；找不到返回 found=false。
function assocFirstControl(children: React.ReactNode, id: string, describedBy: string | undefined, error: string | null | undefined): { node: React.ReactNode; found: boolean } {
  let found = false;
  const walk = (node: any): any => {
    if (found || !React.isValidElement(node)) return node;
    const el = node as React.ReactElement<any>;
    const t = el.type as any;
    if (typeof t === 'string' && (t === 'input' || t === 'textarea' || t === 'select')) {
      found = true;
      return React.cloneElement(el, { id, 'aria-describedby': describedBy, 'aria-invalid': error ? true : undefined });
    }
    const kids = el.props?.children;
    if (kids === undefined) return node;
    const newKids = React.Children.map(kids, (c) => walk(c));
    return React.cloneElement(el, {}, newKids);
  };
  const node = walk(children);
  return { node, found };
}

// 分区目录：抽屉左侧的锚点导航，点击滚动到对应区块。
const SECTIONS = [
  { id: 'basic', label: '基本' },
  { id: 'probe', label: '探测与质检' },
  { id: 'naming', label: '命名与打标' },
  { id: 'rules', label: '分流模板' },
  { id: 'sources', label: '订阅源与代理' },
  { id: 'danger', label: '危险区' },
];

// 分区：标题行携带可选的开项计数，内容按两列网格排布（窄屏由 CSS 媒体查询退化为单列）。
function Section({ id, title, count, danger, children }: {
  id: string; title: string; count?: number; danger?: boolean; children: React.ReactNode;
}) {
  return (
    <div id={`sec-${id}`} style={{ borderTop: '1px solid var(--border)', padding: '16px 20px' }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: '8px', marginBottom: '12px' }}>
        {/* 分区标题必须是真正的标题元素：读屏用户靠标题列表在六个分区之间跳转，
            一排加粗 div 只能让他们从头线性遍历到目标控件。 */}
        <h3 style={{ fontSize: '12px', fontWeight: 600, color: danger ? 'var(--danger, #dc2626)' : 'var(--text-primary)' }}>
          {title}
        </h3>
        {count !== undefined && count > 0 && (
          <span style={{
            fontSize: '10px', padding: '1px 6px', border: '1px solid var(--border)',
            color: 'var(--text-secondary)', background: 'var(--surface-1)',
          }}>
            {count} 项开启
          </span>
        )}
      </div>
      <div className="group-drawer-grid">{children}</div>
    </div>
  );
}

// 垂直字段单元：标签在上、控件在下。
// 自动为子控件生成 id 并把 <label> 通过 for/id 关联，同时把错误信息挂到 aria-describedby。
function Field({ label, tip, full, error, errorId, children }: {
  label?: string; tip?: React.ReactNode; full?: boolean;
  error?: string | null; errorId?: string; children: React.ReactNode;
}) {
  const id = React.useId();
  const describedBy = error && errorId ? errorId : undefined;
  // cloneElement 只对单一真实控件有效；对 fragment/div 子元素注入 id 会让
  // label htmlFor 指向非控件、关联失效。改为在子树找首个真实控件再关联；
  // 子树里没有控件（纯按钮组）时 label 退回普通 span，不再伪造 htmlFor。
  const { node: child, found } = assocFirstControl(children, id, describedBy, error);

  return (
    <div className={full ? 'span-full' : undefined} style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
      {label && (found
        ? <label htmlFor={id} style={LABEL}>{label}{tip}</label>
        : <span style={LABEL}>{label}{tip}</span>)}
      {child}
      {error && errorId && (
        <div id={errorId} style={{ fontSize: '11px', color: 'var(--danger, #dc2626)' }}>{error}</div>
      )}
    </div>
  );
}

// 开关单元：标签左、开关右，单格内紧凑并排。
// 标签是普通文本而非 <label>，因此必须把名称显式传给 Switch 的 aria-label，
// 否则读屏软件只会念出一个没有名字的复选框。
function SwitchField({ label, tip, checked, onChange }: {
  label: string; tip?: React.ReactNode; checked: boolean; onChange: (v: boolean) => void;
}) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '10px' }}>
      <span style={LABEL}>{label}{tip}</span>
      <Switch checked={checked} ariaLabel={label} onChange={onChange} />
    </div>
  );
}

const RULE_PRESETS = [
  // 三套「骨架 + 规则包」预设都由本项目自组装：共用 Mihomo-Base 骨架，
  // 只替换 rule-providers 与 rules 两段，因此产物不含 proxy-providers 直链、
  // 没有内嵌凭据，体积也只有旧模板的约 1/5。三套都含 AI 专项（AI Studio、
  // Gemini、反重力）并把 GitHub / Steam 独立成品牌组。
  { id: 'mrs', name: '官方 MRS（默认推荐，加载最快）' },
  { id: 'sukka', name: 'SukkA 高质量规则' },
  { id: 'minimal', name: '极简（零外部依赖）' },
  // 旧模板保留可选（文件未删除）。注意 acl4ssr 的把 GoogleCN 直连排在 AI
  // 规则之前，AI Studio 的 gstatic 资源会被提前直连，页面可能加载不全；
  // 它还把 GitHub / Steam 混进中文合并组。非特殊需要不建议新部署使用。
  { id: 'pro_full', name: '完整规则（旧 126 模板）' },
  { id: 'pro_lite', name: '精简规则（旧 Lite）' },
  { id: 'acl4ssr', name: 'ACL4SSR 经典（AI Studio 可能加载不全）' },
  { id: 'direct_pure', name: '纯节点直通' },
  { id: 'custom', name: '自定义外部直链' },
];

export const GroupDetailDrawer: React.FC<GroupDetailDrawerProps> = ({ open, groups, selfIdx, openName: openNameProp, onClose, onApply, onDelete, onDirtyChange, platforms = [], sample, globalNameBlocks, globalSeparator, globalIspMode, globalEnhancedTag, globalMinSpeed, globalSuccessLimit, groupStats, globalCheckSpeed, globalMediaCheck, globalIspCheck }) => {
  const { showToast } = useToast();
  const confirm = useConfirm();
  const [draft, setDraft] = useState<GroupItem>({ Name: '', name: '' });
  // 规则覆盖文本框的原始文本：只在解析时规范化，不回写文本框，
  // 否则每次按键 trim/filter 一轮会吃掉刚按下的回车。
  const [rulesText, setRulesText] = useState('');
  // 预检结果：逐条来源的试拉回显（null = 还没测过）。
  const [probe, setProbe] = useState<ProbeSourceResult[] | null>(null);
  const [mihomoPreview, setMihomoPreview] = useState<string | null>(null);
  const [renderError, setRenderError] = useState<string | null>(null);
  const previewDialogRef = useRef<HTMLDialogElement | null>(null);
  const [probing, setProbing] = useState(false);
  const [dragOver, setDragOver] = useState(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [baseline, setBaseline] = useState('');
  // 数字字段文本草稿：逐键只改这里，失焦/保存时才解析写数值 draft（F-11）
  const [numTexts, setNumTexts] = useState<NumTexts>(numTextsFromDraft({ Name: '', name: '' }, globalMinSpeed));
  // 数字草稿基线：打开时文本，用于 dirty 对比（未提交的数字改动同样算未保存，
  // 否则只改数字不失焦就关抽屉，Esc/遮罩拦截与「未保存」标记都看不出来）
  const [baselineNumTexts, setBaselineNumTexts] = useState<NumTexts>(numTextsFromDraft({ Name: '', name: '' }, globalMinSpeed));
  // 预检序号：草稿变更即递增作废在途结果（与清结果同口径）
  const probeSeqRef = useRef(0);
  // 表单校验错误与预检错误分开：同一个状态会让预检成功清掉组名错误、
  // 组名失焦又清掉预检错误，用户看到的消息互相覆盖。
  const [formErr, setFormErr] = useState<string | null>(null);
  const [probeErr, setProbeErr] = useState<string | null>(null);
  const [active, setActive] = useState('basic');
  const [warn, setWarn] = useState(false);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const warnRef = useRef<HTMLDivElement | null>(null);
  // dirty 的最新值供事件监听闭包读取；effect 不希望因 dirty 变化重挂监听。
  const dirtyRef = useRef(false);
  // 下滑关闭与 Esc、关闭按钮、遮罩共用同一套未保存拦截：
  // 有未保存改动时只提示不关闭，避免手势静默丢数据。
  const requestClose = useCallback(() => {
    if (dirtyRef.current) {
      setWarn(true);
      requestAnimationFrame(() => warnRef.current?.focus());
      return;
    }
    onClose();
  }, [onClose]);
  const swipe = useSheetSwipe<HTMLDialogElement>({ panelRef: dialogRef, onDismiss: requestClose, scrollRef, enabled: open });
  // 记录「本次打开已为哪个组初始化过草稿」，用组名而非下标判初始化。
  //
  // 不能靠依赖数组来控制初始化时机：父组件 GroupsView 每次改动组（切启用开关、
  // 改优先级、拖拽排序、批量启停）都会 setGroups 产生新引用，若 effect 依赖 groups，
  // 抽屉打开期间这些操作会让 effect 重跑，把正在编辑的草稿覆盖成磁盘值，
  // 同时 baseline 被重置使 dirty 归零——未保存内容丢失且「未保存」提示失效。
  // 这里用 ref 显式判定「只在打开或切换到另一组时初始化一次」，与数组引用无关。
  // 用组名不用下标：排序/删组让 selfIdx 漂移时，下标会误判成「换了一组」从而重置草稿。
  const initKeyRef = useRef<string | null>(null);
  const groupsRef = useRef(groups);
  groupsRef.current = groups;

  // 预检作废的统一出口：递增序号使在途响应失效，并同步清空结果与 probing。
  const invalidateProbe = () => {
    probeSeqRef.current++;
    setProbing(false);
    setProbe(null);
    setMihomoPreview(null);
    setRenderError(null);
  };

  useEffect(() => {
    if (!open) {
      // 关闭即清除初始化标记，下次打开重新取初始值。
      initKeyRef.current = null;
      // 关闭抽屉同样作废在途预检，避免响应回来后打开空预览窗。
      invalidateProbe();
      return;
    }
    // 初始化键用组名：父级 openName 已有现成组名；取不到时回退到当前组数据的组名。
    const key = openNameProp || getGroupName(groupsRef.current[selfIdx]) || `#idx:${selfIdx}`;
    if (initKeyRef.current === key) return;
    initKeyRef.current = key;
    const init = JSON.parse(JSON.stringify(groupsRef.current[selfIdx] ?? { Name: '', name: '' }));
    setDraft(init);
    setRulesText((init.RuleOverrides?.rules ?? init.rule_overrides?.rules ?? []).join('\n'));
    setNumTexts(numTextsFromDraft(init as GroupItem, globalMinSpeed));
    setBaseline(JSON.stringify(init));
    setBaselineNumTexts(numTextsFromDraft(init as GroupItem, globalMinSpeed));
    // 初始化/切换组作废在途预检并复位 probing、清结果。
    invalidateProbe();
    setFormErr(null);
    setProbeErr(null);
    setWarn(false);
    setActive('basic');
    // 打开时把滚动位置复位，避免上一组的滚动位置残留。
    if (scrollRef.current) scrollRef.current.scrollTop = 0;
    return () => {
      // 依赖变化（换组）或卸载时同样作废在途预检。
      invalidateProbe();
    };
  }, [open, selfIdx, openNameProp]);

  // 全局最低速度门槛晚到（getConfig 异步返回）时同步未触碰的 min-speed：
  // 上面的初始化 effect 不依赖 globalMinSpeed，不会重跑；而保存时
  // buildCommittedDraft 会用新全局值重算基线，不同步就会把未触碰的字段
  // 误判成用户改动，写成显式 0 静默覆盖全局门槛。已触碰的字段保持用户输入。
  useEffect(() => {
    if (!open) return;
    const r = syncMinSpeedGlobal(draft, numTexts.minSpeed, baselineNumTexts.minSpeed, globalMinSpeed);
    if (!r) return;
    setNumTexts((t) => ({ ...t, minSpeed: r.text }));
    setBaselineNumTexts((b) => ({ ...b, minSpeed: r.baseline }));
  }, [open, globalMinSpeed, draft, numTexts.minSpeed, baselineNumTexts.minSpeed]);

  // 原生 dialog 打开：模态模式自带顶层渲染、背景 inert、焦点限制与 Esc 关闭，
  // 无需手写遮罩、焦点陷阱或 z-index 竞争。不支持模态的内核由 openDialog 退化。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d) return;
    if (open) openDialog(d);
    else closeDialog(d);
  }, [open]);

  // 未保存时拦截 Esc / 关闭请求：dialog 的 cancel 事件先于关闭触发，
  // preventDefault 可让抽屉保持打开并提示。阻止按钮移动风险由「提示占位」承担。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d) return;
    const onCancel = (e: Event) => {
      if (dirtyRef.current) {
        e.preventDefault();
        setWarn(true);
        requestAnimationFrame(() => warnRef.current?.focus());
      }
    };
    d.addEventListener('cancel', onCancel);
    return () => d.removeEventListener('cancel', onCancel);
  }, []);

  // 未支持 closedby 的内核（Safari 及旧版 Chromium）：手动补上「点击外部关闭」。
  // 必须比较指针坐标而非 event.target，因为 dialog 自身的 padding 与子元素间隙
  // 也会把 target 指向 dialog，用 target 判断会误关。
  // 注意：能力探测走 supportsClosedBy()，不能直接访问 HTMLDialogElement.prototype——
  // 不支持 dialog 的内核里该构造器根本不存在，模块加载阶段就会崩。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d || supportsClosedBy()) return;
    const outside = (e: PointerEvent) => {
      const r = d.getBoundingClientRect();
      return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
    };
    let pressedOutside = false;
    const onDown = (e: PointerEvent) => { pressedOutside = outside(e); };
    // 要求按下与抬起都在外部，避免在框内选中文字、松手落到遮罩时被误关
    const onUp = (e: PointerEvent) => {
      if (pressedOutside && outside(e) && !dirtyRef.current) closeDialog(d);
    };
    d.addEventListener('pointerdown', onDown);
    d.addEventListener('pointerup', onUp);
    return () => {
      d.removeEventListener('pointerdown', onDown);
      d.removeEventListener('pointerup', onUp);
    };
  }, []);

  // 注意：不能在关闭时 return null 卸载组件。
  // 原生 dialog 的模态状态由浏览器持有，节点被卸载后 close() 就无处调用，
  // 模态遮罩会残留在页面上。始终挂载、只用 showModal()/close() 控制显隐。

  const set = (patch: Partial<GroupItem>) => {
    // 抽屉内只改草稿；双键同步复用 patchGroup 的映射逻辑（ESM 顶层 import，不能用 require）。
    invalidateProbe();
    setDraft((d) => patchGroup([{ ...d }], 0, patch)[0]);
  };

  const name = getGroupName(draft);
  const statExp = explainGroupStat(groupStats);
  const urls = getGroupUrls(draft);
  const preset = getRulePreset(draft);
  const checkAlive = (draft.CheckAlive ?? draft.check_alive ?? draft.checkAlive) !== false;
  // 三个探测开关与后端 ResolveGroup 同口径：组级显式 true/false 优先，
  // null/缺省继承全局默认（全局测速由 speed-test-url 非空决定）。
  const ownCheckSpeed = draft.CheckSpeed ?? draft.check_speed ?? draft.checkSpeed;
  const checkSpeed = ownCheckSpeed !== undefined && ownCheckSpeed !== null
    ? ownCheckSpeed === true
    : globalCheckSpeed === true;
  const ownMediaCheck = draft.MediaCheck ?? draft.media_check ?? draft.mediaCheck;
  const mediaCheck = ownMediaCheck !== undefined && ownMediaCheck !== null
    ? ownMediaCheck === true
    : globalMediaCheck === true;
  const ownIspCheck = draft.ISPCheck ?? draft.isp_check ?? draft.ispCheck;
  const ispCheck = ownIspCheck !== undefined && ownIspCheck !== null
    ? ownIspCheck === true
    : globalIspCheck === true;
  // ISP 模式三态：只有 null/undefined 继承全局；显式空串是组级覆盖，
  // 后端 ISPModeOf("")=auto，因此下拉必须显示 auto 而不是「继承」。
  // local 与 auto 等价，仅 off 关闭。
  const ownIspMode = draft.ISPMode ?? draft.isp_mode ?? draft.ispMode;
  const hasOwnIspMode = ownIspMode !== undefined && ownIspMode !== null;
  const ownIspModeNorm = String(ownIspMode ?? '').trim().toLowerCase();
  const groupIspMode = !hasOwnIspMode ? ''
    : ownIspModeNorm === 'local' ? 'local'
      : ownIspModeNorm === 'off' ? 'off'
        : 'auto';
  const rawGlobalIspMode = String(globalIspMode ?? '').trim().toLowerCase();
  const globalIspModeEffective = rawGlobalIspMode === 'auto' || rawGlobalIspMode === 'local' || rawGlobalIspMode === 'off'
    ? rawGlobalIspMode
    : 'auto';
  const dropOnFail = (draft.DropOnFail ?? draft.drop_on_fail ?? draft.dropOnFail) !== false;
  // 默认开启：未显式关掉就当 true，与后端 ResolveGroup 的默认值一致
  const useHistoryResult = (draft.UseHistoryResult ?? draft.use_history_result ?? draft.useHistoryResult) !== false;
  const unifyName = (draft.UnifyName ?? draft.unify_name ?? draft.unifyName) === true;

  // 命名块编辑器：草稿里的块列表是唯一事实来源。
  // 没配块时用默认顺序展开（与后端默认块/全局 platforms 一致），但**不写回草稿**——
  // 只在用户真的动了块之后才把列表落到配置里，避免每个组都被填上默认块。
  // 三态（FU-05）：undefined 未配 → 默认预览；[] 显式空 → 旧规则等价预览，不回填默认块列表。
  // 旧聚合 platform 块按 platforms 展开成厂商独立块；旧 countryTag 块被丢弃。
  // 关闭的探测开关对应块不参与展示与保存（继承来的默认块也按开关过滤），
  // 打开时由开关联动函数按默认位置补回。
  const effectiveBlocks: EditorBlock[] = useMemo(
    () => filterBlocksBySwitches(
      resolveEffectiveBlocks(draft, globalNameBlocks, platforms),
      { checkSpeed, mediaCheck, ispCheck },
    ),
    [draft, globalNameBlocks, platforms, checkSpeed, mediaCheck, ispCheck],
  );
  // 角标开关的生效值：旧 countryTag 块强制开（与后端归一一致），
  // 否则组级显式值优先、未配继承全局 enhanced-tag。
  const rawOwnBlocks = useMemo(() => resolveDraftBlocks(draft), [draft]);
  const rawBlocksForBadge = rawOwnBlocks !== undefined ? rawOwnBlocks : globalNameBlocks;
  const hasLegacyBadgeBlock = useMemo(
    () => Array.isArray(rawBlocksForBadge) && rawBlocksForBadge.some((b) => b.type === 'countryTag'),
    [rawBlocksForBadge],
  );
  const ownEnhanced = draft.EnhancedTag ?? draft.enhanced_tag ?? draft.enhancedTag;
  const inheritedEnhanced = ownEnhanced !== undefined && ownEnhanced !== null
    ? ownEnhanced === true
    : globalEnhancedTag === true;
  const enhancedTag = hasLegacyBadgeBlock || inheritedEnhanced;
  // 分隔符展示：组级显式值（含空串）优先，未配时输入框留空并继承全局。
  const rawSeparator = draft.Separator !== undefined && draft.Separator !== null
    ? draft.Separator
    : draft.separator;
  const hasGroupSeparator = rawSeparator !== undefined && rawSeparator !== null;
  const groupSeparatorValue = hasGroupSeparator ? String(rawSeparator) : '';
  const inheritedSeparator = typeof globalSeparator === 'string' && globalSeparator !== ''
    ? globalSeparator
    : '|';
  // 拉取代理是三态：未配置 = 继承全局策略链，空串 = 强制直连，非空 = 组级代理地址。
  // 输入框只表达得了后两者，所以空输入回到「继承」，强制直连交给独立按钮，
  // 否则用户输入过代理再清空，就会从继承悄悄变成直连且再也改不回来。
  const rawFetchProxy = draft.FetchProxy ?? draft.fetch_proxy ?? draft.fetchProxy;
  const hasGroupFetchProxy = rawFetchProxy !== undefined && rawFetchProxy !== null;
  const fetchProxyValue = hasGroupFetchProxy ? String(rawFetchProxy) : '';

  // 命名结果预览：纯函数，随每次输入重算。
  // 示例节点固定为香港的一个「原始名」，因为预览的目的只是展示命名规则，
  // 不是预测某个特定订阅源的某个节点。
  // country 传两字母代码 "HK"：后端 res.Country 就是这个形态，见 namingPreviewCore.js。
  // platforms 来自全局配置（config.yaml 的 platforms 项），组级不可配，故由 props 传入。
  const previewFields = useMemo(() => namingFieldsFromDraft(draft, platforms, {
    nameBlocks: globalNameBlocks,
    separator: globalSeparator,
    ispMode: globalIspMode,
    enhancedTag: globalEnhancedTag,
    checkSpeed: globalCheckSpeed,
    mediaCheck: globalMediaCheck,
    ispCheck: globalIspCheck,
  }), [draft, platforms, globalNameBlocks, globalSeparator, globalIspMode, globalEnhancedTag, globalCheckSpeed, globalMediaCheck, globalIspCheck]);
  // 仅当演示样例显式给出 unlocked 时才透传；缺失即不传 sample，核心按后端零值不产标签。
  const demoSample = sample?.unlocked ? sample : undefined;
  const previewNodes: string[] = useMemo(() => previewNodeNames({
    ...previewFields,
    blocks: effectiveBlocks,
    rawName: 'HK-hy2-01',
    country: 'HK',
    countryCodeTag: 'HK¹',
    count: 3,
    sample: demoSample,
  }), [previewFields, effectiveBlocks, demoSample]);
  // 编辑器形态：块用 [方括号] 标识尚未换成真实数据的位置
  const editorLine = useMemo(() => editorPreview({
    ...previewFields,
    blocks: effectiveBlocks,
    rawName: 'HK-hy2-01',
    country: 'HK',
    countryCodeTag: 'HK¹',
    sample: demoSample,
  }), [previewFields, effectiveBlocks, demoSample]);
  // 标签来源：哪些是探测结果、哪些是配置值。界面据此标注「示意」。
  const tagInfo = useMemo(() => sampleTags({
    ...previewFields,
    blocks: effectiveBlocks,
    rawName: 'HK-hy2-01',
    country: 'HK',
    countryCodeTag: 'HK¹',
    sample: demoSample,
  }), [previewFields, effectiveBlocks, demoSample]);

  // 组名校验：不在键入过程中报错，只在 blur 或提交时暴露。
  // nameErr 表示「当前值是否非法」，用于字段错误提示；按钮始终可点。
  const nameErr = validateGroupName(name, groups, selfIdx);
  // dirty 并入数字草稿：未失焦提交的数字文本改动也要算未保存，
  // 数字与打开时基线文本逐项比，任一不同即 dirty（关闭拦截才不会绕过它）。
  const numDirty = (Object.keys(NUM_FIELD_PATCH) as NumKey[]).some((k) => numTexts[k] !== baselineNumTexts[k]);
  const baselineDraft: GroupItem | null = useMemo(
    () => (baseline ? (JSON.parse(baseline) as GroupItem) : null),
    [baseline],
  );
  const rulesDirty = baselineDraft ? rulesText !== ((baselineDraft.RuleOverrides?.rules ?? baselineDraft.rule_overrides?.rules ?? []) as string[]).join('\n') : false;
  const dirty = useMemo(
    () => JSON.stringify(draft) !== baseline || numDirty || rulesDirty,
    [draft, baseline, numDirty, rulesDirty],
  );
  dirtyRef.current = dirty;

  // 抽屉 dirty 上报父级 GroupsView → App 的 loadData 覆盖门：
  // 只靠 GroupsView 列表的 dirty 计数拦不住「列表没变、抽屉草稿在改」的情形，
  // App.loadData 整份替换 groups 会让抽屉草稿被静默覆盖。
  // 以 open 为门：关闭即上报 false；不再用 cleanup 先报 false——cleanup 在每次
  // dirty 变化重跑时都会先闪一拍 false，可能误放行 App 的整份覆盖。
  useEffect(() => {
    if (!open) {
      onDirtyChange?.(false);
      return;
    }
    onDirtyChange?.(dirty);
  }, [dirty, open, onDirtyChange]);

  // 放弃改动 / 保存成功关闭时同步重置草稿回基线：draft 及三处文本草稿一并复位，
  // 否则关抽屉后 dirty 残留在旧草稿上，重开同组前/关闭态上报会被陈旧脏态干扰。
  // 保存路径的 committed 值已传给父组件 onApply，本地复位不影响已提交内容。
  const resetDraftToBaseline = () => {
    // 保存/放弃/关闭都作废在途预检，避免旧响应回来打开空预览窗。
    invalidateProbe();
    if (!baseline) return;
    const init = JSON.parse(baseline) as GroupItem;
    setDraft(init);
    setRulesText((init.RuleOverrides?.rules ?? init.rule_overrides?.rules ?? []).join('\n'));
    setNumTexts(numTextsFromDraft(init, globalMinSpeed));
  };

  const probeCount = checkAlive
    ? [checkSpeed, mediaCheck, ispCheck, dropOnFail, useHistoryResult].filter(Boolean).length
    : 0;
  // 徽标只数用户显式配置的 name-blocks：未配 = 0，显式 [] 也为 0。
  // 不能用 effectiveBlocks：它带全局/默认回退，未配时恒为非空，徽标永远亮着。
  const namingCount = (resolveDraftBlocks(draft)?.length ?? 0) > 0 ? 1 : 0;

  // 写块列表：只有用户真的操作过才落配置。
  // 写回的是整份生效列表（含展开后的厂商块），等于把「继承全局」冻结成组级显式覆盖；
  // 这是有意的语义：用户一旦编辑块，就不再随全局配置漂移。
  // 旧配置的 countryTag 块在写回时必须真正归一：从块列表移除并将 enhanced_tag
  // 显式写为 true（除非调用方 patch 里显式给了开关值），否则删掉旧块后角标会丢，
  // 或旧块继续残留导致角标开关永远关不掉。
  const legacyBadgePatch = (): Partial<GroupItem> => (hasLegacyBadgeBlock ? { enhanced_tag: true } : {});
  const setBlocks = (next: EditorBlock[]) => {
    invalidateProbe();
    setDraft((d) => patchGroup([{ ...d }], 0, { ...legacyBadgePatch(), name_blocks: next } as any)[0]);
  };
  // 开关与块列表必须同一批写入草稿：分开 set 会让预检/预览看到「块已增删、开关还是旧值」的中间态。
  // patch 里的显式开关值（如角标开关关闭时写 enhanced_tag: false）优先于 legacyBadgePatch。
  const setBlocksAnd = (next: EditorBlock[], patch: Partial<GroupItem>) => {
    invalidateProbe();
    setDraft((d) => patchGroup([{ ...d }], 0, { ...legacyBadgePatch(), name_blocks: next, ...patch } as any)[0]);
  };
  const addBlock = (type: NameBlockKind) => {
    // 单例块已在列表里就不重复添加；自定义文本可有多个，每次追加一块新的。
    if (type !== 'custom' && effectiveBlocks.some((b) => b.type === type)) return;
    setBlocks(insertBlocksByOrder(effectiveBlocks, [{ type: type as NameBlockKind, text: type === 'custom' ? '' : undefined }]));
  };
  const removeBlock = (idx: number) => {
    // 所有块都可单独删除；开关仍开着时对应添加按钮仍在，可随时加回来。
    setBlocks(effectiveBlocks.filter((_, i) => i !== idx));
  };

  // 开关联动规则（速度 / 流媒体 / ISP 一致）：
  //   打开 → 补齐该开关归属的块（缺哪个补哪个），并显示对应的同级添加按钮；
  //   关闭 → 移除归属块，按钮也随开关消失。
  // 这样开关决定「测不测」，块决定「标签落在名字哪个位置、要不要显示」。
  const toggleSpeedCheck = (on: boolean) => {
    setBlocksAnd(blocksWithCategory(effectiveBlocks, 'speed', on), { check_speed: on });
  };
  const toggleMediaCheck = (on: boolean) => {
    // 首次打开按全局 platforms 清单补齐厂商块；之后用户可自由增删。
    const next = blocksWithCategory(effectiveBlocks, 'media', on, platforms);
    if (on && !next.some((b) => !!platformVendorOfBlock(b.type))) {
      showToast('全局平台清单为空：请用下方「+ ChatGPT」等按钮添加要检测的厂商');
    }
    setBlocksAnd(next, { media_check: on });
  };
  const toggleISPCheck = (on: boolean) => {
    setBlocksAnd(blocksWithCategory(effectiveBlocks, 'isp', on), { isp_check: on });
  };
  const updateBlockText = (idx: number, text: string) => {
    setBlocks(effectiveBlocks.map((b, i) => (i === idx ? { ...b, text } : b)));
  };
  // 键盘可达的重排出口（F-07）：与拖拽共用 reorderBlocks，首尾禁用。
  const moveBlock = (idx: number, dir: -1 | 1) => {
    const to = idx + dir;
    if (to < 0 || to >= effectiveBlocks.length) return;
    reorderBlocks(idx, to);
  };
  // 块拖拽重排：本地数组直接交换，不复用 GroupsTable 的 priority 回写逻辑
  const [dragBlockIdx, setDragBlockIdx] = useState<number | null>(null);
  const [overBlockIdx, setOverBlockIdx] = useState<number | null>(null);
  const reorderBlocks = (from: number, to: number) => {
    if (from === to || from < 0 || to < 0) return;
    // 第一次拖动时若还没配置块，先把当前生效顺序（全局或默认）固化成真实列表
    const base = effectiveBlocks;
    if (from >= base.length || to >= base.length) return;
    const next = [...base];
    const [moved] = next.splice(from, 1);
    next.splice(to, 0, moved);
    setBlocks(next);
  };

  const commitNum = (key: NumKey) => {
    // 与 buildCommittedDraft 同一判据：文本等于草稿现值就不写。
    // success-limit 未配时文本是空串，失焦若无条件写回 0 就把「继承」钉成「不限」。
    const baseTexts = numTextsFromDraft(draft, globalMinSpeed);
    const r = resolveNumCommit(key, numTexts[key], baseTexts[key]);
    if (!r) return;
    setNumTexts((t) => ({ ...t, [key]: r.text }));
    set({ [NUM_FIELD_PATCH[key]]: r.value } as any);
  };
  // 同步构造「已提交数字字段」的草稿：保存/预检点击时未失焦的输入也一并生效，
  // 不能只靠 blur（点击触发的 blur 与 click 同批，闭包里的 draft 仍是旧值）。
  const buildCommittedDraft = (base: GroupItem): GroupItem => {
    let next = base;
    // 规则覆盖：从原始文本解析规范化后写进草稿（文本框本身不回写）。
    const ruleLines = rulesText.split('\n').map((s) => s.trim()).filter(Boolean);
    const curRO = (next.RuleOverrides ?? next.rule_overrides ?? {}) as { providers?: unknown };
    next = patchGroup([next], 0, {
      rule_overrides: ruleLines.length > 0
        ? { ...curRO, rules: ruleLines }
        : (curRO.providers ? curRO : null),
    } as any)[0];
    const texts = { ...numTexts };
    // 与当前草稿显示值一致视为「用户没改」：不 patch，保留 null 继承态
    // （尤其 success_limit 未配时不能被每次保存固化成显式值）。
    // 判据与 commitNum 共用 resolveNumCommit。
    const baseTexts = numTextsFromDraft(base, globalMinSpeed);
    (Object.keys(NUM_FIELD_PATCH) as NumKey[]).forEach((k) => {
      const r = resolveNumCommit(k, numTexts[k], baseTexts[k]);
      if (!r) return;
      texts[k] = r.text;
      next = patchGroup([next], 0, { [NUM_FIELD_PATCH[k]]: r.value } as any)[0];
    });
    setNumTexts(texts);
    setDraft(next);
    return next;
  };

  // 返回本次预检是否仍是最新 seq：被草稿变更作废的结果不得再开预览窗。
  const runProbe = async (): Promise<boolean> => {
    const seq = ++probeSeqRef.current;
    setProbing(true);
    try {
      const res = await previewGroup(buildCommittedDraft(draft));
      // 草稿变更已递增 seq 作废：旧结果直接丢，不写状态
      if (seq !== probeSeqRef.current) return false;
      // 成功只清预检错误：表单/组名错误与预检无关，不能被顺手抹掉。
      setProbeErr(null);
      setProbe(res.sources);
      setRenderError(res.renderError ?? null);
      setMihomoPreview(res.mihomoYaml ?? null);
      return true;
    } catch (e) {
      if (seq !== probeSeqRef.current) return false;
      // 预检失败不得保留旧结果（F-03）：与 URL 编辑同一口径清空。
      setProbe(null);
      setMihomoPreview(null);
      setRenderError(null);
      setProbeErr(e instanceof Error ? e.message : '预检失败');
      // 失败不开预览窗：仅最新且成功才允许 showModal。
      return false;
    } finally {
      if (seq === probeSeqRef.current) setProbing(false);
    }
  };

  const openMihomoPreview = async () => {
    const isLatest = await runProbe();
    if (!isLatest) return;
    const d = previewDialogRef.current;
    openDialog(d);
  };

  // 文件导入共用入口（F-15）：选择与拖放都走这里。>8MB 拒绝；
  // 已有非空本地内容时整段替换前 confirm（最小改动：保持替换语义，加确认）。
  const MAX_FILE_SIZE = 8 * 1024 * 1024;
  const importFile = async (f: File) => {
    if (f.size > MAX_FILE_SIZE) {
      showToast(`文件过大（${(f.size / 1024 / 1024).toFixed(1)}MB），超过 8MB 上限，未导入`, true);
      return;
    }
    if (hasLocalContent(draft)) {
      const ok = await confirm({
        title: '导入会替换现有的本地节点文本',
        message: '当前「本地节点文本」里已有内容，导入会整段覆盖它，原内容无法恢复。',
        confirmLabel: '替换',
        danger: true,
      });
      if (!ok) return;
    }
    setLocalFromText(await f.text());
  };
  const setLocalFromText = (text: string) => {
    set({ local_content: text });
  };

  const onPickFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0];
    e.target.value = '';
    if (f) await importFile(f);
  };

  const onDropFile = async (e: React.DragEvent) => {
    e.preventDefault();
    setDragOver(false);
    const f = e.dataTransfer.files?.[0];
    if (f) await importFile(f);
  };

  const apply = () => {
    // 保存时先把数字字段文本同步提交（避免未失焦的输入被旧 draft 覆盖）
    let committed = buildCommittedDraft(draft);
    // 编辑中的链接可能被清空或只留空白：保存前去掉空条目，只保留真实订阅链接。
    const cleanUrls = getGroupUrls(committed).map((u) => u.trim()).filter(Boolean);
    committed = patchGroup([committed], 0, { urls: cleanUrls } as any)[0];
    const errNow = validateGroupName(name, groups, selfIdx);
    if (errNow) {
      setFormErr(errNow);
      // 提交失败时把焦点送到出错的字段，键盘与读屏用户能立即定位
      document.getElementById('group-name-error')?.closest('.group-drawer-grid')
        ?.querySelector('input')?.focus();
      return;
    }
    if (getGroupUrls(committed).length === 0 && !hasLocalContent(committed)) {
      setFormErr('订阅源不能为空，至少保留一条订阅链接或一段本地节点文本');
      document.querySelector<HTMLTextAreaElement>('#sec-sources textarea')?.focus();
      return;
    }
    // 与后端同一 URL 判据：行内改成 ftp://x、localhost:1234 等保存时必然 400，这里先拦。
    const urlErr = validateGroupUrlList(cleanUrls);
    if (urlErr) {
      setFormErr(urlErr);
      document.querySelector<HTMLTextAreaElement>('#sec-sources textarea')?.focus();
      return;
    }
    setFormErr(null);
    setWarn(false);
    // 先交给父级确认：父级可能拒绝（改名链冲突、组已不存在）。
    // 被拒绝时抽屉仍开着，草稿与 dirty 必须保留；此前先复位再 onApply，
    // 导致拒绝后未保存徽标与 Esc 拦截同时失效（FV-01）。
    if (!onApply(committed)) return;
    // 父级接受（并关闭抽屉）后才复位：随后的关闭 effect 也会以 open 门上报 false，
    // 这里先落一拍保证最终态干净、无闪烁。
    resetDraftToBaseline();
    onDirtyChange?.(false);
  };

  const jumpTo = (id: string) => {
    setActive(id);
    const el = document.getElementById(`sec-${id}`);
    if (el) el.scrollIntoView({ behavior: 'smooth', block: 'start' });
  };

  // 块显示名：国家块随角标开关显示「国家（带角标）」，厂商块显示厂商名（ChatGPT 等）。
  const blockLabel = (type: string): string => {
    if (type === 'country') return enhancedTag ? '国家（带角标）' : '国家';
    const vendor = platformVendorOfBlock(type);
    if (vendor) return PLATFORM_LABELS[vendor as keyof typeof PLATFORM_LABELS];
    return BLOCK_LABELS[type] || type;
  };
  // 同级添加按钮：由探测开关决定出现哪些类别（与块增删共用同一份纯函数逻辑）。
  const quickAddTypes = quickAddBlockTypes({ checkSpeed, mediaCheck, ispCheck });
  const hasVendorBlock = effectiveBlocks.some((b) => !!platformVendorOfBlock(b.type));

  return (
    <dialog
      ref={dialogRef}
      className="group-drawer-dialog sheet-swipe"
      closedby="any"
      aria-labelledby="group-drawer-title"
      onClose={onClose}
      style={{ display: open ? 'flex' : 'none' }}
      onClick={(e) => {
        // 仅在无未保存改动时允许点击遮罩关闭（closedby 缺失的浏览器由 pointer 回退处理）
        if (e.target === dialogRef.current && !dirty) onClose();
      }}
    >
      {/* 关闭态不渲染正文：61 字段草稿的全部派生值与控件在不可见时没有意义；
          dialog 本体必须保留以满足原生模态的生命周期（见上方注释）。 */}
      {open && (<>
        {/* 下滑关闭的把手：compact 档才显示（CSS 控制），其余尺寸只占零高度 */}
        <div {...swipe.handleProps} className="sheet-handle" aria-hidden="true" />
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '12px', padding: '16px 20px', borderBottom: '1px solid var(--border)' }}>
          <div style={{ minWidth: 0 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
              <h2 id="group-drawer-title" style={{ fontSize: '15px', fontWeight: 500, fontFamily: 'var(--font-mono)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{name || '未命名分组'}</h2>
              {dirty && (
                <span style={{
                  fontSize: '10px', padding: '1px 6px', flexShrink: 0,
                  border: '1px solid var(--border-black)', color: 'var(--text-primary)',
                }}>
                  未保存
                </span>
              )}
            </div>
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)', display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
              <span>详细编辑</span>
              {groupStats?.hasData && (
                <span title={`跳过 ${groupStats.skipped} · 慢速 ${groupStats.slow}${groupStats.updatedAt ? ` · 更新于 ${groupStats.updatedAt}` : ''}`}>
                  总节点 {groupStats.total} · 可用 {groupStats.alive}
                </span>
              )}
              {statExp.text && (
                <span style={{ color: statExp.level === 'bad' ? 'var(--danger, #dc2626)' : 'var(--text-secondary)' }}>
                  {statExp.text}
                </span>
              )}
            </div>
          </div>
          <button
            className="btn-ghost"
            onClick={() => {
              // 与 Esc、遮罩点按保持同一套未保存拦截：
              // 此前这个按钮直接 onClose，编辑多个字段后点 × 会静默丢失全部改动，
              // 而注释却写着「未保存时拦截 Esc / 关闭请求」，只实现了一半。
              if (dirtyRef.current) {
                setWarn(true);
                return;
              }
              onClose();
            }}
            aria-label="关闭详细编辑"
          >
            <X size={15} aria-hidden="true" />
          </button>
        </div>

        <div className="group-drawer-body" style={{ flex: 1, display: 'flex', minHeight: 0, overflow: 'hidden' }}>
          <nav className="group-drawer-nav" style={{
            width: '140px', flexShrink: 0, borderRight: '1px solid var(--border)',
            padding: '12px 8px', display: 'flex', flexDirection: 'column', gap: '4px',
            background: 'var(--surface-1)',
          }}>
            {SECTIONS.map((s) => (
              <button
                key={s.id}
                type="button"
                onClick={() => jumpTo(s.id)}
                style={{
                  textAlign: 'left', padding: '7px 10px', fontSize: '12px', cursor: 'pointer',
                  border: '1px solid ' + (active === s.id ? 'var(--border-black)' : 'transparent'),
                  background: active === s.id ? 'var(--surface-2)' : 'transparent',
                  color: active === s.id ? 'var(--text-primary)' : 'var(--text-secondary)',
                  fontWeight: active === s.id ? 500 : 400,
                }}
              >
                {s.label}
              </button>
            ))}
          </nav>

          <div ref={scrollRef} style={{ flex: 1, overflowY: 'auto', minWidth: 0 }}>
            <Section id="basic" title="基本">
              <Field label="组名标识（英文）" error={nameErr} errorId="group-name-error">
                <input
                  type="text"
                  value={name}
                  autoFocus
                  onChange={(e) => {
                    set({ name: e.target.value.trim() });
                    // 输入阶段只清除错误，不即时报错，避免键入过程中被反复打断
                    if (nameErr) setFormErr(null);
                  }}
                  onBlur={() => setFormErr(validateGroupName(name, groups, selfIdx))}
                />
              </Field>
              <Field label="备注" full>
                <input type="text" value={draft.Remark ?? draft.remark ?? ''} onChange={(e) => set({ remark: e.target.value })} />
              </Field>
            </Section>

            <Section id="probe" title="探测与质检" count={probeCount}>
              <SwitchField
                label="连通测活总控"
                tip={<InfoTooltip title="连通测活总控 (Check Alive)" text="决定这组节点要不要真的连一下、测出延时。" hint="主力节点开启；纯备用或聚合组关掉，省时间。" />}
                checked={checkAlive}
                onChange={(c) => set({ check_alive: c })}
              />
              {checkAlive ? (
                <>
                  {/* 四项超时：只有开启测活后才有意义，因此放在折叠块内、
                      紧跟总控开关。此前测活超时在「基本」区常驻可见，
                      免检模式下也能编辑一个根本不生效的值。 */}
                  <Field label="测活超时（毫秒）" tip={
                    <InfoTooltip
                      title="测活超时 (Timeout)"
                      text="单个节点建立连接最多等多久，超时就判失败。"
                      hint="常用 5000ms；免费节点握手慢可以放宽，留空或填 0 用默认 8000ms。"
                    />
                  }>
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={numTexts.timeout} onChange={(e) => { setNumTexts((t) => ({ ...t, timeout: e.target.value })); invalidateProbe(); }} onBlur={() => commitNum('timeout')} />
                  </Field>
                  <Field label="测速下载超时（秒）" tip={
                    <InfoTooltip
                      title="测速下载超时 (Download Timeout)"
                      text="测速时下载测试文件最多等多久，超时就判这次测速失败。"
                      hint={`默认 ${DEFAULT_DOWNLOAD_TIMEOUT_SEC} 秒；网络差可放宽到 15 秒。`}
                    />
                  }>
                    <input
                      type="text"
                      inputMode="numeric"
                      pattern="-?[0-9]*"
                      value={numTexts.downloadTimeout}
                      onChange={(e) => { setNumTexts((t) => ({ ...t, downloadTimeout: e.target.value })); invalidateProbe(); }}
                      onBlur={() => commitNum('downloadTimeout')}
                    />
                  </Field>
                  <Field label="流媒体检测超时（秒）" tip={
                    <InfoTooltip
                      title="流媒体检测超时 (Media Check Timeout)"
                      text="检测 YouTube、Netflix、AI 等服务能否解锁时的超时时间。"
                      hint={`默认 ${DEFAULT_MEDIA_TIMEOUT_SEC} 秒；节点多且慢时可放宽。`}
                    />
                  }>
                    <input
                      type="text"
                      inputMode="numeric"
                      pattern="-?[0-9]*"
                      value={numTexts.mediaTimeout}
                      onChange={(e) => { setNumTexts((t) => ({ ...t, mediaTimeout: e.target.value })); invalidateProbe(); }}
                      onBlur={() => commitNum('mediaTimeout')}
                    />
                  </Field>
                  <SwitchField
                    label="带宽测速"
                    tip={<InfoTooltip title="带宽测速 (Check Speed)" text="实测节点下载速度，把慢的挑出来，并在名字里加上速度块。" hint="开启后自动加上「速度」块和同名添加按钮；关闭则一起消失。节点不多时开着更好，几千个节点建议关掉。" />}
                    checked={checkSpeed}
                    onChange={toggleSpeedCheck}
                  />
                  <SwitchField
                    label="流媒体AI检测"
                    tip={<InfoTooltip title="流媒体AI检测 (Media Check)" text="逐个测试节点能不能解锁 Netflix、ChatGPT 这类平台，并在名字上打标。" hint="开启后每个平台厂商都是独立的块与按钮，可自由增删；删掉某厂商块就不再检测并标注它。会明显拉长检测时间。" />}
                    checked={mediaCheck}
                    onChange={toggleMediaCheck}
                  />
                  <SwitchField
                    label="失败丢弃"
                    tip={<InfoTooltip title="失败丢弃 (Drop On Fail)" text="测活不合格的节点直接不写进最终订阅。" hint="建议开着，客户端拿到的都是能用的。" />}
                    checked={dropOnFail}
                    onChange={(c) => set({ drop_on_fail: c })}
                  />
                  <SwitchField
                    label="继承历史节点"
                    tip={<InfoTooltip
                      title="继承历史节点 (Use History Result)"
                      text="把上一轮测过、有健康分但没出线的节点重新并入本轮，再检测一次。"
                      hint="默认开启。上一轮的失败可能只是网络抖动或速度略低于门槛，关掉则每轮都从订阅源从头开始。"
                    />}
                    checked={useHistoryResult}
                    onChange={(c) => set({ use_history_result: c })}
                  />
                  <SwitchField
                    label="ISP 类型打标"
                    tip={<InfoTooltip title="ISP 类型打标 (ISP Check)" text="查节点出口 IP 属于住宅、移动网络、商业还是机房，并在名字上标出来。" hint="开启后会自动在命名块里加一个 ISP 块并出现 + ISP 按钮；关闭则块和按钮一起自动移除。" />}
                    checked={ispCheck}
                    onChange={toggleISPCheck}
                  />
                  <Field label="ISP 判定模式" tip={
                    <InfoTooltip
                      title="ISP 判定模式 (isp-mode)"
                      text="决定是否查询节点出口 IP 的类型（住宅/移动网络/商业/机房）。"
                      hint="留空继承全局设置；auto 与 local 等价（local 为历史兼容值）；off 关闭查询，即使打开 ISP 类型打标也不产标签。"
                    />
                  }>
                    <select
                      value={groupIspMode}
                      disabled={!ispCheck}
                      onChange={(e) => set({ isp_mode: e.target.value === '' ? null : e.target.value } as any)}
                    >
                      <option value="">继承全局（{globalIspModeEffective}）</option>
                      <option value="auto">auto（在线判定）</option>
                      <option value="local">local（与 auto 等价，兼容旧配置）</option>
                      <option value="off">off（不查 ISP 类型）</option>
                    </select>
                  </Field>
                  <Field label="最低下载速度门槛（KB/s，0 表示不过滤）" tip={
                    <InfoTooltip title="最低下载速度门槛 (Min Speed)" text="测速低于这个值的节点直接淘汰。" hint="默认自动填 0，表示不按速度过滤；填 1024 就是要求至少 1MB/s；清空或输入非法值会自动回落 0。" />
                  }>
                    <input
                      type="text"
                      inputMode="numeric"
                      pattern="-?[0-9]*"
                      value={numTexts.minSpeed}
                      placeholder={String(globalMinSpeed ?? DEFAULT_MIN_SPEED)}
                      onChange={(e) => { setNumTexts((t) => ({ ...t, minSpeed: e.target.value })); invalidateProbe(); }}
                      onBlur={() => commitNum('minSpeed')}
                    />
                  </Field>
                  <Field label="单节点测速流量上限（MB，0 表示不限）" tip={
                    <InfoTooltip title="单节点测速流量上限 (Download MB)" text="每个节点测速时最多下多少流量，够了就停，避免白白耗带宽与机场流量。" hint="默认不限制；机场流量紧张时填 10 或 20。" />
                  }>
                    {/* 0 是有效值（不限制），所以这里不能用「空 → 默认」的写法，
                        必须原样保留 0。speed.go 的 networkLimitedReader 只对 >0 限速。 */}
                    <input
                      type="text"
                      inputMode="numeric"
                      pattern="-?[0-9]*"
                      value={numTexts.downloadMb}
                      onChange={(e) => { setNumTexts((t) => ({ ...t, downloadMb: e.target.value })); invalidateProbe(); }}
                      onBlur={() => commitNum('downloadMb')}
                    />
                  </Field>
                  <Field label="单组最大保留节点数（0 表示不限）" tip={
                    <InfoTooltip title="单组最大保留节点数量 (Success Limit)" text="这组最终最多导出多少个节点，超出的按质量从低到高砍掉。" hint="留空继承全局设置，填 0 不限制；节点太多客户端会卡，填 50 到 100 比较合适。" />
                  }>
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={numTexts.successLimit} placeholder={String(globalSuccessLimit ?? DEFAULT_SUCCESS_LIMIT)} onChange={(e) => { setNumTexts((t) => ({ ...t, successLimit: e.target.value })); invalidateProbe(); }} onBlur={() => commitNum('successLimit')} />
                  </Field>
                </>
              ) : (
                // 免检模式：探测与质检链路不执行，逐个展示开关只会误导，整块折叠为一行说明。
                <div className="span-full" style={{ fontSize: '11px', color: 'var(--text-secondary)', background: 'var(--surface-1)', border: '1px solid var(--border)', padding: '10px 12px' }}>
                  免检模式仅直连放行节点，探测与质检均不生效
                </div>
              )}
            </Section>

            <Section id="naming" title="命名与打标" count={namingCount}>
              {!checkAlive ? (
                <div className="span-full" style={{ fontSize: '11px', color: 'var(--text-secondary)', background: 'var(--surface-1)', border: '1px solid var(--border)', padding: '10px 12px' }}>
                  免检模式仅直连放行节点，命名与打标不生效
                </div>
              ) : (<>
              {/* 角标不再单独占块：它直接作用到国家块，由这个开关决定国家块是否带角标。 */}
              <SwitchField
                label="国家角标"
                tip={<InfoTooltip
                  title="国家角标 (Enhanced Tag)"
                  text="开启后「国家」块会在国家名后带上位置角标（如 🇭🇰 香港²），不再单独占用一个角标块。"
                  hint="想区分节点地区/混淆程度时开启；关闭后国家块只显示国旗和国家名。"
                />}
                checked={enhancedTag}
                onChange={(c) => {
                  // 同步写回归一后的块列表并显式写开关：这样旧 countryTag 块会被清掉，
                  // 关闭角标后不会被遗留旧块继续强制启用。
                  setBlocksAnd(effectiveBlocks, { enhanced_tag: c });
                }}
              />

              {/* 同级添加按钮：开关决定出现哪些类别。
                  - 国家/组名/序号/原名/自定义 始终可用；
                  - 带宽测速开启时出现「速度」，关闭时块和按钮一起消失；
                  - 流媒体AI检测开启时出现全部厂商（ChatGPT、Netflix 等），每个厂商是独立块；
                  - ISP 类型打标开启时出现「ISP」；
                  - 单例块已在列表中时按钮置灰，删除对应块后即可重新添加；自定义文本可加多块。 */}
              <div className="span-full" style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                <span style={LABEL}>
                  节点名由这些块按顺序拼成
                  <InfoTooltip
                    title="命名块列表 (Name Blocks)"
                    text="名字按块的顺序拼出来。把「序号」放在组名后面，就得到 mtf-1；放在最后就得到 mtf|免费A-1。"
                    hint="拖动或上下移动可调整顺序；取不到值的块自动跳过，不会留下多余分隔符。开关打开/关闭时，对应的块和同级按钮会自动出现或消失；也可以先删掉某个块，再用按钮加回来。"
                  />
                </span>
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                  {quickAddTypes.map((t) => {
                    const exists = effectiveBlocks.some((b) => b.type === t);
                    const disabled = t !== 'custom' && exists;
                    const label = blockLabel(t);
                    return (
                      <button
                        key={t}
                        type="button"
                        className="btn-ghost"
                        onClick={() => addBlock(t)}
                        disabled={disabled}
                        aria-label={disabled ? `「${label}」块已添加` : `添加「${label}」块`}
                        title={disabled ? `「${label}」块已在下面的列表中，删除它后可重新添加` : `添加「${label}」块`}
                        style={{
                          padding: '4px 10px', fontSize: '11px', border: '1px solid var(--border)',
                          opacity: disabled ? 0.45 : 1, cursor: disabled ? 'not-allowed' : 'pointer',
                        }}
                      >
                        + {label}
                      </button>
                    );
                  })}
                </div>
                {mediaCheck && !hasVendorBlock && (
                  <div role="status" style={{
                    fontSize: '11px', color: 'var(--warning, #d97706)', background: 'var(--surface-1)',
                    border: '1px solid var(--border)', padding: '8px 10px',
                  }}>
                    流媒体AI检测已开启，但当前没有平台厂商块：本轮不会检测任何平台。点上方「+ ChatGPT」等按钮添加要检测的厂商即可。
                  </div>
                )}
              </div>

              {/* 块列表本体：每块一行，可拖动重排、可删除、自定义块带输入框 */}
              <div className="span-full" style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                {effectiveBlocks.length === 0 && (
                  <div style={{ fontSize: '11px', color: 'var(--text-secondary)', padding: '6px 0' }}>
                    还没有任何块。点上方按钮加一块，名字会按块顺序拼出来。
                  </div>
                )}
                {effectiveBlocks.map((b, idx) => {
                  const isOver = overBlockIdx === idx && dragBlockIdx !== null && dragBlockIdx !== idx;
                  return (
                    <div
                      key={idx}
                      draggable
                      onDragStart={(e) => {
                        const t = e.target as HTMLElement;
                        if (t.closest('input, button')) { e.preventDefault(); return; }
                        setDragBlockIdx(idx);
                        e.dataTransfer.effectAllowed = 'move';
                      }}
                      onDragOver={(e) => { e.preventDefault(); e.dataTransfer.dropEffect = 'move'; }}
                      onDragEnter={() => setOverBlockIdx(idx)}
                      onDrop={(e) => {
                        e.preventDefault();
                        if (dragBlockIdx !== null) reorderBlocks(dragBlockIdx, idx);
                        setDragBlockIdx(null);
                        setOverBlockIdx(null);
                      }}
                      onDragEnd={() => { setDragBlockIdx(null); setOverBlockIdx(null); }}
                      style={{
                        display: 'flex', alignItems: 'center', gap: '8px',
                        padding: '6px 8px',
                        border: '1px solid var(--border)',
                        background: 'var(--surface-1)',
                        outline: isOver ? '2px dashed var(--border-black)' : 'none',
                        outlineOffset: '-2px',
                        opacity: dragBlockIdx === idx ? 0.5 : 1,
                        cursor: 'grab',
                      }}
                    >
                      <span style={{ fontSize: '11px', color: 'var(--text-secondary)', minWidth: '16px' }}>{idx + 1}</span>
                      <span style={{ fontSize: '12px', fontFamily: 'var(--font-mono)', minWidth: '48px' }}>{blockLabel(b.type)}</span>
                      {/* 键盘重排（F-07）：与拖拽共用 reorderBlocks，首尾 disabled */}
                      <button
                        type="button"
                        className="btn-ghost"
                        onClick={() => moveBlock(idx, -1)}
                        disabled={idx === 0}
                        aria-label={`将第 ${idx + 1} 个块（${blockLabel(b.type)}）上移`}
                        style={{ padding: '2px 6px', fontSize: '11px' }}
                      >
                        ↑
                      </button>
                      <button
                        type="button"
                        className="btn-ghost"
                        onClick={() => moveBlock(idx, 1)}
                        disabled={idx >= effectiveBlocks.length - 1}
                        aria-label={`将第 ${idx + 1} 个块（${blockLabel(b.type)}）下移`}
                        style={{ padding: '2px 6px', fontSize: '11px' }}
                      >
                        ↓
                      </button>
                      {b.type === 'custom' && (
                        <input
                          type="text"
                          value={b.text ?? ''}
                          placeholder="自定义文本，例如 免费A"
                          aria-label={`第 ${idx + 1} 个自定义块的文本`}
                          onChange={(e) => updateBlockText(idx, e.target.value)}
                          style={{ flex: 1, minWidth: '120px' }}
                        />
                      )}
                      {/* 所有块都可单独删除；开关仍开着时对应添加按钮还在，随时可以加回来。
                          对厂商块而言，删掉它不仅去掉标签，也会让该组不再检测这个平台。 */}
                      <button
                        type="button"
                        className="btn-ghost"
                        onClick={() => removeBlock(idx)}
                        aria-label={`删除第 ${idx + 1} 个块（${blockLabel(b.type)}）`}
                        style={{ padding: '2px 6px', fontSize: '11px', marginLeft: 'auto' }}
                      >
                        删除
                      </button>
                    </div>
                  );
                })}
              </div>

              <Field label="块之间的分隔符" tip={
                <InfoTooltip
                  title="分隔符 (Separator)"
                  text="块与块之间用什么隔开。未配置时继承全局设置，默认竖线「|」。"
                  hint="组级填写内容会覆盖全局；点「不使用」或把输入框清空表示本组不使用分隔符，各段直接相连。序号块例外，它总用短横线紧贴上一段。"
                />
              }>
                <div style={{ display: 'flex', gap: '6px', alignItems: 'center' }}>
                  <input
                    type="text"
                    value={groupSeparatorValue}
                    placeholder={hasGroupSeparator
                      ? (groupSeparatorValue === '' ? '（不使用分隔符）' : inheritedSeparator)
                      : `继承全局（${inheritedSeparator}）`}
                    onChange={(e) => set({ separator: e.target.value } as any)}
                    className="row-flex-input"
                  />
                  {rawSeparator !== '' && (
                    <button
                      type="button"
                      className="btn-ghost"
                      style={{ padding: '4px 8px', fontSize: 11, whiteSpace: 'nowrap' }}
                      title="组级显式空分隔符，名字各段直接相连"
                      onClick={() => set({ separator: '' } as any)}
                    >
                      不使用
                    </button>
                  )}
                  {hasGroupSeparator && (
                    <button
                      type="button"
                      className="btn-ghost"
                      style={{ padding: '4px 8px', fontSize: 11, whiteSpace: 'nowrap' }}
                      title="清除组级覆盖，跟随全局分隔符"
                      onClick={() => set({ separator: null } as any)}
                    >
                      继承全局
                    </button>
                  )}
                </div>
              </Field>

              {/* 命名结果预览：把上面的块按后端真实链路算一遍，实时展示最终名字。
                  纯前端复刻，不调接口；后端实现见 check/check.go 的 buildNameFromBlocks。 */}
              <div style={{ gridColumn: '1 / -1', marginTop: '4px' }}>
                <div style={{
                  border: '1px solid var(--border)', background: 'var(--surface-1)',
                  padding: '10px 12px',
                }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '8px', marginBottom: '8px', flexWrap: 'wrap' }}>
                    <span style={{ fontSize: '12px', fontWeight: 600 }}>命名结果预览</span>
                    <span style={{ fontSize: '10px', color: 'var(--text-secondary)' }}>
                      示例原始名 HK-hy2-01（香港）
                    </span>
                  </div>
                  {/* 编辑器形态：方括号标出还没换成真实数据的位置，最终名字里没有方括号 */}
                  <div style={{
                    fontFamily: 'var(--font-mono)', fontSize: '11px', color: 'var(--text-secondary)',
                    padding: '4px 0', borderBottom: '1px solid var(--border)', marginBottom: '8px',
                  }}>
                    块顺序：<span style={{ color: 'var(--text-primary)' }}>{editorLine || '（空）'}</span>
                  </div>
                  <ul style={{ margin: 0, padding: 0, listStyle: 'none', display: 'flex', flexDirection: 'column', gap: '4px' }}>
                    {previewNodes.map((name, i) => (
                      <li key={i} style={{
                        display: 'flex', alignItems: 'center', gap: '8px',
                        fontFamily: 'var(--font-mono)', fontSize: '12px',
                      }}>
                        <span style={{ color: 'var(--text-secondary)', minWidth: '14px' }}>{i + 1}.</span>
                        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{name}</span>
                      </li>
                    ))}
                  </ul>
                  <div style={{ marginTop: '8px', fontSize: '10px', color: 'var(--text-secondary)', lineHeight: 1.5 }}>
                    {tagInfo.tags.length > 0
                      ? '速度、平台、ISP 是探测结果，预览里是示例值，实际取决于节点检测；删掉厂商块后该厂商不再检测与打标。'
                      : '当前没有开启会打标的探测项，名字只由上面的块、国家角标开关和分隔符决定。'}
                    {' '}序号仅为形态示意，实际由检测顺序决定。
                  </div>
                </div>
              </div>
              </>)}

            </Section>
            <Section id="rules" title="分流模板">
              <Field full label="分流规则模板（客户端导入订阅时生效）" tip={
                <InfoTooltip title="分流规则集模板 (Rule Preset)" text="决定客户端导入这组订阅后，带哪些策略组和分流规则。" hint="日常用「完整规则」，规则最全。" />
              }>
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                  {RULE_PRESETS.map((r) => {
                    const sel = preset === r.id;
                    return (
                      <button
                        key={r.id}
                        type="button"
                        onClick={() => set({ rule_preset: r.id })}
                        style={{
                          padding: '4px 10px', fontSize: '12px', cursor: 'pointer', fontFamily: 'var(--font-mono)',
                          border: sel ? '1px solid var(--border-black)' : '1px solid var(--border)',
                          background: sel ? 'var(--btn-primary-bg)' : 'var(--surface-1)',
                          color: sel ? 'var(--btn-primary-fg)' : 'var(--text-secondary)',
                          fontWeight: sel ? 500 : 400,
                        }}
                      >
                        {r.name}
                      </button>
                    );
                  })}
                </div>
              </Field>
              {preset === 'custom' && (
                <Field full label="自定义规则模板链接">
                  <input type="text" value={draft.OverwriteURL ?? draft.overwrite_url ?? ''} onChange={(e) => set({ overwrite_url: e.target.value.trim() })} />
                </Field>
              )}
              <Field full label="自定义分流规则（选填，留空用预设默认，每行一条）" tip={
                <InfoTooltip title="规则覆盖" text="一行一条 Mihomo 规则，如 DOMAIN-SUFFIX,example.com,DIRECT。填了会整段替换预设自带规则；留空保持预设默认。" hint="只想加一两条时先删掉无关行再粘贴，避免顺序错乱。" />
              }>
                <textarea
                  rows={4}
                  value={rulesText}
                  spellCheck={false}
                  style={{ whiteSpace: 'pre', overflowX: 'auto', width: '100%', fontFamily: 'var(--font-mono)' }}
                  placeholder="DOMAIN-SUFFIX,example.com,DIRECT"
                  onChange={(e) => {
                    // 照 urlsText 同口径：文本框持有原始文本（含回车/空行），
                    // 不 trim/filter 回写；规范化只在下面的解析动作里做。
                    setRulesText(e.target.value);
                    invalidateProbe();
                  }}
                />
                <div style={{ display: 'flex', gap: 8, marginTop: 8 }}>
                  <button
                    type="button"
                    disabled={probing}
                    onClick={openMihomoPreview}
                    style={{ padding: '5px 10px', fontSize: 12, cursor: probing ? 'wait' : 'pointer', border: '1px solid var(--border-black)', background: 'var(--btn-primary-bg)', color: 'var(--btn-primary-fg)', borderRadius: 6 }}
                  >
                    {probing ? '渲染中…' : '预览生成配置'}
                  </button>
                </div>
                {renderError && (
                  <div style={{ marginTop: 8, fontSize: 12, color: 'var(--danger,#dc2626)' }}>渲染校验未通过：{renderError}</div>
                )}
              </Field>
            </Section>

            <Section id="sources" title="订阅源与代理">
              <div className="span-full" style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                <span style={LABEL}>订阅链接</span>
                {/* 每行一个导入（至少一条）→ 每条链接独立成块：编辑/删除/最近一轮统计/测试结果都在块里。
                    任何变更经 set() 统一作废在途预检并清旧预览。 */}
                <GroupSourceList
                  urls={urls}
                  onChange={(next) => set({ urls: next })}
                  sourceStats={groupStats?.sources}
                  runSources={groupStats?.run?.sources}
                  probe={probe}
                />
              </div>
              <Field full label="本地节点文本（选填，可混写多种格式，空行分段）" tip={
                <InfoTooltip title="本地导入" text="节点链接（每行一条）、Base64 订阅、或完整 Clash YAML 片段都可以直接粘贴进来，系统按空行分段逐段识别。" hint="几十个节点一次粘贴即可，不必起临时服务。" />
              }>
                <div
                  onDragOver={(e) => { e.preventDefault(); setDragOver(true); }}
                  onDragLeave={() => setDragOver(false)}
                  onDrop={onDropFile}
                  style={{
                    border: dragOver ? '1px dashed var(--text-primary)' : '1px dashed transparent',
                    borderRadius: 6, padding: dragOver ? 6 : 0,
                  }}
                >
                  <textarea
                    rows={5}
                    value={getLocalContent(draft)}
                    spellCheck={false}
                    style={{ whiteSpace: 'pre', overflowX: 'auto', width: '100%' }}
                    placeholder="ss://…#节点名\nvless://…#节点名\n\n（或整段 Base64，或 proxies: 开头的 YAML 片段）"
                    onChange={(e) => { set({ local_content: e.target.value }); setProbe(null); setMihomoPreview(null); setRenderError(null); }}
                  />
                </div>
                <div style={{ display: 'flex', gap: 8, marginTop: 8, flexWrap: 'wrap' }}>
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept=".yaml,.yml,.json,.txt,.conf"
                    style={{ display: 'none' }}
                    onChange={onPickFile}
                    aria-label="从文件导入本地节点文本"
                  />
                  <button
                    type="button"
                    onClick={() => fileInputRef.current?.click()}
                    style={{ padding: '5px 10px', fontSize: 12, cursor: 'pointer', border: '1px solid var(--border)', background: 'var(--surface-1)', color: 'var(--text-secondary)', borderRadius: 6 }}
                  >
                    从文件导入
                  </button>
                  <button
                    type="button"
                    disabled={probing}
                    onClick={runProbe}
                    style={{ padding: '5px 10px', fontSize: 12, cursor: probing ? 'wait' : 'pointer', border: '1px solid var(--border-black)', background: 'var(--btn-primary-bg)', color: 'var(--btn-primary-fg)', borderRadius: 6 }}
                  >
                    {probing ? '测试中…' : '测试导入'}
                  </button>
                  {probe && (
                    <span style={{ fontSize: 12, color: 'var(--text-secondary)', alignSelf: 'center' }}>
                      共识别 {probe.reduce((n, s) => n + (s.ok ? s.nodes : 0), 0)} 个节点
                    </span>
                  )}
                </div>
                {probe && (
                  <ul style={{ margin: '8px 0 0', paddingLeft: 18, fontSize: 12, lineHeight: 1.7 }}>
                    {probe.map((s, i) => {
                      // B 口径：ok=true 且 failedNodes>0 或 error 非空 = 部分坏，橙字（含失败数/类型），不纯绿。
                      const partial = s.ok && ((s.failedNodes ?? 0) > 0 || !!s.error?.trim());
                      return (
                      <li key={i} style={{ color: !s.ok ? 'var(--danger,#dc2626)' : partial ? 'var(--warning,#d97706)' : 'var(--text-secondary)' }}>
                        {s.kind === 'local' ? '本地文本' : s.ref}
                        {!s.ok
                          ? ` — ${s.error ?? '失败'}`
                          : partial
                            ? ` — 可拉取 ${s.nodes} 节点${(s.failedNodes ?? 0) > 0 ? `，${s.failedNodes} 个节点失败` : ''}${s.failKind ? `（${s.failKind}）` : ''}${s.error ? `：${s.error}` : ''}`
                            : ` — 可拉取 ${s.nodes} 节点`}
                      </li>
                      );
                    })}
                  </ul>
                )}
              </Field>
              <Field label="检测代理（选填）" tip={
                <InfoTooltip title="检测代理 (Check Proxy)" text="测活和测速走哪个代理出去，只管检查，不影响生成的订阅。" hint="要在指定出口测活时填，比如 http://127.0.0.1:10808。" />
              }>
                <input type="text" value={draft.Proxy ?? draft.proxy ?? ''} onChange={(e) => set({ proxy: e.target.value.trim() })} />
              </Field>
              <Field label="拉取代理（选填）" tip={
                <InfoTooltip title="拉取代理 (Fetch Proxy)" text="下载订阅源时走哪个代理，只管拉取。" hint="容器里访问宿主机的代理要填 http://host.docker.internal:10801，写 127.0.0.1 指的是容器自己。" />
              }>
                <div style={{ display: 'flex', gap: '6px', alignItems: 'center' }}>
                  <input
                    type="text"
                    value={fetchProxyValue}
                    placeholder={hasGroupFetchProxy
                      ? (fetchProxyValue === '' ? '（强制直连）' : '组级拉取代理')
                      : '继承全局（默认策略链）'}
                    onChange={(e) => {
                      const v = e.target.value.trim();
                      set({ fetch_proxy: v === '' ? null : v });
                    }}
                    className="row-flex-input"
                  />
                  {!(hasGroupFetchProxy && fetchProxyValue === '') && (
                    <button
                      type="button"
                      className="btn-ghost"
                      style={{ padding: '4px 8px', fontSize: 11, whiteSpace: 'nowrap' }}
                      title="显式空拉取代理：不走全局 system-proxy，直接连接"
                      onClick={() => set({ fetch_proxy: '' })}
                    >
                      强制直连
                    </button>
                  )}
                  {hasGroupFetchProxy && (
                    <button
                      type="button"
                      className="btn-ghost"
                      style={{ padding: '4px 8px', fontSize: 11, whiteSpace: 'nowrap' }}
                      title="清除组级覆盖，跟随全局策略链"
                      onClick={() => set({ fetch_proxy: null })}
                    >
                      继承全局
                    </button>
                  )}
                </div>
              </Field>
              <Field full label="已过滤协议" tip={
                <InfoTooltip title="协议过滤配置 (Protocol Filter)" text="选中的协议类型不参与检测，但仍会保存进 all-raw.yaml。" hint="默认排除 http 明文节点；清空则所有协议都检测。" />
              }>
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                  {['http', 'socks5', 'vless', 'ss', 'anytls', 'trojan', 'ssr', 'hysteria2', 'tuic'].map((proto) => {
                    const list = (draft.FilterProtocols ?? draft.filter_protocols ?? ['http']).map((p) => p.toLowerCase());
                    const on = list.includes(proto);
                    return (
                      <button
                        key={proto}
                        type="button"
                        onClick={() => {
                          const next = on ? list.filter((p) => p !== proto) : [...list, proto];
                          set({ filter_protocols: next });
                        }}
                        style={{
                          padding: '3px 8px', fontSize: '11px', cursor: 'pointer', fontFamily: 'var(--font-mono)',
                          border: on ? '1px solid var(--border-black)' : '1px solid var(--border)',
                          background: on ? 'var(--btn-primary-bg)' : 'var(--surface-1)',
                          color: on ? 'var(--btn-primary-fg)' : 'var(--text-secondary)',
                        }}
                      >
                        {proto.toUpperCase()}
                      </button>
                    );
                  })}
                </div>
              </Field>
            </Section>

            <Section id="danger" title="危险区" danger>
              <div className="span-full">
                <button className="btn-danger" onClick={onDelete}>删除本组</button>
              </div>
            </Section>
          </div>
        </div>

        {/* 未保存拦截提示：预留高度（visibility 而非 display），避免按钮在指针下移动造成误触 */}
        <div
          ref={warnRef}
          role="alert"
          tabIndex={-1}
          style={{
            padding: '8px 20px', fontSize: '12px', borderTop: '1px solid var(--border)',
            color: 'var(--danger, #dc2626)',
            visibility: warn ? 'visible' : 'hidden',
          }}
        >
          本组有未保存的改动。请先点「保存本组」或「放弃改动」。
        </div>

        {(formErr || probeErr) && (
          <div role="alert" style={{ padding: '8px 20px', color: 'var(--danger, #dc2626)', fontSize: '12px', borderTop: '1px solid var(--border)' }}>
            {formErr && <div>{formErr}</div>}
            {probeErr && <div>{probeErr}</div>}
          </div>
        )}

        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', padding: '14px 20px', borderTop: '1px solid var(--border)' }}>
          <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>Esc 关闭 · 保存后点「保存配置」写入</span>
          <div style={{ display: 'flex', gap: '8px' }}>
            <button
              type="button"
              className="btn-ghost"
              onClick={() => {
                // 【修复 2026-12-01】「放弃改动」必须真的放弃并关闭。
                //
                // 原实现（注释还写着「走 requestClose，让 cancel 拦截生效」，
                // 而 requestClose 这个函数根本不存在）：
                //   const d = dialogRef.current;
                //   if (d && dirty) { setWarn(true); return; }
                //   onClose();
                // 即 dirty 时只弹一次警告、抽屉不关、改动也不丢。
                // 叠加 Esc 被 onCancel 的 preventDefault 拦截、点遮罩有 !dirty 守卫，
                // 用户被**困在抽屉里**：要么点「保存本组」，要么删组，没有第三条路。
                // 用户明确点了「放弃改动」，就是表达「我不要这些改动了」，直接关闭即可。
                // 关闭前先把草稿复位回基线并上报干净，避免关闭态残留旧脏草稿。
                resetDraftToBaseline();
                onDirtyChange?.(false);
                onClose();
              }}
            >
              {dirty ? '放弃改动' : '取消'}
            </button>
            <button type="button" className="btn-primary" onClick={apply}>保存本组</button>
          </div>
        </div>

        {/* 生成配置预览：原生 dialog 始终挂载，内容纯文本渲染（禁止 HTML 注入） */}
        <dialog
          ref={previewDialogRef}
          aria-labelledby="mihomo-preview-title"
          closedby="any"
          onCancel={() => {
            // 允许 Esc 关闭，保持与其他 dialog 一致的原生关闭语义
          }}
          onClick={(e) => {
            if (e.target === e.currentTarget) closeDialog(previewDialogRef.current);
          }}
          style={{ width: 'min(720px, 92vw)', maxHeight: '80vh', padding: 0 }}
        >
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', padding: '12px 16px', borderBottom: '1px solid var(--border)' }}>
            <strong id="mihomo-preview-title" style={{ fontSize: 14 }}>生成配置预览</strong>
            <button
              type="button"
              className="btn-ghost"
              aria-label="关闭预览"
              onClick={() => closeDialog(previewDialogRef.current)}
            >
              <X size={16} aria-hidden />
            </button>
          </div>
          <div style={{ padding: '12px 16px', overflow: 'auto' }}>
            {renderError ? (
              <div role="alert" style={{ color: 'var(--danger,#dc2626)', fontSize: 13 }}>渲染校验未通过：{renderError}</div>
            ) : (
              <pre style={{ margin: 0, fontSize: 12, lineHeight: 1.6, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>{mihomoPreview ?? '（暂无预览内容）'}</pre>
            )}
            <div style={{ marginTop: 10, fontSize: 11, color: 'var(--text-secondary)' }}>
              预览形态与真实下载一致（含当前订阅凭据直链）；凭据只在条件满足时出现。
            </div>
          </div>
        </dialog>
      </>)}
    </dialog>
  );
};

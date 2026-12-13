import React, { useEffect, useRef, useState } from 'react';
import { X } from 'lucide-react';
import { GroupItem } from '../../api/client';
import { Switch } from '../../components/Switch';
import { InfoTooltip } from '../../components/InfoTooltip';
import {
  getGroupName, getGroupUrls, validateGroupName, patchGroup,
} from './model';
import {
  previewNodeNames, namingFieldsFromDraft, sampleTags,
  editorPreview, resolveDraftBlocks, BLOCK_LABELS, DEFAULT_NAME_BLOCKS,
  EditorBlock, NameBlockKind,
} from './namingPreview';

interface GroupDetailDrawerProps {
  open: boolean;
  groups: GroupItem[];
  selfIdx: number;
  onClose: () => void;
  onApply: (next: GroupItem) => void;
  onDelete: () => void;
  /** 全局平台清单（config.yaml 的 platforms），供命名预览生成平台标签 */
  platforms?: string[];
}

const LABEL: React.CSSProperties = {
  fontSize: '11px', color: 'var(--text-secondary)', display: 'flex', alignItems: 'center', gap: '6px',
};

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
        <div style={{ fontSize: '12px', fontWeight: 600, color: danger ? 'var(--danger, #dc2626)' : 'var(--text-primary)' }}>
          {title}
        </div>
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
  // 仅当子节点是单一控件时才注入可访问性属性，避免误改包裹结构。
  const child = React.isValidElement(children)
    ? React.cloneElement(children as React.ReactElement<any>, {
        id,
        'aria-describedby': describedBy,
        'aria-invalid': error ? true : undefined,
      })
    : children;

  return (
    <div className={full ? 'span-full' : undefined} style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
      {label && <label htmlFor={id} style={LABEL}>{label}{tip}</label>}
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
  // 新版「骨架 + 规则包」预设（2026-12-13）：与旧模板相比，产物不含
  // proxy-providers 直链，因此没有任何内嵌凭据，且体积只有旧版的约 1/5。
  { id: 'mrs', name: '官方 MRS（推荐，加载最快）' },
  { id: 'sukka', name: 'SukkA 高质量规则' },
  { id: 'minimal', name: '极简（零外部依赖）' },
  // 旧模板保留可选（文件未删除），但它们会产出体积大、且部分版本内嵌
  // provider 直链的配置；新部署建议直接选上面的 MRS。
  { id: 'pro_full', name: '完整规则（旧 126 模板）' },
  { id: 'pro_lite', name: '精简规则（旧 Lite）' },
  { id: 'acl4ssr', name: 'ACL4SSR 经典' },
  { id: 'direct_pure', name: '纯节点直通' },
  { id: 'custom', name: '自定义外部直链' },
];

export const GroupDetailDrawer: React.FC<GroupDetailDrawerProps> = ({ open, groups, selfIdx, onClose, onApply, onDelete, platforms = [] }) => {
  const [draft, setDraft] = useState<GroupItem>({ Name: '', name: '' });
  /**
   * 订阅源文本框的原始文本。
   *
   * 为什么不直接用 urls.join('\n') 做受控值：那样每次按键都要
   * split → trim → filter → join 一轮，用户刚按下的回车会被立刻吃掉
   * （'a\nb\n' 归一化成 'a\nb'），光标被钳到行尾，继续输入的字符
   * 会拼接到上一行末尾——逐条录入订阅源这个核心操作被静默破坏，
   * 只有一次性粘贴多行才正常。
   *
   * 现在文本框持有自己的原始文本，只在「解析成 URL 列表」时做规范化，
   * 回车与空行都能正常保留。
   */
  const [urlsText, setUrlsText] = useState('');
  const [baseline, setBaseline] = useState('');
  const [err, setErr] = useState<string | null>(null);
  const [active, setActive] = useState('basic');
  const [warn, setWarn] = useState(false);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const warnRef = useRef<HTMLDivElement | null>(null);
  // dirty 的最新值供事件监听闭包读取；effect 不希望因 dirty 变化重挂监听。
  const dirtyRef = useRef(false);
  // 记录「本次打开已为哪个下标初始化过草稿」。
  //
  // 不能靠依赖数组来控制初始化时机：父组件 GroupsView 每次改动组（切启用开关、
  // 改优先级、拖拽排序、批量启停）都会 setGroups 产生新引用，若 effect 依赖 groups，
  // 抽屉打开期间这些操作会让 effect 重跑，把正在编辑的草稿覆盖成磁盘值，
  // 同时 baseline 被重置使 dirty 归零——未保存内容丢失且「未保存」提示失效。
  // 这里用 ref 显式判定「只在打开或切换到另一组时初始化一次」，与数组引用无关。
  const initKeyRef = useRef<number | null>(null);
  const groupsRef = useRef(groups);
  groupsRef.current = groups;

  useEffect(() => {
    if (!open) {
      // 关闭即清除初始化标记，下次打开重新取初始值。
      initKeyRef.current = null;
      return;
    }
    if (initKeyRef.current === selfIdx) return;
    initKeyRef.current = selfIdx;
    const init = JSON.parse(JSON.stringify(groupsRef.current[selfIdx] ?? { Name: '', name: '' }));
    setDraft(init);
    // 同步初始化文本框原始内容（不能让它停留在上一组的文本）
    setUrlsText(getGroupUrls(init as GroupItem).join('\n'));
    setBaseline(JSON.stringify(init));
    setErr(null);
    setWarn(false);
    setActive('basic');
    // 打开时把滚动位置复位，避免上一组的滚动位置残留。
    if (scrollRef.current) scrollRef.current.scrollTop = 0;
  }, [open, selfIdx]);

  // 原生 dialog 打开：showModal() 自带顶层渲染、背景 inert、焦点限制与 Esc 关闭，
  // 无需手写遮罩、焦点陷阱或 z-index 竞争。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d) return;
    if (open && !d.open) d.showModal();
    if (!open && d.open) d.close();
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

  // Safari 尚未支持 closedby：手动补上「点击外部关闭」。
  // 必须比较指针坐标而非 event.target，因为 dialog 自身的 padding 与子元素间隙
  // 也会把 target 指向 dialog，用 target 判断会误关。
  useEffect(() => {
    const d = dialogRef.current;
    if (!d || 'closedBy' in HTMLDialogElement.prototype) return;
    const outside = (e: PointerEvent) => {
      const r = d.getBoundingClientRect();
      return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
    };
    let pressedOutside = false;
    const onDown = (e: PointerEvent) => { pressedOutside = outside(e); };
    // 要求按下与抬起都在外部，避免在框内选中文字、松手落到遮罩时被误关
    const onUp = (e: PointerEvent) => {
      if (pressedOutside && outside(e) && !dirtyRef.current) d.close();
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
    setDraft((d) => patchGroup([{ ...d }], 0, patch)[0]);
  };

  const name = getGroupName(draft);
  const urls = getGroupUrls(draft);
  const preset = draft.RulePreset ?? draft.rule_preset ?? 'pro_full';
  const checkAlive = (draft.CheckAlive ?? draft.check_alive ?? draft.checkAlive) !== false;
  const checkSpeed = (draft.CheckSpeed ?? draft.check_speed ?? draft.checkSpeed) === true;
  const mediaCheck = (draft.MediaCheck ?? draft.media_check ?? draft.mediaCheck) === true;
  const ispCheck = (draft.ISPCheck ?? draft.isp_check ?? draft.ispCheck) === true;
  const dropOnFail = (draft.DropOnFail ?? draft.drop_on_fail ?? draft.dropOnFail) !== false;
  const unifyName = (draft.UnifyName ?? draft.unify_name ?? draft.unifyName) === true;
  const enhancedTag = (draft.EnhancedTag ?? draft.enhanced_tag ?? draft.enhancedTag) === true;

  // 命名块编辑器：草稿里的块列表是唯一事实来源。
  // 没配块时用默认顺序（与后端迁移生成的结构一致），但**不写回草稿**——
  // 只在用户真的动了块之后才把列表落到配置里，避免每个组都被填上默认块。
  const nameBlocks = resolveDraftBlocks(draft);
  const effectiveBlocks: EditorBlock[] = nameBlocks.length > 0
    ? nameBlocks
    : DEFAULT_NAME_BLOCKS.map((t) => ({ type: t as NameBlockKind }));

  // 命名结果预览：纯函数，随每次输入重算。
  // 示例节点固定为香港的一个「原始名」，因为预览的目的只是展示命名规则，
  // 不是预测某个特定订阅源的某个节点。
  // country 传两字母代码 "HK"：后端 res.Country 就是这个形态，见 namingPreviewCore.js。
  // platforms 来自全局配置（config.yaml 的 platforms 项），组级不可配，故由 props 传入。
  const previewFields = namingFieldsFromDraft(draft, platforms);
  const previewNodes: string[] = previewNodeNames({
    ...previewFields,
    blocks: effectiveBlocks,
    rawName: 'HK-hy2-01',
    country: 'HK',
    countryCodeTag: 'HK¹',
    count: 3,
  });
  // 编辑器形态：块用 [方括号] 标识尚未换成真实数据的位置
  const editorLine = editorPreview({
    ...previewFields,
    blocks: effectiveBlocks,
    rawName: 'HK-hy2-01',
    country: 'HK',
    countryCodeTag: 'HK¹',
  });
  // 标签来源：哪些是探测结果、哪些是配置值。界面据此标注「示意」。
  const tagInfo = sampleTags({
    ...previewFields,
    blocks: effectiveBlocks,
    rawName: 'HK-hy2-01',
    country: 'HK',
    countryCodeTag: 'HK¹',
  });

  // 组名校验：不在键入过程中报错，只在 blur 或提交时暴露。
  // nameErr 表示「当前值是否非法」，用于字段错误提示；按钮始终可点。
  const nameErr = validateGroupName(name, groups, selfIdx);
  const dirty = JSON.stringify(draft) !== baseline;
  dirtyRef.current = dirty;

  const probeCount = checkAlive
    ? [checkSpeed, mediaCheck, ispCheck, dropOnFail].filter(Boolean).length
    : 0;
  const namingCount = effectiveBlocks.length > 0 ? 1 : 0;

  // 写块列表：只有用户真的操作过才落配置
  const setBlocks = (next: EditorBlock[]) => {
    set({ name_blocks: next } as any);
  };
  const addBlock = (type: NameBlockKind) => {
    setBlocks([...nameBlocksOrDefault(), { type }]);
  };
  const nameBlocksOrDefault = () => (nameBlocks.length > 0 ? nameBlocks : []);
  const removeBlock = (idx: number) => {
    setBlocks((nameBlocks.length > 0 ? nameBlocks : []).filter((_, i) => i !== idx));
  };
  const updateBlockText = (idx: number, text: string) => {
    const base = nameBlocks.length > 0 ? nameBlocks : [];
    setBlocks(base.map((b, i) => (i === idx ? { ...b, text } : b)));
  };
  // 块拖拽重排：本地数组直接交换，不复用 GroupsTable 的 priority 回写逻辑
  const [dragBlockIdx, setDragBlockIdx] = useState<number | null>(null);
  const [overBlockIdx, setOverBlockIdx] = useState<number | null>(null);
  const reorderBlocks = (from: number, to: number) => {
    if (from === to || from < 0 || to < 0) return;
    // 第一次拖动时若还没配置块，先把默认顺序固化成真实列表
    const base = nameBlocks.length > 0
      ? nameBlocks
      : DEFAULT_NAME_BLOCKS.map((t) => ({ type: t }));
    if (from >= base.length || to >= base.length) return;
    const next = [...base];
    const [moved] = next.splice(from, 1);
    next.splice(to, 0, moved);
    setBlocks(next);
  };

  const apply = () => {
    const errNow = validateGroupName(name, groups, selfIdx);
    if (errNow) {
      setErr(errNow);
      // 提交失败时把焦点送到出错的字段，键盘与读屏用户能立即定位
      document.getElementById('group-name-error')?.closest('.group-drawer-grid')
        ?.querySelector('input')?.focus();
      return;
    }
    if (getGroupUrls(draft).length === 0) {
      setErr('订阅源不能为空，至少保留一条');
      document.querySelector<HTMLTextAreaElement>('#sec-sources textarea')?.focus();
      return;
    }
    setErr(null);
    setWarn(false);
    onApply(draft);
  };

  const jumpTo = (id: string) => {
    setActive(id);
    const el = document.getElementById(`sec-${id}`);
    if (el) el.scrollIntoView({ behavior: 'smooth', block: 'start' });
  };

  return (
    <dialog
      ref={dialogRef}
      closedby="any"
      aria-labelledby="group-drawer-title"
      onClose={onClose}
      style={{ display: open ? 'flex' : 'none' }}
      onClick={(e) => {
        // 仅在无未保存改动时允许点击遮罩关闭（closedby 缺失的浏览器由 pointer 回退处理）
        if (e.target === dialogRef.current && !dirty) onClose();
      }}
    >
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
            <div style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>详细编辑</div>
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

        <div style={{ flex: 1, display: 'flex', minHeight: 0, overflow: 'hidden' }}>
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
                    if (nameErr) setErr(null);
                  }}
                  onBlur={() => setErr(validateGroupName(name, groups, selfIdx))}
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
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={draft.Timeout ?? draft.timeout ?? 0} onChange={(e) => set({ timeout: parseInt(e.target.value, 10) || 0 })} />
                  </Field>
                  <Field label="测速下载超时（秒）" tip={
                    <InfoTooltip
                      title="测速下载超时 (Download Timeout)"
                      text="测速时下载测试文件的超时时间。"
                      hint="留空继承全局；网络差可放宽到 15 秒。"
                    />
                  }>
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={draft.DownloadTimeout ?? draft.download_timeout ?? ''} onChange={(e) => { const v = e.target.value.trim(); set({ download_timeout: v === '' ? null : (parseInt(v, 10) || 0) }); }} placeholder="继承全局" />
                  </Field>
                  <Field label="流媒体检测超时（秒）" tip={
                    <InfoTooltip
                      title="流媒体检测超时 (Media Check Timeout)"
                      text="检测 YouTube/Netflix/AI 等服务解锁时的超时时间。"
                      hint="留空继承全局；默认 10 秒。"
                    />
                  }>
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={draft.MediaCheckTimeout ?? draft.media_check_timeout ?? ''} onChange={(e) => { const v = e.target.value.trim(); set({ media_check_timeout: v === '' ? null : (parseInt(v, 10) || 0) }); }} placeholder="继承全局" />
                  </Field>
                  <Field label="测速流量上限（MB）" tip={
                    <InfoTooltip
                      title="测速流量上限 (Download MB)"
                      text="单节点测速最多下载多少 MB，防止流量被耗尽。"
                      hint="留空继承全局；免费机场建议 1-10。"
                    />
                  }>
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={draft.DownloadMB ?? draft.download_mb ?? ''} onChange={(e) => { const v = e.target.value.trim(); set({ download_mb: v === '' ? null : (parseInt(v, 10) || 0) }); }} placeholder="继承全局" />
                  </Field>
                  <SwitchField
                    label="带宽测速"
                    tip={<InfoTooltip title="带宽测速 (Check Speed)" text="实测节点下载速度，把慢的挑出来。" hint="节点不多时开着更好；几千个节点建议关掉，否则耗时很久。" />}
                    checked={checkSpeed}
                    onChange={(c) => set({ check_speed: c })}
                  />
                  <SwitchField
                    label="流媒体AI检测"
                    tip={<InfoTooltip title="流媒体AI检测 (Media Check)" text="逐个测试节点能不能解锁 Netflix、ChatGPT 这类平台，并在名字上打标。" hint="需要专线节点时开启；会明显拉长检测时间。" />}
                    checked={mediaCheck}
                    onChange={(c) => set({ media_check: c })}
                  />
                  <SwitchField
                    label="失败丢弃"
                    tip={<InfoTooltip title="失败丢弃 (Drop On Fail)" text="测活不合格的节点直接不写进最终订阅。" hint="建议开着，客户端拿到的都是能用的。" />}
                    checked={dropOnFail}
                    onChange={(c) => set({ drop_on_fail: c })}
                  />
                  <SwitchField
                    label="ISP 类型打标"
                    tip={<InfoTooltip title="ISP 类型打标 (ISP Check)" text="查节点出口 IP 属于家宽还是机房，并在名字上标出来。" hint="需要住宅 IP（比如解锁流媒体）时开启。" />}
                    checked={ispCheck}
                    onChange={(c) => set({ isp_check: c })}
                  />
                  <Field label="最低下载速度门槛（KB/s，留空继承全局，0 表示不过滤）" tip={
                    <InfoTooltip title="最低下载速度门槛 (Min Speed)" text="测速低于这个值的节点直接淘汰。" hint="填 1024 就是要求至少 1MB/s；填 0 或不填则不看速度。" />
                  }>
                    <input
                      type="text"
                      inputMode="numeric"
                      pattern="-?[0-9]*"
                      value={draft.MinSpeed ?? draft.min_speed ?? ''}
                      onChange={(e) => {
                        const raw = e.target.value.trim();
                        set({ min_speed: raw === '' ? null : parseInt(raw, 10) });
                      }}
                    />
                  </Field>
                  <Field label="单节点测速流量上限（MB）" tip={
                    <InfoTooltip title="单节点测速流量上限 (Download MB)" text="每个节点测速时最多下多少流量，够了就停，别白白耗带宽。" hint="默认 20MB；机场流量紧张可调到 10MB。" />
                  }>
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={draft.DownloadMB ?? draft.download_mb ?? ''} onChange={(e) => set({ download_mb: parseInt(e.target.value, 10) || 0 })} />
                  </Field>
                  <Field label="单组最大保留节点数（0 表示不限）" tip={
                    <InfoTooltip title="单组最大保留节点数量 (Success Limit)" text="这组最终最多导出多少个节点，超出的按质量从低到高砍掉。" hint="留空或 0 不限制；节点太多客户端会卡，填 50 到 100 比较合适。" />
                  }>
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={draft.SuccessLimit ?? draft.success_limit ?? ''} onChange={(e) => set({ success_limit: parseInt(e.target.value, 10) || 0 })} />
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
              {/* 块快捷按钮：点一下就追加一块到列表末尾。
                  排好顺序后名字形态就定了——块放在哪，产物就落在哪个位置。 */}
              <div className="span-full" style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                <span style={LABEL}>
                  节点名由这些块按顺序拼成
                  <InfoTooltip
                    title="命名块列表 (Name Blocks)"
                    text="名字按块的顺序拼出来。把「序号」放在组名后面，就得到 mtf-1；放在最后就得到 mtf|免费A-1。"
                    hint="拖动块可以调整顺序；取不到值的块会自动跳过，不会留下多余的分隔符。"
                  />
                </span>
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                  {(['country', 'countryTag', 'groupName', 'index', 'speed', 'platform', 'isp', 'rawName', 'custom'] as NameBlockKind[]).map((t) => (
                    <button
                      key={t}
                      type="button"
                      className="btn-ghost"
                      onClick={() => addBlock(t)}
                      aria-label={`添加「${BLOCK_LABELS[t]}」块`}
                      style={{ padding: '4px 10px', fontSize: '11px', border: '1px solid var(--border)' }}
                    >
                      + {BLOCK_LABELS[t]}
                    </button>
                  ))}
                </div>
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
                      <span style={{ fontSize: '12px', fontFamily: 'var(--font-mono)', minWidth: '48px' }}>{BLOCK_LABELS[b.type] || b.type}</span>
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
                      <button
                        type="button"
                        className="btn-ghost"
                        onClick={() => removeBlock(idx)}
                        aria-label={`删除第 ${idx + 1} 个块（${BLOCK_LABELS[b.type] || b.type}）`}
                        style={{ padding: '2px 6px', fontSize: '11px', marginLeft: 'auto' }}
                      >
                        删除
                      </button>
                    </div>
                  );
                })}
              </div>

              <Field label="块之间的分隔符" tip={
                <InfoTooltip title="分隔符 (Separator)" text="块与块之间用什么隔开，默认竖线。" hint="留空就用默认的「|」。序号块例外，它总用短横线紧贴上一段。" />
              }>
                <input
                  type="text"
                  value={draft.Separator ?? draft.separator ?? ''}
                  placeholder="|"
                  onChange={(e) => set({ separator: e.target.value } as any)}
                />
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
                      ? '速度、平台、ISP 是探测结果，预览里是示例值，实际取决于节点检测。'
                      : '当前没有可打标的探测项，名字只由上面的块和分隔符决定。'}
                    {' '}序号仅为形态示意，实际由检测顺序决定。
                  </div>
                </div>
              </div>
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
            </Section>

            <Section id="sources" title="订阅源与代理">
              <Field full label="订阅源清单（每行一个，至少一条）">
                <textarea
                  rows={5}
                  value={urlsText}
                  // 关闭软换行：长 URL 折行会让「一条订阅」看起来占了两行，
                  // 还会把光标位置与直觉错开。改为横向滚动，一条恒占一行。
                  wrap="off"
                  spellCheck={false}
                  style={{ whiteSpace: 'pre', overflowX: 'auto' }}
                  onChange={(e) => {
                    // 保留原始文本（含回车与空行），只把它解析成 URL 列表写进草稿。
                    // 规范化（trim / 去空行）放在这里做，而不是回写到文本框。
                    const raw = e.target.value;
                    setUrlsText(raw);
                    const lines = raw.split('\n').map((s) => s.trim()).filter(Boolean);
                    set({ urls: lines });
                  }}
                />
              </Field>
              <Field label="检测代理（选填）" tip={
                <InfoTooltip title="检测代理 (Check Proxy)" text="测活和测速走哪个代理出去，只管检查，不影响生成的订阅。" hint="要在指定出口测活时填，比如 http://127.0.0.1:10808。" />
              }>
                <input type="text" value={draft.Proxy ?? draft.proxy ?? ''} onChange={(e) => set({ proxy: e.target.value.trim() })} />
              </Field>
              <Field label="拉取代理（选填）" tip={
                <InfoTooltip title="拉取代理 (Fetch Proxy)" text="下载订阅源时走哪个代理，只管拉取。" hint="容器里访问宿主机的代理要填 http://host.docker.internal:10801，写 127.0.0.1 指的是容器自己。" />
              }>
                <input type="text" value={draft.FetchProxy ?? draft.fetch_proxy ?? ''} onChange={(e) => set({ fetch_proxy: e.target.value.trim() })} />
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

        {err && (
          <div role="alert" style={{ padding: '8px 20px', color: 'var(--danger, #dc2626)', fontSize: '12px', borderTop: '1px solid var(--border)' }}>{err}</div>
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
                onClose();
              }}
            >
              {dirty ? '放弃改动' : '取消'}
            </button>
            <button type="button" className="btn-primary" onClick={apply}>保存本组</button>
          </div>
        </div>
    </dialog>
  );
};

import React, { useEffect, useRef, useState } from 'react';
import { X } from 'lucide-react';
import { GroupItem } from '../../api/client';
import { Switch } from '../../components/Switch';
import { InfoTooltip } from '../../components/InfoTooltip';
import {
  getGroupName, getGroupUrls, validateGroupName, patchGroup,
} from './model';

interface GroupDetailDrawerProps {
  open: boolean;
  groups: GroupItem[];
  selfIdx: number;
  onClose: () => void;
  onApply: (next: GroupItem) => void;
  onDelete: () => void;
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
  { id: 'pro_full', name: '最详分流矩阵' },
  { id: 'pro_lite', name: '精简分流矩阵' },
  { id: 'acl4ssr', name: 'ACL4SSR 经典' },
  { id: 'direct_pure', name: '纯节点直通' },
  { id: 'custom', name: '自定义外部直链' },
];

export const GroupDetailDrawer: React.FC<GroupDetailDrawerProps> = ({ open, groups, selfIdx, onClose, onApply, onDelete }) => {
  const [draft, setDraft] = useState<GroupItem>({ Name: '', name: '' });
  const [baseline, setBaseline] = useState('');
  const [err, setErr] = useState<string | null>(null);
  const [active, setActive] = useState('basic');
  const [warn, setWarn] = useState(false);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const warnRef = useRef<HTMLDivElement | null>(null);
  // dirty 的最新值供事件监听闭包读取；effect 不希望因 dirty 变化重挂监听。
  const dirtyRef = useRef(false);

  useEffect(() => {
    if (open) {
      const init = JSON.parse(JSON.stringify(groups[selfIdx] ?? { Name: '', name: '' }));
      setDraft(init);
      setBaseline(JSON.stringify(init));
      setErr(null);
      setWarn(false);
      setActive('basic');
      // 打开时把滚动位置复位，避免上一组的滚动位置残留。
      if (scrollRef.current) scrollRef.current.scrollTop = 0;
    }
  }, [open, selfIdx, groups]);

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
  const urlsText = urls.join('\n');
  const preset = draft.RulePreset ?? draft.rule_preset ?? 'pro_full';
  const checkAlive = (draft.CheckAlive ?? draft.check_alive ?? draft.checkAlive) !== false;
  const checkSpeed = (draft.CheckSpeed ?? draft.check_speed ?? draft.checkSpeed) === true;
  const mediaCheck = (draft.MediaCheck ?? draft.media_check ?? draft.mediaCheck) === true;
  const ispCheck = (draft.ISPCheck ?? draft.isp_check ?? draft.ispCheck) === true;
  const dropOnFail = (draft.DropOnFail ?? draft.drop_on_fail ?? draft.dropOnFail) !== false;
  const unifyName = (draft.UnifyName ?? draft.unify_name ?? draft.unifyName) === true;
  const enhancedTag = (draft.EnhancedTag ?? draft.enhanced_tag ?? draft.enhancedTag) === true;

  // 组名校验：不在键入过程中报错，只在 blur 或提交时暴露。
  // nameErr 表示「当前值是否非法」，用于字段错误提示；按钮始终可点。
  const nameErr = validateGroupName(name, groups, selfIdx);
  const dirty = JSON.stringify(draft) !== baseline;
  dirtyRef.current = dirty;

  const probeCount = checkAlive
    ? [checkSpeed, mediaCheck, ispCheck, dropOnFail].filter(Boolean).length
    : 0;
  const namingCount = [unifyName, enhancedTag].filter(Boolean).length;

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
          <button className="btn-ghost" onClick={onClose} aria-label="关闭详细编辑"><X size={15} aria-hidden="true" /></button>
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
              <Field label="测活超时（毫秒）" tip={
                <InfoTooltip
                  title="测活超时 (Timeout)"
                  desc="单节点建立 TCP/TLS 握手的最大等待时间（毫秒）。"
                  principle="底层 Dialer 超过此时间未完成握手则判定为连接超时失败。"
                  recommend="留空或填 0 使用默认 8000ms；免费节点握手慢可调至 20000ms，配置了组前置代理时可适当放宽。"
                />
              }>
                <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={draft.Timeout ?? draft.timeout ?? 0} onChange={(e) => set({ timeout: parseInt(e.target.value, 10) || 0 })} />
              </Field>
              <Field label="备注" full>
                <input type="text" value={draft.Remark ?? draft.remark ?? ''} onChange={(e) => set({ remark: e.target.value })} />
              </Field>
            </Section>

            <Section id="probe" title="探测与质检" count={probeCount}>
              <SwitchField
                label="连通测活总控"
                tip={<InfoTooltip title="连通测活总控 (Check Alive)" desc="决定此组节点是否发起真实的连通性握手测试。" principle="通过 Mihomo 内核向目标服务器建立真实 TCP/TLS 握手并测算往返 RTT 延时。" recommend="主力节点务必开启；纯备用/免检聚合组建议关闭（进入零 I/O 毫秒级免检放行）。" />}
                checked={checkAlive}
                onChange={(c) => set({ check_alive: c })}
              />
              {checkAlive ? (
                <>
                  <SwitchField
                    label="带宽测速"
                    tip={<InfoTooltip title="带宽测速 (Check Speed)" desc="测试节点的真实下载速度，甄别并淘汰低速慢速节点。" principle="通过节点下载真实文件测算瞬时带宽并进行抗抖动加权衰减计算。" recommend="节点适中（<500）时建议开启；海量节点免检时建议关闭以节约网络开销。" />}
                    checked={checkSpeed}
                    onChange={(c) => set({ check_speed: c })}
                  />
                  <SwitchField
                    label="流媒体AI检测"
                    tip={<InfoTooltip title="流媒体AI检测 (Media Check)" desc="检测节点对 Netflix、ChatGPT、Gemini、YouTube 等平台的内容解锁能力。" principle="模拟真实客户端请求特定的鉴权与地域接口，识别解锁级别并打标。" recommend="解锁大户建议开启；测活耗时会随开启的平台数量略有增加。" />}
                    checked={mediaCheck}
                    onChange={(c) => set({ media_check: c })}
                  />
                  <SwitchField
                    label="失败丢弃"
                    tip={<InfoTooltip title="失败丢弃 (Drop On Fail)" desc="自动剔除测活失败、超时或不可用的死节点。" principle="握手失败的节点在落盘时直接被抛弃，绝不写入导出的最终订阅。" recommend="强烈建议开启，确保客户端拿到 100% 真实可用的健康节点。" />}
                    checked={dropOnFail}
                    onChange={(c) => set({ drop_on_fail: c })}
                  />
                  <SwitchField
                    label="ISP 类型打标"
                    tip={<InfoTooltip title="ISP 类型打标 (ISP Check)" desc="检测并标记节点的出口网络类型（如 |家宽、|机房 或 |移动）。" principle="开启后会查询节点出口 IP 的归属组织与网络属性；独立生效，无需先开启改名。" recommend="对流媒体或游戏防封有特定需求（如需要住宅 IP）时开启。" />}
                    checked={ispCheck}
                    onChange={(c) => set({ isp_check: c })}
                  />
                  <Field label="最低下载速度门槛（KB/s，留空继承全局，0 表示不过滤）" tip={
                    <InfoTooltip title="最低下载速度门槛 (Min Speed)" desc="剔除带宽测速低于该速率（KB/s）的弱节点。" principle="测速阶段如果节点的测得速率小于此数值，直接标记淘汰。" recommend="填 1024 (1MB/s) 即可过滤龟速节点；填 0 表示不过滤速率。" />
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
                    <InfoTooltip title="单节点测速流量上限 (Download MB)" desc="限制每个节点测速时消耗的最大流量（单位 MB）。" principle="节点测速累计下载达到此大小即立刻截断测试，防止浪费带宽。" recommend="默认 20MB；小流量机场可调小至 10MB。" />
                  }>
                    <input type="text" inputMode="numeric" pattern="-?[0-9]*" value={draft.DownloadMB ?? draft.download_mb ?? ''} onChange={(e) => set({ download_mb: parseInt(e.target.value, 10) || 0 })} />
                  </Field>
                  <Field label="单组最大保留节点数（0 表示不限）" tip={
                    <InfoTooltip title="单组最大保留节点数量 (Success Limit)" desc="限制此组订阅最终导出的节点数量上限。" principle="测活和排序完成后，截取前 N 个最优质节点导出存盘。" recommend="留空或 0 表示不限；节点过多时建议填 50~100 避免客户端卡顿。" />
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
              <SwitchField
                label="统一命名"
                tip={<InfoTooltip title="统一命名 (Unify Name)" desc="开启后本组所有节点使用同一个基础名，由系统自动追加 -1 / -2 序号。" principle="丢弃国家角标等修饰，只保留基础名（优先取节点名前缀，其次取组名标识），重名由改名阶段自动编号。" recommend="想要 mtf-1、mtf-2 这种整齐名字时开启；需要一眼看出节点地区时保持关闭。" />}
                checked={unifyName}
                onChange={(c) => set({ unify_name: c })}
              />
              <SwitchField
                label="增强位置角标"
                tip={<InfoTooltip title="增强位置角标 (Enhanced Tag)" desc="把节点重命名为 国旗+国家+序号（如 香港HK_01），并可补充 Cloudflare 状态角标。" principle="依据节点 IP 归属地生成国旗与国家码，按 CF 边缘机房关系生成上标。" recommend="想要国旗+国家格式的名字时开启；只填前缀或只想用统一命名时可关闭。" />}
                checked={enhancedTag}
                onChange={(c) => set({ enhanced_tag: c })}
              />
              <Field label="节点名前缀" tip={
                <InfoTooltip title="节点名前缀 (Node Prefix)" desc="给本组所有节点加一段统一前缀。单独开启时只在原始名前加前缀；与增强角标或统一命名搭配时前缀在前。" principle="改名阶段先生成标准名称，再在名称最前方拼接该前缀字符串。" recommend="如填写“专线|”或“免费|”；留空表示不加前缀。" />
              }>
                <input type="text" value={draft.NodePrefix ?? draft.node_prefix ?? ''} onChange={(e) => set({ node_prefix: e.target.value })} />
              </Field>
              <Field label="节点名后缀" tip={
                <InfoTooltip title="节点名后缀 (Suffix)" desc="追加在节点名末尾的标签（如 香港HK_1|免费A）。与来源归属无关，只影响展示名。" principle="在节点名初步生成后，以 | 为分隔拼在末尾；统一命名开启时跳过后缀以保证名字整齐。" recommend="填写简短标识如“免费A”“专线”；留空表示不加后缀。" />
              }>
                <input type="text" value={draft.Suffix ?? draft.suffix ?? ''} onChange={(e) => set({ suffix: e.target.value })} />
              </Field>
            </Section>

            <Section id="rules" title="分流模板">
              <Field full label="分流规则模板（客户端导入订阅时生效）" tip={
                <InfoTooltip title="分流规则集模板 (Rule Preset)" desc="决定客户端导入此组订阅时，所包含的分流策略组与规则矩阵。" principle="在生成 mihomo.yaml 时将该组节点自动注入所选模板的策略组中。" recommend="日常推荐使用【最详分流矩阵】（126个策略组全分流）。" />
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
                    const lines = e.target.value.split('\n').map((s) => s.trim()).filter(Boolean);
                    set({ urls: lines });
                  }}
                />
              </Field>
              <Field label="检测代理（选填）" tip={
                <InfoTooltip title="检测代理 (Check Proxy)" desc="测活与测速流量使用的代理，只影响检测环节。" principle="仅该组的连通测活、带宽测速流量经此代理打向目标节点。" recommend="需要在特定网络出口测活时填写，如 http://127.0.0.1:10808。" />
              }>
                <input type="text" value={draft.Proxy ?? draft.proxy ?? ''} onChange={(e) => set({ proxy: e.target.value.trim() })} />
              </Field>
              <Field label="拉取代理（选填）" tip={
                <InfoTooltip title="拉取代理 (Fetch Proxy)" desc="从订阅源下载节点列表时使用的代理，只影响订阅拉取。" principle="拉取只走这一个代理，不再混入直连与镜像重写策略，确保配置即生效。" recommend="容器内访问宿主机代理请填 http://host.docker.internal:10801，勿用 127.0.0.1（那是容器自己）。" />
              }>
                <input type="text" value={draft.FetchProxy ?? draft.fetch_proxy ?? ''} onChange={(e) => set({ fetch_proxy: e.target.value.trim() })} />
              </Field>
              <Field full label="已过滤协议" tip={
                <InfoTooltip title="协议过滤配置 (Protocol Filter)" desc="剔除指定代理协议类型的节点。" principle="订阅流式拉取时若节点协议匹配过滤列表，直接阻断丢弃。" recommend="默认已勾选排除 HTTP 明文废节点；按需可排除特定协议。" />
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
                // 有改动时走 requestClose，让 cancel 拦截生效；无改动直接关闭
                const d = dialogRef.current;
                if (d && dirty) { setWarn(true); return; }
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

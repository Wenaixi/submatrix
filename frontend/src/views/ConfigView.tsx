import React, { useState, useEffect, useMemo, useRef } from 'react';
import { getConfig, saveConfig } from '../api/client';
import { Save, RefreshCw, Code2, Settings, ChevronDown, ChevronRight } from 'lucide-react';
import { useToast } from '../components/Toast';
import { InfoTooltip } from '../components/InfoTooltip';
import { useConfirm } from '../components/ConfirmDialog';

// 常用设置项定义：key 对应 config.yaml 的顶层键，type 决定输入控件
interface QuickSetting {
  key: string;
  label: string;
  /** 一句话说明这个参数做什么 */
  text: string;
  /** 可选的一句实用提示，只在真有可操作建议时才写 */
  hint?: string;
  type: 'text' | 'number' | 'boolean';
  unit?: string;
  /** 数字项失焦且 YAML 里旧值也为空时的兜底值 */
  fallback?: string;
}

// 分组展示常用项，避免一次性铺满
const QUICK_GROUPS: { title: string; items: QuickSetting[] }[] = [
  {
    title: '服务与访问',
    items: [
      {
        key: 'api-key', label: 'API 密钥', type: 'text',
        // 说明必须与当前实现一致：api-key 是**机器凭据**，只服务订阅与 API，
        // 登录网页用的是用户名密码（见 app/server.go 的 authMiddleware 与 auth_api.go）。
        // 旧文案写「访问 WebUI、订阅链接和接口都要带这个密钥」，会让用户
        // 拿 api-key 去登录（必然失败），或去日志里找已被打码的 key。
        text: '服务订阅下载与程序化接口的机器凭据，登录网页用的是用户名密码，不是它。',
        hint: '留空会自动生成并写入配置文件；启动日志里是打码显示，不会打印明文。',
      },
      {
        key: 'listen-port', label: '监听端口', type: 'text', unit: '端口',
        text: 'WebUI 和订阅服务共用的端口。',
        hint: '改了要重启程序才生效。',
      },
      {
        key: 'enable-web-ui', label: '启用 WebUI', type: 'boolean',
        text: '关掉后没有网页界面，只能用命令行和订阅接口。',
      },
    ],
  },
  {
    title: '检测参数',
    items: [
      {
        key: 'concurrent', label: '全局并发数', type: 'number', unit: '个', fallback: '10',
        text: '同一时刻最多测几个节点，也用作拉取订阅和自动算测活并发的基准。',
        hint: '默认 10，最大 100；调太大会拖垮本机网络。',
      },
      // 探测类参数（download-timeout / download-mb / media-check-timeout）
      // 已在组编辑抽屉里按组配置，这里不再提供全局表单项，避免两处入口口径不一。
    ],
  },
  {
    title: '调度与订阅',
    items: [
      {
        key: 'speed-test-url', label: '测速地址', type: 'text',
        text: '下载测速用的文件地址，填 random 会从内置地址里随机挑一个。',
        hint: '留空会整组关掉测速，只做连通测活。',
      },
    ],
  },
  // 组级命名/检测参数已下放到 GroupsView 的组编辑卡片，此处只保留影响整机的全局项
  // 「定时检测计划」与「检测间隔」由专用的 DetectionSchedule 控件接管，见下方渲染段
];

// ---------------------------------------------------------------
// 检测调度：把 cron 与间隔两个互斥字段合成一套可视化配置
// ---------------------------------------------------------------

// 调度周期形态。cron 的 dom/month/dow 组合被收窄为这三类常见形态，
// 其余写法（含带秒的高频表达式）走「自定义表达式」原样保留。
export type ScheduleMode = 'daily' | 'weekly' | 'monthly' | 'interval' | 'custom';

export interface ScheduleState {
  mode: ScheduleMode;
  /** 0-23，daily / weekly / monthly 共用 */
  hour: number;
  /** 0-59 */
  minute: number;
  /** 1-7，1 表示周一（cron 的 dow 0 表示周日，转换在 toCron 里做） */
  weekday: number;
  /** 1-31 */
  monthday: number;
  /** 固定间隔的分钟数，最小 60 */
  intervalMinutes: number;
  /** 自定义模式的原始表达式 */
  expr: string;
}

// 检测间隔的服务端硬约束：<=60 一律按 60 分钟执行（app/app.go 的 interval 计算）
export const MIN_INTERVAL_MINUTES = 60;

// parseSchedule 把 YAML 里的 cron 与间隔还原成控件状态。
// 认不出形态的表达式落到 custom，保留原文，绝不丢弃用户写过的内容。
export function parseSchedule(cronRaw: string, intervalRaw: string): ScheduleState {
  const cron = cronRaw.trim();
  const fallback: ScheduleState = {
    mode: 'interval',
    hour: 2,
    minute: 0,
    weekday: 1,
    monthday: 1,
    intervalMinutes: Math.max(MIN_INTERVAL_MINUTES, parseInt(intervalRaw, 10) || 2880),
    expr: '',
  };
  if (!cron) return fallback;

  const f = cron.split(/\s+/);
  if (f.length !== 5) {
    // 6 字段（带秒）或其它写法：交给自定义模式
    return { ...fallback, mode: 'custom', expr: cron };
  }
  const [minF, hourF, domF, monthF, dowF] = f;

  // 只认「单一时刻」的表达式：分与时必须各是一个具体数字
  const minute = parseInt(minF, 10);
  const hour = parseInt(hourF, 10);
  if (!/^\d+$/.test(minF) || !/^\d+$/.test(hourF)) {
    return { ...fallback, mode: 'custom', expr: cron };
  }
  if (minute < 0 || minute > 59 || hour < 0 || hour > 23) {
    return { ...fallback, mode: 'custom', expr: cron };
  }
  if (monthF !== '*') {
    return { ...fallback, mode: 'custom', expr: cron };
  }

  const state = { ...fallback, hour, minute };

  // 每天：dom=* dow=*
  if (domF === '*' && dowF === '*') {
    return { ...state, mode: 'daily' };
  }

  // 每周：dom=* dow=单个数字
  if (domF === '*' && /^\d+$/.test(dowF)) {
    const dow = parseInt(dowF, 10);
    if (dow < 0 || dow > 6) return { ...state, mode: 'custom', expr: cron };
    // cron 的 0 是周日，控件里用 1..7 表示周一到周日
    const weekday = dow === 0 ? 7 : dow;
    return { ...state, mode: 'weekly', weekday };
  }

  // 每月：dom=单个数字 dow=*
  if (/^\d+$/.test(domF) && dowF === '*') {
    const dom = parseInt(domF, 10);
    if (dom < 1 || dom > 31) return { ...state, mode: 'custom', expr: cron };
    return { ...state, mode: 'monthly', monthday: dom };
  }

  return { ...state, mode: 'custom', expr: cron };
}

// toCron 把控件状态还原成 cron 表达式；返回空串表示该走间隔模式。
export function toCron(s: ScheduleState): string {
  switch (s.mode) {
    case 'daily':
      return `${s.minute} ${s.hour} * * *`;
    case 'weekly': {
      // 控件用 1..7 = 周一..周日，cron 用 0 = 周日
      const dow = s.weekday === 7 ? 0 : s.weekday;
      return `${s.minute} ${s.hour} * * ${dow}`;
    }
    case 'monthly':
      return `${s.minute} ${s.hour} ${s.monthday} * *`;
    case 'custom':
      return s.expr.trim();
    default:
      return '';
  }
}

// WEEKDAY_LABELS 供下拉使用，序号与控件约定一致（1 = 周一）
export const WEEKDAY_LABELS = ['周一', '周二', '周三', '周四', '周五', '周六', '周日'];

// cron 是否可被后端解析：字段数只允许 5 或 6，且每段只含数字与 cron 符号。
// 抽成模块函数，让「自定义表达式」的草稿校验与提交校验共用同一口径。
const CRON_DESCRIPTORS = new Set(['@daily', '@every', '@weekly', '@monthly', '@yearly', '@annually', '@midnight', '@hourly']);
const CRON_MONTH_NAMES: Record<string, number> = { JAN: 1, FEB: 2, MAR: 3, APR: 4, MAY: 5, JUN: 6, JUL: 7, AUG: 8, SEP: 9, OCT: 10, NOV: 11, DEC: 12 };
const CRON_DOW_NAMES: Record<string, number> = { SUN: 0, MON: 1, TUE: 2, WED: 3, THU: 4, FRI: 5, SAT: 6 };

/** 单个 cron 字段元素（数字/三字母名）是否落在 [min,max] 内，支持单值与 a-b 范围，步进只验 >0。 */
function cronAtomInRange(atom: string, names: Record<string, number>, min: number, max: number): boolean {
  const up = atom.toUpperCase();
  if (/^[A-Z]{3}$/.test(up) && up in names) {
    const v = names[up];
    return v >= min && v <= max;
  }
  if (!/^\d+$/.test(atom)) return failNameAtom(atom, names);
  const v = parseInt(atom, 10);
  return v >= min && v <= max;
}

function failNameAtom(atom: string, names: Record<string, number>): boolean {
  const up = atom.toUpperCase();
  if (/^[A-Z]{3}$/.test(up) && up in names) return true;
  return false;
}

function cronFieldValid(field: string, names: Record<string, number>, min: number, max: number): boolean {
  if (!field) return false;
  for (const part of field.split(',')) {
    if (!part) return false;
    const slash = part.split('/');
    if (slash.length > 2) return false;
    if (slash.length === 2 && !/^\d+$/.test(slash[1])) return false;
    if (slash.length === 2 && parseInt(slash[1], 10) <= 0) return false;
    const base = slash[0];
    if (base === '*') continue;
    const range = base.split('-');
    if (range.length === 1) {
      if (!cronAtomInRange(base, names, min, max)) return false;
    } else if (range.length === 2) {
      if (!cronAtomInRange(range[0], names, min, max) || !cronAtomInRange(range[1], names, min, max)) return false;
    } else {
      return false;
    }
  }
  return true;
}

// 与后端 parser 对齐：描述符、CRON_TZ 前缀、三字母月/周名、数字范围。
// 6 字段时第一段是秒（0-59），其余依次为分/时/日/月/周；秒位同样要校验范围。
function isValidCron(expr: string): boolean {
  let rest = expr.trim();
  if (!rest) return false;
  const tz = rest.match(/^CRON_TZ=\S+\s+/i);
  if (tz) rest = rest.slice(tz[0].length);
  const lower = rest.toLowerCase();
  if (lower === '@every') return false; // 裸 @every 没有时长，后端 Descriptor 也解析不了
  if (CRON_DESCRIPTORS.has(lower)) return true;
  // @every <时长>：@every 1h / @every 30m / @every 1h30m。
  // 后端 robfig/cron 的 Descriptor 把时长交给 time.ParseDuration：它只认 ns/us/ms/s/m/h，
  // 且不接受空格分段。放行 d/w/y 或 @every 1h 30m 会让表达式保存成功、运行期解析失败，
  // 用户意图静默不执行，因此这里只放行单个空格加 s/m/h 整数分段（天/周请换算成小时）。
  if (/^@every \d+[smh](\d+[smh])*$/i.test(rest)) return true;
  if (rest.startsWith('@')) return false;
  const parts = rest.split(/\s+/).filter(Boolean);
  if (parts.length !== 5 && parts.length !== 6) return false;
  const hasSec = parts.length === 6;
  const specs: Array<[Record<string, number>, number, number]> = hasSec
    ? [[{}, 0, 59], [{}, 0, 59], [{}, 0, 23], [{}, 1, 31], [CRON_MONTH_NAMES, 1, 12], [CRON_DOW_NAMES, 0, 7]]
    : [[{}, 0, 59], [{}, 0, 23], [{}, 1, 31], [CRON_MONTH_NAMES, 1, 12], [CRON_DOW_NAMES, 0, 7]];
  return parts.every((f, i) => cronFieldValid(f, specs[i][0], specs[i][1], specs[i][2]));
}

// 从 YAML 文本中读取某个顶层标量的当前值（只处理简单 key: value 行）
// 注意：配置文件在 Windows 下是 CRLF 行尾，split('\n') 后每行末尾残留 \r。
// 正则里 . 不匹配 \r，若用 (.*)$ 会整行匹配失败（表现为所有输入框读不到值），
// 因此用非贪婪 (.*?) + \s*\r?$ 显式容忍行尾回车。
function readYamlValue(content: string, key: string): string {
  const lines = content.split('\n');
  for (const line of lines) {
    // 顶层键（不能有前导空格），形如 key: value 或 key: "value"
    const m = line.match(/^([A-Za-z0-9_-]+):\s*(.*?)\s*\r?$/);
    if (m && m[1] === key) {
      const v = m[2];
      // 与 writeYamlValue 的转义成对：写入时把 \ 转成 \\、" 转成 \" 并加双引号，
      // 读取时就必须只还原这两种。此前只剥外层引号、不还原转义，输入框每击键
      // 「读已转义值 → 再转义写回」，反斜杠数量翻倍，api-key 会被静默改写。
      // 其余 \n / \t / \uXXXX 保持原样，否则在进阶编辑器里手写的合法转义会被回写。
      if (/^".*"$/.test(v)) return v.slice(1, -1).replace(/\\(["\\])/g, '$1');
      // 单引号串里的 # 是内容的一部分，不能当注释剥掉
      if (/^'.*'$/.test(v)) return v.slice(1, -1).replace(/''/g, "'");
      // 只有未加引号的值才可能带行尾注释
      return v.replace(/\s+#.*$/, '').trim();
    }
  }
  return '';
}

// 在 YAML 文本中写入某个顶层标量；不存在则追加到末尾
// 改写时保留下该行原有的行尾符，避免把 CRLF 文件局部改成 LF 造成混用。
function writeYamlValue(content: string, key: string, raw: string, type: string): string {
  const lines = content.split('\n');
  // text 类型的值一律加双引号：
  // 裸写时 URL 里的 # 会被 YAML 当成注释起始符，整段值被截断
  // （组间引用常用的 /group/x/all.yaml#tag 就踩这个坑）。
  // boolean/number 保持裸写，否则 YAML 会把 "true" 当成字符串而非布尔。
  const needsQuote = type === 'text';
  // 双引号字符串里反斜杠本身也是转义字符（Windows 路径 C:\Users 会被吞），
  // 必须先转义反斜杠再转义双引号，顺序不能反。
  const value = needsQuote
    ? `"${raw.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`
    : raw;
  let found = false;

  for (let i = 0; i < lines.length; i++) {
    const m = lines[i].match(/^([A-Za-z0-9_-]+):/);
    if (m && m[1] === key) {
      const cr = lines[i].endsWith('\r') ? '\r' : '';
      lines[i] = `${key}: ${value}${cr}`;
      found = true;
      break;
    }
  }
  if (!found) {
    // 追加新键时要跟随文件既有行尾，避免 CRLF 文件里混入一行 LF。
    const cr = lines.some(l => l.endsWith('\r')) ? '\r' : '';
    lines.push(`${key}: ${value}${cr}`);
  }
  return lines.join('\n');
}

// 数字输入的失焦提交值：空草稿绝不写 `key: ` 空标量（YAML 里是 null，后端当零值）。
// 返回 null 表示不写、保留 YAML 里的旧值；旧值本身也为空时才返回默认值。
export function resolveNumberCommit(draft: string, current: string, fallback: string): string | null {
  const v = draft.trim();
  if (v !== '') return v;
  return current.trim() !== '' ? null : fallback;
}

export const ConfigView: React.FC<{ onDirtyChange?: (dirty: boolean) => void }> = ({ onDirtyChange }) => {
  const { showToast } = useToast();
  const confirm = useConfirm();
  const [yamlContent, setYamlContent] = useState('');
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [dirty, setDirty] = useState(false);
  // 打开时（及上次保存后）的 yamlContent 基线串。dirty 全量派生为当前值与基线比较，
  // 不再靠各处手动 markDirty(true) 置位——手动置位只进不出，改回去仍显示未保存。
  const [baselineYaml, setBaselineYaml] = useState('');
  // 脏标记只经派生 effect 同步上报给 App（见下方 derived effect）：各处手动
  // markDirty 同步上报会与派生值差一拍（先报 true 再被 effect 修正），故只设本地 state。
  const markDirty = (v: boolean) => { setDirty(v); };
  // 自定义表达式与间隔的本地草稿（null 表示「跟 YAML 同步」）。
  // 直接把输入框绑到 YAML 会让每次击键都「写 YAML → 读回 → trim 掉尾随空格」，
  // 逐字键入 0 2 * * * 只能得到 02；草稿期间完全不写盘，失焦才提交。
  const [exprDraft, setExprDraft] = useState<string | null>(null);
  const [intervalText, setIntervalText] = useState<string | null>(null);
  // 时/分/每月几号的本地草稿：与 interval 同模式，逐键不写 YAML、失焦才提交
  const [hourText, setHourText] = useState<string | null>(null);
  const [minuteText, setMinuteText] = useState<string | null>(null);
  const [monthdayText, setMonthdayText] = useState<string | null>(null);
  // 数字项的本地草稿：受控输入直接写 YAML 时，清空会写出 `key: ` 空标量，
  // 且「120」这类中间值会被逐键回写打断。草稿期间不写 YAML，失焦才提交。
  const [numberDrafts, setNumberDrafts] = useState<Record<string, string>>({});

  // F2：同步镜像最新 yamlContent + 保存重入锁。state 在 await 后是闭包旧值，
  // 拿它比对快照会把在途编辑误判为未变；ref 每次渲染同步，await 后读到的才是最新值。
  const yamlContentRef = useRef('');
  yamlContentRef.current = yamlContent;
  const savingRef = useRef(false);

  // dirty 全量派生：当前 YAML 与打开基线不同，或任一草稿非空（expr/interval/hour/
  // minute/monthday 未 flush 的输入同样算未保存），即 dirty。改回去会自动变干净。
  useEffect(() => {
    const derived = yamlContent !== baselineYaml
      || Object.keys(numberDrafts).length > 0
      || exprDraft !== null || intervalText !== null
      || hourText !== null || minuteText !== null || monthdayText !== null;
    setDirty(derived);
    onDirtyChange?.(derived);
  }, [yamlContent, baselineYaml, numberDrafts, exprDraft, intervalText, hourText, minuteText, monthdayText]);

  // r8frontviews-09 顺手防御：并发 loadConfig 只认最新 seq，慢的旧响应不覆盖新结果。
  const loadSeqRef = useRef(0);
  // 保存代次：save 开始递增并记在途基线 seq。被 save 作废的 load 在其 finally 里
  // seq 已不等，必须等 saving 结束才能清 loading——否则保存进行中误清会让重载按钮
  // 提前恢复；保存结束后由 save 的 finally 统一复位（见 handleSave finally）。
  const saveGenRef = useRef(0);
  const loadConfig = async (force = false) => {
    // load/save 互斥：保存进行中拒绝载入，避免慢载入覆盖在途保存的基线。
    if (savingRef.current) return;
    const seq = ++loadSeqRef.current;
    const genAtLoad = saveGenRef.current;
    setLoading(true);
    try {
      // force 用于「重载」按钮：client.ts 的短期缓存会被显式绕过，保证拿到磁盘最新值。
      const res = await getConfig(force ? { force: true } : undefined);
      if (seq !== loadSeqRef.current) return;
      // 测速地址缺省由后端 migrateConfig 在启动时补齐（见 ensureSpeedTestURL），
      // 前端不再重复处理，避免页面一打开就显示「未保存」。
      setYamlContent(res.content || '');
      setBaselineYaml(res.content || '');
      markDirty(false);
      // 重新载入时让「检测调度」回到按 YAML 反推，清掉用户手选的模式覆盖
      setPinnedMode(null);
      setExprDraft(null);
      setIntervalText(null);
      setHourText(null);
      setMinuteText(null);
      setMonthdayText(null);
      setNumberDrafts({});
    } catch (e: any) {
      if (seq !== loadSeqRef.current) return;
      showToast(`加载配置失败: ${e.message}`, true);
    } finally {
      // 仅当「本请求仍是 loadSeq 最新且保存代次未变」才清 loading：
      // 被 save 作废的旧 load 返回时 seq/gen 任一不符，绝不触碰 loading——
      // 保存收尾已统一复位时它不再挂起，保存收尾后新起的 load 其 loading
      // 也不会被这条旧 finally 误清。三序（save收尾<新load发起<旧load返回）以此成立。
      if (seq === loadSeqRef.current && genAtLoad === saveGenRef.current) setLoading(false);
    }
  };

  useEffect(() => {
    loadConfig();
  }, []);

  // 【修复 2026-11-30】重载前先确认，避免误点静默丢掉未保存的输入。
  //
  // 原按钮直接绑 loadConfig：它无条件 setYamlContent(res.content) 并 setDirty(false)，
  // 于是用户改了配置没保存、点一下「重载」想刷新看看 —— 所有改动无声消失、
  // 「有未保存的改动」标记也归零，用户会以为已经保存成功。
  const handleReload = async () => {
    if (dirty && !(await confirm({ title: '重载配置会丢弃未保存的改动', message: '磁盘上的配置会覆盖当前编辑内容，未保存的修改将无法恢复。', confirmLabel: '重载', danger: true }))) {
      return;
    }
    // 显式绕过 client.ts 的配置短缓存：重载就是要看磁盘上的最新内容。
    loadConfig(true);
  };

  // 保存前把在途数字草稿并进待提交内容：点保存时 blur 与 click 同批，
  // 闭包里的 yamlContent 还没有刚输入的数字，不 flush 会静默丢掉。
  const flushNumberDrafts = (content: string): string => {
    let out = content;
    for (const g of QUICK_GROUPS) {
      for (const it of g.items) {
        const draft = numberDrafts[it.key];
        if (it.type !== 'number' || draft === undefined) continue;
        const committed = resolveNumberCommit(draft, readYamlValue(out, it.key), it.fallback ?? '0');
        if (committed !== null) out = writeYamlValue(out, it.key, committed, 'number');
      }
    }
    return out;
  };

  const handleSave = async () => {
    // 保存前先把三处本地草稿 flush 进 yamlContent：草稿不提交的话会直接存旧值。
    // 任一草稿不合法就拦住不发请求，避免静默丢改动。
    let content = flushNumberDrafts(yamlContent);
    if (Object.keys(numberDrafts).length > 0) {
      if (content !== yamlContent) setYamlContent(content);
      setNumberDrafts({});
    }
    const needFlush = exprDraft !== null || intervalText !== null || hourText !== null || minuteText !== null || monthdayText !== null;
    if (needFlush) {
      if (schedule.mode === 'custom' && exprDraft !== null) {
        const v = exprDraft.trim();
        if (!v || !isValidCron(v)) {
          showToast('自定义表达式格式不对，未保存；请修正后再点保存', true);
          return;
        }
        content = writeYamlValue(content, 'cron-expression', v, 'text');
        setYamlContent(content);
        setExprDraft(null);
      }
      if (schedule.mode === 'interval' && intervalText !== null) {
        const raw = intervalText.trim();
        const v = raw === '' ? NaN : parseInt(raw, 10);
        if (Number.isNaN(v)) {
          showToast('检测间隔不是数字，未保存；请修正后再点保存', true);
          return;
        }
        const iv = Math.max(MIN_INTERVAL_MINUTES, v);
        content = writeYamlValue(writeYamlValue(content, 'cron-expression', '', 'text'), 'check-interval', String(iv), 'number');
        setYamlContent(content);
        setIntervalText(null);
      }
      if (schedule.mode === 'daily' || schedule.mode === 'weekly' || schedule.mode === 'monthly') {
        const flushNum = (text: string | null, fallback: number, min: number, max: number, label: string): number | null => {
          if (text === null) return fallback;
          const raw = text.trim();
          if (raw === '') return fallback;
          const v = parseInt(raw, 10);
          if (Number.isNaN(v) || !/^\d+$/.test(raw)) {
            showToast(`${label}不是合法数字，未保存；请修正后再点保存`, true);
            return null;
          }
          if (v < min || v > max) {
            showToast(`${label}超出 ${min}-${max}，未保存；请修正后再点保存`, true);
            return null;
          }
          return v;
        };
        const h = flushNum(hourText, schedule.hour, 0, 23, '时');
        if (h === null) return;
        const m = flushNum(minuteText, schedule.minute, 0, 59, '分');
        if (m === null) return;
        const md = flushNum(monthdayText, schedule.monthday, 1, 31, '每月几号');
        if (md === null) return;
        if (hourText !== null || minuteText !== null || monthdayText !== null) {
          const next: ScheduleState = { ...schedule, hour: h, minute: m, monthday: md };
          content = writeYamlValue(content, 'cron-expression', toCron(next).trim(), 'text');
          setYamlContent(content);
          setHourText(null);
          setMinuteText(null);
          setMonthdayText(null);
        }
      }
    }
    // F2：同步重入锁。此处之前 flush 全是同步代码（校验失败的 return 都在锁外），
    // 锁只罩 await 段——双击的第二下必在第一下抵达 await 之后才进来，正好被挡。
    if (savingRef.current) return;
    savingRef.current = true;
    // save 开始记下当时的 loadSeq 基线：收尾复位 loading 时据此确认期间没有
    // 新一轮 load 被发起（loadSeq 未再变化才由本次收尾负责复位，不误清新 load）。
    const loadSeqAtSave = loadSeqRef.current;
    // save 开始先递增 loadSeq 作废任何在途 load：即便 load 入口已拦，竞速窗口里的
    // 慢响应回来也因 seq 不符直接丢弃，不会覆盖保存刚定的基线。
    loadSeqRef.current++;
    saveGenRef.current++;
    setSaving(true);
    // r8frontviews-06：记已发快照，成功后仅当当前 yamlContent 仍等于快照才回写，
    // 否则只更新 baseline 保留在途编辑并保持 dirty（dirty 由 effect 派生）。
    // F2：比对必须读 yamlContentRef（最新值），不能读闭包里的 yamlContent（发起时旧值）。
    const sentSnapshot = content;
    try {
      await saveConfig(content);
      setBaselineYaml(sentSnapshot);
      if (yamlContentRef.current === sentSnapshot) {
        setYamlContent(sentSnapshot);
        markDirty(false);
      }
      // 草稿不在此清：保存前 flush 已把提交用的草稿落进 snapshot；
      // await 期间新建的草稿（逐字输入 cron 等）不是本次提交的内容，
      // 清掉等于丢在途编辑，保留它并由 dirty 派生 effect 报未保存。
      showToast("配置文件已成功保存并即时热重载");
    } catch (e: any) {
      showToast(`保存失败: ${e.message}`, true);
    } finally {
      savingRef.current = false;
      setSaving(false);
      // 被本次 save 作废的在途 load 其 finally 不再清 loading（seq/gen 不符），
      // 这里在保存收尾时统一复位，保证 loading 最终为 false（保存后重载按钮恢复）。
      // 仅当 loadSeq 停在 save 开始递增后的基线（loadSeqAtSave+1）时才复位：
      // 期间若已起新一轮 load（seq 再次变化），loading 已由新请求接管，不误清。
      if (loadSeqRef.current === loadSeqAtSave + 1) setLoading(false);
    }
  };

  // 常用项改动：直接改 YAML 文本，保持单一数据源
  const updateQuick = (s: QuickSetting, value: string) => {
    setYamlContent(prev => writeYamlValue(prev, s.key, value, s.type));
    markDirty(true);
  };

  // 输入即分流：数字项只落本地草稿（清空不能写 `key: ` 空标量），其余照旧直写 YAML。
  const changeQuick = (item: QuickSetting, value: string) => {
    if (item.type === 'number') {
      setNumberDrafts((d) => ({ ...d, [item.key]: value }));
      return;
    }
    updateQuick(item, value);
  };

  // 数字项失焦提交：空草稿保留旧值；旧值本身也为空时才写该项默认值。
  const commitQuickNumber = (item: QuickSetting) => {
    const draft = numberDrafts[item.key];
    if (draft === undefined) return;
    setNumberDrafts((d) => {
      const next = { ...d };
      delete next[item.key];
      return next;
    });
    const committed = resolveNumberCommit(draft, readYamlValue(yamlContent, item.key), item.fallback ?? '0');
    if (committed !== null) updateQuick(item, committed);
  };

  // 把配置键转成稳定的 DOM id，让 label 与控件通过 htmlFor 关联
  const fieldId = (key: string) => `cfg-${key}`;

  // 预计算各常用项的当前值（避免每次渲染扫描全文本）
  const quickValues = useMemo(() => {
    const out: Record<string, string> = {};
    for (const g of QUICK_GROUPS) {
      for (const it of g.items) {
        out[it.key] = readYamlValue(yamlContent, it.key);
      }
    }
    return out;
  }, [yamlContent]);

  // 调度状态由 YAML 反推得到，每次 YAML 变更即重算，保持单一数据源。
  const parsedSchedule = useMemo(
    () => parseSchedule(readYamlValue(yamlContent, 'cron-expression'), readYamlValue(yamlContent, 'check-interval')),
    [yamlContent],
  );

  // 模式是纯 UI 概念：同一串 cron（如 0 2 * * *）既可以是「每天」也可以是「自定义表达式」，
  // YAML 里无法区分。用户手动选过模式后，用本地状态压住反推结果，避免选完立刻被弹回去。
  // 重载配置时清空，让反推结果重新接管。
  const [pinnedMode, setPinnedMode] = useState<ScheduleMode | null>(null);
  const schedule = useMemo(() => {
    if (!pinnedMode) return parsedSchedule;
    // 切到自定义模式时，把当前 cron 原文带入 expr，避免空串被判成格式错误。
    if (pinnedMode === 'custom' && !parsedSchedule.expr) {
      return { ...parsedSchedule, mode: pinnedMode, expr: readYamlValue(yamlContent, 'cron-expression') };
    }
    return { ...parsedSchedule, mode: pinnedMode };
  }, [parsedSchedule, pinnedMode, yamlContent]);

  // applySchedule 把控件状态写回两个字段：
  //   - 时刻类：只写 cron，check-interval 刻意保留不清理。cron 非空时它本就不生效
  //     （后端 setTimer 优先 cron），而保留原值能让用户切回间隔模式时恢复自己原来的间隔，
  //     不必重新填一遍；若手工在进阶编辑器里清空 cron，这份间隔就是接下来要用的值。
  //   - 间隔类：清空 cron，写 check-interval
  const applySchedule = (next: ScheduleState) => {
    setYamlContent(prev => {
      const cron = toCron(next).trim();
      let out = writeYamlValue(prev, 'cron-expression', cron, 'text');
      if (!cron) {
        out = writeYamlValue(out, 'check-interval', String(next.intervalMinutes), 'number');
      }
      return out;
    });
    markDirty(true);
  };

  // 自定义模式显示草稿；没有草稿时显示 YAML 里的原文
  const exprText = schedule.mode === 'custom' ? (exprDraft ?? schedule.expr) : '';
  const exprValid = schedule.mode !== 'custom' || isValidCron(exprText);

  // 失焦才提交草稿：一次只改 cron-expression 这一行，其余行逐字节不动。
  const commitExprDraft = () => {
    if (exprDraft === null || schedule.mode !== 'custom') return;
    const v = exprDraft.trim();
    if (!v) {
      // 空串不写盘：写 cron='' 会顺手切到间隔模式，等于替用户改了调度方式
      setExprDraft(null);
      showToast('表达式留空不会启用定时调度，已保留原来的值', true);
      return;
    }
    if (!isValidCron(v)) return; // 保留草稿，界面已显示格式错误
    setYamlContent(prev => writeYamlValue(prev, 'cron-expression', v, 'text'));
    markDirty(true);
    setExprDraft(null);
  };

  // 触屏软键盘弹出时，聚焦的控件滚到可视区中间，不被键盘遮住。
  return (
    <div
      className="config-view"
      onFocusCapture={(e) => {
        const t = e.target as HTMLElement;
        if (t.matches('input, textarea, select')) t.scrollIntoView({ block: 'center', behavior: 'smooth' });
      }}
      style={{ display: 'flex', flexDirection: 'column', gap: '20px' }}
    >
      {/* 顶部操作条 */}
      <div style={{
        padding: '16px 20px',
        background: 'var(--surface-2)',
        border: '1px solid var(--border)',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'space-between',
        flexWrap: 'wrap',
        gap: '12px'
      }}>
        <div>
          <h2 style={{ fontSize: '18px', fontWeight: 500, color: 'var(--text-primary)' }}>
            设置
          </h2>
          <p style={{ fontSize: '13px', color: 'var(--text-secondary)', marginTop: '2px' }}>
            常用项直接修改，进阶项展开底层配置编辑。所有改动点「保存」后立即生效。
          </p>
        </div>

        <div style={{ display: 'flex', gap: '8px', alignItems: 'center' }}>
          {dirty && <span style={{ fontSize: '12px', color: 'var(--warning, #d97706)' }}>有未保存的改动</span>}
          <button onClick={handleReload} className="btn-ghost" disabled={loading}>
            <RefreshCw size={13} aria-hidden="true" className={loading ? "animate-spin" : ""} /> 重载
          </button>
          <button onClick={handleSave} className="btn-primary" disabled={saving || (!dirty && exprDraft === null && intervalText === null && hourText === null && minuteText === null && monthdayText === null)}>
            <Save size={13} /> {saving ? "保存中..." : "保存配置"}
          </button>
        </div>
      </div>

      {/* 常用设置表单 */}
      {QUICK_GROUPS.map(group => (
        <div key={group.title} style={{
          background: 'var(--surface-2)',
          border: '1px solid var(--border)',
          padding: '18px 20px'
        }}>
          <div style={{
            display: 'flex',
            alignItems: 'center',
            gap: '8px',
            marginBottom: '14px',
            paddingBottom: '10px',
            borderBottom: '1px solid var(--border)'
          }}>
            <Settings size={15} style={{ color: 'var(--text-secondary)' }} />
            <span style={{ fontSize: '14px', fontWeight: 500, color: 'var(--text-primary)' }}>{group.title}</span>
          </div>

          <div style={{
            display: 'grid',
            /* min(320px, 100%) 保证 280px 视口下轨道不会被 320px 的最小值撑破 */
            gridTemplateColumns: 'repeat(auto-fit, minmax(min(320px, 100%), 1fr))',
            gap: '16px'
          }}>
            {group.items.map(item => {
              const raw = quickValues[item.key] ?? '';
              return (
                <div key={item.key} style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '2px', fontSize: '13px', color: 'var(--text-primary)' }}>
                    {/* label 的 for 只对 input/select/textarea 生效，指向 button 时关联无效，
                        读屏只剩「已开启」三个字、认不出是哪个配置项；布尔项改用 aria-labelledby。 */}
                    {item.type === 'boolean' ? (
                      <span id={`${fieldId(item.key)}-label`} style={{ cursor: 'default' }}>
                        {item.label}
                      </span>
                    ) : (
                      <label htmlFor={fieldId(item.key)} style={{ cursor: 'default' }}>
                        {item.label}
                      </label>
                    )}
                    {item.unit && <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>({item.unit})</span>}
                    <InfoTooltip title={item.label} text={item.text} hint={item.hint} />
                  </div>

                  {item.type === 'boolean' ? (
                    <button
                      id={fieldId(item.key)}
                      aria-labelledby={`${fieldId(item.key)}-label`}
                      aria-pressed={raw === 'true'}
                      onClick={() => updateQuick(item, raw === 'true' ? 'false' : 'true')}
                      style={{
                        alignSelf: 'flex-start',
                        padding: '5px 14px',
                        fontSize: '12px',
                        border: '1px solid var(--border)',
                        // 实心底配白字必须用中性主色：--accent 在深色主题是亮蓝，
                        // 作实心底时白字只有 3.2:1；--btn-primary-* 两套主题都是 21:1。
                        background: raw === 'true' ? 'var(--btn-primary-bg)' : 'var(--surface-1)',
                        color: raw === 'true' ? 'var(--btn-primary-fg)' : 'var(--text-secondary)',
                        cursor: 'pointer'
                      }}
                    >
                      {raw === 'true' ? '已开启' : '已关闭'}
                    </button>
                  ) : (
                    <>
                      <input
                        id={fieldId(item.key)}
                        type={item.type === 'number' ? 'number' : 'text'}
                        aria-label={item.label ?? item.key}
                        value={item.type === 'number' ? (numberDrafts[item.key] ?? raw) : raw}
                        onChange={(e) => changeQuick(item, e.target.value)}
                        onBlur={item.type === 'number' ? () => commitQuickNumber(item) : undefined}
                        placeholder={item.key === 'speed-test-url' ? '留空表示关闭测速' : undefined}
                        style={{
                          padding: '7px 10px',
                          fontSize: '13px',
                          fontFamily: 'var(--font-mono)',
                          border: '1px solid var(--border)',
                          background: 'var(--surface-1)',
                          color: 'var(--text-primary)'
                        }}
                      />
                      {item.key === 'speed-test-url' && raw.trim() === '' && (
                        // 留空会关闭整组测速，这里给一个直接用内置地址的入口。
                        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                          <button
                            type="button"
                            onClick={() => updateQuick(item, 'random')}
                            style={{
                              padding: '3px 10px', fontSize: '11px', cursor: 'pointer',
                              border: '1px solid var(--border)', background: 'var(--surface-1)',
                              color: 'var(--text-primary)',
                            }}
                          >
                            使用内置测速地址
                          </button>
                          <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>
                            当前留空，所有组的测速都会关闭
                          </span>
                        </div>
                      )}
                    </>
                  )}
                </div>
              );
            })}
            {group.title === '服务与访问' && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '2px', fontSize: '13px', color: 'var(--text-primary)' }}>
                  <span>当前访问地址</span>
                  <InfoTooltip
                    title="当前访问地址"
                    text="由浏览器自动识别，订阅直链和分享链接都按它生成。"
                    hint="后台自己拉组间引用时走 127.0.0.1 加监听端口，不经过这个域名。"
                  />
                </div>
                <span style={{ padding: '7px 10px', fontSize: '13px', fontFamily: 'var(--font-mono)', border: '1px solid var(--border)', background: 'var(--surface-0)', color: 'var(--text-primary)', wordBreak: 'break-all' }}>
                  {window.location.origin}
                </span>
              </div>
            )}
            {group.title === '调度与订阅' && (
              <div style={{ gridColumn: '1 / -1', display: 'flex', flexDirection: 'column', gap: '10px', borderTop: '1px solid var(--border)', paddingTop: '14px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '2px', fontSize: '13px', color: 'var(--text-primary)' }}>
                  <span>检测调度</span>
                  <InfoTooltip
                    title="检测调度"
                    text="选一种调度方式：按时刻表在固定钟点跑，或按固定间隔循环跑。两者互斥，同一时间只生效一个。"
                    hint="时刻按容器时区（当前 TZ=Asia/Shanghai）计算，填 2 点就是本地凌晨 2 点。"
                  />
                </div>

                {/* 方式选择 */}
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                  {([
                    ['daily', '每天'],
                    ['weekly', '每周某天'],
                    ['monthly', '每月某号'],
                    ['interval', '固定间隔'],
                    ['custom', '自定义表达式'],
                  ] as const).map(([mode, label]) => {
                    const sel = schedule.mode === mode;
                    return (
                      <button
                        key={mode}
                        type="button"
                        aria-pressed={sel}
                        onClick={() => {
                          // 切到自定义只是换一种编辑视图，不能立刻写 YAML：
                          // 此刻 schedule.expr 还是空串，写进去会把已配好的 cron 清掉。
                          if (mode === 'custom') {
                            setPinnedMode('custom');
                            setIntervalText(null); setHourText(null); setMinuteText(null); setMonthdayText(null);
                            return;
                          }
                          setPinnedMode(mode);
                          // 切走时丢掉自定义草稿，内容以 YAML 为准，避免旧草稿盖回来
                          setExprDraft(null); setIntervalText(null); setHourText(null); setMinuteText(null); setMonthdayText(null);
                          applySchedule({ ...schedule, mode });
                        }}
                        style={{
                          padding: '4px 10px', fontSize: '12px', cursor: 'pointer',
                          border: sel ? '1px solid var(--border-black)' : '1px solid var(--border)',
                          background: sel ? 'var(--btn-primary-bg)' : 'var(--surface-1)',
                          color: sel ? 'var(--btn-primary-fg)' : 'var(--text-secondary)',
                        }}
                      >
                        {label}
                      </button>
                    );
                  })}
                </div>

                {/* 时刻类：时 + 分（每周/每月再带选择器） */}
                {(schedule.mode === 'daily' || schedule.mode === 'weekly' || schedule.mode === 'monthly') && (
                  <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '8px', fontSize: '13px' }}>
                    {schedule.mode === 'weekly' && (
                      <label style={{ display: 'flex', alignItems: 'center', gap: '4px' }}>
                        <span style={{ color: 'var(--text-secondary)' }}>星期</span>
                        <select
                          value={schedule.weekday}
                          onChange={(e) => applySchedule({ ...schedule, weekday: parseInt(e.target.value, 10) })}
                          style={{ padding: '5px 8px', fontSize: '13px', border: '1px solid var(--border)', background: 'var(--surface-1)', color: 'var(--text-primary)' }}
                        >
                          {WEEKDAY_LABELS.map((n, i) => (
                            <option key={n} value={i + 1}>{n}</option>
                          ))}
                        </select>
                      </label>
                    )}

                    {schedule.mode === 'monthly' && (
                      <label style={{ display: 'flex', alignItems: 'center', gap: '4px' }}>
                        <span style={{ color: 'var(--text-secondary)' }}>每月</span>
                        <input
                          type="text" inputMode="numeric"
                          value={monthdayText ?? String(schedule.monthday)}
                          onChange={(e) => setMonthdayText(e.target.value)}
                          onBlur={() => {
                            const raw = (monthdayText ?? '').trim();
                            setMonthdayText(null);
                            if (raw === '') return;
                            const v = parseInt(raw, 10);
                            if (Number.isNaN(v) || !/^\d+$/.test(raw)) {
                              showToast('每月几号不是合法数字，已保留原来的值', true);
                              return;
                            }
                            if (v < 1 || v > 31) {
                              showToast('每月几号只能填 1-31，已保留原来的值', true);
                              return;
                            }
                            applySchedule({ ...schedule, monthday: v });
                          }}
                          style={{ width: '64px', padding: '5px 8px', fontSize: '13px', fontFamily: 'var(--font-mono)', border: '1px solid var(--border)', background: 'var(--surface-1)', color: 'var(--text-primary)' }}
                        />
                        <span style={{ color: 'var(--text-secondary)' }}>号</span>
                      </label>
                    )}

                    <label style={{ display: 'flex', alignItems: 'center', gap: '4px' }}>
                      <span style={{ color: 'var(--text-secondary)' }}>时</span>
                      <input
                        type="text" inputMode="numeric"
                        value={hourText ?? String(schedule.hour)}
                        onChange={(e) => setHourText(e.target.value)}
                        onBlur={() => {
                          const raw = (hourText ?? '').trim();
                          setHourText(null);
                          if (raw === '') return;
                          const v = parseInt(raw, 10);
                          if (Number.isNaN(v) || !/^\d+$/.test(raw)) {
                            showToast('时不是合法数字，已保留原来的值', true);
                            return;
                          }
                          if (v < 0 || v > 23) {
                            showToast('时只能填 0-23，已保留原来的值', true);
                            return;
                          }
                          applySchedule({ ...schedule, hour: v });
                        }}
                        style={{ width: '64px', padding: '5px 8px', fontSize: '13px', fontFamily: 'var(--font-mono)', border: '1px solid var(--border)', background: 'var(--surface-1)', color: 'var(--text-primary)' }}
                      />
                    </label>

                    <label style={{ display: 'flex', alignItems: 'center', gap: '4px' }}>
                      <span style={{ color: 'var(--text-secondary)' }}>分</span>
                      <input
                        type="text" inputMode="numeric"
                        value={minuteText ?? String(schedule.minute)}
                        onChange={(e) => setMinuteText(e.target.value)}
                        onBlur={() => {
                          const raw = (minuteText ?? '').trim();
                          setMinuteText(null);
                          if (raw === '') return;
                          const v = parseInt(raw, 10);
                          if (Number.isNaN(v) || !/^\d+$/.test(raw)) {
                            showToast('分不是合法数字，已保留原来的值', true);
                            return;
                          }
                          if (v < 0 || v > 59) {
                            showToast('分只能填 0-59，已保留原来的值', true);
                            return;
                          }
                          applySchedule({ ...schedule, minute: v });
                        }}
                        style={{ width: '64px', padding: '5px 8px', fontSize: '13px', fontFamily: 'var(--font-mono)', border: '1px solid var(--border)', background: 'var(--surface-1)', color: 'var(--text-primary)' }}
                      />
                    </label>
                  </div>
                )}

                {/* 间隔类：分钟数 */}
                {schedule.mode === 'interval' && (
                  <label style={{ display: 'flex', alignItems: 'center', gap: '6px', fontSize: '13px' }}>
                    <span style={{ color: 'var(--text-secondary)' }}>每隔</span>
                    {/* 不用原生 number 钳制：受控 input 每键回写会把「120」变成 60 → 602 */}
                    <input
                      type="text" inputMode="numeric" pattern="[0-9]*"
                      value={intervalText ?? String(schedule.intervalMinutes)}
                      onChange={(e) => setIntervalText(e.target.value)}
                      onBlur={() => {
                        const raw = (intervalText ?? '').trim();
                        setIntervalText(null);
                        if (raw === '') return; // 清空保留当前生效值
                        const v = parseInt(raw, 10);
                        if (Number.isNaN(v)) return;
                        if (v < MIN_INTERVAL_MINUTES) {
                          showToast(`检测间隔最小 ${MIN_INTERVAL_MINUTES} 分钟，已按 ${MIN_INTERVAL_MINUTES} 分钟设置`, true);
                          applySchedule({ ...schedule, intervalMinutes: MIN_INTERVAL_MINUTES });
                          return;
                        }
                        applySchedule({ ...schedule, intervalMinutes: v });
                      }}
                      style={{ width: '96px', padding: '5px 8px', fontSize: '13px', fontFamily: 'var(--font-mono)', border: '1px solid var(--border)', background: 'var(--surface-1)', color: 'var(--text-primary)' }}
                    />
                    <span style={{ color: 'var(--text-secondary)' }}>分钟跑一次</span>
                    <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>最少 {MIN_INTERVAL_MINUTES} 分钟</span>
                  </label>
                )}

                {/* 自定义类：原样编辑表达式 */}
                {schedule.mode === 'custom' && (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                    <input
                      type="text"
                      value={exprText}
                      aria-label="自定义 cron 表达式"
                      aria-invalid={!exprValid}
                      onChange={(e) => setExprDraft(e.target.value)}
                      onBlur={commitExprDraft}
                      placeholder="0 2 * * *"
                      style={{
                        padding: '7px 10px', fontSize: '13px', fontFamily: 'var(--font-mono)',
                        border: '1px solid ' + (exprValid ? 'var(--border)' : 'var(--danger, #dc2626)'),
                        background: 'var(--surface-1)', color: 'var(--text-primary)',
                      }}
                    />
                    <span style={{ fontSize: '11px', color: exprValid ? 'var(--text-secondary)' : 'var(--danger, #dc2626)' }}>
                      {exprValid
                        ? '支持标准 5 字段，或带秒的 6 字段；字段依次为 分 时 日 月 周（6 字段时最前多一个 秒）。'
                        : '表达式格式不对：需要 5 个或 6 个字段，用空格分隔。例如 0 2 * * * 表示每天凌晨 2 点。'}
                    </span>
                  </div>
                )}

                {/* 当前生效值预览，让人看清最终写进配置的是什么 */}
                <div style={{ fontSize: '11px', fontFamily: 'var(--font-mono)', color: 'var(--text-secondary)' }}>
                  {toCron(schedule)
                    ? `cron-expression = ${toCron(schedule)}`
                    : `check-interval = ${schedule.intervalMinutes}（cron-expression 留空）`}
                </div>
              </div>
            )}
          </div>
        </div>
      ))}

      {/* 进阶：YAML 编辑器折叠区 */}
      <div style={{
        background: 'var(--surface-2)',
        border: '1px solid var(--border)',
        display: 'flex',
        flexDirection: 'column'
      }}>
        <button
          onClick={() => setShowAdvanced(v => !v)}
          style={{
            padding: '12px 16px',
            background: 'var(--surface-1)',
            border: 'none',
            borderBottom: showAdvanced ? '1px solid var(--border)' : 'none',
            display: 'flex',
            alignItems: 'center',
            gap: '8px',
            fontSize: '13px',
            color: 'var(--text-secondary)',
            cursor: 'pointer',
            textAlign: 'left'
          }}
        >
          {showAdvanced ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}
          <Code2 size={14} aria-hidden="true" />
          <span>进阶：直接编辑 config.yaml</span>
          <span style={{ fontSize: '11px', opacity: 0.7 }}>（全部 {yamlContent.split('\n').length} 行）</span>
        </button>

        {showAdvanced && (
          <textarea
            rows={26}
            aria-label="直接编辑 config.yaml 内容"
            value={yamlContent}
            onChange={(e) => { setYamlContent(e.target.value); markDirty(true); }}
            spellCheck={false}
            style={{
              width: '100%',
              boxSizing: 'border-box',
              fontFamily: 'var(--font-mono)',
              fontSize: '13px',
              lineHeight: '1.6',
              padding: '16px',
              border: 'none',
              background: 'var(--surface-1)',
              color: 'var(--text-primary)',
              resize: 'vertical'
            }}
          />
        )}
      </div>

      {/* compact 专用吸底保存条：滚到页面任何位置都能保存，
          位置在底部标签栏之上，并避开手势条。宽屏由 CSS 隐藏。 */}
      <div className="config-save-fixed">
        {dirty && <span style={{ fontSize: '11px', color: 'var(--warning, #d97706)' }}>未保存</span>}
        <button onClick={handleReload} className="btn-ghost" disabled={loading}>重载</button>
        <button
          onClick={handleSave}
          className="btn-primary"
          disabled={saving || (!dirty && exprDraft === null && intervalText === null && hourText === null && minuteText === null && monthdayText === null)}
        >
          {saving ? '保存中...' : '保存配置'}
        </button>
      </div>
    </div>
  );
};

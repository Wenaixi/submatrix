// API Client for SubMatrix Go Core
// 会话凭据完全由服务端下发的 HttpOnly Cookie 承载，前端不持有任何密钥。
// 这样即使 XSS 执行，它也无法读取 HttpOnly Cookie，会话不会被直接窃取。

// onUnauthorized 是全局 401 回调：任何 API 请求遇到鉴权失败都会触发。
// 处理收拢到一处，避免各视图各自处理导致行为不一致。
let onUnauthorized: (() => void) | null = null;
export function setUnauthorizedHandler(fn: (() => void) | null) {
  onUnauthorized = fn;
}

// 单请求超时上限。
//
// 没有超时的话，一个挂起的连接永不 settle：调用方的 await 不返回，
// 「保存配置」的同步重入锁 finally 永不执行，按钮会永久停在「正在保存」。
// 本仓接口都是小 JSON（检测进度走轮询，不在单个请求里等），15 秒足够。
const REQUEST_TIMEOUT_MS = 15000;

export interface ApiRequestOptions extends RequestInit {
  /** 本次请求的超时上限（毫秒）；未传走默认 15 秒。 */
  timeoutMs?: number;
}

export async function apiRequest<T = any>(endpoint: string, options: ApiRequestOptions = {}): Promise<T> {
  const headers = new Headers(options.headers || {});
  if (!headers.has("Content-Type") && options.body && typeof options.body === "string") {
    headers.set("Content-Type", "application/json");
  }

  // 超时与调用方 signal 合并：此前 options.signal 存在时内部 controller
  // 被完全旁路，超时形同虚设。优先用原生 AbortSignal.any，旧内核回退手动转发。
  const timeoutMs = options.timeoutMs ?? REQUEST_TIMEOUT_MS;
  const controller = new AbortController();
  let timedOut = false;
  const timer = setTimeout(() => { timedOut = true; controller.abort(); }, timeoutMs);
  const signals: AbortSignal[] = options.signal ? [options.signal, controller.signal] : [controller.signal];
  let signal: AbortSignal;
  let cleanupForward: () => void = () => {};
  const anyFn = (AbortSignal as any).any;
  if (typeof anyFn === "function") {
    signal = anyFn(signals);
  } else {
    const combined = new AbortController();
    const forward = () => combined.abort();
    for (const s of signals) {
      if (s.aborted) combined.abort();
      else s.addEventListener("abort", forward, { once: true });
    }
    signal = combined.signal;
    cleanupForward = () => { for (const s of signals) s.removeEventListener("abort", forward); };
  }
  // 同源请求会自动携带 Cookie；显式写 credentials 是为了将来改成跨域部署时不会静默失效。
  // 定时器必须活到响应体读完（res.text()/json()）才清：此前在 fetch 返回头时就清，
  // 正文缓慢到达时没有任何超时保护。
  try {
    const res = await fetch(endpoint, {
      ...options,
      headers,
      credentials: "same-origin",
      signal,
    });
    if (res.status === 401) {
      // 交给全局回调（跳转登录页），同时仍抛错让调用方可以中断自己的后续逻辑
      if (onUnauthorized) onUnauthorized();
      throw new Error("UNAUTHORIZED");
    }
    if (!res.ok) {
      // 必须先把响应体整体读一次再尝试按 JSON 解析。
      //
      // 此前是 `try { await res.json() } catch { await res.text() }`：res.json()
      // 失败时 body stream 已经被消费掉，此后的 res.text() 通常只拿到空串，
      // 于是用户看到的是「HTTP 502」这种无信息量的提示，反代返回的真实错误
      // （往往是一段 HTML 或纯文本）被丢弃。极端情况下 res.text() 自身抛错
      // 还会逃逸到调用方。
      let errText = "";
      try {
        const body = await res.text();
        try {
          const errJson = JSON.parse(body);
          errText = errJson.error || errJson.message || "";
        } catch {
          errText = body;
        }
      } catch (bodyErr: any) {
        // 超时已触发时正文可能读到一半被 abort：透传给外层转「请求超时」，
        // 不能吞掉后误报成 HTTP 状态码（502 等）。
        if (timedOut || (bodyErr && bodyErr.name === "AbortError")) throw bodyErr;
        errText = "";
      }
      throw new Error(errText || res.statusText || `HTTP ${res.status}`);
    }
    const text = await res.text();
    if (!text) return null as T;
    try {
      return JSON.parse(text) as T;
    } catch {
      // 与错误路径同口径：成功状态但正文不是合法 JSON（多为代理返回 HTML 错误页）时，
      // 给出可读提示而不是把裸 SyntaxError 抛给调用方当业务错误展示。
      throw new Error("服务器返回了无法解析的响应，请稍后重试");
    }
  } catch (e: any) {
    if (e && e.name === "AbortError" && timedOut) throw new Error("请求超时，请稍后重试");
    throw e;
  } finally {
    clearTimeout(timer);
    cleanupForward();
  }
}

// 1. 状态遥测
export interface TelemetryStatus {
  checking: boolean;
  fetching: boolean;
  stepName: string;
  proxyCount: number;
  processed: number;
  available: number;
  progress: number;
  eta: number;
  lastCheck?: {
    time: string;
    duration: number;
    total: number;
    available: number;
    traffic: number;
  };
}

export const getStatus = () => apiRequest<TelemetryStatus>("/api/status");
export const triggerCheck = () => apiRequest<{ message: string }>("/api/trigger-check", { method: "POST" });
export const triggerGroupCheck = (name: string) => apiRequest<{ message: string; group: string }>(`/api/groups/${encodeURIComponent(name)}/check`, { method: "POST" });
export const forceClose = () => apiRequest<{ message: string }>("/api/force-close", { method: "POST" });

// 2. 分组管理
export interface GroupItem {
  Name: string;
  Remark?: string;
  Enabled?: boolean;
  CheckAlive?: boolean | null;
  CheckSpeed?: boolean | null;
  MinSpeed?: number | null;
  MediaCheck?: boolean | null;
  DropOnFail?: boolean | null;
  OverwriteURL?: string;
  Timeout?: number;
  URLs?: string[];
  LocalContent?: string;
  Proxy?: string;
  FetchProxy?: string | null;
  FilterProtocols?: string[];
  RulePreset?: string;
  SuccessLimit?: number | null;
  DownloadMB?: number | null;
  DownloadTimeout?: number | null;
  MediaCheckTimeout?: number | null;
  EnhancedTag?: boolean | null;
  NodePrefix?: string;
  // 节点名后缀：与 node-prefix 对称，只影响节点名，留空即不加
  Suffix?: string;
  // 统一命名：同组节点共用一个基础名，序号自动追加
  UnifyName?: boolean | null;
  ISPCheck?: boolean | null;
  ISPMode?: string | null;
  /** 本轮是否并入上一轮的历史节点池（默认开启） */
  UseHistoryResult?: boolean | null;
  // 有序节点名块列表：块放在哪，产物就落在名字的哪个位置
  NameBlocks?: Array<{ type: string; text?: string }>;
  // 块之间的分隔符：null/undefined 继承全局，"" 显式不使用分隔符
  Separator?: string | null;
  // 每组规则覆盖：providers 按名浅合并，rules 非空整段替换
  RuleOverrides?: { providers?: Record<string, Record<string, unknown>>; rules?: string[] } | null;
  // 健全容错兼容字段
  name?: string;
  remark?: string;
  enabled?: boolean;
  check_alive?: boolean;
  checkAlive?: boolean;
  check_speed?: boolean;
  checkSpeed?: boolean;
  min_speed?: number | null;
  minSpeed?: number | null;
  media_check?: boolean;
  mediaCheck?: boolean;
  drop_on_fail?: boolean;
  dropOnFail?: boolean;
  overwrite_url?: string;
  overwriteUrl?: string;
  timeout?: number;
  urls?: string[];
  local_content?: string;
  localContent?: string;
  proxy?: string;
  fetch_proxy?: string | null;
  fetchProxy?: string | null;
  filter_protocols?: string[];
  filterProtocols?: string[];
  rule_preset?: string;
  rulePreset?: string;
  rule_overrides?: { providers?: Record<string, Record<string, unknown>>; rules?: string[] } | null;
  ruleOverrides?: { providers?: Record<string, Record<string, unknown>>; rules?: string[] } | null;
  success_limit?: number | null;
  successLimit?: number | null;
  download_mb?: number | null;
  download_timeout?: number | null;
  media_check_timeout?: number | null;
  downloadMB?: number | null;
  downloadTimeout?: number | null;
  mediaCheckTimeout?: number | null;
  enhanced_tag?: boolean;
  enhancedTag?: boolean;
  node_prefix?: string | null;
  suffix?: string;
  unify_name?: boolean | null;
  unifyName?: boolean | null;
  nodePrefix?: string;
  isp_check?: boolean;
  ispMode?: string | null;
  use_history_result?: boolean | null;
  useHistoryResult?: boolean | null;
  isp_mode?: string | null;
  ispCheck?: boolean;
  name_blocks?: Array<{ type: string; text?: string }>;
  nameBlocks?: Array<{ type: string; text?: string }>;
  separator?: string | null;
  priority?: number;
  Priority?: number;
}

/** 旧配置只写全局 sub-urls 时，后端合成的只读 default 组事实（不在 groups 数组内）。 */
export interface LegacyDefaultInfo {
  present: boolean;
  name?: string;
  source?: string;
}

export interface GroupsResponse {
  groups: GroupItem[];
  listenPort: string;
  legacyDefault?: LegacyDefaultInfo;
}

export interface LegacyMigrationResponse {
  ok: boolean;
  pending: boolean;
  message: string;
}

export const getGroups = () => apiRequest<GroupsResponse>("/api/groups");
export const migrateLegacyDefault = () =>
  apiRequest<LegacyMigrationResponse>('/api/groups/migrate-legacy', { method: 'POST' });
/**
 * 组名变更清单：显式告诉后端「哪个组改成了哪个组」。
 * 后端不自行推断——删 A 加 B 与把 A 改名为 B 在数据上同形，
 * 猜错会把 A 的默认分享改挂到无关的 B 上。
 */
export interface GroupRename {
  old: string;
  new: string;
}

export const saveGroups = (groups: GroupItem[], renames?: GroupRename[]) => apiRequest("/api/groups", {
  method: "POST",
  body: JSON.stringify(renames && renames.length > 0 ? { groups, renames } : { groups })
});
export const toggleGroup = (name: string, enabled: boolean) => apiRequest("/api/groups/toggle", {
  method: "POST",
  body: JSON.stringify({ name, enabled })
});

// 导入预检：逐条试拉来源并回显状态，不落盘。
export interface ProbeSourceResult {
  kind: "url" | "local";
  ref: string;
  ok: boolean;
  nodes: number;
  error?: string;
  // proxy.ProbeResult 的 json tag: failKind/failedNodes（B 口径下 ok=true 亦可带失败提示）
  failKind?: string;
  failedNodes?: number;
}
export interface GroupPreviewResponse {
  sources: ProbeSourceResult[];
  totalNodes: number;
  mihomoYaml?: string;
  renderError?: string;
}
export const previewGroup = (group: GroupItem) => apiRequest<GroupPreviewResponse>("/api/groups/preview", {
  method: "POST",
  body: JSON.stringify({ group }),
  // 预检要逐条试拉订阅源并渲染，慢源多的时候 15 秒不够用，放宽到 60 秒。
  timeoutMs: 60000,
});

// 3. 运行日志
export interface LogsResponse {
  logs: string[];
}
export const getLogs = () => apiRequest<LogsResponse>("/api/logs");
export const clearLogs = () => apiRequest("/api/logs/clear", { method: "POST" });

// 5. 节点质检分析报告全量结构
export interface CheckInfo {
  check_time?: string;
  check_duration?: string;
  check_duration_raw?: number;
  check_count?: string;
  check_count_raw?: number;
  check_traffic_total?: string;
  check_traffic_total_raw?: number;
  check_traffic_download_raw?: number;
  check_traffic_upload_raw?: number;
  total_subs_size?: string;
  check_min_speed?: number;
}

export interface SubRankingItem {
  url: string;
  avg_speed?: string;
  file_size?: string;
  traffic?: string;
  stats?: {
    total: number;
    success: number;
    rate: string;
  };
  locations?: Record<string, number>;
  protocols?: Record<string, number>;
  top_locations?: string[];
}

export interface PerGroupGeography {
  alive?: number;
  geography_distribution?: Record<string, number>;
  protocol_distribution?: Record<string, number>;
}

export interface ReportData {
  summary?: string;
  check_info?: CheckInfo;
  global_analysis?: {
    alive_count?: number;
    geography_distribution?: Record<string, number>;
    protocol_distribution?: Record<string, number>;
    quality_metrics?: Record<string, any>;
  };
  // 每个组各自的统计，供前端下拉切换。同一节点可能被多个组引用，
  // 因此各组 alive 之和会大于 global_analysis.alive_count。
  per_group_geography?: Record<string, PerGroupGeography>;
  subs_ranking?: SubRankingItem[];
  subs_ranking_bad?: SubRankingItem[];
}

export interface AnalysisReportResponse {
  report?: string;
  report_data?: ReportData;
}
export const getAnalysisReport = () => apiRequest<AnalysisReportResponse>("/api/analysis-report");

// 节点明细：某组的全部节点（alive / skipped 协议禁用 / slow 速度禁用），不含凭据
export interface NodeViewItem {
  name: string;
  raw_name?: string;  // 重命名前的原始名（机场自己的命名，含 |标签 后缀）
  type: string;
  state: 'alive' | 'skipped' | 'slow';
  reason?: string;
  server?: string;
  port?: string | number;
  speed?: number;
  network?: string;
  /** 节点来源订阅的净地址（无 token/userinfo），如 https://host/sub 或 local://组名 */
  source?: string;
}

export interface NodesViewResponse {
  group: string;
  total: number;
  alive: number;
  skipped: number;
  slow: number;
  nodes: NodeViewItem[];
  note?: string;
}

export const getNodesView = (group: string) => {
  const q = group ? `?group=${encodeURIComponent(group)}` : '';
  return apiRequest<NodesViewResponse>(`/api/nodes-view${q}`);
};

// 分组统计：每组最近一轮落盘的节点总量与可用数，以及按订阅来源拆分的对照。
export interface GroupSourceOutcome {
  source: string;
  error?: string;
}

export interface GroupAttempt {
  round: number;
  state: 'running' | 'completed' | 'failed' | 'aborted' | string;
  startedAt?: string;
  finishedAt?: string;
  error?: string;
  candidates: number;
  sources?: GroupSourceOutcome[];
}

export interface GroupCompleted {
  round: number;
  finishedAt?: string;
}

export interface GroupSourceStat {
  source: string;
  total: number;
  alive: number;
  skipped: number;
  slow: number;
  protocols?: Record<string, number>;
  /** 上次完成时的来源错误（后端已脱敏，不含 token）。空/缺省表示上次完成没有失败 */
  error?: string;
}

export interface GroupStat {
  total: number;
  alive: number;
  skipped: number;
  slow: number;
  /** 按原因码汇总的 skipped 计数（protocol_filter / region_filter / port_invalid / unknown） */
  skipReasons?: Record<string, number>;
  hasData: boolean;
  /** 旧版 nodes-view 没有 source 字段时为 false，界面据此提示重新检测 */
  sourcesKnown?: boolean;
  updatedAt?: string;
  sources?: GroupSourceStat[];
  run?: GroupAttempt;
  completed?: GroupCompleted;
}

export interface GroupStatsResponse {
  groups: Record<string, GroupStat>;
}

// 轻量接口：只返回汇总计数，不拉全量节点明细。
export const getGroupStats = () => apiRequest<GroupStatsResponse>("/api/groups/stats");

// 6. 配置中心
export interface ConfigResponse {
  content: string;
}

// 配置短缓存：启动时 GroupsView 与 ConfigView 会各拉一次整份 config.yaml，
// 内容完全相同。缓存最近一次结果并合并并发请求，避免重复下载整份配置；
// 保存成功后立即用新内容覆盖缓存，「重载」按钮传 force 显式绕过。
const CONFIG_CACHE_TTL_MS = 30_000;
let configCache: { content: string; at: number } | null = null;
let configInflight: Promise<ConfigResponse> | null = null;
// 请求序号：只有最新一次请求允许写缓存。旧响应晚到一步就会把新内容覆盖回旧的。
let configSeq = 0;

export async function getConfig(opts: { force?: boolean } = {}): Promise<ConfigResponse> {
  if (!opts.force && configCache && Date.now() - configCache.at < CONFIG_CACHE_TTL_MS) {
    return { content: configCache.content };
  }
  if (!opts.force && configInflight) return configInflight;
  const seq = ++configSeq;
  const req = apiRequest<ConfigResponse>("/api/config").then((res) => {
    // 只门控缓存写入，返回值照旧交给调用方
    if (seq === configSeq) configCache = { content: res?.content ?? "", at: Date.now() };
    return res;
  });
  configInflight = req;
  try {
    return await req;
  } finally {
    if (configInflight === req) configInflight = null;
  }
}

export async function saveConfig(content: string) {
  // 取号即宣告此前在途的读取作废：它们晚到的响应不得覆盖保存后的缓存。
  const seq = ++configSeq;
  const res = await apiRequest("/api/config", {
    method: "POST",
    body: JSON.stringify({ content })
  });
  // 保存成功后磁盘就是这份内容；期间若有更新的请求，交给它写。
  if (seq === configSeq) configCache = { content, at: Date.now() };
  return res;
}

// 7. 分享管理
export interface ShareItem {
  id: string;
  group: string;
  enabled: boolean;
  note: string;
  created_at: string;
  expires_at: string;
  files: string[];
  total_hits: number;
  unique_ips: number;
  last_hit: string;
  per_file: Record<string, number>;
  link: string;
  /**
   * 可直接填进 Clash / Mihomo 等客户端的订阅直链（/share/<id>/all.yaml?code=<id>）。
   *
   * 与 link 不同：link 是给人用浏览器打开的入口页，返回 HTML，
   * 客户端把它当订阅解析会报 `line 6: mapping values are not allowed in this context`。
   */
  subscription_link: string;
  /** 默认分享：每组一条永久链接，只能停用、不能删除，改组名时跟随迁移。 */
  default?: boolean;
}

export interface SharesResponse {
  shares: ShareItem[];
}

export interface ShareIPHit {
  ip: string;
  time: string;
  file: string;
  ua: string;
}

export interface ShareStatsResponse {
  share_id: string;
  total_hits: number;
  unique_ips: number;
  last_hit: string;
  per_file: Record<string, number>;
  ip_history: ShareIPHit[];
}

export const getShares = () => apiRequest<SharesResponse>("/api/shares");
export const createShare = (payload: { group: string; note?: string; expires_at?: string; files?: string[] }) =>
  apiRequest("/api/shares", { method: "POST", body: JSON.stringify(payload) });
export const toggleShare = (id: string, enabled: boolean) =>
  apiRequest("/api/shares/toggle", { method: "POST", body: JSON.stringify({ id, enabled }) });
export const deleteShare = (id: string) =>
  apiRequest("/api/shares/delete", { method: "POST", body: JSON.stringify({ id }) });
export const getShareStats = (code: string) =>
  apiRequest<ShareStatsResponse>(`/api/shares/stats?code=${encodeURIComponent(code)}`);

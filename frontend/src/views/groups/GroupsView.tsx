import React, { useEffect, useRef, useState } from 'react';
import { Plus, Save } from 'lucide-react';
import { useViewport } from '../../hooks/useViewport';
import { GroupItem, GroupStat, getConfig, getGroupStats, migrateLegacyDefault, saveGroups, toggleGroup, triggerGroupCheck } from '../../api/client';
import { useToast } from '../../components/Toast';
import { useConfirm } from '../../components/ConfirmDialog';
import { GroupsTable } from './GroupsTable';
import { GroupDetailDrawer } from './GroupDetailDrawer';
import { GroupNodesPanel } from './GroupNodesPanel';
import { GroupSharesPanel } from './GroupSharesPanel';
import { ExportDialog } from './ExportDialog';
import { settleAll } from '../../lib/compat';
import { createToggleQueue } from './toggleQueueCore';
import {
  patchGroup, getGroupName, getGroupUrls, hasLocalContent, newGroupTemplate, validateGroupName,
  parsePlatforms, shouldRollback, isGroupEnabled, rollbackEnabled, renameChainConflict, planBatchEnabled,
} from './model';
import { validateGroupUrlList } from './sourceUtils';
import { parseGlobalNaming, type NamingGlobalConfig } from './namingPreview';

interface GroupsViewProps {
  groups: GroupItem[];
  setGroups: React.Dispatch<React.SetStateAction<GroupItem[]>>;
  onRefresh: () => void;
  /** 上报「有未保存改动」，App 据此避免整份覆盖 groups */
  onDirtyChange?: (dirty: boolean) => void;
  /** 分组列表加载失败时的提示；非空表示列表可能不是磁盘真实状态，禁止保存 */
  groupsError?: string;
  /** 旧配置只写全局 sub-urls 时后端合成的只读 default 组事实，不在 groups 数组内 */
  legacyDefault?: { present: boolean; name?: string; source?: string };
  /** 当前是否是该标签页。非当前页被 display:none 隐藏时 document.hidden 仍为 false，需显式传入。 */
  active: boolean;
}

/**
 * 后端 config.go 里 platforms 的默认清单。
 * 只有配置完全没写该项时后端才用这四个；显式写成空列表是零平台，前端不得回退。
 */
const DEFAULT_PLATFORMS = ['iprisk', 'openai', 'gemini', 'youtube'];

// F4 演示样例：预览节点是编造的示例节点，只在显式给出 unlocked 时核心才产标签，
// 因此这里须传齐已解锁项而不能靠 undefined 缺省虚构。YT/HK 与预览国家同码走裸 YT。
const DEMO_SAMPLE = {
  speed: 2560,
  ispTag: '机房',
  unlocked: {
    openai: true, openaiWeb: false,
    copilot: true, copilotAPI: true,
    x: true, netflix: true, disney: true,
    youtube: 'HK', gemini: 'normal', geminiRegion: 'HK',
    tiktok: 'HK', ipRisk: '0%',
  },
} as const;

export const GroupsView: React.FC<GroupsViewProps> = ({ groups, setGroups, onRefresh, onDirtyChange, groupsError, legacyDefault, active }) => {
const { showToast } = useToast();
  const confirm = useConfirm();
  const { compact } = useViewport();
  // 只在显式组为空且后端确认存在旧全局 sub-urls 合成组时成立；此时不许新增或整份保存。
  const legacyPresent = groups.length === 0 && legacyDefault?.present === true;
  const [migrating, setMigrating] = useState(false);
  const [migrationPending, setMigrationPending] = useState(false);
  // 后续 GET 确认旧状态已消失（显式 default 已生效）后，解除 pending 对迁移按钮的锁定。
  useEffect(() => {
    if (legacyDefault?.present === false) setMigrationPending(false);
  }, [legacyDefault?.present]);
  // 窄屏工具栏的「更多」菜单：Esc 或选中一项后收起
  const moreRef = useRef<HTMLDetailsElement | null>(null);
  const [saving, setSaving] = useState(false);
  const [detailIdx, setDetailIdx] = useState<number | null>(null);
  const [nodesIdx, setNodesIdx] = useState<number | null>(null);
  // 分享面板当前瞄准的组下标，null 表示面板关闭
  const [sharesIdx, setSharesIdx] = useState<number | null>(null);
  const [dirty, setDirty] = useState(0);
  // F4：dirty 版本号替代计数减法结算。计数减法在「保存期间又 markDirty / toggle settle(-1)」
  // 场景会重复扣减，把在途新编辑的 dirty 吞掉；改用 gen：每次 markDirty 递增 gen
  // 并记 dirtyGen，保存开始记 genAtSave，成功时仅 gen 未变才清零，gen 已变则保留 dirty。
  // 保留既有保存基数语义：成功仍整份 onRefresh 仅当无在途新编辑时执行（避免覆盖在途编辑）。
  const dirtyGenRef = useRef(0);
  const dirtyRef = useRef(0);
  // groupsRef 同步镜像当前列表：保存等待在途 toggle / 失败回滚后立即读最新状态，
  // 不依赖 React 异步提交的闭包。
  const groupsRef = useRef(groups);
  groupsRef.current = groups;
  const applyGroups = (fn: (prev: GroupItem[]) => GroupItem[]) => {
    const next = fn(groupsRef.current);
    groupsRef.current = next;
    setGroups(next);
  };
  const bumpDirty = (delta: number) => {
    dirtyRef.current = Math.max(0, dirtyRef.current + delta);
    setDirty(dirtyRef.current);
  };
  const markDirty = () => {
    dirtyGenRef.current++;
    bumpDirty(1);
  };
  // 导出面板当前瞄准的组名，null 表示面板关闭
  const [exportGroup, setExportGroup] = useState<string | null>(null);
  /**
   * 全局平台清单，供命名预览生成流媒体标签。
   *
   * platforms 是全局配置项（不在组内），且配成空值时后端会回退到默认清单。
   * 这里同样如此：配置里没写该项就用后端默认的四个，保证预览与落盘一致。
   */
  const [platforms, setPlatforms] = useState<string[]>(DEFAULT_PLATFORMS);
  const [globalNaming, setGlobalNaming] = useState<NamingGlobalConfig>({});
  // 每组最近一轮落盘的节点统计（总节点 / 可用 / 跳过 / 慢速 + 每条订阅链接对照）。
  // 轻量接口只读 nodes-view.json 的汇总，不拉节点明细；轮询让单组检测跑完后统计自动跟上。
  const [groupStats, setGroupStats] = useState<Record<string, GroupStat>>({});
  // 正在拉取的组：键是组名，值是该组触发时刻的 stats.updatedAt。
  //
  // 触发后只弹一句「已启动」，而单组检测要跑几分钟，其间页面没有任何痕迹，
  // 用户会以为卡住了、反复点，或直接关掉页面不知道结果。
  // 这里不新增接口：stats.updatedAt 是本轮落盘时间，它变了就说明这组跑完了。
  const [checking, setChecking] = useState<Record<string, string | undefined>>({});

  useEffect(() => {
    let live = true;
    getConfig()
      .then(r => {
        if (!live) return;
        const parsed = parsePlatforms(r.content);
        // null 才是「键缺失/解析失败」；显式 [] 表示后端零平台，不能回退默认四平台。
        if (parsed !== null) setPlatforms(parsed);
        setGlobalNaming(parseGlobalNaming(r.content));
      })
      .catch(() => {
        // 取不到配置时沿用默认清单，不影响预览的基础功能
      });
    return () => {
      live = false;
    };
  }, []);

  useEffect(() => {
    // 非当前页不轮询：切标签只是 display:none，document.hidden 仍是 false，
    // 只判断 hidden 会让隐藏页继续每 5 秒请求一次。回到本页时 effect 重启并立即补一次。
    if (!active) return;
    let cancelled = false;
    let inflight = false;
    const loadStats = async () => {
      if (inflight || document.hidden) return;
      inflight = true;
      try {
        const r = await getGroupStats();
        if (!cancelled && r && r.groups) {
          setGroupStats(r.groups);
          // 「拉取中」标记的撤销条件：该组 stats.updatedAt 与触发时的基线不同。
          // 不能只按「有数据」判断——触发前它本来就有上一轮的旧数据，
          // 那会把标记立刻清掉，用户还是看不到运行中。
          setChecking((prev) => {
            const keys = Object.keys(prev);
            if (keys.length === 0) return prev;
            const next = { ...prev };
            let changed = false;
            for (const k of keys) {
              const now = r.groups[k]?.updatedAt;
              if (now !== prev[k]) {
                delete next[k];
                changed = true;
              }
            }
            return changed ? next : prev;
          });
        }
      } catch {
        // 统计只是只读展示：失败保留旧值，不阻塞分组编辑与保存，下次轮询再试。
      } finally {
        inflight = false;
      }
    };
    void loadStats();
    const timer = window.setInterval(loadStats, 5000);
    const onVisible = () => { if (!document.hidden) void loadStats(); };
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [active]);

  // 保存时记下 genAtSave：await 期间的 markDirty（新编辑）或 toggle settle 的配对
  // bumpDirty(-1) 都不得把已保存基数误算。仅 gen 未变才整份清零并 onRefresh；
  // gen 已变说明有在途新编辑，保留 dirty 且不整份 onRefresh 覆盖在途编辑。
  // toggle 的 settle(-1) 只扣它自己那笔 +1，不递增 gen，故不触发误保留；
  // 但若 toggle 在保存期间 settle 又恰有新 markDirty，gen 已变同样保留，待下次保存结算。


  // 把「有未保存改动」上报给 App：App 的 loadData 会在页面切回前台、保存后刷新时
  // 整体替换 groups，覆盖会让这里的编辑静默回到磁盘值，而 dirty 标记还亮着。
  // 抽屉草稿 dirty 并入本页上报：App.loadData 靠 onDirtyChange 的值决定能否整份覆盖
  // groups，抽屉未保存时列表可能没动、dirty 计数为 0，必须把抽屉态一并报上去。
  const [drawerDirty, setDrawerDirty] = useState(false);
  useEffect(() => {
    onDirtyChange?.(dirty > 0 || drawerDirty);
  }, [dirty, drawerDirty]);

  // 改名清单：旧组名 → 新组名。
  //
  // 只在「抽屉里确认改名」这一刻捕获，而不是保存时靠比对前后列表来推断。
  // 后一种做法分不清「删掉 A、加了 B」与「A 改名为 B」，猜错会把 A 的
  // 默认分享链接改挂到无关的 B 上，已发出去的链接就指向了错误的组。
  //
  // 用旧组名做 key 而非下标：删组会让下标移位，组名在改名之前是稳定的。
  // 链式改名 A→B→C 时把 A 的值更新成 C，保持「起点 → 终点」一对。
  const pendingRenames = useRef<Map<string, string>>(new Map());

  /**
   * 面板打开时记下目标组名。
   *
   * 下标不足以标识「同一组」：groups 会被 App.loadData 整份替换，靠前的组被删掉后
   * 同一个下标就指向了另一组，此时抽屉里点「保存本组」会把 A 的草稿写进 B。
   * 组名在删除与重排下保持稳定，用它判身份。
   */
  const openName = useRef({ detail: '', nodes: '', shares: '' });
  const findByName = (name: string) => (name ? groups.findIndex((g) => getGroupName(g) === name) : -1);

  // 保存重入锁。saving 是异步 state，第一次点击后到重新渲染前按钮仍可点，
  // 光靠 disabled 拦不住连点导致的并发保存。ref 是同步的，判定立即生效。
  const savingRef = useRef(false);

  // 行内启用开关的在途序号（按组名）：快速连点时只认最新一次请求的成败，
  // 旧请求的失败回滚若晚于新请求落地会把已翻对的开关改回去。
  const toggleSeqByGroup = useRef<Map<string, number>>(new Map());
  // 全局单调序号：A→B 改名后两个命名空间若各自从 1 起，
  // 身份判定会把旧请求误认成新请求。全局递增保证任意两个在途请求的 seq 不同。
  const toggleSeqRef = useRef(0);
  // 同组 toggle 单飞队列：前后确认值必须按发送顺序落地，排队未发意图随改名迁移。
  const toggleQueueRef = useRef(createToggleQueue());
  // 在途 toggle 请求集合：保存前先等它们全部落定，避免保存发出半新半旧状态。
  const pendingTogglesRef = useRef<Set<Promise<void>>>(new Set());
  // 每组在途 toggle 计数：为 0 时 UI 值就是磁盘值，可据此刷新回滚基线。
  const inflightToggles = useRef<Map<string, number>>(new Map());
  // 每组最后一次服务端确认的启用状态。失败回滚以它为准，而不是 !checked 猜：
  // 连点 f/t/f 且首笔成功、后两笔失败时，!checked 得到 true，
  // 而磁盘停在首笔成功后的 false，开关会与磁盘相反。
  const ackEnabledByGroup = useRef<Map<string, boolean>>(new Map());

  // 改名时把在途 toggle 的序号沿链挂到新名下：回滚身份判定读的是「当前名」，
  // 序号留在旧名会让它既找不到新名下的更新请求，也认不出自己。
  const rehangToggleSeq = (oldName: string, newName: string) => {
    const m = toggleSeqByGroup.current;
    const seq = m.get(oldName);
    if (seq !== undefined) {
      m.delete(oldName);
      m.set(newName, Math.max(m.get(newName) ?? 0, seq));
    }
    // 在途计数与已确认值同样沿链改名：结算时按当前名读，留在旧名下会读不到。
    const inflight = inflightToggles.current.get(oldName);
    if (inflight !== undefined) {
      inflightToggles.current.delete(oldName);
      inflightToggles.current.set(newName, Math.max(inflightToggles.current.get(newName) ?? 0, inflight));
    }
    const ack = ackEnabledByGroup.current.get(oldName);
    if (ack !== undefined) {
      ackEnabledByGroup.current.delete(oldName);
      ackEnabledByGroup.current.set(newName, ack);
    }
    toggleQueueRef.current.rename(oldName, newName);
  };

  // 记录一次改名（含链式收敛与「改一圈回原点即整条撤销」）。
  // 返回 false 表示这条改名会与已有链共享节点：调用方必须提示先保存，
  // 否则保存时前端过滤会丢一条，后端把两份默认分享迁到同一组。
  const recordRename = (oldName: string, newName: string): boolean => {
    const oldN = oldName.trim();
    const newN = newName.trim();
    if (!oldN || !newN) return true;
    if (oldN === newN) {
      // 原地改名（名字没变）：撤销从这个名字出发的任何记录。
      pendingRenames.current.delete(oldN);
      return true;
    }
    if (renameChainConflict(pendingRenames.current, oldN, newN)) return false;
    rehangToggleSeq(oldN, newN);
    // 链式改名 A→B→C：找到终点是 oldN 的那条，把它续成 newN。
    // 若续上之后起点恰好等于 newN（A→B→A，绕了一圈回到原点），
    // 整条链路等于没改，必须删除而不是留下 A→A 这种无效记录。
    for (const [start, end] of pendingRenames.current) {
      if (end === oldN) {
        if (start === newN) {
          pendingRenames.current.delete(start);
        } else {
          pendingRenames.current.set(start, newN);
        }
        return true;
      }
    }
    pendingRenames.current.set(oldN, newN);
    return true;
  };

  // 把旧组名沿改名链解析成当前名。toggle 在途期间组可能被改名，
  // 失败回滚若按旧名匹配会找不到那一组，开关就停在错误状态。
  // recordRename 保证各链互不相交（共享节点的改名被拒绝），
  // 因此不同起点不会解析到同一个终点。
  // 深度上限防链成环（异常数据下也不会死循环）。
  const resolveLiveName = (name: string) => {
    let cur = name;
    for (let i = 0; i < 32 && pendingRenames.current.has(cur); i++) {
      cur = pendingRenames.current.get(cur) ?? cur;
    }
    return cur;
  };

  const handleToggleEnabled = async (idx: number, checked: boolean) => {
    // 保存期间禁止 toggle：避免保存与 toggle 响应交错后 UI/磁盘背离。
    if (savingRef.current) {
      showToast('正在保存配置，请稍候再切换启用状态', true);
      return;
    }
    const g = groupsRef.current[idx];
    if (!g) return;
    const name = getGroupName(g);
    const seq = ++toggleSeqRef.current;
    toggleSeqByGroup.current.set(name, seq);
    // 本组没有在途请求时，当前 UI 值就是磁盘值，把它记为回滚基线；
    // 有在途请求时沿用已确认值，不能被乐观中间态覆盖。
    const inflight = inflightToggles.current.get(name) ?? 0;
    if (inflight === 0) ackEnabledByGroup.current.set(name, isGroupEnabled(g));
    inflightToggles.current.set(name, inflight + 1);
    const isLatest = () => toggleSeqByGroup.current.get(name) === seq;
    applyGroups((prev) => prev.map((gg) => (
      getGroupName(gg) === name ? patchGroup([gg], 0, { enabled: checked })[0] : gg
    )));
    markDirty();
    // r8frontviews-04：每笔 markDirty 无论是否最新都要在 settle 时配对 -1，
    // 否则非最新请求 settle 时直接 return 会漏减，dirty 永远多算而拦截整份刷新。
    // 仅回滚/toast 用 isLatest 守卫。
    const settleDirty = () => bumpDirty(-1);
    let task: Promise<void> | null = null;
    task = toggleQueueRef.current.enqueue(name, async () => {
      try {
        await toggleGroup(name, checked);
        // 服务端已确认这个值：无论是否最新请求都要记下，它才是失败回滚的基线。
        ackEnabledByGroup.current.set(resolveLiveName(name), checked);
        settleDirty();
        if (!isLatest()) return;
    } catch (err) {
      // 身份判定必须用回滚目标名：请求可能发起于改名 A→B 之前，
      // 只在 A 命名空间里查 isLatest 会漏掉 B 上更新的请求。
      const liveName = resolveLiveName(name);
      if (!shouldRollback(toggleSeqByGroup.current, liveName, seq)) {
        settleDirty();
        return;
      }
      // 失败回滚：不扣掉这笔 dirty 并递增 gen，防止刷新/loadData 把回滚后的 UI 冲掉；
      // 下次保存再以回滚后的状态与磁盘对齐。按组名回滚，避免下标移位误伤相邻组。
      dirtyGenRef.current++;
      const ack = ackEnabledByGroup.current.get(liveName);
      applyGroups((prev) => prev.map((g) => (
        getGroupName(g) === liveName ? patchGroup([g], 0, { enabled: rollbackEnabled(ack, checked) })[0] : g
      )));
      showToast(`切换失败: ${err instanceof Error ? err.message : String(err)}`, true);
    } finally {
        const liveName = resolveLiveName(name);
        const left = Math.max(0, (inflightToggles.current.get(liveName) ?? 1) - 1);
        if (left > 0) {
          inflightToggles.current.set(liveName, left);
        } else {
          inflightToggles.current.delete(liveName);
          // 全部落定后对齐到最后确认值：乱序完成时（旧请求成功晚于新请求失败）
          // 单次回滚会停在旧值上，此刻已无更新的乐观值需要保护。
          const ack = ackEnabledByGroup.current.get(liveName);
          if (ack !== undefined && groupsRef.current.some(
            (g) => getGroupName(g) === liveName && isGroupEnabled(g) !== ack,
          )) {
            applyGroups((prev) => prev.map((g) => (
              getGroupName(g) === liveName ? patchGroup([g], 0, { enabled: ack })[0] : g
            )));
          }
        }
        if (task) pendingTogglesRef.current.delete(task);
      }
    });
    pendingTogglesRef.current.add(task);
    await task;
  };

  // 单组启动拉取节点：只跑该组，不等整轮全量。按钮禁用态由表格侧 hidden 承担，
  // 这里负责调接口、toast 结果；409（已有检测在跑）走同一 toast 通道。
  const handleTriggerGroupCheck = async (idx: number) => {
    const name = getGroupName(groups[idx]);
    try {
      await triggerGroupCheck(name);
      // 记下触发时刻的 updatedAt 作为基线：统计轮询一旦看到它变了，
      // 就说明这一组的产物已重新落盘，可以撤销「拉取中」标记。
      setChecking((prev) => ({ ...prev, [name]: prev[name] ?? groupStats[name]?.updatedAt }));
      showToast(`已启动「${name}」的单组拉取，完成后订阅自动更新`);
    } catch (err) {
      showToast(`启动失败: ${err instanceof Error ? err.message : String(err)}`, true);
    }
  };

  // 批量启停与保存共用同一把锁：先上锁再排空在途 toggle。
  // 否则在途 toggle 成功后会把 ack 写回旧值，finally 再按 ack 重写 UI，
  // 批量结果被静默反转。排空后在锁内应用结果并重建 ack 基线。
  // 注意：这里只改本地状态并标记未保存，不调用后端；不能复用“正在保存...”文案。
  const handleBatchEnabled = async (enabled: boolean) => {
    if (savingRef.current) {
      showToast('正在处理，请稍候再批量切换启用状态', true);
      return;
    }
    savingRef.current = true;
    try {
      const pending = Array.from(pendingTogglesRef.current);
      // Promise.allSettled 是 ES2020 才有的 API，构建目标降到 es2017 只降语法不补 API，
      // 老内核会在这行 TypeError。settleAll 等全部结束且永不 reject，语义等价。
      if (pending.length > 0) await settleAll(pending);
      const plan = planBatchEnabled(groupsRef.current, enabled);
      applyGroups(() => plan.groups);
      ackEnabledByGroup.current = plan.ack;
      markDirty();
      showToast(`已${enabled ? '启用' : '停用'}所选分组（本地未保存，请点击保存配置）`);
    } finally {
      savingRef.current = false;
    }
  };

  const handleToggleCheckAlive = (idx: number, checked: boolean) => {
    applyGroups((prev) => patchGroup(prev, idx, { check_alive: checked }));
    markDirty();
  };

  const handlePriorityChange = (idx: number, next: number) => {
    applyGroups((prev) => patchGroup(prev, idx, { priority: next }));
    markDirty();
  };

  // 键盘重排：与拖拽共用同一出口（统一重编号优先级），保证两条路径不会写出两套顺序语义。
  const handleMove = (from: number, to: number) => {
    if (to < 0 || to >= groups.length || from === to) return;
    applyGroups((prev) => {
      const copy = [...prev];
      const [moved] = copy.splice(from, 1);
      copy.splice(to, 0, moved);
      return copy.map((g, i) => patchGroup([{ ...g }], 0, { priority: i })[0]);
    });
    markDirty();
    showToast(`已${to < from ? '上移' : '下移'}分组，点击「保存配置」生效`);
  };

  const handleAdd = () => {
    if (legacyPresent) {
      showToast('当前配置只写了旧全局 sub-urls，请先迁移为显式分组后再新增', true);
      return;
    }
    let i = groups.length + 1;
    while (groups.some((g) => getGroupName(g) === 'group-' + i)) i++;
    applyGroups((prev) => [...prev, newGroupTemplate('group-' + i)]);
    markDirty();
    showToast('已创建新分组，请在详情中补齐订阅源');
  };

  // 删除分组是不可逆操作，且它会连带让该组的默认分享链接永久失效
  // （后端 PruneDefaults 会清掉已删组的默认分享）。这个后果必须写进确认框，
  // 原生 confirm 只能给一行「确定吗」，用户无从判断代价。
  const handleDelete = async (idx: number) => {
    const name = getGroupName(groups[idx]);
    const ok = await confirm({
      title: `删除分组 [${name}]？`,
      message:
        '该组的节点产物、订阅接口与该组的默认分享链接都会失效，' +
        '已经分发出去的订阅地址将无法再拉取。此操作在保存配置后生效，且不可撤销。',
      confirmLabel: '删除',
      danger: true,
    });
    if (!ok) return;
    applyGroups((prev) => prev.filter((_, i) => i !== idx));
    setDetailIdx(null);

    // 删除会让下标整体前移，所有以「数组下标」定位的面板都必须重新对齐。
    //
    // 此前只清了 detailIdx，nodesIdx / sharesIdx 保持原值，于是：
    // 删掉的若是靠前的组，这两个下标会越过新数组长度，groups[nodesIdx] 得到
    // undefined，getGroupName 读 .Name 抛 TypeError，整页白屏（L192-194）。
    // 即便没越界，面板也会静默指向相邻的另一组，显示错误的组名与节点。
    // 统一规则：指向被删组的下标清空；指向删除位置之后的下标前移一位。
    const realign = (cur: number | null): number | null => {
      if (cur === null) return null;
      if (cur === idx) return null;
      if (cur > idx) return cur - 1;
      return cur;
    };
    setNodesIdx(realign);
    setSharesIdx(realign);

    // 终点是被删组的改名链一并作废：组已不存在，下次保存会把默认分享
    // 迁移到空处再被 prune，已发出去的链接白白失效。
    for (const [from, to] of Array.from(pendingRenames.current)) {
      if (to === name) pendingRenames.current.delete(from);
    }

    markDirty();
    showToast('分组已移除，点击「保存配置」写入配置');
  };

  // 返回值告诉抽屉「这次提交是否被接受」：false 时抽屉保持打开且保留草稿，
  // 不能先复位再拒绝，否则未保存徽标与 Esc 拦截一起失效（FV-01）。
  const handleApplyDetail = (next: GroupItem): boolean => {
    const prevName = openName.current.detail;
    if (detailIdx === null || !prevName) return false;
    const nextName = getGroupName(next);
    // 组已经不在了（外部刷新把它删掉或换掉）：绝不能按下标写到占位的那一组上
    if (findByName(prevName) < 0) {
      setDetailIdx(null);
      showToast('该分组已不存在，草稿已丢弃', true);
      return false;
    }
    if (prevName !== nextName && !recordRename(prevName, nextName)) {
      // 目标名已被另一条未保存的改名占用：两条链共用节点会让保存时丢一条，
      // 后端把两份默认分享迁到同一组。要求先保存，保证链互不相交。
      showToast(`「${nextName}」已被另一条未保存的改名占用，请先保存当前改名`, true);
      return false;
    }
    applyGroups((prev) => {
      // 用组名二次定位：这里拿到的 prev 可能已不是渲染时那个数组
      const i = prev.findIndex((g) => getGroupName(g) === prevName);
      if (i < 0) return prev;
      const copy = [...prev];
      copy[i] = next;
      return copy;
    });
    setDetailIdx(null);
    markDirty();
    showToast(prevName !== nextName
      ? `已更新该组，默认分享链接将随改名迁移到 ${nextName}（链接码不变），点击「保存配置」生效`
      : '已更新该组，点击「保存配置」生效');
    return true;
  };

  const handleMigrateLegacy = async () => {
    const ok = await confirm({
      title: '迁移旧默认组？',
      message: '迁移后 default 会出现在分组表并可直接编辑。只创建名称、备注与来源列表，其它参数继续继承全局；旧 sub-urls 会保留但不再被读取；默认分享码与 /group/default/* 地址保持不变。',
      confirmLabel: '迁移为显式分组',
    });
    if (!ok) return;
    setMigrating(true);
    try {
      const res = await migrateLegacyDefault();
      setMigrationPending(res.pending);
      showToast(res.message);
      onRefresh();
    } catch (err) {
      showToast(`迁移失败: ${err instanceof Error ? err.message : String(err)}`, true);
    } finally {
      setMigrating(false);
    }
  };

  const handleSave = async () => {
    if (legacyPresent) {
      showToast('当前配置只写了旧全局 sub-urls，请先迁移为显式分组后再保存', true);
      return;
    }
    // 重入保护：保存期间忽略再次点击。
    // 只靠按钮 disabled 不够——saving 是异步 state，第一次点击后到重新渲染之前
    // 按钮仍可点，连点会并发发出两次保存，重复写盘并重复触发刷新。
    if (savingRef.current) return;
    // 同步置锁覆盖整个保存流程（含等待在途 toggle 的窗口），期间 toggle 直接拒绝。
    savingRef.current = true;
    setSaving(true);
    try {
      // 保存前等待在途 toggle 全部落定，避免保存发出中间状态。
      const pending = Array.from(pendingTogglesRef.current);
      if (pending.length > 0) await settleAll(pending);
      const latestGroups = groupsRef.current;
      // 空列表保存会把 config.yaml 的 groups 清空，后端随后按空列表剪除默认分享，
      // 已发出的 /share/<code> 全部失效，而分享码是随机生成、无法恢复。这里挡死。
      if (latestGroups.length === 0) {
        showToast('至少保留一个分组：空列表保存会删掉全部组的默认分享链接', true);
        return;
      }
      // 提交前本地校验，避免必然的 400。
      for (let i = 0; i < latestGroups.length; i++) {
        const nameErr = validateGroupName(getGroupName(latestGroups[i]), latestGroups, i);
        if (nameErr) { showToast(`第 ${i + 1} 组：${nameErr}`, true); return; }
        if (getGroupUrls(latestGroups[i]).length === 0 && !hasLocalContent(latestGroups[i])) {
          showToast(`第 ${i + 1} 组：订阅源不能为空，至少保留一条订阅链接或一段本地节点文本`, true);
          return;
        }
        // URL scheme 与后端同一判据（sourceUtils 的 isValidSubUrl 对齐 config.ValidateSubURL），
        // 行内编辑成 ftp://x、localhost:1234 这类必然 400 的条目在这里就拦下。
        const urlErr = validateGroupUrlList(getGroupUrls(latestGroups[i]));
        if (urlErr) { showToast(`第 ${i + 1} 组：${urlErr}`, true); return; }
      }
      // 收集本次改名清单，判据与后端 validRename（app/share_store.go）严格对齐：
      //   ① 新组必须存在      —— 改完又删的条目丢弃，分享该随组消失，不该迁移到任何地方
      //   ② 旧组必须已消失    —— 旧组仍在配置里说明这不是改名；放行会让后端把
      //      A 还在用的默认分享改挂到 B，造成跨组内容泄漏（后端已拒绝，前端少这层属
      //      纵深防御缺口，这里补齐，两侧口径一致）
      const liveNames = new Set(latestGroups.map((g) => getGroupName(g).trim()));
      const renames = Array.from(pendingRenames.current.entries())
        .filter(([old, to]) => liveNames.has(to) && !liveNames.has(old.trim()))
        .map(([old, next]) => ({ old, new: next }));
      // F4：基数改为 gen 快照而非计数读数；结算只认 gen 是否变化，不做计数减法。
      const genAtSave = dirtyGenRef.current;
      await saveGroups(latestGroups, renames);
      // 只清理本次真正提交的条目：保存 await 期间抽屉仍可打开并记录新改名，
      // 无条件 clear() 会把它们一并抹掉。下次保存缺少映射后，后端会 prune 旧默认
      // 分享、再按新码重建，已发出去的链接全部失效。
      // 判据是「当前链头是否仍是提交值」：若期间又被续成更长的链
      // （提交 A→B，随后把 B 改名成 C，链已变 A→C），把链头重锚到刚落盘的
      // 新名（B→C），否则下次会拿已不存在的 A 去迁移。
      // 以最新列表判断名字现在是否还存在：await 期间组可能又被改名或删除。
      const liveNow = new Set(groupsRef.current.map((g) => getGroupName(g).trim()));
      for (const { old, new: to } of renames) {
        const cur = pendingRenames.current.get(old);
        if (cur === undefined) {
          // 保存在途把这条链改回了原点（旧名重新存在、目标名消失）：反向重锚，
          // 下次保存才能把默认分享从已落盘的目标名迁回旧名，而不是整条丢失。
          if (liveNow.has(old.trim()) && !liveNow.has(to) && !pendingRenames.current.has(to)) {
            pendingRenames.current.set(to, old);
          }
          continue;
        }
        pendingRenames.current.delete(old);
        if (cur !== to && !pendingRenames.current.has(to)) {
          pendingRenames.current.set(to, cur);
        }
      }
      if (dirtyGenRef.current === genAtSave) {
        // 无在途新编辑：整份清零，并按既有语义整份刷新对齐磁盘状态。
        dirtyRef.current = 0;
        setDirty(0);
        showToast('配置已保存并立即生效');
        onRefresh();
      } else {
        // gen 已变：保存期间有新 markDirty 或 toggle 在途编辑，保留 dirty 不整份覆盖。
        // toggle 自身的 settle(-1) 已在 await 期间扣回它那笔，这里不重复扣减基数。
        showToast('配置已保存并立即生效');
      }
    } catch (err) {
      // 保存失败时保留未保存状态，不清 dirty，也不清 renames（下次重试还要用）。
      showToast(`保存失败: ${err instanceof Error ? err.message : String(err)}`, true);
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  // 渲染期夹取：groups 变短的那一帧 effect 还没跑，越界读数会立刻抛错白屏。
  const clampIdx = (i: number | null) => (i === null || i < 0 || i >= groups.length ? null : i);
  const dIdx = clampIdx(detailIdx);
  const nIdx = clampIdx(nodesIdx);
  const sIdx = clampIdx(sharesIdx);

  // 面板身份以组名为准：下标只是「打开着」的标记，顺序一变它就不再指向同一组。
  const detailPos = dIdx !== null ? findByName(openName.current.detail) : -1;
  const nodesPos = nIdx !== null ? findByName(openName.current.nodes) : -1;
  const sharesPos = sIdx !== null ? findByName(openName.current.shares) : -1;
  const detailGroup = detailPos >= 0 ? groups[detailPos] : null;
  const nodesGroup = nodesPos >= 0 ? groups[nodesPos] : undefined;
  const nodesName = getGroupName(nodesGroup);
  // 面板始终挂载，关闭时用空组名，避免组被删后下标悬空导致面板显示陈旧组名
  const sharesName = getGroupName(sharesPos >= 0 ? groups[sharesPos] : undefined);

  // 夹取只保证这一帧不崩，state 仍悬空；这里把 state 真正对齐。
  // 组已不在列表里（被外部删掉/改名）就关闭面板，由用户重新打开。
  useEffect(() => {
    const alive = (name: string) => name !== '' && groups.some((g) => getGroupName(g) === name);
    if (detailIdx !== null && !alive(openName.current.detail)) {
      setDetailIdx(null);
      showToast('分组列表已变化，请重新打开详情', true);
    }
    if (nodesIdx !== null && !alive(openName.current.nodes)) setNodesIdx(null);
    if (sharesIdx !== null && !alive(openName.current.shares)) setSharesIdx(null);
  }, [groups]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      <div style={{
        display: 'flex', alignItems: 'center', justifyContent: 'space-between',
        padding: '16px 20px', background: 'var(--surface-2)', border: '1px solid var(--border)',
        flexWrap: 'wrap', gap: '12px',
      }}>
        <div>
          <h2 style={{ fontSize: '18px', fontWeight: 500, color: 'var(--text-primary)' }}>节点分组</h2>
          <p style={{ fontSize: '13px', color: 'var(--text-secondary)', marginTop: '2px' }}>
            {groupsError
              ? <span style={{ color: 'var(--danger, #dc2626)' }}>{groupsError}，保存已禁用，避免覆盖磁盘配置</span>
              : '管理节点分组与测活改名规则，分流或聚合订阅。'}
            {!groupsError && (dirty > 0 || drawerDirty) && <span style={{ color: 'var(--accent)', marginLeft: '8px' }}>有未保存改动</span>}
          </p>
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          {compact ? (
            /* 窄屏：低频的批量操作收进「更多」，新增与保存保持可见 */
            <details
              ref={moreRef}
              className="toolbar-more"
              onKeyDown={(e) => { if (e.key === 'Escape') moreRef.current?.removeAttribute('open'); }}
            >
              <summary>更多</summary>
              <div className="toolbar-more-menu">
                <button className="btn-ghost" onClick={() => { moreRef.current?.removeAttribute('open'); void handleBatchEnabled(true); }}>全部启用</button>
                <button className="btn-ghost" onClick={() => { moreRef.current?.removeAttribute('open'); void handleBatchEnabled(false); }}>全部停用</button>
              </div>
            </details>
          ) : (
            <>
              <button className="btn-ghost" onClick={() => { void handleBatchEnabled(true); }}>全部启用</button>
              <button className="btn-ghost" onClick={() => { void handleBatchEnabled(false); }}>全部停用</button>
            </>
          )}
          <button onClick={handleAdd} disabled={legacyPresent}><Plus size={14} aria-hidden="true" /> 新增分组</button>
          <button onClick={handleSave} className="btn-primary" disabled={saving || !!groupsError || legacyPresent}>
            <Save size={14} aria-hidden="true" /> {saving ? '正在保存...' : '保存配置'}
          </button>
        </div>
      </div>

      {legacyPresent && (
        <div
          role="status"
          style={{
            padding: '12px 16px',
            border: '1px solid var(--border)',
            background: 'var(--surface-2)',
            fontSize: '13px',
            lineHeight: 1.6,
          }}
        >
          <div style={{ fontWeight: 500, color: 'var(--text-primary)' }}>
            当前只写旧全局 sub-urls，系统合成只读的 default 分组
          </div>
          <div style={{ color: 'var(--text-secondary)', marginTop: '4px' }}>
            来源：{legacyDefault?.source || 'sub-urls'}；只读分组：{legacyDefault?.name || 'default'}。
            它不在下表中列出，不能在表中编辑或启停。新增分组或整份保存配置会清掉它的默认分享（旧默认分享码将失效），
            因此这两项操作已禁用；如需保留该分组，请点击下方「迁移为显式分组」并由你确认后执行迁移。
          </div>
          <div style={{ marginTop: '8px', display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
            <button
              onClick={() => { void handleMigrateLegacy(); }}
              disabled={migrating || migrationPending || saving || dirty > 0}
              title={dirty > 0 ? '请先处理未保存的改动（保存或放弃），再迁移旧默认组' : undefined}
            >
              {migrating ? '迁移中...' : '迁移为显式分组'}
            </button>
            {migrationPending && (
              <span style={{ color: 'var(--text-secondary)' }}>已提交待生效，本轮检测结束后请刷新页面查看。</span>
            )}
          </div>
        </div>
      )}

      <GroupsTable
        groups={groups}
        stats={groupStats}
        saving={saving}
        onToggleEnabled={handleToggleEnabled}
        onToggleCheckAlive={handleToggleCheckAlive}
        onPriorityChange={handlePriorityChange}
        onOpenDetail={(i) => { openName.current.detail = getGroupName(groups[i]); setDetailIdx(i); }}
        onOpenNodes={(i) => {
          const closing = nodesIdx === i;
          openName.current.nodes = closing ? '' : getGroupName(groups[i]);
          setNodesIdx(closing ? null : i);
        }}
        onOpenShares={(i) => { openName.current.shares = getGroupName(groups[i]); setSharesIdx(i); }}
        onTriggerGroupCheck={handleTriggerGroupCheck}
        checkingGroups={checking}
        onDelete={handleDelete}
        onMove={handleMove}
      />

      {nIdx !== null && nodesName && (
        <div style={{ border: '1px solid var(--border)', background: 'var(--surface-2)', padding: '12px 16px' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px', marginBottom: '8px', flexWrap: 'wrap' }}>
            <span style={{ fontSize: '13px' }}>节点明细：{nodesName}</span>
            <button className="btn-primary" style={{ padding: '4px 8px' }} onClick={() => setExportGroup(nodesName)}>导出订阅</button>
          </div>
          <GroupNodesPanel groupName={nodesName} stats={nodesName ? groupStats[nodesName] : undefined} />
        </div>
      )}

      {/* 抽屉始终挂载：原生 dialog 的模态状态由浏览器持有，
          卸载节点会让 close() 无处调用而残留遮罩。 */}
      <GroupDetailDrawer
        open={detailPos >= 0}
        groups={groups}
        selfIdx={detailPos >= 0 ? detailPos : 0}
        openName={openName.current.detail}
        onDirtyChange={setDrawerDirty}
        onClose={() => setDetailIdx(null)}
        onApply={handleApplyDetail}
        // 删除同样按组名定位，避免删掉占位的那一组
        onDelete={() => { const i = findByName(openName.current.detail); if (i >= 0) handleDelete(i); }}
        platforms={platforms}
        sample={DEMO_SAMPLE}
        globalNameBlocks={globalNaming.nameBlocks}
        globalSeparator={globalNaming.separator}
        globalIspMode={globalNaming.ispMode}
        globalEnhancedTag={globalNaming.enhancedTag}
        globalMinSpeed={globalNaming.minSpeed}
        globalSuccessLimit={globalNaming.successLimit}
        groupStats={detailGroup ? groupStats[getGroupName(detailGroup)] : undefined}
        globalCheckSpeed={globalNaming.checkSpeed}
        globalMediaCheck={globalNaming.mediaCheck}
        globalIspCheck={globalNaming.ispCheck}
      />

      {/* 导出面板同样始终挂载：卸载节点会让 dialog 的 close() 无处调用，
          模态遮罩永久残留。关闭时把组名传空串，避免显示上一组的陈旧名字。 */}
      <ExportDialog
        open={exportGroup !== null}
        groupName={exportGroup ?? ''}
        onClose={() => setExportGroup(null)}
      />

      {/* 分享面板：始终挂载，避免 dialog 卸载后遮罩残留 */}
      <GroupSharesPanel
        open={sIdx !== null && !!sharesName}
        groupName={sharesName}
        onClose={() => setSharesIdx(null)}
      />
    </div>
  );
};

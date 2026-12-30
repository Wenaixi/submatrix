import React, { useEffect, useRef, useState } from 'react';
import worldLandRings from '../assets/world-land.json';
import { onMediaChange } from '../lib/compat';

// 国家中心经纬度坐标字典 [lon, lat]
const GEO_COUNTRY_COORDS: Record<string, [number, number]> = {
  CN: [104.20, 35.86], HK: [114.17, 22.32], TW: [120.96, 23.70],
  JP: [138.25, 36.20], KR: [127.77, 35.91], MN: [103.85, 46.86], MO: [113.54, 22.20],
  SG: [103.82, 1.35], TH: [100.99, 15.87], MY: [109.70, 4.21], ID: [113.92, -0.79],
  VN: [108.28, 14.06], PH: [122.88, 12.88], IN: [78.96, 20.59], PK: [69.34, 30.38],
  KZ: [66.92, 48.02], TR: [35.24, 38.96], IL: [34.85, 31.05], AE: [53.85, 23.42],
  SA: [45.08, 23.89], IR: [53.69, 32.43], GB: [-3.44, 55.38], FR: [2.21, 46.23],
  DE: [10.45, 51.17], NL: [5.29, 52.13], BE: [4.47, 50.50], LU: [6.13, 49.82],
  CH: [8.23, 46.82], AT: [14.55, 47.52], IE: [-8.24, 53.41], PT: [-8.22, 39.40],
  ES: [-3.75, 40.46], IT: [12.57, 41.87], GR: [21.82, 39.07], SE: [18.64, 60.13],
  NO: [8.47, 60.47], DK: [9.50, 56.26], FI: [25.75, 61.92], IS: [-18.14, 64.96],
  RU: [105.32, 61.52], UA: [31.17, 48.38], PL: [19.15, 51.92], CZ: [15.47, 49.82],
  RO: [24.97, 45.94], HU: [19.50, 47.16], US: [-95.71, 37.09], CA: [-96.80, 60.00],
  MX: [-102.55, 23.63], BR: [-51.93, -14.24], AR: [-63.62, -38.42], CL: [-71.54, -35.68],
  AU: [133.77, -25.27], NZ: [174.88, -40.90], ZA: [22.93, -30.55], EG: [30.80, 26.82],
  CM: [12.35, 7.36]
};

// 预先过滤剔除南极极地冰盖（仅保留宜居大陆板块）
const ACTIVE_LAND_RINGS = (worldLandRings as number[][][]).filter((ring: number[][]) => {
  const avgLat = ring.reduce((sum, p) => sum + p[1], 0) / ring.length;
  return avgLat > -58;
});

// 提示框尺寸上限：11px 等宽字体、nowrap 的单行「CC: N 个可用节点」。
// 只是夹取用的估值，宁可偏大（多留的边距不会被裁）。
const TOOLTIP_WIDTH = 160;
const TOOLTIP_HEIGHT = 24;

// 提示框位置夹取：x/y 为画布锚点，w/h 为容器宽高，tw/th 为提示框尺寸。
// 容器 overflow: hidden 会把越界部分整段裁掉（右下角点位尤其明显），
// 因此把左上角夹进 [0, 容器 - 提示框]；容器比提示框还小时以 0 兜底。
export function clampTooltipPosition(
  x: number, y: number, w: number, h: number, tw: number, th: number,
): { left: number; top: number } {
  return {
    left: Math.min(Math.max(x + 12, 0), Math.max(0, w - tw)),
    top: Math.min(Math.max(y - 12, 0), Math.max(0, h - th)),
  };
}

interface WorldMapProps {
  distribution: Record<string, number>;
}

export const WorldMap: React.FC<WorldMapProps> = ({ distribution }) => {
  // 与画布内 entries 同口径（仅保留有坐标的国家），供徽章计数与 canvas 无障碍摘要共用，避免写死数字与渲染不一致。
  const mapEntries = Object.entries(distribution || {}).filter(([k]) => GEO_COUNTRY_COORDS[k]);
  const mapTotal = mapEntries.reduce((sum, [, v]) => sum + v, 0);
  const mapTop = [...mapEntries].sort((a, b) => b[1] - a[1]).slice(0, 5);
  const canvasAriaLabel = mapEntries.length === 0
    ? '全球节点分布地图，暂无国家或地区数据'
    : `全球节点分布地图，覆盖 ${mapEntries.length} 个国家或地区，共 ${mapTotal} 个可用节点`
      + (mapTop.length > 0 ? `，节点最多的地区：${mapTop.map(([code, count]) => `${code} ${count} 个`).join('、')}` : '');
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [tooltip, setTooltip] = useState<{ x: number; y: number; text: string } | null>(null);
  // 键盘轮显的当前点位：聚焦 canvas 后用方向键逐个点位浏览，aria-live 同步播报。
  // 只用 ref 保存：keydown 须在 updater 外算 next，且闭包里的 state 是挂载时旧值。
  const kbIndexRef = useRef(-1);
  const [kbAnnouncement, setKbAnnouncement] = useState('');

  useEffect(() => {
    const canvas = canvasRef.current;
    const container = containerRef.current;
    if (!canvas || !container) return;

    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    let animId: number | null = null;
    let rafRunning = false;
    let inView = true;
    // r8frontui-2：动效偏好改为实时监听，系统开关翻转时立即切换单帧/动画。
    const motionQuery = window.matchMedia('(prefers-reduced-motion: reduce)');
    let reducedMotion = motionQuery.matches;
    const dpr = window.devicePixelRatio || 1;

    const stopRaf = () => {
      if (animId !== null) cancelAnimationFrame(animId);
      animId = null;
      rafRunning = false;
    };

    // 调度中心：中国/香港沿海核心
    const origin = { lon: 114.17, lat: 22.32 };

    const getDimensions = () => {
      const W = container.clientWidth || 960;
      // 高度由容器 CSS 决定（clamp 流体），横屏矮屏不再被固定的 380px 挤压
      const H = container.clientHeight || 380;
      return { W, H };
    };

    let { W, H } = getDimensions();

    // r8frontui-2：尺寸变化后须重算 arcs（投影依赖 W/H）并重绘（含 reduced-motion 分支），
    // 而非只改画布像素——此前 RO 回调只 resize()，arcs 仍是旧尺寸坐标，resize 后航线错位。
    const resize = () => {
      const dims = getDimensions();
      W = dims.W;
      H = dims.H;
      canvas.width = W * dpr;
      canvas.height = H * dpr;
      canvas.style.width = W + 'px';
      canvas.style.height = H + 'px';
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      computeArcs();
      // resize 只画当前帧不新起循环：已有 rAF 循环会续帧；无循环时（如 reduced）画一帧即可。
      // 此前多调一次 draw 且无条件置 rafRunning=true 会与既有循环并行成双 rAF。
      draw(performance.now(), false);
    };
    // 初始 resize() 延到 computeArcs/draw 定义之后（见启动处）：此处同步调用会命中 TDZ。

    // 观察器构造器缺失时降级为「不监听」：ResizeObserver 自 Chrome 64 / Safari 13.1、
    // IntersectionObserver 自 Chrome 51 / Safari 12.1、MutationObserver 自 Chrome 26 才有，
    // 而产物基线下探到 es2017。直接 new 在这些内核里抛 TypeError，整个 effect 中断，
    // 同页其余统计卡片一起白掉。降级后静态首帧照旧（resize() 已画），只是不再跟随尺寸变化。
    const noopObserver = { observe: (..._a: any[]) => {}, disconnect: () => {} };
    const ro: ResizeObserver | typeof noopObserver =
      typeof ResizeObserver === 'function' ? new ResizeObserver(() => resize()) : noopObserver;
    ro.observe(container);

    // 标准国际墨卡托等距经纬度投影
    const proj = (lon: number, lat: number) => {
      const mx = 24, my = 24;
      const x = mx + ((lon + 180) / 360) * (W - 2 * mx);
      const y = my + ((85 - lat) / 143) * (H - 2 * my);
      return [x, y];
    };

    // 目标国家数据与最大值计算
    const entries = Object.entries(distribution || {}).filter(([k]) => GEO_COUNTRY_COORDS[k]);
    const maxCount = Math.max(...entries.map(([, v]) => v), 1);

    // r8frontui-2：航线抽为可重算——proj 依赖当前 W/H，resize 后必须按新尺寸重算，
    // 否则悬停命中与绘制仍用旧坐标。arcs/ox/oy 用 let 供 render 与鼠标处理共享当前值。
    let ox = 0, oy = 0;
    let arcs: Array<{
      code: string; count: number; ratio: number;
      ox: number; oy: number; cpx: number; cpy: number; dx: number; dy: number; period: number;
    }> = [];
    const computeArcs = () => {
      [ox, oy] = proj(origin.lon, origin.lat);
      arcs = entries.map(([code, count], idx) => {
        const [lon, lat] = GEO_COUNTRY_COORDS[code];
        const [dx, dy] = proj(lon, lat);
        const ratio = count / maxCount;
        const dist = Math.hypot(dx - ox, dy - oy);
        const lift = Math.min(dist * 0.35, H * 0.4);
        const cpx = (ox + dx) / 2;
        const cpy = (oy + dy) / 2 - lift;
        return {
          code,
          count,
          ratio,
          ox, oy,
          cpx, cpy,
          dx, dy,
          period: 2600 + idx * 160
        };
      });
    };
    computeArcs();

    // 提示框统一出口：锚点坐标先按容器宽高夹取，避免 overflow: hidden 裁掉越界部分。
    const tipFor = (arc: { code: string; count: number; dx: number; dy: number }) => {
      const pos = clampTooltipPosition(arc.dx, arc.dy, W, H, TOOLTIP_WIDTH, TOOLTIP_HEIGHT);
      return { x: pos.left, y: pos.top, text: `${arc.code}: ${arc.count} 个可用节点` };
    };

    // 悬停/点按命中同一套判定：触摸没有 hover，只能靠 pointerdown 取明细；
    // canvas 本身可聚焦（tabIndex）后，键盘用户至少能停在地图上读 aria-label 摘要。
    const pickTooltip = (clientX: number, clientY: number) => {
      const rect = canvas.getBoundingClientRect();
      const mx = clientX - rect.left;
      const my = clientY - rect.top;
      for (const arc of arcs) {
        if (Math.hypot(mx - arc.dx, my - arc.dy) < 14) {
          return tipFor(arc);
        }
      }
      return null;
    };

    const handleMouseMove = (e: MouseEvent) => {
      const hovered = pickTooltip(e.clientX, e.clientY);
      setTooltip(hovered);
      canvas.style.cursor = hovered ? 'pointer' : 'default';
    };

    const handlePointerDown = (e: PointerEvent) => {
      setTooltip(pickTooltip(e.clientX, e.clientY));
    };

    const handleMouseLeave = () => {
      setTooltip(null);
      canvas.style.cursor = 'default';
    };

    // 键盘逐点浏览（最小等价路径）：聚焦 canvas 后 ArrowLeft/Right/Home/End
    // 循环已有坐标点位，唤起与悬停同一份 tooltip，并经 aria-live 播报当前国家计数。
    // 画布绘制循环读不到 React state，故把当前代码同步到 dataset 供每帧高亮读取。
    const showKeyboardArc = (idx: number) => {
      if (arcs.length === 0) return;
      const arc = arcs[idx];
      canvas.dataset.kbCode = arc.code;
      setTooltip(tipFor(arc));
      setKbAnnouncement(`${arc.code}，${arc.count} 个可用节点（第 ${idx + 1} / ${arcs.length} 个）`);
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (arcs.length === 0) return;
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft' && e.key !== 'Home' && e.key !== 'End') return;
      e.preventDefault();
      // next 在 updater 外算：updater 里调 showKeyboardArc（setState+dataset）是副作用，
      // StrictMode 双调 updater 会双播报/双写；改为同步读 ref 算好再显式驱动。
      const prev = kbIndexRef.current;
      let next = prev;
      if (e.key === 'ArrowRight') next = prev < 0 ? 0 : (prev + 1) % arcs.length;
      else if (e.key === 'ArrowLeft') next = prev < 0 ? arcs.length - 1 : (prev - 1 + arcs.length) % arcs.length;
      else if (e.key === 'Home') next = 0;
      else next = arcs.length - 1;
      kbIndexRef.current = next;
      showKeyboardArc(next);
      // reduced-motion 下无持续循环，补一帧才看得到高亮；动画模式下既有循环下一帧自然重绘。
      if (reducedMotion) draw(0, false);
    };
    const handleBlur = () => {
      delete canvas.dataset.kbCode;
      kbIndexRef.current = -1;
      setKbAnnouncement('');
      setTooltip(null);
      // reduced-motion 下没有持续绘制循环，需补一帧把高亮圈擦掉。
      if (reducedMotion) draw(0, false);
    };

    canvas.addEventListener('mousemove', handleMouseMove);
    canvas.addEventListener('pointerdown', handlePointerDown);
    canvas.addEventListener('mouseleave', handleMouseLeave);
    canvas.addEventListener('keydown', handleKeyDown);
    canvas.addEventListener('blur', handleBlur);

    // 绘制真实各大洲版图。接受目标 ctx：静态大陆层画在离屏画布上，主画布只做合成。
    const drawContinents = (c: CanvasRenderingContext2D, isDark: boolean) => {
      c.save();
      c.beginPath();

      for (const ring of ACTIVE_LAND_RINGS) {
        if (ring.length < 3) continue;
        let lastX = 0;
        for (let i = 0; i < ring.length; i++) {
          const [lon, lat] = ring[i];
          const [px, py] = proj(lon, lat);

          if (i === 0) {
            c.moveTo(px, py);
          } else {
            // 防跨日界线撕裂，平滑断笔
            if (Math.abs(px - lastX) > W * 0.45) {
              c.moveTo(px, py);
            } else {
              c.lineTo(px, py);
            }
          }
          lastX = px;
        }
      }

      // 陆地填充与海岸线高精度描边
      c.fillStyle = isDark ? 'rgba(255, 255, 255, 0.08)' : 'rgba(0, 0, 0, 0.05)';
      c.fill();
      c.strokeStyle = isDark ? 'rgba(255, 255, 255, 0.45)' : 'rgba(0, 0, 0, 0.35)';
      c.lineWidth = 0.9;
      c.lineJoin = 'round';
      c.stroke();

      c.restore();
    };

    // 静态大陆层缓存：陆地形状只与尺寸、主题有关，与动画时间无关。
    // 每帧重投影并描边 5123 个点纯属浪费，尺寸或主题变化时重画一次，动画帧只 drawImage。
    const landCanvas = document.createElement('canvas');
    const landCtx = landCanvas.getContext('2d');
    let landLayerKey = '';
    const ensureLandLayer = (isDark: boolean) => {
      const key = `${W}x${H}x${dpr}-${isDark ? 'dark' : 'light'}`;
      if (!landCtx || landLayerKey === key) return;
      landCanvas.width = W * dpr;
      landCanvas.height = H * dpr;
      landCtx.setTransform(dpr, 0, 0, dpr, 0, 0);
      drawContinents(landCtx, isDark);
      landLayerKey = key;
    };

    // 绘制经纬网格线。接受目标 ctx：静态网格层画在离屏画布上，主画布每帧只合成。
    const drawGrid = (c: CanvasRenderingContext2D, isDark: boolean) => {
      c.strokeStyle = isDark ? 'rgba(255, 255, 255, 0.05)' : 'rgba(0, 0, 0, 0.04)';
      c.lineWidth = 1;
      c.setLineDash([3, 6]);

      for (let y = 60; y < H; y += 70) {
        c.beginPath();
        c.moveTo(24, y);
        c.lineTo(W - 24, y);
        c.stroke();
      }
      for (let x = 80; x < W; x += 120) {
        c.beginPath();
        c.moveTo(x, 24);
        c.lineTo(x, H - 24);
        c.stroke();
      }
      c.setLineDash([]);
    };

    // 静态网格层缓存：经纬线只与尺寸、主题有关，与动画时间无关，
    // 每帧重画数十条虚线段纯属浪费；尺寸或主题变化时重画一次即可。
    const gridCanvas = document.createElement('canvas');
    const gridCtx = gridCanvas.getContext('2d');
    let gridLayerKey = '';
    const ensureGridLayer = (isDark: boolean) => {
      const key = `${W}x${H}x${dpr}-${isDark ? 'dark' : 'light'}`;
      if (!gridCtx || gridLayerKey === key) return;
      gridCanvas.width = W * dpr;
      gridCanvas.height = H * dpr;
      gridCtx.setTransform(dpr, 0, 0, dpr, 0, 0);
      drawGrid(gridCtx, isDark);
      gridLayerKey = key;
    };

    // 字体栈缓存：canvas 的 font 不认 CSS var()，必须量出具体值再拼。
    // getComputedStyle 会强制样式解析，每帧调用是纯开销；字体栈只随主题变化，按主题缓存。
    let fontLayerKey = '';
    let fontValue = '';
    const ensureFont = (isDark: boolean) => {
      const key = isDark ? 'dark' : 'light';
      if (fontLayerKey === key) return fontValue;
      const mono = getComputedStyle(canvas).getPropertyValue('--font-mono').trim()
        || 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace';
      fontValue = `10px ${mono}`;
      fontLayerKey = key;
      return fontValue;
    };

    // 动画主循环（r8frontui-2：抽 draw(t)，resize/主题/动效变化统一走此入口重绘）
    // schedule=false 只画一帧不续帧（resize/键盘高亮用）：续帧只能由既有 rAF 循环发起，
    // 否则 resize 每触发一次就多一条 rAF 链，最后并行出多条循环耗 CPU。
    const draw = (time: number, schedule = true) => {
      const isDark = document.documentElement.getAttribute('data-theme') === 'dark';
      ctx.clearRect(0, 0, W, H);

      // 1. 经纬线（离屏缓存，每帧只合成）
      ensureGridLayer(isDark);
      ctx.drawImage(gridCanvas, 0, 0, W, H);

      // 2. 真实地球大陆版图（离屏缓存，每帧只合成一次）
      ensureLandLayer(isDark);
      ctx.drawImage(landCanvas, 0, 0, W, H);

      // 3. 动态贝塞尔航线与光点
      // 国家代码标签的字体：缓存后的字体栈，绝不在航线循环里重复量取。
      ctx.font = ensureFont(isDark);
      for (const arc of arcs) {
        // 航线弧线
        ctx.beginPath();
        ctx.moveTo(arc.ox, arc.oy);
        ctx.quadraticCurveTo(arc.cpx, arc.cpy, arc.dx, arc.dy);
        ctx.strokeStyle = isDark ? 'rgba(255, 255, 255, 0.25)' : 'rgba(0, 0, 0, 0.18)';
        ctx.lineWidth = 1;
        ctx.stroke();

        // 飞行粒子
        const progress = ((time + arc.period * 0.2) % arc.period) / arc.period;
        const m = 1 - progress;
        const px = m * m * arc.ox + 2 * m * progress * arc.cpx + progress * progress * arc.dx;
        const py = m * m * arc.oy + 2 * m * progress * arc.cpy + progress * progress * arc.dy;

        ctx.beginPath();
        ctx.arc(px, py, 2.5, 0, Math.PI * 2);
        ctx.fillStyle = isDark ? '#ffffff' : '#000000';
        ctx.shadowColor = isDark ? 'rgba(255, 255, 255, 0.9)' : 'rgba(0, 0, 0, 0.6)';
        ctx.shadowBlur = 4;
        ctx.fill();
        ctx.shadowBlur = 0;

        // 目标国家圆点
        ctx.beginPath();
        ctx.arc(arc.dx, arc.dy, 3.5 + arc.ratio * 2.5, 0, Math.PI * 2);
        ctx.fillStyle = isDark ? '#ffffff' : '#000000';
        ctx.fill();

        // 呼吸脉冲光圈
        const pulse = (time % 1600) / 1600;
        ctx.beginPath();
        ctx.arc(arc.dx, arc.dy, (4 + arc.ratio * 2) + pulse * 12, 0, Math.PI * 2);
        ctx.strokeStyle = isDark
          ? `rgba(255, 255, 255, ${0.7 * (1 - pulse)})`
          : `rgba(0, 0, 0, ${0.5 * (1 - pulse)})`;
        ctx.lineWidth = 1.2;
        ctx.stroke();

        // 键盘当前点位加一圈描边（dataset 由 handleKeyDown 同步，画布循环每帧可读）
        if (canvas.dataset.kbCode === arc.code) {
          ctx.beginPath();
          ctx.arc(arc.dx, arc.dy, 8, 0, Math.PI * 2);
          ctx.strokeStyle = isDark ? '#ffffff' : '#000000';
          ctx.lineWidth = 1.6;
          ctx.stroke();
        }

        // 国家代码标签
        ctx.fillStyle = isDark ? 'rgba(255, 255, 255, 0.85)' : 'rgba(0, 0, 0, 0.85)';
        ctx.fillText(`${arc.code} (${arc.count})`, arc.dx + 8, arc.dy + 3);
      }

      // 4. 调度中心基点
      ctx.beginPath();
      ctx.arc(ox, oy, 4.5, 0, Math.PI * 2);
      ctx.fillStyle = isDark ? '#ffffff' : '#000000';
      ctx.fill();

      ctx.beginPath();
      ctx.arc(ox, oy, 9, 0, Math.PI * 2);
      ctx.strokeStyle = isDark ? 'rgba(255, 255, 255, 0.5)' : 'rgba(0, 0, 0, 0.35)';
      ctx.lineWidth = 1;
      ctx.stroke();

      // 续帧判定顺序：先判 reduced/离屏（停画并清旗），再判 rafRunning（已有 pending 帧则不重起）。
      // rafRunning 守卫不能放在 reduced 判定之前、也不能在入口无条件拦：
      // rAF 回调执行时本帧已被浏览器消费，守卫按「回调入口先清旗」（见 loop）维护，
      // 同步入口（主题/motion）进来时 rafRunning=true 表示确有 pending 帧，只画帧不双链。
      if (!schedule) return;
      // 无航线时没有必要持续动画：画完这一帧就停，避免空转 rAF。
      if (arcs.length === 0) {
        animId = null;
        rafRunning = false;
        return;
      }
      if (reducedMotion || !inView) {
        animId = null;
        rafRunning = false;
        return;
      }
      if (rafRunning) return;
      animId = requestAnimationFrame(loop);
      rafRunning = true;
    };

    // rAF 回调入口：本帧已被消费，先清 animId/rafRunning 再进 draw，
    // 这样回调内的续帧判定不会被自己挂着的旧旗误拦停画；同步重绘调用不走此入口，旗保持准确。
    const loop = (time: number) => {
      animId = null;
      rafRunning = false;
      draw(time, true);
    };

    // 初始尺寸/坐标/首帧：延到此处（computeArcs、draw 均已定义），再按动效偏好续帧。
    resize();

    // 尊重减少动效偏好与空航线：只保留 resize() 已画出的静态帧，不启动持续动画。
    if (!reducedMotion && arcs.length > 0) {
      rafRunning = true;
      animId = requestAnimationFrame(loop);
    }

    // 离屏暂停、入屏恢复：地图滚出视口后继续跑 rAF 纯属白烧 CPU。
    const io: IntersectionObserver | typeof noopObserver = typeof IntersectionObserver === 'function'
      ? new IntersectionObserver((entries) => {
      for (const entry of entries) {
        inView = entry.isIntersecting;
        if (reducedMotion) continue;
        if (!inView) {
          stopRaf();
        } else if (!rafRunning && arcs.length > 0) {
          rafRunning = true;
          animId = requestAnimationFrame(loop);
        }
      }
      })
      : noopObserver;
    io.observe(container);

    // r8frontui-2：data-theme 变化（深浅模式切换）时重绘，颜色不依赖整页重挂载。
    // 只画当前帧不续帧：已有动画循环会自己续帧，无循环时（如 reduced/离屏）画一帧即可看到新主题。
    // 若走默认 schedule=true，在已有 pending 帧时会再起一条 rAF 链、旧 animId 被覆盖丢失成双循环。
    const themeObserver: MutationObserver | typeof noopObserver =
      typeof MutationObserver === 'function' ? new MutationObserver(() => draw(performance.now(), false)) : noopObserver;
    themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });

    // r8frontui-2：系统减少动效偏好实时变化时切换——开则停帧只留静态单帧，
    // 关则入屏时恢复动画；此前仅挂载时取一次快照。
    const onMotionChange = (e: MediaQueryListEvent) => {
      reducedMotion = e.matches;
      if (reducedMotion) {
        stopRaf();
        draw(0);
      } else if (inView && !rafRunning) {
        rafRunning = true;
        animId = requestAnimationFrame(loop);
      }
    };
    const offMotion = onMediaChange(motionQuery, onMotionChange);

    return () => {
      // distribution 变化触发本 effect 重跑：先复位键盘轮显状态，避免新点位沿用旧下标/旧高亮代码。
      delete canvas.dataset.kbCode;
      kbIndexRef.current = -1;
      setKbAnnouncement('');
      stopRaf();
      io.disconnect();
      ro.disconnect();
      themeObserver.disconnect();
      offMotion();
      canvas.removeEventListener('mousemove', handleMouseMove);
      canvas.removeEventListener('pointerdown', handlePointerDown);
      canvas.removeEventListener('mouseleave', handleMouseLeave);
      canvas.removeEventListener('keydown', handleKeyDown);
      canvas.removeEventListener('blur', handleBlur);
    };
  }, [distribution]);

  return (
    <div
      ref={containerRef}
      className="worldmap"
      style={{
        position: 'relative',
        width: '100%',
        background: 'var(--surface-2)',
        border: '1px solid var(--border)',
        overflow: 'hidden'
      }}
    >
      <div style={{
        position: 'absolute',
        top: '12px',
        left: '16px',
        display: 'flex',
        alignItems: 'center',
        gap: '8px',
        zIndex: 10,
        pointerEvents: 'none'
      }}>
        <span style={{ fontSize: '13px', fontWeight: 500, color: 'var(--text-primary)' }}>
          全球节点分布地图
        </span>
        <span className="badge" style={{ fontSize: '10px' }}>
          真实陆地版图 · {mapEntries.length}国连通覆盖
        </span>
      </div>

      <div style={{
        position: 'absolute',
        bottom: '10px',
        left: '16px',
        fontSize: '11px',
        color: 'var(--text-secondary)',
        zIndex: 10,
        pointerEvents: 'none'
      }}>
        ● 调度中心 · 发射流光光斑表示测活连通链路 · 悬停可查看目标国家详情
      </div>

      {/* 地图本身无逐点 DOM：键盘等价路径有两条——聚焦 canvas 后方向键轮显上方每个点位
          （aria-live 播报当前国家与计数），或继续 Tab 到下方全量国家列表逐项查看。 */}
      <canvas ref={canvasRef} role="img" aria-label={canvasAriaLabel} aria-describedby="worldmap-kb-hint" tabIndex={0} style={{ display: 'block' }} />
      <span id="worldmap-kb-hint" className="visually-hidden">
        聚焦地图后可用左右方向键逐个查看国家节点数，Home 与 End 跳到首个和最后一个点位。
      </span>
      <span role="status" aria-live="polite" className="visually-hidden">{kbAnnouncement}</span>

      {tooltip && (
        <div style={{
          position: 'absolute',
          left: `${tooltip.x}px`,
          top: `${tooltip.y}px`,
          background: 'var(--surface-0)',
          color: 'var(--text-primary)',
          border: '1px solid var(--border-black)',
          padding: '4px 8px',
          fontSize: '11px',
          fontFamily: 'var(--font-mono)',
          pointerEvents: 'none',
          zIndex: 100,
          whiteSpace: 'nowrap'
        }}>
          {tooltip.text}
        </div>
      )}
    </div>
  );
};

/**
 * IsoGrid —— 等轴测菱格背景
 *
 * 为什么用这个图形：项目标志是一个等轴测菱形（宽高比 1.264，斜边约 30°）。
 * 登录页的视觉母题取自标志本身的折面角度，让页面的斜线与标志同源，
 * 而不是在标志旁边随手铺一层无关的装饰网格。
 *
 * 实现选择：用 SVG <pattern> 而非多层 CSS 渐变。
 * 两族斜线要在节点处精确相交，CSS 渐变的抗锯齿误差会让交点出现断缝；
 * SVG 的 pattern 是矢量图块，平铺时交点天然连续。
 *
 * 绘制方式：两族斜线（+30° 与 -30°）各描一遍，形成菱形网格。
 * 颜色由 currentColor 决定，因此完全跟随主题变量，无需额外配色。
 */
export function IsoGrid({ className = '' }: { className?: string }) {
  // 菱形一个周期的尺寸。斜边按 tan(30°) ≈ 0.577 推算，
  // 取 56 × 32 让交点落在整数坐标上，避免平铺时出现半像素模糊。
  const w = 56
  const h = 32

  return (
    <svg
      className={className}
      aria-hidden="true"
      width="100%"
      height="100%"
      preserveAspectRatio="none"
    >
      <defs>
        <pattern
          id="iso-lattice"
          width={w}
          height={h}
          patternUnits="userSpaceOnUse"
          patternTransform="translate(0 0)"
        >
          {/* 第一族：自左上到右下（+30°） */}
          <path d={`M 0 0 L ${w} ${h}`} stroke="currentColor" strokeWidth="1" fill="none" />
          <path d={`M 0 ${-h} L ${w} 0`} stroke="currentColor" strokeWidth="1" fill="none" />
          <path d={`M ${-w} 0 L 0 ${h}`} stroke="currentColor" strokeWidth="1" fill="none" />
          {/* 第二族：自左下到右上（-30°） */}
          <path d={`M 0 ${h} L ${w} 0`} stroke="currentColor" strokeWidth="1" fill="none" />
          <path d={`M 0 ${h * 2} L ${w} ${h}`} stroke="currentColor" strokeWidth="1" fill="none" />
          <path d={`M 0 0 L ${w} ${-h}`} stroke="currentColor" strokeWidth="1" fill="none" />
        </pattern>
      </defs>
      <rect width="100%" height="100%" fill="url(#iso-lattice)" />
    </svg>
  )
}

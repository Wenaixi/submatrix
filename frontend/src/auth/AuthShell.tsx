/**
 * AuthShell —— 登录页与初始化页共用的外壳
 *
 * 两个页面结构相同（品牌区 + 卡片），只是卡片内的字段不同，
 * 抽成外壳避免两处重复实现视觉部分。
 *
 * 布局：宽屏左右分栏（左品牌右表单），窄屏上下堆叠。
 * 左对齐而非居中：字标靠左建立阅读起点，卡片在右侧形成明确的交互区。
 */
import { ReactNode } from 'react'
import { IsoGrid } from './IsoGrid'

interface AuthShellProps {
  title: string
  subtitle: string
  children: ReactNode
  /** 卡片下方的辅助说明，如版本号 */
  footer?: ReactNode
  /** 页面右上角的浮动控件，用于主题切换等全局设置 */
  topRight?: ReactNode
}

export function AuthShell({ title, subtitle, children, footer, topRight }: AuthShellProps) {
  return (
    <div className="auth-page">
      {/* 菱格铺满整页，作为结构而非装饰：颜色取自主题变量，随主题切换 */}
      <div className="auth-grid" aria-hidden="true">
        <IsoGrid />
      </div>

      {topRight && <div className="auth-topright">{topRight}</div>}

      <main className="auth-layout">
        <section className="auth-brand">
          <BrandMark />
          <h1 className="auth-brand-name">{title}</h1>
          <p className="auth-brand-sub">{subtitle}</p>
        </section>

        <section className="auth-panel">
          <div className="auth-card">{children}</div>
          {footer && <div className="auth-footer">{footer}</div>}
        </section>
      </main>
    </div>
  )
}

/**
 * 品牌标志。
 *
 * 图形本身是透明底的黑色折纸字母 S，通过 CSS filter 在暗色主题下反转为白色。
 * 为什么不用两套图片：filter 反转会自然保留折纸的镜面高光层次，
 * 另做一张白色版本反而会丢掉这些灰阶细节。
 */
function BrandMark() {
  return (
    <img
      className="auth-mark"
      src="/static/icon/brand-mark.png"
      alt=""
      width={56}
      height={56}
    />
  )
}

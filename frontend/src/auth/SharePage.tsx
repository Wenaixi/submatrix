/**
 * SharePage —— 对外访客的分享页
 *
 * 数据来源：后端仍用 Go 模板渲染本页，但把 SharePageData 序列化成 JSON
 * 放在 <script type="application/json" id="share-data"> 里，由本组件读取。
 *
 * 为什么保留服务端注入而不是另开 JSON 接口：
 * 鉴权、CSP、匿名访问、文件列表读取全部维持原状，只把渲染层从模板换成 React。
 * 改动面越小，越不容易碰到已加固的安全逻辑。
 *
 * 安全要点（沿用原 share.js 的实现）：
 * - 分享码走隐藏表单 POST 到 /sub/verify，不进 URL、不进浏览器历史
 * - 复制链接不含分享码：验证状态由 HttpOnly Cookie 承载
 * - 服务端注入的 HTML 片段（HeaderIcon 等）是可信的模板产物，直接渲染
 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { IsoGrid } from './IsoGrid'
import { ThemeSwitch } from '../components/ThemeSwitch'
import { absoluteShareURL } from '../shareUrl'
import {
  ThemePreference,
  applyTheme,
  readPreference,
  resolveTheme,
  watchSystemTheme,
} from './theme'

/** 后端注入的页面数据，字段与 Go 的 SharePageData 一一对应 */
interface ShareData {
  // r8frontui-9 不变量：HeaderIcon / Description / ExtraHint 三个 HTML 片段仅由后端
  // Go 常量（svg* / template.HTML 字面量，见 app/share_utils.go、share_handler.go）
  // 填充，不变量是「仅常量不变量」——后端不得把用户输入、配置值或组名拼进这三个字段；
  // 前端只按可信模板产物做 dangerouslySetInnerHTML，后端填充处须保持常量来源，
  // 若后端已有注释则只补断言守卫，前端不改渲染方式。
  HeaderIcon?: string
  HeaderTitle?: string
  Description?: string
  ExtraHint?: string
  FooterText?: string
  ShowInput?: boolean
  BadgeStyle?: string
  BadgeText?: string
  Files?: Array<{ Name: string; Size: string; ModTime: string }>
  /** 可直接填进客户端的订阅直链（含分享码）。分享已启用时才有。 */
  SubscriptionURL?: string
  UniversalURL?: string
}

/** 从页面读取注入的数据。缺失时返回空对象，页面降级为无数据的提示态而非白屏。 */
function readShareData(): ShareData {
  const el = document.getElementById('share-data')
  if (!el || !el.textContent) return {}
  try {
    return JSON.parse(el.textContent) as ShareData
  } catch {
    return {}
  }
}

// r8frontui-9 最小防线：后端只应注入可信常量片段。这里做白名单/形态校验，
// 不改变正常常量渲染；遇到异常内容直接降级为空，不执行危险片段。
const TRUSTED_SHARE_ICONS = new Set([
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><polyline points="9 12 11 14 15 10"/></svg>',
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><circle cx="12" cy="11" r="2"/><line x1="12" y1="13" x2="12" y2="16"/></svg>',
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/><line x1="8" y1="15" x2="16" y2="19" stroke-dasharray="2 2"/></svg>',
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><line x1="15" y1="9" x2="9" y2="15"/><line x1="9" y1="9" x2="15" y2="15"/></svg>',
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M13 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z"/><polyline points="13 2 13 9 20 9"/><path d="M10 14a2 2 0 0 1 4 0c0 1.5-2 1.5-2 3"/><circle cx="12" cy="19" r=".5" fill="currentColor"/></svg>',
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/></svg>',
]);

function safeIconHTML(raw?: string): string {
  const v = raw ?? '';
  if (!v) return '';
  if (TRUSTED_SHARE_ICONS.has(v)) return v;
  // 兼容后端同形常量微调：只接受纯 SVG 片段，且不含脚本/事件属性。
  if (v.startsWith('<svg ') && v.endsWith('</svg>') && !/<script|on\w+\s*=|javascript:/i.test(v)) return v;
  return '';
}

function safeHintHTML(raw?: string): string {
  const v = raw ?? '';
  if (!v) return '';
  // Description/ExtraHint 只允许后端可信常量使用的极小标签白名单（code/br/strong/em/a[href^=http]）。
  // 命中危险片段或非白名单标签/属性时直接降级为空串，不渲染。
  if (/javascript:/i.test(v)) return '';
  if (/<\s*\/?\s*(script|style|iframe|object|embed|img|svg|math|template|form|input|button|link|meta|base)\b/i.test(v)) return '';
  if (/\son\w+\s*=/i.test(v)) return '';

  const tagRe = /<\/?([a-z0-9]+)(\s[^>]*)?>/gi;
  let m: RegExpExecArray | null;
  while ((m = tagRe.exec(v))) {
    const tag = m[1].toLowerCase();
    const attrs = (m[2] || '').trim();
    if (!['code', 'br', 'strong', 'em', 'a'].includes(tag)) return '';
    if (tag === 'br') {
      if (attrs && attrs !== '/') return '';
      continue;
    }
    if (tag === 'a') {
      if (m[0].startsWith('</')) {
        if (attrs) return '';
        continue;
      }
      // 仅允许 href 指向 http/https；可选 rel/target 但限制为安全固定值。
      const allowed = /^\s+href\s*=\s*("https?:\/\/[^"]*"|'https?:\/\/[^']*')(?:\s+rel\s*=\s*("noopener noreferrer"|'noopener noreferrer'|"noreferrer noopener"|'noreferrer noopener'))?(?:\s+target\s*=\s*("_blank"|'_blank'))?\s*$/i;
      if (!allowed.test(m[2] || '')) return '';
      continue;
    }
    // code/strong/em 不允许任何属性
    if (attrs) return '';
  }

  // 拒绝孤立的 '<' / '>'（避免畸形片段绕过）
  const stripped = v.replace(/<\/?(?:code|br|strong|em|a)(?:\s[^>]*)?\/?>/gi, '');
  if (/[<>]/.test(stripped)) return '';
  return v;
}

export function SharePage() {
  const data = useMemo(readShareData, [])
  const [code, setCode] = useState('')
  const [copied, setCopied] = useState('')
  // 复制反馈共用一个定时器：连点多个按钮时只保留最后一次；重按与卸载都要清掉。
  const copyTimer = useRef<number | null>(null)

  const flashCopied = useCallback((key: string) => {
    setCopied(key)
    if (copyTimer.current !== null) window.clearTimeout(copyTimer.current)
    copyTimer.current = window.setTimeout(() => setCopied(''), 2000)
  }, [])

  useEffect(() => () => {
    if (copyTimer.current !== null) window.clearTimeout(copyTimer.current)
  }, [])

  const [themePref, setThemePref] = useState<ThemePreference>(() => readPreference())

  // 访客也能选主题；「自动」时跟随系统变化。
  // 这里刻意只写 localStorage 不同步服务端：访客没有会话，POST /admin/theme
  // 必然 401，虽不影响本地生效，但每条都是一次无意义的访问日志污染。
  useEffect(() => {
    applyTheme(resolveTheme(themePref))
    try {
      localStorage.setItem('submatrix_theme', themePref)
    } catch {
      // 隐私模式下不可写，当前页面已生效
    }
    if (themePref !== 'auto') return
    return watchSystemTheme(t => applyTheme(t))
  }, [themePref])

  /**
   * 分享码提交：用隐藏表单做普通导航。
   * 不能改成 fetch —— 服务端在 302 响应里种 Cookie，必须是真实导航才会写入。
   */
  const verify = useCallback(() => {
    const v = code.trim()
    if (!v) return
    const form = document.createElement('form')
    form.method = 'POST'
    form.action = '/sub/verify'
    const input = document.createElement('input')
    input.type = 'hidden'
    input.name = 'code'
    input.value = v
    form.appendChild(input)
    document.body.appendChild(form)
    form.submit()
  }, [code])

  /**
   * 复制订阅直链。链接里不带分享码，验证状态由 Cookie 承担。
   * 非安全上下文（http + 非 localhost）没有 navigator.clipboard，需要降级。
   */
  const copy = useCallback(async (name: string) => {
    const url = `${window.location.origin}/sub/${encodeURIComponent(name)}`
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(url)
        flashCopied(name)
        return
      }
      const ta = document.createElement('textarea')
      ta.value = url
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.focus()
      ta.select()
      const ok = document.execCommand('copy')
      document.body.removeChild(ta)
      if (ok) {
        flashCopied(name)
        return
      }
    } catch {
      // 走手动提示
    }
    // 复制失败时让用户手动取走，而不是误报已复制
    window.prompt('请手动复制链接：', url)
  }, [flashCopied])

  /**
   * 复制订阅直链。与 copy 分开是因为这里复制的是固定地址而不是文件名，
   * 且地址里含分享码，属于敏感内容，不做任何改写。
   */
  const copyText = useCallback(async (url: string, key: string) => {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(url)
        flashCopied(key)
        return
      }
      const ta = document.createElement('textarea')
      ta.value = url
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.focus()
      ta.select()
      const ok = document.execCommand('copy')
      document.body.removeChild(ta)
      if (ok) {
        flashCopied(key)
        return
      }
    } catch {
      // 走手动提示
    }
    window.prompt('请手动复制订阅地址：', url)
  }, [flashCopied])

  const hasFiles = Boolean(data.Files && data.Files.length > 0)

  return (
    <div className="auth-page share-page">
      <div className="auth-grid" aria-hidden="true">
        <IsoGrid />
      </div>

      <div className="auth-topright">
        <ThemeSwitch value={themePref} onChange={setThemePref} />
      </div>

      <main className="share-layout">
        <header className="share-head">
          {/* 服务端注入的是可信图标片段（来自 Go 模板常量），此处仅渲染通过最小校验的片段 */}
          <div className="share-icon" dangerouslySetInnerHTML={{ __html: safeIconHTML(data.HeaderIcon) }} />
          {data.BadgeText && (
            <span className={`share-badge is-${data.BadgeStyle ?? 'idle'}`}>{data.BadgeText}</span>
          )}
          <h1 className="share-title">{data.HeaderTitle ?? '分享'}</h1>
          {safeHintHTML(data.Description) && (
            <p className="share-desc" dangerouslySetInnerHTML={{ __html: safeHintHTML(data.Description) }} />
          )}
        </header>

        {data.ShowInput && (
          <form
            className="auth-form share-verify"
            onSubmit={e => {
              e.preventDefault()
              verify()
            }}
          >
            <div className="auth-field">
              <label htmlFor="share-code">分享码</label>
              <input
                id="share-code"
                type="text"
                value={code}
                onChange={e => setCode(e.target.value)}
                autoComplete="off"
              />
            </div>
            <button className="auth-submit" type="submit">
              验证并进入
            </button>
          </form>
        )}

        {data.UniversalURL && (
          <div className="share-sub">
            <label className="share-sub-label" htmlFor="share-universal-url">
              通用订阅地址（自动识别客户端，推荐复制这一条）
            </label>
            <div className="share-sub-row">
              <input
                id="share-universal-url"
                type="text"
                readOnly
                value={absoluteShareURL(data.UniversalURL)}
                onFocus={e => e.currentTarget.select()}
                spellCheck={false}
              />
              <button
                className="auth-ghost share-copy"
                type="button"
                onClick={() => copyText(absoluteShareURL(data.UniversalURL!), '__universal')}
              >
                {copied === '__universal' ? '已复制' : '复制'}
              </button>
            </div>
            <p className="share-hint">
              客户端会自动得到匹配格式：Clash/Mihomo 拿规则配置，Surge/Loon/QX 拿各自格式，
              sing-box 拿 JSON，Shadowrocket 拿 Base64 节点列表。
              也可追加 <code>&amp;target=surge</code> 强制指定格式。
            </p>
          </div>
        )}

        {data.SubscriptionURL && (
          <div className="share-sub">
            <label className="share-sub-label" htmlFor="share-sub-url">
              订阅地址（填进 Clash / Mihomo 等客户端）
            </label>
            <div className="share-sub-row">
              <input
                id="share-sub-url"
                type="text"
                readOnly
                value={absoluteShareURL(data.SubscriptionURL)}
                onFocus={e => e.currentTarget.select()}
                spellCheck={false}
              />
              <button
                className="auth-ghost share-copy"
                type="button"
                onClick={() => copyText(absoluteShareURL(data.SubscriptionURL!), '__sub')}
              >
                {copied === '__sub' ? '已复制' : '复制'}
              </button>
            </div>
          </div>
        )}

        {hasFiles && (
          <ul className="share-files">
            {data.Files!.map(f => (
              <li key={f.Name} className="share-file">
                <span className="share-file-name">{f.Name}</span>
                <span className="share-file-meta">
                  {f.Size} · {f.ModTime}
                </span>
                <button
                  className="auth-ghost share-copy"
                  type="button"
                  onClick={() => copy(f.Name)}
                >
                  {copied === f.Name ? '已复制' : '复制链接'}
                </button>
              </li>
            ))}
          </ul>
        )}

        {safeHintHTML(data.ExtraHint) && (
          <p className="share-hint" dangerouslySetInnerHTML={{ __html: safeHintHTML(data.ExtraHint) }} />
        )}

        {data.FooterText && <footer className="share-foot">{data.FooterText}</footer>}
      </main>
    </div>
  )
}

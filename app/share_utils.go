// Package app: share_utils.go
package app

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// FileEntry 表示目录中的单个文件条目
//
// URL / Note 供「按组分享页」使用：该页要给出可直接复制的完整直链，
// 并说明每个文件的内容差异（是否有规则、面向哪个客户端）。
// 老的 /sub 加密分享目录页只填 Name/Size/ModTime，这两个字段留空即可。
type FileEntry struct {
	Name    string
	Size    string
	ModTime string
	URL     string
	Note    string
}

// SharePageData 定义渲染 share.html 所需的全部数据
type SharePageData struct {
	Title       string
	HeaderColor string
	HeaderIcon  template.HTML // 允许内联 SVG，不转义
	HeaderTitle string
	Description template.HTML // 允许 <code> 等标签
	ExtraHint   template.HTML
	FooterText  string
	ShowInput   bool
	BadgeStyle  string // "success" | "warning" | "danger" | "idle"
	BadgeText   string
	Files       []FileEntry
	ShareCode   string
	// SubscriptionURL 可直接填进客户端的订阅直链；仅「分享已启用」时填。
	SubscriptionURL string
	// UniversalURL 是按 User-Agent 自动选格式的通用订阅直链。
	//
	// 与 SubscriptionURL 的区别：后者固定指向某一种格式（默认 mihomo.yaml），
	// 前者让客户端自己报上身份，后端发文对应的那一份。对分发方最友好：
	// 同一个链接发给 Clash / Surge / sing-box / Shadowrocket 用户都不用改。
	UniversalURL string
}

// sharePageView 是交给 React 读取的视图数据。
//
// 为什么不直接把 SharePageData 序列化：其中 HeaderIcon / Description / ExtraHint
// 是 template.HTML，序列化后前端拿到的仍是 HTML 字符串，字段语义容易混淆；
// 而且 ShareCode 等内部字段不该下发到页面。这里显式挑出前端真正需要的字段。
//
// HTML 片段（图标、含 <code> 的说明）是服务端模板常量生成的，
// 内容完全由本程序控制，不含用户输入，前端可直接渲染。
type sharePageView struct {
	HeaderIcon  string      `json:"HeaderIcon,omitempty"`
	HeaderTitle string      `json:"HeaderTitle,omitempty"`
	Description string      `json:"Description,omitempty"`
	ExtraHint   string      `json:"ExtraHint,omitempty"`
	FooterText  string      `json:"FooterText,omitempty"`
	ShowInput   bool        `json:"ShowInput,omitempty"`
	BadgeStyle  string      `json:"BadgeStyle,omitempty"`
	BadgeText   string      `json:"BadgeText,omitempty"`
	Files       []FileEntry `json:"Files,omitempty"`
	// SubscriptionURL 可直接填进客户端的订阅直链（含分享码）。
	//
	// 【2026-12-06】此前页面上只说「文件直链需带 ?code= 参数」，访客要自己拼；
	// 大多数人直接把浏览器地址栏里的 /share/<id> 粘进客户端，拿到的是本页 HTML，
	// 在客户端里报 `line 6: mapping values are not allowed in this context`。
	// 现在页面直接把完整直链摆出来，点一下就能复制。
	SubscriptionURL string `json:"SubscriptionURL,omitempty"`
	// UniversalURL 按 UA 自动返回对应格式的通用订阅直链。
	UniversalURL string `json:"UniversalURL,omitempty"`
}

// 定义内联svg图标
const (
	// svgShieldCheck 盾牌+对勾：验证通过
	svgShieldCheck = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><polyline points="9 12 11 14 15 10"/></svg>`

	// svgShieldLock：盾牌 + 中央锁孔
	svgShieldLock = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><circle cx="12" cy="11" r="2"/><line x1="12" y1="13" x2="12" y2="16"/></svg>`

	// svgLockOff 锁已关：分享禁用
	svgLockOff = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/><line x1="8" y1="15" x2="16" y2="19" stroke-dasharray="2 2"/></svg>`

	// svgXCircle 圆圈叉：验证失败
	svgXCircle = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><line x1="15" y1="9" x2="9" y2="15"/><line x1="9" y1="9" x2="15" y2="15"/></svg>`

	// svgFileQuestion：文件存在但找不到，问号比叉号语义更准确
	svgFileQuestion = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M13 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z"/><polyline points="13 2 13 9 20 9"/><path d="M10 14a2 2 0 0 1 4 0c0 1.5-2 1.5-2 3"/><circle cx="12" cy="19" r=".5" fill="currentColor"/></svg>`

	// svgFolder 文件夹：公开分享
	svgFolder = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/></svg>`
)

// renderSharePage 统一渲染 share.html 页面
func renderSharePage(c *gin.Context, statusCode int, data SharePageData) {
	// 自动为标题追加品牌名
	if !strings.HasSuffix(data.Title, "SubMatrix") {
		data.Title += " - SubMatrix"
	}

	// 组装交给 React 的视图数据
	view := sharePageView{
		HeaderIcon:      string(data.HeaderIcon),
		HeaderTitle:     data.HeaderTitle,
		Description:     string(data.Description),
		ExtraHint:       string(data.ExtraHint),
		FooterText:      data.FooterText,
		ShowInput:       data.ShowInput,
		BadgeStyle:      data.BadgeStyle,
		BadgeText:       data.BadgeText,
		Files:           data.Files,
		SubscriptionURL: data.SubscriptionURL,
		UniversalURL:    data.UniversalURL,
	}
	payload, err := json.Marshal(view)
	if err != nil {
		// 序列化失败不该让页面整体 500，降级为无数据的提示页
		payload = []byte("{}")
	}

	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.HTML(statusCode, "share.html", gin.H{
		"Title": data.Title,
		// template.JS 告诉 html/template 这是已序列化的 JS 字面量，
		// 在 <script type="application/json"> 上下文里不会被二次转义，
		// 同时保留对 </script> 序列的安全处理。
		"PageDataJSON": template.JS(payload),
	})
}

// serveFileNoCache 以禁缓存方式返回文件内容（纯文本）
func serveFileNoCache(c *gin.Context, absPath string) {
	data, err := os.ReadFile(absPath)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	// 为文件分享添加订阅信息响应头
	c.Header("subscription-userinfo", buildSubscriptionInfo())
	c.Data(http.StatusOK, "text/plain; charset=utf-8", data)
}

// equalConstantTime 恒定时间字符串比较，防时序攻击
func equalConstantTime(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// legacySubAllowedFiles 是旧加密分享目录（output/sub）专用的窄白名单。
//
// 不能直接复用 shareAllowedFiles：那里放行 mihomo.yaml 的前提是
// save 层落盘前无条件剥离 token，而旧目录是旧架构遗留文件，
// 新流程不会重写它们，其中可能仍内嵌旧 api-key。
// history.yaml 保留上游订阅 URL（含 token），同样不得下发。
var legacySubAllowedFiles = map[string]bool{
	"all.yaml":     true,
	"all-raw.yaml": true,
}

// legacySubFileAllowed 判定旧加密分享目录（output/sub）里的文件是否可下发。
//
// APPWEB-9：该目录此前只做穿越校验，凭全局分享密码即可下载目录内任意文件。
// 旧架构产物可能内嵌过旧 api-key，history.yaml 更是保留了上游订阅 URL，
// 因此这里只用窄白名单，且列表页与文件下发共用同一判据。
func legacySubFileAllowed(name string) bool {
	return legacySubAllowedFiles[filepath.Base(name)]
}

// publicShareExtensions 是公开分享目录（output/more）允许的扩展名。
//
// APPWEB-9：该目录匿名可达，此前任意文件都能下载，等同通用匿名文件服务器。
// 这里只放行订阅文本类文件；脚本、归档、数据库等一律拒绝。
// 扩展名白名单无法区分同后缀的敏感内容（如某个 .yaml 内部文件），
// 该目录的内容由管理员主动放入，属其显式公开意图。
var publicShareExtensions = map[string]bool{
	".yaml": true, ".yml": true, ".json": true, ".conf": true, ".txt": true,
}

// publicShareFileAllowed 判定公开分享目录里的文件是否可下发（单文件名 + 扩展名）。
func publicShareFileAllowed(name string) bool {
	name = filepath.Base(name)
	return publicShareExtensions[strings.ToLower(filepath.Ext(name))]
}

// filterDirFiles 按判定函数过滤列表页条目。
// 列表页展示与文件下发必须同一判据，否则会出现「列表里有、点了却 403」。
func filterDirFiles(files []FileEntry, allowed func(string) bool) []FileEntry {
	out := files[:0]
	for _, f := range files {
		if allowed(f.Name) {
			out = append(out, f)
		}
	}
	return out
}

// readDirFiles 读取目录下所有文件，返回 FileEntry 列表
func readDirFiles(dirPath string) []FileEntry {
	entries, _ := os.ReadDir(dirPath)
	var files []FileEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, FileEntry{
			Name:    e.Name(),
			Size:    strconv.FormatFloat(float64(info.Size())/1024, 'f', 1, 64) + " KB",
			ModTime: info.ModTime().Format("01-02 15:04"),
		})
	}
	return files
}

// subShareCookieName 是加密分享验证通过后种下的会话 Cookie。
//
// 【2026-11-26 加固】此前验证通过后，把全局 share-password 明文塞进
// SharePageData.ShareCode，模板再把它拼进文件直链（/sub/<密码>/<文件>）
// 和按钮的 data-code。后果：密码随页面源码、截图、「复制订阅链接」进入剪贴板、
// 浏览器历史与代理日志，而它是**全局**密码，泄漏一次整个加密分享体系失效。
//
// 现在改为：验证通过后种一枚 HttpOnly Cookie，页面与后续请求都不再出现密码。
// Cookie 存的是 sha256("sub-share|" + share-password) 的十六进制摘要，
// 不落明文；轮换 share-password 后旧 Cookie 自动失效。
const subShareCookieName = "scp_sub_share"

// subShareCookieValue 计算分享会话 Cookie 的值（摘要而非明文）。
func subShareCookieValue(password string) string {
	sum := sha256.Sum256([]byte("sub-share|" + password))
	return hex.EncodeToString(sum[:16])
}

// setSubShareCookie 下发分享会话 Cookie。
// Path 限定在 /sub 与 /share 之下，避免影响主控台接口。
func setSubShareCookie(c *gin.Context, password string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     subShareCookieName,
		Value:    subShareCookieValue(password),
		Path:     SubPath,
		MaxAge:   3600, // 一小时后需重新验证，降低 Cookie 泄漏的窗口
		HttpOnly: true,
		Secure:   isHTTPSRequest(c),
		SameSite: http.SameSiteLaxMode,
	})
}

// hasValidSubShareCookie 判断请求是否已通过分享码验证。
func hasValidSubShareCookie(c *gin.Context, password string) bool {
	got, err := c.Cookie(subShareCookieName)
	if err != nil || got == "" {
		return false
	}
	return equalConstantTime(got, subShareCookieValue(password))
}

// handleSubVerify 是分享码的 POST 验证端点。
//
// 为什么需要它：分享页此前用 window.location.href = "/sub/<码>/" 跳转，
// 分享码会明文进入浏览器历史、地址栏、截图与上游代理日志。
// 而 setSubShareCookie 的注释明确写着这次加固的目的就是「不要把全局密码塞进 URL」，
// 前端这条旧跳转正好绕过了它。
//
// 现在改为：页面把码放在 POST 请求体里提交到这里，服务端校验通过后
// 种下 HttpOnly Cookie 并 302 到不带码的 /sub/。
// 分享码只存在于请求体，不进入任何可留存的载体。
//
// 安全性：SameSite=Lax 下跨站 POST 不会携带本站 Cookie，且本端点
// 只做「校验并种 Cookie」，不执行任何破坏性操作，因此不需要额外 CSRF 令牌。
func (app *App) handleSubVerify(c *gin.Context) {
	serverPassword := currentConfig().SharePassword
	if serverPassword == "" {
		c.String(http.StatusForbidden, "加密分享功能未开启")
		return
	}

	// 【安全修复 2026-12-01】体积上限与限流都必须早于任何 body 读取。
	//
	// 原顺序是 c.PostForm("code") → ShouldBindJSON → allowRequest：
	// 而 PostForm 会触发 ParseMultipartForm（默认 32MB 进内存、超出部分写临时文件），
	// 也就是说匿名攻击者在**限流生效之前**就能用超大表单打爆内存或拖垮磁盘。
	// 这条路由注册在裸 router 上（server.go 的 router.POST(SubPath+"/verify", ...)），
	// 完全匿名可达。
	//
	// 分享码正常几十字节，4KB 已经非常宽松。先限流再读 body 还有一层好处：
	// 被限流的请求连表单都不必解析。
	// 【APPWEB-3】改走失败计数退避（5 次/窗口+5 分钟冷却），不再用 60/min 固定窗口桶。
	src := getClientIP(c)
	if !globalShareThrottle.allow(src) {
		c.String(http.StatusTooManyRequests, "尝试次数过多，请稍后再试")
		return
	}
	// NEW-1：预占后所有非 fail/success 出口必须 release，否则 pending 永久挂住
	// （gcLocked 只删 pending==0 的条目，饱和后假性限流不可自愈）。
	// fail/success 会整删条目，故 release 在其后为 no-op，defer 统一兜底安全。
	defer globalShareThrottle.release(src)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)

	// 同时接受表单与 JSON 两种提交方式，方便前端与 curl 调试。
	code := c.PostForm("code")
	if code == "" {
		var body struct {
			Code string `json:"code"`
		}
		if err := c.ShouldBindJSON(&body); err == nil {
			code = body.Code
		}
	}
	code = strings.TrimSpace(code)

	// 退避预占已在函数开头完成（APPWEB-3），这里比对后结算：失败记 fail、成功清零。
	if code == "" || !equalConstantTime(code, serverPassword) {
		if !globalShareThrottle.fail(src) {
			c.String(http.StatusTooManyRequests, "尝试次数过多，请稍后再试")
			return
		}
		// 失败也重定向回分享页，由页面重新显示输入框——
		// 不在此处回显错误码，避免分享码经 URL 回流。
		c.Redirect(http.StatusFound, SubPath+"/?err=1")
		return
	}

	globalShareThrottle.success(src)
	setSubShareCookie(c, serverPassword)
	// 302 到不带码的页面：此后访问全靠 Cookie，URL 里不再有密码。
	c.Redirect(http.StatusFound, SubPath+"/")
}

// handleEncryptedShare 处理加密分享目录 /sub/:code/*filepath
//
// 访问流程：
//  1. 未配置 share-password → 403 提示已锁定
//  2. 已持有效分享 Cookie（或本次带对分享码）→ 放行
//  3. 未验证 → 401 显示输入框
//  4. 分享码错误 → 401 显示错误提示
//  5. 验证通过且无子路径 → 200 展示文件列表（种 Cookie）
//  6. 验证通过有子路径 → 返回文件内容
func (app *App) handleEncryptedShare(basePath string) gin.HandlerFunc {
	return func(c *gin.Context) {
		inputCode := c.Param("code")
		relPath := c.Param("filepath")
		serverPassword := currentConfig().SharePassword

		// ① 未配置密码，分享功能关闭
		if serverPassword == "" {
			renderSharePage(c, http.StatusForbidden, SharePageData{
				Title:       "访问已锁定",
				HeaderColor: "var(--muted)",
				HeaderIcon:  template.HTML(svgLockOff),
				HeaderTitle: "加密分享未开放",
				Description: template.HTML("管理员尚未配置 <code>share-password</code>，加密分享功能已关闭。"),
				BadgeStyle:  "danger",
				BadgeText:   "Locked",
			})
			return
		}

		// ② 本次带了正确分享码 → 种 Cookie 后放行（此后页面不再回显密码）
		//    也支持 /sub/<文件名> 这种「已持 Cookie、地址不带码」的形态：
		//    此时 code 参数实际是文件名，由 Cookie 完成鉴权。
		verified := false
		hasCookie := hasValidSubShareCookie(c, serverPassword)
		// 【APPWEB-3】URL 直带码与 POST 验证共用同一退避桶（globalShareThrottle），
		// 预占在比对前、失败记 fail、成功清零，防换端点绕过。
		src := getClientIP(c)
		throttled := false
		if inputCode != "" && !hasCookie {
			if !globalShareThrottle.allow(src) {
				throttled = true
			} else {
				// NEW-1：同 handleSubVerify，预占统一 defer release 兜底；
				// fail/success 后 release 为 no-op。
				defer globalShareThrottle.release(src)
			}
		}
		if throttled {
			c.String(http.StatusTooManyRequests, "尝试次数过多，请稍后再试")
			return
		}
		if inputCode != "" && equalConstantTime(inputCode, serverPassword) {
			if !hasCookie {
				globalShareThrottle.success(src)
			}
			setSubShareCookie(c, serverPassword)
			verified = true
		} else if hasCookie {
			verified = true
			// appweb-11（fix-later）：URL 明文密码直达入口（/sub/<密码>/...）仍在。
			// 复访走 Cookie、页面不带密码；此入口仅为首次分享链接保留，
			// 关闭属破坏性变更，需单独排期。
			// 地址形如 /sub/<文件名>：把该段当文件路径处理。
			//
			// 【修复 2026-12-04】必须同时接受 relPath == "/"。
			// 路由是 gin 的 catch-all（SubPath+":code/*filepath"），而 catch-all
			// **要求路径以 / 结尾**才能匹配。浏览器请求模板里给出的 /sub/all.yaml
			// 会先被 gin 301 到 /sub/all.yaml/，此时 code="all.yaml"、filepath="/"。
			// 原先只处理 relPath == "" 的形态，"/" 漏进下方「无子路径 → 渲染列表页」
			// 的分支，于是加密分享页点任何文件下载都只拿到 HTML 列表页，
			// 订阅内容永远取不到 —— 加密分享功能整体不可用。
			if inputCode != "" && (relPath == "" || relPath == "/") {
				relPath = "/" + inputCode
				inputCode = ""
			}
		}

		// ③ 未通过验证，显示输入框或错误提示
		if !verified {
			if inputCode != "" && !hasCookie {
				if !globalShareThrottle.fail(src) {
					c.String(http.StatusTooManyRequests, "尝试次数过多，请稍后再试")
					return
				}
			}
			if inputCode == "" {
				renderSharePage(c, http.StatusUnauthorized, SharePageData{
					Title:       "加密分享",
					HeaderColor: "var(--accent)",
					HeaderIcon:  template.HTML(svgShieldLock),
					HeaderTitle: "需要验证",
					Description: template.HTML("此订阅目录受分享码保护，验证通过后可查看并复制订阅直链。"),
					ShowInput:   true,
					BadgeStyle:  "idle",
					BadgeText:   "Encrypted",
					ExtraHint:   template.HTML("历次检测可用节点保存在本目录 <code>history.yaml</code>，上次检测结果见 <code>all.yaml</code>。"),
				})
				return
			}
			renderSharePage(c, http.StatusUnauthorized, SharePageData{
				Title:       "验证失败",
				HeaderColor: "var(--danger)",
				HeaderIcon:  template.HTML(svgXCircle),
				HeaderTitle: "分享码错误",
				Description: template.HTML("您输入的分享码有误，请检查后重试。"),
				ShowInput:   true,
				BadgeStyle:  "danger",
				BadgeText:   "Auth Failed",
			})
			return
		}

		// ④ 验证通过且无子路径 → 展示文件列表
		//    ShareCode 留空：验证已由 Cookie 承担，页面不再携带明文密码。
		if relPath == "" || relPath == "/" {
			renderSharePage(c, http.StatusOK, SharePageData{
				Title:       "加密分享",
				HeaderColor: "var(--success)",
				HeaderIcon:  template.HTML(svgShieldCheck),
				HeaderTitle: "验证成功",
				Description: template.HTML("以下是可用的订阅文件，订阅直链请勿随意公开。"),
				BadgeStyle:  "success",
				BadgeText:   "Verified",
				// 列表页与文件下发同一判据：只展示真正能下载的白名单文件。
				Files: filterDirFiles(readDirFiles(basePath), legacySubFileAllowed),
				FooterText:  "Encrypted Access",
				ExtraHint:   template.HTML("历次检测可用节点保存在本目录 <code>history.yaml</code>，上次检测结果见 <code>all.yaml</code>。"),
			})
			return
		}

		// ⑤ 验证通过，有子路径 → 防路径穿越后返回文件
		absPath := filepath.Join(basePath, filepath.Clean(relPath))
		// 判据用 filepath.Rel 而非字符串前缀比较。
		// 前缀比较对「basePath 的兄弟目录」不成立：basePath=output/sub 时，
		// output/subevil/all.yaml 也以 "output/sub" 开头，HasPrefix 会误判为合法。
		// Rel 直接回答「目标相对 basePath 往哪走」，以 .. 开头或为绝对路径即拒绝。
		rel, relErr := filepath.Rel(basePath, absPath)
		if relErr != nil || rel == "." || filepath.IsAbs(rel) ||
			rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		if _, err := os.Stat(absPath); err != nil {
			// 文件不存在时渲染错误页，而非空响应
			renderSharePage(c, http.StatusNotFound, SharePageData{
				Title:       "文件未找到",
				HeaderColor: "var(--danger)",
				HeaderIcon:  template.HTML(svgFileQuestion),
				HeaderTitle: "文件不存在",
				Description: template.HTML("请求的文件不存在或已被移除，请返回列表重新选择。"),
				BadgeStyle:  "danger",
				BadgeText:   "Not Found",
			})
			return
		}
		// APPWEB-9：白名单必须在读取之前判定（Stat 只说明存在）。
		if !legacySubFileAllowed(absPath) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		// APPWEB-7：词法判界后再按真实路径判一次，防目录内软链指向外部。
		realPath, ok := resolveUnderDir(basePath, absPath)
		if !ok {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		serveFileNoCache(c, realPath)
	}
}

// handleFileShare 处理公开分享 /more/*filepath（无鉴权）
func (app *App) handleFileShare(basePath string, _ bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		relPath := c.Param("filepath")

		// 无子路径 → 显示公开分享提示（不列举文件）
		if relPath == "" || relPath == "/" {
			renderSharePage(c, http.StatusOK, SharePageData{
				Title:       "公开分享",
				HeaderColor: "var(--idle)",
				HeaderIcon:  template.HTML(svgFolder),
				HeaderTitle: "公开资源目录",
				Description: template.HTML("无需鉴权，对应服务器目录 <code>output/more/</code>，文件列表已隐匿，请直接使用完整链接访问 <code>http://localhost:8199/more/file.*</code>。"),
				BadgeStyle:  "warning",
				BadgeText:   "Public",
				FooterText:  "Open Access",
				ExtraHint:   template.HTML("历次检测可用节点保存在本目录 <code>history.yaml</code>，上次检测结果见 <code>all.yaml</code>。"),
			})
			return
		}

		// 防路径穿越（与 handleEncryptedShare 同一判据，统一用 filepath.Rel）
		absPath := filepath.Join(basePath, filepath.Clean(relPath))
		rel, relErr := filepath.Rel(basePath, absPath)
		if relErr != nil || rel == "." || filepath.IsAbs(rel) ||
			rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		if _, err := os.Stat(absPath); err != nil {
			// 文件不存在时渲染错误页
			renderSharePage(c, http.StatusNotFound, SharePageData{
				Title:       "文件未找到",
				HeaderColor: "var(--danger)",
				HeaderIcon:  template.HTML(svgFileQuestion),
				HeaderTitle: "文件不存在",
				Description: template.HTML("请求的公开文件不存在或已被移除。"),
				BadgeStyle:  "danger",
				BadgeText:   "Not Found",
			})
			return
		}
		// APPWEB-9：匿名目录只放行订阅文本类扩展名。
		if !publicShareFileAllowed(absPath) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		// APPWEB-7：同上，真实路径判界。
		realPath, ok := resolveUnderDir(basePath, absPath)
		if !ok {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		serveFileNoCache(c, realPath)
	}
}

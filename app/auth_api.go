package app

// 本文件是管理面板的登录接口层：只负责 HTTP 语义（解析、状态码、Cookie），
// 校验逻辑全部委托给 auth.go，两层分开便于单测。

import (
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// loginRequest 是登录请求体。
type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleLogin 校验账号密码并下发会话 Cookie。
//
// 失败时统一返回「用户名或密码错误」：区分「用户不存在」与「密码错误」
// 会让攻击者能枚举出有效用户名。
func (app *App) handleLogin(c *gin.Context) {
	// 【安全修复 2026-12-01】体积上限与限流都必须早于 body 解析。
	//
	// 原顺序是 ShouldBindJSON（:28）→ throttle.allow（:52）：
	// 匿名攻击者在限流生效**之前**就能提交任意大小的 JSON，
	// gin 会把它整包读进内存 → 单个请求即可打爆内存，
	// 而限流本来要防的正是这类滥用。登录请求体正常几十字节，1KB 非常宽松。
	//
	// 先限流再解析还有一层意义：被限流的请求连 JSON 都不必解析，
	// 少一次分配。注意限流只依赖 getClientIP，与请求体无关，顺序可以安全对调。
	source := getClientIP(c)
	throttle := app.loginThrottleState()
	if !throttle.allow(source, time.Now()) {
		slog.Warn("登录被限流拒绝", "ip", source)
		rejectThrottled(c)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<10)

	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		throttle.release(source)
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式错误"})
		return
	}
	req.Username = strings.TrimSpace(req.Username)

	a := app.currentAuth()
	if a == nil {
		throttle.release(source)
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "凭据未加载，请检查 auth.json 或删除后重启以重新生成",
		})
		return
	}

	// 限流判定已在函数开头完成（见上），这里直接进入凭据校验。

	// 用户名不等时也走一次 bcrypt 比对，让两条失败路径耗时接近，
	// 避免通过响应时间差判断用户名是否存在。
	userOK := req.Username == a.Username
	if !userOK {
		_ = a.VerifyPassword("dummy-password-for-timing")
	}
	if !userOK || !a.VerifyPassword(req.Password) {
		// 记录失败尝试用于事后追溯（不含密码本身）。
		// 此前登录接口一条日志都没有，暴力破解在 /api/logs 里完全隐身。
		//
		// fail 返回 false 表示记录表已满且清不出空间（正被大量来源灌表），
		// 连这次失败都记不下。新来源已由 allow() 前置拒绝（不跑 bcrypt），
		// 能走到这里的是表内来源的错误密码；同样失败关闭：回 429 而不是
		// 401——继续回 401 等于告诉攻击者「限流没生效，放心继续打」。
		if !throttle.fail(source, time.Now()) {
			slog.Warn("登录失败但限流表已满，失败关闭", "ip", source, "username", sanitizeLogValue(req.Username))
			rejectThrottled(c)
			return
		}
		slog.Warn("登录失败", "ip", source, "username", sanitizeLogValue(req.Username))
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户名或密码错误"})
		return
	}

	// 成功登录清零该来源的失败计数：输错几次后输对，不该被此前的失败拖累。
	throttle.success(source)

	session, maxAge, err := a.IssueSession(a.Username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "签发会话失败"})
		return
	}
	app.setSessionCookie(c, session, maxAge)
	slog.Info("登录成功", "ip", source, "username", sanitizeLogValue(a.Username))
	c.JSON(http.StatusOK, gin.H{
		"ok":        true,
		"needSetup": !a.Initialized,
	})
}

// verifySessionLocked 在已持有 authMu 写锁的临界区内，取当前凭据快照并用它复检会话 Cookie。
//
// 为什么必须在锁内复检：handler 入口读到的 a 是取锁前的快照；从 a.VerifySession 通过到
// 抢到 authMu 之间，并发登出/改密会轮换 session_secret，让这份 Cookie 已经失效。
// 只校验旧快照挡不住这个窗口——登出处理函数早就有锁内复检，setup 与 change-password
// 此前只复检业务条件（Initialized、旧密码），漏了会话这一道。
//
// 接口只收 cookie：把「读哪份快照 + 拿它校验」收在一处，避免每个写入口各写一份而漏掉。
// 调用方必须已持有 authMu，并自行处理 cur==nil（凭据未加载）与 ok==false（会话已失效）。
func (app *App) verifySessionLocked(cookie string) (*AuthConfig, bool) {
	cur := app.auth
	if cur == nil {
		return nil, false
	}
	_, ok := cur.VerifySession(cookie)
	return cur, ok
}

// handleLogout 清除会话 Cookie，并轮换会话密钥。
//
// 轮换是必须的：无状态 HMAC 会话没有服务端会话表，只清浏览器 Cookie 的话，
// 被窃取的那枚 Cookie 在 MaxAge（7 天）内依然完全可用——「登出」给出的
// 是虚假的安全感。轮换后这台服务器签发的全部历史会话立刻失效，
// 对单管理员模型来说正是期望的语义。
//
// 【安全修复 2026-11-30】必须先校验会话，否则这是一个零成本的踢人接口。
//
// 此前的实现被注册在**匿名组**（`app/server.go` 的 anon.POST("/logout", ...)），
// 且函数体内部也不校验任何凭据，直接轮换 session_secret。后果：
// 任何能访问本服务的人（公网隧道部署下即任何人）只要循环
// `POST /api/auth/logout`，每次都会让管理员刚登录的会话立刻失效，
// 管理员永远无法保持登录。该攻击不需要任何前置凭据、不消耗 bcrypt、也不受限流。
//
// 校验是零成本的：登出时浏览器手里本来就有 scp_session Cookie。
// 无会话时直接返回 401，不再碰 session_secret。
func (app *App) handleLogout(c *gin.Context) {
	// 同源校验：登出会轮换 session_secret，等于踢掉全部会话。
	// 会话 Cookie 是 SameSite=Lax，跨站 POST 本不带 Cookie，但同站兄弟子域
	// （evil.example.com 对 panel.example.com）属 same-site，浏览器照带。
	// 因此与其它 Cookie 鉴权的写接口同口径，先验 Origin/Referer。
	if !sameOriginRequest(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "跨站请求被拒绝"})
		return
	}
	a := app.currentAuth()
	if a == nil {
		app.clearSessionCookie(c)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "凭据未加载"})
		return
	}
	// 会话校验：没有有效会话就没有「登出」这件事可做。
	cookie, cerr := c.Cookie(SessionCookieName)
	if cerr != nil {
		app.clearSessionCookie(c)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	if _, ok := a.VerifySession(cookie); !ok {
		app.clearSessionCookie(c)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "会话无效或已过期"})
		return
	}
	// 到此确认是持有效会话的管理员本人在登出，才执行密钥轮换。
	// 持 authMu 写锁跨「快照副本轮换→落盘→替换」：与改密共用同一把锁，
	// 否则登出基于旧快照落盘会覆盖并发改密刚写入的新密码（丢更新）。
	// 落盘失败回 500 且不报 ok、不替换内存、不清 Cookie——浏览器仍持旧会话，
	// 与「还没轮换成功」这一事实一致；假报成功会让用户以为旧会话已失效。
	app.authMu.Lock()
	cur, sessionOK := app.verifySessionLocked(cookie)
	if cur == nil {
		app.authMu.Unlock()
		app.clearSessionCookie(c)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "凭据未加载"})
		return
	}
	if !sessionOK {
		app.authMu.Unlock()
		app.clearSessionCookie(c)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "会话无效或已过期"})
		return
	}
	next, err := cur.RotateSessionSecret()
	if err != nil {
		app.authMu.Unlock()
		slog.Error("登出时轮换会话密钥失败", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "登出失败，请重试"})
		return
	}
	dir := filepath.Dir(app.configPath)
	if err := next.Save(dir); err != nil {
		app.authMu.Unlock()
		slog.Error("登出时保存凭据失败", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "登出失败，请重试"})
		return
	}
	app.auth = next
	app.authMu.Unlock()
	app.clearSessionCookie(c)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// handleAuthStatus 是给前端用的状态查询：是否已登录、是否需要初始化。
// 未登录也返回 200，避免前端把「尚未登录」当成错误处理。
//
// 管理员用户名只在会话校验通过后才下发：未认证分支暴露 username
// 会把「枚举用户名」的成本降到零，等于替暴力破解省掉一半工作。
func (app *App) handleAuthStatus(c *gin.Context) {
	a := app.currentAuth()
	if a == nil {
		c.JSON(http.StatusOK, gin.H{
			"authenticated": false,
			"needSetup":     false,
			"available":     false,
		})
		return
	}
	resp := gin.H{
		"authenticated": false,
		"needSetup":     !a.Initialized,
		"available":     true,
	}
	if cookie, err := c.Cookie(SessionCookieName); err == nil {
		if user, ok := a.VerifySession(cookie); ok {
			resp["authenticated"] = true
			resp["username"] = user
		}
	}
	c.JSON(http.StatusOK, resp)
}

// isHTTPSRequest 判断当前请求是否走加密通道。
// 反代场景下 TLS 在网关终止，此时靠 X-Forwarded-Proto 判断。
func isHTTPSRequest(c *gin.Context) bool {
	return c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https"
}

// setSessionCookie 下发会话 Cookie。
// Secure 按请求实际协议决定：HTTPS 下设 Secure 防嗅探；
// HTTP 下必须不设，否则浏览器会直接丢弃这个 Cookie，用户登录后立刻掉线。
func (app *App) setSessionCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     SessionCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   isHTTPSRequest(c),
		SameSite: http.SameSiteLaxMode,
	})
}

// clearSessionCookie 用一个立即过期的同名 Cookie 覆盖掉现有会话。
func (app *App) clearSessionCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPSRequest(c),
		SameSite: http.SameSiteLaxMode,
	})
}

// handleSetup 完成首次初始化：改用户名、改密码、置 initialized。
//
// 【2026-11-26 加固】原实现只校验会话、不检查 a.Initialized，
// 于是「初始化完成后」只要持有任意有效会话，就能反复调用它改账号密码——
// 相当于「会话即所有权」，被盗 Cookie 可直接把主人锁在门外。
// 现在：已初始化时拒绝（409），改密需求走独立端点。
//
// 成功后不清除会话而是直接轮换——密码重设已让 session_secret 改变，
// 旧 Cookie 自然失效，前端应引导用户用新密码重新登录。
func (app *App) handleSetup(c *gin.Context) {
	a := app.currentAuth()
	if a == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "凭据未加载"})
		return
	}
	cookie, err := c.Cookie(SessionCookieName)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	if _, ok := a.VerifySession(cookie); !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "会话已失效，请重新登录"})
		return
	}

	// 已初始化后不允许再走「初始化」流程，避免被当作无损改密入口使用。
	// r8appweb-7：此处仅作快速拒绝；权威判定下移到 authMu 锁内对 cur 复检
	// （见下方持锁段）——锁外读的那份快照可能已被并发 setup 轮换，
	// 只靠锁外判会让两个并发 setup 各凭旧快照双双放行、后写覆盖先写。
	if a.Initialized {
		c.JSON(http.StatusConflict, gin.H{
			"error": "账号已完成初始化，如需修改请使用「修改密码」接口（需提供当前密码）",
		})
		return
	}

	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式错误"})
		return
	}
	req.Username = strings.TrimSpace(req.Username)

	// 持 authMu 写锁跨「快照副本构造→落盘→替换」：与改密、登出共用同一把锁，
	// 否则并发改密/登出基于旧快照落盘会互相覆盖（原子写只保单文件完整，不防丢更新）。
	dir := filepath.Dir(app.configPath)
	app.authMu.Lock()
	cur, sessionOK := app.verifySessionLocked(cookie)
	if cur == nil {
		app.authMu.Unlock()
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "凭据未加载"})
		return
	}
	// 锁内会话复检，与登出同口径：旧快照上通过的会话可能已被并发登出/改密轮换作废。
	if !sessionOK {
		app.authMu.Unlock()
		c.JSON(http.StatusUnauthorized, gin.H{"error": "会话已失效，请重新登录"})
		return
	}
	// r8appweb-7：锁内对当前凭据复检 Initialized（与 change-password 的
	// 锁内校验旧密码同口径）。并发第二个 setup 在此看到已初始化 → 409，
	// 不会基于旧快照再写一遍覆盖先写者。
	if cur.Initialized {
		app.authMu.Unlock()
		c.JSON(http.StatusConflict, gin.H{
			"error": "账号已完成初始化，如需修改请使用「修改密码」接口（需提供当前密码）",
		})
		return
	}
	next, err := cur.WithNewCredentials(req.Username, req.Password)
	if err != nil {
		app.authMu.Unlock()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 先落盘再替换内存：落盘失败时共享对象保持原值，
	// 不会出现「内存已是新密码、磁盘仍是旧值」的分裂状态。
	if err := next.Save(dir); err != nil {
		app.authMu.Unlock()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存凭据失败"})
		return
	}
	app.auth = next
	app.authMu.Unlock()

	// 初始化完成，初始密码文件已完成使命，立即删除。
	// 删失败不阻断流程：账号已经改好了，文件留着反而是个残留凭据。
	if err := RemoveInitialPassword(dir); err != nil {
		slog.Warn("删除初始密码文件失败，请手动清理", "err", err)
	}

	// 会话随密钥轮换已自动失效，这里再显式清一次 Cookie，让浏览器同步丢弃。
	app.clearSessionCookie(c)
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "账号已更新，请用新密码重新登录"})
}

// handleChangePassword 修改密码：必须提供当前密码。
//
// 与 handleSetup 的分工：setup 只在 Initialized=false 时可用；
// 本端点用于已初始化后改密，要求证明「你确实知道当前密码」，
// 这样即使会话被盗，攻击者也无法在不知道原密码的情况下接管账号。
func (app *App) handleChangePassword(c *gin.Context) {
	a := app.currentAuth()
	if a == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "凭据未加载"})
		return
	}
	cookie, err := c.Cookie(SessionCookieName)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	if _, ok := a.VerifySession(cookie); !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "会话已失效，请重新登录"})
		return
	}

	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式错误"})
		return
	}

	// 旧密码走一次 bcrypt，复用登录限流的 allow/fail：被盗会话可在此无限
	// 试探旧密码（此前零退避）。fail 把预占转为正式计数，成功清零，
	// 与登录同一口径；新密码不合法时撤销预占（那不是猜密码失败）。
	source := getClientIP(c)
	throttle := app.loginThrottleState()
	if !throttle.allow(source, time.Now()) {
		slog.Warn("修改密码被限流拒绝", "ip", source)
		rejectThrottled(c)
		return
	}

	// 持 authMu 写锁跨「快照校验旧密码→构造新凭据→落盘→替换」整段：
	// 并发改密若各持旧快照先后 Save，后写者会用旧快照覆盖先写者的新密码
	// （丢更新）。校验必须在锁内对当前凭据做，锁外校验无意义。
	app.authMu.Lock()
	cur, sessionOK := app.verifySessionLocked(cookie)
	if cur == nil {
		app.authMu.Unlock()
		throttle.release(source)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "凭据未加载"})
		return
	}
	// 锁内会话复检，与登出同口径：旧快照上通过的会话可能已被并发登出/改密轮换作废。
	// release 撤销上面 allow 的预占：会话失效不是密码猜错，不该消耗限流额度。
	if !sessionOK {
		app.authMu.Unlock()
		throttle.release(source)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "会话已失效，请重新登录"})
		return
	}
	if !cur.VerifyPassword(req.OldPassword) {
		app.authMu.Unlock()
		if !throttle.fail(source, time.Now()) {
			rejectThrottled(c)
			return
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": "当前密码不正确"})
		// 【修复 2026-11-30】来源必须用 getClientIP 而不是 gin 的 c.ClientIP()。
		// gin v1.12 的 New() 默认 trustedProxies 为 0.0.0.0/0，本仓从未调用
		// SetTrustedProxies，因此 c.ClientIP() 会无条件采信攻击者提交的
		// X-Forwarded-For —— 日志里的 IP 可以被随意伪造，事后取证完全失真。
		// 同文件 handleLogin（:50）已正确使用 getClientIP，两处必须同口径。
		slog.Warn("修改密码失败：当前密码校验不通过", "ip", source)
		return
	}
	throttle.success(source)

	next, err := cur.WithNewCredentials(cur.Username, req.NewPassword)
	if err != nil {
		app.authMu.Unlock()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	dir := filepath.Dir(app.configPath)
	if err := next.Save(dir); err != nil {
		app.authMu.Unlock()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存凭据失败"})
		return
	}
	app.auth = next
	app.authMu.Unlock()

	// 同上：日志来源用 getClientIP，避免 XFF 伪造污染取证记录。
	slog.Info("密码已修改，历史会话全部失效", "ip", source)
	app.clearSessionCookie(c)
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "密码已修改，请用新密码重新登录"})
}

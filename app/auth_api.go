package app

// 本文件是管理面板的登录接口层：只负责 HTTP 语义（解析、状态码、Cookie），
// 校验逻辑全部委托给 auth.go，两层分开便于单测。

import (
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"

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
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式错误"})
		return
	}
	req.Username = strings.TrimSpace(req.Username)

	a := app.currentAuth()
	if a == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "凭据未加载，请检查 auth.json 或删除后重启以重新生成",
		})
		return
	}
	// 用户名不等时也走一次 bcrypt 比对，让两条失败路径耗时接近，
	// 避免通过响应时间差判断用户名是否存在。
	userOK := req.Username == a.Username
	if !userOK {
		_ = a.VerifyPassword("dummy-password-for-timing")
	}
	if !userOK || !a.VerifyPassword(req.Password) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户名或密码错误"})
		return
	}

	session, maxAge, err := a.IssueSession(a.Username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "签发会话失败"})
		return
	}
	app.setSessionCookie(c, session, maxAge)
	c.JSON(http.StatusOK, gin.H{
		"ok":        true,
		"needSetup": !a.Initialized,
	})
}

// handleLogout 清除会话 Cookie。服务端不维护会话表，清除即失效。
func (app *App) handleLogout(c *gin.Context) {
	app.clearSessionCookie(c)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// handleAuthStatus 是给前端用的状态查询：是否已登录、是否需要初始化。
// 未登录也返回 200，避免前端把「尚未登录」当成错误处理。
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
		"username":      a.Username,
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

	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式错误"})
		return
	}
	req.Username = strings.TrimSpace(req.Username)

	if err := a.UpdateCredentials(req.Username, req.Password); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	dir := filepath.Dir(app.configPath)
	if err := a.Save(dir); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存凭据失败"})
		return
	}

	// 初始化完成，初始密码文件已完成使命，立即删除。
	// 删失败不阻断流程：账号已经改好了，文件留着反而是个残留凭据。
	if err := RemoveInitialPassword(dir); err != nil {
		slog.Warn("删除初始密码文件失败，请手动清理", "err", err)
	}

	// 会话随密钥轮换已自动失效，这里再显式清一次 Cookie，让浏览器同步丢弃。
	app.clearSessionCookie(c)
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "账号已更新，请用新密码重新登录"})
}

package app

// 本文件是管理面板的登录接口层：只负责 HTTP 语义（解析、状态码、Cookie），
// 校验逻辑全部委托给 auth.go，两层分开便于单测。

import (
	"net/http"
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

// setSessionCookie 下发会话 Cookie。
// Secure 恒为 true：管理面板只应在 HTTPS 或本机回环下使用，
// 明文 HTTP 下发会话会让同网段嗅探者直接接管会话。
func (app *App) setSessionCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     SessionCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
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
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

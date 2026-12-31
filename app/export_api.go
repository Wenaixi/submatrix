package app

// 本文件提供订阅导出的两个后端能力：
//   1. 链接模板：把 base URL 与 token 交给前端，由前端拼八种格式与 #组名
//   2. 文件下载：按会话鉴权把产物文件以附件形式返回
//
// 为什么 token 要走后端下发：订阅链接必须含 subscription-key 才能被客户端使用
// （api-key 只用于 /api，不得进入订阅端点），但前端不该把它写进 localStorage。
// 放在响应体里、拼完即弃，是这套约束下的最优解。

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// exportBaseURL 计算某组的订阅基地址，与网关/分享同一口径：
// public-url 为空或指向回环都视为未配置，由 GetCanonicalBaseURL 按请求推导。
// 显式回环因此不会导出给远程用户（此前直读 PublicURL 会把 127.0.0.1 发出去）。
func exportBaseURL(c *gin.Context, groupName string) string {
	return GetCanonicalBaseURL(c) + "/group/" + groupName
}

// handleExportLinks 返回每组拼链接所需的 base 与 token。
// 只返回已启用的组：禁用组的产物可能过期，导出它会误导用户。
//
// 组的解析走 config.EffectiveGroups：显式 groups 由它委托 ResolveAllGroups
// 解析 Enabled 三态；只写全局 sub-urls 的旧配置仍合成 default；零配置
// （无 groups 且无有效 sub-urls）返回空，不再导出 UI 不可见的幻影 default。
func (app *App) handleExportLinks(c *gin.Context) {
	if config.Current() == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "配置未加载"})
		return
	}
	groups := config.EffectiveGroups(*config.Current())
	out := make(map[string]gin.H, len(groups))
	for _, g := range groups {
		if !g.Enabled || g.Name == "" {
			continue
		}
		out[g.Name] = gin.H{
			"base": exportBaseURL(c, g.Name),
			// 下发订阅专用 token，不是管理用的 api-key。
			// 前端拿到它拼出的链接只对 /group/* 有效；即便被旁观，
			// 攻击者也拿不到 /api 的写权限（见 config.SubscriptionToken 注释）。
			"token": config.SubscriptionToken(),
		}
	}
	c.JSON(http.StatusOK, out)
}

// exportableFiles 是允许下载的文件白名单。
// 用白名单而不是黑名单：产物目录里还有 history.yaml 等内部文件，不该被导出。
var exportableFiles = map[string]bool{
	"mihomo.yaml": true,
	"all.yaml":    true,
	// all-raw.yaml 与 /group 订阅端点、分享出口同属可分发产物
	//（已剥离 _state 等内部标记），此前漏在这里导致下载 400。
	"all-raw.yaml": true,
	"surge.conf":   true,
	"loon.conf":    true,
	"qx.conf":      true,
	"singbox.json": true,
	"stash.yaml":   true,
	"egern.yaml":   true,
}

// handleExportFile 以附件形式返回组产物文件。
//
// 路径安全分两道：组名走合法正则（groupNamePattern，定义见 server.go），
// 文件名走上面的白名单。两者都不参与路径拼接的自由构造，
// 因此 filepath.Join 之后的目录穿越无从发生。
func (app *App) handleExportFile(c *gin.Context) {
	groupName := c.Param("name")
	fileName := c.Param("file")

	if !groupNamePattern.MatchString(groupName) {
		c.String(http.StatusBadRequest, "组名非法")
		return
	}
	if !exportableFiles[fileName] {
		c.String(http.StatusBadRequest, "不支持导出的文件")
		return
	}

	outputDir, _ := c.Get("outputDir")
	dir, ok := outputDir.(string)
	if !ok || dir == "" {
		c.String(http.StatusInternalServerError, "输出目录未配置")
		return
	}

	groupDir := filepath.Join(dir, "groups", groupName)
	target := filepath.Join(groupDir, fileName)
	if _, err := os.Stat(target); os.IsNotExist(err) {
		c.String(http.StatusNotFound, "文件不存在或尚未生成")
		return
	}
	// APPWEB-7：真实路径判界，读写都用解析后的路径。
	realTarget, ok := resolveGroupFile(dir, groupName, fileName)
	if !ok {
		c.String(http.StatusForbidden, "非法路径")
		return
	}
	target = realTarget

	// r8appweb-4（取代 appweb-9「收窄」）：全部导出文件统一 no-store。
	// all.yaml 同样含节点凭据（server/port/password 等），且 mihomo.yaml
	// 下发期注入当前订阅 token——任何导出文件被中间缓存存下都会把
	// 旧凭据副本发给后续请求，故不再按文件名分档。组级中间件也已挂
	// noStore，这里在 handler 内再钉一次（防测试自建路由绕组级时漏）。
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Disposition", `attachment; filename="`+groupName+`-`+fileName+`"`)

	// r8appweb-8：mihomo.yaml 走三端点共用出口（渲染字节+注入当前凭据），
	// 与 /group 动态出口、preview 同口径。盘上无 token 时同样追加；
	// 读失败回退 c.File 原样下发，不因渲染失败整请求失败。
	if fileName == "mihomo.yaml" {
		if data, rerr := os.ReadFile(target); rerr == nil {
			c.Header("Content-Type", "text/plain; charset=utf-8")
			c.String(http.StatusOK, renderMihomoForClient(string(data), c))
			return
		}
	}
	c.File(target)
}

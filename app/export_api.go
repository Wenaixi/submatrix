package app

// 本文件提供订阅导出的两个后端能力：
//   1. 链接模板：把 base URL 与 token 交给前端，由前端拼八种格式与 #组名
//   2. 文件下载：按会话鉴权把产物文件以附件形式返回
//
// 为什么 token 要走后端下发：订阅链接必须含 api-key 才能被客户端使用，
// 但前端不该把它写进 localStorage。放在响应体里、拼完即弃，是这套约束下的最优解。

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// exportBaseURL 计算某组的订阅基地址，规则与 groupProviderURL 保持一致：
// 优先 public-url，缺失时退回请求来源。
func exportBaseURL(c *gin.Context, groupName string) string {
	base := strings.TrimRight(strings.TrimSpace(config.GlobalConfig.PublicURL), "/")
	if base == "" {
		base = GetCanonicalBaseURL(c)
	}
	return base + "/group/" + groupName
}

// handleExportLinks 返回每组拼链接所需的 base 与 token。
// 只返回已启用的组：禁用组的产物可能过期，导出它会误导用户。
//
// 组的解析走 config.ResolveAllGroups 而不是直接遍历 Groups：
// 后者是用户原始配置，Enabled 为 nil 表示启用、组列表为空时还隐含一个 default 组，
// 这些语义 ResolveAllGroups 已经处理过，与检测流程 app.checkProxies 同口径。
func (app *App) handleExportLinks(c *gin.Context) {
	if config.GlobalConfig == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "配置未加载"})
		return
	}
	groups := config.ResolveAllGroups(*config.GlobalConfig)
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
	"mihomo.yaml":  true,
	"all.yaml":     true,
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

	target := filepath.Join(dir, "groups", groupName, fileName)
	if _, err := os.Stat(target); os.IsNotExist(err) {
		c.String(http.StatusNotFound, "文件不存在或尚未生成")
		return
	}

	c.Header("Content-Disposition", `attachment; filename="`+groupName+`-`+fileName+`"`)
	c.File(target)
}

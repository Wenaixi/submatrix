package app

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
	"github.com/Wenaixi/submatrix/save"
	"github.com/gin-gonic/gin"
)

// previewGroupHandler 是导入预检接口：给定未落盘的组 draft，逐条试拉来源并
// 按条回显状态/节点数/错误原因，不写配置、不写产物。抽屉「测试导入」与
// Task 4 的渲染预览共用同一接口形态（渲染部分在 Task 4 追加字段）。
//
// 复用保存口径校验（isValidSubURL + validateLocalContent）：预检通过≈保存能过，
// 避免「测试按钮说没事、点保存被拒」的口径分裂。
func (app *App) previewGroupHandler(c *gin.Context) {
	var req struct {
		Group config.GroupConfig `json:"group"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误: " + err.Error()})
		return
	}
	g := req.Group
	for _, u := range g.URLs {
		if !isValidSubURL(u) {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": fmt.Sprintf("订阅 URL 必须以 http:// 或 https:// 开头，或以 /group/<组>/<产物>.yaml 系统内引用: %s", u),
			})
			return
		}
	}
	if msg := validateLocalContent(g.LocalContent); msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	if len(g.URLs) == 0 && g.LocalContent == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "组没有任何订阅来源（URL 与本地内容皆为空）"})
		return
	}

	resolved := config.ResolveGroup(g, *config.GlobalConfig)
	sources := proxies.ProbeGroupSources(resolved)
	total := 0
	for _, s := range sources {
		if s.OK {
			total += s.Nodes
		}
	}

	// 渲染预览（Task 4）：与落盘同形态（规则覆盖 + 引用校验已内含）；
	// 凭据按下载期口径注入（本组 provider 行带当前订阅凭据）。
	resp := gin.H{
		"sources":    sources,
		"totalNodes": total,
	}
	if preview, err := save.BuildGroupMihomoYAMLPreview(resolved); err != nil {
		resp["renderError"] = err.Error()
		resp["mihomoYaml"] = ""
	} else {
		body := string(preview)
		if token := config.SubscriptionToken(); token != "" && resolved.Name != "" {
			body = rewriteOwnProviderTokens(body, strings.TrimRight(config.GlobalConfig.PublicURL, "/")+"/group/", token)
			// public-url 未配置时直链以本机基址落盘，标记需回退到本机基址同样能命中——
			// 这里再尝试一次本机基址标记，确保预览与真实下载形态一致。
			body = rewriteOwnProviderTokens(body, config.LocalBaseURL()+"/group/", token)
		}
		resp["mihomoYaml"] = body
	}
	c.JSON(http.StatusOK, resp)
}

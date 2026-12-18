package app

import (
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"regexp"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
	"github.com/Wenaixi/submatrix/save"
	"github.com/gin-gonic/gin"
)

// redactPreviewURL 把预检报错里的 URL 脱敏：剥查询串与 userinfo，
// 与 proxy.stripQuery 同口径（该函数未导出，此处同构实现）。
// 接口在管理员鉴权组内，属纵深防御：即便只读管理员会话，也不该把带 token 的 URL 原样回显。
func redactPreviewURL(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil {
		if idx := strings.IndexByte(raw, '?'); idx >= 0 {
			return raw[:idx]
		}
		return raw
	}
	u.RawQuery = ""
	u.User = nil
	return u.Redacted()
}

// redactPreviewErrText 把错误文本里嵌的 URL 逐段脱敏（与 proxy.redactErrURL 同口径的文本级实现）。
func redactPreviewErrText(s string) string {
	return previewURLTextRe.ReplaceAllStringFunc(s, redactPreviewURL)
}

var previewURLTextRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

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
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{
				"error": fmt.Sprintf("请求体过大，上限 %d 字节", groupsBodyBytes),
			})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误: " + redactPreviewErrText(err.Error())})
		return
	}
	g := req.Group
	for _, u := range g.URLs {
		if !isValidSubURL(u) {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": fmt.Sprintf("订阅 URL 必须以 http:// 或 https:// 开头，或以 /group/<组>/<产物>.yaml 系统内引用: %s", redactPreviewURL(u)),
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
	// B 口径：OK=true 含「部分坏但有好节点」行，其 Nodes 须计入 total；
	// 全坏/空壳 OK=false 不计。渲染错仍走下方 200+renderError（前端红字），不改契约。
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
		resp["renderError"] = redactPreviewErrText(err.Error())
		resp["mihomoYaml"] = ""
	} else {
		// r8appweb-8：与 /group、export 共用 renderMihomoForClient。
		// 与旧实现差异（刻意，口径对齐）：旧版只注入 token、保留盘上
		// 本机基址；新版先把本机基址归一为请求 canonical 基址再注入，
		// 与真实下载字节一致（预览所见即下载所得）。
		resp["mihomoYaml"] = renderMihomoForClient(string(preview), c)
	}
	c.JSON(http.StatusOK, resp)
}

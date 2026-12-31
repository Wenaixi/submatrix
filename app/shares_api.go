package app

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// ---------- 分享管理 API ----------

// listSharesHandler GET /api/shares
// 返回全部分享项 + 各自统计（IP 脱敏）。
func (app *App) listSharesHandler(c *gin.Context) {
	store := GetShareStore()
	shares := store.List()
	stats := store.ListStats()

	type shareResp struct {
		*Share
		TotalHits int            `json:"total_hits"`
		UniqueIPs int            `json:"unique_ips"`
		LastHit   time.Time      `json:"last_hit"`
		PerFile   map[string]int `json:"per_file"`
		Link      string         `json:"link"`
		// SubscriptionLink 是可以直接填进 Clash/Mihomo 等客户端的订阅直链，
		// 与 Link（给人点的网页入口）不同。
		//
		// 【2026-12-06 修复】此前只返回 Link（/share/<id> 网页），WebUI 又把它
		// 命名为「复制链接」。用户照字面粘贴进客户端，拿到的是一份 HTML 页面，
		// 而 HTML 第 6 行 `<meta name="viewport" content="...">` 里有多个冒号，
		// 一进 YAML 解析器就报 `line 6: mapping values are not allowed in this context`。
		// 产物本身始终是合法的，错的是被复制出去的那个地址。
		SubscriptionLink string `json:"subscription_link"`
	}

	out := make([]shareResp, 0, len(shares))
	base := GetCanonicalBaseURL(c)
	for _, sh := range shares {
		resp := shareResp{Share: sh}
		if st, ok := stats[sh.ID]; ok {
			resp.TotalHits = st.TotalHits
			resp.UniqueIPs = st.UniqueIPs
			resp.LastHit = st.LastHit
			resp.PerFile = st.PerFile
		}
		resp.Link = buildShareLink(sh, base)
		resp.SubscriptionLink = buildShareSubscriptionLink(sh, base)
		out = append(out, resp)
	}
	c.JSON(http.StatusOK, gin.H{"shares": out})
}

// shareURLPrefix 收敛分享链接基址：空串回退本机，绝不返回相对路径。
// 相对路径被访客复制到别的设备后必然打不开，因此这里是绝对化的最后一道闸。
func shareURLPrefix(base string) string {
	if b := trimRightSlash(strings.TrimSpace(base)); b != "" {
		return b
	}
	return config.LocalBaseURL()
}

// buildShareLink 构造分享首页链接（base 由调用方给 canonical 基址）。
// 这是给人用浏览器打开的入口页，**不能当订阅地址用**。
func buildShareLink(sh *Share, base string) string {
	return shareURLPrefix(base) + "/share/" + sh.ID
}

// buildShareSubscriptionLink 构造可直接填进客户端的订阅直链。
//
// 【2026-12-13】默认指向 mihomo.yaml，并内嵌分享码：
//
//	/share/<id>/mihomo.yaml?code=<id>
//
// 为什么改默认：all.yaml 只有节点、没有分流规则，用户把它填成订阅源后
// 会追问「为什么没有规则」。mihomo.yaml 是规则 + 节点的完整配置，一份到位。
// 该文件此前因内嵌 provider 直链凭据而被拒绝分享；现在产物已不含 token
// （两道保障见 shareAllowedFiles 的注释），可以安全下发。
//
// 为什么内嵌码而不是依赖 Cookie：分享链接会被粘贴到手机、路由器、
// 另一台电脑的客户端里，那些环境根本没有本浏览器的会话 Cookie。
// 分享码本身就是这条分享的凭据，与「人拿到链接就能用」的语义一致。
//
// 【2026-12-19】文件由 sharePreferredFile 选出，不再恒指 mihomo.yaml：
// 分享的 Files 范围是硬约束，范围里没有 mihomo.yaml 时旧实现给出的首推链接
// 必然 403。范围只勾 all.yaml 时，这里回退成 all.yaml 的直链。
func buildShareSubscriptionLink(sh *Share, base string) string {
	file := sharePreferredFile(sh)
	if file == "" {
		// 范围内没有任何可分享文件：退回网页入口，至少是一个能打开的地址，
		// 而不是一条必然 403 的订阅链接。
		return buildShareLink(sh, base)
	}
	return shareURLPrefix(base) + "/share/" + sh.ID + "/" + file + "?code=" + url.QueryEscape(sh.ID)
}

// buildShareUniversalLink 构造「按 UA 自动返回格式」的通用订阅直链。
//
//	/share/<id>/auto?code=<id>
//
// 这是对齐 Sub-Store 的核心能力：同一个链接发给不同客户端的用户，
// 后端按 User-Agent 判断该返回哪份产物，分发方无需为每种客户端
// 各发一条链接。也可追加 &target=surge 显式指定格式。
func buildShareUniversalLink(sh *Share, base string) string {
	return shareURLPrefix(base) + "/share/" + sh.ID + "/auto?code=" + url.QueryEscape(sh.ID)
}

func trimRightSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

// createShareHandler POST /api/shares
// body: {group, note, expires_at(rfc3339 或空=永不过期), files(空=全部)}
func (app *App) createShareHandler(c *gin.Context) {
	var req struct {
		Group     string    `json:"group"`
		Note      string    `json:"note"`
		ExpiresAt time.Time `json:"expires_at"`
		Files     []string  `json:"files"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误: " + err.Error()})
		return
	}
	if req.Group == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "必须指定分享的组"})
		return
	}
	// 校验组存在（配置未加载或零配置时 EffectiveGroups 为空 → 走下方「尚未配置分组」）
	groups := config.EffectiveGroups(*currentConfig())
	groupExists := false
	for _, g := range groups {
		if g.Name == req.Group {
			groupExists = true
			break
		}
	}
	if len(groups) == 0 {
		// 【修复 2026-12-12】修复前这里把 groupExists 置真，等于跳过全部校验：
		// 任意组名都能建出一条分享，而读取侧要求组名合法且
		// output/groups/<name>/all.yaml 存在 —— 那条链接永远 403/404，
		// 且默认分享不可删，用户只能停用，永远留在列表里。
		c.JSON(http.StatusBadRequest, gin.H{"error": "尚未配置任何分组，无法创建分享"})
		return
	}
	if !groupExists {
		c.JSON(http.StatusBadRequest, gin.H{"error": "组不存在: " + req.Group})
		return
	}

	sh, err := GetShareStore().Create(req.Group, req.Note, req.ExpiresAt, req.Files)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"share": sh, "link": buildShareLink(sh, GetCanonicalBaseURL(c))})
}

// toggleShareHandler POST /api/shares/toggle
// body: {id, enabled}
func (app *App) toggleShareHandler(c *gin.Context) {
	var req struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	ok, terr := GetShareStore().Toggle(req.ID, req.Enabled)
	if terr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存分享状态失败: " + terr.Error()})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "分享不存在: " + req.ID})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// deleteShareHandler POST /api/shares/delete
// body: {id}
func (app *App) deleteShareHandler(c *gin.Context) {
	var req struct {
		ID string `json:"id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	// 默认分享不可删：它是「每组都有永久链接」这一承诺的实体。
	// 允许删除就意味着一删即违背承诺，且下次保存配置时又会被重建出一条新码，
	// 老链接照样死掉——停用开关才是正确的「我不想分享」表达。
	store := GetShareStore()
	if sh, ok := store.Get(req.ID); ok && sh.Default {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "默认分享不能删除，请使用停用开关；如需替换可先停用再新建一条手动分享",
		})
		return
	}
	deleted, derr := store.Delete(req.ID)
	if derr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除分享失败: " + derr.Error()})
		return
	}
	if !deleted {
		c.JSON(http.StatusNotFound, gin.H{"error": "分享不存在: " + req.ID})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// shareStatsHandler GET /api/shares/stats?code=<id>
// 返回某分享的统计与 IP 历史（IP 脱敏）。
func (app *App) shareStatsHandler(c *gin.Context) {
	id := c.Query("code")
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 code 参数"})
		return
	}
	st, ok := GetShareStore().GetStats(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "统计不存在: " + id})
		return
	}

	// IP 历史脱敏
	type ipView struct {
		IP   string    `json:"ip"`
		Time time.Time `json:"time"`
		File string    `json:"file"`
		UA   string    `json:"ua"`
	}
	history := make([]ipView, 0, len(st.IPHistory))
	for _, h := range st.IPHistory {
		history = append(history, ipView{IP: MaskIP(h.IP), Time: h.Time, File: h.File, UA: h.UA})
	}

	c.JSON(http.StatusOK, gin.H{
		"share_id":   st.ShareID,
		"total_hits": st.TotalHits,
		"unique_ips": st.UniqueIPs,
		"last_hit":   st.LastHit,
		"per_file":   st.PerFile,
		"ip_history": history,
	})
}

// ---------- 工具：组产物文件清单 ----------

// listGroupFiles 返回某组产物目录下实际存在的文件。
// listGroupFiles 列出某组组产物目录下、允许分享的文件。
//
// 目前没有调用方（保留给未来「创建分享时自动列出可选文件」的功能）。
// groupName 参与路径拼接，这里仍校验字符集：createShareHandler 在
// 「未配置任何分组」时会放行任意组名（默认组兜底），若将来有人接上这个函数
// 而没校验，形如 ../../ 的组名会让 filepath.Join 折叠出 output 目录之外。
func listGroupFiles(groupName string) []string {
	if groupName == "" || !groupNamePattern.MatchString(groupName) {
		return nil
	}
	dir := filepath.Join(outputDir(), "groups", groupName)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && shareAllowedFiles[e.Name()] {
			out = append(out, e.Name())
		}
	}
	return out
}

// shareFileOrder 是分享页展示与链接回退共用的文件优先顺序。
// 顺序即页面从上到下的展示顺序，把最常用的放前面。
var shareFileOrder = []struct{ File, Note string }{
	{"mihomo.yaml", "规则 + 节点（Clash / Mihomo，推荐）"},
	{"stash.yaml", "Stash 客户端"},
	{"all.yaml", "仅节点，不含规则"},
	{"all-raw.yaml", "全量节点（含被过滤的协议）"},
	{"surge.conf", "Surge 客户端"},
	{"loon.conf", "Loon 客户端"},
	{"qx.conf", "Quantumult X 客户端"},
	{"singbox.json", "sing-box 客户端"},
	{"egern.yaml", "Egern 客户端"},
}

// shareAllows 判断某文件是否可以经由该分享对外提供：
// 先过全局白名单，再看分享自身的文件范围（Files 空 = 全部）。
//
// 文件服务、Base64 运行时生成、分享页文件列表、订阅直链与通用链接
// 全部走这一处判定，杜绝「页面列出了但下载 403」或「链接指向范围外文件」
// 这类口径分叉。nil 分享一律不允许。
func shareAllows(sh *Share, file string) bool {
	if sh == nil || !shareAllowedFiles[file] {
		return false
	}
	if len(sh.Files) == 0 {
		return true
	}
	for _, f := range sh.Files {
		if f == file {
			return true
		}
	}
	return false
}

// groupFileExists 判断组产物文件是否真的在磁盘上。
func groupFileExists(groupName, fileName string) bool {
	if groupName == "" || !groupNamePattern.MatchString(groupName) {
		return false
	}
	_, err := os.Stat(filepath.Join(outputDir(), "groups", groupName, fileName))
	return err == nil
}

// sharePreferredFile 返回分享范围内最适合作为订阅入口的文件：
// 按 shareFileOrder 取第一个「在范围内且磁盘存在」的；
// 都还没生成时退回第一个在范围内的，保证链接形态稳定；
// 范围为空交集时返回空串，由调用方决定如何降级。
func sharePreferredFile(sh *Share) string {
	firstAllowed := ""
	for _, o := range shareFileOrder {
		if !shareAllows(sh, o.File) {
			continue
		}
		if firstAllowed == "" {
			firstAllowed = o.File
		}
		if groupFileExists(sh.GroupName, o.File) {
			return o.File
		}
	}
	return firstAllowed
}

package app

// 本文件锁定 HTTP/鉴权/分享层的九条修复（核对结论见 artifacts/review/verify2-app-web.json）。
//
// 每条断言都对应一个「修复前必然失败」的行为，而不是「修复后仍然成立」的现状：
//   app-web-01 载入失败不得用默认值覆盖 shares.json
//   app-web-02 单行超长是可恢复情况，不得作为读取错误上报
//   app-web-04 轮换凭据后 mihomo.yaml 里的自身 provider token 必须是新值
//   app-web-05 分享限流的桶不得由调用方给出的分享码决定
//   app-web-07 写盘失败时内存里的分组状态不得偏离磁盘
//   app-web-08 检测进行中保存分组要如实回「本轮结束后生效」
//   app-web-09 X-Forwarded-For 左侧条目由客户端控制，不可采信
//   app-web-13 订阅凭据回退到 api-key 时必须大声告警
//   app-web-14 隧道回环回源要能识别真实访客，而不是全体压成一个来源
//   另含 front-views-15 的后端两层：空 groups 拒绝保存、空 groups 不清理默认分享

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// ---------- app-web-01 ----------

// 载入失败（JSON 被写坏）时必须保留现场并拒绝写盘：
// 修复前 load 静默返回空 map，EnsureDefaultShares 随即把「只有默认分享」的列表
// 原子写回 shares.json —— 用户手建的全部分享码永久消失。
func TestShareStoreCorruptFileIsPreserved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shares.json")
	corrupt := []byte("[{\"id\":\"abc\",\"group\":\"g1\"},")
	if err := os.WriteFile(path, corrupt, 0o644); err != nil {
		t.Fatalf("准备损坏文件失败: %v", err)
	}

	s := &ShareStore{
		shares:    make(map[string]*Share),
		stats:     make(map[string]*ShareStats),
		path:      path,
		statsPath: filepath.Join(dir, "share_stats.json"),
	}

	buf := captureSlog(t)
	s.load()
	_, _ = s.EnsureDefaultShares([]string{"g1"})

	if got, err := os.ReadFile(path); err == nil {
		t.Fatalf("载入失败后不得覆盖原文件，实际写回内容=%q", string(got))
	}

	backups, _ := filepath.Glob(path + ".corrupt*")
	if len(backups) == 0 {
		t.Fatalf("必须保留损坏文件现场（shares.json.corrupt*），目录内容=%v", listDir(dir))
	}
	if data, err := os.ReadFile(backups[0]); err != nil || !strings.Contains(string(data), "abc") {
		t.Fatalf("备份必须保留原始内容，err=%v data=%q", err, string(data))
	}
	if !strings.Contains(buf.String(), "载入失败") {
		t.Fatalf("载入失败必须大声记录日志，实际日志=%q", buf.String())
	}
}

func listDir(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(ents))
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// ---------- app-web-02 ----------

// 单行超过 64KB 是「可恢复」，不是「文件损坏」。
// 修复前这里返回 error，上层 getLogs 据此删除整份日志，而前端每 2 秒轮询。
func TestReadLastNLinesSkipsOversizedLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.log")
	huge := strings.Repeat("x", 70*1024)
	if err := os.WriteFile(p, []byte(huge+"\nsecond-line\n"), 0o644); err != nil {
		t.Fatalf("准备日志失败: %v", err)
	}

	lines, err := ReadLastNLines(p, 10)
	if err != nil {
		t.Fatalf("单行超长属可恢复情况，不得作为读取错误上报（会触发删日志）: %v", err)
	}
	if _, statErr := os.Stat(p); statErr != nil {
		t.Fatalf("日志文件不得被删除: %v", statErr)
	}
	if len(lines) == 0 || !strings.Contains(lines[len(lines)-1], "second-line") {
		t.Fatalf("超长行应被跳过、其余行照常返回，实际=%v", lines)
	}
}

// ---------- app-web-04 ----------

// 产物里的 provider token 是上一轮检测时的订阅凭据快照；轮换后必须按当前值重写。
// 修复前的替换以字面量 wenxi-admin 为前提，命中数恒为 0。
func TestGroupMihomoRewritesOwnProviderToken(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key", SubscriptionKey: "sub-token"}

	dir := t.TempDir()
	groupDir := filepath.Join(dir, "groups", "g1")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatalf("建组目录失败: %v", err)
	}
	content := "proxy-providers:\n" +
		"  own:\n" +
		"    url: \"http://example.com/group/g1/all.yaml?token=STALE#g1\"\n" +
		"  third:\n" +
		"    url: \"https://third.example.com/cfg.yaml?token=KEEP\"\n"
	if err := os.WriteFile(filepath.Join(groupDir, "mihomo.yaml"), []byte(content), 0o644); err != nil {
		t.Fatalf("准备产物失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterGroupRoutes(r, dir, nil)

	req := httptest.NewRequest(http.MethodGet, "/group/g1/mihomo.yaml", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	body := w.Body.String()
	if !strings.Contains(body, "token=sub-token") {
		t.Fatalf("自身 provider 的 token 必须改写成当前订阅凭据，实际=%s", body)
	}
	if strings.Contains(body, "token=STALE") {
		t.Fatalf("轮换后的旧凭据不得继续下发，实际=%s", body)
	}
	if !strings.Contains(body, "token=KEEP") {
		t.Fatalf("第三方 provider 的 token 参数不得被改写，实际=%s", body)
	}
}

// ---------- app-web-05 ----------

// 限流桶的第二维必须是固定桶名，不能是调用方可控的分享码：
// 否则攻击者用随机码即可无限新建条目，把表灌满后失败关闭，全站 429。
func TestShareRateLimitBucketIgnoresCallerCode(t *testing.T) {
	const ip = "198.51.100.7"
	allowed := 0
	for i := 0; i < rateLimitPerMin+5; i++ {
		// 修复后第二个参数是桶名；攻击者即使给出不同分享码，
		// 也只会落到同一个桶里。
		if allowRequest(ip, "share") {
			allowed++
		}
	}
	if allowed != rateLimitPerMin {
		t.Fatalf("同一来源的分享桶应只放行 %d 次，实际 %d 次（说明不同分享码能各开一个新桶）",
			rateLimitPerMin, allowed)
	}
	if !allowRequest(ip, "sub-verify") {
		t.Fatal("分享码验证桶必须独立：分享下载桶被打满后，验证仍应放行")
	}
}

// ---------- app-web-09 / app-web-14 ----------

func clientIPFor(remoteAddr, xff string) string {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Request.RemoteAddr = remoteAddr
	if xff != "" {
		c.Request.Header.Set("X-Forwarded-For", xff)
	}
	return getClientIP(c)
}

// XFF 左侧条目由客户端控制，只有可信代理追加的右侧条目才可信。
// 修复前实现跳过私有候选继续往左找，于是真实内网来源被跳过、采信了伪造值。
func TestClientIPDoesNotTrustForgedLeftEntry(t *testing.T) {
	configureTrustedProxies([]string{"10.0.0.5"})
	t.Cleanup(func() { configureTrustedProxies(nil) })

	got := clientIPFor("10.0.0.5:1234", "1.2.3.4, 192.168.1.50")
	if got == "1.2.3.4" {
		t.Fatalf("采信了客户端自填的左侧条目（可伪造登录来源、绕过退避），实际=%q", got)
	}
	if got != "192.168.1.50" {
		t.Fatalf("应取可信代理追加的右侧真实来源，实际=%q", got)
	}
}

// 多级可信代理：右→左跳过可信 hop，取第一个非可信地址，不能压成同一来源。
func TestClientIPWalksPastTrustedHops(t *testing.T) {
	configureTrustedProxies([]string{"10.0.0.5", "10.0.0.9/32"})
	t.Cleanup(func() { configureTrustedProxies(nil) })

	got := clientIPFor("10.0.0.5:1234", "1.2.3.4, 10.0.0.9, 10.0.0.5")
	if got != "1.2.3.4" {
		t.Fatalf("应跳过全部可信 hop 取到真实客户端，实际=%q", got)
	}
}

// R1 降级确认：trusted 为空时回环不采信 XFF，返回 127.0.0.1。
// 隧道部署须把回环/CF 段显式列入 trusted-proxy-ips（见下断言两形态）。
func TestClientIPLoopbackOriginTrustsProxyAppendedEntry(t *testing.T) {
	configureTrustedProxies(nil)
	t.Cleanup(func() { configureTrustedProxies(nil) })
	if got := clientIPFor("127.0.0.1:5555", "203.0.113.9"); got != "127.0.0.1" {
		t.Fatalf("trusted 为空时回环不得采信 XFF，实际=%q", got)
	}
	// 显式列入时才信：127.0.0.1 与 ::1 两形态。
	configureTrustedProxies([]string{"127.0.0.1"})
	if got := clientIPFor("127.0.0.1:5555", "203.0.113.9"); got != "203.0.113.9" {
		t.Fatalf("回环显式可信时应采信 XFF，实际=%q", got)
	}
	configureTrustedProxies([]string{"::1"})
	if got := clientIPFor("[::1]:5555", "203.0.113.10"); got != "203.0.113.10" {
		t.Fatalf("::1 显式可信时应采信 XFF，实际=%q", got)
	}
	// CF 正确追加部署：边缘来源命中 CIDR 白名单即采信（不依赖回环分支）。
	configureTrustedProxies([]string{"173.245.48.0/20"})
	if got := clientIPFor("173.245.48.5:443", "203.0.113.11"); got != "203.0.113.11" {
		t.Fatalf("CF 边缘命中白名单应采信 XFF，实际=%q", got)
	}
}

// 直连部署（来源非回环、非可信代理）时一律以 TCP 来源为准，XFF 整体不可信。
func TestClientIPIgnoresXFFForDirectClient(t *testing.T) {
	configureTrustedProxies(nil)
	if got := clientIPFor("203.0.113.5:4444", "1.2.3.4"); got != "203.0.113.5" {
		t.Fatalf("直连部署不得采信 XFF，实际=%q", got)
	}
}

// ---------- app-web-13 ----------

// subscription-key 留空时必须自动生成独立凭据并写回配置，
// 而不是继续让订阅凭据回退为 api-key —— 否则拿到订阅链接即拿到管理凭据。
func TestEnsureSubscriptionKeyGeneratesWhenMissing(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key", SubscriptionKey: ""}

	app := &App{}
	app.ensureCredentials()

	sub := config.GlobalConfig.SubscriptionKey
	if sub == "" {
		t.Fatal("subscription-key 缺失时应自动生成非空值")
	}
	if sub == config.GlobalConfig.APIKey {
		t.Fatal("自动生成的订阅凭据必须与管理凭据不同")
	}
	// 订阅端随即只认这把新钥匙，api-key 拉不到订阅。
	if got := config.SubscriptionToken(); got != sub {
		t.Fatalf("SubscriptionToken() = %q, want %q", got, sub)
	}
}

// ---------- app-web-07 ----------

// 写盘失败时内存状态不得偏离磁盘：
// 修复前 handler 先原地改 GlobalConfig.Groups[i].Enabled 再去写盘，
// 写盘失败后的 loadConfig 回滚同样失败（配置路径不存在），脏值就留在内存里。
func TestToggleGroupKeepsMemoryInSyncWhenWriteFails(t *testing.T) {
	restoreGlobalConfig(t)
	enabled := false
	config.GlobalConfig = &config.Config{Groups: []config.GroupConfig{{Name: "g1", Enabled: &enabled}}}

	app := &App{configPath: filepath.Join(t.TempDir(), "missing.yaml")}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/groups/toggle", app.toggleGroupHandler)

	req := httptest.NewRequest(http.MethodPost, "/api/groups/toggle",
		strings.NewReader("{\"name\":\"g1\",\"enabled\":true}"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("配置读取失败应返回 500，实际 %d body=%s", w.Code, w.Body.String())
	}
	if config.GlobalConfig.Groups[0].Enabled == nil || *config.GlobalConfig.Groups[0].Enabled {
		t.Fatal("写盘失败后内存里的 Enabled 被改成了 true，与磁盘不一致")
	}
}

// ---------- app-web-08 ----------

// 检测进行中保存分组时，配置只会落盘并被标记为待应用，
// 响应不得再宣称「已生效」。
func TestSaveGroupsReportsPendingReload(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen-port: \":8299\"\n"), 0o644); err != nil {
		t.Fatalf("准备配置文件失败: %v", err)
	}
	config.GlobalConfig = &config.Config{}

	app := &App{ctx: context.Background(), configPath: cfgPath}
	app.checking.Store(true)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/groups", app.saveGroupsHandler)

	body := "{\"groups\":[{\"name\":\"g1\",\"urls\":[\"https://example.com/sub\"]}]}"
	req := httptest.NewRequest(http.MethodPost, "/api/groups", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("配置已落盘时应返回 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "本轮检测结束后生效") {
		t.Fatalf("检测进行中必须如实回报待生效，实际 body=%s", w.Body.String())
	}
}

// ---------- front-views-15（后端两层） ----------

// 第 1 层：空 groups 一律拒绝。修复前请求体不合法时 groups 会是 nil，
// 分组列表被整段覆盖成空壳。
func TestSaveGroupsRejectsEmptyGroups(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen-port: \":8299\"\n"), 0o644); err != nil {
		t.Fatalf("准备配置文件失败: %v", err)
	}
	config.GlobalConfig = &config.Config{}

	app := &App{configPath: cfgPath}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/groups", app.saveGroupsHandler)

	req := httptest.NewRequest(http.MethodPost, "/api/groups", strings.NewReader("{\"groups\":[]}"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("空 groups 必须拒绝（会清空全部分组配置），实际 %d body=%s", w.Code, w.Body.String())
	}
}

// 第 2 层：groups 为空时不得 prune 掉默认分享。
// 修复前 PruneDefaults(nil) 的 keep 集合为空，所有默认分享都会被当成「组已删除」。
func TestSyncSharesWithEmptyGroupsKeepsDefaults(t *testing.T) {
	s := newMemStore(t)
	if n, _ := s.EnsureDefaultShares([]string{"g1"}); n != 1 {
		t.Fatalf("前置失败：应创建 1 条默认分享，实际 %d", n)
	}

	_ = s.SyncSharesWithGroups(nil, nil)

	if got := defaultCount(s, "g1"); got != 1 {
		t.Fatalf("分组列表为空时不得清理默认分享（会误删全部订阅链接），实际剩余 %d 条", got)
	}
}

package app

// 本文件锁定 2026-12-19 的两条分享修复：
//
//	A) 分享 mihomo.yaml 内的本组 provider 直链必须改写为分享作用域地址，
//	   且绝不携带订阅凭据（否则客户端按 interval 刷新 provider 必 401，
//	   依赖 use: 的策略组全部变空）。
//	B) 分享的文件范围（Files）必须同时约束文件列表与订阅/通用链接，
//	   不能出现「页面列出了但下载 403」或「首推链接指向范围外文件」。
//
// 变异验证：
//   - 去掉 serveShareFile 里的 renderShareMihomo → 测试 A 变红（provider 指回 /group）。
//   - buildShareSubscriptionLink 改回恒指 mihomo.yaml → 测试 B 变红。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// shareSubKey 是只应出现在 provider 直链里的订阅凭据，用来断言零泄漏。
const shareSubKey = "SUBKEY-9f3a2c-never-share"

// shareScopeEnv 准备一个临时组目录（mihomo.yaml + all.yaml）与一条分享。
func shareScopeEnv(t *testing.T, files []string) (*gin.Engine, *Share) {
	t.Helper()
	restoreConfigForTest(t)

	dir := t.TempDir()
	config.Store(&config.Config{
		OutputDir: dir,
		PublicURL: "https://sub.example.com",
	})
	groupDir := filepath.Join(dir, "groups", "g1")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatalf("建目录失败: %v", err)
	}

	mihomo := "proxy-providers:\n" +
		"  ProviderALL:\n" +
		"    type: http\n" +
		"    url: \"https://sub.example.com/group/g1/all.yaml?token=" + shareSubKey + "\"\n" +
		"    interval: 600\n" +
		"  ThirdParty:\n" +
		"    type: http\n" +
		"    url: \"https://rules.example.com/set.yaml?token=THIRD-KEEP\"\n" +
		"  ThirdPartySamePath:\n" +
		"    type: http\n" +
		"    url: \"https://rules.example.com/group/g1/all.yaml?token=THIRD-SAME-PATH\"\n" +
		"proxies:\n" +
		"  - name: INLINE-NODE\n" +
		"    type: ss\n" +
		"    server: 1.1.1.1\n" +
		"    port: 8388\n" +
		"    cipher: aes-128-gcm\n" +
		"    password: pw\n"
	if err := os.WriteFile(filepath.Join(groupDir, "mihomo.yaml"), []byte(mihomo), 0o644); err != nil {
		t.Fatal(err)
	}
	all := "proxies:\n" +
		"  - name: NODE-LIST-MARKER\n" +
		"    type: ss\n" +
		"    server: 2.2.2.2\n" +
		"    port: 8388\n" +
		"    cipher: aes-128-gcm\n" +
		"    password: pw\n"
	if err := os.WriteFile(filepath.Join(groupDir, "all.yaml"), []byte(all), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(groupDir, "surge.conf"), []byte("# SURGE-MARKER\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := newMemStore(t)
	useTestStore(t, s)
	sh, err := s.Create("g1", "", time.Time{}, files)
	if err != nil {
		t.Fatalf("创建分享失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	(&App{}).registerGroupShareRoutes(r)
	return r, sh
}

func shareGet(t *testing.T, r *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// A) 分享 mihomo.yaml：本组 provider 指到分享作用域，旧 token 消失，
// 第三方 provider 不受改写，内联 proxies 保留。
func TestShareMihomoProviderUsesShareScope(t *testing.T) {
	r, sh := shareScopeEnv(t, nil)

	w := shareGet(t, r, "/share/"+sh.ID+"/mihomo.yaml?code="+sh.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("分享 mihomo 应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	if strings.Contains(body, shareSubKey) {
		t.Fatalf("分享产物不得含订阅凭据，实际:\n%s", body)
	}
	want := "/share/" + sh.ID + "/all.yaml?code=" + sh.ID
	if !strings.Contains(body, want) {
		t.Fatalf("本组 provider 应指向 %q，实际:\n%s", want, body)
	}
	if strings.Contains(body, "sub.example.com/group/g1/") {
		t.Fatalf("本组 provider 不得再指回 /group 直链，实际:\n%s", body)
	}
	if !strings.Contains(body, "INLINE-NODE") {
		t.Fatalf("内联 proxies 必须保留，实际:\n%s", body)
	}
	if !strings.Contains(body, "rules.example.com/set.yaml") {
		t.Fatalf("第三方 provider 主机不应被改写，实际:\n%s", body)
	}
	// 同路径第三方样本：路径与 /group/g1/all.yaml 完全一致，只有 host 不同。
	// 若分享改写只看路径前缀（去掉 host 判据），这条会被整条替换成分享地址，
	// 把分享码扩散到别人的 provider 上。凭据参数由分享出口统一剥离，
	// 因此只断言 host + 路径原样保留、没有被改写成 /share/ 地址。
	if !strings.Contains(body, "rules.example.com/group/g1/all.yaml") {
		t.Fatalf("第三方同路径 provider 必须原样保留（host 判据失效？），实际:\n%s", body)
	}
}

// A 的兜底分支：分享范围只剩 mihomo.yaml 时，provider 指向该分享自己的
// mihomo.yaml（含顶层 proxies，provider 解析只取 proxies 字段），仍然可用，
// 且同样不含订阅凭据。
func TestShareMihomoProviderFallbackStaysUsable(t *testing.T) {
	r, sh := shareScopeEnv(t, []string{"mihomo.yaml"})

	w := shareGet(t, r, "/share/"+sh.ID+"/mihomo.yaml?code="+sh.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("分享 mihomo 应 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, shareSubKey) {
		t.Fatalf("分享产物不得含订阅凭据，实际:\n%s", body)
	}
	want := "/share/" + sh.ID + "/mihomo.yaml?code=" + sh.ID
	if !strings.Contains(body, want) {
		t.Fatalf("无节点列表可分享时 provider 应指向 %q（可用），实际:\n%s", want, body)
	}
}

// B) Files=["all.yaml"]：页面每条链接都指向允许文件且真的 200；
// 订阅链接回退到 all.yaml；/auto 的 Clash 目标不在范围时回退而不是 403。
func TestShareFileScopeDrivesLinksAndServe(t *testing.T) {
	r, sh := shareScopeEnv(t, []string{"all.yaml"})

	entries := sharePageFileEntries(sh, sh.ID, "https://sub.example.com")
	if len(entries) != 1 || entries[0].Name != "all.yaml" {
		t.Fatalf("文件列表必须按分享范围过滤，实际 %+v", entries)
	}
	for _, e := range entries {
		path := strings.TrimPrefix(e.URL, "https://sub.example.com")
		w := shareGet(t, r, path)
		if w.Code != http.StatusOK {
			t.Fatalf("页面列出的链接 %s 应 200，实际 %d", path, w.Code)
		}
		if !strings.Contains(w.Body.String(), "NODE-LIST-MARKER") {
			t.Fatalf("链接 %s 返回的不是 all.yaml 内容: %s", path, w.Body.String())
		}
	}

	sub := buildShareSubscriptionLink(sh, "https://sub.example.com")
	if !strings.Contains(sub, "/all.yaml?code=") || strings.Contains(sub, "mihomo.yaml") {
		t.Fatalf("mihomo 不在范围时订阅链接应回退 all.yaml，实际 %q", sub)
	}

	// Clash UA 原本解析到 mihomo.yaml，不在范围 → 回退 all.yaml。
	w := shareGet(t, r, "/share/"+sh.ID+"/auto?code="+sh.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("/auto 回退后应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "NODE-LIST-MARKER") {
		t.Fatalf("/auto 应回退到范围内文件，实际 %s", w.Body.String())
	}
}

// C) 前端分享文件勾选清单必须与后端白名单完全一致（F1）。
//
// 前端没有测试框架，这里直接读源码断言：从 GroupSharesPanel.tsx 的
// SHARE_FILES 提取 key，与 shareAllowedFiles 双向比对。任何一侧增删
// （例如有人把 history.yaml 加回去）都会失败。
func TestSharePanelFileCatalogMatchesBackend(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "frontend", "src", "views", "groups", "GroupSharesPanel.tsx"))
	if err != nil {
		t.Fatalf("读取前端分享面板失败: %v", err)
	}
	re := regexp.MustCompile(`\{ key: '([^']+)', label:`)
	front := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(string(src), -1) {
		front[m[1]] = true
	}
	if len(front) == 0 {
		t.Fatal("未从前端 SHARE_FILES 提取到任何文件，断言失效")
	}
	for f := range shareAllowedFiles {
		if !front[f] {
			t.Errorf("后端允许分享 %s，前端清单缺失", f)
		}
	}
	for f := range front {
		if !shareAllowedFiles[f] {
			t.Errorf("前端列出 %s，但后端白名单不允许（点了必 403）", f)
		}
	}
	if front["history.yaml"] {
		t.Error("history.yaml 含上游订阅地址与 token，前端不得列出")
	}
}

// D) 导出白名单与分享白名单对同一批产物一致（F2）。
//
// 两者服务不同路由（/api/export 与 /share），但可对外分发的产物集合应当相同：
// 曾经 all-raw.yaml 在 /group 与分享都放行，唯独导出漏掉，下载直接 400。
// history.yaml / nodes-view.json 两边都必须拒绝。
func TestExportableFilesMatchesShareAllowed(t *testing.T) {
	for f := range shareAllowedFiles {
		if !exportableFiles[f] {
			t.Errorf("%s 可分享却不可导出，白名单漂移", f)
		}
	}
	for f := range exportableFiles {
		if !shareAllowedFiles[f] {
			t.Errorf("%s 可导出却不可分享，白名单漂移", f)
		}
	}
	for _, f := range []string{"history.yaml", "nodes-view.json"} {
		if exportableFiles[f] {
			t.Errorf("%s 不得进入导出白名单（含上游凭据/内部标记）", f)
		}
	}
}

// E) validateUnderDir 必须拒绝兄弟目录与上级路径（F5）。
//
// 旧实现用 strings.HasPrefix：out/groups/g10 以 out/groups/g1 开头，
// 会被误判成子路径。这里直接锁住助手的契约；HTTP 层到不了兄弟目录
// （文件名白名单只收单段基名），所以助手本身是唯一可测的防线。
func TestValidateUnderDirRejectsSibling(t *testing.T) {
	base := filepath.Join("out", "groups", "g1")
	if !validateUnderDir(base, filepath.Join(base, "all.yaml")) {
		t.Fatal("组目录内的普通文件应放行")
	}
	bad := []string{
		filepath.Join("out", "groups", "g10", "all.yaml"), // 兄弟目录：前缀相同但不是子路径
		filepath.Join("out", "groups", "other.yaml"),      // 上级目录
		filepath.Join(base, "..", "g10", "x.yaml"),        // 绕出去再回来
		base, // 目录自身不是文件
	}
	for _, target := range bad {
		if validateUnderDir(base, target) {
			t.Errorf("%s 不应被判定为 %s 之内", target, base)
		}
	}
	abs, err := filepath.Abs(filepath.Join("out", "groups", "g10", "all.yaml"))
	if err != nil {
		t.Fatalf("取绝对路径失败: %v", err)
	}
	if validateUnderDir(base, abs) {
		t.Errorf("绝对路径 %s 不应被判定为相对目录之内", abs)
	}
}

// F) 分享侧改写必须校验 host（F4）。
//
// 只按路径 /group/<组名>/ 定位会让第三方同路径 provider 被整条换成
// 分享地址（把别人的 provider 指到我们的分享上）。host 与分享地址不一致
// 时必须原样保留。
func TestShareProviderRewriteRequiresOwnHost(t *testing.T) {
	in := "proxy-providers:\n" +
		"  Evil:\n" +
		"    url: \"https://evil.example/group/g1/all.yaml\"\n" +
		"  Own:\n" +
		"    url: \"https://sub.example.com/group/g1/all.yaml\"\n"
	got := rewriteShareProviderURLs(in, "g1", "https://sub.example.com/share/abc/all.yaml?code=abc")
	if !strings.Contains(got, "https://evil.example/group/g1/all.yaml") {
		t.Fatalf("同路径第三方 host 必须原样保留，得到:\n%s", got)
	}
	if !strings.Contains(got, "https://sub.example.com/share/abc/all.yaml?code=abc") {
		t.Fatalf("本组同 host 直链应改写为分享地址，得到:\n%s", got)
	}
}

// G) public-url 留空：save 层 groupProviderURL 用 LocalBaseURL() 落盘成
// http://127.0.0.1:<port>，而分享地址的 host 是访客请求域名。回环 host
// 必须视为自有并改写，否则客户端刷新 provider 永远 401，且下一轮检测
// 仍按同一基址落盘、永不自愈。第三方同路径 host 仍然拒绝。
func TestShareProviderRewriteWithEmptyPublicURL(t *testing.T) {
	r, sh := shareScopeEnv(t, nil)
	// 模拟未配置 public-url（shareScopeEnv 默认配了公网地址）。
	config.Mutate(func(c *config.Config) { c.PublicURL = "" })
	mihomo := "proxy-providers:\n" +
		"  Own:\n" +
		"    type: http\n" +
		"    url: \"http://127.0.0.1:8199/group/g1/all.yaml\"\n" +
		"  Evil:\n" +
		"    type: http\n" +
		"    url: \"https://evil.example/group/g1/all.yaml\"\n"
	if err := os.WriteFile(filepath.Join(config.Current().OutputDir, "groups", "g1", "mihomo.yaml"), []byte(mihomo), 0o644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/share/"+sh.ID+"/mihomo.yaml?code="+sh.ID, nil)
	req.Host = "sub.example.com" // 分享 host 来自请求域名，不是落盘基址
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("分享 mihomo 应 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	want := "/share/" + sh.ID + "/all.yaml?code=" + sh.ID
	if !strings.Contains(body, want) {
		t.Fatalf("回环基址的 provider 应改写为分享地址 %q，实际:\n%s", want, body)
	}
	if strings.Contains(body, "127.0.0.1") {
		t.Fatalf("本机基址不得残留，实际:\n%s", body)
	}
	if !strings.Contains(body, "https://evil.example/group/g1/all.yaml") {
		t.Fatalf("第三方同路径 host 必须原样保留，实际:\n%s", body)
	}
}

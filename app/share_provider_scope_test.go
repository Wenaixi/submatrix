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
	restoreGlobalConfig(t)

	dir := t.TempDir()
	config.GlobalConfig = &config.Config{
		OutputDir: dir,
		PublicURL: "https://sub.example.com",
	}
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
	if strings.Contains(body, "/group/g1/") {
		t.Fatalf("本组 provider 不得再指回 /group 直链，实际:\n%s", body)
	}
	if !strings.Contains(body, "INLINE-NODE") {
		t.Fatalf("内联 proxies 必须保留，实际:\n%s", body)
	}
	if !strings.Contains(body, "rules.example.com/set.yaml") {
		t.Fatalf("第三方 provider 主机不应被改写，实际:\n%s", body)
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

	entries := sharePageFileEntries(sh, sh.ID)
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

	sub := buildShareSubscriptionLink(sh)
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

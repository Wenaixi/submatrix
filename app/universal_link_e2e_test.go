package app

// 本文件锁定「通用订阅链接」的端到端行为（2026-12-13）。
//
// 单元测试只证明「UA 映射表算对了」，这里要证明路由真的把文件发出去了：
// 鉴权通过、限速生效、白名单守住、按 UA 返回正确格式、base64 能生成。

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// universalShareEnv 准备一个带产物的临时组目录与一条已启用的分享。
func universalShareEnv(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	restoreGlobalConfig(t)

	dir := t.TempDir()
	config.GlobalConfig = &config.Config{
		OutputDir: dir,
		PublicURL: "https://sub.example.com",
	}

	group := "g1"
	groupDir := filepath.Join(dir, "groups", group)
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatalf("建目录失败: %v", err)
	}

	// 每种格式都给一份可区分的内容，便于断言「发出去的是哪一份」
	files := map[string]string{
		"mihomo.yaml":  "proxies: []\nrules:\n  - MATCH,Proxy\n",
		"all.yaml":     "proxies:\n  - name: n1\n    type: ss\n    server: 1.1.1.1\n    port: 8388\n    cipher: aes-128-gcm\n    password: pw\n",
		"all-raw.yaml": "proxies: []\n",
		"surge.conf":   "# SURGE-MARKER 代理 = ss, 1.1.1.1\n",
		"loon.conf":    "# LOON-MARKER\n",
		"qx.conf":      "# QX-MARKER\n",
		"singbox.json": `{"MARKER":"singbox"}`,
		"stash.yaml":   "proxies: []\n# STASH-MARKER\n",
		"egern.yaml":   "# EGERN-MARKER\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(groupDir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("写 %s 失败: %v", name, err)
		}
	}

	// 分享存储用全局单例；直接写入一条启用状态、绑定 g1 的记录。
	store := GetShareStore()
	store.mu.Lock()
	store.shares["testcode"] = &Share{
		ID:        "testcode",
		GroupName: group,
		Enabled:   true,
	}
	store.mu.Unlock()

	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := &App{}
	app.registerGroupShareRoutes(r)
	return r, dir
}

// requestAuto 发一次 /share/<code>/auto 请求并返回响应。
func requestAuto(t *testing.T, r *gin.Engine, path, ua string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestUniversalLinkReturnsFormatByUA(t *testing.T) {
	r, _ := universalShareEnv(t)

	cases := []struct {
		name   string
		ua     string
		marker string
	}{
		{"Clash 拿到 mihomo.yaml", "Clash-Verge-Rev/2.0.0 ClashMeta", "MATCH,Proxy"},
		{"Surge 拿到 surge.conf", "Surge/5.20.0 (iPhone)", "SURGE-MARKER"},
		{"Loon 拿到 loon.conf", "Loon/3.2.0", "LOON-MARKER"},
		{"QX 拿到 qx.conf", "Quantumult%20X/1.5.0", "QX-MARKER"},
		{"sing-box 拿到 json", "sing-box/1.11.0", "singbox"},
		{"Stash 拿到 stash.yaml", "Stash/2.5.0", "STASH-MARKER"},
		{"Egern 拿到 egern.yaml", "Egern/1.0.0", "EGERN-MARKER"},
		{"未知客户端兜底 mihomo", "curl/8.0", "MATCH,Proxy"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := requestAuto(t, r, "/share/testcode/auto?code=testcode", c.ua)
			if w.Code != http.StatusOK {
				t.Fatalf("应 200，实际 %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), c.marker) {
				t.Fatalf("响应内容不匹配：期望含 %q，实际 %q", c.marker, truncate(w.Body.String(), 120))
			}
		})
	}
}

// TestUniversalLinkShadowrocketReturnsBase64 是该功能的核心承诺之一：
// Shadowrocket 只吃 Base64 节点列表，拿到 YAML 会直接报格式错误。
func TestUniversalLinkShadowrocketReturnsBase64(t *testing.T) {
	r, _ := universalShareEnv(t)

	w := requestAuto(t, r, "/share/testcode/auto?code=testcode", "Shadowrocket/1.0.0 (iPhone)")
	if w.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	body := strings.TrimSpace(w.Body.String())
	if body == "" {
		t.Fatal("Base64 订阅内容不能为空")
	}

	// 必须是合法 base64，且解码后是节点 URI 列表
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("返回内容不是合法 Base64: %v（内容 %q）", err, truncate(body, 80))
	}
	if !strings.Contains(string(decoded), "://") {
		t.Fatalf("解码后应含节点 URI，实际 %q", truncate(string(decoded), 120))
	}
}

// TestUniversalLinkExplicitTargetBeatsUA 锁定 ?target= 的优先级。
func TestUniversalLinkExplicitTargetBeatsUA(t *testing.T) {
	r, _ := universalShareEnv(t)

	// UA 说自己是 Surge，但显式要求 sing-box
	w := requestAuto(t, r, "/share/testcode/auto?code=testcode&target=sing-box", "Surge/5.20.0")
	if w.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "singbox") {
		t.Fatalf("显式 target=sing-box 应压过 UA，实际 %q", truncate(w.Body.String(), 120))
	}
}

// TestUniversalLinkRequiresCode 锁定鉴权：没有分享码不得拿到任何内容。
func TestUniversalLinkRequiresCode(t *testing.T) {
	r, _ := universalShareEnv(t)

	for _, path := range []string{
		"/share/testcode/auto",
		"/share/testcode/auto?code=wrong",
	} {
		w := requestAuto(t, r, path, "Clash-Verge/2.0")
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s 应 403，实际 %d", path, w.Code)
		}
	}
}

// TestUniversalLinkDisabledShareIsForbidden 锁定停用分享立即失效。
func TestUniversalLinkDisabledShareIsForbidden(t *testing.T) {
	r, _ := universalShareEnv(t)

	store := GetShareStore()
	store.mu.Lock()
	if sh, ok := store.shares["testcode"]; ok {
		sh.Enabled = false
	}
	store.mu.Unlock()

	w := requestAuto(t, r, "/share/testcode/auto?code=testcode", "Clash-Verge/2.0")
	if w.Code != http.StatusForbidden {
		t.Fatalf("停用分享应 403，实际 %d", w.Code)
	}
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// TestShareExitStripsProviderToken 锁定分享出口的凭据剥离（2026-12-13）。
//
// 落盘时已剥过 token，但那只是「写盘那一刻」的状态：用户可能把带
// {{ProviderURL}} 的 126 模板放进 output/、用 custom 预设指向外部模板，
// 或手工替换磁盘产物。而 /share 路由没有「下载期按当前凭据重写 token」
// 那一层（只有 /group 的 gateway 有）。所以在出口兜一次。
func TestShareExitStripsProviderToken(t *testing.T) {
	r, dir := universalShareEnv(t)

	// 构造一份「磁盘上带凭据」的 mihomo.yaml，模拟不受控来源
	leaky := "proxy-providers:\n" +
		"  ProviderALL:\n" +
		"    url: \"https://sub.example.com/group/g1/all.yaml?token=SECRETKEY\"\n" +
		"proxies: []\n"
	path := filepath.Join(dir, "groups", "g1", "mihomo.yaml")
	if err := os.WriteFile(path, []byte(leaky), 0o644); err != nil {
		t.Fatalf("准备产物失败: %v", err)
	}

	w := requestAuto(t, r, "/share/testcode/auto?code=testcode", "Clash-Verge/2.0")
	if w.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "SECRETKEY") {
		t.Fatalf("分享出口仍泄露 token：%q", truncate(w.Body.String(), 160))
	}
}

// TestStripSharedTokenParamsEncodedKey 锁定 R10-④：分享出口不得放行
// 百分号编码的凭据键名（网关解码后是活凭据）。
func TestStripSharedTokenParamsEncodedKey(t *testing.T) {
	in := "url: \"https://x.example/group/g1/all.yaml?%74oken=SECRET\"\n"
	got, stripped := stripSharedTokenParams(in)
	if !stripped || strings.Contains(got, "SECRET") || strings.Contains(got, "%74oken") {
		t.Fatalf("编码凭据键必须剥掉，got=%q stripped=%v", got, stripped)
	}
}

// TestStripSharedTokenParamsRemovesAPIKey 锁定分享出口剥离 api_key 别名（W-04）：
// 网关同时接受 token 与 api_key 两种写法，只剥 token 会让 api_key 形态的
// 盘上凭据原样进分享出口。大小写变体同样要剥。
func TestStripSharedTokenParamsRemovesAPIKey(t *testing.T) {
	in := "url: \"https://x.example/group/g1/all.yaml?api_key=SECRETAPI&y=1\"\n" +
		"url: \"https://x.example/group/g1/all.yaml?API_KEY=SECRETUP\"\n"
	got, stripped := stripSharedTokenParams(in)
	if !stripped {
		t.Fatalf("应报告已剥离，得到原文:\n%s", got)
	}
	if strings.Contains(got, "SECRETAPI") || strings.Contains(got, "SECRETUP") {
		t.Fatalf("api_key 凭据不得残留，得到:\n%s", got)
	}
	if !strings.Contains(got, "y=1") {
		t.Fatalf("其余参数应保留，得到:\n%s", got)
	}
}

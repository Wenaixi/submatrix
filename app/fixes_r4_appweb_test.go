package app

// R4 回归：APPWEB-3 分享密码退避+强度、APPWEB-14 组名修剪写回。

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/webui"
	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
)

func shareThrottleTestRouter(t *testing.T, app *App, dir string) *gin.Engine {
	t.Helper()
	r := gin.New()
	r.SetHTMLTemplate(template.Must(template.New("").ParseFS(webui.TemplatesFS, TemplatePattern)))
	r.POST(SubPath+"/verify", app.handleSubVerify)
	r.GET(SubPath+"/:code/*filepath", app.handleEncryptedShare(dir))
	r.GET(SubPath+"/", app.handleEncryptedShare(dir))
	return r
}

func TestSubVerifyThrottleLocksAfterFiveFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SharePassword: "strong-password-123"}

	prev := globalShareThrottle
	globalShareThrottle = &shareThrottle{entries: make(map[string]*shareThrottleEntry)}
	t.Cleanup(func() { globalShareThrottle = prev })

	app := &App{}
	r := shareThrottleTestRouter(t, app, dir)

	post := func(code string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"code": code})
		req := httptest.NewRequest(http.MethodPost, SubPath+"/verify", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.10:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	for i := 0; i < 5; i++ {
		w := post("wrong-password")
		if w.Code != http.StatusFound {
			t.Fatalf("第 %d 次错密应为 302 回分享页，实际 %d body=%s", i+1, w.Code, w.Body.String())
		}
	}
	// 第 6 次：即便密码正确也应 429 且不比对（不种 Cookie）。
	w := post("strong-password-123")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("5 次失败后第 6 次（正确密码）应 429，实际 %d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Header().Get("Set-Cookie"), subShareCookieName) {
		t.Fatal("被限流时不得种 Cookie（说明仍执行了密码比对）")
	}
}

func TestSubVerifyThrottleCooldownExpires(t *testing.T) {
	// 可注入时钟：冷却到期后正确密码可过。
	now := time.Now()
	th := &shareThrottle{entries: make(map[string]*shareThrottleEntry)}
	th.nowFn = func() time.Time { return now }
	src := "203.0.113.11"
	for i := 0; i < 5; i++ {
		if !th.allow(src) {
			t.Fatalf("第 %d 次 allow 应放行", i+1)
		}
		th.fail(src)
	}
	if th.allow(src) {
		t.Fatal("冷却期内 allow 应拒绝")
	}
	now = now.Add(shareThrottleCooldown + time.Second)
	if !th.allow(src) {
		t.Fatal("冷却到期后 allow 应恢复放行")
	}
}

func TestUpdateConfigRejectsShortSharePassword(t *testing.T) {
	app, _ := updateConfigTestApp(t)
	content := "api-key: 'test-admin-key'\nshare-password: '1234'\ngroups:\n  - name: g1\n    enabled: true\n    urls:\n      - 'https://example.com/sub.yaml'\n"
	w := postConfig(t, app, content)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("短 share-password 应 400，实际 %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "share-password") {
		t.Fatalf("400 文案须点名字段，实际 body=%s", w.Body.String())
	}
}

func TestSaveGroupsTrimsNameAndToggleTrims(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen-port: \":8299\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	config.GlobalConfig = &config.Config{}
	useTestStore(t, newMemStore(t))

	app := &App{ctx: context.Background(), configPath: cfgPath}
	r := gin.New()
	r.POST("/api/groups", app.saveGroupsHandler)
	r.POST("/api/groups/toggle", app.toggleGroupHandler)

	body := `{"groups":[{"name":" mtf ","urls":["https://example.com/sub"]}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/groups", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("带空格组名保存应 200（修剪后校验），实际 %d body=%s", w.Code, w.Body.String())
	}
	data, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data), "mtf") || strings.Contains(string(data), `" mtf "`) || strings.Contains(string(data), "name: ' mtf '") || strings.Contains(string(data), "name: \" mtf \"") {
		t.Fatalf("落盘组名须为修剪值 mtf，实际=%s", string(data))
	}

	// toggle 带空格名命中同一组。
	req2 := httptest.NewRequest(http.MethodPost, "/api/groups/toggle", strings.NewReader(`{"name":" mtf ","enabled":false}`))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("toggle 带空格名应命中已修剪组，实际 %d body=%s", w2.Code, w2.Body.String())
	}
	// 只断 200 会假绿：删掉 server.go 里 toggle 的落盘赋值仍然返回 200。必须读盘确认。
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Groups []config.GroupConfig `yaml:"groups"`
	}
	if err := yaml.Unmarshal(after, &saved); err != nil {
		t.Fatalf("落盘配置应可解析: %v\n%s", err, after)
	}
	if len(saved.Groups) != 1 || saved.Groups[0].Name != "mtf" {
		t.Fatalf("落盘应只有 mtf 一组，实际=%+v", saved.Groups)
	}
	if saved.Groups[0].Enabled == nil || *saved.Groups[0].Enabled {
		t.Fatalf("toggle 后 mtf 的 enabled:false 必须落盘，实际=%v", saved.Groups[0].Enabled)
	}
}

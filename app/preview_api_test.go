package app

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// previewTestRouter 起一个只挂预检 handler 的测试路由（不走鉴权组，
// handler 本身需要会话的口径由 registerAuthRoutes 独立测试覆盖）。
func previewTestRouter(app *App) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/groups/preview", app.previewGroupHandler)
	return r
}

func okSubServer(t *testing.T) *httptest.Server {
	t.Helper()
	sub := "proxies:\n  - name: ok-1\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: ok-2\n    type: http\n    server: 1.1.1.2\n    port: 80\n"
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/yaml")
		_, _ = w.Write([]byte(sub))
	}))
}

func statusServer(code int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
}

// TestGroupPreviewThreeStates 锁定预检按条回显：本地一路可解析、
// 远程回环被防误配拒收并给出可读原因、非法形态不误报 ok:true。
// （200/404/格式未知三种远程状态在 proxy 层 TestProbeGroupSources 直测。）
func TestGroupPreviewThreeStates(t *testing.T) {
	oldCfg := config.GlobalConfig
	config.GlobalConfig = &config.Config{PublicURL: "", SubscriptionKey: "probe-key", APIKey: "admin-key"}
	t.Cleanup(func() { config.GlobalConfig = oldCfg })

	okSrv := okSubServer(t)
	defer okSrv.Close()
	notFoundSrv := statusServer(http.StatusNotFound, "nope")
	defer notFoundSrv.Close()
	unknownSrv := statusServer(http.StatusOK, "这不是任何订阅格式的纯文本内容\n")
	defer unknownSrv.Close()

	app := &App{}
	r := previewTestRouter(app)

	body := fmt.Sprintf(`{"group":{"name":"probe-g","urls":[%q,%q,%q],"local_content":"ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#local-probe"}}`,
		okSrv.URL+"/sub.yaml", notFoundSrv.URL+"/sub.yaml", unknownSrv.URL+"/sub.yaml")
	req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("预检应 200，得到 %d, body=%s", w.Code, w.Body.String())
	}
	resp := w.Body.String()
	if !strings.Contains(resp, `"ok":true`) {
		t.Fatalf("应有 ok:true 的来源，得到: %s", resp)
	}
	if !strings.Contains(resp, `"nodes":1`) {
		t.Fatalf("本地来源应报 1 节点，得到: %s", resp)
	}
	if !strings.Contains(resp, "本机") {
		t.Fatalf("远程回环应给出防误配原因，得到: %s", resp)
	}
	if !strings.Contains(resp, "local://probe-g") {
		t.Fatalf("本地来源应单独成行，得到: %s", resp)
	}
}

// TestGroupPreviewRejectsBadScheme 锁定预检同样执行保存口径：非法 scheme 即 400。
func TestGroupPreviewRejectsBadScheme(t *testing.T) {
	app := &App{}
	r := previewTestRouter(app)
	body := `{"group":{"name":"probe-g","urls":["file:///etc/passwd"]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 scheme 预检应 400，得到 %d, body=%s", w.Code, w.Body.String())
	}
}

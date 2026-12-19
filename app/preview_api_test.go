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

const probeSubYAML = "proxies:\n  - name: ok-1\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: ok-2\n    type: http\n    server: 1.1.1.2\n    port: 80\n"

func okSubServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/yaml")
		_, _ = w.Write([]byte(probeSubYAML))
	}))
}

// TestGroupPreviewThreeStates 锁定预检的两条契约：
//  1. 回环字面量来源整单 400。isValidSubURL 已统一委托 config.ValidateSubURL
//     （回环被拒），不再先 200 再逐源回显「本机」；运行期 proxy/group_fetch.go
//     对回环绝对订阅地址同样拒收，保存/预检/运行期三层口径一致。
//  2. 合法来源仍按条回显：有效源、拉取失败、格式未知、本地内容各自成行，整体 200。
//     用站内相对引用 /group/<名>/all.yaml + 本地 mock 路由，不连真实外网。
func TestGroupPreviewThreeStates(t *testing.T) {
	t.Run("回环来源整单 400", func(t *testing.T) {
		oldCfg := config.GlobalConfig
		config.GlobalConfig = &config.Config{PublicURL: "", SubscriptionKey: "probe-key", APIKey: "admin-key"}
		t.Cleanup(func() { config.GlobalConfig = oldCfg })

		loopSrv := okSubServer(t)
		defer loopSrv.Close()

		app := &App{}
		r := previewTestRouter(app)
		body := fmt.Sprintf(`{"group":{"name":"probe-g","urls":[%q],"local_content":"ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#local-probe"}}`, loopSrv.URL+"/sub.yaml")
		req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("回环来源预检应 400，得到 %d, body=%s", w.Code, w.Body.String())
		}
		resp := w.Body.String()
		// 不能只验状态码：错误体必须给出可读原因并回显被拒地址。
		if !strings.Contains(resp, "订阅 URL") || !strings.Contains(resp, "127.0.0.1") {
			t.Fatalf("应给出拒绝原因与被拒地址，得到: %s", resp)
		}
		if strings.Contains(resp, `"ok":true`) {
			t.Fatalf("整单被拒时不应出现 ok:true，得到: %s", resp)
		}
	})

	t.Run("合法来源按条回显", func(t *testing.T) {
		oldCfg := config.GlobalConfig
		t.Cleanup(func() { config.GlobalConfig = oldCfg })

		mux := http.NewServeMux()
		mux.HandleFunc("/group/ok/all.yaml", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/yaml")
			_, _ = w.Write([]byte(probeSubYAML))
		})
		mux.HandleFunc("/group/missing/all.yaml", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("nope"))
		})
		mux.HandleFunc("/group/unknown/all.yaml", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("这不是任何订阅格式的纯文本内容\n"))
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()
		// 相对引用在未配 public-url 时回退本机监听口；把监听口指向 mock 服务，
		// 三态即可在本地跑完，不触真实外网（回环在这里是预期的自拉行为）。
		config.GlobalConfig = &config.Config{
			PublicURL:       "",
			SubscriptionKey: "probe-key",
			APIKey:          "admin-key",
			ListenPort:      ":" + srv.URL[strings.LastIndex(srv.URL, ":")+1:],
		}

		app := &App{}
		r := previewTestRouter(app)
		body := `{"group":{"name":"probe-g","urls":["/group/ok/all.yaml","/group/missing/all.yaml","/group/unknown/all.yaml"],"local_content":"ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#local-probe"}}`
		req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("合法来源预检应 200，得到 %d, body=%s", w.Code, w.Body.String())
		}
		resp := w.Body.String()
		if !strings.Contains(resp, `"ok":true`) {
			t.Fatalf("应有 ok:true 的来源，得到: %s", resp)
		}
		if !strings.Contains(resp, `"nodes":1`) {
			t.Fatalf("本地来源应报 1 节点，得到: %s", resp)
		}
		if !strings.Contains(resp, "local://probe-g") {
			t.Fatalf("本地来源应单独成行，得到: %s", resp)
		}
		// 失败源不得误报 ok:true：404 与格式未知各自带原因与来源标识。
		for _, want := range []string{"/group/missing/all.yaml", "/group/unknown/all.yaml", `"ok":false`, "未知格式"} {
			if !strings.Contains(resp, want) {
				t.Fatalf("响应缺少 %q: %s", want, resp)
			}
		}
	})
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

package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func groupCheckRouter(app *App) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/groups/:name/check", app.triggerGroupCheckHandler)
	return r
}

// TestTriggerGroupCheckNotFound 组不存在应 404（不是静默 200）。
func TestTriggerGroupCheckNotFound(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{Groups: []config.GroupConfig{{Name: "real-g"}}}
	t.Cleanup(func() { config.GlobalConfig = old })

	app := &App{}
	r := groupCheckRouter(app)
	req := httptest.NewRequest(http.MethodPost, "/api/groups/ghost/check", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在的组应 404，得到 %d body=%s", w.Code, w.Body.String())
	}
}

// TestTriggerGroupCheckBadName 组名非法应 400（路径穿越防线在入口）。
func TestTriggerGroupCheckBadName(t *testing.T) {
	app := &App{}
	r := groupCheckRouter(app)
	req := httptest.NewRequest(http.MethodPost, "/api/groups/bad%20name/check", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法组名应 400，得到 %d body=%s", w.Code, w.Body.String())
	}
}

// TestTriggerGroupCheckStartsSingleGroup 正常组应起轮并回显组名；
// checking 已为真时拒绝重复触发（409）。禁用组另见
// TestTriggerGroupCheckDisabledGroup。
func TestTriggerGroupCheckStartsSingleGroup(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{Groups: []config.GroupConfig{{Name: "real-g", Enabled: boolPtr(true)}}}
	t.Cleanup(func() { config.GlobalConfig = old })

	app := &App{}
	app.checkChan = make(chan struct{}, 1)
	r := groupCheckRouter(app)

	req := httptest.NewRequest(http.MethodPost, "/api/groups/real-g/check", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("正常组应 200，得到 %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "real-g") {
		t.Fatalf("响应应回显组名，得到 %s", w.Body.String())
	}

	// 模拟已有检测在跑：再次触发应 409，不重复起轮。
	app.checking.Store(true)
	req2 := httptest.NewRequest(http.MethodPost, "/api/groups/real-g/check", nil)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("检测中再次触发应 409，得到 %d body=%s", w2.Code, w2.Body.String())
	}
	app.checking.Store(false)
}

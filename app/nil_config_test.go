package app

// APPWEB-13：请求路径直接解引用 config.GlobalConfig 时，配置未加载即 panic。
// currentConfig 降级为零值语义，这里锁定三条代表性路径。

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func TestRequestPathSurvivesNilGlobalConfig(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = nil

	// 分组列表：空结果而不是 panic。
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/groups", nil)
	(&App{}).getGroupsHandler(c)
	if w.Code != http.StatusOK {
		t.Fatalf("getGroupsHandler 应降级为空结果，实际 %d", w.Code)
	}

	// 加密分享验证：分享密码视为空 → 403「未开启」，而不是 panic。
	r := gin.New()
	r.POST(SubPath+"/verify", (&App{}).handleSubVerify)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodPost, SubPath+"/verify", nil))
	if w2.Code != http.StatusForbidden {
		t.Fatalf("handleSubVerify 应降级为 403，实际 %d", w2.Code)
	}

	// 下次重置时间：空 cron + 空间隔走默认钳制，不 panic。
	if next := calcNextResetTimeAt(time.Now(), time.Time{}); next.IsZero() {
		t.Fatal("calcNextResetTimeAt 不应返回零值")
	}
}

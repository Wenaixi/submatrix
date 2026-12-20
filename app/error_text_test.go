package app

// APPWEB-10：对外错误响应收敛为固定文案，内部错误原文与路径只进日志。

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestInternalErrorsDoNotEchoDetails(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// getConfig：配置文件缺失 → 500 固定文案，不回显内部路径。
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/config", nil)
	missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	(&App{configPath: missing}).getConfig(c)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("getConfig 应 500，实际 %d", w.Code)
	}
	if body := w.Body.String(); strings.Contains(body, missing) || strings.Contains(body, "does-not-exist") {
		t.Fatalf("响应不得回显内部路径: %s", body)
	}

	// proxyCheckHandler：非法 JSON → 400 固定文案，不回显解析器原文。
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/api/proxy/check", strings.NewReader("{not-json"))
	(&App{}).proxyCheckHandler(c2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("非法 JSON 应 400，实际 %d", w2.Code)
	}
	if body := w2.Body.String(); strings.Contains(body, "invalid character") || strings.Contains(body, "unexpected") {
		t.Fatalf("响应不得回显解析器错误原文: %s", body)
	}
}

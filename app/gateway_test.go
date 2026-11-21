package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func TestUnifiedAuthMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	expectedKey := "test-secret"

	router := gin.New()
	router.Use(UnifiedAuthMiddleware(expectedKey))
	router.GET("/protected", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	tests := []struct {
		name       string
		url        string
		headerKey  string
		headerVal  string
		wantStatus int
	}{
		{"无密钥访问被拒绝", "/protected", "", "", http.StatusUnauthorized},
		{"错误密钥访问被拒绝", "/protected?token=wrong", "", "", http.StatusUnauthorized},
		{"Query参数token正确访问成功", "/protected?token=test-secret", "", "", http.StatusOK},
		{"Query参数api_key正确访问成功", "/protected?api_key=test-secret", "", "", http.StatusOK},
		{"Header X-API-Key访问成功", "/protected", "X-API-Key", "test-secret", http.StatusOK},
		{"Header Bearer Token访问成功", "/protected", "Authorization", "Bearer test-secret", http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, tt.url, nil)
			if tt.headerKey != "" {
				req.Header.Set(tt.headerKey, tt.headerVal)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("%s: status = %d, want %d", tt.name, w.Code, tt.wantStatus)
			}
		})
	}
}

func TestGroupRoutesDelivery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()

	groupDir := filepath.Join(tmpDir, "groups", "free-a")
	_ = os.MkdirAll(groupDir, 0755)
	_ = os.WriteFile(filepath.Join(groupDir, "all.yaml"), []byte("proxies: []"), 0644)

	router := gin.New()
	RegisterGroupRoutes(router, tmpDir, UnifiedAuthMiddleware("secret"))

	// 正确 token 获取组订阅文件
	req, _ := http.NewRequest(http.MethodGet, "/group/free-a/all.yaml?token=secret", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}
	if w.Body.String() != "proxies: []" {
		t.Errorf("unexpected body: %s", w.Body.String())
	}
}

// TestSubStoreProxyDisabled 未启用 Sub-Store 时必须给出明确提示，
// 而不是把请求转发到拼错的 http://127.0.0.1:（进而拨到 80 端口）。
func TestSubStoreProxyDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()
	config.GlobalConfig = &config.Config{SubStorePort: "", APIKey: "k"}

	router := gin.New()
	_ = RegisterSubStoreProxy(router, UnifiedAuthMiddleware("k"))

	req, _ := http.NewRequest(http.MethodGet, "/sub-store/?token=k", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("未启用时应返回 503，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "sub-store-port") {
		t.Errorf("提示里应说明需要设置 sub-store-port，实际: %s", w.Body.String())
	}
}

// TestSubStoreProxyReadsPortAtRequestTime 反代目标必须在请求时现算，
// 这样配置热重载改端口后立刻生效，不用重启。
func TestSubStoreProxyReadsPortAtRequestTime(t *testing.T) {
	gin.SetMode(gin.TestMode)

	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	// 先用一个不可达端口启动，再热切换成"未启用"，
	// 若反代读的是启动快照，第二次请求仍会尝试转发而得不到 503。
	config.GlobalConfig = &config.Config{SubStorePort: ":19999", APIKey: "k"}
	router := gin.New()
	_ = RegisterSubStoreProxy(router, UnifiedAuthMiddleware("k"))

	// 切到未启用（等价于热重载把端口清空）
	config.GlobalConfig = &config.Config{SubStorePort: "", APIKey: "k"}

	req, _ := http.NewRequest(http.MethodGet, "/sub-store/?token=k", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("热重载清空端口后应按当前配置返回 503，实际 %d", w.Code)
	}
}

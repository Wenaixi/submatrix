package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func shareTestContext(t *testing.T, target string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)
	return c
}

// R6：public-url 为空时分享链接也必须绝对化。
// 后端用请求 canonical 基址补全，前端 absoluteShareURL 只是兜底；
// 此前返回相对 /share/... 被访客复制到别的设备后必然打不开。
func TestShareLinksAbsoluteWithoutPublicURL(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{PublicURL: ""}
	c := shareTestContext(t, "http://share.example.com:8443/api/shares")
	base := GetCanonicalBaseURL(c)

	sh := &Share{ID: "abc123", GroupName: "g1"}
	links := []string{
		buildShareLink(sh, base),
		buildShareSubscriptionLink(sh, base),
		buildShareUniversalLink(sh, base),
	}
	for _, got := range links {
		if !strings.HasPrefix(got, "http://share.example.com:8443/") {
			t.Errorf("public-url 为空时链接必须绝对: %q", got)
		}
	}
}

// R6：显式回环 public-url 等同未配置：canonical 基址按请求推导，
// 不得把回环地址当外部地址返回。
func TestPublicBaseLoopbackCanonicalURL(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{PublicURL: "http://127.0.0.1:8199"}
	c := shareTestContext(t, "http://share.example.com/api/shares")
	if got := GetCanonicalBaseURL(c); got != "http://share.example.com" {
		t.Fatalf("显式回环应等同未配置、按请求推导，得到 %q", got)
	}
}

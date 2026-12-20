package app

// APPWEB-15：/sub-info 是匿名公共路由，客户端会高频拉取。
// 计数器归零（刚重启）或结束时间为零时，旧实现每次都整份读盘并解析报告；
// 响应也没有 no-store。这里锁定「文件不变不重复解析」与缓存头。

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

// resetReportFallbackCacheForTest 清空缓存，避免用例之间互相污染。
func resetReportFallbackCacheForTest() {
	reportFallbackCache.mu.Lock()
	defer reportFallbackCache.mu.Unlock()
	reportFallbackCache.path = ""
	reportFallbackCache.modTime = time.Time{}
	reportFallbackCache.size = 0
	reportFallbackCache.fb = reportFallback{}
}

func TestSubscriptionInfoNoStore(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{OutputDir: t.TempDir()}

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/sub-info", nil)

	app := &App{}
	app.handleSubscriptionInfo(c)

	if got := w.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Fatalf("订阅信息含运行元信息，必须 no-store，实际 Cache-Control=%q", got)
	}
}

// 缓存键是「路径 + mtime + size」：文件不变命中缓存，文件一变立刻重新解析。
func TestReportFallbackCacheInvalidatesOnChange(t *testing.T) {
	resetReportFallbackCacheForTest()
	t.Cleanup(resetReportFallbackCacheForTest)

	path := filepath.Join(t.TempDir(), "subs-analysis.yaml")
	write := func(content string, mtime time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		// 显式设置 mtime：两次写入可能落在同一时间戳上，靠 mtime 判断失效会假绿。
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	const first = "check_info:\n  check_traffic_upload_raw: 111\n  check_traffic_download_raw: 222\n  check_end_time_raw: '2026-12-20T10:00:00+08:00'\n"
	const second = "check_info:\n  check_traffic_upload_raw: 333\n  check_traffic_download_raw: 444\n  check_end_time_raw: '2026-12-20T11:00:00+08:00'\n"
	t1 := time.Now().Add(-time.Hour).Truncate(time.Second)
	t2 := t1.Add(time.Minute)

	write(first, t1)
	if got := loadReportFallbackFrom(path); got.trafficUploadRaw != 111 || got.trafficDownloadRaw != 222 {
		t.Fatalf("首次解析错误: %+v", got)
	}
	// 文件未改动：应命中缓存，返回同一份数据。
	if got := loadReportFallbackFrom(path); got.trafficUploadRaw != 111 {
		t.Fatalf("缓存命中失败: %+v", got)
	}

	write(second, t2)
	if got := loadReportFallbackFrom(path); got.trafficUploadRaw != 333 || got.trafficDownloadRaw != 444 {
		t.Fatalf("文件变化后必须重新解析，实际: %+v", got)
	}
}

package platform

// 本轮审查循环修复的回归测试：
//   - cp-S1 测速日志不得打印自定义测速地址里的 token

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestCheckSpeedLogRedactsQueryToken 锁定 cp-S1：
// 自建测速地址形如 .../speedtest?bytes=...&token=<AUTH_TOKEN>，token 是凭据，
// debug 日志不得原样打印。
func TestCheckSpeedLogRedactsQueryToken(t *testing.T) {
	var buf strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, 256<<10))
	}))
	defer srv.Close()

	const secret = "SUPER-SECRET-TOKEN"
	_, _, _ = CheckSpeed(context.Background(), &http.Client{Timeout: 5 * time.Second}, nil,
		srv.URL+"/speedtest?bytes=1024&token="+secret, 5, 1)

	if strings.Contains(buf.String(), secret) {
		t.Fatalf("测速地址的 token 不得明文进日志: %s", buf.String())
	}
}

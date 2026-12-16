package utils

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

var TestAPI = "https://apprise.xxxxxx.com/notify"
var TestURLs = []string{
	// "bark://api.day.app/xxxxxxxxxxxxxxx",
	// "tgram://xxxxxxxxxxxxxxxxxxx/xxxxxxxxxxxxxxxx",
	// "mailto://xxxxxxxx:yyyyyyyyy@qq.com",
}

// helper: 设置全局配置并在测试结束后恢复
func withTestConfig() {
	config.GlobalConfig.AppriseAPIServer = TestAPI
	config.GlobalConfig.RecipientURL = TestURLs
	config.GlobalConfig.NotifyTitle = "🔔 节点状态更新 [测试]"
}

func TestNotify(t *testing.T) {
	// 需要真实 Apprise 服务与有效通知渠道；设置 NOTIFY_TEST=1 且配置 TestURLs 才运行
	if os.Getenv("NOTIFY_TEST") == "" || len(TestURLs) == 0 {
		t.Skip("跳过通知测试（设置 NOTIFY_TEST=1 并填写 TestURLs 时启用）")
	}
	withTestConfig()

	req := NotifyRequest{
		URLs:  TestURLs[0],
		Title: "测试通知",
		Body:  "测试内容",
	}

	if err := Notify(req, ""); err != nil {
		t.Fatalf("Notify() 失败: %v", err)
	}
}

// captureServer 是通知真断言的探针：记录 httptest 收到的 NotifyRequest。
type captureServer struct {
	mu   sync.Mutex
	reqs []NotifyRequest
	srv  *httptest.Server
}

func newCaptureServer(t *testing.T) *captureServer {
	t.Helper()
	c := &captureServer{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var nr NotifyRequest
		if err := json.Unmarshal(body, &nr); err == nil {
			c.mu.Lock()
			c.reqs = append(c.reqs, nr)
			c.mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(c.srv.Close)
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
	orig := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = orig })
	cfg := *orig
	cfg.AppriseAPIServer = c.srv.URL
	cfg.RecipientURL = []string{"json://receiver"}
	cfg.NotifyTitle = "🔔 节点状态更新 [测试]"
	config.GlobalConfig = &cfg
	return c
}

func (c *captureServer) waitFor(t *testing.T) NotifyRequest {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		if len(c.reqs) > 0 {
			r := c.reqs[0]
			c.mu.Unlock()
			return r
		}
		c.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("超时仍未收到通知请求")
	return NotifyRequest{}
}

// TEST-2 真断言：三条通知路径必须真的把拼装好的请求送到 Apprise 服务器。
func TestBroadcastNotifyDelivers(t *testing.T) {
	cap := newCaptureServer(t)
	broadcastNotify(NotifyNodeStatus, "广播标题", "广播内容", "")
	got := cap.waitFor(t)
	if got.Title != "广播标题" || !strings.Contains(got.Body, "广播内容") {
		t.Fatalf("捕获通知不对，得到 %+v", got)
	}
}

func TestSendNotifyCheckResultDelivers(t *testing.T) {
	cap := newCaptureServer(t)
	SendNotifyCheckResult(5, "2.09G")
	got := cap.waitFor(t)
	if !strings.Contains(got.Body, "可用节点：5") || !strings.Contains(got.Body, "2.09G") {
		t.Fatalf("应含节点数与流量，得到 %+v", got)
	}
	if got.Title != "🔔 节点状态更新 [测试]" {
		t.Fatalf("标题应来自 NotifyTitle，得到 %q", got.Title)
	}
}

func TestSendNotifyDetectLatestReleaseDelivers(t *testing.T) {
	cap := newCaptureServer(t)
	SendNotifyDetectLatestRelease("v1.2.3", "2.0.0", false, true, "https://example.invalid/dl.zip")
	got := cap.waitFor(t)
	if !strings.Contains(got.Body, "2.0.0") || !strings.Contains(got.Body, "https://example.invalid/dl.zip") {
		t.Fatalf("应含新版本与下载地址，得到 %+v", got)
	}
	if !stringContains(got.Title, "新版本") {
		t.Fatalf("标题应含新版本，得到 %q", got.Title)
	}
}

func stringContains(s, sub string) bool { return strings.Contains(s, sub) }

// GLUE-4 回归：代理地址无效分支的日志必须脱敏，原始口令不得进日志。
func TestRedactNotifyURLStripsPassword(t *testing.T) {
	got := redactNotifyURL("http://user:secretpass@host:99999/path?token=x")
	if strings.Contains(got, "secretpass") || strings.Contains(got, "token") {
		t.Errorf("脱敏后不得含口令/query，得到 %q", got)
	}
	if got != "http://host:99999" {
		t.Errorf("应只留 scheme+host，得到 %q", got)
	}
	// getClient 对畸形带口令地址走 Warn 且回退直连，调用本身不应 panic/泄漏到返回值。
	c := getClient("http://user:secretpass@host:99999")
	if c == nil {
		t.Fatal("回退直连客户端不应为 nil")
	}
}

package utils

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	config.Mutate(func(c *config.Config) { c.AppriseAPIServer = TestAPI })
	config.Mutate(func(c *config.Config) { c.RecipientURL = TestURLs })
	config.Mutate(func(c *config.Config) { c.NotifyTitle = "🔔 节点状态更新 [测试]" })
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
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	orig := config.Current()
	t.Cleanup(func() { config.Store(orig) })
	cfg := *orig
	cfg.AppriseAPIServer = c.srv.URL
	cfg.RecipientURL = []string{"json://receiver"}
	cfg.NotifyTitle = "🔔 节点状态更新 [测试]"
	config.Store(&cfg)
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

// 前缀 + 默认参数：Apprise 的标签前缀（"1:alerts=bark"）属于 scheme 的一部分，
// 补默认参数时不得丢失，否则 bark/ntfy 的 tag 路由全部失效。
func TestNotifyDecorateURLKeepsSchemePrefix(t *testing.T) {
	cases := []struct {
		raw    string
		prefix string
		kind   NotifyKind
		param  string
	}{
		{"1:alerts=bark://api.day.app/device", "1:alerts=bark", NotifyNodeStatus, "group"},
		{"2:tag=ntfy://ntfy.sh/topic#frag", "2:tag=ntfy", NotifyNewRelease, "tags"},
	}
	for _, tc := range cases {
		got := decorateURL(tc.raw, tc.kind, "")
		if !strings.HasPrefix(got, tc.prefix+"://") {
			t.Fatalf("前缀丢失: got=%q want prefix=%q", got, tc.prefix)
		}
		u, err := url.Parse("http://" + strings.TrimPrefix(got, tc.prefix+"://"))
		if err != nil {
			t.Fatalf("装饰后地址无法解析: %v (%q)", err, got)
		}
		if u.Query().Get(tc.param) == "" {
			t.Errorf("应补默认参数 %s，得到 %q", tc.param, got)
		}
		if strings.Contains(tc.raw, "#") && !strings.HasSuffix(got, "#frag") {
			t.Errorf("fragment 应保留，得到 %q", got)
		}
	}
}

// R2 表驱动断言：空 IconURL 不注入图标参数、不覆盖用户同名参数、保留 # fragment。
func TestNotifyDecorateURLPreservesUserParamsAndFragment(t *testing.T) {
	cases := []struct {
		name         string
		raw          string
		kind         NotifyKind
		wantQuery    map[string]string
		wantAbsent   []string
		wantFragment string
	}{
		{
			name: "bark 保留用户 icon/copy/group/category 且不补 image",
			raw:  "bark://api.day.app/device?icon=https%3A%2F%2Fmine%2Ficon.png&copy=mine&group=mygrp&category=mycat&foo=bar#frag",
			kind: NotifyNodeStatus,
			wantQuery: map[string]string{
				"icon":     "https://mine/icon.png",
				"copy":     "mine",
				"group":    "mygrp",
				"category": "mycat",
				"foo":      "bar",
			},
			wantAbsent:   []string{"image"},
			wantFragment: "frag",
		},
		{
			name: "bark 无查询参数时仍保留 fragment 并补默认参数",
			raw:  "bark://api.day.app/device#section",
			kind: NotifyNodeStatus,
			wantQuery: map[string]string{
				"copy":     RepoURL,
				"group":    "scp-node",
				"category": "节点状态更新",
			},
			wantAbsent:   []string{"icon", "image"},
			wantFragment: "section",
		},
		{
			name: "ntfy 保留用户 tags/avatar_url 且不注入空图标",
			raw:  "ntfy://ntfy.sh/topic?tags=mytag&avatar_url=https%3A%2F%2Fmine%2Fav.png#sec",
			kind: NotifyNewRelease,
			wantQuery: map[string]string{
				"tags":       "mytag",
				"avatar_url": "https://mine/av.png",
				"click":      RepoURL,
				"attach":     "https://example.invalid/dl.zip",
			},
			wantFragment: "sec",
		},
		{
			name:         "ntfy 空 IconURL 无 avatar_url",
			raw:          "ntfy://ntfy.sh/topic?x=1#frag",
			kind:         NotifyNodeStatus,
			wantQuery:    map[string]string{"tags": "submatrix,node-status", "x": "1", "click": RepoURL},
			wantAbsent:   []string{"avatar_url"},
			wantFragment: "frag",
		},
		{
			name:         "discord 空 IconURL 不注 avatar 且保留用户 footer",
			raw:          "discord://webhookid/token?footer=mine#f",
			kind:         NotifyNewRelease,
			wantQuery:    map[string]string{"footer": "mine"},
			wantAbsent:   []string{"avatar", "avatar_url"},
			wantFragment: "f",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decorateURL(tc.raw, tc.kind, "https://example.invalid/dl.zip")
			u, err := url.Parse(got)
			if err != nil {
				t.Fatalf("装饰后地址无法解析: %v (%q)", err, got)
			}
			q := u.Query()
			for k, want := range tc.wantQuery {
				if v := q.Get(k); v != want {
					t.Errorf("参数 %s = %q，期望 %q（完整地址 %q）", k, v, want, got)
				}
			}
			for _, k := range tc.wantAbsent {
				if _, ok := q[k]; ok {
					t.Errorf("不应注入参数 %s，实际值 %q（完整地址 %q）", k, q.Get(k), got)
				}
			}
			if u.Fragment != tc.wantFragment {
				t.Errorf("fragment = %q，期望 %q（完整地址 %q）", u.Fragment, tc.wantFragment, got)
			}
			// fragment 不得被 ParseQuery 吞成查询参数值
			for k, v := range q {
				if strings.Contains(strings.Join(v, ","), "#") {
					t.Errorf("参数 %s 的值混入了 fragment: %q", k, v)
				}
			}
		})
	}
}

// GLUE-2 回归：配置了接收者却没配置 apprise-api-server 时通知不会发送，
// 必须留下一条说明原因的错误日志，而不是静默失效让用户以为已开启通知。
func TestBroadcastNotifyLogsMissingServer(t *testing.T) {
	var buf bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })

	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	orig := config.Current()
	t.Cleanup(func() { config.Store(orig) })
	cfg := *orig
	cfg.AppriseAPIServer = ""
	cfg.RecipientURL = []string{"json://receiver"}
	config.Store(&cfg)

	broadcastNotifySync(NotifyNodeStatus, "标题", "内容", "")

	if !strings.Contains(buf.String(), "apprise-api-server") {
		t.Fatalf("应记录一条说明缺少 apprise-api-server 的错误日志，实际日志: %q", buf.String())
	}
}

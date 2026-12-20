package save

// 模板拉取地址可能带凭据查询串（如 ?token=），而失败日志会长期保留在
// /api/logs 里。本文件锁定两件事：日志用的 URL 必须去掉查询串与 userinfo，
// 底层 *url.Error 也不能把完整 URL 带进错误文本。

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRedactURLForLog(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://example.com/tpl.yaml?token=secret", "https://example.com/tpl.yaml"},
		{"https://user:pass@example.com/tpl.yaml?x=1#frag", "https://user@example.com/tpl.yaml"},
		{"https://example.com/tpl.yaml", "https://example.com/tpl.yaml"},
	}
	for _, c := range cases {
		if got := redactURLForLog(c.in); got != c.want {
			t.Errorf("redactURLForLog(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// 连接失败时 *url.Error 默认带完整 URL；fetchURL 必须只保留底层原因。
func TestFetchURLErrorRedactsURL(t *testing.T) {
	client := &http.Client{Timeout: 2 * time.Second}
	_, err := fetchURL(client, "http://127.0.0.1:1/template.yaml?token=secret")
	if err == nil {
		t.Fatal("连接失败应返回错误")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("错误文本不应含查询串凭据: %v", err)
	}
}

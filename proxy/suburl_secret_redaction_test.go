package proxies

// 本文件锁定「订阅凭据不进日志与统计」的口径（proxy-config-new-01 / new-02）。
//
// 两类泄漏源：
//   - readSubscriptionBody 的体积告警把 resp.Request.URL 原样交给 slog，
//     该 URL 带 ?token=（组间相对引用由 expandGroupRelativeURL 拼入）；
//   - transport 层错误是 *url.Error，Error() 内含完整目标 URL（含 token），
//     经 group_fetch.go 写进 SubStats.ErrMsg，最终落进
//     stats/subs-analysis.yaml 并随 /api/analysis-report 下发。

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRedactErrURLStripsToken(t *testing.T) {
	raw := &url.Error{Op: "Get", URL: "https://host/api/v1/sub?token=SECRET", Err: io.EOF}
	wrapped := fmt.Errorf("3次重试后失败: %w", raw)

	for _, tc := range []struct {
		name       string
		in         error
		wantPrefix string
	}{
		{"裸 url.Error", raw, `Get "https://host/api/v1/sub"`},
		{"包装后的 url.Error", wrapped, "3次重试后失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := redactErrURL(tc.in)
			if got == nil {
				t.Fatal("非 nil 输入不应返回 nil")
			}
			if strings.Contains(got.Error(), "SECRET") {
				t.Fatalf("订阅 token 未脱敏: %s", got.Error())
			}
			if !strings.Contains(got.Error(), tc.wantPrefix) {
				t.Errorf("脱敏后应保留原始信息 %q: %s", tc.wantPrefix, got.Error())
			}
		})
	}

	if redactErrURL(nil) != nil {
		t.Error("nil 应原样返回 nil")
	}
	// Unwrap 必须保留：下游用 errors.As/Is 分类错误，不能因为脱敏而断链。
	var ue *url.Error
	if !errors.As(redactErrURL(wrapped), &ue) {
		t.Fatal("redactErrURL 必须保留 Unwrap 链")
	}
}

func TestSubscriptionSizeWarnRedactsToken(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	u, err := url.Parse("https://host/sub?token=SECRET")
	if err != nil {
		t.Fatal(err)
	}
	resp := &http.Response{
		ContentLength: warnLimitSize, // 触发「订阅文件较大」告警
		Request:       &http.Request{URL: u},
		Body:          io.NopCloser(strings.NewReader("vless://a@b:443#n\n")),
	}
	if _, fail := readSubscriptionBody(resp); fail != nil {
		t.Fatalf("读取失败: %+v", fail)
	}
	if out := buf.String(); strings.Contains(out, "SECRET") {
		t.Fatalf("体积告警日志泄漏订阅 token: %s", out)
	}
}

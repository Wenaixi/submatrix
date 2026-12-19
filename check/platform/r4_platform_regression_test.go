package platform

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- 1: 完成态字节下限 + 网络层字节不得吹高空体/小样本 ----------

// TestR4SpeedNetBytesNeedUsableBody 覆盖生产路径（check.go 传
// getBytes = job.Client.BytesRead.Load() 非 nil）：
// 网络层计数含握手与响应头，空体或极小正文时不得拿它当分子。
func TestR4SpeedNetBytesNeedUsableBody(t *testing.T) {
	t.Run("200空体+getNetBytes=4096必须失败", func(t *testing.T) {
		var netBytes atomic.Uint64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 模拟 TCP/TLS 握手与响应头：正文为零，网络层却有真实字节。
			netBytes.Add(4096)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		getNetBytes := func() uint64 { return netBytes.Load() }

		speed, _, err := CheckSpeed(context.Background(), newTestClient(), getNetBytes, srv.URL, 5, 0)
		if err == nil {
			t.Fatalf("空体不得用网络层字节计速: speed=%d", speed)
		}
	})

	t.Run("200 text/plain 7B 必须 err 或 speed==0", func(t *testing.T) {
		var netBytes atomic.Uint64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			netBytes.Add(4096)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "1234567")
		}))
		defer srv.Close()
		getNetBytes := func() uint64 { return netBytes.Load() }

		speed, _, err := CheckSpeed(context.Background(), newTestClient(), getNetBytes, srv.URL, 5, 0)
		if err == nil && speed != 0 {
			t.Fatalf("7 字节正文不得被网络层字节吹成高速: speed=%d", speed)
		}
	})

	t.Run("大正文仍用网络层字节计速", func(t *testing.T) {
		const payload = 256 << 10
		var netBytes atomic.Uint64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			netBytes.Add(4096 + payload)
			_, _ = w.Write(make([]byte, payload))
		}))
		defer srv.Close()
		getNetBytes := func() uint64 { return netBytes.Load() }

		speed, bytes, err := CheckSpeed(context.Background(), newTestClient(), getNetBytes, srv.URL, 5, 0)
		if err != nil || speed <= 0 || bytes <= 0 {
			t.Fatalf("大正文应正常计速: speed=%d bytes=%d err=%v", speed, bytes, err)
		}
	})
}

// ---------- 2: HTML 嗅探按标记语义而非标签枚举 ----------

func TestR4SpeedHTMLSniffSemantics(t *testing.T) {
	htmlPrefixes := []string{
		"<html><body>x</body></html>",
		"<!doctype html><html></html>",
		"<!-- redirect -->",
		"<?xml version=\"1.0\"?>",
		"<meta http-equiv=\"refresh\" content=\"0;url=http://x\">",
		"<iframe src=\"http://x\"></iframe>",
		"<script>location.href='http://x'</script>",
		"<title>Please wait</title>",
		"<head><meta charset=utf-8></head>",
		"<body>hijack</body>",
		"\xef\xbb\xbf  \n<meta http-equiv=\"refresh\">",
	}
	for _, s := range htmlPrefixes {
		if !speedBodyLooksHTML([]byte(s)) {
			t.Fatalf("应判为标记语言劫持页: %q", s)
		}
	}
	notHTML := []string{
		"",
		"hello world",
		"1234567890",
		"<3 not html",
		"<>",
		"a <html inside text",
	}
	for _, s := range notHTML {
		if speedBodyLooksHTML([]byte(s)) {
			t.Fatalf("不应判为 HTML: %q", s)
		}
	}

	t.Run("meta-first伪text/plain劫持页失败", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, `<meta http-equiv="refresh" content="0;url=http://evil.example">`)
		}))
		defer srv.Close()
		speed, _, err := CheckSpeed(context.Background(), newTestClient(), nil, srv.URL, 5, 0)
		if err == nil {
			t.Fatalf("meta-first 劫持页应失败换源: speed=%d", speed)
		}
	})
}

// ---------- 3: Netflix 封锁词归一化与多语种 ----------

func TestR4NetflixNormalizedBlockMarkers(t *testing.T) {
	page := func(body string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	cases := []struct {
		name string
		body string
		want bool
	}{
		{
			"弯撇号法语封锁+og",
			`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>Ce titre n’est pas disponible dans votre région</p></body></html>`,
			false,
		},
		{
			"葡语封锁+og",
			`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>Este título não está disponível na sua região.</p></body></html>`,
			false,
		},
		{
			"实体重音西语封锁+og",
			`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>Este t&iacute;tulo no est&aacute; disponible en tu pa&iacute;s.</p></body></html>`,
			false,
		},
		{
			"NBSP 分隔葡语封锁+og",
			`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>Este título não está disponível no seu país.</p></body></html>`,
			false,
		},
		{
			"正常Watch页",
			`<html><head><title>Watch Stranger Things | Netflix</title></head><body><h1>Stranger Things</h1></body></html>`,
			true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := page(tc.body)
			withURL(t, &netflixTitleURL, srv.URL+netflixTitlePath)
			got, err := CheckNetflix(context.Background(), newTestClient())
			if err != nil || got != tc.want {
				t.Fatalf("got=%v want=%v err=%v", got, tc.want, err)
			}
		})
	}
}

// ---------- 5: CF trace 的 ts 纪元区间与 fl 占位形态 ----------

func TestR4CFTraceTimestampAndFL(t *testing.T) {
	future2y := fmt.Sprintf("%d", time.Now().AddDate(2, 0, 0).Unix())
	future11y := fmt.Sprintf("%d", time.Now().AddDate(11, 0, 0).Unix())
	msFuture := fmt.Sprintf("%d", time.Now().AddDate(2, 0, 0).UnixMilli())
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"fl=ab ts=0 拒", "fl=ab\nip=203.0.113.9\nts=0\nloc=HK\n", false},
		{"fl=ab 拒（占位两位纯字母）", "fl=ab\nip=203.0.113.9\nts=1700000000\nloc=HK\n", false},
		{"ts=0 拒", "fl=abc\nip=203.0.113.9\nts=0\nloc=HK\n", false},
		{"ts 超前十一年拒", "fl=abc\nip=203.0.113.9\nts=" + future11y + "\nloc=HK\n", false},
		{"ts 超前两年过", "fl=abc\nip=203.0.113.9\nts=" + future2y + "\nloc=HK\n", true},
		{"毫秒 ts 归一过", "fl=abc\nip=203.0.113.9\nts=" + msFuture + "\nloc=HK\n", true},
		{"ts=NaN 拒", "fl=abc\nip=203.0.113.9\nts=NaN\nloc=HK\n", false},
		{"正常 trace 过", "fl=abc\nip=203.0.113.9\nts=1700000000\nloc=HK\n", true},
		{"FPS 形态过", "fl=484f1-FPS\nip=203.0.113.9\nts=1700000000.5\nloc=HK\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			loc, ip := FetchCFTrace(newTestClient(), context.Background(), srv.URL)
			got := loc != "" && ip != ""
			if got != tc.want {
				t.Fatalf("loc=%q ip=%q want ok=%v", loc, ip, tc.want)
			}
			if !tc.want && (loc != "" || ip != "") {
				t.Fatalf("拒绝时必须两个都为空: loc=%q ip=%q", loc, ip)
			}
		})
	}
}

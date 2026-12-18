package platform

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

type r3RoundTripFunc func(*http.Request) (*http.Response, error)

func (f r3RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func r3Response(req *http.Request, code int, body string) *http.Response {
	h := make(http.Header)
	return &http.Response{
		StatusCode: code,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     h,
		Request:    req,
	}
}

// 1: CF 回退与 gstatic 同口径：代理改写 200 空体应判 alive。
func TestR3CFEndpoint200EmptyAlive(t *testing.T) {
	var gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ok, err := checkCFEndpoint(context.Background(), newTestClient(), srv.URL+"/generate_204", 204)
	if err != nil || !ok {
		t.Fatalf("CF 200 空体应 alive: ok=%v err=%v", ok, err)
	}
	if gotMethod != http.MethodGet {
		t.Fatalf("CF 回退必须用 GET 才能读到劫持正文，实际 %q", gotMethod)
	}
	// 真实服务 200 带正文（劫持页）必须拒绝，不能靠 fake RoundTripper 掩盖。
	bodySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "<html>hijack</html>")
	}))
	defer bodySrv.Close()
	if ok, err = checkCFEndpoint(context.Background(), newTestClient(), bodySrv.URL+"/generate_204", 204); err != nil || ok {
		t.Fatalf("真实服务 200 带正文应拒绝: ok=%v err=%v", ok, err)
	}
	// CheckAliveWithFallback：gstatic 失败，CF 回退 200 空体。
	client := &http.Client{Transport: r3RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Host, "gstatic") {
			return nil, errors.New("gstatic blocked")
		}
		return r3Response(req, http.StatusOK, ""), nil
	})}
	ok, err = CheckAliveWithFallback(client, context.Background())
	if err != nil || !ok {
		t.Fatalf("gstatic 失败 + CF 200 空体应 alive: ok=%v err=%v", ok, err)
	}
	// 200 带正文（劫持页）仍拒。
	client = &http.Client{Transport: r3RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Host, "gstatic") {
			return nil, errors.New("gstatic blocked")
		}
		return r3Response(req, http.StatusOK, "hijack"), nil
	})}
	if ok, err = CheckAliveWithFallback(client, context.Background()); err == nil || ok {
		t.Fatalf("CF 200 带正文不应 alive: ok=%v err=%v", ok, err)
	}
}

// 2: YouTube 403 落 sorry/google.cn 先判 CN；429/5xx 仍优先 RetryAfter；
// consent 按路径段精确匹配，不误杀 /premium/consent-guide。
func TestR3YoutubeLandingAndConsent(t *testing.T) {
	t.Run("403 sorry 判CN", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/premium" {
				http.Redirect(w, r, "/sorry", http.StatusFound)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<html>"INNERTUBE_CONTEXT_GL":"US"</html>`)
		}))
		defer srv.Close()
		withURL(t, &youtubeURL, srv.URL+"/premium")
		got, err := CheckYoutube(context.Background(), newTestClient())
		if err != nil || got != "CN" {
			t.Fatalf("403+sorry 应 CN, got=%q err=%v", got, err)
		}
	})

	t.Run("403 google.cn 判CN", func(t *testing.T) {
		client := &http.Client{Transport: r3RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "google.cn") {
				return r3Response(req, http.StatusForbidden, ""), nil
			}
			resp := r3Response(req, http.StatusFound, "")
			resp.Header.Set("Location", "https://www.google.cn/premium")
			return resp, nil
		})}
		withURL(t, &youtubeURL, "https://www.youtube.com/premium")
		got, err := CheckYoutube(context.Background(), client)
		if err != nil || got != "CN" {
			t.Fatalf("403+google.cn 应 CN, got=%q err=%v", got, err)
		}
	})

	t.Run("429 sorry 仍优先RetryAfter", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/premium" {
				http.Redirect(w, r, "/sorry", http.StatusFound)
				return
			}
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		withURL(t, &youtubeURL, srv.URL+"/premium")
		got, err := CheckYoutube(context.Background(), newTestClient())
		if got != "" || !errors.Is(err, ErrRetryableStatus) {
			t.Fatalf("429+sorry 应可重试, got=%q err=%v", got, err)
		}
		if d := RetryAfterFromError(err); d != 2*time.Second {
			t.Fatalf("RetryAfter=%v, want 2s", d)
		}
	})

	t.Run("consent-guide 正常页不误杀", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `<html>"INNERTUBE_CONTEXT_GL":"US"</html>`)
		}))
		defer srv.Close()
		withURL(t, &youtubeURL, srv.URL+"/premium/consent-guide")
		got, err := CheckYoutube(context.Background(), newTestClient())
		if err != nil || got != "US" {
			t.Fatalf("consent-guide 正常页应 US, got=%q err=%v", got, err)
		}
	})
}

// 3: Netflix 多语种封锁、可见文本证据、单引号 og、远距离共现不误杀。
func TestR3NetflixSamples(t *testing.T) {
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
			"德语封锁+og",
			`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>Dieser Titel ist in deinem Land nicht verfügbar.</p></body></html>`,
			false,
		},
		{
			"script伪og",
			`<html><head><script>document.write('<meta property="og:title" content="Stranger Things">')</script></head><body>plain</body></html>`,
			false,
		},
		{
			"合法Watch页脚注",
			`<html><head><title>Watch Stranger Things | Netflix</title></head><body><footer>This browser does not support 4K playback.</footer><p>Downloads are not available on the Basic plan.</p></body></html>`,
			true,
		},
		{
			"单引号og",
			`<html><head><meta property='og:title' content='Stranger Things'></head></html>`,
			true,
		},
		{
			"西班牙语封锁+og",
			`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>Este título no está disponible en tu país.</p></body></html>`,
			false,
		},
		{
			"日语封锁+og",
			`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>このタイトルはお住まいの地域ではご利用いただけません。</p></body></html>`,
			false,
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

// 4: 测速预算首试全额、正文嗅探拒伪 text/plain HTML、极小 partial 不虚高。
func TestR3SpeedBudgetAndSniff(t *testing.T) {
	t.Run("5s好源首试全额完成", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(1800 * time.Millisecond)
			_, _ = w.Write(make([]byte, 256<<10))
		}))
		defer srv.Close()
		orig := testURLs
		defer func() { testURLs = orig }()
		testURLs = []string{srv.URL + "/a", srv.URL + "/b", srv.URL + "/c"}
		start := time.Now()
		speed, _, err := CheckSpeed(context.Background(), newTestClient(), nil, "random", 5, 0)
		if err != nil || speed <= 0 {
			t.Fatalf("5s 预算好源应完成: speed=%d err=%v", speed, err)
		}
		if elapsed := time.Since(start); elapsed > 4400*time.Millisecond {
			t.Fatalf("首试被均分预算掐断，耗时 %v", elapsed)
		}
	})

	t.Run("text/plain HTML失败", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, `<html><body>hijack</body></html>`)
		}))
		defer srv.Close()
		speed, _, err := CheckSpeed(context.Background(), newTestClient(), nil, srv.URL, 5, 0)
		if err == nil || speed != 0 {
			t.Fatalf("伪 text/plain HTML 应失败: speed=%d err=%v", speed, err)
		}
	})

	t.Run("Content-Type text/html直接拒绝不等待前缀", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		}))
		defer srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start := time.Now()
		_, _, err := CheckSpeed(ctx, newTestClient(), nil, srv.URL, 5, 0)
		if err == nil {
			t.Fatal("text/html 应直接失败")
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("text/html 应在 Peek 前直接拒绝，实际耗时 %v", elapsed)
		}
	})

	t.Run("完整小文件EOF通过", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(make([]byte, 8<<10))
		}))
		defer srv.Close()
		speed, bytes, err := CheckSpeed(context.Background(), newTestClient(), nil, srv.URL, 5, 0)
		if err != nil || speed <= 0 || bytes <= 0 {
			t.Fatalf("完整 8KB 小文件应放行: speed=%d bytes=%d err=%v", speed, bytes, err)
		}
	})

	t.Run("极小partial不虚高", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(4<<10))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(make([]byte, 1<<10))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
		}))
		defer srv.Close()
		speed, _, err := CheckSpeed(context.Background(), newTestClient(), nil, srv.URL, 5, 0)
		if err == nil || speed != 0 {
			t.Fatalf("1KB partial 应失败且不报速度: speed=%d err=%v", speed, err)
		}
	})

	t.Run("超时极小样本不虚高", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(make([]byte, 1<<10))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		}))
		defer srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		speed, _, err := CheckSpeed(ctx, newTestClient(), nil, srv.URL, 5, 0)
		if err == nil || speed != 0 {
			t.Fatalf("超时极小样本应失败且不报速度: speed=%d err=%v", speed, err)
		}
	})
}

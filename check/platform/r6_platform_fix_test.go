package platform

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
)

// ---------- 第六轮 1: YouTube 双段 gl 以 INNERTUBE_CONTEXT 为准 ----------

// 前段无关 INNERTUBE_CONTEXT_GL:"US" + 后段 context client gl:"CN"：
// 旧实现先跑全文正则拿到 US，region 非空后不再看 context，真 CN 被跳过。
func TestR6YoutubeContextGLBeatsFullText(t *testing.T) {
	body := `<html><script>var cfg = {"INNERTUBE_CONTEXT_GL":"US"};</script>` +
		`<script>ytcfg.set({"INNERTUBE_CONTEXT":{"client":{"gl":"CN"}}});</script></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	withURL(t, &youtubeURL, srv.URL+"/premium")
	got, err := CheckYoutube(context.Background(), newTestClient())
	if err != nil || got != "CN" {
		t.Fatalf("前段 US 全文 GL 不得压过后段 context CN: got=%q err=%v", got, err)
	}
}

// ---------- 第六轮 7: context gl 的正常值必须回填地区 ----------

// 回归：旧实现只在 gl=="CN" 与 gl=="" 两分支赋值 region，
// gl=US/HK 等正常值时 region 留空，下游 resolveYoutubeRegion / platformTagsFor
// 因空地区不产 YT 标签。前段全文 US + context CN 的优先级另见上方第六轮 1。
func TestR6YoutubeRegionFromContextGL(t *testing.T) {
	cases := []struct {
		name string
		path string
		body string
		want string
	}{
		{
			name: "context gl=US",
			path: "/premium",
			body: `<html><script>ytcfg.set({"INNERTUBE_CONTEXT":{"client":{"gl":"US"}}});</script></html>`,
			want: "US",
		},
		{
			name: "context gl=HK",
			path: "/premium",
			body: `<html><script>ytcfg.set({"INNERTUBE_CONTEXT":{"client":{"gl":"HK"}}});</script></html>`,
			want: "HK",
		},
		{
			name: "无 context 退回全文 INNERTUBE_CONTEXT_GL",
			path: "/premium",
			body: `<html><script>var cfg = {"INNERTUBE_CONTEXT_GL":"US"};</script></html>`,
			want: "US",
		},
		{
			name: "consent 页无地区结论",
			path: "/consent",
			body: `<html><script>ytcfg.set({"INNERTUBE_CONTEXT":{"client":{"gl":"US"}}});</script></html>`,
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, c.body)
			}))
			t.Cleanup(srv.Close)
			withURL(t, &youtubeURL, srv.URL+c.path)
			got, err := CheckYoutube(context.Background(), newTestClient())
			if err != nil || got != c.want {
				t.Fatalf("got=%q want=%q err=%v", got, c.want, err)
			}
		})
	}
}

// ---------- 第六轮 2: 末次 partial 不得覆盖跨源最佳 ----------

// 同一服务端按到达顺序给不同大小的 partial：首源 127KB、次源 64KB。
// 网络字节计数放大首源速度，断言末次低报不会覆盖最佳值（want >= 1000KB/s）。
func TestR6SpeedLastPartialKeepsBest(t *testing.T) {
	var reqs atomic.Int32
	var netBytes atomic.Uint64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := 64 << 10
		if reqs.Add(1) == 1 {
			n = 127 << 10
			netBytes.Add(4 << 20)
		} else {
			netBytes.Add(64 << 10)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(4*n))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, n))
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

	orig := testURLs
	defer func() { testURLs = orig }()
	testURLs = []string{srv.URL + "/a", srv.URL + "/b"}

	speed, _, err := CheckSpeed(context.Background(), newTestClient(), netBytes.Load, "random", 5, 0)
	if err != nil {
		t.Fatalf("两源 partial 应以最佳值返回: %v", err)
	}
	if speed < 1000 {
		t.Fatalf("末次低报覆盖了最佳 partial: speed=%d, want >=1000", speed)
	}
}

// ---------- 第六轮 3: Netflix 中文等封锁句 ----------

// og:title 正向证据与封锁句共存时，旧词表只覆盖 11 种语言，中文等被判解锁。
func TestR6NetflixCJKBlockMarkers(t *testing.T) {
	phrases := []string{
		"此内容在您所在地区不可用。",
		"此內容在您所在的地區無法觀看。",
		"Этот контент недоступен в вашем регионе.",
		"هذا المحتوى غير متاح في منطقتك.",
		"Nội dung này không khả dụng ở khu vực của bạn.",
	}
	for _, phrase := range phrases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `<html><head><meta property="og:title" content="Stranger Things"></head><body><p>`+phrase+`</p></body></html>`)
		}))
		withURL(t, &netflixTitleURL, srv.URL+netflixTitlePath)
		got, err := CheckNetflix(context.Background(), newTestClient())
		srv.Close()
		if err != nil {
			t.Fatalf("%q: err=%v", phrase, err)
		}
		if got {
			t.Fatalf("%q: og:title 与封锁句共存时被判解锁", phrase)
		}
	}
}

// ---------- 第六轮 5: ctx 取消后 204 预检不得再发一次 ----------

type r6CountingRoundTripper struct {
	n    int
	once func()
}

func (c *r6CountingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	c.n++
	if c.once != nil {
		c.once()
		c.once = nil
	}
	return nil, errors.New("r6 test transport error")
}

func TestR6CloudflareCancelStops204Retry(t *testing.T) {
	orig204, origAPIs := cfGenerate204URL, CfCdnApis
	defer func() { cfGenerate204URL, CfCdnApis = orig204, origAPIs }()
	cfGenerate204URL = "https://precheck.invalid/generate_204"
	CfCdnApis = nil

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 首个请求即取消 ctx：select 的 ctx.Done 分支必须退出整层预检循环。
	rt := &r6CountingRoundTripper{once: cancel}
	CheckCloudflareCtx(ctx, &http.Client{Transport: rt})

	if rt.n != 1 {
		t.Fatalf("ctx 取消后仍多发了 204 预检: 请求 %d 次, want 1", rt.n)
	}
}

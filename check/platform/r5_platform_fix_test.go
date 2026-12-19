package platform

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// ---------- 第五轮 1: 完整 EOF 的极小正文不得判成功 ----------

// 7B 完整正文 + 4096 网络字节：旧实现算出 0KB/s 并 (0,nil) 返回，
// min-speed=0 时被判成功、不换源。现在必须返回错误。
func TestR5SpeedTinyCompleteBodyFails(t *testing.T) {
	var netBytes atomic.Uint64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		netBytes.Add(4096)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "1234567")
	}))
	defer srv.Close()
	getNetBytes := func() uint64 { return netBytes.Load() }

	speed, _, err := CheckSpeed(context.Background(), newTestClient(), getNetBytes, srv.URL, 5, 0)
	if err == nil {
		t.Fatalf("7B 完整正文不得判成功: speed=%d", speed)
	}
}

// 首源 7B 判失败后应换源，次源足量时整体成功。
func TestR5SpeedTinySourceRetriesNextSource(t *testing.T) {
	tiny := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "1234567")
	}))
	defer tiny.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, 256<<10))
	}))
	defer good.Close()

	orig := testURLs
	defer func() { testURLs = orig }()
	testURLs = []string{tiny.URL, good.URL}

	speed, _, err := CheckSpeed(context.Background(), newTestClient(), nil, "random", 5, 0)
	if err != nil || speed <= 0 {
		t.Fatalf("首源 7B 应换源到足量源: speed=%d err=%v", speed, err)
	}
}

// ---------- 第五轮 3: Netflix 封锁词 NFC 归一 ----------

func TestR5NetflixNFDBlockMarker(t *testing.T) {
	page := func(body string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	// NFD 写法：a + 组合波浪号（U+0303）、i/a + 组合锐音符（U+0301）。
	nfdBlock := "Este ti\u0301tulo na\u0303o esta\u0301 disponi\u0301vel no seu pai\u0301s."
	srv := page(`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>` + nfdBlock + `</p></body></html>`)
	withURL(t, &netflixTitleURL, srv.URL+netflixTitlePath)
	got, err := CheckNetflix(context.Background(), newTestClient())
	if err != nil || got {
		t.Fatalf("NFD 葡语封锁 + og:title 应判封锁, got=%v err=%v", got, err)
	}

	watch := page(`<html><head><title>Watch Stranger Things | Netflix</title></head></html>`)
	withURL(t, &netflixTitleURL, watch.URL+netflixTitlePath)
	got, err = CheckNetflix(context.Background(), newTestClient())
	if err != nil || !got {
		t.Fatalf("正常 Watch 页应判解锁, got=%v err=%v", got, err)
	}
}

// ---------- 第五轮 7: YouTube gl 只在 INNERTUBE_CONTEXT 段内解析 ----------

func TestR5YoutubeGLAnchoredToContext(t *testing.T) {
	page := func(body string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	// 无关段里的 gl:CN 不得影响结论；INNERTUBE_CONTEXT 自身是 US。
	srv := page(`<html><script>var unrelated = {"gl":"CN"};</script>` +
		`<script>ytcfg.set({"INNERTUBE_CONTEXT":{"client":{"hl":"en","gl":"US"}}});</script></html>`)
	withURL(t, &youtubeURL, srv.URL+"/premium")
	got, err := CheckYoutube(context.Background(), newTestClient())
	if err != nil || got != "US" {
		t.Fatalf("无关 gl:CN 的 US 页应判 US, got=%q err=%v", got, err)
	}

	// 正样本：INNERTUBE_CONTEXT 自身 gl=CN 仍须判 CN，锚定不能丢掉真信号。
	srvCN := page(`<html><script>ytcfg.set({"INNERTUBE_CONTEXT":{"client":{"gl":"CN"}}});</script></html>`)
	withURL(t, &youtubeURL, srvCN.URL+"/premium")
	got, err = CheckYoutube(context.Background(), newTestClient())
	if err != nil || got != "CN" {
		t.Fatalf("INNERTUBE_CONTEXT gl=CN 应判 CN, got=%q err=%v", got, err)
	}
}

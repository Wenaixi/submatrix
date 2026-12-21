package proxies

// 2026-12-21 审查回归（proxy 侧）：预检整轮拉取必须可被请求上下文取消。
// app-web-m2 的修复把 c.Request.Context() 一路传到 http 请求与重试等待，
// 客户端断开后不再空跑。

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestProbeGroupSourcesContextCanceled 已取消的上下文不应再发起任何拉取，
// 并给出一条明确的「已取消」结果而不是静默返回。
func TestProbeGroupSourcesContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	grp := config.ResolvedGroupConfig{Name: "cancel-g", URLs: []string{"/group/x/all.yaml"}}
	results, total := ProbeGroupSourcesContext(ctx, grp)

	if total != 0 {
		t.Fatalf("取消后不应再有节点，得到 %d", total)
	}
	if len(results) != 1 {
		t.Fatalf("应有 1 条取消结果，得到 %+v", results)
	}
	if results[0].OK || results[0].FailKind != "已取消" {
		t.Fatalf("应明确标记已取消，得到 %+v", results[0])
	}
}

// TestFetchOnceContextCancel 单次请求的超时必须从调用方上下文派生：
// 取消后立即返回，而不是等满 timeoutSec。
func TestFetchOnceContextCancel(t *testing.T) {
	release := make(chan struct{})
	srv := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, fail := fetchOnceContext(ctx, srv.URL, false, 5, "ua", "")
	elapsed := time.Since(start)

	if fail == nil {
		t.Fatal("取消后请求应失败")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("取消未生效，耗时 %v（应远小于 5 秒超时）", elapsed)
	}
}

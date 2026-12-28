package platform

import (
	"context"
	"io"
	"net/http"
	"time"
)

// platformReqTimeout 是各平台探测请求的兜底超时。
//
// 它只在没有更短期限时才是实际上限：http.Client.Timeout（mediaClient 默认
// 10s，见 check/check.go）覆盖整条请求，通常先到期；组级 media-check-timeout
// 调大到 30s 以上时才会轮到它。作用只是防挂死，不替代调用方语义。
const platformReqTimeout = 30 * time.Second

// platformCtx 在父 ctx 之上派生带超时的子 ctx。
//
// 子 ctx 的有效期是父子交集：父被取消或父 deadline 先到时立刻收敛，
// 父无期限时退化为 platformReqTimeout 的兜底上限。
//
// 注意：并非所有平台探测都走这里。google.go、cloudflare.go（trace 与 204）
// 与 speed.go 直接用调用方的 ctx 构造请求，依赖调用方 ctx 与各自的 client
// 超时；需要 nil 保护与 30s 兜底的新代码请走 newPlatformRequest。
func platformCtx(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, platformReqTimeout)
}

// newPlatformRequest 构造带超时上下文的请求，调用方负责 defer cancel()。
// ctx 为父上下文（本轮检测信号），超时从父派生（见 platformCtx）。
func newPlatformRequest(ctx context.Context, method, url string, body io.Reader) (*http.Request, context.CancelFunc, error) {
	ctx, cancel := platformCtx(ctx)
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return req, cancel, nil
}

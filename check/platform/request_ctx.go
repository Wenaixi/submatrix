package platform

import (
	"context"
	"io"
	"net/http"
	"time"
)

// platformReqTimeout 是各平台探测请求的兜底超时。
//
// 与 mediaClient.Timeout（默认 10s，见 check/check.go）同量级但更宽容：
// 部分平台接口首包慢，10s 容易误杀；30s 只是防挂死，不替代调用方语义。
const platformReqTimeout = 30 * time.Second

// platformCtx 在父 ctx 之上派生带超时的子 ctx。
//
// 子 ctx 的有效期是父子交集：父被取消或父 deadline 先到时立刻收敛，
// 父无期限时退化为 platformReqTimeout 的兜底上限。各 CheckX 都经
// newPlatformRequest 走这里，不再各自从 Background 派生。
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

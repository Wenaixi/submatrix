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

// platformCtx 派生带超时的上下文。
//
// ponytail: 调用方 ctx 未贯通到各 CheckX 签名，这是刻意保留的，不假装解决。
// 真贯通需要改 check.go 一小队管的接线，届时各 CheckX 应带 ctx 参数。
func platformCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), platformReqTimeout)
}

// newPlatformRequest 构造带超时上下文的请求，调用方负责 defer cancel()。
// 由平台小队本次改动引入（P-12），替代各 CheckX 内部裸 http.NewRequest。
func newPlatformRequest(method, url string, body io.Reader) (*http.Request, context.CancelFunc, error) {
	ctx, cancel := platformCtx()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return req, cancel, nil
}

package platform

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
)

func CheckGoogle(httpClient *http.Client, ctx context.Context) (bool, error) {
	if success, err := checkGoogleEndpoint(httpClient, ctx, "https://gstatic.com/generate_204", 204); err == nil && success {
		return checkGoogleEndpoint(httpClient, ctx, "https://www.google.com/generate_204", 204)
	}
	return false, nil
}

func CheckGstatic(httpClient *http.Client, ctx context.Context) (bool, error) {
	return checkGoogleEndpoint(httpClient, ctx, "https://gstatic.com/generate_204", 204)
}

// CheckAliveWithFallback 综合测活：优先 gstatic（海外可达），失败后回退 Cloudflare
// （国内可达 cp.cloudflare.com/generate_204），避免「容器内无法访问 Google」导致全部节点误判死亡。
//
// 错误必须带出去：此前两个分支都把子检测的 err 吞成 nil，于是调用方
// check.go 里那条 slog.Debug("测活出错", "error", err) 恒为 <nil>，
// 排查「某组 0 可用」时看不到超时、连接拒绝还是证书错误。
func CheckAliveWithFallback(httpClient *http.Client, ctx context.Context) (bool, error) {
	ok1, err1 := CheckGstatic(httpClient, ctx)
	if err1 == nil && ok1 {
		return true, nil
	}
	// 回退 Cloudflare 端点（cp.cloudflare.com 国内可达）
	ok2, err2 := checkCFEndpoint(ctx, httpClient, "https://cp.cloudflare.com/generate_204", 204)
	if err2 == nil && ok2 {
		return true, nil
	}
	// 两条都失败：优先返回更具体的错误，便于定位。
	// 若两条都有错，合并成一条，避免调用方只能看到一半原因。
	switch {
	case err1 != nil && err2 != nil:
		return false, fmt.Errorf("gstatic 失败: %w；cloudflare 回退失败: %v", err1, err2)
	case err1 != nil:
		return false, err1
	case err2 != nil:
		return false, err2
	default:
		// 两条都没返回错误但都判定失败（如非 2xx）：
		// 这不是「成功」，要如实告诉调用方失败。
		return false, fmt.Errorf("gstatic 与 cloudflare 回退均未通过测活判定")
	}
}

// checkGoogleEndpoint 检查 generate_204 端点，2xx 且响应体为空视为成功。
//
// 为什么允许 2xx 而不严格要求 204：generate_204 本该返回 204，但有相当一部分
// 代理会把 204 改写成 200 或其它 2xx，严格判定会让这些实际可用的节点被误杀。
// 测活的目标是「这个节点能不能通」，不是「服务端行为是否规范」。
//
// 为什么还要检查响应体：单纯的 2xx 宽容挡不住「机场流量耗尽提示页」「运营商
// 劫持页」「代理自身错误页」——这些页面通常也是 200，且带正文。
// 若只认状态码，这类节点会被判 alive，在 check-speed: false 的配置下
// （alive 即计入可用、直接进产物，见 check.go:898-902）会一路进 all.yaml。
// generate_204 的正常响应恒为空体，因此「2xx 且空体」是区分「改写」与「劫持」
// 的最低成本信号：不看 ContentLength（劫持页多用 chunked、无长度头，旧实现
// 对 ContentLength==-1 放行，等于对劫持页无条件放行），改为限量实际读体前 1KB，
// 字节数为 0 才判空体成功。权衡：只读 1KB，劫持页若先回空窗再灌正文仍能漏过，
// 但读满再判既费流量又把真空体拖成超时；其余 2xx 改写场景不受影响。
func checkGoogleEndpoint(httpClient *http.Client, ctx context.Context, url string, statusCode int) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false, err
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.5")

	resp, err := httpClient.Do(req)
	if err != nil {
		slog.Debug(err.Error())
		return false, err
	}
	defer resp.Body.Close()

	_ = statusCode
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, nil
	}
	// 限量实际读体：只读前 1KB 判空，不看 ContentLength。
	// chunked 劫持页 ContentLength==-1，读前字节即露馅；真空体读到 0 字节才放行。
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if readErr != nil && len(body) == 0 {
		// 读体本身出错且一字节未读：不冒充空体成功，带错出去由上层合并判定。
		return false, readErr
	}
	if len(body) > 0 {
		slog.Debug("测活响应带正文，疑似劫持页或提示页", "url", url, "length", len(body))
		return false, nil
	}
	return true, nil
}

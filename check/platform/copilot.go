package platform

import (
	"context"
	"net/http"
	"strings"
)

// copilotHomeURL 与 copilotAPIURL 用变量便于 httptest 替换端点。
var (
	copilotHomeURL = "https://copilot.microsoft.com/"
	copilotAPIURL  = "https://copilot.microsoft.com/c/api/user"
)

// CheckCopilot 检测 Microsoft Copilot 可用性
//
// 分两步：
//  1. 访问主页，检查是否重定向到国内版（cn.bing / blocked / sorry）或确定性拒绝
//  2. 主页可达时再请求 /c/api/user：200/401 = 可用，403 = API 拒绝，其他 = 部分可达
//
// 签名保持不变（check.go 接线在另一小队）。429/5xx 回错误交重试，
// 确定性 4xx 回确定性结论不重试。
func CheckCopilot(ctx context.Context, httpClient *http.Client) (homeOK, apiOK bool, err error) {
	const ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

	// 探测主页（超时从父 ctx 派生，见 request_ctx.go）
	req, cancel, err := newPlatformRequest(ctx, "GET", copilotHomeURL, nil)
	if err != nil {
		return false, false, err
	}
	defer cancel()
	req.Header.Set("User-Agent", ua)

	resp, err := httpClient.Do(req)
	if err != nil {
		return false, false, err // 网络层错误，可重试
	}

	finalURL := strings.ToLower(resp.Request.URL.String())
	statusCode := resp.StatusCode

	// 触发 RST_STREAM 阻断下载，同时保持 TCP/TLS 连接活跃
	resp.Body.Close()

	if retryableStatus(statusCode) {
		return false, false, retryableStatusErrorWithRetryAfter("copilot home", statusCode, resp.Header)
	}
	if statusCode >= 400 ||
		strings.Contains(finalURL, "cn.bing") ||
		strings.Contains(finalURL, "blocked") ||
		strings.Contains(finalURL, "sorry") {
		return false, false, nil
	}

	// 探测 API
	apiReq, apiCancel, err := newPlatformRequest(ctx, "GET", copilotAPIURL, nil)
	if err != nil {
		return true, false, err
	}
	defer apiCancel()
	apiReq.Header.Set("User-Agent", ua)

	apiResp, err := httpClient.Do(apiReq)
	if err != nil {
		return true, false, err // 主页已确认可达，API 网络错误可重试
	}
	defer apiResp.Body.Close()

	switch {
	case apiResp.StatusCode == http.StatusOK || apiResp.StatusCode == http.StatusUnauthorized:
		return true, true, nil
	case retryableStatus(apiResp.StatusCode):
		return true, false, retryableStatusErrorWithRetryAfter("copilot api", apiResp.StatusCode, apiResp.Header)
	default:
		return true, false, nil // 403 等明确语义，不重试
	}
}

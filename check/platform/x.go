package platform

import (
	"fmt"
	"net/http"
)

// xProbeURL 用 guest token 接口探测 X（Twitter）是否可用。
//
// 为什么不探测主页：主页对多数地区都返回 200，地区封锁体现为 /i/flow/login
// 之类的拦截页，靠 URL 特征判断容易随前端改版失效；guest/activate.json 是
// 被封锁地区会直接拒绝的接口，状态码本身就能给结论。
var xProbeURL = "https://api.x.com/1.1/guest/activate.json"

// CheckX 检测 X（Twitter）是否可访问。
//
// 返回 (true, nil) 表示可用；(false, nil) 是不可重试的确定性结论；
// (false, err) 表示网络或上游暂时性故障，交给调用方的 withRetry。
//
// 消费侧 checkOnePlatform 已调用本函数（P-1 修复后）。
func CheckX(httpClient *http.Client) (bool, error) {
	req, cancel, err := newPlatformRequest("GET", xProbeURL, nil)
	if err != nil {
		return false, err
	}
	defer cancel()
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, nil
	}
	if retryableStatus(resp.StatusCode) {
		return false, fmt.Errorf("x guest token: http status %d", resp.StatusCode)
	}
	// 403/403 之外的 4xx：明确拒绝，不重试
	return false, nil
}

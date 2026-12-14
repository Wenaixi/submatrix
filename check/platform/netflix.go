package platform

import (
	"io"
	"net/http"
	"strings"
)

// netflixTitleURL 用一个具体片名页做解锁探测：Netflix 的地区封锁页同样是 200，
// 状态码本身不能作为解锁依据，见 CheckNetflix。
var netflixTitleURL = "https://www.netflix.com/title/81280792"

const (
	// netflixTitlePath 片名页的路径特征：被踢回首页或登录页时，最终 URL 不再包含它。
	netflixTitlePath = "/title/81280792"
	// netflixBodyLimit 提示页特征都在页首，64KB 足够。
	netflixBodyLimit = 64 * 1024
)

// netflixGeoBlockMarkers 地区封锁提示页的正文特征（统一按小写比较）。
var netflixGeoBlockMarkers = []string{
	"not available in your region",
	"not available in your country",
}

// CheckNetflix 检测 Netflix 是否解锁。
//
// 旧实现只判 status==200，而地区封锁会跟随重定向落到一个正常返回 200 的
// 提示页或首页，于是「被封锁」被报成「已解锁」。这里补两条判据：最终落地
// URL 仍是片名页，且正文不含地区封锁提示。
func CheckNetflix(httpClient *http.Client) (bool, error) {
	req, cancel, err := newPlatformRequest("GET", netflixTitleURL, nil)
	if err != nil {
		return false, err
	}
	defer cancel()
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36")
	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false, nil
	}

	// 被重定向到首页或登录页 = 该地区看不到这个片名页。
	if resp.Request != nil && resp.Request.URL != nil &&
		!strings.Contains(resp.Request.URL.Path, netflixTitlePath) {
		return false, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, netflixBodyLimit))
	if err != nil && err != io.EOF {
		return false, err
	}
	lower := strings.ToLower(string(body))
	for _, marker := range netflixGeoBlockMarkers {
		if strings.Contains(lower, marker) {
			return false, nil
		}
	}
	return true, nil
}

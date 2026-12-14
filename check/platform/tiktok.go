package platform

import (
	"io"
	"net/http"
	"regexp"
)

func CheckTikTok(httpClient *http.Client) (string, error) {
	req, cancel, err := newPlatformRequest("GET", "https://www.tiktok.com/", nil)
	if err != nil {
		return "", err
	}
	defer cancel()
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", nil
	}

	limitReader := io.LimitReader(resp.Body, 128*1024)

	body, err := io.ReadAll(limitReader)
	if err != nil && err != io.EOF {
		return "", err
	}

	// 使用正则匹配 "region":"XX"
	return parseTikTokRegion(body), nil
}

// reTikTokRegion 提取 "region":"XX"。
//
// 提到包级只编译一次：旧实现每次 CheckTikTok 都 MustCompile，逐节点重复编译
// 同一串正则；命名与 reYoutubeGL / rePoliciesCountry 对齐。
var reTikTokRegion = regexp.MustCompile(`"region"\s*:\s*"([A-Z]{2})"`)

func parseTikTokRegion(body []byte) string {
	if m := reTikTokRegion.FindSubmatch(body); len(m) >= 2 {
		return string(m[1])
	}
	return ""
}

package platform

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

var (
	// 包级变量而非字面量：httptest 需要替换端点才能覆盖状态码分支，
	// 否则这些分支只能靠真实外网撞运气验证。
	openaiCookiesURL = "https://api.openai.com/compliance/cookie_requirements"
	openaiClientURL  = "https://ios.chat.openai.com"
)

// retryableStatus 判断状态码是否值得交给 withRetry 重试。
//
// 5xx 与 429 是「服务端暂时不可用」，重试有意义；4xx（含 403/451）是
// 确定性结论，重试只会对同一堵墙多打几次请求。
func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code >= 500
}

// CheckOpenAI 检测OpenAI可用性
//
// 1.如果全部通过，ChatGPT客户端可正常使用，res.Openai = true，tag为"GPT⁺"
//
// 2.如果只通过cookies检测 或 client检测，res.OpenaiWeb = true，tag为"GPT"
//
// 经在Windows和ios客户端测试，如果仅通过一项检测，客户端很大概率不能使用，但web端很大概率可以使用。所以如果全部通过添加了一个角标"⁺",保留仅通过一项检测的tag为"GPT",web端用户几乎不需要发现标签变化。
func CheckOpenAI(httpClient *http.Client) (cookiesOK, clientOK bool, err error) {
	cookiesOK, cookiesErr := CheckCookies(httpClient)
	clientOK, clientErr := CheckClient(httpClient)
	// 优先返回可重试的错误，让 withRetry 决定是否重试整体
	if cookiesErr != nil {
		return cookiesOK, clientOK, cookiesErr
	}
	return cookiesOK, clientOK, clientErr
}

// CheckCookies 通过检查cookies判断网络访问
func CheckCookies(httpClient *http.Client) (bool, error) {
	req, cancel, err := newPlatformRequest("GET", openaiCookiesURL, nil)
	if err != nil {
		return false, err
	}
	defer cancel()
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")

	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err // 网络错误透传，由 isRetryable 判断
	}
	defer resp.Body.Close()

	// 状态码闸。
	//
	// 只判正文时，任何 200 页面（Cloudflare 挑战页、上游 502/503、429 限流页）
	// 正文都不含地区关键词，会被判成「地区受支持」；与 CheckClient 的同类误判
	// 叠加后 clientOK && cookiesOK 同时成立，check.go 直接给 Openai=true 打 GPT⁺。
	//
	// 为什么 403/451 不单独走正文解析：这两个状态只能给出否定结论。把它们当
	// 可重试错误，会让 withRetry 把「明确的地区不支持」反复重试；按正文解析，
	// 又会让「403 + 空 JSON」被判成支持。因此统一按「不支持、不重试」返回。
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if retryableStatus(resp.StatusCode) {
			return false, fmt.Errorf("openai cookies: http status %d", resp.StatusCode)
		}
		// 读空响应体，让连接可复用
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4*1024))
		return false, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return false, err
	}

	// 服务器明确返回 unsupported_countries：有结论，不是错误。
	// 必须按键名解析 JSON，不能做子串匹配（见 cookieRequirementsSupported）。
	return cookieRequirementsSupported(body), nil
}

// CheckClient 通过模拟客户端访问检查app可用性
func CheckClient(httpClient *http.Client) (bool, error) {
	// https://ios.chat.openai.com/public-api/mobile/server_status/v1
	req, cancel, err := newPlatformRequest("GET", openaiClientURL, nil)
	if err != nil {
		return false, err
	}
	defer cancel()

	// 设置 移动设备 请求头
	req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 16_6_0 like Mac OS X) AppleWebKit/537.36 (KHTML, like Gecko) Mobile/16G29 ChatGPT/3.0")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "com.openai.chatgpt")
	req.Header.Set("Referer", "https://chat.openai.com/")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Origin", "https://chat.openai.com")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("sec-ch-ua-mobile", "?1")

	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	// 状态码闸：同 CheckCookies。4xx/5xx 页面（挑战页、上游错误页、限流页）
	// 正文里没有 unsupported_country/vpn，只看正文会把它们判成「客户端可用」。
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if retryableStatus(resp.StatusCode) {
			return false, fmt.Errorf("openai client: http status %d", resp.StatusCode)
		}
		return false, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return false, err
	}

	// 检查是否包含 "unsupported_country" 和 "vpn 关键词
	lower := strings.ToLower(string(body))
	return !strings.Contains(lower, "unsupported_country") && !strings.Contains(lower, "vpn"), nil
}

// cookieRequirementsSupported 判定 cookie_requirements 的响应体是否表示「该地区受支持」。
//
// 旧实现用 strings.Contains(body, "unsupported_country")，而这个关键词正好是
// 键名 unsupported_countries 的前缀子串：字段一出现在 JSON 里（哪怕是空对象），
// 就会被判成「不支持」；反过来，200 的挑战页/限流页正文里没有该词，又被判成支持。
// 两种错都直接进入产物（GPT⁺/GPT 标签），所以改成按键名解析。
func cookieRequirementsSupported(body []byte) bool {
	var payload struct {
		UnsupportedCountries map[string]json.RawMessage `json:"unsupported_countries"`
		UnsupportedCountry   json.RawMessage            `json:"unsupported_country"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		// 不是 JSON：挑战页、错误页、代理劫持页。没有「支持」的证据，按不支持处理。
		return false
	}
	if len(payload.UnsupportedCountries) > 0 {
		return false
	}
	return !jsonRawTruthy(payload.UnsupportedCountry)
}

// jsonRawTruthy 判断一个 RawMessage 是否表达了「有内容」。
// 键不存在时是 nil，显式写成 null/""/{}/[]/false 同样视为没有内容。
func jsonRawTruthy(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", `""`, "{}", "[]", "false":
		return false
	default:
		return true
	}
}

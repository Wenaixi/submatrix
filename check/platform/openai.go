package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrRetryableStatus 哨兵：429/5xx 表示上游暂时不可用，值得 withRetry 重试。
// isRetryable 认此哨兵；403 等确定性 4xx 不裹此哨兵，仍 (false, nil)。
var ErrRetryableStatus = errors.New("platform: retryable http status")

// RetryableStatusError 是 ErrRetryableStatus 哨兵的 typed 实现：携带上游
// Retry-After 给出的等待时长，供总控集成阶段在 withRetry 里取
// max(退避, RetryAfter)（封顶 60s、受 ctx 约束）。
type RetryableStatusError struct {
	StatusCode int
	RetryAfter time.Duration
	Source     string
}

func (e *RetryableStatusError) Error() string {
	if e.Source != "" {
		return fmt.Sprintf("%s: %s http status %d", ErrRetryableStatus.Error(), e.Source, e.StatusCode)
	}
	return fmt.Sprintf("%s: http status %d", ErrRetryableStatus.Error(), e.StatusCode)
}

// Unwrap 让 errors.Is(err, ErrRetryableStatus) 继续成立。
func (e *RetryableStatusError) Unwrap() error { return ErrRetryableStatus }

// RetryAfterFromError 从（可能被 fmt.Errorf %w 包装的）错误链中取出
// Retry-After 时长；没有则返回 0。
func RetryAfterFromError(err error) time.Duration {
	var re *RetryableStatusError
	if errors.As(err, &re) {
		return re.RetryAfter
	}
	return 0
}

// reRetryAfterNumber 只允许纯十进制的秒数（整数或小数）。
// 拒绝 1e3 / inf / NaN / 负号等 ParseFloat 会宽松接受的写法。
var reRetryAfterNumber = regexp.MustCompile(`^\d+(\.\d+)?$`)

// retryAfterMax 等待时长上限：避免上游返回巨大值把重试拖死。
const retryAfterMax = 60 * time.Second

// parseRetryAfter 解析 Retry-After 头：十进制整数/小数秒，或 HTTP-date（相对 now 计）。
// 非法、过期、负值一律返回 0；任何合法结果封顶 60s。
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if reRetryAfterNumber.MatchString(v) {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			// 合法十进制但数值超出 float64 范围（ErrRange，f=+Inf）
			// 按超大值处理封顶 60s，不能因溢出归 0。
			if math.IsInf(f, 1) {
				return retryAfterMax
			}
			return 0
		}
		if f < 0 || math.IsNaN(f) {
			return 0
		}
		if math.IsInf(f, 1) || f >= retryAfterMax.Seconds() {
			return retryAfterMax
		}
		return time.Duration(f * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			if d > retryAfterMax {
				return retryAfterMax
			}
			return d
		}
	}
	return 0
}

// retryableStatusError 构造带哨兵的错误，保留状态码文本便于排查。
func retryableStatusError(source string, code int) error {
	return &RetryableStatusError{StatusCode: code, Source: source}
}

// retryableStatusErrorWithRetryAfter 是带响应头的构造：从 Retry-After 头
// 解析等待时长并携入 typed error（解析时刻用响应到达时刻近似）。
func retryableStatusErrorWithRetryAfter(source string, code int, h http.Header) error {
	return &RetryableStatusError{
		StatusCode: code,
		Source:     source,
		RetryAfter: parseRetryAfter(h.Get("Retry-After"), time.Now()),
	}
}

var (
	// 包级变量而非字面量：httptest 需要替换端点才能覆盖状态码分支，
	// 否则这些分支只能靠真实外网撞运气验证。
	openaiCookiesURL = "https://api.openai.com/compliance/cookie_requirements"
	openaiClientURL  = "https://ios.chat.openai.com/public-api/mobile/server_status/v1"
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
// 2.如果只通过cookies检测或 client检测，res.OpenaiWeb = true，tag为"GPT"
//
// 经在Windows和ios客户端测试，如果仅通过一项检测，客户端很大概率不能使用，但web端很大概率可以使用。所以如果全部通过添加了一个角标"⁺",保留仅通过一项检测的tag为"GPT",web端用户几乎不需要发现标签变化。
func CheckOpenAI(ctx context.Context, httpClient *http.Client) (cookiesOK, clientOK bool, err error) {
	cookiesOK, cookiesErr := CheckCookies(ctx, httpClient)
	clientOK, clientErr := CheckClient(ctx, httpClient)
	// 错误优先级：cookies 的错误优先返回（两侧请求打不同主机，cookies 是主判据）。
	// 注意 withRetry 只重试这里返回的错误：cookiesErr 不可重试而 clientErr 是
	// 429/5xx 哨兵时，本轮会放弃重试。这是已知取舍，不是「优先返回可重试错误」。
	if cookiesErr != nil {
		return cookiesOK, clientOK, cookiesErr
	}
	return cookiesOK, clientOK, clientErr
}

// CheckCookies 通过检查cookies判断网络访问
func CheckCookies(ctx context.Context, httpClient *http.Client) (bool, error) {
	req, cancel, err := newPlatformRequest(ctx, "GET", openaiCookiesURL, nil)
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
			return false, retryableStatusErrorWithRetryAfter("openai cookies", resp.StatusCode, resp.Header)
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
func CheckClient(ctx context.Context, httpClient *http.Client) (bool, error) {
	// https://ios.chat.openai.com/public-api/mobile/server_status/v1
	req, cancel, err := newPlatformRequest(ctx, "GET", openaiClientURL, nil)
	if err != nil {
		return false, err
	}
	defer cancel()

	// 设置移动设备请求头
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
			return false, retryableStatusErrorWithRetryAfter("openai client", resp.StatusCode, resp.Header)
		}
		return false, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return false, err
	}

	// 结构化判据，与 cookies 侧同口径 fail-closed：要求正向证据，
	// 不再用「unsupported_country / vpn」子串黑名单——挑战页/错误页
	// 正文不含这两个词会被判成可用（与状态码闸是同一缺陷的正反面）。
	return clientServerStatusSupported(body), nil
}

// clientServerStatusSupported 判定 server_status 响应体是否表示
// 「该地区受支持且客户端可用」。
//
// 判据：解析为 JSON 后必须拿到明确的成功信号才判 true：
//   - 出现 unsupported_country / unsupported_countries / blocked /
//     region_blocked 等阻断键，且其值非空即判 false；
//   - status 为 "ok"/"available"/"success" 时判 true；
//   - 无 status 但显式 supported=true / available=true 时判 true；
//   - 无法解析为 JSON、缺正向字段一律 fail-closed 判 false。
//
// 与 cookies 侧 cookieRequirementsSupported 同一意图：两者都要求
// 「响应自己给出支持证据」，而不是「没看见否定词就当支持」。
func clientServerStatusSupported(body []byte) bool {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	// 阻断键：存在且非空即不支持。按键名解析，不做子串匹配，
	// 避免字段名（如 unsupported_countries）被关键词误伤。
	for _, key := range []string{"unsupported_country", "unsupported_countries", "blocked", "region_blocked"} {
		if raw, ok := payload[key]; ok && jsonRawTruthy(raw) {
			return false
		}
	}
	// 正向证据：status 字段表明服务正常。字段值大小写不敏感。
	if rawStatus, ok := payload["status"]; ok {
		var status string
		if err := json.Unmarshal(rawStatus, &status); err == nil {
			switch strings.ToLower(strings.TrimSpace(status)) {
			case "ok", "available", "success", "normal":
				return true
			}
		}
	}
	// 兼容旧形态：无 status 但显式声明了支持（supported=true / available=true）。
	for _, key := range []string{"supported", "available"} {
		if raw, ok := payload[key]; ok {
			var b bool
			if err := json.Unmarshal(raw, &b); err == nil && b {
				return true
			}
		}
	}
	return false
}

// cookieRequirementsSupported 判定 cookie_requirements 的响应体是否表示「该地区受支持」。
// 真实响应只有 cookie_consent_required（bool）：false → 受支持；缺键/非 bool → fail-closed。
func cookieRequirementsSupported(body []byte) bool {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		// 不是 JSON：挑战页、错误页、代理劫持页。没有「支持」的证据，按不支持处理。
		return false
	}
	raw, ok := payload["cookie_consent_required"]
	if !ok {
		return false
	}
	var required bool
	if err := json.Unmarshal(raw, &required); err != nil {
		return false
	}
	return !required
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

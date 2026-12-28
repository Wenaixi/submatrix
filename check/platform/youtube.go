package platform

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// reYoutubeGL 提取 INNERTUBE_CONTEXT_GL 国家码（大写 ISO 3166-1 alpha-2）
var reYoutubeGL = regexp.MustCompile(`"INNERTUBE_CONTEXT_GL"\s*:\s*"([A-Z]{2})"`)

// innertubeGL 从 INNERTUBE_CONTEXT 段解析 client.gl。
//
// 旧实现在整篇正文里裸匹配 `"gl":"CN"`：页脚、推荐数据、实验配置等
// 无关 JSON 同样可能带 gl 字段，与地区结论无关，会把 US 节点误判成 CN。
// 这里先定位 INNERTUBE_CONTEXT 键，再从紧随的 `{` 起交给 json.Decoder
// 只解一个 JSON 值（Decoder 读完该对象即停，不会吞掉后面的无关段）；
// 任何一步失败都返回空串，不猜。
func innertubeGL(body string) string {
	const key = `"INNERTUBE_CONTEXT"`
	i := strings.Index(body, key)
	if i < 0 {
		return ""
	}
	rest := body[i+len(key):]
	j := strings.Index(rest, "{")
	if j < 0 {
		return ""
	}
	var ctx struct {
		Client struct {
			GL string `json:"gl"`
		} `json:"client"`
	}
	if err := json.NewDecoder(strings.NewReader(rest[j:])).Decode(&ctx); err != nil {
		return ""
	}
	return ctx.Client.GL
}

// youtubeURL 与 youtubeBodyLimit 抽成变量/常量，便于 httptest 覆盖状态码分支。
var youtubeURL = "https://www.youtube.com/premium"

// youtubeBodyLimit 读取上限。INNERTUBE_CONTEXT_GL 声明在页面前 256KB 内，
// 旧实现在注释写 256KB、实际只读 128KB，两者不一致；以注释描述的真实布局为准。
const youtubeBodyLimit = 256 * 1024

// youtubeAllowedHosts 最终落地 host 的允许集（YouTube/Google 正常落地域）。
// 注：google.cn/www.google.cn 在此仅作「入口拦截顺序」的记录——CheckYoutube
// 先用 strings.Contains(host,"google.cn") 判 CN 并 return，该两项永不抵达
// 下面的允许集判断（不可达），保留是为了让「允许集从不放行 google.cn」
// 在数据面亦成立（纵深：将来若有人删上方拦截，允许集仍不含 CN 域）。
var youtubeAllowedHosts = map[string]bool{
	"youtube.com": true, "www.youtube.com": true, "m.youtube.com": true,
	"music.youtube.com": true, "google.com": true, "www.google.com": true,
}

func youtubeAllowedHost(host string) bool { return youtubeAllowedHosts[host] }

// isGoogleCNHost 落地 host 是否为 google.cn 系（www.google.cn、google.cn 子域）。
func isGoogleCNHost(host string) bool {
	host = strings.ToLower(host)
	return host == "google.cn" || strings.HasSuffix(host, ".google.cn")
}

// isTestServerHost 放行 httptest 回环地址（127.0.0.1/::1/localhost），
// 与既有测试用 newTestClient 打 httptest 的约定一致；生产端点为公网 https，
// host 恒不在此名单内。
func isTestServerHost(host string) bool {
	switch host {
	case "127.0.0.1", "::1", "localhost":
		return true
	}
	return false
}

// youtubePathHasSegment 判断路径中是否存在精确匹配的段（不含 Query）；
// 例如 /consent 命中，/premium/consent-guide 不命中。
func youtubePathHasSegment(path, want string) bool {
	for _, seg := range strings.Split(strings.Trim(path, "/"), "/") {
		if seg == want {
			return true
		}
	}
	return false
}

// CheckYoutube 检测 YouTube 可访问性及所在地区
//
// 返回值：
//   - ISO 3166-1 alpha-2 国家码（如 "US"、"HK"）→ 可访问，Premium 可用
//   - 国家码 + "⁻"（如 "US⁻"；地区码解析不出时为 "⁻"）→ 可访问但 Premium
//     明确不支持该地区；调用方用 strings.HasSuffix(s, "⁻") 解析
//   - "CN" → YouTube 不可用。两种来源：真实 CN 出口，或 /sorry、
//     unsupported_browser 风控落地页（后者与出口国家无关）
//   - ""   → 不可达或无法解析地区
func CheckYoutube(ctx context.Context, httpClient *http.Client) (string, error) {
	// 创建请求（超时从父 ctx 派生，见 request_ctx.go）
	req, cancel, err := newPlatformRequest(ctx, "GET", youtubeURL, nil)
	if err != nil {
		return "", err
	}
	defer cancel()

	// 模拟真实浏览器，避免触发简化页面逻辑
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "none")

	// 发送请求
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	// 默认跟随重定向时，301/302 状态码在 Do 返回前已被消化。
	// 顺序约定：
	// 1. 429/5xx 先回可重试哨兵（携带 Retry-After），即使落地 consent/CN；
	// 2. 其余状态先校验落地 URL：google.cn / sorry / unsupported_browser 判 CN，
	//    403 等错误页落 CN 也不得因状态码提前返回而丢掉 CN；
	// 3. 非 2xx 再按无结论返回（403 等确定性 4xx）；
	// 4. 200 落地 consent 段（精确路径段，不含 Query）返回无结论。
	if retryableStatus(resp.StatusCode) {
		return "", retryableStatusErrorWithRetryAfter("youtube", resp.StatusCode, resp.Header)
	}
	if resp.Request != nil && resp.Request.URL != nil {
		fu := resp.Request.URL
		host := strings.ToLower(fu.Hostname())
		path := strings.ToLower(fu.Path)
		if isGoogleCNHost(host) || strings.Contains(path, "/sorry") || strings.Contains(path, "unsupported_browser") {
			return "CN", nil
		}
		if resp.StatusCode >= 400 {
			return "", nil
		}
		// /consent（GDPR 同意页，落在允许 host 上）不是地区结论：正文 GL 来自
		// 同意页而非 YouTube 播放页，取之即假地区。返回无结论（""），不判 CN。
		// 按路径段精确匹配，避免 /premium/consent-guide 等正常页被误杀。
		if youtubePathHasSegment(path, "consent") {
			return "", nil
		}
		if !youtubeAllowedHost(host) && !isTestServerHost(host) {
			return "", nil
		}
	} else if resp.StatusCode >= 400 {
		return "", nil
	}

	// INNERTUBE_CONTEXT_GL 在页面前 256KB 内，超出无需读取
	body, err := io.ReadAll(io.LimitReader(resp.Body, youtubeBodyLimit))
	if err != nil && err != io.EOF {
		return "", err
	}

	// 统一转换一次，避免重复 string(body)
	bodyStr := string(body)

	// 提取地区码：INNERTUBE_CONTEXT 段内的结构化 gl 是真值，优先于全文正则。
	// 旧实现先跑全文正则：正文前段出现无关的 INNERTUBE_CONTEXT_GL:"US" 时
	// region 已非空，后段 context 里的真 CN 被整段跳过。
	gl := innertubeGL(bodyStr)
	if strings.EqualFold(gl, "CN") {
		return "CN", nil
	}
	region := gl
	if region == "" {
		// 无 context 段时才退回全文正则（结构缺失的页面只能靠它）。
		if m := reYoutubeGL.FindStringSubmatch(bodyStr); len(m) > 1 {
			region = m[1]
		}
	}

	// Premium 不支持：保留地区码，附加 ⁻ 后缀供调用方识别
	if strings.Contains(bodyStr, "Premium is not available in your country") {
		return region + "⁻", nil // region 为空时返回 "⁻"，调用方统一处理
	}

	return region, nil
}

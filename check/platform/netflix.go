package platform

import (
	"context"
	"io"
	"net/http"
	"regexp"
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

// netflixGeoBlockMarkers 地区封锁句（只查可见文本，见 stripNetflixScriptStyle）。
// "does not support" 裸词不单独列：须与 not available 类组合成具体短语才误杀。
var netflixGeoBlockMarkers = []string{
	"not available in your region",
	"not available in your country",
	"does not support this title",
	"isn't available",
	"unavailable in this country",
	"unavailable in your country",
	"not available in this country",
	"isn't available in this country",
	"isn't available in your country",
	// 法语封锁句
	"n'est pas disponible dans votre pays",
	"n'est pas disponible dans votre région",
	"n'est pas disponible dans ce pays",
	"indisponible dans votre pays",
	"indisponible dans ce pays",
	"pas disponible dans votre pays",
}

// reNetflixOgTitle 片名页正向证据：og:title meta。
// content 在双引号属性里取到正常结束引号，含撇（Ocean's）不截断：
// 用 [^"]+ 而非 [^"']+。
var reNetflixOgTitle = regexp.MustCompile(`(?i)<meta[^>]*property=["']og:title["'][^>]*content="[^"]+"|<meta[^>]*content="[^"]+"[^>]*property=["']og:title["']`)

var (
	reNetflixScript = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	reNetflixStyle  = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style\s*>`)
)

// netflixVisibleTextLower 剥 script/style 后小写，仅可见文本参与封锁词匹配——
// 脚本里的 "is not available" 提示字符串不得误杀合法 og 页；
// 合法页脚注的 "is not available" 也不在词表（见 markers），只认完整封锁短语。
func netflixVisibleTextLower(body []byte) string {
	s := reNetflixScript.ReplaceAllString(string(body), " ")
	s = reNetflixStyle.ReplaceAllString(s, " ")
	return strings.ToLower(s)
}

// reNetflixTitleTag 片名页 <title>Watch ...</title> 形态亦作正向证据。
var reNetflixTitleTag = regexp.MustCompile(`(?i)<title[^>]*>\s*Watch\s+[^<]+</title>`)

// netflixTitleID 从探测 URL 的 /title/<id> 段提取片名 ID（语言前缀如 /gb-en/title/123 亦可）。
func netflixTitleID(rawURL string) string {
	seg := rawURL
	if i := strings.Index(seg, "/title/"); i >= 0 {
		seg = seg[i+len("/title/"):]
	} else {
		return ""
	}
	end := len(seg)
	for i, r := range seg {
		if r < '0' || r > '9' {
			end = i
			break
		}
	}
	return seg[:end]
}

// netflixPathHasExactTitleID 判定落地路径是否精确命中期望片名 ID：
// 按 "/" 切段后找 "title" 段，下一段须与 ID 逐字相等（允许语言前缀，
// ID 后缀变体如 812807923 不算命中）。
func netflixPathHasExactTitleID(path, id string) bool {
	if id == "" {
		return false
	}
	parts := strings.Split(path, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "title" && parts[i+1] == id {
			return true
		}
		// 末段可能带 query 已被 URL.Path 剥离，此处按整段精确比较即可。
	}
	return false
}

// CheckNetflix 检测 Netflix 是否解锁。
//
// 旧实现只判 status==200，而地区封锁会跟随重定向落到一个正常返回 200 的
// 提示页或首页，于是「被封锁」被报成「已解锁」。这里补三条判据：最终落地
// URL 精确命中片名 ID（允许语言前缀）、正文不含地区封锁提示、且必须命中
// 片名页正向结构证据（og:title 非空或 <title>Watch ...</title>）；
// <h1> 单独不构成证据（首页/提示页亦有 h1），无正向证据一律 fail-closed。
func CheckNetflix(ctx context.Context, httpClient *http.Client) (bool, error) {
	req, cancel, err := newPlatformRequest(ctx, "GET", netflixTitleURL, nil)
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

	// 任务 5 口径：仅 429/5xx 回可重试哨兵，403 等确定性状态仍 (false, nil)。
	if resp.StatusCode != http.StatusOK {
		if retryableStatus(resp.StatusCode) {
			return false, retryableStatusErrorWithRetryAfter("netflix", resp.StatusCode, resp.Header)
		}
		return false, nil
	}

	// 被重定向到首页或登录页 = 该地区看不到这个片名页。
	// 路径须精确命中期望片名 ID（允许语言前缀如 /gb-en/title/<id>），
	// 子串包含会让 ID 后缀变体（812807923）蒙混过关。期望 ID 取常量而非
	// 从当前 netflixTitleURL 提取——测试替换 URL 时后者会被改成变体自身。
	if resp.Request != nil && resp.Request.URL != nil {
		if !netflixPathHasExactTitleID(resp.Request.URL.Path, "81280792") {
			return false, nil
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, netflixBodyLimit))
	if err != nil && err != io.EOF {
		return false, err
	}
	// 空正文无任何正向证据，不判解锁（与 OpenAI 侧「要求正向证据」口径对齐）。
	if len(strings.TrimSpace(string(body))) == 0 {
		return false, nil
	}
	lower := netflixVisibleTextLower(body)
	for _, marker := range netflixGeoBlockMarkers {
		if strings.Contains(lower, marker) {
			return false, nil
		}
	}
	// "does not support" 裸词：须与 not available 类同现才算封锁，
	// 避免合法页脚注/兼容性说明误杀。
	if strings.Contains(lower, "does not support") && strings.Contains(lower, "not available") {
		return false, nil
	}
	// 无正向证据 fail-closed：正文非空不算证据，须命中片名页结构
	// （og:title 非空 或 <title>Watch ...</title>）才判解锁。
	// <h1> 不作单独证据——普通首页/提示页同样有 h1，单凭 h1 放行等于后门；
	// h1 只在同时命中 og:title/Watch 时随正文存在，不单独起作用。
	bodyStr := string(body)
	if reNetflixOgTitle.MatchString(bodyStr) || reNetflixTitleTag.MatchString(bodyStr) {
		return true, nil
	}
	return false, nil
}

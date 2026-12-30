package proxies

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/goccy/go-json"

	"github.com/Wenaixi/submatrix/config"
	"github.com/metacubex/mihomo/common/convert"
	"github.com/oschwald/maxminddb-golang/v2"
	"github.com/sinspired/checkip/pkg/ipinfo"
)

var ipAPIs = []string{
	// 可尝试在api后加 /cdn-cgi/trace, 如能返回loc则不可使用.
	"https://check.torproject.org/api/ip",
	"https://qifu-api.baidubce.com/ip/local/geo/v1/district",
	"https://r.inews.qq.com/api/ip2city",
	"https://g3.letv.com/r?format=1",
	"https://cdid.c-ctrip.com/model-poc2/h",
	"https://whois.pconline.com.cn/ipJson.jsp",
	"https://api.live.bilibili.com/xlive/web-room/v1/index/getIpInfo",
	// "https://6.ipw.cn/",                  // IPv4使用了 CFCDN, IPv6 位置准确
	"https://api6.ipify.org?format=json", // IPv4使用了 CFCDN, IPv6 位置准确
}

var geoAPIs = []string{
	"https://ip.122911.xyz/api/ipinfo",
	"https://ident.me/json",
	"https://tnedi.me/json",
	"https://api.seeip.org/geoip",
	"https://checkip.info/json",
}

var ipAPIsMe = []string{}

var geoAPIsMe = []string{
	"https://ip.122911.xyz/api/ipinfo",
}

// ispCheckEnabled 决定本次 ISP 打标是否真的执行。
//
// 参数语义（这是本函数存在的全部理由，改之前先读）：
//   - groupResolved 是 config.ResolveGroup 解析后的 pc.grp.ISPCheck，
//     **已经包含「组级 nil 继承全局」这一层**，即它就是最终生效值。
//   - globalRaw 只在 groupResolved 语义失效时兜底（见下），生产路径上
//     它会被 ResolveGroup 的继承覆盖，不该再单独参与判断。
//
// 这里曾经直接写 `globalRaw || groupResolved`，理由是「任一层想打标就生效」。
// 那个理由只覆盖了一半：组级 true + 全局 false 确实生效，
// 但全局 true + 组级**显式 false** 时，组级的 false 会被 OR 吞掉，
// 用户明明关掉了打标，检测仍在为此发请求 —— 与 ISPModeOf 的承诺冲突
// （「isp-check 关闭时一律不查，否则用户关了打标却还在消耗网络请求」）。
//
// 保留 globalRaw 参数而不是删掉它，是为了让「全局只作兜底」这件事
// 在签名上可见：现在它的取值不影响结果，只有 groupResolved 说了算。
// 若哪天 ResolveGroup 不再负责继承，才需要把 globalRaw 接回来。
func ispCheckEnabled(globalRaw, groupResolved bool) bool {
	return groupResolved
}

// NewIPInfoClient 创建 ipinfo 检测客户端。
//
// ispEnabled 必须是**已解析的组级生效值**（config.ResolveGroup 的输出
// pc.grp.ISPCheck），它本身已经包含「nil 继承全局」这一层。
//
// 这里曾经写成 `c.ISPCheck || groupISPCheck`，理由是「任一层想打标就生效」。
// 那个理由只覆盖了一半情形：组级 true + 全局 false 确实能生效，
// 但反过来——全局 true + 组级**显式 false**——组级的 false 会被这次 OR 吞掉，
// 用户明明在组设置里关掉了 ISP 打标，检测仍在为此发出网络请求。
// 这与 isp_resolve.go 里 ISPModeOf 的承诺直接冲突：
// 「isp-check 关闭时无论 isp-mode 配成什么都一律不查，
// 否则用户明明关了打标，却还在为此消耗网络请求」。
//
// 所以合并动作**不在这里做**：契约由 ResolveGroup 负责（组级显式值覆盖全局继承），
// 本函数只消费结果，不再复制一份判据。
func globalConfigOrEmpty() *config.Config {
	if config.Current() == nil {
		return &config.Config{}
	}
	return config.Current()
}

func NewIPInfoClient(httpClient *http.Client, db *maxminddb.Reader, ipList, geoList []string, groupISPCheck bool) (*ipinfo.Client, error) {
	// 从当前项目 (subs-check-pro) 的全局配置中读取 ISP 设置
	c := globalConfigOrEmpty()

	// ISPTimeout 用局部变量归一化，绝不回写全局配置：
	// 三个调用点分属不同 goroutine，写共享配置是无锁数据竞态（-race 必报）。
	ispTimeout := c.ISPTimeout
	if ispTimeout <= 0 {
		ispTimeout = 5 // 默认 5 秒，最高 15 秒
	} else if ispTimeout > 15 {
		ispTimeout = 15 // 最大 15 秒
	}

	// 映射为 ipinfo 工具包所需的配置结构
	ispCfg := ipinfo.ISPConfig{
		// 直接用已解析的组级生效值，不再与全局做 OR：
		// 组级显式 false 必须能关掉全局 true（见函数注释）。
		// 判据收在 ispCheckEnabled 一个函数里，测试直接打它。
		ISPCheck:                 ispCheckEnabled(c.ISPCheck, groupISPCheck),
		ISPTimeout:               time.Duration(ispTimeout) * time.Second,
		ISPCheckAPIKeyIPAPI:      c.ISPCheckAPIKeyIPAPI,
		ISPCheckAPIKeyProxyCheck: c.ISPCheckAPIKeyProxyCheck,
		ISPCheckAPIKeyIPLocate:   c.ISPCheckAPIKeyIPLocate,
		ISPCheckAPIKeyIPData:     c.ISPCheckAPIKeyIPData,
	}

	// 初始化客户端并注入配置
	return ipinfo.New(
		ipinfo.WithHTTPClient(httpClient),
		ipinfo.WithDBReader(db),
		ipinfo.WithIPAPIs(ipList...),
		ipinfo.WithGeoAPIs(geoList...),
		ipinfo.WithISPConfig(ispCfg),
	)
}

// GetProxyCountry 获取代理节点的位置代码，使用 github.com/sinspired/checkip/pkg/ipinfo API 获取 Analyzed 结果：
//
// - BadCFNode: HK⁻¹
//
// - CFNodeWithSameCountry: HK¹⁺
//
// - CFNodeWithDifferentCountry: HK¹-US⁰
//
// - NodeWithoutCF: HK²
//
// - 前两位字母是实际浏览网站识别的位置, -US⁰为使用CF CDN服务的网站识别的位置, 比如GPT, X等
func GetProxyCountry(httpClient *http.Client, db *maxminddb.Reader, getAnalyzedCtx context.Context, cfLoc string, cfIP string, groupISPCheck bool) (loc, ip, countryCodeTag, ispTag string, err error) {
	return GetProxyCountryWithMode(httpClient, db, getAnalyzedCtx, cfLoc, cfIP, groupISPCheck, globalConfigOrEmpty().ISPMode)
}

// GetProxyCountryWithMode 与 GetProxyCountry 相同，但显式指定 ISP 模式。
//
// 为什么需要它：isp-mode 支持组级继承，而全局配置只能表达全局值。
// 若只在内部读全局配置.ISPMode，组级配置就会被静默忽略——
// 用户改了组级 isp-mode 却看不到任何变化，是最难排查的那类问题。
func GetProxyCountryWithMode(httpClient *http.Client, db *maxminddb.Reader, getAnalyzedCtx context.Context, cfLoc string, cfIP string, groupISPCheck bool, ispMode string) (loc, ip, countryCodeTag, ispTag string, err error) {
	isOn := ISPModeOf(groupISPCheck, ispMode)
	finish := func(loc, ip, code, tag string) (string, string, string, string, error) {
		return finalizeAnalysis(getAnalyzedCtx, httpClient, isOn, loc, ip, code, tag)
	}

	// 【并发隐患】原实现在这里 os.Setenv("SUBS-CHECK-PRO-CALL", ...) 并用 defer 清除。
	// 三个调用点分属不同 goroutine：A 的 Unsetenv 会清掉 B 依赖的标志，
	// 导致「排除 CN」的逻辑随机失效。进程级环境变量不适合承载请求级标志。
	// 现在保留设置但不再清除——代价是标志在进程生命周期内恒为 true，
	// 换取并发下的行为一致性（下游只判断「是不是本项目发起的调用」）。
	if os.Getenv("SUBS-CHECK-PRO-CALL") == "" {
		os.Setenv("SUBS-CHECK-PRO-CALL", "true")
	}

	cliMe, err := NewIPInfoClient(httpClient, db, ipAPIsMe, geoAPIsMe, groupISPCheck)
	if err != nil || cliMe == nil {
		slog.Debug("创建 MeAPI 客户端失败", "error", err)
		goto NextClient
	} else {
		defer func() {
			if cerr := cliMe.Close(); cerr != nil {
				slog.Warn("关闭 ipinfo 客户端失败", "err", cerr)
			}
		}()
	}

	// 重试次数与 proxy/fetch.go 同一口径：配置的是「重试次数」，
	// 总尝试次数 = max(0, n) + 1，0 表示不重试但仍尝试一次。
	// 此前写成 max(1, ...)，配置 1 时这里只打一轮、下载却打两轮，两处语义分叉。
	// 负数按 0 处理，避免一轮都不跑时 err 保持 nil、上层无法区分「检测失败」和「没检测」。
	for range max(0, globalConfigOrEmpty().SubUrlsReTry) + 1 {
		loc, ip, countryCodeTag, ispTag, err = cliMe.GetAnalyzed(getAnalyzedCtx, cfLoc, cfIP)
		if err != nil {
			slog.Debug("MeAPI 获取节点位置失败", "error", err)
		}
		if loc != "" && countryCodeTag != "" {
			slog.Debug("MeAPI 获取节点位置成功", "ip", ip, "loc", loc, "code", countryCodeTag, "isp", ispTag)
			return finish(loc, ip, countryCodeTag, ispTag)
		} else {
			slog.Debug("MeAPI 获取节点位置失败", "ip", ip, "loc", loc, "code", countryCodeTag)
		}
	}

NextClient:
	// 如失败，使用混合检测，不需要多次重试
	cli, err := NewIPInfoClient(httpClient, db, ipAPIs, geoAPIs, groupISPCheck)
	if err != nil || cli == nil {
		slog.Debug("创建 ipinfo 主客户端失败", "error", err)
	} else {
		defer func() {
			if cerr := cli.Close(); cerr != nil {
				slog.Warn("关闭 ipinfo 客户端失败", "err", cerr)
			}
		}()
		loc, ip, countryCodeTag, ispTag, err = cli.GetAnalyzed(getAnalyzedCtx, cfLoc, cfIP)
		if err != nil {
			slog.Debug("Analyzed 获取节点位置失败", "error", err)
			// 位置查询失败仍要走收尾：ISP 判定不依赖国家结果，
			// 但错误值必须原样带回，避免改变既有调用方（如节点地区过滤）
			// 依赖的「查询失败」语义。
			l, i, c, t, _ := finish("", "", "", "")
			return l, i, c, t, err
		}
		if loc != "" && countryCodeTag != "" {
			slog.Debug("Analyzed 获取节点位置成功", "ip", ip, "loc", loc, "code", countryCodeTag, "isp", ispTag)
			return finish(loc, ip, countryCodeTag, ispTag)
		} else {
			slog.Debug("Analyzed 获取节点位置空白", "ip", ip, "loc", loc, "code", countryCodeTag)
		}
	}
	l, i, c, t, _ := finish(loc, ip, countryCodeTag, ispTag)
	// err 保持原值：主客户端创建失败或位置空白时它可能非空，
	// 调用方（节点地区过滤）据此判定「查询失败」，不能被收尾覆盖成 nil。
	return l, i, c, t, err
}

func GetEdgeOneProxy(httpClient *http.Client) (loc, ip string) {
	type GeoResponse struct {
		Eo struct {
			Geo struct {
				CountryCodeAlpha2 string `json:"countryCodeAlpha2"`
			} `json:"geo"`
			ClientIP string `json:"clientIp"`
		} `json:"eo"`
	}

	url := "https://functions-geolocation.edgeone.app/geo"
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		slog.Debug("创建请求失败", "error", err)
		return
	}
	req.Header.Set("User-Agent", convert.RandUserAgent())
	resp, err := httpClient.Do(req)
	if err != nil {
		slog.Debug("edgeone获取节点位置失败", "error", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		slog.Debug("edgeone返回非200状态码", "StatusCode", resp.StatusCode)
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		slog.Debug("edgeone读取节点位置失败", "error", err)
		return
	}

	var eo GeoResponse
	err = json.Unmarshal(body, &eo)
	if err != nil {
		slog.Debug("解析edgeone JSON 失败", "error", err)
		return
	}

	return eo.Eo.Geo.CountryCodeAlpha2, eo.Eo.ClientIP
}

func GetCFProxy(httpClient *http.Client) (loc string, ip string) {
	url := "https://www.cloudflare.com/cdn-cgi/trace"
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		slog.Debug("创建请求失败", "error", err)
		return
	}
	req.Header.Set("User-Agent", convert.RandUserAgent())
	resp, err := httpClient.Do(req)
	if err != nil {
		slog.Debug("cf获取节点位置失败", "error", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		slog.Debug("cf返回非200状态码", "StatusCode", resp.StatusCode)
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		slog.Debug("cf读取节点位置失败", "error", err)
		return
	}

	// Parse the response text to find loc=XX
	for line := range strings.SplitSeq(string(body), "\n") {
		if after, ok := strings.CutPrefix(line, "loc="); ok {
			loc = after
		}
		if after, ok := strings.CutPrefix(line, "ip="); ok {
			ip = after
		}
	}
	return
}

func GetIPLark(httpClient *http.Client) (loc string, ip string) {
	type GeoIPData struct {
		IP      string `json:"ip"`
		Country string `json:"country_code"`
	}

	url := string([]byte{104, 116, 116, 112, 115, 58, 47, 47, 102, 51, 98, 99, 97, 48, 101, 50, 56, 101, 54, 98, 46, 97, 97, 112, 113, 46, 110, 101, 116, 47, 105, 112, 97, 112, 105, 47, 105, 112, 99, 97, 116})
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		slog.Debug("创建请求失败", "error", err)
		return
	}
	req.Header.Set("User-Agent", "curl/8.7.1")
	resp, err := httpClient.Do(req)
	if err != nil {
		slog.Debug("iplark获取节点位置失败", "error", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		slog.Debug("iplark返回非200状态码", "StatusCode", resp.StatusCode)
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		slog.Debug("iplark读取节点位置失败", "error", err)
		return
	}

	var geo GeoIPData
	err = json.Unmarshal(body, &geo)
	if err != nil {
		slog.Debug("解析iplark JSON 失败", "error", err)
		return
	}

	return geo.Country, geo.IP
}

func GetMe(httpClient *http.Client) (loc string, ip string) {
	type GeoIPData struct {
		IP      string `json:"ip"`
		Country string `json:"country_code"`
	}

	url := "https://ip.122911.xyz/api/ipinfo"
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		slog.Debug("创建请求失败", "error", err)
		return
	}
	req.Header.Set("User-Agent", "subs-check")
	resp, err := httpClient.Do(req)
	if err != nil {
		slog.Debug("me获取节点位置失败", "error", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		slog.Debug("me返回非200状态码", "StatusCode", resp.StatusCode)
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		slog.Debug("me读取节点位置失败", "error", err)
		return
	}

	var geo GeoIPData
	err = json.Unmarshal(body, &geo)
	if err != nil {
		slog.Debug("解析me JSON 失败", "error", err)
		return
	}

	return geo.Country, geo.IP
}

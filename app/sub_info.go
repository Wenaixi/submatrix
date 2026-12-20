package app

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
)

// reportFallback 从分析报告中提取的兜底数据
type reportFallback struct {
	trafficTotalRaw    uint64    // check_info.check_traffic_total_raw（字节）
	trafficUploadRaw   uint64    // check_info.check_traffic_upload_raw（字节）
	trafficDownloadRaw uint64    // check_info.check_traffic_download_raw（字节）
	checkEndTime       time.Time // check_info.check_end_time_raw
}

const (
	// totalBytes = 1024 GiB，以字节计
	// 1 GiB = 1024^3 = 1 073 741 824 bytes
	// 1024 GiB = 1 099 511 627 776 bytes
	totalBytes int64 = 1024 * 1_073_741_824

	planName = "Subs-Check-Pro"
	appURL   = "https://github.com/Wenaixi/submatrix"
)

// registerSubscriptionInfoRoute 注册公共订阅信息路由（无需鉴权）。
func (app *App) registerSubscriptionInfoRoute(router *gin.Engine) {
	router.GET(SubInfoPath, app.handleSubscriptionInfo)
}

// handleSubscriptionInfo 公共路由，构建最新订阅信息字符串，写入 subscription-userinfo 响应头。
//
// APPWEB-15：响应含运行元信息（流量、上次/下次检测时间），且随请求时刻变化，
// 必须 no-store，否则中间缓存或浏览器会留存过期快照。
func (app *App) handleSubscriptionInfo(c *gin.Context) {
	info := buildSubscriptionInfo()

	c.Header("Cache-Control", "no-store")
	c.Header("subscription-userinfo", info)
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.String(http.StatusOK, info)
}

// buildSubscriptionInfo 组装符合代理客户端规范的订阅信息字符串。
//
// 字段说明：
//   - upload / download  来自 check.UP / check.DOWN（原子计数器，单位 bytes）
//   - total              固定 1024 TiB，1 PB
//   - expire             动态计算的下次重置时间 Unix 时间戳（提示客户端获取新数据）
//   - reset_hour         距下次重置不足 1 天时显示，值为重置时刻的小时数
//   - reset_day          距下次重置超过 1 天时显示，值为剩余整天数
//   - next_update        下次重置的格式化时间（始终显示）
//   - last_update        上次检测完成时间（check.GetCheckEndTime 快照）
func buildSubscriptionInfo() string {
	now := time.Now()
	upload := check.UP.Load()
	download := check.DOWN.Load()
	// r8appcore-7：一次取快照供三处（兜底判定 / last_update / calcNextResetTime）共用，
	// 避免三处裸读在边界上读到不一致的结束时间。
	endTime := check.GetCheckEndTime()

	// 兜底：程序重启后原子计数器归零，从历史报告中补充
	var fb reportFallback
	if upload == 0 && download == 0 || endTime.IsZero() {
		fb = loadReportFallback()
	}

	// 流量：有实时值用实时值，否则用报告中的历史流量
	if upload == 0 && fb.trafficUploadRaw > 0 {
		upload = fb.trafficUploadRaw
	}

	if download == 0 && fb.trafficDownloadRaw > 0 {
		download = fb.trafficDownloadRaw
	}

	// last_update：有检测结束时间用检测结束时间，否则从报告中取，再否则用当前时间占位
	var lastUpdate string
	switch {
	case !endTime.IsZero():
		lastUpdate = endTime.Format(LogTimeFormat)
	case !fb.checkEndTime.IsZero():
		lastUpdate = fb.checkEndTime.Format(LogTimeFormat)
	default:
		lastUpdate = now.Format(LogTimeFormat)
	}

	next := calcNextResetTimeAt(now, endTime)
	remaining := next.Sub(now)
	nextUpdate := next.Format(LogTimeFormat)

	var resetField string
	if remaining < 24*time.Hour {
		resetField = "reset_hour=" + strconv.Itoa(next.Hour())
	} else {
		resetDays := int(remaining.Hours() / 24)
		resetField = "reset_day=" + strconv.Itoa(resetDays)
	}

	var b strings.Builder

	writeKV(&b, "upload", strconv.FormatUint(upload, 10))
	writeKV(&b, "download", strconv.FormatUint(download, 10))
	writeKV(&b, "total", strconv.FormatInt(totalBytes, 10))

	writeKV(&b, "expire", strconv.FormatInt(next.Unix(), 10))

	b.WriteString(resetField)
	b.WriteString("; ")

	writeKV(&b, "next_update", nextUpdate)
	writeKV(&b, "last_update", lastUpdate)

	b.WriteString("plan_name='")
	b.WriteString(planName)
	b.WriteString("'; ")

	writeKV(&b, "app_url", appURL)

	return b.String()
}

func writeKV(b *strings.Builder, key string, val string) {
	b.WriteString(key)
	b.WriteString("=")
	b.WriteString(val)
	b.WriteString("; ")
}

// calcNextResetTime 计算下次流量重置的绝对时间。
//
// 优先级：
//  1. CronExpression 存在 → 从当前时间起求解下一次 cron 触发时刻
//  2. 其余               → base（CheckEndTime 或 now）+ 钳制后的间隔分钟
//
// 间隔必须与调度器同口径钳制（app.go 的 interval 计算：<=0 → 2880、
// <=60 → 60）。此前这里用裸 CheckInterval：配了 5 分钟时调度器实际
// 60 分钟跑一轮，但 /sub-info 的 expire/next_reset 按 5 分钟上报，
// 客户端看到的重置时间比真实下次检测早 55 分钟。
//
// appcore-8：base+间隔已落到过去时（上次检测距今超过一个周期），
// 不能只钳到 now 冒充下次——须与 App.nextRunTime 同口径从 now 重算。
func calcNextResetTime(now time.Time) time.Time {
	return calcNextResetTimeAt(now, check.GetCheckEndTime())
}

// calcNextResetTimeAt 用调用方传入的结束时间快照计算下次重置（r8appcore-7）。
// buildSubscriptionInfo 已取一次快照，此处直接复用，不再裸读全局。
func calcNextResetTimeAt(now, endTime time.Time) time.Time {
	cfg := currentConfig()
	if expr := strings.TrimSpace(cfg.CronExpression); expr != "" {
		if next, ok := nextCronTime(expr, now); ok {
			return next
		}
	}

	interval := clampCheckInterval(cfg.CheckInterval)
	base := now
	if !endTime.IsZero() {
		base = endTime
	}
	next := base.Add(time.Duration(interval) * time.Minute)
	if !next.After(now) {
		next = now.Add(time.Duration(interval) * time.Minute)
	}
	return next
}

// nextCronTime 从 from 时刻起，求 cron 表达式的下一次触发时间。
//
// 直接复用调度器同一个解析器（app.go 的 cronParser）：它接受标准 5 字段、
// 带秒的 6 字段、英文月份/星期名（JAN / MON）、CRON_TZ= 前缀，以及
// @daily / @every 这类描述符。
//
// 【修复 2026-12-12】此前这里是一套手写匹配器，只认数字语法：
//   - JAN / MON 之类非数字 token 被 strconv.Atoi 丢弃 → 对应集合为空 → 恒不匹配；
//   - 秒集合按书写顺序使用且不排序，像 [45,15] 这样的列表会算错下一次触发。
//
// 表现是调度照常（robfig 自己按位图正确执行），只有「下次检测时间」日志与
// /sub-info 的 expire、next_update 算错 —— 两边口径必须共用同一个解析器。
//
// 注意：robfig 把 dow=7 也当周日，旧手写实现会拒掉 7。这是修好而不是回归，
// 不要「修回去」。
//
// 解析失败或求不出下一次时返回 from 与 false。
func nextCronTime(expr string, from time.Time) (time.Time, bool) {
	sched, err := cronParser.Parse(strings.TrimSpace(expr))
	if err != nil {
		return from, false
	}
	next := sched.Next(from)
	if next.IsZero() {
		return from, false
	}
	return next, true
}

// reportFallbackCache 缓存最近一次解析出的报告兜底数据。
//
// APPWEB-15：/sub-info 是匿名公共路由；程序刚重启（原子计数器归零）或从未
// 完成过检测（结束时间为零）时，每个请求都会整份读盘并解析 YAML 报告。
// 缓存键取「路径 + mtime + size」：报告一更新就失效，读到的永远是最新内容，
// 不引入固定 TTL 那种「改完要等一会儿才生效」的窗口。
var reportFallbackCache struct {
	mu      sync.Mutex
	path    string
	modTime time.Time
	size    int64
	fb      reportFallback
}

// loadReportFallback 读取最新分析报告，提取流量与结束时间。
func loadReportFallback() reportFallback {
	reportPath, err := AnalysisReportPath()
	if err != nil {
		return reportFallback{}
	}
	return loadReportFallbackFrom(reportPath)
}

// loadReportFallbackFrom 是带缓存的解析实现（路径可注入，便于单测）。
func loadReportFallbackFrom(reportPath string) reportFallback {
	st, err := os.Stat(reportPath)
	if err != nil {
		return reportFallback{}
	}

	reportFallbackCache.mu.Lock()
	if reportFallbackCache.path == reportPath &&
		reportFallbackCache.size == st.Size() &&
		reportFallbackCache.modTime.Equal(st.ModTime()) {
		fb := reportFallbackCache.fb
		reportFallbackCache.mu.Unlock()
		return fb
	}
	reportFallbackCache.mu.Unlock()

	data, err := os.ReadFile(reportPath)
	if err != nil {
		return reportFallback{}
	}

	// 只解析用到的字段，避免引入完整结构体
	var doc struct {
		CheckInfo struct {
			CheckTrafficTotalRaw    uint64 `yaml:"check_traffic_total_raw"`
			CheckTrafficUploadRaw   uint64 `yaml:"check_traffic_upload_raw"`
			CheckTrafficDownloadRaw uint64 `yaml:"check_traffic_download_raw"`
			CheckEndTimeRaw         string `yaml:"check_end_time_raw"`
		} `yaml:"check_info"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return reportFallback{}
	}

	fb := reportFallback{
		trafficTotalRaw:    doc.CheckInfo.CheckTrafficTotalRaw,
		trafficUploadRaw:   doc.CheckInfo.CheckTrafficUploadRaw,
		trafficDownloadRaw: doc.CheckInfo.CheckTrafficDownloadRaw,
	}

	if raw := doc.CheckInfo.CheckEndTimeRaw; raw != "" {
		// check_end_time_raw 为 RFC3339 格式：2026-03-17T02:18:17+08:00
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			fb.checkEndTime = t
		}
	}

	// 用 Stat 时刻的 mtime/size 入缓存：读与 Stat 之间文件若被改写，
	// 下次请求 mtime 已变，会重新解析，不会长期返回错配内容。
	reportFallbackCache.mu.Lock()
	reportFallbackCache.path = reportPath
	reportFallbackCache.modTime = st.ModTime()
	reportFallbackCache.size = st.Size()
	reportFallbackCache.fb = fb
	reportFallbackCache.mu.Unlock()
	return fb
}

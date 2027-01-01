// Package check 订阅检测主逻辑
package check

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Wenaixi/submatrix/assets"
	"github.com/Wenaixi/submatrix/check/platform"
	"github.com/Wenaixi/submatrix/config"
	proxyutils "github.com/Wenaixi/submatrix/proxy"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/juju/ratelimit"
	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/constant"
	"github.com/oschwald/maxminddb-golang/v2"
	"github.com/samber/lo"
)

// 对外暴露变量，兼容GUI调用
var (
	Progress   atomic.Uint32 // 已检测数量（语义见算法）
	Available  atomic.Uint32 // 已占成功名额数：测活通过且未达 success-limit 即 +1；slow/取消时回滚
	ProxyCount atomic.Uint32 // 总数（动态=总节点；分阶段=当前阶段规模）

	TotalBytes     atomic.Uint64
	UP             atomic.Uint64
	DOWN           atomic.Uint64
	ForceClose     atomic.Bool
	Successlimited atomic.Bool
	ProcessResults atomic.Bool

	Bucket atomic.Pointer[ratelimit.Bucket]

	CheckStartTime    time.Time
	CheckDuration     time.Duration
	CheckTrafficTotal string
	Fetching          atomic.Bool // 拉取订阅阶段
	Checking          atomic.Bool // 检测阶段
)

// 轮级检测统计：全局分析报告需要「整轮」口径，而上面的 CheckStartTime/
// CheckDuration/CheckTrafficTotal 与 UP/DOWN/TotalBytes 都是组级值
// （每组在 CheckGroup/run 里重设或清零），全部组跑完后只剩最后一组的。
// 轮次入口（ResetGlobalAliveNodes）清零并记开始时间，每组收尾累加流量，
// 全局报告据此写出与 alive_count 同一口径的 check_info。
var (
	roundStatsMu   sync.Mutex
	roundStartTime time.Time
	roundUP        uint64
	roundDOWN      uint64
	roundBytes     uint64
)

// resetRoundStats 在每轮完整检测开始时清零轮级统计。
func resetRoundStats() {
	roundStatsMu.Lock()
	roundStartTime = time.Now()
	roundUP, roundDOWN, roundBytes = 0, 0, 0
	roundStatsMu.Unlock()
}

// addRoundTraffic 把一组的检测流量并入轮级累计（每组收尾调用一次）。
func addRoundTraffic(up, down, total uint64) {
	roundStatsMu.Lock()
	roundUP += up
	roundDOWN += down
	roundBytes += total
	roundStatsMu.Unlock()
}

// roundCheckInfo 返回整轮的时间与流量快照，供全局报告使用。
// 没有走过轮次入口（单组路径或测试直接调用）时退回组级包变量，与旧行为一致。
func roundCheckInfo() (start time.Time, duration time.Duration, up, down, total uint64) {
	roundStatsMu.Lock()
	defer roundStatsMu.Unlock()
	if roundStartTime.IsZero() {
		return CheckStartTime, CheckDuration, UP.Load(), DOWN.Load(), TotalBytes.Load()
	}
	return roundStartTime, time.Since(roundStartTime), roundUP, roundDOWN, roundBytes
}

// 存储测速和流媒体检测开关状态
var (
	speedON        bool
	mediaON        bool
	progressWeight ProgressWeight
)

// r8appcore-7：结束时间原子快照。旧裸 time.Time 变量被检测 goroutine 写、
// HTTP handler 与报告生成并发读（IsZero/Format/Add 多次裸读），是数据竞争
// 且三处可能读到不一致值。改 atomic.Value[time.Time]，存取走下面两函数；
// 调用方一次取值复用（如 app/sub_info.go 三处共用同一快照）。
// 保留包内变量名 checkEndTimeValue 不导出，外部只经 Get/Set 出入。
var checkEndTimeValue atomic.Value // time.Time

// GetCheckEndTime 原子取出当前检测结束时间（零值表示尚未检测完）。
func GetCheckEndTime() time.Time {
	if v := checkEndTimeValue.Load(); v != nil {
		if t, ok := v.(time.Time); ok {
			return t
		}
	}
	return time.Time{}
}

// SetCheckEndTime 原子存入检测结束时间。
func SetCheckEndTime(t time.Time) {
	checkEndTimeValue.Store(t)
}

// 节点名清洗用的正则。原实现在 rename 的热路径里逐节点 regexp.MustCompile，
// 上千节点规模下纯属浪费（编译一次约几微秒 × N）。这里预编译一次复用。
var (
	reStripSpeedTag = regexp.MustCompile(`\s*\|(?:\s*[\d.]+[KM]B/s)`)
	reStripMediaTag = regexp.MustCompile(
		`\s*\|(?:NF|D\+|GPT[⁺]?|CP[⁻]?|GM[⁺⁻]?[ˀ]?(?:-[A-Z]{2})?|X|YT[⁻]?(?:-[A-Z]{2}[⁻]?)?|TK[⁻]?(?:-[^|]+)?|\d+%)`)
)

const MediaCheckMaxRetries = 3

// serialRequestsPerAttempt 是单次 withRetry 尝试内最坏的串行请求数（固定部分），
// 取全平台最大值。每个请求最坏耗时即 mediaTimeout，因此许可持有者最坏占用为
// mediaTimeout×(整条重试链上的串行请求总数) + (MediaCheckMaxRetries-1)×60s
// （重试间的 Retry-After 等待）；串行总数由 mediaGateSerialSegments 汇总。
//
// 来源核算（任一平台串行数变大都必须同步上调）：
//   - disney（check/platform/disney.go:40、:86、:152）：CheckDisney 串行
//     devices→token→graphql 三段，单次尝试 3 请求，整条重试链 3×3=9 段。
//   - iprisk（check/check.go 的 iprisk 分支）：许可内先调 GetProxyCountry，
//     proxy/info.go:141 按 max(1,sub-urls-retry) 轮、再加主客户端 1 轮；
//     随后 withRetry 包裹 CheckIPRisk（check/platform/iprisk.go:26 每次 1 请求）
//     最多 MediaCheckMaxRetries 轮。整条许可最坏 max(1,N)+1+3 段，随配置 N
//     增长，不能写死，由 ipriskBudgetSegments 单独核算。
//
// 固定部分为 3。旧公式写死 2（只覆盖 openai/copilot 的双请求）。
const serialRequestsPerAttempt = 3

// Result 存储节点检测结果
type Result struct {
	Proxy          map[string]any
	Openai         bool
	OpenaiWeb      bool
	Copilot        bool
	CopilotAPI     bool
	X              bool
	Youtube        string
	Netflix        bool
	Google         bool
	Cloudflare     bool
	Disney         bool
	Gemini         platform.GeminiStatus
	TikTok         string
	IP             string
	IPRisk         string
	Country        string
	CountryCodeTag string
	ISPTag         string
	Speed          int
}

// ProxyChecker 处理代理检测的主要结构体
type ProxyChecker struct {
	results     []Result
	resultChan  chan Result
	proxyCount  int
	threadCount int
	available   atomic.Int32

	// grp 是本组当前的参数化配置（组级字段在此读取，全局字段仍走全局配置）
	grp config.ResolvedGroupConfig

	aliveConcurrent int
	speedConcurrent int
	mediaConcurrent int

	aliveChan chan *ProxyJob
	speedChan chan *ProxyJob
	mediaChan chan *ProxyJob

	pt *ProgressTracker

	// 用于回收失败但还有分数的历史节点、以及本次成功的节点
	historyChan chan map[string]any
	HistoryPool []map[string]any
	historyWg   sync.WaitGroup

	// mediaGateSkipped 统计媒体闸门 Acquire 失败被跳过的平台任务数；
	// 排队预算不足以覆盖重试等待时不静默吞掉（见 mediaCheck 预算核算）。
	mediaGateSkipped atomic.Int64

	// trustedHistoryToken 是本实例随机可信令牌（crypto/rand hex）。历史节点入组时
	// 以该值打标，入站清洗仅当标记值等于本实例令牌才保留 history_score/raw_name；
	// 订阅源自带 bool_true 或猜测值一律不命中。令牌不落盘、不进产物（_ 前缀且清洗即删）。
	trustedHistoryToken string
}

// newTrustedHistoryToken 生成本实例随机令牌；crypto/rand 不可用时回退空串（不保留历史键）。
func newTrustedHistoryToken() string {
	var b [16]byte
	if _, err := crand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

// ProxyJob 在测活-测速-流媒体检测任务间传输信息
type ProxyJob struct {
	Client *ProxyClient
	Result Result

	CfLoc string
	CfIP  string

	doneOnce sync.Once

	aliveMarked  atomic.Bool
	speedMarked  atomic.Bool
	mediaMarked  atomic.Bool
	countedAvail atomic.Bool
	// aliveCounted 记录本 job 是否已 CountAlive(true)（与 countedAvail 同生同灭）；
	// abandon/rollback 凭此旗配对回滚活计数，防重复增减导致分母漂移。
	aliveCounted   atomic.Bool
	deliveredAvail atomic.Bool // 已投递 collector；true 时 panic 回滚不得减名额（防 available<results）

	Speed int

	NeedCF         bool
	IsCfAccessible bool

	GoogleCountry string // policies.google.com 预取的国家码（alpha-2），供 youtube/gemini 共享
}

// Close 确保 ProxyJob 的底层资源(mihomo客户端)被正确释放一次。
func (job *ProxyJob) Close() {
	job.doneOnce.Do(func() {
		if job.Client != nil {
			// 在关闭前读取该节点消耗的总流量
			traffic := job.Client.BytesRead.Load() + job.Client.BytesWritten.Load()
			if traffic > 0 && job.Result.Proxy != nil {
				if subURL, ok := job.Result.Proxy["sub_url"].(string); ok && subURL != "" {
					proxyutils.SubStatsMutex.Lock()
					st := proxyutils.SubStats[subURL]
					st.Traffic += traffic // 累加流量到订阅统计中
					proxyutils.SubStats[subURL] = st
					proxyutils.SubStatsMutex.Unlock()
				}
			}

			job.Client.Close()
			job.Client = nil // 切断对底层资源的引用
		}
		// 切断map引用，释放内存
		job.Result.Proxy = nil
		job.Result = Result{}
	})
}

// calcSpeedConcurrency 根据总速度限制计算速度测试的最佳并发数。
func calcSpeedConcurrency(proxyCount, minSpeed int) int {
	if config.Current().TotalSpeedLimit <= 0 {
		threadCount := min(proxyCount, config.Current().Concurrent)
		fnSpeed := NewPowerDecay(32, 1.1, 32, 1)
		return min(config.Current().Concurrent, RoundInt(fnSpeed(float64(threadCount))))
	}
	L := float64(config.Current().TotalSpeedLimit) // 单位: MB/s
	r := float64(minSpeed) / 1024                  // 目标每线程吞吐: MB/s
	// 【修复 2026-11-30】minSpeed <= 0 时 r 为 0，L/r 得 +Inf，
	// int(+Inf) 在 Go 里是 MinInt（-9223372036854775808），经 max(...,1) 得到 1。
	// 于是「组级 min-speed: 0（不限制）+ 全局 total-speed-limit > 0」这个组合
	// 会把测速并发压到 1 —— 全部节点串行测速，耗时线性放大十几倍。
	// 而 min-speed: 0 本来含义是「不限制单节点速度」，应使用满可用并发而非退化成串行。
	if r <= 0 {
		return min(proxyCount, config.Current().Concurrent)
	}
	c := max(int(L/r), 1)
	c = min(c, config.Current().Concurrent)
	return c
}

// NewProxyChecker 创建新的检测器实例
func NewProxyChecker(proxyCount int, grp config.ResolvedGroupConfig) *ProxyChecker {
	threadCount := min(proxyCount, config.Current().Concurrent)

	cAlive := config.Current().AliveConcurrent
	cSpeed := config.Current().SpeedConcurrent
	cMedia := config.Current().MediaConcurrent

	// 分别设置测活\测速\媒体检测阶段并发数
	// 使用衰减算法,简单防呆设计
	aliveConc := 0
	speedConc := 0
	mediaConc := 0

	// 逐字段独立判定：显式正数用显式值，为 0 的字段单独回退自动值。
	// 旧实现要求三者全为正才采用，只填一项时另外两项的 0 会把显式值一并吞掉，
	// 日志又只打印自动值，用户无从察觉（CC-12）。
	autoUsed := false
	if cAlive > 0 {
		aliveConc = min(cAlive, proxyCount)
	} else {
		autoUsed = true
		aliveConc = min(proxyCount, RoundInt(NewLogDecay(400, 0.005, 400)(float64(threadCount))))
	}
	if cSpeed > 0 {
		speedConc = min(cSpeed, proxyCount)
	} else {
		autoUsed = true
		speedConc = min(calcSpeedConcurrency(proxyCount, grp.MinSpeed), proxyCount)
	}
	if cMedia > 0 {
		mediaConc = min(cMedia, proxyCount)
	} else {
		autoUsed = true
		fnMedia := NewExpDecay(400, 0.001, 100)
		if !grp.CheckSpeed {
			fnMedia = NewExpDecay(400, 0.001, 150)
		}
		mediaConc = min(proxyCount, RoundInt(fnMedia(float64(threadCount))))
	}

	// 超大线程数
	if autoUsed && threadCount > 1000 {
		slog.Info("除非你的 CPU 和路由器同时允许, 超过 1000 并发可能影响其它上网程序,如确有需求,请在配置文件分别指定测活-测速-媒体检测每个阶段并发数")
		slog.Info("已限制测活并发数", "并发", aliveConc)
	}

	var speedChanLength int
	// 测速阶段的缓冲通道不用太大,以形成阻塞,避免测活浪费资源
	fnScLength := NewTanhDecay(100, 0.0004, float64(aliveConc))
	speedChanLength = RoundInt(fnScLength(float64(speedConc)))
	if !grp.CheckSpeed {
		speedChanLength = 1 // 不启用测速时，设置为最小缓冲
	}

	// 三个阶段的并发数都必须 >= 1：
	// 为 0 时对应阶段的 worker 循环一个都不启动，而 distributeJobs 仍会向
	// 该阶段通道发送任务，发送方与接收方互相等待 → 整个检测永久挂起
	// （runMediaStageAndCollect 的 wg.Wait 永不返回）。
	// proxyCount 为 0 时上游已拦截，这里防御的是用户显式把并发配成 0 的情况。
	if aliveConc < 1 {
		aliveConc = 1
	}
	if speedConc < 1 {
		speedConc = 1
	}
	if mediaConc < 1 {
		mediaConc = 1
	}

	pc := &ProxyChecker{
		proxyCount:          proxyCount,
		threadCount:         threadCount,
		grp:                 grp,
		trustedHistoryToken: newTrustedHistoryToken(),

		// 设置不同检测阶段的并发数
		aliveConcurrent: aliveConc,
		speedConcurrent: speedConc,
		mediaConcurrent: mediaConc,

		// 设置缓冲通道
		aliveChan: make(chan *ProxyJob, int(float64(aliveConc)*1.2)),
		speedChan: make(chan *ProxyJob, speedChanLength),
		mediaChan: make(chan *ProxyJob, mediaConc*2),

		// 设置进度跟踪
		pt: NewProgressTracker(proxyCount),

		historyChan: make(chan map[string]any, proxyCount), // 缓冲设为最大值防止阻塞
		HistoryPool: make([]map[string]any, 0),
	}
	// 记录本轮是否有重命名子项生效（组级，替代旧的全局 RenameNode 判断）
	pc.pt.SetRenameActive(grp.UnifyName || grp.EnhancedTag ||
		strings.TrimSpace(grp.NodePrefix) != "" || strings.TrimSpace(grp.Suffix) != "")

	return pc
}

// GroupOutcome 是单次 CheckGroup 调用的组内运行事实：候选数与本次来源结果。
type GroupOutcome struct {
	Candidates int
	Sources    []proxyutils.SourceOutcome
}

// CheckGroup 按单个组的配置执行代理检测
// 组级字段来自 grp，全局字段仍读全局配置；串行调用，无并发残留。
func CheckGroup(grp config.ResolvedGroupConfig) ([]Result, []map[string]any, GroupOutcome, error) {
	proxyutils.ResetRenameCounter()
	// 注意：不要在这里清零 ForceClose。
	// ForceClose 是"整轮检测"级别的手动中止信号，唯一清零点在 app.checkProxies()
	// 每轮开始时。若在 CheckGroup 开头清零，组内 watcher 触发/用户在组间点停时，
	// 信号会被下一组启动时抹掉，导致跨组停止失效。
	// 中断标记也要按「本轮检测」复位。
	// ctrlCOccurred 是进程级布尔，若不复位，第一次检测按过 Ctrl+C 之后
	// 它恒为 true，于是第二轮检测再按 Ctrl+C 会跳过优雅停止分支、
	// 直接走 ShutdownHook → os.Exit，当轮 SaveGroup 尚未执行的组结果全部丢失，
	// 且 os.Exit 绕过所有 defer（分享统计不 Flush、配置监听不关闭）。
	utils.ResetCtrlCOnce()
	Successlimited.Store(false)
	ProcessResults.Store(false)

	ProxyCount.Store(0)
	Available.Store(0)
	Progress.Store(0)

	// 以下四项必须与上面同步重置：app 层是多组串行循环，
	// 漏重置会让第 2 组起把前面组的量叠加进来，导致报告与 GUI 数字虚高。
	// AliveCount/Processed 供 checkCount 取「本次测活数」，
	// UP/DOWN 供报告的 check_traffic_upload/download_raw。
	AliveCount.Store(0)
	Processed.Store(0)
	UP.Store(0)
	DOWN.Store(0)

	TotalBytes.Store(0)

	// 重置预计剩余时间计算
	ResetETA()

	// 初始化测速和流媒体检测开关（派生于组配置）
	speedON = grp.CheckSpeed
	mediaON = grp.MediaCheck

	// 标记订阅获取阶段开始
	//
	// 【修复 2026-12-05】用 defer 兜底复位，同时保留下方的显式复位。
	// 原实现有两个提前 return 分支（拉取失败、零节点）都没复位 Fetching，
	// 任一组拉取失败后该标志永久停在 true，前端一直显示「正在拉取订阅」。
	//
	// 为什么不只用 defer：Fetching 的原意是「拉取订阅阶段」，
	// 检测阶段开始（下方显式 Store(false)）就该清掉。只用 defer 会把它
	// 一直拖到整个检测函数返回，与前端「拉取中」的语义不符。
	// defer 只作异常路径的兜底，正常路径仍由显式复位收尾。
	Fetching.Store(true)
	defer Fetching.Store(false)
	CurrentStepName.Store("解析组订阅")
	// 按组拉取节点（不再使用全局 GetProxies · 组 URLs 独立拉取合并去重）
	fetchResult, err := proxyutils.FetchGroupProxies(grp)
	outcome := GroupOutcome{Sources: fetchResult.Sources}
	if err != nil {
		return nil, nil, outcome, fmt.Errorf("获取组订阅失败: %w", err)
	}
	proxies, rawCount := fetchResult.Nodes, fetchResult.RawCount
	Progress.Store(uint32(len(proxies)))
	ProxyCount.Store(uint32(rawCount))
	Available.Store(0)
	slog.Info("已获取节点", "数量", rawCount)
	slog.Info("去重后节点", "数量", len(proxies))

	// 并入上一轮的历史节点池（组配置 use-history-result，默认开启）。
	//
	// 位置必须在乱序与分发之前：历史节点要走完整的测活/测速流程，
	// 和不经检测直接放行的 skipped 节点是两回事。
	//
	// 历史池此前只写不读——history.yaml 每轮都落盘，但没有任何代码
	// 把它读回来，于是「继承历史节点」这条链路实际是断的，
	// use-history-result 开关也只进日志、不产生行为。
	// 历史池令牌在检测器创建前生成并贯穿 merge→Checker，保证入组标记与实例令牌一致。
	trustedToken := newTrustedHistoryToken()
	if grp.UseHistoryResult {
		if hist := loadGroupHistory(grp.Name); len(hist) > 0 {
			before := len(proxies)
			proxies = mergeHistoryPoolWithGroupToken(proxies, hist, grp, trustedToken)
			if added := len(proxies) - before; added > 0 {
				// 进度条的总数要跟着涨，否则前端会停在 100% 之后继续跑
				Progress.Store(uint32(len(proxies)))
				ProxyCount.Store(uint32(rawCount + added))
				slog.Info("并入历史节点后的候选池", "数量", len(proxies), "新增", added)
			}
		}
	}

	// 候选数是拉取并并入历史之后、开始测活之前的池子大小，供外层快照与诊断使用。
	outcome.Candidates = len(proxies)
	proxyutils.ClearCache()

	debug.FreeOSMemory()

	Available.Store(0)
	Progress.Store(0)
	ProxyCount.Store(0)

	CurrentStepName.Store("节点乱序")

	// 假设有 15 个相似的 IP/域名
	calcMinSpacing := max(config.Current().Concurrent*5, len(proxies)/15)

	// 随机乱序并根据 IP/域名/真实Host 打乱节点顺序, 减少测速直接测死的概率
	cfg := proxyutils.ShuffleConfig{
		Threshold:  float64(config.Current().Threshold),
		Passes:     3,
		MinSpacing: calcMinSpacing,
		ScanLimit:  config.Current().Concurrent * 2,
	}

	// 获取动态映射的 CIDR 和 域名层级 文本
	cidr, domainLevel := proxyutils.ThresholdToLevel(cfg.Threshold)

	// 全量乱序（无上次成功节点优先排序）
	proxyutils.SmartShuffleByServer(proxies, cfg)
	slog.Info(fmt.Sprintf("节点乱序, 相同 CIDR %s 或 %s 最小间距: %d", cidr, domainLevel, cfg.MinSpacing))

	CurrentStepName.Store("获取订阅完成")
	if len(proxies) == 0 {
		slog.Info("没有需要检测的节点")
		return nil, nil, outcome, nil
	}

	// 标记订阅获取阶段结束
	Fetching.Store(false)
	Checking.Store(true)

	checker := NewProxyChecker(len(proxies), grp)
	if trustedToken != "" {
		checker.trustedHistoryToken = trustedToken
	}
	SetETATotalJobs(len(proxies), int64(grp.SuccessLimit))

	results, historyPool, err := checker.run(proxies)
	checker = nil //nolint:ineffassign
	return results, historyPool, outcome, err
}

// resultBufferSize 返回 resultChan 的缓冲容量。
// 容量只需覆盖在途结果（与媒体并发的数量级相当），与 success-limit（保留上限）解耦：
// 旧实现直接取 success-limit，用户为「不限制」填一个巨大值时会在检测开始前
// 按 Result 大小预分配数 GB，尚未开始就 OOM（CC-11）。0/负数按自动值处理。
func resultBufferSize(successLimit int32, mediaConcurrent int) int {
	n := mediaConcurrent
	if successLimit > 0 && int(successLimit) < n {
		n = int(successLimit)
	}
	if n < 1 {
		n = 1
	}
	return n
}

// Run 运行检测流程
func (pc *ProxyChecker) run(proxies []map[string]any) (results []Result, historyPool []map[string]any, err error) {
	CurrentStepName.Store("初始化检测")
	// Checking 状态由调用方在进入 run 前置为 true。这里用 defer 兜底，
	// 确保无论正常返回还是中途 panic 都能复位，避免后续手动触发被永久卡住。
	// 若发生 panic，先记录并复位状态，再把原 panic 原样抛出，不吞掉问题。
	defer func() {
		if r := recover(); r != nil {
			Checking.Store(false)
			CurrentStepName.Store("检测异常")
			slog.Error("检测流程发生 panic，已复位状态", "panic", r)
			panic(r)
		}
	}()
	// 限速设置
	limit := config.Current().TotalSpeedLimit
	if limit <= 0 {
		limit = 100 // 默认最大 100MB/s
	}
	rate := float64(limit) * 1024 * 1024
	capacity := int64(rate / 10)
	Bucket.Store(ratelimit.NewBucketWithRate(rate, capacity))

	// // 初始化全局上下文
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 如果 MaxMindDBPath 为空会自动使用 subs-check-pro 内置数据库
	geoDB, err := assets.OpenMaxMindDB(config.Current().MaxMindDBPath)
	if err != nil {
		slog.Debug(fmt.Sprintf("打开 MaxMind 数据库失败: %v", err))
		geoDB = nil
	}

	// 确保数据库在函数结束时关闭
	if geoDB != nil {
		defer func() {
			if err := geoDB.Close(); err != nil {
				slog.Debug(fmt.Sprintf("关闭 MaxMind 数据库失败: %v", err))
			}
		}()
	}

	slog.Info("开始检测节点")

	// 记录开始检测时间
	CheckStartTime = time.Now()

	// 组装参数
	args := []any{
		"enable-speedtest", speedON,
		"media-check", mediaON,
		"drop-bad-cf-nodes", config.Current().DropBadCfNodes,
	}

	// 流水线并发参数（同一快照内判定，避免三项分别来自不同版本）
	gcfg := config.Current()
	if gcfg.AliveConcurrent <= 0 || gcfg.SpeedConcurrent <= 0 || gcfg.MediaConcurrent <= 0 {
		args = append(args,
			"auto-concurrent", true, "concurrent", gcfg.Concurrent,
			":alive", pc.aliveConcurrent,
		)
		if speedON {
			args = append(args, ":speed", pc.speedConcurrent)
		}
		if mediaON {
			args = append(args, ":media", pc.mediaConcurrent)
		}
	} else {
		args = append(args,
			"concurrent", config.Current().Concurrent,
			":alive", pc.aliveConcurrent)
		if speedON {
			args = append(args, ":speed", pc.speedConcurrent)
		}
		if mediaON {
			args = append(args, ":media", pc.mediaConcurrent)
		}
	}
	// 只有在 >0 时才输出
	if pc.grp.SuccessLimit > 0 {
		args = append(args, "success-limit", pc.grp.SuccessLimit)
	}
	if config.Current().TotalSpeedLimit > 0 && speedON {
		args = append(args, "total-speed-limit", config.Current().TotalSpeedLimit)
	}

	// 再追加剩余参数。timeout 优先取组级值，组级未配置时回退全局。
	args = append(args,
		"timeout", pc.effectiveTimeout()*1000,
	)

	if speedON {
		args = append(args, speedStageArgs(pc.grp)...)
	}

	if config.Current().UseLastResult {
		args = append(args, "use-last-result", true)
	}

	if config.Current().UseHistoryResult {
		args = append(args, "use-history-result", true)
	}

	args = append(args, "analysis", "true")

	// 添加 isp 检测参数
	cfgISP := config.Current()

	hasISPAPIKey := cfgISP.ISPCheckAPIKeyIPAPI != "" || cfgISP.ISPCheckAPIKeyIPData != "" || cfgISP.ISPCheckAPIKeyIPLocate != "" || cfgISP.ISPCheckAPIKeyProxyCheck != ""

	isISPCheck := cfgISP.ISPCheck && hasISPAPIKey

	args = append(args, "isp-check", isISPCheck)

	if config.Current().SuccessRate > 0 {
		r := fmt.Sprintf("%.1f%%", config.Current().SuccessRate*100)
		args = append(args, "success-rate", r)
	}

	enableIPv6 := config.Current().EnableIPv6

	args = append(args, "ipv6", enableIPv6)

	// 设置 mihomo 变量及注入全局自定义 DNS
	SetupMihomoDNS()

	// 同一快照内取三个 DNS 相关字段，避免混合版本
	hasCustomDNS := len(gcfg.NameServer) > 0 || len(gcfg.ProxyServerNameserver) > 0 || len(gcfg.ProxyServerNameserverPolicy) > 0

	if hasCustomDNS {
		args = append(args, "custom-dns", hasCustomDNS)
	}

	// 最终日志调用
	slog.Info("当前参数", args...)

	// 监测 ForceClose（派生与监视必须成对，见 startForceCloseWatcher）

	// 	// 进度显示 —— 使用关闭信号并等待 showProgress 完成
	// doneCh := make(chan struct{})
	// finishedCh := make(chan struct{})
	ctx, cancel = startForceCloseWatcher(ctx, cancel)

	// if 全局配置.PrintProgress {
	// 	go func() {
	// 		pc.showProgress(doneCh)
	// 		close(finishedCh)
	// 	}()
	// }

	// 计算预计剩余时间
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				UpdateETA()
				return
			case <-ticker.C:
				SnapshotRate()
				UpdateETA()
			}
		}
	}()

	CurrentStepName.Store("进度")

	// 启动本机网络健康探针：独立于代理，直连探测本机网络是否被检测流量拖垮。
	// 使用独立 ctx，不随「达到成功数量限制」的 cancel 提前停止，检测收尾后统一关闭。
	probeCtx, probeCancel := context.WithCancel(context.Background())
	defer probeCancel()
	netGuardOn := config.Current().NetGuard
	// 三个阶段各一个闸门，容量即各自配置的自然并发上限（网络健康时不产生任何额外限制）：
	//   测活 = 测活并发；测速 = 测速并发；
	//   媒体 = 媒体并发 × 平台数（每个节点会同时跑多个平台检测，闸门按「单平台任务」计）。
	// 复核预算 = 总节点数的 5%（至少 20），避免死节点被整体复测拖慢检测。
	// 由配置项 net-guard 控制，关闭后不启动探针，Acquire/Release/WaitSettled 均为空操作。
	if netGuardOn {
		caps := utils.GateCaps{Alive: pc.aliveConcurrent}
		if speedON {
			caps.Speed = pc.speedConcurrent
		}
		if mediaON {
			caps.Media = pc.mediaConcurrent * len(pc.grp.Platforms)
		}
		utils.NetGuard.Start(probeCtx, caps, max(20, pc.proxyCount/20))
	}

	pc.historyWg.Add(1)
	go func() {
		defer pc.historyWg.Done()
		for node := range pc.historyChan {
			pc.HistoryPool = append(pc.HistoryPool, node)
		}
	}()

	// 在启动任何阶段之前创建 resultChan：
	// distributeJobs 的两条直通路径（skipped 节点、组关闭测活）会直接往
	// pc.resultChan 发送，而它与 runMediaStageAndCollect 是并发启动的。
	// 若分配器先跑到直通分支而 resultChan 尚未创建，向 nil channel 发送会
	// 永久阻塞（不 panic、不打日志），整个检测就此挂死。
	pc.resultChan = make(chan Result, resultBufferSize(pc.grp.SuccessLimit, pc.mediaConcurrent))

	// 启动流水线阶段
	go pc.distributeJobs(proxies, ctx)
	go pc.runAliveStage(ctx, geoDB)
	go pc.runSpeedStage(ctx, cancel)
	pc.runMediaStageAndCollect(geoDB, ctx, cancel)

	// 流水线已结束，停止探针，并输出保护机制是否介入的摘要，便于定位「变慢」是否与保护有关
	probeCancel()
	if netGuardOn {
		text, intervened := utils.NetGuard.Summary()
		text, intervened = pc.gateSkipSummaryText(text, intervened)
		if intervened {
			slog.Info(text)
		}
	} else if n := pc.mediaGateSkipCount(); n > 0 {
		slog.Info("媒体闸门排队预算耗尽跳过", "数量", n)
	}

	// 关闭历史节点收集并按分数排序
	close(pc.historyChan)
	pc.historyWg.Wait()

	// 降序，最高分的排在前面；分数口径统一在 utils.NormalizeHistoryScore。
	sortHistoryPoolByScore(pc.HistoryPool)

	CurrentStepName.Store("处理结果")

	// 确保进度显示到 100%
	pc.pt.Finalize() // probe

	if pc.grp.SuccessLimit > 0 && pc.available.Load() >= pc.grp.SuccessLimit {
		slog.Info(fmt.Sprintf("达到成功节点数量限制 %d, 收集结果完成。", pc.grp.SuccessLimit))
	}

	// 标记检测完成，开始处理结果，保存，上传等
	ProcessResults.Store(true)

	// 重置预计剩余时间计算
	ETASeconds.Store(0)

	// 计算本次检测所有订阅文件的体积
	var totalSubSize uint64
	for _, stat := range proxyutils.SubStats {
		totalSubSize += uint64(stat.Size)
	}

	totalSubSizeStr := utils.FormatTraffic(totalSubSize)

	slog.Info(fmt.Sprintf("可用节点数量: %d", CountAlive(pc.results)))

	totalBytes := TotalBytes.Load()

	CheckTrafficTotal = utils.FormatTraffic(totalBytes)

	// 总流量 = 订阅文件大小 + 检测流量
	totalTraffic := totalSubSize + totalBytes
	totalTrafficStr := utils.FormatTraffic(totalTraffic)

	slog.Info(fmt.Sprintf("检测消耗流量: %s", CheckTrafficTotal))

	slog.Debug("流量", "UP", UP.Load(), "DOWN", DOWN.Load())

	// 计算检测用时
	SetCheckEndTime(time.Now())
	CheckDuration = time.Since(CheckStartTime)
	// 组级值会被下一组覆盖，先并入轮级累计供全局报告使用（cc-S1）。
	addRoundTraffic(UP.Load(), DOWN.Load(), totalBytes)

	CurrentStepName.Store("生成检测报告")
	// 此处流水线三阶段均已 wg.Wait 收尾、采集协程也已退出后才等它排空，
	// 无在途任务，网络流量均为同步原子计数——不再做固定等待。

	// 仅当本次检测中出现过拥塞，才等本机网络（NAT 连接表 / DNS / 队列）恢复后再保存、上传、通知，
	// 否则紧随其后的请求容易撞上残余拥塞而超时。没出现过拥塞时立即返回，最多等 15s。
	// 传本轮 run 的 ctx 而非 Background：本轮被取消（ForceClose 触发 cancel）时
	// WaitSettled 应立刻收敛返回、不再固定等满 15s；返回值超时仅记日志不阻断收尾（现行为）。
	if !utils.NetGuard.WaitSettled(ctx, 15*time.Second) {
		slog.Debug("WaitSettled 未在限定时间内确认网络恢复（或 ctx 已取消），继续收尾")
	}

	// 1. 深度分析 (利用上一步的成功率进行排序，生成 analysis yaml)
	pc.GenerateAnalysisReport()

	slog.Info("消耗流量统计", "总计", totalTrafficStr, "订阅", totalSubSizeStr, "检测", CheckTrafficTotal)

	// 2. 清理元数据 (删除 sub_url 等字段，防止污染最终配置)
	pc.CleanupMetadata()

	// 手动解除引用
	for i := range proxies {
		proxies[i] = nil
	}

	Bucket.Store(nil)

	CurrentStepName.Store("释放检测内存")

	// 在保存上传之前直接归还内存
	debug.FreeOSMemory()

	// 标记结束
	Checking.Store(false)

	results = pc.results
	historyPool = pc.HistoryPool
	return results, historyPool, nil
}

// startForceCloseWatcher 先派生检测上下文，再在其上启动 ForceClose 监视。
//
// 旧实现先起 goroutine 按引用捕获 ctx/cancel，随后又对同一对变量重新赋值，
// 是对同一变量的无同步读写（数据竞争，-race 可复现）。把派生与监视封在一起后，
// 调用方拿到的是最终上下文，无法再写回，竞争从结构上消失。
func startForceCloseWatcher(parent context.Context, parentCancel context.CancelFunc) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithValue(parent, cancelCtxKey{}, parentCancel))
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if ForceClose.Load() {
					slog.Warn("用户手动结束检测,等待收集结果")
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel
}

// speedStageArgs 组装测速阶段的启动参数。
// download-timeout 取组级生效值：ResolveGroup 已完成「nil 取内置默认、显式值生效」
// 的三态解析，测速本体（platform.CheckSpeed）用的就是 grp.DownloadTimeout；
// 日志与执行必须读同一个值。
func speedStageArgs(grp config.ResolvedGroupConfig) []any {
	return []any{
		"min-speed", grp.MinSpeed,
		"download-timeout", grp.DownloadTimeout,
		"download-mb", grp.DownloadMB,
	}
}

// distributeJobs 分发代理任务
func (pc *ProxyChecker) distributeJobs(proxies []map[string]any, ctx context.Context) {
	defer close(pc.aliveChan)

	concurrency := min(pc.proxyCount, pc.aliveConcurrent)
	var wg sync.WaitGroup

	// 使用原子索引来分发任务
	var proxyIndex atomic.Int64
	proxyIndex.Store(-1) // 初始化为 -1

	// 定义主动 GC 的阈值
	var gcThreshold = config.Current().GCThreshold
	if gcThreshold == 0 {
		gcThreshold = 20000
	}

	// 启动工作协程池
	for range concurrency {
		wg.Go(func() {
			// panic 必须在本层恢复。
			//
			// 这里的任何一次 panic 都会让这个 worker 直接退出、wg 计数不归零，
			// 于是下面 wg.Wait() 永不返回，整轮检测（以及后续各组的串行检测）
			// 永久挂死，只能重启进程。节点数据来自外部订阅源，是不可信输入，
			// 上游平台解析（如 iprisk 的 strings.Split 后取 [1]）一旦遇到格式
			// 变化的响应就会越界 panic——这类故障必须被隔离在单个节点上。
			defer func() {
				if r := recover(); r != nil {
					slog.Error("节点分发 worker 发生 panic，已恢复", "panic", fmt.Sprint(r))
				}
			}()
			for {
				// 原子地获取下一个代理索引
				index := proxyIndex.Add(1)
				if index >= int64(len(proxies)) {
					return // 所有代理都已处理完毕
				}

				if checkCtxDone(ctx) {
					// 收到终止信号，将当前队列未处理的历史节点无伤抢救下来。
					// 先清洗再评分：取消路径绕过了正常入站清洗，若直接评分，
					// 订阅源自带的伪造 history_score 会被采信。故此处先按本实例
					// 令牌清洗（合法历史节点保留原分，伪造分删除走默认 10）。
					if proxies[index] != nil {
						typ := strings.ToLower(fmt.Sprintf("%v", proxies[index]["type"]))
						filtered := typ != "" && typ != "invalid" && pc.grp.MatchesProtocol(typ)
						pc.sanitizeInbound(proxies[index], filtered)
					}
					pc.scoreAndRecycle(proxies[index], "untested", 0, nil)
					proxies[index] = nil
					continue // 这里用 continue 继续消耗数组完成抢救
				}

				mapping := proxies[index]

				// 任务取出后，立即断开源切片的引用
				proxies[index] = nil

				// 入站内部状态清洗（CHECK-01a）：订阅源可伪造 skipped/_state 直通检测，
				// 无条件剥离后仅按本组协议过滤重写本程序自己的标记（顺序不可反）。
				typ := strings.ToLower(fmt.Sprintf("%v", mapping["type"]))
				filtered := typ != "" && typ != "invalid" && pc.grp.MatchesProtocol(typ)
				pc.sanitizeInbound(mapping, filtered)
				if filtered {
					mapping["_state_reason"] = "协议 " + typ + " 在过滤列表内"
				}

				// 周期性强制归还内存
				if index > 0 && index%gcThreshold == 0 {
					go func(currentIdx int64) {
						slog.Debug("已处理 " + strconv.FormatInt(currentIdx, 10) + " 个节点，正在执行主动内存回收...")
						debug.FreeOSMemory()
					}(index)
				}

				// 组级前置代理注入：测活与测速均走此代理
				if pc.grp.Proxy != "" {
					mapping["group_proxy"] = pc.grp.Proxy
				}

				// 协议过滤命中（拉取阶段已打 skipped 标记）：不测活不测速，直接放行落盘。
				// 它不是 alive：不占 SuccessLimit 名额、不计 CountAlive（save 只把
				// _state=alive 写进 all.yaml，analysis_stats 也不把 skipped 当 alive）。
				// 旧实现先占名额再计活，会挤掉真实 alive，且超限的 skipped 进不了
				// all-raw，与 save 的全量保留承诺冲突。现在只在进度里单独计 skipped，
				// 结果无条件投递。
				if skipped, _ := mapping["skipped"].(bool); skipped {
					r := Result{Proxy: mapping}
					pc.pt.CountSkipped()
					// 协议过滤命中不是检测成功：按 untested 处理（历史节点保留原分，
					// 尚未测过的新鲜节点不进历史池），与地区过滤 skipped 同口径。
					pc.scoreAndRecycle(mapping, "untested", 0, &r)
					pc.resultChan <- r
					continue
				}

				// 4A 核心免检直通深层重构：若所属组已关闭连通测活，彻底跳过网络握手，0 网络 I/O 瞬间放行
				// 计数口径与 skipped 直通同一规则：tryIncrementAvailable 成功才 CountAlive，
				// 达限节点不计入 aliveDone/Processed 分母（与正常路径同一语义）。
				if !pc.grp.CheckAlive {
					r := Result{Proxy: mapping}
					// 与 alive/media 交棒同一口径：先占名额（tryIncrementAvailable CAS 达限即返回
					// false 且不自增），达限不计数、不投递；不用“先 Add 再判断后 decrement
					// 回滚”，那会让全局 Available 出现瞬态新值 > Limit 的窗口。
					// 直通分支无 ProxyJob,countedAvail 无席可挂——用本地 counted+defer 闭包
					// 包住投递：panic 时回滚一次名额再 re-panic（外层 worker recover 按既有
					// 纪律吞掉）；投递完成后清 counted，正常路径不重复递减，
					// 达限 try 失败时 counted 当待不会置位——不递减。delivered 防投递后 panic 误减。
					directJob := &ProxyJob{Result: r}
					func() {
						defer func() {
							if rec := recover(); rec != nil {
								pc.rollbackCountedJob(directJob)
								panic(rec)
							}
						}()
						if !directJob.countedAvail.CompareAndSwap(false, true) || !pc.tryIncrementAvailable() {
							directJob.countedAvail.Store(false)
							return
						}
						pc.tryCountAliveTrue(directJob)
						pc.scoreAndRecycle(mapping, "success", 0, &r)
						directJob.deliveredAvail.Store(true)
						pc.resultChan <- r
					}()
					if pc.grp.SuccessLimit > 0 && pc.available.Load() >= pc.grp.SuccessLimit {
						Successlimited.Store(true)
						slog.Warn(fmt.Sprintf("达到成功节点数量限制 %d, 等待剩余任务完成...", pc.grp.SuccessLimit))
						cancelForDirect(ctx)
					}
					continue
				}

				cli := CreateClient(mapping, pc.effectiveTimeout())
				if cli == nil {
					// 创建失败：视为 alive 完成（失败），不进入 speed/media
					pc.pt.CountAlive(false)
					// 底层生成故障视为死节点
					pc.scoreAndRecycle(mapping, "alive_fail", 0, nil)
					continue
				}

				job := &ProxyJob{
					Client: cli,
					Result: Result{Proxy: mapping},
				}
				job.NeedCF = config.Current().DropBadCfNodes ||
					(pc.grp.MediaCheck && needsCF(pc.grp.Platforms))

				// 当 aliveChan 满时会阻塞
				select {
				case pc.aliveChan <- job:
				case <-ctx.Done():
					job.Close()
					return
				}
			}
		})
	}

	// 等待所有工作协程完成
	wg.Wait()
	// 分发结束，再次强制清理（此时 proxies 切片虽然 length 很大，但全是 nil）
	debug.FreeOSMemory()
}

// handleRegionFiltered 处理未通过地区过滤的节点（runAliveStage 的地区过滤分支）：
// 计一次非存活、保留原分数、写 skipped 状态投递明细、关闭资源。
// 抽成方法是为了让测试断言真实分支的副作用，而不是在测试里重抄一遍生产步骤（CC-16）。
func (pc *ProxyChecker) handleRegionFiltered(job *ProxyJob) {
	if job.aliveMarked.CompareAndSwap(false, true) {
		pc.pt.CountAlive(false)
	}
	pc.scoreAndRecycle(job.Result.Proxy, "untested", 0, nil) // 未通过地区过滤，保留原分数
	if job.Result.Proxy != nil {
		job.Result.Proxy["_state"] = "skipped"
		job.Result.Proxy["_state_reason"] = "地区不在允许列表内"
		job.Result.Proxy[utils.NodeStateReasonCodeKey] = utils.NodeSkipReasonRegionFilter
		pc.resultChan <- job.Result
	}
	job.Close()
}

// 测活
func (pc *ProxyChecker) runAliveStage(ctx context.Context, db *maxminddb.Reader) {
	// 根据是否启用测速，延迟关闭下一个阶段的通道。
	if speedON {
		defer close(pc.speedChan)
	} else {
		close(pc.speedChan)
		defer close(pc.mediaChan)
	}

	var wg sync.WaitGroup
	concurrency := pc.aliveConcurrent
	pc.pt.currentStage.Store(0)

	for range concurrency {
		wg.Go(func() {
			// 【修复 2026-11-30】worker 级 panic 恢复。
			//
			// 缺了这层 recover，单个节点的平台解析一旦 panic（第三方包里
			// strings.Split 越界之类），这个 worker 直接崩溃退出、wg 计数不归零，
			// 下面 wg.Wait() 永不返回，整轮检测（以及后续各组串行检测）永久挂死，
			// 只能重启进程。distributeJobs 早就做了同样的恢复并写了大段注释说明必要性，
			// 但真正跑外部解析的 alive/speed/media/platform 四个池反而都没有。
			// 附带：panic 退出还会跳过闸门 Release，让 inflight 泄漏、永久收紧并发。
			defer func() {
				if r := recover(); r != nil {
					slog.Error("alive worker panic，已恢复", "panic", fmt.Sprint(r))
				}
			}()
			for job := range pc.aliveChan {
				func(job *ProxyJob) {
					defer func() {
						if r := recover(); r != nil {
							slog.Error("alive 单任务 panic，已隔离", "panic", fmt.Sprint(r))
							pc.rollbackCountedAvail(job)
							job.Close()
						}
					}()
					acquired := false
					defer func() {
						if acquired {
							utils.NetGuard.Release(utils.GateAlive)
						}
					}()
					if checkCtxDone(ctx) {
						pc.finishAliveFailure(job, "untested") // 取消未测，保留历史分
						return
					}
					// 自适应闸门（net-guard 关闭或网络健康时几乎零开销）：
					// 仅当本机网络真的连不上外网时才收紧同时在途的测活数（最低保留 1/2），恢复后自动加回。
					if !utils.NetGuard.Acquire(ctx, utils.GateAlive) {
						pc.finishAliveFailure(job, "untested") // 未获闸门同样未测，保留历史分
						return
					}
					acquired = true

					// 节点测活
					isAlive := checkAlive(job, ctx)

					// 拥塞期间失败：用有限的预算复核一次，避免把「本来存活」的节点误判为死亡。
					// 不等待网络恢复，只做一次短暂抖动后重测，且预算用尽后不再复核。
					if !isAlive && !checkCtxDone(ctx) && utils.NetGuard.TakeRecheck() {
						slog.Debug("拥塞期间测活失败，复核一次", "Name", job.Client.mProxy.Name())
						select {
						case <-ctx.Done():
						case <-time.After(time.Duration(300+rand.IntN(500)) * time.Millisecond):
						}
						if !checkCtxDone(ctx) {
							isAlive = checkAlive(job, ctx)
						}
					}
					utils.NetGuard.Release(utils.GateAlive)
					acquired = false

					if !isAlive {
						if checkCtxDone(ctx) {
							// 在途测活被取消（达 SuccessLimit 或外部停止）：取消不是节点死亡，
							// 记 untested 保留历史分，与入口取消口径一致。
							pc.finishAliveFailure(job, "untested")
							return
						}
						pc.finishAliveFailure(job, "alive_fail") // 失败打分扣除
						return // 不进入 speed/media
					}

					// CF 过滤
					if job.NeedCF {
						ok, loc, ip := checkCloudflareSafe(ctx, job.Client.Client, nil)
						job.IsCfAccessible, job.CfLoc, job.CfIP = ok, loc, ip
						if config.Current().DropBadCfNodes && !job.IsCfAccessible {
							if checkCtxDone(ctx) {
								// CF 检查途中被取消：同样不是节点故障，记 untested。
								pc.finishAliveFailure(job, "untested")
								return
							}
							pc.finishAliveFailure(job, "alive_fail") // 视为故障
							return
						}
					}

					// 地区过滤
					if job.checkJobLocationSafe(pc.grp, db, ctx, nil) == locNotAllowed {
						pc.handleRegionFiltered(job)
						return
					}
					// 查询失败（locQueryFailed）按存活放行：网络抖动不惩罚真存活节点。

					// 统一计数规则：tryIncrementAvailable 成功（占名额）时 CountAlive(true)
					// 恰一次，无论 speedON 与否。测活通过即在此占名额并计活，
					// 测速成功分支不再重复 tryIncrement。达限失败不计数、走 abandon 回收。
					// 已计 job 若交棒取消，abandonJob 凭 aliveCounted 同步回滚活计数与名额。
					if job.countedAvail.CompareAndSwap(false, true) {
						if !pc.tryIncrementAvailable() {
							job.countedAvail.Store(false)
							pc.abandonJob(job, "达到成功节点数量限制", pendingAbandonStage(speedON))
							return
						}
						pc.tryCountAliveTrue(job)
					}

					// 流转
					if speedON {
						select {
						case pc.speedChan <- job:
						case <-ctx.Done():
							pc.abandonJob(job, "交棒到测速阶段时检测取消", abandonStageSpeed)
						}
					} else {
						select {
						case pc.mediaChan <- job:
						case <-ctx.Done():
							pc.abandonJob(job, "交棒到媒体阶段时检测取消", abandonStageMedia)
						}
					}
				}(job)
			}
		})
	}
	wg.Wait()

	// alive 阶段闭合：分阶段算法据此确定下一阶段规模
	pc.pt.FinishAliveStage()
}

// 测速
func (pc *ProxyChecker) runSpeedStage(ctx context.Context, cancel context.CancelFunc) {
	if !speedON {
		return
	}
	defer close(pc.mediaChan)

	// 确保达到成功节点数量限制的日志只输出一次
	var stopOnce sync.Once

	var wg sync.WaitGroup
	concurrency := pc.speedConcurrent

	for range concurrency {
		wg.Go(func() {
			// 【修复 2026-11-30】同 alive 池：worker 级 panic 恢复，防止整轮检测挂死。
			defer func() {
				if r := recover(); r != nil {
					slog.Error("speed worker panic，已恢复", "panic", fmt.Sprint(r))
				}
			}()
			for job := range pc.speedChan {
				func(job *ProxyJob) {
					defer func() {
						if r := recover(); r != nil {
							slog.Error("speed 单任务 panic，已隔离", "panic", fmt.Sprint(r))
							pc.rollbackCountedAvail(job)
							job.Close()
						}
					}()
					acquired := false
					defer func() {
						if acquired {
							utils.NetGuard.Release(utils.GateSpeed)
						}
					}()
					if checkCtxDone(ctx) {
						pc.abandonJob(job, "测速阶段取消丢弃", abandonStageSpeed)
						return
					}
					// 测速闸门：本机网络拥塞时收紧同时下载的节点数（网络健康时不阻塞）
					if !utils.NetGuard.Acquire(ctx, utils.GateSpeed) {
						pc.abandonJob(job, "测速闸门未获许可，丢弃", abandonStageSpeed)
						return
					}
					acquired = true
					getBytes := func() uint64 { return job.Client.BytesRead.Load() }
					// 直接用组级生效值：ResolveGroup 已完成「nil 继承全局、显式 0 保留」
					// 的三态解析。这里若再按 <= 0 回退全局，会把用户显式填的 0
					// （意图「本组不额外等待」）静默改回全局值，与 config 层口径冲突。
					downloadTimeout := pc.grp.DownloadTimeout
					speed, _, err := platform.CheckSpeed(ctx, job.Client.Client, getBytes, pc.grp.SpeedTestURL, downloadTimeout, pc.grp.DownloadMB)
					utils.NetGuard.Release(utils.GateSpeed)
					acquired = false
					if checkCtxDone(ctx) {
						// 在途测速被取消：CheckSpeed 因 ctx 取消失败返回 err 时，
						// 不能当成「速度不达标」写成 slow 并投递——那会把取消误报成慢速节点。
						pc.abandonJob(job, "测速阶段检测取消", abandonStageSpeed)
						return
					}
					success := err == nil && speed >= pc.grp.MinSpeed
					if job.speedMarked.CompareAndSwap(false, true) {
						pc.pt.CountSpeed(success)
						// 名额与活计数已在测活阶段统一占位（tryCountAliveTrue），
						// 本处不再重复 tryIncrement；未占名额（理论兜底）才在此补占。
						if success && !job.countedAvail.Load() {
							if job.countedAvail.CompareAndSwap(false, true) && !pc.tryIncrementAvailable() {
								job.countedAvail.Store(false)
								pc.abandonJob(job, "达到成功节点数量限制", abandonStageMedia)
								return
							}
							pc.tryCountAliveTrue(job)
						}
					}
					if !success {
						// slow 分母语义：slow 不占 SuccessLimit 成功名额。测速前已统一占名额并计活，
						// 判慢入 results 前先 rollbackCountedJob 释放名额与活计数，
						// 使 available/aliveDone 与 alive 型 results 一致；slow 仍入 collector 供明细。
						pc.rollbackCountedJob(job)
						pc.scoreAndRecycle(job.Result.Proxy, "speed_fail", 0, nil) // 失败打分扣除
						// 速度不达标不再直接丢弃：标记 _state=slow 后仍送入 collector，
						// 由上层决定「软禁用」而不是消失——用户调整 min-speed 后即可恢复。
						// 注意 scoreAndRecycle 已经先执行，历史池逻辑与改动前完全一致。
						// slow 保留原名：不调 updateProxyName，节点明细页靠 raw_name/slow_reason 区分。
						if job.Result.Proxy != nil {
							job.Result.Proxy["_state"] = "slow"
							job.Result.Proxy["_state_reason"] = "速度低于门槛"
							job.Result.Speed = speed
							pc.resultChan <- job.Result
						}
						job.Close()
						return
					}
					job.Speed = speed

					// SuccessLimit 是「最多」不是「恰好」：达限只表示不再放行新节点。
					// 此处 cancel 后，已占名额的在途任务经 abandonJob 成对回滚（名额与
					// 活计数），最终可用数可能低于该上限（例如上限 100、实收 94）。
					// 文案因此写「取消剩余任务、在途结果回收」，不能写「等待完成」。
					if pc.grp.SuccessLimit > 0 && pc.available.Load() >= pc.grp.SuccessLimit {
						stopOnce.Do(func() {
							Successlimited.Store(true)
							var msg string
							if mediaON {
								if speedON {
									msg = "达到成功节点数量限制 " +
										strconv.Itoa(int(pc.grp.SuccessLimit)) +
										", 已取消剩余任务；在途测速与媒体检测结果回收中（上限为最多值，不是恰好值）..."
								} else {
									msg = "达到成功节点数量限制 " +
										strconv.Itoa(int(pc.grp.SuccessLimit)) +
										", 已取消剩余任务；在途媒体检测结果回收中（上限为最多值，不是恰好值）..."
								}
							} else {
								if speedON {
									msg = "达到成功节点数量限制 " +
										strconv.Itoa(int(pc.grp.SuccessLimit)) +
										", 已取消剩余任务；在途测速与节点重命名结果回收中（上限为最多值，不是恰好值）..."
								} else {
									msg = "达到成功节点数量限制 " +
										strconv.Itoa(int(pc.grp.SuccessLimit)) +
										", 已取消剩余任务；节点重命名收尾中（上限为最多值，不是恰好值）..."
								}
							}
							slog.Warn(msg)
							cancel()
						})
					}

					// 流转：与 alive 阶段保持一致，用 select 响应取消。
					// 裸发送在媒体闸门被 NetGuard 长期压制时会卡住发送方，
					// 导致本轮收尾被无谓延迟。
					select {
					case pc.mediaChan <- job:
					case <-ctx.Done():
						// 测速成功已在上方 incrementAvailable，此处 abandon 必须配对递减。
						pc.abandonJob(job, "交棒到媒体阶段时检测取消", abandonStageMedia)
					}
				}(job)
			}
		})
	}
	wg.Wait()

	// speed 阶段闭合：分阶段算法据此确定媒体阶段规模
	pc.pt.FinishSpeedStage()
}

// 流媒体检测 + 收集结果
func (pc *ProxyChecker) runMediaStageAndCollect(db *maxminddb.Reader, ctx context.Context, cancel context.CancelFunc) {
	var wg sync.WaitGroup
	// resultChan 已在 run() 启动各阶段之前创建（见那里的注释）：
	// distributeJobs 的直通路径会直接向它发送，必须保证它在所有 goroutine
	// 启动前就已就绪，否则会撞上 nil channel 永久阻塞。

	// 设置成功数量限制
	var stopOnce sync.Once

	// 收集结果
	var collectorWg sync.WaitGroup
	collectorWg.Go(func() {
		pc.collectResults()
	})

	// 启动 workers（确保 collector 已启动以避免阻塞在无缓冲时）
	concurrency := pc.mediaConcurrent
	for range concurrency {
		wg.Go(func() {
			// 【修复 2026-11-30】同 alive 池：worker 级 panic 恢复。
			// 媒体阶段调用 platform.CheckIPRisk / proxyutils.GetProxyCountry 等
			// 解析外部 HTTP 响应的代码，是 panic 风险最高的一层。
			defer func() {
				if r := recover(); r != nil {
					slog.Error("media worker panic，已恢复", "panic", fmt.Sprint(r))
				}
			}()
			for job := range pc.mediaChan {
				func(job *ProxyJob) {
					defer func() {
						if r := recover(); r != nil {
							slog.Error("media 单任务 panic，已隔离", "panic", fmt.Sprint(r))
							pc.rollbackCountedAvail(job)
							job.Close()
						}
					}()
					if !speedON {
						// 只在没开启测速时接受媒体检测停止信号
						// 丢弃结果
						if checkCtxDone(ctx) {
							// 免测速路已在交棒成功后 incrementAvailable，此处丢弃必须配对递减。
							pc.abandonJob(job, "媒体阶段取消丢弃", abandonStageMedia)
							return
						}

						// 设置成功数量限制
						if pc.grp.SuccessLimit > 0 && pc.available.Load() >= pc.grp.SuccessLimit {
							stopOnce.Do(func() {
								Successlimited.Store(true)
								if mediaON {
									Successlimited.Store(true)
									slog.Warn(fmt.Sprintf("达到成功节点数量限制 %d, 等待媒体检测任务完成...", pc.grp.SuccessLimit))
									slog.Warn("测活模式将丢弃多余结果")
								} else {
									Successlimited.Store(true)
									slog.Warn(fmt.Sprintf("达到成功节点数量限制 %d, 等待节点重命名任务完成...", pc.grp.SuccessLimit))
									slog.Warn("测活模式将丢弃多余结果")
								}

								cancel()
							})
						}
					}

					if mediaON && !checkCtxDone(ctx) {
						pc.mediaCheck(job, db, ctx)
					}

					// 投递前复查取消：与 alive/speed 交棒同一口径——ctx 已取消走
					// abandonJob 配对递减回收，不投递。否则取消后入队 job 仍改名投递，
					// 报告 Total 会超过 SuccessLimit，而 save 侧 all.yaml 按 SuccessLimit 截断，两边对不上。
					// abandonJob 的 CAS 防重复递减，此处与入口 CountMedia 口径一致。
					if checkCtxDone(ctx) {
						pc.abandonJob(job, "媒体阶段取消丢弃", abandonStageMedia)
						return
					}

					pc.updateProxyName(&job.Result, job.Client, job.Speed, db, job.CfLoc, job.CfIP, ctx)

					// 改名过程可能发位置/ISP 查询（最长秒级），取消可能落在这段窗口里。
					// 与入口、投递前两次复查同口径：取消走 abandon、不投递，
					// 否则取消后仍投递成功结果，可用数会超过 SuccessLimit。
					if checkCtxDone(ctx) {
						pc.abandonJob(job, "节点改名阶段检测取消", abandonStageMedia)
						return
					}

					// 记录节点下载速度
					job.Result.Speed = job.Speed

					// 成功节点打分并入池
					pc.scoreAndRecycle(job.Result.Proxy, "success", job.Speed, &job.Result)

					// 将结果发送到 collector：deliveredAvail 须在 send 前置位，
					// 消除「send 后 Store 前 panic」窗口里回滚误减名额的竞态。
					// 残余风险：send 本身阻塞时若上游先 panic，cancel 信号随 send
					// 返回（裸 send 无 select），该 job 已标记交付不再回滚 ——
					// 窗口从「发送后到 Store」收窄到「send 开始前」，可接受。
					// ponytail: send 前置位而非 select-send，与既有裸 send 纪律一致不另起改造。
					job.deliveredAvail.Store(true)
					pc.resultChan <- job.Result

					if job.mediaMarked.CompareAndSwap(false, true) {
						pc.pt.CountMedia()
					}

					job.Close()
				}(job)
			}
		})
	}

	// 等待所有 worker 完成，再关闭 pc.resultChan，让 collector 退出
	wg.Wait()
	close(pc.resultChan)
	collectorWg.Wait()

	// 最后一次刷新并返回收集结果
	pc.pt.refresh()
	ProcessResults.Store(true)
}

// drainResultChan 在 collector 失效后启动排空：把尚在途的发送丢弃到 channel 关闭，
// 防止发送方（裸 send）永久阻塞。丢弃的结果本就救不回来，整轮的可用性已受影响，
// 但进程必须能收尾——close(resultChan) 在 wg.Wait 之后，排空协程随之退出。
func (pc *ProxyChecker) drainResultChan() {
	go func() {
		for range pc.resultChan {
		}
	}()
}

// collectResults 收集检测结果
// 入口 recover 与既有 worker 恢复纪律一致：裸发送（836/845/1003/1123/1259）本身
// 在 collector 持续排空时不卡死（两遍复核证伪死锁，close 在 wg.Wait 之后），
// 此处只防收集协程自身 panic 导致消费者死亡后集体卡死，不做全量 select 改造。
// 内层逐条 recover：单条目 panic 只丢该条，协程继续排空后续投递；
// 外层 recover 保留为最后兜底——若内层也失效，外层恢复后启动 drainResultChan
// 丢弃在途发送至 channel 关闭，run 收尾不被卡死。
func (pc *ProxyChecker) collectResults() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("结果收集协程 panic，已恢复", "panic", fmt.Sprint(r))
			pc.drainResultChan()
		}
	}()
	for result := range pc.resultChan {
		if collectOuterHook != nil {
			collectOuterHook(result)
		}
		func(r Result) {
			defer func() {
				if rec := recover(); rec != nil {
					slog.Error("结果收集单条目 panic，已隔离丢弃该条", "panic", fmt.Sprint(rec))
				}
			}()
			if collectPanicHook != nil {
				collectPanicHook(r)
			}
			pc.results = append(pc.results, r)
		}(result)
	}
}

// collectPanicHook 仅供测试注入单条目 panic，验证内层 recover 后续投递仍被排空。
// collectOuterHook 置于条目处理外层，供测试触发外层 recover→drain 路径。
// 生产均恒为 nil；测试负责在 inline 清理时复位。
var collectPanicHook func(Result)
var collectOuterHook func(Result)

// checkCloudflareSafe 隔离 CheckCloudflare 的 panic：单节点异常只判该节点，
// 不让 worker 退出（照 checkAlive 模式）。
// fn 为 nil 时用真实的 platform.CheckCloudflareCtx，测试用它注入 panic 函数。
// 生产调用走 Ctx 版并把本轮 ctx 透传，不再经无 ctx 旧包装串行重连
// （CheckCloudflareCtx 内部退避已 ctx 感知，父取消立即收敛）。
func checkCloudflareSafe(ctx context.Context, client *http.Client, fn func(context.Context, *http.Client) (bool, string, string)) (ok bool, loc, ip string) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Cloudflare 检测 panic，该节点判为不可达", "panic", fmt.Sprint(r))
			ok, loc, ip = false, "", ""
		}
	}()
	if fn != nil {
		return fn(ctx, client)
	}
	return platform.CheckCloudflareCtx(ctx, client)
}

// locVerdict 地区过滤三态：通过 / 不在允许列表 / 查询失败。
// 查询失败与不在名单绝不能混为一态（CHECK-04）：前者放行，后者才软禁用。
type locVerdict int

const (
	locPass locVerdict = iota
	locNotAllowed
	locQueryFailed
)

// sanitizeInbound 以本实例随机令牌清洗单个节点（分发正常与取消路径共用）。
func (pc *ProxyChecker) sanitizeInbound(m map[string]any, filtered bool) {
	sanitizeInboundStateForChecker(pc, m, filtered)
}

// sanitizeInboundState 剥离入站节点伪造的内部状态键，再按本组协议过滤写入本程序标记。
// 调用点须在 distributeJobs 的 skipped 判定与组 Proxy 合法注入（group_proxy）之前，
// 否则伪造值会被当成本程序标记使用。
func sanitizeInboundStateForChecker(pc *ProxyChecker, m map[string]any, filtered bool) {
	token := ""
	if pc != nil {
		token = pc.trustedHistoryToken
	}
	sanitizeInboundStateToken(m, filtered, token)
}

func sanitizeInboundState(m map[string]any, filtered bool) {
	sanitizeInboundStateToken(m, filtered, "")
}

func sanitizeInboundStateToken(m map[string]any, filtered bool, trustedToken string) {
	delete(m, "_state")
	delete(m, "_state_reason")
	delete(m, utils.NodeStateReasonCodeKey)
	delete(m, "skipped")
	// 来源凭据恒先删：订阅源自带的同名键不得把新鲜节点伪装成历史节点。
	delete(m, historySourceKey)
	// 入站可伪造并直读的内部键：
	// history_score 被 scoreAndRecycle 直读计入历史池，伪造顶格分会污染评分；
	// group_proxy 在组未配 Proxy 时经 CreateClient 被选作拨号器，伪造等于未授权任意代理；
	// raw_name 仅在缺失时才回填，伪造值会被保留并顶替真实原始名回填 name。
	// 例外：标记值等于本实例随机令牌，才保留 history_score/raw_name（本机历史池
	// merge 时以该实例令牌打标）。订阅源自带 bool_true、空串或猜测值一律不命中；
	// 令牌每实例随机，源端无法预知。标记恒删，不往下流；通过校验的改写为
	// historySourceKey（同令牌），供 scoreAndRecycle 判定来源后立即消费。
	tokenVal, _ := m[trustedHistoryKey].(string)
	trusted := trustedToken != "" && tokenVal == trustedToken
	delete(m, trustedHistoryKey)
	delete(m, "group_proxy")
	if trusted {
		m[historySourceKey] = trustedToken
	} else {
		delete(m, "history_score")
		delete(m, "raw_name")
	}
	// sub_url 不删：上游 group_fetch 已无条件覆写为本组拉取 URL，伪造值在第一遍
	// 不存活，故不宣称主漏洞；此处删了会误杀拉取层写入的合法 sub_url，
	// 破坏流量归属与报告分组。本函数只删 history_score/group_proxy/raw_name 三键。
	if filtered {
		m["skipped"] = true
		m["_state"] = "skipped"
		m["_state_reason"] = "协议在过滤列表内"
		m[utils.NodeStateReasonCodeKey] = utils.NodeSkipReasonProtocolFilter
	}
}

// fallbackEmptyName 块模式空名兜底：raw_name → 组名，保留 index 占位符。
func fallbackEmptyName(name, rawName, groupName string) string {
	if strings.TrimSpace(strings.ReplaceAll(name, config.NameIndexPlaceholder, "")) != "" {
		return name
	}
	hasIndex := strings.Contains(name, config.NameIndexPlaceholder)
	fb := strings.TrimSpace(rawName)
	if fb == "" {
		fb = strings.TrimSpace(groupName)
	}
	if fb == "" {
		return name
	}
	if hasIndex {
		return fb + config.NameIndexPlaceholder
	}
	return fb
}

// checkJobLocationSafe 隔离 GetProxyCountry 的 panic：panic 按查询失败放行。
// fn 为 nil 时用真实的 checkJobLocation（其内部调 GetProxyCountry）。
func (job *ProxyJob) checkJobLocationSafe(grp config.ResolvedGroupConfig, db *maxminddb.Reader, ctx context.Context, fn func(*ProxyJob, config.ResolvedGroupConfig, *maxminddb.Reader, context.Context) locVerdict) (verdict locVerdict) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("节点位置查询 panic，按查询失败放行", "panic", fmt.Sprint(r))
			verdict = locQueryFailed
		}
	}()
	if fn != nil {
		return fn(job, grp, db, ctx)
	}
	return job.checkJobLocation(grp, db, ctx)
}

// checkAlive 使用谷歌服务执行基本的存活检测。
func checkAlive(job *ProxyJob, ctx context.Context) (alive bool) {
	// 【修复 2026-12-01】单个节点测活时 panic 必须就地隔离。
	//
	// 实际执行在这里的是 platform.CheckAliveWithFallback → 底层 mihomo 的
	// 协议实现（vless / hysteria2 / ss 等），节点字段来自外部订阅源、不可信。
	// 上游解析一旦遇到超预期的结构就会 panic。
	//
	// 为什么在这里加而不是在 worker 循环外层：defer 是函数级的，
	// 写在 goroutine 顶层意味着 panic 后那个 goroutine 直接退出，
	// 后续 job 再没人处理（aliveChan 容量只有 aliveConcurrent*1.2，
	// 很快填满，distributeJobs 会卡在发送那一支直到 ctx 被取消）。
	// 收在这一层，panic 只让**这一个节点**判死，worker 继续读 channel。
	//
	// 判死而不是跳过：与既有的 alive_fail 语义一致 —— 测不出存活就当它不可用。
	defer func() {
		if r := recover(); r != nil {
			slog.Error("测活过程中 panic，该节点判为不可用", "panic", fmt.Sprint(r))
			alive = false
		}
	}()

	// 【修复 2026-11-12】测活综合判断：gstatic 不通时回退 Cloudflare 端点，
	// 避免容器内无法访问 Google 导致所有节点误判死亡（实测 0 可用根因）。
	//
	// 注意用 `=` 而不是 `:=`：alive 是命名返回值，`:=` 在存在同名返回值时
	// 行为容易看错（虽然此处 err 是新变量、按 Go 规则不会遮蔽 alive，
	// 但显式赋值更不容易被后来的人读错）。
	var err error
	alive, err = platform.CheckAliveWithFallback(job.Client.Client, ctx)
	if err == nil && alive {
		return true
	}
	slog.Debug("测活出错", "Name", job.Client.mProxy.Name(), "error", err)
	return false
}

// needsCF 判断所选的媒体检测平台是否需要Cloudflare访问权限。
func needsCF(platforms []string) bool {
	for _, p := range platforms {
		if p == "openai" || p == "x" {
			return true
		}
	}
	return false
}

// ipriskBudgetSegments 返回 iprisk 单许可的最坏串行请求数：
// GetProxyCountry 的 MeAPI 重试 max(1, sub-urls-retry) 轮 + 主客户端 1 轮，
// 加上 withRetry 包裹的 CheckIPRisk 最多 MediaCheckMaxRetries 轮（每轮 1 请求）。
// 默认配置 3 时为 3+1+3=7 段；配置 6 时为 10 段（旧的固定公式只够覆盖到 N≤5）。
func ipriskBudgetSegments(subURLsRetry int) int {
	return max(1, subURLsRetry) + 1 + MediaCheckMaxRetries
}

// mediaGateSerialSegments 是单许可最坏串行请求总数，取全平台最大值：
// disney 固定 MediaCheckMaxRetries×serialRequestsPerAttempt 段，
// iprisk 为 ipriskBudgetSegments(N) 段（N 来自配置，默认 3）。
func mediaGateSerialSegments(subURLsRetry int) int {
	return max(MediaCheckMaxRetries*serialRequestsPerAttempt, ipriskBudgetSegments(subURLsRetry))
}

// mediaGateBudget 按最坏占用核算排队预算：
// timeout×mediaGateSerialSegments(N)（每次请求最坏耗时 × 串行请求总数） +
// (MaxRetries-1)×60s（重试间等待，Retry-After 每段封顶 60s，MaxRetries=3
// 时两段即 120s）。
// 串行数取全平台最大值而不是固定值：disney 单次尝试串行 3 段，iprisk 整条
// 许可最坏 max(1,N)+4 段且随 sub-urls-retry 增长（N=6 时需 10t+120s）。
// 许可持有者可能占满这一总时长，预算须覆盖它，否则排队者被饿死；
// 子 ctx 与父 ctx 交集，等待受父取消与本预算双重约束。
// 这是公平性下界而非精确上界：GetAnalyzed/ISP 联网判定每轮可能发多次请求
// （多源竞速与补查），实际串行段数可高于公式估值。多波排队
// （acquireMediaGateWithBudget）只延迟获证、不丢结果，估值偏低不影响正确性。
func mediaGateBudget(mediaTimeoutSec, subURLsRetry int) time.Duration {
	if mediaTimeoutSec <= 0 {
		mediaTimeoutSec = 10
	}
	waits := MediaCheckMaxRetries - 1
	if waits < 0 {
		waits = 0
	}
	return time.Duration(mediaTimeoutSec)*time.Second*time.Duration(mediaGateSerialSegments(subURLsRetry)) +
		time.Duration(waits)*60*time.Second
}

// gateSkipSummaryText 把媒体闸门跳过计数并入既有拥塞摘要文本；无跳过时原样返回。
// 挂在 run 收尾的 NetGuard Summary 之后输出（不新造 _state / 新报告字段）。
func (pc *ProxyChecker) gateSkipSummaryText(base string, intervened bool) (string, bool) {
	n := pc.mediaGateSkipCount()
	if n <= 0 {
		return base, intervened
	}
	seg := fmt.Sprintf("媒体闸门排队预算耗尽跳过 %d 项", n)
	if base == "" {
		return seg, true
	}
	return base + "；" + seg, true
}

// acquireMediaGateWithBudget 多波排队获取媒体许可：每波以 budget 为预算 Acquire，
// 父 ctx 未取消则继续下一波（Acquire 阻塞排队）；仅父 ctx 取消时记 skip 并返回 false。
// 本助手直测锁循环/计数语义（TestMediaGateMultiWaveNotStarved）；mediaCheck 必须调
// acquireMediaGate 由 TestMediaGateWiringAST 断言（删 1716 调用改裸 Acquire 即红）。
// budget 由 mediaGateBudget 核算（公式已单测），本函数只决定循环/计数语义。
func (pc *ProxyChecker) acquireMediaGateWithBudget(ctx context.Context, plat string, budget time.Duration) bool {
	if budget <= 0 {
		budget = time.Second
	}
	for {
		// 父 ctx 已死绝不获证：闸门关闭（capacity=0）与快速路径均不看 ctx，
		// 底层仍会返回 true，故须在此拦截（全包跑时闸门可能不限容）。
		if ctx.Err() != nil {
			pc.noteMediaGateSkip(plat)
			return false
		}
		gateCtx, gateCancel := context.WithTimeout(ctx, budget)
		acquired := utils.NetGuard.Acquire(gateCtx, utils.GateMedia)
		gateCancel()
		if acquired {
			// 获证与父 ctx 取消竞态：归还许可后按取消处理（false 表示未获证，
			// 调用方不得 Release；不限容时 Release 为 no-op，同样安全）。
			if ctx.Err() != nil {
				utils.NetGuard.Release(utils.GateMedia)
				pc.noteMediaGateSkip(plat)
				return false
			}
			return true
		}
		// 单波预算耗尽但父 ctx 仍活：继续下一波排队（多波 FIFO 接续）。
	}
}

// mediaGateBudgetFromConfig 按当前配置的 sub-urls-retry 核算预算；
// 配置未加载时按 0 处理（iprisk 下限 max(1,0)=1，预算仍为默认 9t+120s）。
func mediaGateBudgetFromConfig(mediaTimeoutSec int) time.Duration {
	retry := 0
	if config.Current() != nil {
		retry = config.Current().SubUrlsReTry
	}
	return mediaGateBudget(mediaTimeoutSec, retry)
}

// acquireMediaGate 生产入口：预算按最坏持有核算（mediaGateBudgetFromConfig）。
func (pc *ProxyChecker) acquireMediaGate(ctx context.Context, plat string, mediaTimeoutSec int) bool {
	return pc.acquireMediaGateWithBudget(ctx, plat, mediaGateBudgetFromConfig(mediaTimeoutSec))
}

// noteMediaGateSkip 记录媒体闸门排队预算耗尽跳过（打日志 + 计数），不静默吞。
func (pc *ProxyChecker) noteMediaGateSkip(plat string) {
	if pc != nil {
		pc.mediaGateSkipped.Add(1)
	}
	slog.Debug("媒体闸门排队预算耗尽，跳过该平台检测", "platform", plat)
}

// mediaGateSkipCount 返回本轮媒体闸门跳过计数（挂在 ProxyChecker 上，无新 _state）。
func (pc *ProxyChecker) mediaGateSkipCount() int64 {
	if pc == nil {
		return 0
	}
	return pc.mediaGateSkipped.Load()
}

// mediaCheck 并发检测所有媒体解锁平台
func (pc *ProxyChecker) mediaCheck(job *ProxyJob, db *maxminddb.Reader, ctx context.Context) {
	// 直接用组级生效值（ResolveGroup 已按三态解析，含「显式 0 保留」）。
	// 只有解析结果确实为 0 时，才退到 10 秒的最终兜底。
	mediaTimeout := pc.grp.MediaCheckTimeout
	if mediaTimeout <= 0 {
		mediaTimeout = 10
	}

	mediaClient := &http.Client{
		Transport: job.Client.Transport,
		Timeout:   time.Duration(mediaTimeout) * time.Second,
	}

	plats := pc.grp.Platforms

	// 若同时检测 youtube 或 gemini，提前获取 Google 国家码供两者共享，避免重复请求
	needGoogleCountry := false
	for _, p := range plats {
		if p == "youtube" || p == "gemini" {
			needGoogleCountry = true
			break
		}
	}
	if needGoogleCountry {
		if country, err := platform.GetGoogleCountry(ctx, mediaClient); err == nil && country != "" {
			job.GoogleCountry = country
		}
	}

	var wg sync.WaitGroup
	for _, plat := range plats {
		wg.Go(func() {
			// 【修复 2026-11-30】平台检测是最外层的外部解析入口，必须自恢复，
			// 否则单节点 panic 会让 wg.Wait() 永不返回。
			defer func() {
				if r := recover(); r != nil {
					slog.Error("platform worker panic，已恢复", "platform", plat, "panic", fmt.Sprint(r))
				}
			}()
			// 媒体闸门多波排队：见 acquireMediaGate（per-attempt 预算由
			// mediaGateBudget 按全平台最大串行数核算，父 ctx 未取消循环重
			// Acquire，仅取消记 skip）。持许可期 Retry-After 等待不变。
			if !pc.acquireMediaGate(ctx, plat, mediaTimeout) {
				return
			}
			defer utils.NetGuard.Release(utils.GateMedia)
			checkOnePlatform(job, plat, mediaClient, db, ctx)
		})
	}
	wg.Wait()
}

// applyOpenAIResult 按子检测已得布尔写 OpenAI 标签（r8checkplat-8）。
//
// 子检测 err 时仍按已有 clientOK/cookiesOK 写标签，不因一侧 err 整项丢弃：
// 例如 client 侧 429 回 (false, ErrRetryableStatus)，但 cookies 侧已拿到
// true 时仍应记 OpenaiWeb。仅当两侧都未拿到正向证据且 err 非 nil 时
// 无结论（不写标签），与原 break 语义等价。
// 抽成纯函数是为了能单测 err 与布尔的四种组合，不依赖整轮 mediaCheck。
func applyOpenAIResult(job *ProxyJob, cookiesOK, clientOK bool, err error) {
	if err != nil && !clientOK && !cookiesOK {
		return
	}
	if clientOK && cookiesOK {
		job.Result.Openai = true
	} else if clientOK || cookiesOK {
		job.Result.OpenaiWeb = true
	}
}

// mediaCheck 根据平台类型分发到相应的检测函数。
func checkOnePlatform(job *ProxyJob, plat string, mediaClient *http.Client, db *maxminddb.Reader, ctx context.Context) {
	switch plat {
	case "x":
		if job.NeedCF && !job.IsCfAccessible {
			break
		}
		var ok bool
		err := withRetry(ctx, func() error {
			var e error
			var cur bool
			cur, e = platform.CheckX(ctx, mediaClient)
			ok = mergeRetryBool(ok, cur, e)
			return e
		})
		_ = err
		job.Result.X = ok
	case "openai":
		if job.NeedCF && !job.IsCfAccessible {
			break
		}
		var cookiesOK, clientOK bool
		err := withRetry(ctx, func() error {
			var e error
			var cCookies, cClient bool
			cCookies, cClient, e = platform.CheckOpenAI(ctx, mediaClient)
			cookiesOK = mergeRetryBool(cookiesOK, cCookies, e)
			clientOK = mergeRetryBool(clientOK, cClient, e)
			return e
		})
		// 子检测 err 时仍按已有 clientOK/cookiesOK 写标签，不因一侧 err
		// 整项丢弃（r8checkplat-8），见 applyOpenAIResult。
		applyOpenAIResult(job, cookiesOK, clientOK, err)
	case "copilot":
		if job.NeedCF && !job.IsCfAccessible {
			break
		}
		var homeOK, apiOK bool
		err := withRetry(ctx, func() error {
			var e error
			var cHome, cAPI bool
			cHome, cAPI, e = platform.CheckCopilot(ctx, mediaClient)
			homeOK = mergeRetryBool(homeOK, cHome, e)
			apiOK = mergeRetryBool(apiOK, cAPI, e)
			return e
		})
		_ = err
		job.Result.Copilot, job.Result.CopilotAPI = homeOK, apiOK
	case "netflix":
		var ok bool
		withRetry(ctx, func() error { //nolint:errcheck
			var e error
			ok, e = platform.CheckNetflix(ctx, mediaClient)
			return e
		})
		if ok {
			job.Result.Netflix = true
		}
	case "disney":
		var ok bool
		withRetry(ctx, func() error { //nolint:errcheck
			var e error
			ok, e = platform.CheckDisney(ctx, mediaClient)
			return e
		})
		if ok {
			job.Result.Disney = true
		}
	case "youtube":
		var ytRaw string
		withRetry(ctx, func() error { //nolint:errcheck
			var e error
			ytRaw, e = platform.CheckYoutube(ctx, mediaClient)
			return e
		})

		// 分离地区码和 Premium 标记
		// ytRaw 可能是: "US" / "US⁻" / "⁻" / "CN" / ""
		ytRegion := strings.TrimSuffix(ytRaw, "⁻")
		ytNoPremium := strings.HasSuffix(ytRaw, "⁻")

		// 地区判定以 YouTube 实测为准；YouTube 无结论时不拿 GoogleCountry 冒充，留空无标签。
		if ytRegion != "" && ytRegion != "CN" && job.GoogleCountry != "" && ytRegion != job.GoogleCountry {
			slog.Debug("YouTube地区与Google策略页不一致，以YouTube实测为准",
				"youtube", ytRegion, "google_policy", job.GoogleCountry)
		}
		job.Result.Youtube = resolveYoutubeRegion(ytRegion, job.GoogleCountry)

		// Premium 标记附加在最终地区码上
		if job.Result.Youtube != "" && ytNoPremium {
			job.Result.Youtube += "⁻"
		}

	case "gemini":
		// 主路径：含特征码，可识别 Normal/Blocked/Suspect 三种状态
		var status platform.GeminiStatus
		err := withRetry(ctx, func() error {
			var e error
			status, e = platform.CheckGemini(ctx, mediaClient)
			return e
		})

		switch {
		case err == nil && status.Region != "":
			// 完全成功
			job.Result.Gemini = status
		case errors.Is(err, platform.ErrGeminiRegionBlocked):
			// 451 确定性地区封锁：与 bot 检测同走 CheckGeminiByCountry 降级，
			// 只区分 Normal/Blocked（无法识别 Suspect）。GoogleCountry 为空则不设结论。
			if job.GoogleCountry != "" {
				job.Result.Gemini = platform.CheckGeminiByCountry(job.GoogleCountry)
				slog.Debug("Gemini 451 地区封锁，降级判断", "country", job.GoogleCountry)
			}
		case errors.Is(err, platform.ErrGeminiBotDetected):
			// bot 拦截：不代表地区封锁，降级判断
			// 只能区分 Normal/Blocked，无法识别 Suspect
			if job.GoogleCountry != "" {
				job.Result.Gemini = platform.CheckGeminiByCountry(job.GoogleCountry)
				slog.Debug("Gemini被bot检测拦截，降级判断", "country", job.GoogleCountry)
			}
		case err != nil:
			// 真正的网络错误，不可达，不设置结果
			slog.Debug("Gemini不可达", "error", err)
		default:
			// err==nil 但 Region 为空：页面结构变化，无法解析
			slog.Debug("Gemini响应正常但未解析到地区")
		}
	case "tiktok":
		var region string
		withRetry(ctx, func() error { //nolint:errcheck
			var e error
			region, e = platform.CheckTikTok(ctx, mediaClient)
			return e
		})
		if region != "" {
			job.Result.TikTok = region
		}
	case "iprisk":
		// 如果已有 IP，就直接用，不再调用 GetProxyCountry
		if job.Result.IP == "" {
			// iprisk 分支只关心 IP，不需要 ISP 类型标签
			country, ip, countryCodeTag, ispTag, _ := proxyutils.GetProxyCountry(mediaClient, db, ctx, job.CfLoc, job.CfIP, false)
			if ip == "" {
				break
			}
			job.Result.IP = ip
			job.Result.Country = country
			job.Result.CountryCodeTag = countryCodeTag
			job.Result.ISPTag = ispTag
		}
		var risk string
		err := withRetry(ctx, func() error {
			var e error
			risk, e = platform.CheckIPRisk(ctx, mediaClient, job.Result.IP)
			return e
		})
		if err == nil {
			job.Result.IPRisk = risk
		} else {
			// 失败的可能性高，所以放上日志
			slog.Debug("查询IP风险失败", "error", err)
		}
	}
}

// nameBlockContext 是按块拼装节点名所需的全部输入。
// 抽成结构体是为了让拼装逻辑可单测：不依赖 ProxyChecker、不查网络，
// 纯函数式地把「块列表 + 数据」变成名字。
type nameBlockContext struct {
	grp         config.ResolvedGroupConfig
	blocks      []config.NameBlock
	separator   string
	country     string // 两字母国家码
	countryTag  string // 位置角标
	enhancedTag bool   // 是否让国家块带角标（开关作用于 country 块）
	groupName   string
	rawName     string
	speed       int
	ispTag      string
	res         *Result  // 平台标签的判据都在这里
	platforms   []string // 平台配置清单，按此顺序出标签
}

// countryTagSuffix 把位置角标（如 HK² / HK⁻¹ / HK¹⁺）转成挂在国家段后的上标尾缀。
// 角标以两位 ASCII 国家码开头时去掉国家码只留上标；没有该前缀时原样返回。
func countryTagSuffix(tag string) string {
	t := strings.TrimSpace(tag)
	if t == "" {
		return ""
	}
	isLetter := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
	}
	if len(t) >= 2 && isLetter(t[0]) && isLetter(t[1]) {
		return strings.TrimSpace(t[2:])
	}
	return t
}

// buildNameFromBlocks 按块顺序拼装节点名。
//
// 关键点：index 块在拼装阶段只放占位符，真实序号由 save 层按块位置回填。
// 这样序号永远落在用户给它排的位置上，而不是被追加到整串名字末尾。
//
// 空块（取不到值时）直接跳过且不产生分隔符——否则缺角标/缺速度的节点会
// 得到 `mtf||NF` 这种带连续分隔符的脏名字。
func buildNameFromBlocks(c nameBlockContext) string {
	segments := make([]string, 0, len(c.blocks)+2)
	// joinSegments 把某段接到名字里。index 块不走这里——它是「接在上一段后面」的，
	// 见下方 NameBlockIndex 分支。
	joinSegments := func(seg string) {
		if seg = strings.TrimSpace(seg); seg != "" {
			segments = append(segments, seg)
		}
	}
	for _, b := range c.blocks {
		switch b.Type {
		case config.NameBlockCountry:
			display := strings.TrimSpace(proxyutils.CountryDisplay(c.country))
			// 角标不再单独占块：开关打开时直接接在国家段尾部（如 🇭🇰 香港²）。
			// 国家取不到值时 display 为空，角标自然也不会孤立输出。
			if display != "" && c.enhancedTag {
				display += countryTagSuffix(c.countryTag)
			}
			joinSegments(display)
			continue
		case config.NameBlockCountryTag:
			// 旧独立角标块已并入 country 块，运行时归一后不会出现；即便出现也忽略。
		case config.NameBlockGroupName:
			joinSegments(c.groupName)
		case config.NameBlockRawName:
			joinSegments(c.rawName)
		case config.NameBlockSpeed:
			joinSegments(speedLabel(c.speed))
		case config.NameBlockPlatform:
			// 旧聚合平台块（兼容未迁移配置）：按当前平台清单输出全部标签。
			// X 标签的判据要看「当前已拼好的名字」，所以必须按现场前缀算。
			prefix := strings.Join(segments, c.separator)
			for _, p := range platformTagsFor(c.platforms, c.res, prefix) {
				joinSegments(p)
			}
		default:
			// 厂商独立平台块：只输出该厂商自己的标签，检测清单也已由
			// config.ResolveGroup 收敛为块内厂商，删除块即不再检测与打标。
			if vendor, ok := config.NameBlockPlatformVendor(b.Type); ok {
				prefix := strings.Join(segments, c.separator)
				for _, p := range platformTagsFor([]string{vendor}, c.res, prefix) {
					joinSegments(p)
				}
			}
		case config.NameBlockISP:
			joinSegments(c.ispTag)
		case config.NameBlockIndex:
			// 序号接在上一段后面，用短横线连接（mtf-1），不是独立的一段。
			// 这么定是为了与 RenameDuplicateNodes 的既有 -N 规则保持同一形态，
			// 也让「mtf 组 + 序号 + 免费A」得到 mtf-1|免费A 而不是 mtf|1|免费A。
			//
			// 序号值在拼装阶段未知（取决于整组有多少同形态节点），
			// 所以先写成占位符贴在上一段尾部，由 save 层回填。
			if len(segments) > 0 {
				segments[len(segments)-1] += config.NameIndexPlaceholder
			} else {
				// 序号排在第一位时没有可贴的上一段，占位符自成一段
				segments = append(segments, config.NameIndexPlaceholder)
			}
		case config.NameBlockCustom:
			joinSegments(b.Text)
		}
	}
	return fallbackEmptyName(strings.Join(segments, c.separator), c.rawName, c.groupName)
}

// speedLabel 把 KB/s 为单位的测速结果格式化成节点名里的速度标签。
func speedLabel(speed int) string {
	if speed <= 0 {
		return ""
	}
	if speed < 100 {
		return strconv.Itoa(speed) + "KB/s"
	}
	return strconv.FormatFloat(float64(speed)/1024, 'f', 1, 64) + "MB/s"
}

// GeminiTag 把 Gemini 检测状态转成节点名标签。五态：
// 空 Region → ""；Blocked → ""（明确封锁不打标）；
// Suspect → "GMˀ"；Normal → "GM"（EU 时 "GM⁻"，与节点地区不一致时拼 "-REGION"）。
// 抽出供 platform 包测试共用同一实现，删测试复刻。
func GeminiTag(g platform.GeminiStatus, nodeCountry string) string {
	if g.Region == "" {
		return ""
	}
	switch g.Access {
	case platform.AccessBlocked:
		return ""
	case platform.AccessSuspect:
		return "GMˀ"
	default:
		tag := "GM"
		if g.IsEU {
			tag = "GM⁻"
		}
		if !strings.EqualFold(g.Region, nodeCountry) {
			tag = tag + "-" + g.Region
		}
		return tag
	}
}

// platformTagsFor 按配置顺序算出本次检测命中的平台标签。
//
// 抽成独立函数的原因：旧的标签拼接与新的块拼装都要用它，
// 两份等价实现迟早会漂移（旧代码里 X 标签还要看当前 name 是否已带封锁标记）。
// baseName 就是这个判据的输入——它必须是「已经算好基础名」的那个字符串。
func platformTagsFor(platforms []string, res *Result, baseName string) []string {
	tags := make([]string, 0, len(platforms))
	for _, plat := range platforms {
		switch plat {
		case "openai":
			if res.Openai {
				tags = append(tags, "GPT⁺")
			} else if res.OpenaiWeb {
				tags = append(tags, "GPT")
			}
		case "copilot":
			if res.Copilot && res.CopilotAPI {
				tags = append(tags, "CP")
			} else if res.Copilot {
				tags = append(tags, "CP⁻")
			}
		case "x":
			if res.X && !strings.Contains(baseName, "⁻¹") && !proxyutils.ContainsPirateFlag(baseName) {
				tags = append(tags, "X")
			}
		case "netflix":
			if res.Netflix {
				tags = append(tags, "NF")
			}
		case "disney":
			if res.Disney {
				tags = append(tags, "D+")
			}
		case "youtube":
			yt := res.Youtube
			if yt == "" {
				// 不可达或封锁，无标签
				continue
			}
			// 分离地区和 Premium 标记
			region := strings.TrimSuffix(yt, "⁻")
			noPremium := strings.HasSuffix(yt, "⁻")
			// 地区为空或 CN 无结论，不产标签
			if region == "" || strings.EqualFold(region, "CN") {
				continue
			}
			tag := "YT"
			if !strings.EqualFold(region, res.Country) {
				tag = "YT-" + region
			}
			// Premium 标记附加在最终地区码上，不能被地区后缀覆盖丢失
			if noPremium {
				tag += "⁻"
			}
			tags = append(tags, tag)
		case "gemini":
			if tag := GeminiTag(res.Gemini, res.Country); tag != "" {
				tags = append(tags, tag)
			}
		case "iprisk":
			if res.IPRisk != "" {
				tags = append(tags, res.IPRisk)
			}
		case "tiktok":
			if res.TikTok != "" {
				// 只有TikTok地区和节点位置不一致时才添加TikTok地区
				if !strings.EqualFold(res.Country, res.TikTok) {
					tags = append(tags, "TK-"+res.TikTok)
				} else {
					tags = append(tags, "TK")
				}
			}
		}
	}
	return tags
}

// locInfoQuery 是位置查询的间接引用：生产恒为 proxyutils.GetProxyCountryWithMode，
// 测试可替换它以计数而不发起任何网络请求。
var locInfoQuery = proxyutils.GetProxyCountryWithMode

// updateProxyName 更新代理名称
func (pc *ProxyChecker) updateProxyName(res *Result, httpClient *ProxyClient, speed int, db *maxminddb.Reader, cfLoc string, cfIP string, jctx context.Context) {
	// 【修复 2026-12-01】panic 就地隔离。
	//
	// 本函数内部会调 proxyutils.GetProxyCountry（外部 HTTP + 第三方解析）、
	// platform.CheckIPRisk 等，节点字段来自外部订阅源、不可信。
	// media worker 的循环体在调用它时没有函数级 recover（只有 goroutine 顶层的，
	// 那层捕获后 worker 就退出、剩余 job 无人处理）。
	//
	// 收在这一层：panic 只让**这个节点**的名字更新失败（名字保持原名），
	// worker 继续处理后续 job。名字没改总比整轮检测作废好。
	defer func() {
		if r := recover(); r != nil {
			slog.Error("节点改名过程中 panic，已隔离（该节点保留原名）", "panic", fmt.Sprint(r))
		}
	}()

	// 先保存原始名：重命名会覆盖 name 字段，而前端「节点明细」需要展示
	// 「这个节点原本叫什么」（含机场自定义的 |标签 后缀），
	// 否则用户看到 mtf-1 完全不知道它原来对应哪个节点。
	if orig, ok := res.Proxy["name"].(string); ok && orig != "" {
		if _, exists := res.Proxy["raw_name"]; !exists {
			res.Proxy["raw_name"] = orig
		}
	}

	// 位置信息（国家/地区码/ISP 类型）按需获取：
	// 重命名需要它，ISP 类型打标需要它，流媒体标签也要用它判断「节点地区 vs 解锁地区」
	// 是否一致（不一致才加地区后缀）。三者任一开启就查一次，否则 res.Country 恒空，
	// YT/GM/TK 标签会因 `region != ""` 而恒带地区后缀。
	// 位置信息查询触发条件：只有真正需要国家/地区码的选项才查。
	// - ISPCheck：ISP 标签需要
	// - MediaCheck：流媒体标签需要判断「节点地区 vs 解锁地区」
	// - EnhancedTag：国旗+角标需要位置码（唯一消费它的改名分支）
	// UnifyName / NodePrefix 纯本地拼串，不需要位置——不查，省一次网络往返。
	// 注意 EnhancedTag && !UnifyName：UnifyName 优先于 EnhancedTag，
	// 走到 EnhancedTag 分支时 UnifyName 必为 false。
	// 生效块列表只解析一次：EffectiveNameBlocks 每次调用都会新建切片并逐块过滤，
	// 本函数有两处消费（位置查询触发判断、块模式拼装），不要重复调用。
	blocks := pc.grp.EffectiveNameBlocks()

	// 块列表只扫一次，同时得出两个结论：是否需要位置信息、
	// 以及是否存在会消费角标的国家块。
	hasCountryBlock := false
	blocksNeedLoc := false
	for _, b := range blocks {
		switch b.Type {
		case config.NameBlockCountry:
			hasCountryBlock = true
			blocksNeedLoc = true
		case config.NameBlockCountryTag, config.NameBlockISP:
			blocksNeedLoc = true
		}
	}
	needLocInfo := pc.grp.ISPCheck || pc.grp.MediaCheck ||
		(pc.grp.EnhancedTag && !pc.grp.UnifyName) || blocksNeedLoc
	// enhancedTagConsumed 表示角标是否真的会出现在最终名字里：
	//   - 块模式：角标只在 country 块内、且 EnhancedTag 开启时输出；
	//   - 旧 switch：UnifyName 优先于 EnhancedTag，两者都开时走统一命名，不消费角标。
	enhancedTagConsumed := pc.grp.EnhancedTag &&
		((len(blocks) > 0 && hasCountryBlock) || (len(blocks) == 0 && !pc.grp.UnifyName))
	// 【修复 2026-12-13】原条件 `needLocInfo && res.Country == ""` 会让
	// 「国家已从上一阶段（位置过滤）拿到、但 ISP 标签还是空」的节点整体跳过查询，
	// 于是 ISPCheck 开着却始终不出 ISP 标签。
	// 触发条件改为「国家或 ISP 标签缺失即再查」。
	//
	// 【修复 2026-12-20】ISP 标签只在 ISPCheck 开启时才可能被填上：
	// ISPModeOf(false, ...) 恒为 off，finalizeAnalysis 随即把 ispTag 清空。
	// 因此 ISP 关闭时不再拿恒为空的 res.ISPTag 当缺失依据，避免白白重查。
	//
	// 【修复 2026-12-20 补查】但 finalizeAnalysis 只清 ispTag，不碰角标：
	// ISP 关闭时它仍会返回 countryCodeTag。所以「角标会被消费」时仍要补查，
	// 例如配置了 node-loc 的节点在位置过滤阶段只拿到 Country、角标为空，
	// 而 EnhancedTag 会把角标拼进名字。第三项只在 enhancedTagConsumed 时为真，
	// ISP 开启时原有的两项触发条件保持不变。
	if needLocInfo && (res.Country == "" ||
		(pc.grp.ISPCheck && res.ISPTag == "") ||
		(enhancedTagConsumed && res.CountryCodeTag == "")) {
		// 直接用组级生效值（三态解析已在 ResolveGroup 完成）。
		locTimeout := pc.grp.MediaCheckTimeout
		if locTimeout <= 0 {
			locTimeout = 10
		}
		renameClient := &http.Client{
			Transport: httpClient.Transport,
			Timeout:   time.Duration(locTimeout) * time.Second,
		}

		country, _, countryCodeTag, ispTag, _ := locInfoQuery(renameClient, db, jctx, cfLoc, cfIP, pc.grp.ISPCheck, pc.grp.ISPMode)
		// 只补缺失项：本函数进入时可能已从位置过滤阶段拿到了国家/角标，
		// 用本次结果无条件覆盖会把已知信息抹成空（新查询在超时下可能无返回）。
		if res.Country == "" {
			res.Country = country
		}
		if res.CountryCodeTag == "" {
			res.CountryCodeTag = countryCodeTag
		}
		if res.ISPTag == "" {
			res.ISPTag = ispTag
		}
	}

	// 原始名局部捕获：纯前缀分支（NodePrefix）不改名、只加前缀时使用。
	// raw_name 已在上方保存，这里避免重复从 map 读取。
	origName, _ := res.Proxy["name"].(string)

	// 块拼装：配置了 name-blocks 就完全交给它决定名字形态，
	// 下面那套旧的 switch + 顺序 append 一行都不再执行（也不调 Rename，
	// 那个函数有全局计数器副作用，块模式下不该被触发）。
	// 这样「有块」与「无块」是互斥的两种模式，不会互相污染。
	if len(blocks) > 0 {
		built := buildNameFromBlocks(nameBlockContext{
			grp:         pc.grp,
			blocks:      blocks,
			separator:   pc.grp.EffectiveSeparator(),
			country:     res.Country,
			countryTag:  res.CountryCodeTag,
			enhancedTag: pc.grp.EnhancedTag,
			groupName:   pc.grp.Name,
			rawName:     origName,
			speed:       speed,
			ispTag:      res.ISPTag,
			res:         res,
			platforms:   pc.grp.Platforms,
		})
		rawSaved, _ := res.Proxy["raw_name"].(string)
		res.Proxy["name"] = fallbackEmptyName(built, rawSaved, pc.grp.Name)
		return
	}

	// 节点重命名：各子项独立生效，无总开关（已移除 RenameNode 大开关）。
	// 优先级：UnifyName > EnhancedTag > NodePrefix。全部关闭 = 保持原始名。
	// 注意：免检路径与协议过滤路径绕过本函数，因此这几个子项对它们本就零生效。
	//
	// 【改命名规则必须同步前端预览】
	// WebUI 抽屉「命名与打标」分区里有一张实时预览卡片，复刻的就是下面这个 switch
	// 加后面的标签拼接（速度/平台/后缀/ISP）。实现见
	// frontend/src/views/groups/namingPreview.ts 的 baseName / previewNodeNames。
	// 只改后端不改前端，预览会开始显示与实际落盘不一致的名字。
	// 反过来，预览是纯函数、不参与检测，所以它算错不会污染产物——但会骗人。
	switch {
	case pc.grp.UnifyName:
		// 统一命名：同组所有节点用同一个基础名，序号交给 RenameDuplicateNodes 自动追加。
		// 结果形如 mtf、mtf-1、mtf-2…… 整齐、可预测。
		// 与 EnhancedTag 的区别：统一命名丢弃国家/角标，只留基础名。
		base := strings.TrimSpace(pc.grp.NodePrefix)
		if base == "" {
			base = strings.TrimSpace(pc.grp.Name)
		}
		res.Proxy["name"] = base
	case pc.grp.EnhancedTag:
		// 国旗 + 国家角标 + 序号（唯一消费位置码的分支）。
		// 位置取不到时维持现有行为：Rename("","",true) → 🏴‍☠_N
		res.Proxy["name"] = strings.TrimSpace(pc.grp.NodePrefix) +
			proxyutils.Rename(res.Country, res.CountryCodeTag, true)
	case strings.TrimSpace(pc.grp.NodePrefix) != "":
		// 纯前缀：不改名、不查位置，仅在原始名前加前缀。
		res.Proxy["name"] = strings.TrimSpace(pc.grp.NodePrefix) + origName
	}

	name := ""
	if v, ok := res.Proxy["name"].(string); ok {
		name = strings.TrimSpace(v)
	}

	var tags []string
	// 速度标签
	if pc.grp.CheckSpeed && speed > 0 {
		name = reStripSpeedTag.ReplaceAllString(name, "")
		tags = append(tags, speedLabel(speed))
	}

	if pc.grp.MediaCheck {
		// 移除旧标签
		name = reStripMediaTag.ReplaceAllString(name, "")
	}

	// 平台标签（按用户配置顺序）
	platformTags := platformTagsFor(pc.grp.Platforms, res, name)
	// 旧路径：平台标签紧跟速度标签之后追加
	tags = append(tags, platformTags...)

	// 节点名后缀：统一命名时不追加。
	// 统一命名的目标就是「名字整齐」，再拼 |来源标签 就失去意义了；
	// 后缀是独立配置项（suffix），与来源归属无关，留空即不加。
	if !pc.grp.UnifyName {
		if s := strings.TrimSpace(pc.grp.Suffix); s != "" {
			tags = append(tags, s)
		}
	}

	// 运营商标签
	if pc.grp.ISPCheck {
		if res.ISPTag != "" {
			tags = append(tags, res.ISPTag)
		}
	}

	// 将所有标记添加到名称中
	if len(tags) > 0 {
		name += "|" + strings.Join(tags, "|")
	}

	res.Proxy["name"] = name
}

type ProxyClient struct {
	*http.Client
	baseTransport *http.Transport
	BytesRead     atomic.Uint64
	BytesWritten  atomic.Uint64
	ctx           context.Context
	cancel        context.CancelFunc
	mProxy        constant.Proxy

	// conns 记录该客户端建立的所有底层连接。
	// CloseIdleConnections 只能关闭「空闲」连接，仍在使用/被遗弃的连接会一直挂着
	// （表现为连接数居高不下、路由器连接表被占满），因此 Close 时统一强制关闭。
	conns sync.Map // map[*countingConn]struct{}
}

// effectiveTimeout 返回本组生效的连接超时（毫秒）。
// 组级 Timeout <= 0 时统一取默认值 GroupDefaultTimeout；
// 全局 Config.Timeout 已废弃，不再作为回退来源。
func (pc *ProxyChecker) effectiveTimeout() int {
	if pc.grp.Timeout > 0 {
		return pc.grp.Timeout
	}
	return config.GroupDefaultTimeout
}

// CreateClient 创建独立的代理客户端。
// timeoutMS 为该组生效的连接超时（毫秒），由调用方用 effectiveTimeout 计算后传入，
// 使组级 timeout 真正作用于 dial 与 client 两级。
func CreateClient(mapping map[string]any, timeoutMS int) (client *ProxyClient) {
	// 捕获 panic，防止由于底层库解析畸形节点导致整个程序崩溃
	defer func() {
		if r := recover(); r != nil {
			name, _ := mapping["name"].(string)
			slog.Debug("底层mihomo创建代理Client时发生Panic，已自动丢弃该畸形节点", "name", name, "panic", r)
			client = nil // 发生panic时，向外层返回 nil
		}
	}()

	pc := &ProxyClient{}

	// 【安全修复 2026-11-30】节点 server 的私网拦截必须在这里做，不能只靠 baseTransport 的 DialContext。
	//
	// 原因：baseTransport.DialContext 收到的 addr 是 **HTTP 请求目标**
	// （gstatic.com:443 / cp.cloudflare.com:443 这类固定公网地址），
	// 而节点自己的 server 由 mihomo 内部（vless/shadowsocks/hysteria2 等协议实现）
	// 拨它自己的 addr，与 pc.baseTransport 无关。
	// 因此原先只在 DialContext 里检查 isForbiddenDialTarget 的做法，
	// 检查的是 gstatic.com —— 恒通过，allow-private-targets 开关自加入以来从未生效。
	//
	// 恶意订阅源返回 {server: 127.0.0.1, port: 6379} 时，mihomo 会直拨 127.0.0.1:6379，
	// TCP 握手成功即证明端口可达，检测结果里的「存活/超时」本身就是内网扫描输出。
	//
	// 在 adapter.ParseProxy 之前拦截，一处覆盖全部协议与两种拨号模式（直连 / 组代理）。
	//
	// 注意：这里只是快速失败。预检解析与真正拨号时的解析是两次，之间存在
	// DNS rebinding 窗口，真正的拦截与「只拨校验过的 IP」在拨号点的
	// guardedDialer（dialguard.go）里完成。
	if !config.Current().AllowPrivateTargets {
		if srv, ok := mapping["server"].(string); ok && strings.TrimSpace(srv) != "" {
			if isForbiddenDialTarget(srv) {
				name, _ := mapping["name"].(string)
				slog.Warn("拒绝检测指向本机/内网的节点（如属自建内网节点请开启 allow-private-targets）",
					"server", srv, "name", name)
				return nil
			}
		}
	}

	var err error

	// 拨号点守卫：无论是否配置组代理都注入 guardedDialer。
	// 内层是组前置代理（配了）或普通直连；外层在真正拨号前解析一次并校验，
	// 随后只拨校验过的 IP（走代理也传 IP，代理不再二次解析），
	// 堵住「预检解析公网、拨号再解析成私网」的 rebinding 窗口。
	var innerDialer dialTargetDialer = &directDialer{}
	if groupProxy, ok := mapping["group_proxy"].(string); ok && strings.TrimSpace(groupProxy) != "" {
		if groupDialer, dialErr := NewGroupProxyDialer(groupProxy); dialErr == nil && groupDialer != nil {
			innerDialer = groupDialer
		} else {
			slog.Warn("组前置代理地址无效，回退直连（拨号守卫仍然生效）", "proxy", groupProxy, "error", dialErr)
		}
	}
	pc.mProxy, err = adapter.ParseProxy(mapping, adapter.WithDialerForAPI(&guardedDialer{
		inner:  innerDialer,
		lookup: lookupHostAddrs,
	}))

	if err != nil {
		slog.Debug("底层mihomo创建代理Client失败", "error", err)
		return nil
	}

	// 初始化全局控制 Context
	pc.ctx, pc.cancel = context.WithCancel(context.Background())
	// 捕获 ctx 用于闭包，防止 pc 指针后续变化（防御性，避免某次测试出现的nil指针错误）
	clientCtx := pc.ctx

	networkLimitDefault := true

	baseTransport := &http.Transport{
		DialContext: func(reqCtx context.Context, network, addr string) (net.Conn, error) {
			// 【修复 2026-11-12】拨号+握手用 ctx 硬超时（默认 15s，可被后续拨号更快返回覆盖），
			// 防止 mProxy 内部 uTLS 握手 socket 读永久阻塞（大规模检测卡死根因）。
			// 注意：不在此处给连接设永久 deadline——连接会被 http.Transport 复用做后续请求，
			// 绝对 deadline 会误杀正常复用（测活+测速都走同一 transport）。
			dialTimeout := 15 * time.Second
			if cfgTmo := timeoutMS; cfgTmo > 0 {
				dialTimeout = time.Duration(cfgTmo) * time.Millisecond
			}
			mergedCtx, mergedCancel := context.WithTimeout(reqCtx, dialTimeout)

			// 使用 context.AfterFunc 监听全局 clientCtx
			// 当 clientCtx (ProxyClient) 被关闭时，立即调用 mergedCancel
			stop := context.AfterFunc(clientCtx, func() {
				mergedCancel()
			})

			// 资源清理
			// 无论拨号成功还是失败，函数返回时：
			// 1. mergedCancel(): 释放 mergedCtx 资源
			// 2. stop(): 注销监听器（cancel 幂等，顺序无实际影响）
			defer mergedCancel()
			defer stop()

			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			var u16Port uint16
			if port, err := strconv.ParseUint(portStr, 10, 16); err == nil {
				u16Port = uint16(port)
			}

			// SSRF 防护：拒绝拨向本机/内网/链路本地地址。
			//
			// 拨号目标由节点数据的 server 字段决定，而节点来自外部订阅源，
			// 是不可信数据。没有这道拦截时，一个恶意订阅源只要返回
			// 「server 指向 127.0.0.1:6379 / 10.x.x.x:5432 / 192.168.x.x:22」
			// 的节点列表，就能借检测流程做内网端口扫描：
			// 检测结果里的「存活/超时」本身就是扫描输出。
			//
			// 拉取侧（proxy/fetch.go 的 guardDialer）早已有同等防护，
			// 这里补齐连接侧，两侧口径一致。
			// 自建内网中转节点可通过 allow-private-targets: true 放行。
			if !config.Current().AllowPrivateTargets {
				if isForbiddenDialTarget(host) {
					return nil, fmt.Errorf("拒绝连接到本机/内网地址: %s（如属自建内网节点请开启 allow-private-targets）", host)
				}
			}

			// 使用合并后的 ctx 进行拨号
			rawConn, err := pc.mProxy.DialContext(mergedCtx, &constant.Metadata{
				Host:    host,
				DstPort: u16Port,
			})
			if err != nil {
				return nil, err
			}

			cc := &countingConn{
				Conn:         rawConn,
				readCounter:  &pc.BytesRead,
				writeCounter: &pc.BytesWritten,
				networkLimit: networkLimitDefault,
			}
			cc.onClose = func() { pc.conns.Delete(cc) }
			pc.conns.Store(cc, struct{}{})

			// 拨号期间客户端已被关闭：立即回收，避免 Close 之后才建立成功的连接泄漏
			if clientCtx.Err() != nil {
				_ = cc.Close()
				return nil, clientCtx.Err()
			}
			return cc, nil
		},
		ForceAttemptHTTP2:   true, // 强制尝试 HTTP/2 协议
		DisableKeepAlives:   false,
		Proxy:               nil,
		IdleConnTimeout:     5 * time.Second,
		MaxIdleConnsPerHost: 5,
	}

	pc.baseTransport = baseTransport
	pc.Client = &http.Client{
		Timeout:   time.Duration(timeoutMS) * time.Millisecond,
		Transport: baseTransport,
	}

	// xhttp/splithttp 禁用外层 H2：防止双层 H2 冲突导致 DATA after END_STREAM
	if network, ok := mapping["network"].(string); ok &&
		(network == "xhttp" || network == "splithttp") {
		baseTransport.ForceAttemptHTTP2 = false
	}

	return pc
}

// Close 关闭客户端，释放所有资源
func (pc *ProxyClient) Close() {
	// 防御性检查：防止对 nil 指针调用 Close
	if pc == nil {
		return
	}

	// 发送取消信号
	// 这会立即触发 CreateClient 中 context.AfterFunc 注册的回调，
	// 从而中断所有正在进行的 Dial 过程。
	if pc.cancel != nil {
		pc.cancel()
	}

	// 强制关闭所有仍未关闭的底层连接（sync.Map 允许在 Range 中删除）
	pc.conns.Range(func(k, _ any) bool {
		if cc, ok := k.(*countingConn); ok {
			_ = cc.Close()
		}
		return true
	})

	// 关闭mihomo代理实例
	if pc.mProxy != nil {
		if err := pc.mProxy.Close(); err != nil {
			slog.Error("关闭代理实例失败", "err", err)
		}
	}

	// 关闭 HTTP 连接池
	if pc.Client != nil {
		pc.CloseIdleConnections()
	}

	// 流量统计
	bytesRead := pc.BytesRead.Load()
	bytesWritten := pc.BytesWritten.Load()
	if bytesRead > 0 {
		DOWN.Add(bytesRead)
		TotalBytes.Add(bytesRead)
	}
	if bytesWritten > 0 {
		UP.Add(bytesWritten)
		TotalBytes.Add(bytesWritten)
	}
}

// countingConn 包裹 net.Conn，在网络连接层统计读/写字节数。
type countingConn struct {
	net.Conn
	readCounter  *atomic.Uint64
	writeCounter *atomic.Uint64
	networkLimit bool

	onClose   func() // 关闭时从 ProxyClient.conns 中注销
	closeOnce sync.Once
}

// Close 关闭连接并从所属客户端的连接表中注销（幂等）
func (c *countingConn) Close() error {
	c.closeOnce.Do(func() {
		if c.onClose != nil {
			c.onClose()
		}
	})
	return c.Conn.Close()
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.readCounter.Add(uint64(n))
		// 在连接层消耗 token
		if b := Bucket.Load(); b != nil && c.networkLimit {
			b.Wait(int64(n))
		}
	}
	return n, err
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 {
		c.writeCounter.Add(uint64(n))
	}
	return n, err
}

type abandonStage int

const (
	abandonStageSpeed abandonStage = iota
	abandonStageMedia
)

// pendingAbandonStage 返回节点被回收时本应进入的下一阶段：
// 测速开启时它正要交棒给测速，补计测速进度；否则补计媒体进度。
// 旧实现在 alive 阶段无条件按 media 补计，speedON 时测速分母少一个、
// 媒体分母多一个，进度条永远差一格。
func pendingAbandonStage(speedON bool) abandonStage {
	if speedON {
		return abandonStageSpeed
	}
	return abandonStageMedia
}

// tryCountAliveTrue 在占名额成功后计 CountAlive(true) 恰一次（aliveCounted 旗防重复）。
func (pc *ProxyChecker) tryCountAliveTrue(job *ProxyJob) bool {
	if job == nil || pc == nil || pc.pt == nil {
		return false
	}
	if !job.aliveCounted.CompareAndSwap(false, true) {
		return false
	}
	// aliveMarked 与 aliveCounted 同步：死亡路径已用 aliveMarked 计过 false 的，
	// 此处为成功路径新旗（此前成功路径未置 aliveMarked），不冲突。
	job.aliveMarked.CompareAndSwap(false, true)
	pc.pt.CountAlive(true)
	return true
}

// rollbackCountedJob 统一回滚已占名额 job 的三件套（available + aliveCounted 旗 +
// CountAlive 活计数），三者同旗 CAS 配对，任何路径只回滚一次。
// 语义：slow 不占成功名额——测速判慢后入 results（_state=slow）前先经本助手回滚，
// 使 available/aliveDone 与 alive 型 results 分母一致（slow 在 results 中但不计名额）。
// 已投递（deliveredAvail=true）的 job 已进 collector/results，此时回滚会造成
// available<results，故直接返回不回滚（投递与计数无法原子整体，此为已知残余）。
func (pc *ProxyChecker) rollbackCountedJob(job *ProxyJob) {
	if job == nil || pc == nil || job.deliveredAvail.Load() {
		return
	}
	if !job.countedAvail.CompareAndSwap(true, false) {
		return
	}
	pc.decrementAvailable()
	if job.aliveCounted.CompareAndSwap(true, false) && pc.pt != nil {
		pc.pt.RollbackAliveSuccess()
	}
}

// rollbackCountedAvail 单任务 panic 收尾的旧名保留（接线断言依赖此名），
// 内部委托 rollbackCountedJob 统一回滚。
func (pc *ProxyChecker) rollbackCountedAvail(job *ProxyJob) {
	pc.rollbackCountedJob(job)
}

// finishAliveFailure 收尾「尚未占名额、尚未投递」的 alive 阶段未通过节点。
//
// 固定三步：CAS 标记后计一次非存活（保证 aliveMarked 至多计一次）、按 scoreState
// 打分回收、关闭连接。scoreState 只能是 "untested"（取消/未获闸门/未测，保留历史分）
// 或 "alive_fail"（测活失败或 CF 不合格，扣分）——scoreAndRecycle 对两者扣分不同，
// 不能合并成一个字符串。调用方自己负责 return：本函数只收尾，不改控制流。
//
// 本函数只覆盖「占名额之前」的丢弃；handleRegionFiltered（还要投递 skipped）、
// abandonJob（已占名额要回滚、可能要补阶段计数）各有语义，不走这里。
func (pc *ProxyChecker) finishAliveFailure(job *ProxyJob, scoreState string) {
	if job.aliveMarked.CompareAndSwap(false, true) {
		pc.pt.CountAlive(false)
	}
	pc.scoreAndRecycle(job.Result.Proxy, scoreState, 0, nil)
	job.Close()
}

// abandonJob 统一处理阶段间交棒被取消时的收尾，按待补阶段配对计数。
func (pc *ProxyChecker) abandonJob(job *ProxyJob, reason string, stage abandonStage) {
	if job == nil {
		return
	}
	slog.Debug("交棒取消，回收节点", "reason", reason, "stage", stage)
	switch stage {
	case abandonStageSpeed:
		if job.speedMarked.CompareAndSwap(false, true) {
			pc.pt.CountSpeed(false)
		}
	case abandonStageMedia:
		if job.mediaMarked.CompareAndSwap(false, true) {
			pc.pt.CountMedia()
		}
	}
	pc.rollbackCountedJob(job)
	if job.Result.Proxy != nil {
		pc.scoreAndRecycle(job.Result.Proxy, "untested", 0, nil)
	}
	job.Close()
}

// 工具函数
// incrementAvailable 原子自增可用计数：直接用 Add 返回值判定是否达上限，
// 避免“先发后计再 Load 比对”的非原子窗口被并发 worker 同时穿过导致超量，
// 也避免交棒成功后才计数时上限判断滞后一拍。
// 返回自增后的值；limit<=0 表示不限量，恒返回新值。
func (pc *ProxyChecker) incrementAvailable() int32 {
	n := pc.available.Add(1)
	Available.Add(1)
	return n
}

// tryIncrementAvailable 在未达 SuccessLimit 时才计数，达限返回 false 且不计数。
// Job 的 countedAvail 须由调用方在返回 true 时自行 CAS 置位。
func (pc *ProxyChecker) tryIncrementAvailable() bool {
	if pc.grp.SuccessLimit > 0 {
		for {
			cur := pc.available.Load()
			if cur >= pc.grp.SuccessLimit {
				return false
			}
			if pc.available.CompareAndSwap(cur, cur+1) {
				Available.Add(1)
				return true
			}
		}
	}
	pc.incrementAvailable()
	return true
}

// resolveYoutubeRegion 判定 YouTube 地区码：以 YouTube 实测为准。
// ytRegion 为空或 CN（封锁）时返回空，不拿 googleCountry 兜底冒充。
func resolveYoutubeRegion(ytRegion, googleCountry string) string {
	_ = googleCountry // 仅用于不一致时的日志对比，不参与结果判定
	if ytRegion == "" || strings.EqualFold(ytRegion, "CN") {
		return ""
	}
	return ytRegion
}

// decrementAvailable 与 incrementAvailable 配对：仅在已计数 job 被 abandon 时调用。
// 包级 Available 是 Uint32，先判非零再减，防止同轮计数清零竞态下溢成天文数字；
// 实例级同样加非负保护，避免重复递减把计数压成负数。
func (pc *ProxyChecker) decrementAvailable() {
	for {
		cur := pc.available.Load()
		if cur <= 0 {
			break
		}
		if pc.available.CompareAndSwap(cur, cur-1) {
			break
		}
	}
	for {
		cur := Available.Load()
		if cur == 0 {
			break
		}
		if Available.CompareAndSwap(cur, cur-1) {
			break
		}
	}
}

// checkCtxDone 提供一个非阻塞的检查，判断上下文是否已结束或是否收到强制关闭信号。
func checkCtxDone(c context.Context) bool {
	if ForceClose.Load() {
		return true
	}
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

// cancelForDirect 从 ctx 取出 run() 注入的取消函数（若有），不扩大 distributeJobs 签名。
func cancelForDirect(ctx context.Context) {
	if c, ok := ctx.Value(cancelCtxKey{}).(context.CancelFunc); ok && c != nil {
		c()
	}
}

type cancelCtxKey struct{}

// isRetryable 判断错误是否值得重试（仅网络层瞬时故障）
func isRetryable(err error) bool {
	if err == nil {
		return false
	}
	// 明确不重试：context 被外部取消（超出全局限制等）
	if errors.Is(err, context.Canceled) {
		return false
	}
	// 平台 429/5xx 哨兵：上游暂时不可用，走 withRetry（上限 MediaCheckMaxRetries 不变）。
	if errors.Is(err, platform.ErrRetryableStatus) {
		return true
	}
	// 重试：超时（含 mediaClient 自身的 Timeout）
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	// 网络错误
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}

	if sysErr, ok := errors.AsType[*os.SyscallError](err); ok {
		switch {
		case errors.Is(sysErr.Err, syscall.ECONNRESET):
			return true

		case errors.Is(sysErr.Err, syscall.EPIPE):
			return true

		case errors.Is(sysErr.Err, syscall.ETIMEDOUT):
			return true
		}
	}

	return false
}

// retryWaitDuration 计算进第 attempt 次尝试前的等待时长：
// 既有指数退避（attempt²×200ms）+ 0~300ms 抖动，与上游 429 的
// Retry-After（已解析为时长）取大，并封顶 60s；非 429 错误
// RetryAfterFromError 返回 0，退避量级与原行为不变。
func retryWaitDuration(attempt int, err error) time.Duration {
	wait := time.Duration(attempt*attempt)*200*time.Millisecond + time.Duration(rand.Int64N(int64(300*time.Millisecond)))
	if ra := platform.RetryAfterFromError(err); ra > wait {
		wait = ra
	}
	if wait > 60*time.Second {
		wait = 60 * time.Second
	}
	return wait
}

// withRetry 只在 isRetryable 时重试，否则直接返回
func withRetry(ctx context.Context, fn func() error) error {
	var err error
	for i := range MediaCheckMaxRetries {
		if i > 0 {
			// 等待须受父 ctx 约束：select ctx.Done() 可中断，不裸睡。
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryWaitDuration(i, err)):
			}
		}
		err = fn()
		if !isRetryable(err) {
			return err // 成功 or 明确失败，不重试
		}
	}
	return err
}

// mergeRetryBool 重试轮次合并（PLATFORM-2）：err 轮对正向证据单调保留，
// 确定性 (err==nil) 轮以本轮为准覆盖累积值。
func mergeRetryBool(acc, cur bool, err error) bool {
	if err != nil {
		return acc || cur
	}
	return cur
}

// checkJobLocation 获取节点归属地并进行地区过滤。
// 通过过滤后将归属地信息写入 job.Result；查询失败返回 locQueryFailed 放行（CHECK-04）。
func (job *ProxyJob) checkJobLocation(grp config.ResolvedGroupConfig, db *maxminddb.Reader, ctx context.Context) locVerdict {
	filterLocs := config.Current().NodeLoc
	if len(filterLocs) == 0 {
		return locPass
	}

	locTimeout := grp.MediaCheckTimeout
	if locTimeout <= 0 {
		locTimeout = 10
	}
	locClient := &http.Client{
		Transport: job.Client.Transport,
		Timeout:   time.Duration(locTimeout) * time.Second,
	}

	// 位置过滤只关心国家/地区，不需要 ISP 类型标签
	country, ip, countryCodeTag, ispTag, err := proxyutils.GetProxyCountry(locClient, db, ctx, job.CfLoc, job.CfIP, false)
	return applyLocVerdict(job, filterLocs, country, ip, countryCodeTag, ispTag, err)
}

// applyLocVerdict 是 checkJobLocation 的三态映射纯函数：查询失败放行、
// 不在名单拦截、命中名单写 Result 后放行。抽出是为了让三态可直接断言，
// 不必构造真实 MaxMind 库与外网查询。
func applyLocVerdict(job *ProxyJob, filterLocs []string, country, ip, countryCodeTag, ispTag string, err error) locVerdict {
	if err != nil || country == "" {
		slog.Warn("节点地区查询失败，放行", "name", job.Result.Proxy["name"], "error", err)
		return locQueryFailed
	}

	if !containsLocation(filterLocs, country) {
		return locNotAllowed
	}

	job.Result.IP = ip
	job.Result.Country = country
	job.Result.ISPTag = ispTag
	job.Result.CountryCodeTag = countryCodeTag
	return locPass
}

func containsLocation(filterLocs []string, country string) bool {
	return lo.ContainsBy(filterLocs, func(loc string) bool {
		return strings.EqualFold(loc, country)
	})
}

// scoreAndRecycle 计算节点健康度分数。若分数 > 0，回收至 historyChan 以便后续统一排序保存。
// 入口防线：若节点仍带 _trusted_history 标记而值不等于本实例令牌，说明未经本实例
// 合法 merge / 清洗——删伪造分与标记后再评分（取消早回收路径已先清洗，此为纵深）。
func (pc *ProxyChecker) scoreAndRecycle(proxy map[string]any, state string, speed int, result *Result) {
	token := ""
	if pc != nil {
		token = pc.trustedHistoryToken
	}
	// 历史来源判定收在 takeHistoryProvenance：入站清洗把本实例可信令牌转成
	// historySourceKey，打分入口校验并消费；未经清洗、仍带合法令牌的直接调用也认。
	isHistory := takeHistoryProvenance(proxy, token)

	// 旧局部回灌口径仍保留：本机回环 URL 的历史/聚合产物节点（过去按 sub_url 识别）。
	// 新历史池载入的节点保留原始订阅 URL（通常 https://...），不能靠 URL 判据，
	// 否则失败/取消既不计分也不回收，use-history-result 的衰减与续命对普通组失效。
	if !isHistory {
		urlStr, _ := proxy["sub_url"].(string)
		isLocalHistoryURL := strings.Contains(urlStr, "127.0.0.1") ||
			strings.Contains(urlStr, "localhost") ||
			strings.Contains(urlStr, "::1")
		isHistory = isLocalHistoryURL &&
			(strings.Contains(urlStr, "/history.yaml") || strings.Contains(urlStr, "/all.yaml"))
	}

	// 如果是全新抓取来的节点，且本次检测失败，直接无视不记录入历史
	if !isHistory && state != "success" {
		return
	}

	// 提取当前分数：统一口径归一，首次打分（缺失/非法）赋予初始值 10
	score := initialHistoryScore(proxy)

	// 动态调整分值
	switch state {
	case "alive_fail":
		score -= 2 // 连通性彻底断开，重罚 (-2)
	case "speed_fail":
		score -= 1 // 速度不达标，轻罚 (-1)
	case "success":
		score += 1 // 存活奖励 (+1)
		// 速度奖励附加
		if speed > 50*1024*1024 { // > 50MB/s 额外 +2
			score += 2
		} else if speed > 20*1024*1024 { // > 20MB/s 额外 +1
			score += 1
		}
		// 流媒体与AI高质量奖励附加
		if result != nil && (result.Openai || result.OpenaiWeb || result.Netflix || result.Disney || result.Gemini.Region != "") {
			score += 1
		}
	case "untested":
		// 未测试(例如达到上限提前终止或被地区强行过滤)，不增不减，保留原分数
	}

	// 锁定最高分限制
	if score > 20 {
		score = 20
	}

	// 如果扣除后大于 0 就能留在历史库中
	if score > 0 {
		// 入池前剥离 group_proxy：历史池走的是与 results 不同的路径，
		// CleanupMetadata 只清理 pc.results，覆盖不到这里。
		// 该字段是组级前置代理的完整 URL，可能含 user:pass，而 history.yaml 会落盘分发。
		// 注意 sub_url / history_score 必须保留，历史池靠它们做归属与评分复用。
		delete(proxy, "group_proxy")
		proxy["history_score"] = score
		pc.historyChan <- proxy
	}
}

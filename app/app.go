// Package app 应用程序主入口，app\app.go
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wenaixi/submatrix/app/monitor"
	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	proxyutils "github.com/Wenaixi/submatrix/proxy"
	"github.com/Wenaixi/submatrix/save"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/fsnotify/fsnotify"
	"github.com/gin-gonic/gin"
	"github.com/metacubex/mihomo/component/resolver"
	"github.com/robfig/cron/v3"
)

// cronParser 是调度侧与「下次触发时间」计算共用的唯一解析器。
//
// SecondOptional：5 字段与 6 字段（带秒）都接受；Descriptor：@daily / @every 等写法。
// 两边共用同一个实例，避免手写匹配器与调度器对同一表达式给出不同答案。
var cronParser = cron.NewParser(
	cron.SecondOptional | cron.Minute | cron.Hour |
		cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// shutdownTimeout 是 Shutdown 全程的总预算（自 shutdownOnceBody 入口起算）。
// 声明为变量只为让测试缩短它，与 utils.exitTimeout 同口径；默认 5s 留在
// 信号层 8s 兜底与容器默认 10s 宽限内。
var shutdownTimeout = 5 * time.Second

// watcherClose 关闭 fsnotify watcher 的可替换入口（测试可注入阻塞/报错替身），
// 生产恒走真实 Close。
var watcherClose = func(w *fsnotify.Watcher) error { return w.Close() }

// App 结构体用于管理应用程序状态
type App struct {
	ctx        context.Context
	cancel     context.CancelFunc
	configPath string
	interval   int
	watcher    *fsnotify.Watcher
	// watcherCancel 用于停止轮询配置监听 goroutine。
	// 轮询无条件启动（容器内 inotify 可能收不到 bind mount 的事件），
	// 因此该字段始终非 nil。
	watcherCancel context.CancelFunc
	// lastConfigMod + configModMu 是配置重载的唯一去重依据：
	// inotify 事件与轮询 tick 共用它，只有 mtime 真正前进才触发 onConfigChange。
	lastConfigMod time.Time
	configModMu   sync.Mutex
	// configWriteMu 串行化 config.yaml 的「读-改-写」整段。
	// 与 configModMu 分工：那把锁只保护 mtime 比较，这把锁保护文件内容。
	// 所有写盘路径必须整段持有它（见 withConfigWrite），否则两个写者各持
	// 整份内容、rename 再原子也只能保住其中一份。
	configWriteMu sync.Mutex
	// reloading 保证同一时刻只有一轮 onConfigChange 在执行。
	// 与 configModMu 分离：锁只保护 mtime 比较，副作用（SubStore 重启等秒级操作）
	// 在锁外执行，避免堵死轮询 tick。
	reloading atomic.Bool
	// pendingReload 标记「检测期间收到过配置变更，需等本轮结束后应用」。
	// 避免检测中途读到半新半旧的全局配置。
	pendingReload atomic.Bool
	// debounceTimer 是 inotify 事件的防抖定时器（避免编辑器写临时文件产生两次事件）。
	// 提升为字段是为了让 Shutdown 能 Stop 它：否则关闭窗口内回调仍可能触发
	// onConfigChange → setTimer → close(app.done)，造成二次关闭 panic。
	debounceTimerMu sync.Mutex
	debounceTimer   *time.Timer
	checkChan       chan struct{} // 触发检测的通道
	checking        atomic.Bool   // 检测状态标志
	ticker          *time.Ticker
	done            chan struct{} // 用于结束ticker goroutine的信号
	// 【修复 2026-11-30】保护 ticker / done / interval 三个字段。
	//
	// 这三个字段此前都是裸访问：setTimer 在配置热重载的 goroutine 里把
	// app.ticker 置 nil，而 triggerCheck 在检测收尾时先 `if app.ticker != nil`
	// 判空、随后第二次读同一字段调 .Reset() —— 两次读之间无同步，
	// race detector 实测报 WARNING: DATA RACE，强制交错下还会有
	// nil 指针 panic（Ticker.Reset 对未初始化接收者会 panic）。
	// app.interval 同理（onConfigChange 写、triggerCheck 读）。
	timerMu sync.Mutex
	// setTimerMu 串行化 setTimer 的整段「取出-停止-重建-发布」（app-core-2）。
	//
	// timerMu 只护单步，四段各自加锁、整体不互斥时，两个并发 setTimer 可以
	// 都先看到 nil，再各自 make(done)、各自 cron.New()；后一个 setCron 直接
	// 覆盖前一个且不停止它，前一个 cron 从此无人停、持续触发检测。
	// ticker 分支同理会遗留一个未 Stop 的定时器。
	setTimerMu sync.Mutex
	// cronJobDepth 记录正在执行的 cron job 数量（app-core-9）。
	//
	// 检测收尾的 applyPendingReload 会在 job 自身的 goroutine 里调用 setTimer，
	// 此时等待「该 cron 的 job 退出」等于等自己，只会耗满 5s 超时。
	cronJobDepth atomic.Int32
	// shuttingDown 标记进程已进入关闭流程。
	//
	// 【修复 2026-12-04】Shutdown 把 done 置 nil 之后，若热重载回调
	// （防抖定时器 / 轮询 goroutine）晚一步触发，setTimer 会重建 done
	// 并拉起新 ticker —— 进程正在退出却又起了个定时 goroutine。
	// setTimer 入口读它，为真则直接返回。
	shuttingDown atomic.Bool
	// shutdownOnce 收口退出路径：信号、WebUI、更新器都可能触发 Shutdown。
	// 关闭动作不幂等（cron 停两次、watcher 关两次、done 二次 close 都会出问题），
	// 因此整段关闭流程只允许执行一次。
	shutdownOnce sync.Once
	// shutdownErr 保存首遍关闭的结果。sync.Once 只执行一遍，后到调用者
	// 必须拿到与首遍相同的错误，不能把「关闭失败」当成「已完成」。
	shutdownErr error
	cron        *cron.Cron // crontab调度器（代理检测定时任务）
	// updateCron 版本更新定时任务调度器，独立存储以便 SetupUpdateTasks 重调时先停止旧实例，
	// 避免每次配置变更触发重建时 goroutine 持续累积。
	//
	// appcore-1：所有读写都经 take/set/getUpdateCron 在 updateMu 内交换（app.go
	// 尾部三助手），Stop 在锁外做——裸读裸写会与 Shutdown/Run 的关停读撞车。
	updateCron *cron.Cron
	// updateMu 是版本更新全流程的统一门闩：CheckUpdateAndRestart 入口 TryLock、
	// 定时回调与 SetupUpdateTasks 的 idSelfUpdate/idGeoDB 读写、updateCron 交换
	// 共用同一把锁（appcore-1/4）。
	updateMu sync.Mutex

	// 用于独立管理各项更新任务的 ID
	idSelfUpdate cron.EntryID
	idGeoDB      cron.EntryID

	version       string
	originVersion string
	// 【修复 2026-11-30】latestVersion 由更新探测 goroutine 写、
	// /api/version 与 /admin/version handler 读，原先是无锁 string ——
	// race detector 实锤，且 string 两字长、并发读写可能读到半新半旧的值
	// （对外表现为版本号乱码）。改用 atomic.Value 存 string。
	latestVersion atomic.Value
	httpServer    *http.Server
	stopCh        <-chan struct{}

	lastCheck lastCheckResult

	// groupRunsMu 保护组级最近尝试/最近完成快照（见 group_runs.go）。
	// 锁内只做 map/值/切片/摘要的复制与替换，不调用网络、保存、读文件或配置重载。
	groupRunsMu sync.Mutex
	groupRuns   map[string]groupRunRecord
	groupRound  uint64

	router *gin.Engine

	// currentTheme 存储用户选择的主题，"auto"/"dark"/"light"
	currentTheme string
	themeMu      sync.RWMutex

	// auth 是管理面板的凭据，nil 表示尚未加载成功。
	// authMu 保护它的读写：ensureAuth 写一次，中间件与登录接口每次请求现读。
	auth   *AuthConfig
	authMu sync.RWMutex

	// loginThrottle 是按来源的登录失败退避记录。
	// 惰性初始化（见 loginThrottleState），因此字面量构造的 App 也能安全使用。
	loginThrottle     *loginThrottle
	loginThrottleOnce sync.Once
}

type lastCheckResult struct {
	time      atomic.Value // 存储 time.Time
	duration  atomic.Int64
	Total     atomic.Int64
	available atomic.Int64
	traffic   atomic.Int64
}

// New 创建新的应用实例
// 不再在这里调用 flag.Parse() 或定义 flags，全部由 main 负责。
func New(originVersion string, version string, configPath string) *App {
	ctx, cancel := context.WithCancel(context.Background())

	// 【去掉前导 v】git tag 习惯写 v0.1.0-beta.2，而 CI 把 github.ref_name
	// 原样塞进 ldflags，本地构建则可能来自 `git describe` 的无 v 形式。
	// 不归一的话，同一个版本在界面上会时而显示 v0.1.0-beta.2、时而显示
	// 0.1.0-beta.2，用户对照更新日志时容易困惑。
	// semver 库本身容忍前导 v，这里剥掉是为了显示一致，不影响解析。
	originVersion = strings.TrimPrefix(originVersion, "v")
	version = strings.TrimPrefix(version, "v")

	return &App{
		ctx:           ctx,
		cancel:        cancel,
		configPath:    configPath,
		checkChan:     make(chan struct{}),
		done:          make(chan struct{}),
		version:       version,
		originVersion: originVersion,
	}
}

// InitConfigLoad 初始化配置文件加载
func (app *App) InitConfigLoad() error {
	// 初始化配置文件路径
	if err := app.initConfigPath(); err != nil {
		return fmt.Errorf("初始化配置文件路径失败: %w", err)
	}

	// 迁移旧配置文件
	if err := app.migrateConfig(); err != nil {
		slog.Warn("Singbox 配置迁移失败，跳过迁移继续加载", "error", err)
	}

	// 加载配置文件
	if err := app.loadConfig(); err != nil {
		return fmt.Errorf("加载配置文件失败: %w", err)
	}
	return nil
}

// resolvePortConflict 端口预探结果与运行模式：端口被占时是否致命。
//
// listenAddr 仅用于日志与错误信息；portAvailable 来自 CheckPortConflict。
// 三种运行模式语义不同：
//   - GUI 模式（START_FROM_GUI=1）：只告警，窗口里提示用户改端口；
//   - CLI 普通启动：致命错误，不带着不可用的端口继续初始化；
//   - 内存重启交接（SUB_CHECK_MEM_RESTARTED=1）：端口被占说明旧进程尚在服务，
//     不是错误。继续启动，由 server.go 的绑定重试窗口等旧进程在就绪文件出现后
//     退出释放端口，完成进程交接。
func resolvePortConflict(listenAddr string, portAvailable bool) error {
	if portAvailable {
		return nil
	}
	if os.Getenv("START_FROM_GUI") == "1" {
		// GUI 模式：记录冲突，跳过启动，让窗口展示提示供用户修改端口
		slog.Warn("HTTP 端口已被其他进程占用，HTTP 服务未启动，请修改端口后重启",
			"addr", listenAddr)
		return nil
	}
	if os.Getenv("SUB_CHECK_MEM_RESTARTED") == "1" {
		// 内存超限重启的交接子进程：端口被占说明旧进程还在服务，
		// 不是错误。继续初始化，server.go 的绑定重试窗口会等旧进程
		// 读到就绪文件后退出释放端口，再完成绑定。
		slog.Warn("内存重启交接：HTTP 端口仍被旧进程占用，等待其退出后绑定",
			"addr", listenAddr)
		return nil
	}
	// CLI 模式：端口冲突属于致命错误，直接返回
	return fmt.Errorf("HTTP 端口 %s 已被占用，请修改配置中的 listen-port", listenAddr)
}

// Initialize 初始化应用程序
func (app *App) Initialize() error {
	if err := app.InitConfigLoad(); err != nil {
		return err
	}

	// 凭据必须在读配置之后、开监听之前就准备好：
	// auth.json 缺失时这里会生成随机初始账号并写独立密码文件。
	if err := app.ensureAuth(); err != nil {
		return fmt.Errorf("初始化管理凭据失败: %w", err)
	}

	// 初始化分享存储（全新按组分发子系统，不做旧版兼容）
	store := GetShareStore()
	// 启动即补齐默认分享：每个组恰好一条永久链接，首次启动会为现有组各建一条。
	// 幂等调用，不会覆盖用户对默认分享的启用/停用选择。
	if _, err := store.EnsureDefaultShares(groupNames()); err != nil {
		slog.Error("启动时补齐默认分享失败", "err", err)
	}
	// 初始化可信代理白名单（分享限速/统计的 XFF 信任依据）
	configureTrustedProxies(config.Current().TrustedProxyIPs)
	// 隧道部署但没配白名单时提示后果（只警告，不阻断）
	warnTrustedProxyMissing()

	httpPortAvailable, portErr := app.CheckPortConflict()
	if portErr != nil {
		return fmt.Errorf("端口冲突预探失败（加载配置失败）: %w", portErr)
	}

	if config.Current().ListenPort != "" {
		listenAddr := normalizeListenAddr(config.Current().ListenPort)
		if err := resolvePortConflict(listenAddr, httpPortAvailable); err != nil {
			return err
		}
	}

	// 初始化配置文件监听
	if err := app.initConfigWatcher(); err != nil {
		return fmt.Errorf("初始化配置文件监听失败: %w", err)
	}

	app.interval = clampCheckInterval(config.Current().CheckInterval)

	if config.Current().ListenPort != "" {
		if err := app.initHTTPServer(); err != nil {
			return fmt.Errorf("初始化HTTP服务器失败: %w", err)
		}
	}

	// 启动内存监控
	monitor.StartMemoryMonitor()

	// 注册退出前清理逻辑（兜底）
	utils.BeforeExitHook = func() {
	}

	// 注册 ShutdownHook：信号层关闭 stop 后由 Run 走完 Shutdown 与全部 defer 清理。
	// 这里只做幂等 Shutdown，不在此 os.Exit —— 否则会抢在 Run 的
	// watcher/cron/ticker 清理之前退出，留下「Shutdown 已做但 run 清理未做」的截断。
	utils.ShutdownHook = func() {
		slog.Warn("收到退出信号，开始关闭应用")
		if err := app.Shutdown(); err != nil {
			slog.Error("关闭应用失败", "err", err)
		}
	}
	// 兜底定时器的取消不在 hook 返回时做：hook 的 Shutdown 可能先于 Run 的
	// defer 清理返回，此时取消会让清理窗口失去 8s 兜底。取消统一由 Run 外层
	// defer 的最后一步执行（R2-4），成功与失败路径同一口径。

	// 设置信号处理器
	app.stopCh = utils.SetupSignalHandler(&check.ForceClose, &app.checking)

	// 添加主程序版本更新和maxmind数据，sub-store前后端资源更新
	app.SetupUpdateTasks()

	return nil
}

// Run 运行应用程序主循环
func (app *App) Run() {
	// R2-4：CancelExitTimer 必须是全部 defer 清理完成后的最后一步
	// （外层 defer 的最后动作）。此前主路径 <-stopCh 后 Shutdown 返回
	// 即直接取消，defer 清理（watcher/cron/ticker）跟在 defer 里后跑：
	// 清理窗口内定时器已被取消、再无兜底，真挂死时进程永不退出。
	// 改为先跑完本函数全部 defer 清理，最后再取消。
	defer func() { utils.CancelExitTimer() }()
	defer func() {
		if app.watcher != nil {
			_ = app.watcher.Close()
		}
		// 【修复 2026-12-04】ticker/cron 的读取必须在 timerMu 内，理由同 Shutdown：
		// setTimer 在热重载 goroutine 里会把它们置 nil，无锁读就是 C-38 那类数据竞争。
		app.stopTimerLocked()
		// cron 的取出与停止分开：Stop 要等在跑的 job 退出，不能持锁做。
		// APPCORE-05：改为 stopCronAndWait 等 job 真退出（有界 5s）。
		if old := app.takeCron(); old != nil {
			stopCronAndWait(old, 5*time.Second)
		}
		if old := app.takeUpdateCron(); old != nil {
			stopCronAndWait(old, 5*time.Second)
		}
		if app.watcherCancel != nil {
			app.watcherCancel()
		}
	}()

	// 【app-core-8】两个常驻循环都以 stopCh 关闭为退出信号。
	// 此前是 for range：ticker.Stop 不会关闭 C、checkChan 从不关闭，
	// Run 返回（测试、GUI 外壳复用）后两个 goroutine 永久阻塞即泄漏。
	stopLoops := app.startBackgroundLoops()
	defer stopLoops()

	// 【app-core-10】cron 表达式写错时 setTimer 已退回间隔模式，
	// 此时必须做启动首检，否则首轮要等一个间隔（默认 48 小时）。
	if !app.setTimer() {
		app.triggerCheck()
	}

	// 阻塞等待 stopCh 被关闭
	<-app.stopCh
	err := app.Shutdown()
	if err != nil {
		slog.Error("关闭应用失败", "err", err)
	}
	// 主路径停机完成同样取消兜底：取消动作在函数头外层 defer 的最后一步，
	// 覆盖 Shutdown 成功与失败两条路径；Run 不返回（真挂死）时定时器照常兜底。
}

// startBackgroundLoops 启动 Run 的两个常驻循环，返回等待它们退出的函数。
//
// 两个循环都以 stopCh 关闭为退出信号（app-core-8）：此前用 for range
// 死等，而 ticker.Stop 不会关闭 C、checkChan 从不关闭，Run 返回后
// 两个 goroutine 永久阻塞即泄漏。抽成助手是为了能在单测里直接驱动
// （Run 本身阻塞在 stopCh 上，无法在测试中完整运行）。
func (app *App) startBackgroundLoops() (wait func()) {
	var wg sync.WaitGroup

	// 分享统计定期落盘（每 30 秒；退出时 Shutdown 也会 Flush）
	shareFlushTicker := time.NewTicker(30 * time.Second)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-shareFlushTicker.C:
				if err := GetShareStore().Flush(); err != nil {
					slog.Error("定时落盘分享失败", "err", err)
				}
			case <-app.stopCh:
				return
			}
		}
	}()

	// 并发处理 checkChan
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-app.checkChan:
				go app.triggerCheck()
			case <-app.stopCh:
				return
			}
		}
	}()

	return func() {
		shareFlushTicker.Stop()
		wg.Wait()
	}
}

// GetRouter 供 Wails GUI 复用同一路由
func (app *App) GetRouter() *gin.Engine {
	return app.router
}

// GetConfigPath 返回 Initialize() 确定后的配置文件绝对路径。
// 在 Initialize() 调用前返回空字符串。
func (app *App) GetConfigPath() string {
	return app.configPath
}

// formatNextRunTime 统一格式化下一次运行时间
func (app *App) formatNextRunTime(next time.Time, loc *time.Location) string {
	if next.IsZero() {
		return "未计划"
	}
	_, offset := next.Zone()
	return fmt.Sprintf("%s UTC%+d",
		next.In(loc).Format("2006-01-02 15:04:05"),
		offset/3600,
	)
}

// clampCheckInterval 是 CheckInterval 与调度器口径之间的唯一钳制：
// <=0 取 2880，<=60 取 60。app.interval 保存钳制值，比较与重算必须走这里。
func clampCheckInterval(v int) int {
	if v <= 0 {
		return 2880
	}
	if v <= 60 {
		return 60
	}
	return v
}

// nextRunTime 计算下一次检测的实际触发时刻。
//
// cron 模式下不能用 cron.Entry.Next——它记录的是本次触发之前的计划时刻，
// 检测耗时超过一个周期时那个时间已经过去，日志会把"过去"当成"下次"。
// 这里统一按当前时刻重新求解，两种模式共用一套口径。
func (app *App) nextRunTime(from time.Time) time.Time {
	if expr := strings.TrimSpace(config.Current().CronExpression); expr != "" {
		if next, ok := nextCronTime(expr, from); ok {
			return next
		}
		// 表达式无法解析时 setTimer 已退回间隔模式，这里继续往下算间隔。
	}
	// 【修复 2026-11-30】interval 由 onConfigChange 写、这里读，必须加锁。
	app.timerMu.Lock()
	interval := app.interval
	app.timerMu.Unlock()
	if interval <= 0 {
		return time.Time{}
	}
	return from.Add(time.Duration(interval) * time.Minute)
}

// setTimer 根据配置设置定时器。
//
// 返回值报告本次是否真正启用了 cron 调度（app-core-10）：表达式为空或解析
// 失败退回间隔模式时返回 false，Run 据此决定是否做启动首检。
func (app *App) setTimer() bool {
	// 【修复 2026-12-20】整段串行化（app-core-2）：takeCron → stopTimerLocked
	// → 重建 done → setCron 四段各自加锁，整体不互斥时并发调用会各自建出
	// 调度器，后一个覆盖前一个而前一个无人停（孤儿 cron 持续触发检测）。
	app.setTimerMu.Lock()
	defer app.setTimerMu.Unlock()
	// 【修复 2026-11-30】ticker/done 的所有权转移必须在锁内完成，
	// 否则与 triggerCheck 的「判空 + Reset」形成 TOCTOU。
	//
	// 【修复 2026-12-04】关闭 done 的动作抽到 stopTimerLocked，与 Shutdown 共用，
	// 修掉「关闭时正好热重载 → 双 close panic」。
	//
	// 【修复 2026-12-13】shuttingDown 判断提到最前面，早于任何状态改动。
	//
	// 此前它排在 stopTimerLocked() 之后：那个调用会关闭并置空 done 通道，
	// 于是「关闭流程中进入 setTimer」虽然随后正确 return 了，done 已被破坏 ——
	// 缓冲里残留的关闭信号、以及下次重建前的空窗期都失去同步点。
	//
	// 判断放在 stopTimerLocked 之前后，关闭流程中的 setTimer 是纯粹的
	// 无副作用提前返回：不取 cron、不碰 done、不碰 ticker。
	if app.shuttingDown.Load() {
		return false
	}

	// 停旧 cron 放在锁外：cron.Stop 要等在跑的 job 退出，不能持 timerMu 做。
	// app.cron 的读与置 nil 在 takeCron 内完成，与 Shutdown/Run 的读取同锁。
	// APPCORE-05：等干净（有界 5s），不再裸丢 Stop 返回值。
	if old := app.takeCron(); old != nil {
		app.stopReplacedCron(old)
	}
	app.stopTimerLocked()

	app.timerMu.Lock()
	// 【修复 2026-12-12】判空必须在 timerMu 内，与 done 的重建同临界区。
	//
	// 否则 setTimer 刚通过判断，Shutdown 在另一 goroutine 立即
	// shuttingDown.Store(true) + stopTimerLocked（done 置 nil）并返回，
	// 随后 setTimer 继续 make 出新的 done，走到 useIntervalTimer 建 ticker ——
	// 进程已在退出流程，却多了一个没人会停的定时 goroutine，到点仍触发检测。
	if app.shuttingDown.Load() {
		app.timerMu.Unlock()
		return false
	}
	// 重建 done：本函数要接着拉起新的定时器，需要一个全新的未关闭通道。
	app.done = make(chan struct{})
	app.timerMu.Unlock()

	// 检查是否设置了cron表达式
	if config.Current().CronExpression != "" {
		slog.Info("设置 cron 定时计划", "cron", config.Current().CronExpression)
		c := cron.New(cron.WithParser(cronParser))
		if _, err := c.AddFunc(config.Current().CronExpression, func() {
			// app-core-9：标记 job 正在执行，供 setTimer 判断「停止旧 cron 时
			// 是否可能正在等自己」。
			app.cronJobDepth.Add(1)
			defer app.cronJobDepth.Add(-1)
			app.triggerCheck()
		}); err != nil {
			// NEW-2：此处 c 刚 New 且 AddFunc 失败、从未 Start，无在跑 job，
			// 无需 stopCronAndWait 等待（<ctx.Done() 立即返回）；直接弃用该实例，
			// 不再裸 Stop，避免与「全部裸 Stop 已替换」口径漂移。
			slog.Error("cron 表达式 '" + config.Current().CronExpression + "' 解析失败: " + err.Error() + "，将使用检测间隔时间")
			// 使用间隔时间
			app.useIntervalTimer()
			return false
		}
		// 发布与启动在 setCron 内完成：锁内 Start 只起一个 goroutine，微秒级；
		// 而 Stop 要等在跑的 job，所以它走 takeCron 在锁外做。
		// 已进入关闭流程时 setCron 返回 false —— 此时不得启动，否则没人会停它。
		if !app.setCron(c) {
			slog.Debug("应用已进入关闭流程，跳过 cron 启动")
			return false
		}
		for _, entry := range c.Entries() {
			if entry.Valid() && !entry.Next.IsZero() {
				slog.Warn("激活 cron 检测任务", "next", app.formatNextRunTime(entry.Next, c.Location()))
			}
		}
		return true
	}
	// 使用间隔时间
	app.useIntervalTimer()
	return false
}

// useIntervalTimer 使用间隔时间模式运行
func (app *App) useIntervalTimer() {
	// 初始化定时器
	//
	// 【修复 2026-11-30】赋值必须在锁内，与 setTimer 的清理段、
	// triggerCheck 的 Reset 段互斥。
	app.timerMu.Lock()
	// 【修复 2026-12-04】done 为 nil 表示已进入关闭流程（由 stopTimerLocked 置空）。
	// 此时绝不能建 ticker：nil 通道的 <-done 永远阻塞，这个 goroutine 只能靠
	// ticker.Stop 才退出，而关闭流程已经走完，没人会再 Stop 它 —— 泄漏。
	// setTimer 入口已拦这种情况，这里再兜一层，防止将来有人绕过 setTimer 直接调。
	if app.done == nil {
		app.timerMu.Unlock()
		return
	}
	app.ticker = time.NewTicker(time.Duration(app.interval) * time.Minute)
	// 捕获局部变量：setTimer 会在另一 goroutine 把 app.ticker 置 nil，
	// 循环里直接读字段会撞上 nil 解引用 panic。
	ticker := app.ticker
	done := app.done
	app.timerMu.Unlock()
	// 启动一个goroutine监听定时器事件
	go func() {
		for {
			select {
			case <-ticker.C:
				app.triggerCheck()
			case <-done:
				return // 收到停止信号，退出goroutine
			}
		}
	}()
}

// errCheckInProgress 表示已有检测在跑，新的手动触发不会额外启动一轮。
var errCheckInProgress = errors.New("已有检测正在进行")

// TriggerCheck 供外部调用的触发检测方法（手动 API 使用）。
// 仅在请求确实会进入检测队列时返回 nil；若应用正在关闭或当前已有检测在跑，
// 返回对应错误，避免调用方误把“不会真正启动”当成 200 成功。
func (app *App) TriggerCheck() error {
	if app.shuttingDown.Load() {
		slog.Warn("应用正在关闭，忽略手动触发")
		return errAppShuttingDown
	}
	if app.checking.Load() {
		slog.Warn("已有检测正在进行，忽略本次触发")
		return errCheckInProgress
	}
	select {
	case app.checkChan <- struct{}{}:
		slog.Info("手动触发检测")
		return nil
	default:
		// 消费者暂未接收信号时不把“未入队”伪装成成功。
		slog.Warn("已有检测正在进行，忽略本次触发")
		return errCheckInProgress
	}
}

// deferRecoverCheck 处理 triggerCheck/triggerGroupCheck 的 panic 恢复值
// （APPCORE-12）。调用方必须在自己的 defer 闭包里直接 recover() 并在
// 同一闭包内取全栈（debug.Stack()），把恢复值与栈一起传进来：Go 的
// recover 只能在直接 defer 的那一层生效，闭包内再嵌一层 defer 调用本
// 函数时，本函数里的 recover 恒为 nil，panic 会继续穿透崩掉进程；
// 而在助手内部后取的 debug.Stack() 只剩助手自己的帧，看不到 panic 点。
// 恢复值非 nil 时记日志（含 panic 点函数名）、置失败态、复位 checking
// 并置 released；正常返回（r==nil）时什么都不做，释放仍只由入口尾部
// 的单处归零完成。
// recover 只兜同 goroutine；checkProxies 内部 worker 的 panic 不在此列
// （部分路径自带 recover，属 check 包范围）——此为既有天花板。
func deferRecoverCheck(app *App, released *bool, r any, stack []byte) {
	if r != nil {
		slog.Error("检测 panic 已恢复", "panic", r, "stack", string(stack))
		check.CurrentStepName.Store("检测失败")
		if !*released {
			app.checking.Store(false)
			*released = true
		}
	}
}

// checkingCASForTest 仅测试替换：在 checking 的 CAS 成功之后、复查
// shuttingDown 之前调用，用来构造「两步之间 Shutdown 置位」的窗口。
// 生产恒为 nil（与 startupProbeForTest 等同一约定）。
var checkingCASForTest func()

// checkProxiesPanicForTest 仅测试替换：非 nil 时在 checkProxies 入口注入 panic，
// 用于验证 triggerCheck / runGroupCheck 的 defer 恢复确实覆盖真实生产调用链。
// 生产恒为 nil（与 checkingCASForTest 等同一约定）。
var checkProxiesPanicForTest func()

// checkGroupForApp 是组检测入口：生产默认就是真实 check.CheckGroup；
// 仅包内测试替换，并在 Cleanup 还原。
var checkGroupForApp = check.CheckGroup

// errAppShuttingDown 是关闭窗口内拒绝启动检测的统一错误。
var errAppShuttingDown = errors.New("应用正在关闭，无法启动检测")

// claimChecking 是 triggerCheck / claimGroupCheck 共用的 checking 抢占。
//
// 单独的先读 shuttingDown 再 CompareAndSwap 不是原子的：Shutdown 可能恰好
// 落在两步之间（先读到 false，随后 Shutdown 置 true，再 CAS 成功），于是关闭
// 流程已经启动、检测却抢到了 checking，与 Run 的 defer 清理并发，ForceClose
// 也会被新一轮检测清零。因此 CAS 成功后必须再复查一次 shuttingDown，
// 为真则立刻回滚 checking 并报告「正在关闭」，由调用方按自己的错误语义返回。
//
// 返回 (claimed, shuttingDown)：
//   - (true, false)：抢占成功；
//   - (false, false)：已有检测在跑；
//   - (false, true)：CAS 之后才发现正在关闭，checking 已回滚。
func (app *App) claimChecking() (claimed bool, shuttingDown bool) {
	if !app.checking.CompareAndSwap(false, true) {
		return false, false
	}
	if checkingCASForTest != nil {
		checkingCASForTest()
	}
	if app.shuttingDown.Load() {
		app.checking.Store(false)
		return false, true
	}
	return true, false
}

// triggerCheck 内部检测方法
func (app *App) triggerCheck() {
	// 关闭流程中不得再起检测：与 claimGroupCheck 同一互斥口径。
	// 前置判断只是快速路径；它与 CAS 之间的窗口由 claimChecking 在
	// CAS 成功后复查 shuttingDown 兜住（R7）。
	if app.shuttingDown.Load() {
		return
	}
	// 如果已经在检测中，直接返回
	claimed, shuttingDown := app.claimChecking()
	if shuttingDown {
		return
	}
	if !claimed {
		slog.Warn("已有检测正在进行，跳过本次检测")
		return
	}
	// checking 的唯一释放点在函数末尾（applyPendingReload 之后）。
	//
	// 【修复 2026-12-12】此处原有一个 defer app.checking.Store(false)，
	// 而函数尾部已经显式归零 —— 于是返回时无条件再归零一次。若这期间
	// 另一个 goroutine 的 triggerCheck 已经 CAS 成功并在跑（checkChan 每收
	// 一个信号就 go triggerCheck()，ticker 与 cron 也会直接触发），
	// 它持有的锁会被这第二次归零抹掉，之后任何触发都能再进来，
	// 形成两到三路并发检测：同时写 groups/<名>/*.yaml 与 globalAliveNodes，
	// 产物互相覆盖、统计翻倍，releaseMemory 还会把 resolver.DefaultResolver
	// 置 nil 而另一路正在 dial。
	//
	// released 只用来兜 panic 路径：没有它的话一次 panic 会让 checking
	// 永久为真，后续所有检测都被 CAS 拒绝（表现为「服务再也不检测」）。
	released := false
	defer func() {
		// 在 deferred 闭包内直接 recover() 并取全栈：闭包外取栈只剩本帧，
		// 看不到 panic 点（R2-5）；栈必须在 recover 同层取后传入助手。
		r := recover()
		stack := debug.Stack()
		deferRecoverCheck(app, &released, r, stack)
		if !released {
			app.checking.Store(false)
		}
	}()

	if err := app.checkProxies(""); err != nil {
		check.CurrentStepName.Store("检测失败")
		slog.Error("检测代理失败", "error", err)
	}

	// 检测完成后显示下次检测时间
	//
	// 【修复 2026-11-30】ticker 与 interval 必须在同一把锁内取用。
	// 原写法 `if app.ticker != nil { app.ticker.Reset(...) }` 是两次独立读字段，
	// 中间 setTimer 可能（在其他 goroutine）把 ticker 置 nil 并停掉旧实例，
	// 于是 Reset 作用在一个已停的 ticker 或 nil 上 —— race detector 实锤 + nil panic。
	app.timerMu.Lock()
	if app.ticker != nil {
		// 使用间隔时间模式
		app.ticker.Reset(time.Duration(app.interval) * time.Minute)
	}
	app.timerMu.Unlock()
	if next := app.nextRunTime(time.Now()); !next.IsZero() {
		slog.Info("下次检测时间", "time", app.formatNextRunTime(next, time.Local))
	}
	check.CurrentStepName.Store("检测完成")

	// 释放内存
	// 注意：不要在这里提前 checking.Store(false)。releaseMemory 内部最长要等 30 秒
	// 让残留 goroutine 退出，该窗口内若放行下一次检测，两次检测会并发操作
	// resolver.DefaultResolver（cleanupMihomo 会把它置 nil），产生数据竞争。
	releaseMemory()

	// 本轮检测已彻底结束（内存也回收完），此时才应用检测期间累计的配置变更，
	// 保证下一轮检测跑在完整的新配置上。
	//
	// 【修复 2026-12-12】应用配置必须在 checking 仍为 true 时进行，跑完才归零。
	//
	// checking 同时承担两个语义：「检测互斥」与「现在允许覆盖全局配置」。
	// 原顺序是「先 Store(false) → 再 applyPendingReload()」，从归零到
	// applyPendingReload 结束之间 checking 为假，于是这段窗口里任何触发
	// （手动按钮 / ticker / cron）都能 CAS 成功，新一轮检测会在
	// applyPendingReload 执行 `一次原子快照发布` 的同时
	// 读同一结构体 —— 正是这段代码想避免的「半新半旧配置」，且是无锁数据竞争。
	//
	// 反过来做需要 applyPendingReload 能在 checking 为真时也应用变更，
	// 因此它改走 reloadByModTime(true)（跳过 waitForIdle 的强制路径）。
	app.applyPendingReload()
	app.checking.Store(false)
	released = true
}

// claimGroupCheck 同步抢占单组检测互斥（与全量轮共用同一把 checking）。
//
// 返回 (started, err)：
//   - started=true, err=nil：已抢占，调用方负责随后执行 runGroupCheck；
//   - started=false, err=nil：已有检测在跑，handler 据此回 409；
//   - err!=nil：启动前错误（如应用正在关闭），handler 据此回 500。
//
// handler 必须在回 200 之前同步调用本函数，否则「先回 200、goroutine 里
// CAS 失败只写日志」会向客户端报假成功。
func (app *App) claimGroupCheck(onlyGroup string) (bool, error) {
	if app.shuttingDown.Load() {
		return false, errAppShuttingDown
	}
	claimed, shuttingDown := app.claimChecking()
	if shuttingDown {
		return false, errAppShuttingDown
	}
	if !claimed {
		slog.Warn("已有检测正在进行，跳过单组触发", "组", onlyGroup)
		return false, nil
	}
	return true, nil
}

// runGroupCheck 在调用方已通过 claimGroupCheck 抢占 checking 后执行一轮
// 单组检测，结束时释放 checking 并返回执行期错误（含 panic 恢复）。
// 跑完同样走 releaseMemory + applyPendingReload + 释放，绝不与全量轮并发。
func (app *App) runGroupCheck(onlyGroup string) (err error) {
	released := false
	defer func() {
		// 在 deferred 闭包内直接 recover() 并取全栈（见 deferRecoverCheck）。
		r := recover()
		stack := debug.Stack()
		panicked := r != nil
		deferRecoverCheck(app, &released, r, stack)
		if panicked && err == nil {
			err = fmt.Errorf("单组检测 panic 已恢复: %v", r)
		}
		if !released {
			app.checking.Store(false)
		}
	}()
	if cerr := app.checkProxies(onlyGroup); cerr != nil {
		check.CurrentStepName.Store("检测失败")
		slog.Error("单组检测失败", "组", onlyGroup, "error", cerr)
		err = cerr
	}
	check.CurrentStepName.Store("检测完成")
	releaseMemory()
	app.applyPendingReload()
	app.checking.Store(false)
	released = true
	return err
}

// triggerGroupCheck 是 claim + run 的组合入口，保留旧签名供直接调用。
// started=false 表示未启动；err 非 nil 表示启动前错误或本轮执行失败。
func (app *App) triggerGroupCheck(onlyGroup string) (started bool, err error) {
	started, err = app.claimGroupCheck(onlyGroup)
	if err != nil || !started {
		return started, err
	}
	return true, app.runGroupCheck(onlyGroup)
}

// checkAborted 报告本轮检测是否已被要求中止。
//
// 两个来源都要认：check.ForceClose（WebUI「强制关闭」按钮）与
// app.ctx.Err()（进程关闭路径会先 cancel 再等检测退出）。
// 中止的一轮不得产出正式产物：组循环跳过 save.SaveGroup，
// 收尾跳过 WriteGlobalAnalysisReport。
func (app *App) checkAborted() bool {
	if check.ForceClose.Load() {
		return true
	}
	return app.ctx != nil && app.ctx.Err() != nil
}

// checkProxies 执行代理检测。onlyGroup 为空 = 全量；非空 = 只跑该组
// （单组启动复用同一条流水线：收尾的全量报告合并、SubStats 清空与
// lastCheck 全量计数只在全量轮执行，单组轮只更新目标组产物，见下方分流）。
func (app *App) checkProxies(onlyGroup string) error {
	// 仅测试替换：在入口注入 panic，验证调用方 defer 的恢复确实覆盖生产链路。
	if checkProxiesPanicForTest != nil {
		checkProxiesPanicForTest()
	}
	// 本轮组轮次只在此处递增一次；单组和全量都复用同一流水线。
	round := app.nextGroupRound()
	defer func() {
		state := "failed"
		if app.checkAborted() {
			state = "aborted"
		}
		app.finishOpenGroupAttempts(round, state, "")
	}()
	// 【修复 2026-11-30】在这里初始化代理环境，否则 system-proxy 永不生效。
	//
	// proxy.InitEnvironment 会设置 utils.IsSysProxyAvailable / IsGhProxyAvailable，
	// 而拉取策略（proxy/fetch.go:414）以 IsSysProxyAvailable 为前置门槛。
	// 这两个标志此前只由 GetProxies 设置，而 GetProxies 在按组架构下已无调用者，
	// 于是用户配了 system-proxy 也静默无效、境外订阅源全部直连超时。
	// 放在 checkProxies 入口（每轮检测开始时）执行一次，与 InitMemory 同一时机。
	proxyutils.InitEnvironment()

	if config.Current().PrintProgress {
		slog.Info("启动检测任务", "终端进度条", "显示")
	} else {
		slog.Info("启动检测任务", "终端进度条", "隐藏")
	}

	startTime := time.Now()

	// 内存防护（GOMEMLIMIT + GCPercent）：整轮检测期间生效，结束即恢复。
	// 此前只在 proxy.GetProxies（旧全局入口）里设置，而生产走组级路径，
	// 全程没有内存上限——一份含 YAML 别名的订阅就能把堆撑过 cgroup 限额。
	restoreMem := proxyutils.InitMemory()
	defer restoreMem()

	loadHistoricalCheckRate() // 注入历史速率后再开始检测

	// 订阅源统计（SubStats）以「一轮检测」为生命周期，在轮次入口无条件重置。
	//
	// 原先只在全量轮收尾处清空（见下方 resetSubStats 调用），而单组轮在本函数
	// 中段提前 return，从不经过那段收尾：上一轮或其它组留下的条目连同 ErrMsg
	// 一起残留到本轮。proxy/group_fetch.go 的 mergeSubStatErrMsg 会把已存在的
	// 错误当作「已有失败」保留，本轮同一 URL 即使拉取成功也不清零，旧错误于是
	// 混进本轮的检测报告。
	//
	// 放在拉取之前而不是单组分支 return 之前：无论上一轮以何种方式结束，
	// 本轮都从空表开始，且本轮刚写入的错误不会被误清。
	resetSubStats()

	// 每轮完整检测开始时清空全局节点集合，避免上一轮的节点残留在本轮报告里。
	// 单组轮不清空：全局报告是全量口径，单组重跑不清它（下面收尾也跳过合并重写）。
	if onlyGroup == "" {
		check.ResetGlobalAliveNodes()
		check.ResetGlobalSubAnalysis()
	}

	check.StartProgress()
	defer check.StopProgress()

	// 组循环：按 priority 小→大串行检测各组，组间失败互不影响
	groups := config.ResolveAllGroups(*config.Current())
	slog.Info("开始按组检测", "组数", len(groups))

	var (
		totalResults int
		totalTx      int64
		totalPulled  int
		activeGroups int
	)

	// 每轮检测开始前必须清零强制关闭标志。
	//
	// 唯一的重置点原本在 CheckGroup 内部（check/check.go），而本循环是
	// 「每组开始前先判 ForceClose，为真就 break」——标志为 true 时
	// 永远进不到 CheckGroup，于是永远不被清零。用户在 WebUI 点一次
	// 「强制关闭」之后，后续每一次定时或手动检测都在第 1 组之前就 break，
	// activeGroups=0、disks 上保留上一轮旧报告，表现为「检测完成但 0 节点」，
	// 且只有重启进程才能恢复，无任何自愈路径。
	check.ForceClose.Store(false)

	for _, grp := range groups {
		// 单组轮：只跑目标组，其余组（含其产物）完全不动。
		if onlyGroup != "" && grp.Name != onlyGroup {
			continue
		}
		if !grp.Enabled {
			slog.Info("跳过禁用组", "组", grp.Name)
			continue
		}
		if check.ForceClose.Load() {
			slog.Warn("检测被手动终止，跳过剩余组", "组", grp.Name)
			break
		}

		// attempt 仅在真正开始该组时创建；未轮到或禁用组不会出现 running。
		app.beginGroupAttempt(round, grp.Name)
		slog.Info("开始检测组", "组", grp.Name, "优先级", grp.Priority)
		check.CurrentStepName.Store("检测组: " + grp.Name)

		results, historyNodes, outcome, err := checkGroupForApp(grp)
		if err != nil {
			slog.Error("组检测失败", "组", grp.Name, "err", err)
			app.finishGroupAttempt(round, grp.Name, "failed", err.Error(), outcome.Candidates, outcome.Sources, nil)
			continue
		}

		// 中止轮不落盘：CheckGroup 被取消时会带着残缺 results 返回，
		// 若照常 save.SaveGroup，客户端拉到的 all.yaml 就是半成品。
		if app.checkAborted() {
			slog.Warn("检测已中止，跳过本组落盘，保留上一轮正式产物", "组", grp.Name)
			app.finishGroupAttempt(round, grp.Name, "aborted", "", outcome.Candidates, outcome.Sources, nil)
			break
		}

		activeGroups++
		// results 混含 slow / skipped / 地区过滤节点，可用数必须走 check.CountAlive，
		// 与 save 落盘及 analysis_stats 同一判据；直接 len 会让监控可用率虚高。
		aliveResults := check.CountAlive(results)
		totalResults += aliveResults
		// CheckGroup 内部会把 ProxyCount 重置为「本组节点数」，
		// 必须在每组结束后立刻取走再累加，否则多组会把前组的量覆盖掉。
		totalPulled += int(check.ProxyCount.Load())
		totalTx += int64(check.TotalBytes.Load())

		// 把本组可用节点并入全局集合（按物理指纹去重），供最终合并报告使用。
		// 传组名是为了让报告能按组给出各自的地区分布（同一个节点可能被多组引用）。
		check.CollectGroupAliveNodes(results, grp.Name)

		// 组落盘（all.yaml + mihomo.yaml + history.yaml）
		if !save.SaveGroup(grp, results, historyNodes) {
			// 视图没写成本轮成功就不替换 completed，旧摘要继续代表上次完成。
			app.finishGroupAttempt(round, grp.Name, "failed", "节点视图写入失败，统计仍为上次完成", outcome.Candidates, outcome.Sources, nil)
		} else {
			summaryOK := false
			var summary groupStat
			if saver, saverErr := method.NewLocalSaver(); saverErr == nil {
				summary, summaryOK = aggregateCompletedGroupStat(saver.OutputPath, grp, outcome.Sources)
			}
			if summaryOK {
				app.finishGroupAttempt(round, grp.Name, "completed", "", outcome.Candidates, outcome.Sources, &summary)
			} else {
				app.finishGroupAttempt(round, grp.Name, "failed", "节点视图读取失败，统计仍为上次完成", outcome.Candidates, outcome.Sources, nil)
			}
		}
		slog.Info("组检测完成", "组", grp.Name, "可用节点", aliveResults)
	}

	// 整轮只通知 mihomo 重拉一次：组产物已全部落盘，mihomo 一次拉齐即可
	// 让产物即时对外可用。预算 ctx 在此处（调用前）新建，而不是组循环外：
	// 循环外建会把整轮检测耗时计入 180 秒预算，长检测还没到调用就已超时。
	if activeGroups > 0 && !app.checkAborted() {
		updateSubsCtx, cancelUpdateSubs := utils.NewUpdateSubsContext()
		utils.UpdateSubsWithContext(updateSubsCtx)
		cancelUpdateSubs()
	}

	// 单组轮收尾：组产物已在循环内落盘（save.SaveGroup），全局口径的
	// lastCheck / 全局报告 / SubStats 清空都跳过——那是全量口径，
	// 单组数据冒充全量会把监控数字写错（988% 存活率的前科在此）。
	if onlyGroup != "" {
		slog.Info("单组检测完成", "组", onlyGroup, "可用节点", totalResults)
		return nil
	}

	// 所有组处理完，汇总计数
	app.lastCheck.time.Store(time.Now())
	app.lastCheck.duration.Store(int64(time.Since(startTime).Seconds()))
	// Total 是「拉取到的节点总数」，available 是「测活通过的节点数」。
	// 两者赋同一值会让前端可用率恒为 100%，监控失去意义。
	app.lastCheck.Total.Store(int64(totalPulled))
	app.lastCheck.available.Store(int64(totalResults))
	app.lastCheck.traffic.Store(totalTx)

	// 用「所有组合并去重」的可用节点重写报告。
	// 单组报告每组覆盖一次，最终只剩最后一组的地区分布；这里再写一次全局版，
	// 让报告里的地区/协议/解锁分布反映全部组的全貌。
	//
	// totalPulled 是本轮所有组「拉取节点数」之和，作为全局报告的分母：
	// 若不传，报告会用包级 Progress（最后一组的值），导致前端
	// 「存活率 = 全局可用数 / 单组测活数」出现 988% 这类不可能的数字。
	// 中止轮不重写全局报告：那会把「没跑完的一轮」写成正式统计，
	// 而报告里没有任何字段能表达「这一轮是被中止的」。
	if app.checkAborted() {
		slog.Warn("检测已中止，跳过全局报告落盘，保留上一轮报告")
	} else {
		check.WriteGlobalAnalysisReport(totalPulled)
	}

	check.CurrentStepName.Store("发送通知")
	utils.SendNotifyCheckResult(totalResults, check.CheckTrafficTotal)

	if config.Current().CallbackScript != "" {
		check.CurrentStepName.Store("执行回调脚本")
	}
	utils.ExecuteCallback(totalResults)

	check.CurrentStepName.Store("清理检测缓存")
	proxyutils.ClearCache()

	// 每次运行清理旧缓存，防止多轮执行后失效订阅残留或混淆
	resetSubStats()

	slog.Info("全部组检测完成", "组数", activeGroups, "总可用节点", totalResults)
	return nil
}

// resetSubStats 清空订阅源统计表：SubStats 以「一轮检测」为生命周期。
func resetSubStats() {
	proxyutils.SubStatsMutex.Lock()
	proxyutils.SubStats = make(map[string]proxyutils.SubStat)
	proxyutils.SubStatsMutex.Unlock()
}

// releaseMemory 释放mihomo检测内存
func releaseMemory() {
	cleanupMihomo()

	// 等待底层 xhttp/tcp goroutine 退出释放缓冲区
	waitGoroutinesDrain(30 * time.Second)

	// 连续触发两次 GC，彻底清空 go-yaml 等库的 sync.Pool
	// 第一次 GC：将 sync.Pool 中的存活对象降级到 victim cache
	runtime.GC()
	// 第二次 GC：清空 victim cache，并强制将物理内存还给操作系统
	debug.FreeOSMemory()

	slog.Debug("当前 goroutine 数", "count", runtime.NumGoroutine())

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	slog.Debug("内存状态",
		"HeapInuse", ms.HeapInuse/1024/1024,
		"HeapReleased", ms.HeapReleased/1024/1024,
		"Sys", ms.Sys/1024/1024)
}

// waitGoroutinesDrain 等待残留 goroutine 退出
func waitGoroutinesDrain(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	baseline := runtime.NumGoroutine()

	// 预期正常闲置时的 goroutine 数量大约在 30-50 之间
	for time.Now().Before(deadline) {
		current := runtime.NumGoroutine()
		if current <= baseline/2 || current < 50 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func cleanupMihomo() {
	// 清除 Hosts 映射
	if resolver.DefaultHostMapper != nil {
		resolver.DefaultHostMapper = nil
	}

	// 节点专属解析器由 SetupMihomoDNS 按自定义 DNS 注入，必须与 DefaultResolver
	// 成对清理：只清后者会让旧实例（含 proxy-server-nameserver-policy 规则）
	// 在热重载后继续驻留。置 nil 后 resolver 各入口安全回退 SystemResolver。
	if resolver.ProxyServerHostResolver != nil {
		resolver.ProxyServerHostResolver.ClearCache()
		resolver.ProxyServerHostResolver.ResetConnection()
		resolver.ProxyServerHostResolver = nil
	}

	// 清理 DNS 解析器的内部缓存和长连接，并断开引用
	if resolver.DefaultResolver != nil {
		// 释放内部的 LRU/Map 缓存，断开大量的内存引用
		resolver.DefaultResolver.ClearCache()
		resolver.DefaultResolver.ResetConnection()
		resolver.DefaultResolver = nil
	}

	resolver.ClearCache()
}

// Shutdown 尝试优雅关闭所有子服务与资源
func (app *App) Shutdown() error {
	app.shutdownOnce.Do(func() {
		app.shutdownErr = app.shutdownOnceBody()
	})
	// sync.Once 保证所有调用者阻塞到首遍结束，且一次写入对后到者可见；
	// 后到者返回与首遍相同的错误，不会把关闭失败当成功。
	return app.shutdownErr
}

// shutdownOnceBody 是 Shutdown 的实际关闭流程，由 shutdownOnce 保证只执行一次。
func (app *App) shutdownOnceBody() error {
	// 总预算自入口起算：Flush 也计入 5s 预算，避免它抢占后续
	// cron/checking/watcher/HTTP 等待并整体突破信号层 8s 兜底。
	shutdownDeadline := time.Now().Add(shutdownTimeout)
	slog.Debug("开始关闭应用...")

	// 退出前刷分享统计落盘（防丢统计）
	// 天花板：Flush 自身不可中断；若它阻塞超过总预算，后续等待立即到期，
	// 进程仍由信号层 8s 兜底强退。
	if err := GetShareStore().Flush(); err != nil {
		slog.Error("退出前落盘分享失败", "err", err)
	}

	var lastErr error

	// 停止轮询配置监听 goroutine（inotify 降级模式专用）
	if app.watcherCancel != nil {
		app.watcherCancel()
	}

	// 停掉尚未触发的 inotify 防抖回调：若不拦，它可能在关闭窗口内
	// 触发 onConfigChange → setTimer → close(app.done)，造成二次关闭 panic。
	app.debounceTimerMu.Lock()
	if app.debounceTimer != nil {
		app.debounceTimer.Stop()
		app.debounceTimer = nil
	}
	app.debounceTimerMu.Unlock()

	// 取消上下文，通知各子服务退出（sub-store 等）
	if app.cancel != nil {
		app.cancel()
	}

	// 标记进入关闭流程：之后任何 setTimer（热重载尚未退出的窗口）都不再拉起新定时器。
	// 没有这个标志时，Shutdown 把 done 置 nil 后，若防抖/轮询回调晚一步触发，
	// setTimer 会重建 done 并拉起新 ticker —— 进程明明在退出却又起了个定时 goroutine。
	app.shuttingDown.Store(true)

	// 停止 ticker/cron/updateCron/watcher（如果存在）
	//
	// 【修复 2026-12-04】ticker/cron 的读取同样必须在 timerMu 内：
	// setTimer 在热重载 goroutine 里会把它们置 nil，这里无锁读同一字段
	// 就是 §36.7 的 C-38 那类数据竞争（race detector 会报 WARNING: DATA RACE）。
	// U2：同一 deadline 管 cron 等待、checking 等待、watcher.Close 与 HTTP 关闭，
	// 外加 500ms 收尾，正常路径最坏约 5.5s（Flush 自身阻塞由信号层 8s 兜底强退）。
	app.stopTimerLocked()
	if old := app.takeCron(); old != nil {
		stopCronAndWaitDeadline(old, shutdownDeadline)
	}
	if old := app.takeUpdateCron(); old != nil {
		stopCronAndWaitDeadline(old, shutdownDeadline)
	}

	// APPCORE-05：cancel() 已发（组边界生效），在途组的落盘收尾可能与
	// 进程退出并发被拦腰切断。在 HTTP 关闭之前增加有界等待 checking
	// 落空。NEW-2：与 HTTP 关闭共用同一 shutdownDeadline（5s 总预算），
	// 不再各起独立 5s（最坏叠加约 10s）；超时打 Warn 继续。
	// 天花板：组内不响应 ctx 时只能靠超时兜底；产物一致性靠既有原子写。
	if !app.waitCheckingIdle(shutdownDeadline) {
		slog.Warn("关闭等待超时，仍有检测在进行，继续关闭流程", "budget", "5s")
	}
	// watcher.Close 放 goroutine + select 受剩余 deadline 约束：fsnotify 的
	// Close 在个别平台/状态下可能阻塞，无界等待会吃掉整个停机窗口。
	if werr := app.closeWatcher(shutdownDeadline); werr != nil {
		lastErr = errors.Join(lastErr, fmt.Errorf("关闭配置监听器失败: %w", werr))
		slog.Error("关闭配置监听器失败", "err", werr)
	}

	// 优雅关闭 HTTP 服务
	if app.httpServer != nil {
		// NEW-2：复用同一 shutdownDeadline；若 checking 等待已耗尽预算，
		// WithDeadline 立即到期，HTTP Shutdown 走超时错误分支（不挂死）。
		ctx, cancel := context.WithDeadline(context.Background(), shutdownDeadline)
		defer cancel()
		if err := app.httpServer.Shutdown(ctx); err != nil {
			lastErr = errors.Join(lastErr, errors.New("关闭 HTTP 服务器失败: "+err.Error()))
			slog.Error("关闭 HTTP 服务器失败", "err", err)
		} else {
			// R7：与启动日志同一口径，host:port 写法下只展示纯端口号。
			slog.Info("HTTP 服务器关闭", "port", config.ListenPortNumber(config.Current().ListenPort))
		}
	}

	// 关闭 done 通道以通知定时 goroutine 退出（如果仍在）
	//
	// 【修复 2026-12-04】此前是无锁的 `select` 判空 + `close`：
	//   ① 判空与 close 之间是 TOCTOU，两个 goroutine 可同时通过 default 分支；
	//   ② 它不与 setTimer 互斥，而 setTimer 在同一时刻也在 close(app.done)，
	//      于是「关闭时正好发生配置热重载」就是双 close → panic:
	//      close of closed channel，而且这是进程退出路径，无法 recover。
	//
	// 改为走 stopTimerLocked：整个「判空 + 关闭 + 重建」在 timerMu 内完成，
	// 与 setTimer 的清理段互斥。判空本身也不再必要 —— close 前先置 nil，
	// 由 nil 作为「已关闭」的标记，语义比 select 更明确。
	app.stopTimerLocked()

	// 等待短时间，给子 goroutine 清理时间（作为最小可行方案）
	time.Sleep(500 * time.Millisecond)

	slog.Info("应用已关闭")
	return lastErr
}

// closeWatcher 关闭配置监听器，并把等待约束在 shutdownDeadline 内。
// 先把字段置 nil，避免 Run 的 defer 对同一个 watcher 再次无界 Close；
// 若预算已耗尽，Close 仍在后台 goroutine 里尝试，主流程直接带超时返回。
func (app *App) closeWatcher(deadline time.Time) error {
	if app.watcher == nil {
		return nil
	}
	w := app.watcher
	app.watcher = nil
	return closeWithDeadline("配置监听器", func() error { return watcherClose(w) }, deadline)
}

// closeWithDeadline 在剩余预算内等待 closeFn 返回，超时即返回错误而不阻塞。
// closeFn 放在独立 goroutine 中执行，结果用带缓冲的 channel 接收以免泄漏发送方。
func closeWithDeadline(name string, closeFn func() error, deadline time.Time) error {
	done := make(chan error, 1)
	go func() { done <- closeFn() }()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return fmt.Errorf("%s 关闭超时（总预算已耗尽）", name)
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return fmt.Errorf("%s 关闭超时（剩余预算 %s）", name, remaining.Round(time.Millisecond))
	}
}

// stopCronAndWait 停 cron 并等在跑的 job 退出（有界）。
// APPCORE-05：robfig/cron v3 的 Stop 只发信号立即返回，须 <-ctx.Done()
// 才算停干净。此前三处裸 old.Stop() 丢弃返回值，使「停干净」只是名义。
// 调用方须在锁外调用（沿用「取出与停止分开」约定）。
// 例外：New 后 AddFunc 失败、从未 Start 的 cron 没有在跑 job，直接弃用实例
// 即可（setTimer 解析失败分支），不经本函数。
func stopCronAndWait(c *cron.Cron, timeout time.Duration) {
	stopCronAndWaitDeadline(c, time.Now().Add(timeout))
}

// stopReplacedCron 停止一个已被取出的旧 cron 实例（app-core-9）。
//
// APPCORE-05 要求等 job 真正退出（有界 5s），但当 setTimer 正是由该 cron 的
// job 调用时（cron job → triggerCheck 收尾 → applyPendingReload →
// onConfigChange → setTimer），等待对象就是当前 goroutine，只会耗满超时。
// cronJobDepth > 0 时只 Stop 不等待：Stop 已阻止后续触发，在跑的 job 会在
// 本函数返回后自行收尾，不会挂死。
func (app *App) stopReplacedCron(c *cron.Cron) {
	if c == nil {
		return
	}
	if app.cronJobDepth.Load() > 0 {
		_ = c.Stop()
		return
	}
	stopCronAndWait(c, 5*time.Second)
}

// stopCronAndWaitDeadline 同 stopCronAndWait，但按统一 deadline 计剩余：
// 第二个 cron 不再重新起 5s，总停机仍界在同一预算内（U2）。
func stopCronAndWaitDeadline(c *cron.Cron, deadline time.Time) {
	if c == nil {
		return
	}
	ctx := c.Stop()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		slog.Warn("等待 cron 停止超时，仍有 job 在跑（总预算已耗尽）")
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(remaining):
		slog.Warn("等待 cron 停止超时，仍有 job 在跑", "timeout", remaining.String())
	}
}

// waitCheckingIdle 有界等待 checking 落空（APPCORE-05 关闭等待助手）。
// 与 HTTP 关闭共用同一总预算 deadline 时由调用方传入剩余预算。
func (app *App) waitCheckingIdle(deadline time.Time) bool {
	for time.Now().Before(deadline) {
		if !app.checking.Load() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return !app.checking.Load()
}

// takeCron 取出并清空 cron 字段，整个动作在 timerMu 内完成。
//
// 取出与停止分开是刻意的：cron.Stop 会等待正在执行的 job 结束，
// 持 timerMu 做就等于把热重载/关闭路径堵在锁上。
// 返回 nil 表示没有在跑的调度器（或已被别的 goroutine 取走）。
func (app *App) takeCron() *cron.Cron {
	app.timerMu.Lock()
	defer app.timerMu.Unlock()
	c := app.cron
	app.cron = nil
	return c
}

// takeUpdateCron 取出并清空 updateCron（appcore-1）：与 takeCron 同口径，
// 交换动作在 updateMu 内完成，Stop 由调用方在锁外做（Stop 要等 job 退出）。
func (app *App) takeUpdateCron() *cron.Cron {
	app.updateMu.Lock()
	defer app.updateMu.Unlock()
	c := app.updateCron
	app.updateCron = nil
	return c
}

// setUpdateCron 发布新的 updateCron（appcore-1）：锁内交换，返回被换掉的旧实例。
// 已进入关闭流程时返回 (nil,false) 且不发布——调用方不得启动它（无人会停）。
func (app *App) setUpdateCron(c *cron.Cron) (*cron.Cron, bool) {
	app.updateMu.Lock()
	defer app.updateMu.Unlock()
	if app.shuttingDown.Load() {
		return nil, false
	}
	old := app.updateCron
	app.updateCron = c
	return old, true
}

// getUpdateCron 锁内只读取出 updateCron，不清空（appcore-1）。
func (app *App) getUpdateCron() *cron.Cron {
	app.updateMu.Lock()
	defer app.updateMu.Unlock()
	return app.updateCron
}

// setCron 发布并启动新的 cron 实例，整个动作在 timerMu 内完成。
//
// 与 takeCron 配对：app.cron 的所有读写都经由这两个助手，
// 锁才真正两侧都对上（此前 setTimer 裸写、Shutdown/Run 持锁读，互斥不成立）。
//
// 已进入关闭流程时返回 false 且不发布 —— 调用方必须据此放弃启动，
// 否则会留下一个「创建后无人停」的调度器，在退出窗口里继续触发检测。
func (app *App) setCron(c *cron.Cron) bool {
	app.timerMu.Lock()
	defer app.timerMu.Unlock()
	if app.shuttingDown.Load() {
		return false
	}
	// 锁内 Start：只起一个 goroutine，微秒级，不会把锁堵住。
	c.Start()
	app.cron = c
	return true
}

// stopTimerLocked 停止定时器并关闭 done 通道，整个动作在 timerMu 内完成。
//
// 调用方可以是 setTimer（热重载重建定时器）或 Shutdown（进程退出）。
// 两者共用这一把锁、共用这一段逻辑，是「双 close panic」的唯一根治点：
// 并发调用时后进入者看到的 done 已是 nil，直接返回，不会再 close 一次。
//
// done 置 nil 而不是重建：Shutdown 之后不应再有定时 goroutine 启动，
// 而 setTimer 若在 Shutdown 后再跑，会因为 done == nil 而跳过关闭 —— 这正是
// 期望的行为（进程正在退出，不该再拉起新的 ticker）。
func (app *App) stopTimerLocked() {
	app.timerMu.Lock()
	defer app.timerMu.Unlock()
	if app.done == nil {
		return // 已关闭过，幂等
	}
	close(app.done)
	app.done = nil
	if app.ticker != nil {
		app.ticker.Stop()
		app.ticker = nil
	}
}

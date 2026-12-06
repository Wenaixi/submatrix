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
	"github.com/Wenaixi/submatrix/utils"
	"github.com/fsnotify/fsnotify"
	"github.com/gin-gonic/gin"
	"github.com/metacubex/mihomo/component/resolver"
	"github.com/robfig/cron/v3"
)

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
	// shuttingDown 标记进程已进入关闭流程。
	//
	// 【修复 2026-12-04】Shutdown 把 done 置 nil 之后，若热重载回调
	// （防抖定时器 / 轮询 goroutine）晚一步触发，setTimer 会重建 done
	// 并拉起新 ticker —— 进程正在退出却又起了个定时 goroutine。
	// setTimer 入口读它，为真则直接返回。
	shuttingDown atomic.Bool
	cron *cron.Cron // crontab调度器（代理检测定时任务）
	// updateCron 版本更新定时任务调度器，独立存储以便 SetupUpdateTasks 重调时先停止旧实例，
	// 避免每次配置变更触发重建时 goroutine 持续累积。
	updateCron *cron.Cron
	updateMu   sync.Mutex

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
	store.EnsureDefaultShares(groupNames())
	// 初始化可信代理白名单（分享限速/统计的 XFF 信任依据）
	configureTrustedProxies(config.GlobalConfig.TrustedProxyIPs)
	// 隧道部署但没配白名单时提示后果（只警告，不阻断）
	warnTrustedProxyMissing()

	httpPortAvailable := app.CheckPortConflict()

	if config.GlobalConfig.ListenPort != "" && !httpPortAvailable {
		listenAddr := normalizeListenAddr(config.GlobalConfig.ListenPort)
		if os.Getenv("START_FROM_GUI") == "1" {
			// GUI 模式：记录冲突，跳过启动，让窗口展示提示供用户修改端口
			slog.Warn("HTTP 端口已被其他进程占用，HTTP 服务未启动，请修改端口后重启",
				"addr", listenAddr)
		} else {
			// CLI 模式：端口冲突属于致命错误，直接返回
			return fmt.Errorf("HTTP 端口 %s 已被占用，请修改配置中的 listen-port", listenAddr)
		}
	}

	// 初始化配置文件监听
	if err := app.initConfigWatcher(); err != nil {
		return fmt.Errorf("初始化配置文件监听失败: %w", err)
	}

	app.interval = func() int {
		if config.GlobalConfig.CheckInterval <= 0 {
			return 2880
		}
		if config.GlobalConfig.CheckInterval <= 60 {
			return 60
		}
		return config.GlobalConfig.CheckInterval
	}()

	if config.GlobalConfig.ListenPort != "" {
		if err := app.initHTTPServer(); err != nil {
			return fmt.Errorf("初始化HTTP服务器失败: %w", err)
		}
	}

	// 启动内存监控
	monitor.StartMemoryMonitor()

	// 注册退出前清理逻辑（兜底）
	utils.BeforeExitHook = func() {
	}

	// 注册 ShutdownHook（第二次 Ctrl+C 立即调用）
	utils.ShutdownHook = func() {
		slog.Warn("立即退出程序")
		err := app.Shutdown()
		if err != nil {
			slog.Error("关闭应用失败", "err", err)
		} else {
			os.Exit(0)
		}
	}

	// 设置信号处理器
	app.stopCh = utils.SetupSignalHandler(&check.ForceClose, &app.checking)

	// 添加主程序版本更新和maxmind数据，sub-store前后端资源更新
	app.SetupUpdateTasks()

	return nil
}

// Run 运行应用程序主循环
func (app *App) Run() {
	defer func() {
		if app.watcher != nil {
			_ = app.watcher.Close()
		}
		// 【修复 2026-12-04】ticker/cron 的读取必须在 timerMu 内，理由同 Shutdown：
		// setTimer 在热重载 goroutine 里会把它们置 nil，无锁读就是 C-38 那类数据竞争。
		app.stopTimerLocked()
		app.timerMu.Lock()
		if app.cron != nil {
			app.cron.Stop()
			app.cron = nil
		}
		app.timerMu.Unlock()
		if app.updateCron != nil {
			app.updateCron.Stop()
		}
		if app.watcherCancel != nil {
			app.watcherCancel()
		}
	}()

	app.setTimer()

	// 分享统计定期落盘（每 30 秒；退出时 Shutdown 也会 Flush）
	shareFlushTicker := time.NewTicker(30 * time.Second)
	go func() {
		for range shareFlushTicker.C {
			GetShareStore().Flush()
		}
	}()
	defer shareFlushTicker.Stop()

	if config.GlobalConfig.CronExpression == "" {
		app.triggerCheck()
	}

	// 并发处理 checkChan
	go func() {
		for range app.checkChan {
			go app.triggerCheck()
		}
	}()

	// 阻塞等待 stopCh 被关闭
	<-app.stopCh
	err := app.Shutdown()
	if err != nil {
		slog.Error("关闭应用失败", "err", err)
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

// nextRunTime 计算下一次检测的实际触发时刻。
//
// cron 模式下不能用 cron.Entry.Next——它记录的是本次触发之前的计划时刻，
// 检测耗时超过一个周期时那个时间已经过去，日志会把"过去"当成"下次"。
// 这里统一按当前时刻重新求解，两种模式共用一套口径。
func (app *App) nextRunTime(from time.Time) time.Time {
	if expr := strings.TrimSpace(config.GlobalConfig.CronExpression); expr != "" {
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

// setTimer 根据配置设置定时器
func (app *App) setTimer() {
	// 【修复 2026-11-30】ticker/done 的所有权转移必须在锁内完成，
	// 否则与 triggerCheck 的「判空 + Reset」形成 TOCTOU。
	//
	// 【修复 2026-12-04】关闭 done 的动作抽到 stopTimerLocked，与 Shutdown 共用，
	// 修掉「关闭时正好热重载 → 双 close panic」。
	//
	// 已进入关闭流程则不再拉起新定时器。否则 Shutdown 置 nil 之后，
	// 防抖/轮询回调晚一步触发就会把 ticker 重新建起来。
	if app.shuttingDown.Load() {
		return
	}
	app.stopTimerLocked()
	// 重建 done：本函数要接着拉起新的定时器，需要一个全新的未关闭通道。
	app.timerMu.Lock()
	app.done = make(chan struct{})
	app.timerMu.Unlock()

	// 停止现有cron
	if app.cron != nil {
		app.cron.Stop()
		app.cron = nil
	}

	// 检查是否设置了cron表达式
	if config.GlobalConfig.CronExpression != "" {
		slog.Info("设置 cron 定时计划", "cron", config.GlobalConfig.CronExpression)
		app.cron = cron.New(cron.WithParser(cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)))
		_, err := app.cron.AddFunc(config.GlobalConfig.CronExpression, func() {
			app.triggerCheck()
		})
		if err != nil {
			app.cron.Stop()
			slog.Error("cron 表达式 '" + config.GlobalConfig.CronExpression + "' 解析失败: " + err.Error() + "，将使用检测间隔时间")
			// 使用间隔时间
			app.useIntervalTimer()
		} else {
			app.cron.Start()
			for _, entry := range app.cron.Entries() {
				if entry.Valid() && !entry.Next.IsZero() {
					slog.Warn("激活 cron 检测任务", "next", app.formatNextRunTime(entry.Next, app.cron.Location()))
				}
			}
		}
	} else {
		// 使用间隔时间
		app.useIntervalTimer()
	}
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

// TriggerCheck 供外部调用的触发检测方法
func (app *App) TriggerCheck() {
	select {
	case app.checkChan <- struct{}{}:
		slog.Info("手动触发检测")
	default:
		slog.Warn("已有检测正在进行，忽略本次触发")
	}
}

// triggerCheck 内部检测方法
func (app *App) triggerCheck() {
	// 如果已经在检测中，直接返回
	if !app.checking.CompareAndSwap(false, true) {
		slog.Warn("已有检测正在进行，跳过本次检测")
		return
	}
	defer app.checking.Store(false)

	if err := app.checkProxies(); err != nil {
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

	// 【修复 2026-11-30】先把 checking 清零，再应用配置变更。
	//
	// 原顺序是 releaseMemory() → applyPendingReload()，而 checking 的归零
	// 只由函数开头的 defer 在**返回时**完成 —— 也就是说 applyPendingReload 跑的那一刻
	// checking 必然是 true。于是 onConfigChange 里的
	//   `if app.checking.Load() && !app.waitForIdle(10*time.Second) { pendingReload=true; return false }`
	// 永远走这一支：每轮固定空等 10 秒，pendingReload 被置回 true 且再也不会被清
	// （只有 applyPendingReload 成功时才清，而它在 checking=true 时永不成功）。
	// 结果：延后应用机制整条失效（靠 3 秒轮询兜底才生效），且日志会说
	// 「检测仍在进行」——那一刻检测其实已经结束了，日志与事实相反。
	//
	// 这里在 releaseMemory 之后、applyPendingReload 之前显式清零：
	// 既满足原注释「不要提前放行下一次检测」（releaseMemory 已完成，不存在
	// resolver 并发窗口），也让 applyPendingReload 看到正确的空闲状态。
	// 开头那个 defer 保留不动，它变成幂等的二次保险。
	app.checking.Store(false)

	// 本轮检测已彻底结束（内存也回收完），此时才应用检测期间累计的配置变更，
	// 保证下一轮检测跑在完整的新配置上。
	app.applyPendingReload()
}

// checkProxies 执行代理检测
func (app *App) checkProxies() error {
	// 【修复 2026-11-30】在这里初始化代理环境，否则 system-proxy 永不生效。
	//
	// proxy.InitEnvironment 会设置 utils.IsSysProxyAvailable / IsGhProxyAvailable，
	// 而拉取策略（proxy/fetch.go:414）以 IsSysProxyAvailable 为前置门槛。
	// 这两个标志此前只由 GetProxies 设置，而 GetProxies 在按组架构下已无调用者，
	// 于是用户配了 system-proxy 也静默无效、境外订阅源全部直连超时。
	// 放在 checkProxies 入口（每轮检测开始时）执行一次，与 InitMemory 同一时机。
	proxyutils.InitEnvironment()

	if config.GlobalConfig.PrintProgress {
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

	// 每轮完整检测开始时清空全局节点集合，避免上一轮的节点残留在本轮报告里
	check.ResetGlobalAliveNodes()
	check.ResetGlobalSubAnalysis()

	check.StartProgress()
	defer check.StopProgress()

	// 组循环：按 priority 小→大串行检测各组，组间失败互不影响
	groups := config.ResolveAllGroups(*config.GlobalConfig)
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
		if !grp.Enabled {
			slog.Info("跳过禁用组", "组", grp.Name)
			continue
		}
		if check.ForceClose.Load() {
			slog.Warn("检测被手动终止，跳过剩余组", "组", grp.Name)
			break
		}

		slog.Info("开始检测组", "组", grp.Name, "优先级", grp.Priority)
		check.CurrentStepName.Store("检测组: " + grp.Name)

		results, historyNodes, err := check.CheckGroup(grp)
		if err != nil {
			slog.Error("组检测失败", "组", grp.Name, "err", err)
			continue
		}

		activeGroups++
		totalResults += len(results)
		// CheckGroup 内部会把 ProxyCount 重置为「本组节点数」，
		// 必须在每组结束后立刻取走再累加，否则多组会把前组的量覆盖掉。
		totalPulled += int(check.ProxyCount.Load())
		totalTx += int64(check.TotalBytes.Load())

		// 把本组可用节点并入全局集合（按物理指纹去重），供最终合并报告使用。
		// 传组名是为了让报告能按组给出各自的地区分布（同一个节点可能被多组引用）。
		check.CollectGroupAliveNodes(results, grp.Name)

		// 组落盘（all.yaml + mihomo.yaml + history.yaml）
		save.SaveGroup(grp, results, historyNodes)
		slog.Info("组检测完成", "组", grp.Name, "可用节点", len(results))

		// 让组产物即时对外可用（网关 /group/<name>/* ）
		utils.UpdateSubs()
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
	check.WriteGlobalAnalysisReport(totalPulled)

	check.CurrentStepName.Store("发送通知")
	utils.SendNotifyCheckResult(totalResults, check.CheckTrafficTotal)

	if config.GlobalConfig.CallbackScript != "" {
		check.CurrentStepName.Store("执行回调脚本")
	}
	utils.ExecuteCallback(totalResults)

	check.CurrentStepName.Store("清理检测缓存")
	proxyutils.ClearCache()

	// 每次运行清理旧缓存，防止多轮执行后失效订阅残留或混淆
	proxyutils.SubStatsMutex.Lock()
	proxyutils.SubStats = make(map[string]proxyutils.SubStat)
	proxyutils.SubStatsMutex.Unlock()

	slog.Info("全部组检测完成", "组数", activeGroups, "总可用节点", totalResults)
	return nil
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

	// 动清理 DNS 解析器的内部缓存和长连接，并断开引用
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
	slog.Debug("开始关闭应用...")

	// 退出前刷分享统计落盘（防丢统计）
	GetShareStore().Flush()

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
	app.stopTimerLocked()
	app.timerMu.Lock()
	if app.cron != nil {
		app.cron.Stop()
		app.cron = nil
	}
	app.timerMu.Unlock()
	if app.updateCron != nil {
		app.updateCron.Stop()
	}
	if app.watcher != nil {
		lastErr = app.watcher.Close()
	}

	// 优雅关闭 HTTP 服务
	if app.httpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := app.httpServer.Shutdown(ctx); err != nil {
			lastErr = errors.New("关闭 HTTP 服务器失败: " + err.Error())
			slog.Error("关闭 HTTP 服务器失败", "err", err)
		} else {
			listenPort := strings.TrimPrefix(config.GlobalConfig.ListenPort, ":")
			slog.Info("HTTP 服务器关闭", "port", listenPort)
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

package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/creativeprojects/go-selfupdate"
)

// 自更新的发布来源。
//
// 此前这里指向 sinspired/subs-check-pro —— 那是**另一个项目**的仓库。
// go-selfupdate 会把该仓库的 release 资产下载下来并 rename 覆盖当前可执行文件，
// 也就是说一次自动更新就会把本程序换成结构完全不同的别的项目。
// 现改为本仓自己的发布地址（module 路径即 github.com/Wenaixi/submatrix）。
const (
	releaseRepoOwner = "Wenaixi"
	releaseRepoName  = "submatrix"
	// releaseAssetPrefix 是 goreleaser 产出的资产名前缀，用于拼 checksum 文件名。
	// 必须与 .goreleaser.yaml 的 project_name 保持一致，否则校验文件找不到、
	// 自更新会因校验失败静默不生效。
	releaseAssetPrefix = "submatrix"
)

// errUpdateAborted 标记「下载 goroutine 超时未退出」：旧 goroutine 可能
// 还在写同一 exe 文件，整轮更新必须中止，不能进下一策略。
var errUpdateAborted = errors.New("更新已中止：下载 goroutine 未退出")

var (
	originExePath string                                                            // exe路径,避免linux syscall路径错误
	repo          = selfupdate.NewRepositorySlug(releaseRepoOwner, releaseRepoName) // 更新仓库
	arch          = getArch()                                                       // 架构映射
	isSysProxy    atomic.Bool                                                       // 系统代理是否可用
)

// lastNotify 记录「上次提示过哪个版本、什么时候」。
//
// 【修复 2026-11-30】加锁。启动期探测 goroutine（runStartupUpdateCheck）与
// 定时任务 goroutine（SetupUpdateTasks 的 cron 回调）会并发读写它，
// 两个字段可能撕裂（去重判断用到半新半旧的值）—— race detector 实锤。
// isSysProxy 与 app.latestVersion 同理（后者在 /api/version handler 里无锁读）。
var lastNotify struct {
	mu      sync.Mutex
	version string
	time    time.Time
}

// 获取当前架构映射,和GitHub release对应
func getArch() string {
	archMap := map[string]string{
		"amd64": "x86_64",
		"386":   "i386",
		"arm64": "aarch64",
		"arm":   "armv7",
	}
	if mapped, ok := archMap[runtime.GOARCH]; ok {
		return mapped
	}
	return runtime.GOARCH
}

// NEW-3：已删除与 newGitHubClient 完全等价的 newDirectGitHubClient 与零调用的
// directTransport。go-selfupdate 的 NewGitHubSource 不暴露 HTTPClient 注入面，
// 故「探测独立 Transport 直连（Proxy=nil）」在此库形态下无法落地——探测仍走库
// 默认 client（可能读 env 代理），保留此注释作为唯一的限制出处。
// APPCORE-08 已达成的一半（普通分发：本文件内探测/策略谁都不再永久清 env）
// 不依赖这两个函数名：探测路径只调用 newGitHubClient，不改全局 env。

// 创建 GitHub 客户端
func newGitHubClient(useToken bool) (*selfupdate.GitHubSource, error) {
	cfg := selfupdate.GitHubConfig{}
	token := config.GlobalConfig.GithubToken
	hasValidToken := utils.IsValidGitHubToken(token)

	if useToken && hasValidToken {
		cfg.APIToken = token
	}
	return selfupdate.NewGitHubSource(cfg)
}

// 创建 Updater
func newUpdater(client *selfupdate.GitHubSource, checksumFile string, withValidator bool) (*selfupdate.Updater, error) {
	cfg := selfupdate.Config{
		Source: client,
		Arch:   arch,
		// 是否检测与发布版本
		Prerelease: config.GlobalConfig.Prerelease,
	}
	if withValidator {
		// 验证 checksumFile file,适合goreleaser默认创建的验证文件
		cfg.Validator = &selfupdate.ChecksumValidator{UniqueFilename: checksumFile}
	}
	return selfupdate.NewUpdater(cfg)
}

// InitUpdateInfo 检查是否为重启进程
func (app *App) InitUpdateInfo() {
	if os.Getenv("SUBS_CHECK_RESTARTED") == "1" {
		slog.Info("版本更新成功")
		os.Unsetenv("SUBS_CHECK_RESTARTED")
	}
}

// detectSuccessNotify 发送新版本通知
func detectSuccessNotify(currentVersion string, latest *selfupdate.Release) {
	// appcore-11：去重检查与登记同一临界区原子完成（先登记再通知）。
	// 此前查、发、登记三段，两个探测 goroutine 可同时通过判重各发一次。
	latestVersion := latest.Version()
	lastNotify.mu.Lock()
	if lastNotify.version == latestVersion &&
		time.Since(lastNotify.time) < 7*24*time.Hour {
		lastNotify.mu.Unlock()
		return
	}
	lastNotify.version = latestVersion
	lastNotify.time = time.Now()
	lastNotify.mu.Unlock()

	isGUI := os.Getenv("START_FROM_GUI") != ""
	isDockerEnv := isDocker()
	autoUpdate := config.GlobalConfig.EnableSelfUpdate

	// 是否需要提示（任一条件满足）
	needNotify := !autoUpdate || isDockerEnv

	if needNotify {
		slog.Warn("发现新版本",
			"当前版本", currentVersion,
			slog.String("最新版本", latest.Version()),
		)
	}

	// 提示用户开启自动更新（仅 CLI 且未开启自动更新）
	if !isGUI && !isDockerEnv && !autoUpdate {
		slog.Info("建议开启更新，在配置文件添加 update: true")
	}

	if needNotify {
		fmt.Printf("\033[32m🔎 详情查看: https://github.com/%s/%s\033[0m\n", releaseRepoOwner, releaseRepoName)

		var updateHint string
		switch {
		case isDockerEnv:
			updateHint = fmt.Sprintf("docker pull wenxiloveyou/%s:%s", releaseRepoName, latest.Version())
		case isGUI:
			updateHint = "GUI内核: " + latest.AssetURL
		default:
			updateHint = latest.AssetURL
		}

		fmt.Println("🔗 手动更新:", updateHint, "\033[0m")

		// 发送更新成功通知
		utils.SendNotifyDetectLatestRelease(
			currentVersion,
			latest.Version(),
			isDockerEnv, isGUI,
			updateHint,
		)
	}
}

// updateSuccess 更新成功处理。
//
// 【修复 2026-12-12】按平台分开处理，因为「重启失败」在两边该做什么不同。
//
// 非 Windows：restartSelf 走 syscall.Exec，成功即不返回。所以必须先重启、
// 失败时让服务保持运行。原实现是「先 Shutdown 再 restartSelf」，而 Shutdown
// 已经关掉 httpServer 与 ticker/cron/watcher —— 之后 restartSelf 失败就没有
// 任何可回退的运行态：进程既不退出也不重启，表现为「面板连不上、检测不再运行」，
// 且 restartSelf 的返回值被丢弃，日志里连重启失败都看不到。
//
// Windows：分支内部成功后 os.Exit(0) 永不返回，两个进程会抢同一端口，
// 因此仍保持「先 Shutdown 再 restartSelf」；但 Start 失败必须以非零码退出，
// 交给 supervisor 拉起，不能静默留下半死进程。
//
// 【死锁修复 2026-12-15】锁序约定：updateMu 是更新全流程门闩，
// CheckUpdateAndRestart 持它调用本函数；Shutdown 内 takeUpdateCron 再次抢
// updateMu，Go mutex 不重入，同 goroutine 自锁。本函数的 Windows 重启段
// （Shutdown + restartSelf）必须在释放 updateMu 之后执行：
// CheckUpdateAndRestart 先算出成功要重启的版本串并释放门闩，再调本函数；
// 释放后门闩被重启瞬间重抢只会让下一轮更新 TryLock 跳过，不破坏
// 「同一时刻只有一个更新执行」（新进程未起前旧进程已退出/被 Exec 替换）。
// 非 Windows 的 syscall.Exec 不经 Shutdown，原可持锁执行，但两条路径统一
// 释锁后重启，语义不变且可测；失败回滚（保持运行/非零退出）仍在本函数内。
func (app *App) updateSuccess(current string, latest string, silentUpdate bool) {
	slog.Info("更新成功，准备重启...")

	// 发送更新成功通知
	utils.SendNotifySelfUpdate(current, latest)

	if runtime.GOOS == "windows" {
		if err := app.Shutdown(); err != nil {
			slog.Error("自动更新进程关闭应用失败", "err", err)
		}
		if err := restartSelf(silentUpdate); err != nil {
			slog.Error("自动更新后重启失败，服务已停止，需要手动启动", "err", err)
			os.Exit(1)
		}
		return
	}

	if err := restartSelf(silentUpdate); err != nil {
		slog.Error("自动更新后重启失败，服务保持运行，请手动重启", "err", err)
	}
}

// updateRestart 为「更新成功后重启」的可替身入口（仅测试替身）。
// 生产经 restartAfterUpdateForTest 转发到 updateSuccess；测试替身借此在
// 释放 updateMu 之后验证 Shutdown 不再自锁，且不真重启/不真退出进程。
var updateRestartForTest func(app *App, current string, latest string, silent bool)

func (app *App) restartAfterUpdate(current string, latest string, silent bool) {
	if updateRestartForTest != nil {
		updateRestartForTest(app, current, latest, silent)
		return
	}
	app.updateSuccess(current, latest, silent)
}

// restartSelf 跨平台自启
func restartSelf(silentUpdate bool) error {
	exe := originExePath
	if runtime.GOOS == "windows" {
		if silentUpdate {
			return restartSelfWindowsSilent(exe)
		}
		return restartSelfWindows(exe)
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}

// selfRestartCommand 构造「重新启动本程序」的命令。
//
// 【修复 2026-12-12】每个启动参数都要作为独立参数传：此前 Windows 分支把
// strings.Join(os.Args[1:], " ") 的结果当成单个参数交给子进程，重启后所有
// 启动参数被压成一条，行为直接变形。
func selfRestartCommand(exe string) *exec.Cmd {
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "SUBS_CHECK_RESTARTED=1")
	return cmd
}

// Windows 平台重启方案。
//
// 【修复 2026-12-12】不再经 cmd.exe 拼 start 命令：
//   - exe 与参数原样拼接时，含空格的安装路径（C:\Program Files\...）会被
//     start 当成窗口标题，cmd 报「找不到文件」，而 cmd.exe 自己启动成功，
//     于是代码接着 os.Exit(0)：老进程退出、新进程没起来，错误随窗口关闭丢失；
//   - 参数不转义同时构成 shell 注入面（os.Args 由启动方控制）。
//
// 代价：不再新开控制台窗口，子进程继承当前控制台。若确实需要新窗口，
// 应在独立的 //go:build windows 文件里设
// SysProcAttr{CreationFlags: CREATE_NEW_CONSOLE}，不能写进本文件 ——
// 本文件没有 build tag，Windows 专属常量会让 Linux 编译失败。
func restartSelfWindows(exe string) error {
	cmd := selfRestartCommand(exe)

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新进程失败: %w", err)
	}

	slog.Warn("\033[32m🚀 已重启新进程...\033[0m")

	os.Exit(0)
	return nil
}

// Windows 平台重启方案,会在当前窗口,但无法接收ctrl+c信号
func restartSelfWindowsSilent(exe string) error {
	cmd := selfRestartCommand(exe)

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新进程失败: %w", err)
	}

	slog.Info("\033[32m🚀 即将重启...\033[0m")

	os.Exit(0)
	return nil
}

// 单次尝试更新（带超时）
// appcore-3：每条策略独立新 ctx（只保留单策略超时），不再继承探测段的 30s
// 父 ctx——探测一超时就会连带取消全部下载策略，一次慢探测让整轮更新作废。
func tryUpdateOnce(latest *selfupdate.Release,
	exe string, assetURL, validationURL string, clearProxy bool, label string, useToken bool,
) error {
	if clearProxy {
		slog.Info("清理系统代理", slog.String("strategy", label))
		// APPCORE-08：快照→清除→恢复成段。整段在既有 env 写锁（proxyEnvMu，
		// 经 Snapshot/Restore 助手）内串行；恢复后下一策略快照即原始 env。
		snap := utils.SnapshotProxyEnv()
		defer utils.RestoreProxyEnv(snap)
		utils.UnsetAllProxyEnvVars()
	}

	// 为本次请求单独构建干净的 Client 和 Updater
	client, err := newGitHubClient(useToken)
	if err != nil {
		return fmt.Errorf("创建客户端失败: %w", err)
	}
	checksumFile := releaseAssetPrefix + "_" + latest.Version() + "_checksums.txt"
	updater, err := newUpdater(client, checksumFile, true)
	if err != nil {
		return fmt.Errorf("创建更新器失败: %w", err)
	}

	// 浅拷贝 Release 对象，防止将当前策略拼装的 Proxy URL 污染给后续的其他策略
	attemptRelease := *latest
	attemptRelease.AssetURL = assetURL
	attemptRelease.ValidationAssetURL = validationURL

	slog.Info("正在更新", slog.String("策略", label))

	// 设置下载新版本单个策略超时,如未在配置文件内设置,默认为2分钟
	updateTimeout := 2 * time.Minute
	if config.GlobalConfig.UpdateTimeout > 0 {
		slog.Debug("设置更新超时", slog.Int("分钟", config.GlobalConfig.UpdateTimeout))
		updateTimeout = time.Duration(config.GlobalConfig.UpdateTimeout) * time.Minute
	}

	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()

	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		errCh <- updater.UpdateTo(ctx, &attemptRelease, exe)
	}()

	// drainErrCh 限时排空：等下载 goroutine 真退出（done 关闭）。
	// 超时未退出返回 false，调用方中止整轮更新——旧 goroutine 若继续
	// 写同一 exe 文件会与下一策略并发踩踏，不能放行。
	drainErrCh := func() bool {
		select {
		case <-errCh:
			return true
		case <-done:
			return true
		case <-time.After(5 * time.Second):
			slog.Error("更新超时后下载 goroutine 未退出，中止整轮更新", slog.String("strategy", label))
			return false
		}
	}

	select {
	case <-ctx.Done():
		if ctx.Err() == context.DeadlineExceeded {
			slog.Error("更新超时", slog.String("strategy", label))
		}
		if !drainErrCh() {
			return fmt.Errorf("%w: %w", errUpdateAborted, ctx.Err())
		}
		return ctx.Err()
	case err := <-errCh:
		return err
	}
}

// detectLatestReleaseCtx 是带上下文的探测实现。
//
// 此前直接用 context.Background() 无超时：GitHub 黑洞时请求可以挂死在
// TCP 连接/响应读取上没有任何上限，调用方（启动路径）若同步等待就会
// 被整段拖住。调用方传入的 ctx 必须有界，30s 为约定上限。
func (app *App) detectLatestReleaseCtx(ctx context.Context) (*selfupdate.Release, bool, error) {
	token := config.GlobalConfig.GithubToken
	hasValidToken := utils.IsValidGitHubToken(token)

	// APPCORE-08：探测路径禁止改全局 env。无 token 时不再
	// UnsetAllProxyEnvVars（那会把宿主 proxy 永久删掉）。NEW-3 已删除等价
	// 封装 newDirectGitHubClient/directTransport（库默认 client 仍可能读
	// env，见其删除处注释）
	if hasValidToken {
		isSysProxy.Store(utils.GetSysProxy())
	}

	// Detect 调用的是 GitHub 官方 API 接口，强制使用 Token 以防止限流
	client, err := newGitHubClient(hasValidToken)
	if err != nil {
		return nil, false, fmt.Errorf("创建 GitHub 客户端失败: %w", err)
	}

	updaterProbe, err := newUpdater(client, "", false)
	if err != nil {
		return nil, false, fmt.Errorf("创建探测用 updater 失败: %w", err)
	}

	latest, found, err := updaterProbe.DetectLatest(ctx, repo)
	if err != nil {
		return nil, false, fmt.Errorf("检查更新失败: %w", err)
	}
	if !found {
		return nil, false, nil
	}

	// 此时探测到了 latest 版本，重新创建带验证器的 updater 获取包含 ValidationAssetID 信息的 Release 对象
	// 否则 go-selfupdate 在后续下载时 ValidationAssetID 为 0，触发 404 或下载到无效 HTML
	checksumFile := releaseAssetPrefix + "_" + latest.Version() + "_checksums.txt"
	updaterWithVal, err := newUpdater(client, checksumFile, true)
	if err == nil {
		if valLatest, valFound, valErr := updaterWithVal.DetectLatest(ctx, repo); valErr == nil && valFound {
			latest = valLatest
		} else {
			slog.Warn("尝试获取校验文件信息失败，请检查 checksum 文件是否存在", slog.Any("err", valErr))
		}
	}

	if strings.HasPrefix(app.version, "dev-") {
		slog.Warn("当前为开发/调试版本，不执行自动更新")
		slog.Info("最新版本", slog.String("version", latest.Version()))
		slog.Info("手动更新", slog.String("url", latest.AssetURL))
		return nil, false, nil
	}

	currentVersion := app.originVersion

	curVer, err := semver.NewVersion(currentVersion)
	if err != nil {
		return nil, false, fmt.Errorf("版本号解析失败: %w", err)
	}
	if !latest.GreaterThan(curVer.String()) {
		slog.Debug("已是最新版本", slog.String("version", currentVersion))
		return nil, false, nil
	}

	app.latestVersion.Store(latest.Version())
	// 发送新版本通知
	detectSuccessNotify(currentVersion, latest)

	return latest, true, nil
}

// CheckUpdateAndRestart 检查并自动更新
// appcore-4：入口统一 updateMu（TryLock 失败直接返回）：定时回调此前在
// goroutine 里裸调本函数、内部又等它返回，回调锁与本函数不在同一临界区，
// 启动探测与定时更新可并发跑两轮；现在启动路也走同一把门闩。
func (app *App) CheckUpdateAndRestart(silentUpdate bool) {
	if !app.updateMu.TryLock() {
		slog.Info("已有更新流程在进行，跳过本次检查")
		return
	}
	// 【死锁修复 2026-12-15】锁序约定：updateMu 门闩只护到「下载成功」为止；
	// 成功路径必须先解锁再重启（Windows 的 Shutdown→takeUpdateCron 还要抢
	// updateMu，同 goroutine 持锁自锁）。unlock 幂等：成功分支先 unlock 再
	// restartAfterUpdate，其余 return 沿 defer 解锁。释放后门闩被下一轮
	// TryLock 抢到只是一次探测检查，不会跟旧进程的重启并发——旧进程正退出/
	// 被 Exec 替换，新进程未起前无第二轮下载（下载段全在锁内）。
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			app.updateMu.Unlock()
		}
	}
	defer unlock()
	succeedAndRestart := func(currentVersion, latestVersion string) {
		unlock()
		app.restartAfterUpdate(currentVersion, latestVersion, silentUpdate)
	}

	// 探测段一个独立的 30s 上限，用完即 cancel，绝不贯穿后续下载策略
	//（各策略在 tryUpdateOnce 里各建新 ctx、保留单策略超时）。
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	latest, needUpdate, err := app.detectLatestReleaseCtx(ctx)
	cancel()
	if err != nil {
		slog.Error("探测最新版本失败", slog.Any("err", err))
		return
	}
	if !needUpdate || latest == nil {
		return
	}

	// 更新前检测系统代理环境
	isSysProxy.Store(utils.GetSysProxy())

	// 开发版逻辑：不更新，只提示
	if strings.HasPrefix(app.version, "dev") {
		slog.Warn("当前为开发/调试版本，不执行自动更新")
		slog.Info("最新版本", slog.String("version", latest.Version()))
		slog.Info("手动更新", slog.String("url", latest.AssetURL))
		return
	}

	currentVersion := app.originVersion

	// 正式版逻辑：严格 semver 比较
	curVer, err := semver.NewVersion(currentVersion)
	if err != nil {
		slog.Error("版本号解析失败", slog.String("version", currentVersion), slog.Any("err", err))
		return
	}
	if !latest.GreaterThan(curVer.String()) {
		slog.Debug("已是最新版本", slog.String("version", currentVersion))
		return
	}

	slog.Warn(fmt.Sprintf("检测到新版本，自动更新重启：%s -> %s", curVer.String(), latest.Version()))

	exe, err := os.Executable()
	if err != nil {
		slog.Error("获取当前可执行文件失败", slog.Any("err", err))
		return
	}
	originExePath = exe

	// 更新策略逻辑
	if runUpdateStrategies(latest, exe, tryUpdateOnce, func() { succeedAndRestart(currentVersion, latest.Version()) }) {
		return
	}
}

// updateStrategyFunc 是单条更新策略的可替换形态（生产为 tryUpdateOnce）。
type updateStrategyFunc func(latest *selfupdate.Release, exe string, assetURL, validationURL string, clearProxy bool, label string, useToken bool) error

// runUpdateStrategies 按现行三策略顺序执行整轮更新：任一非末位策略
// 返回包装 errUpdateAborted（下载 goroutine 超时未退出）即整轮中止，
// 不进下一策略；成功由 onSuccess 收尾并返回 true，全部失败返回 false
// 并记「所有更新策略均失败」收尾日志。
// 策略函数参数化只为行为级测试替身注入（替身序列第一策略返回包装
// errUpdateAborted 时断言第二策略调用次数为 0），生产传 tryUpdateOnce。
func runUpdateStrategies(latest *selfupdate.Release, exe string, tryOnce updateStrategyFunc, onSuccess func()) bool {
	// 更新策略逻辑
	ghProxyCh := make(chan bool, 1)
	go func() { ghProxyCh <- utils.GetGhProxy() }()

	// 辅助函数：安全拼接代理URL，防止出现 "https://ghproxy.com/" 的废弃下载链接
	getProxyValURL := func(ghProxy, valURL string) string {
		if valURL == "" {
			return ""
		}
		return ghProxy + valURL
	}

	// aborted 表示刚失败的策略是「下载 goroutine 未退出」：旧 goroutine
	// 可能仍在写同一 exe，命中即整轮收尾，不进下一策略。
	aborted := func(err error) bool { return errors.Is(err, errUpdateAborted) }

	if isSysProxy.Load() {
		// 策略 1：系统代理 - 直连官方地址 -> 安全，允许带 Token (useToken: true)
		if err := tryOnce(latest, exe, latest.AssetURL, latest.ValidationAssetURL, false, "使用系统代理", true); err == nil {
			onSuccess()
			return true
		} else {
			slog.Error("策略更新失败", slog.String("strategy", "使用系统代理"), slog.Any("err", err))
			if aborted(err) {
				return false
			}
		}

		// 策略 2：GitHub 代理
		var isGhProxy bool
		select {
		case isGhProxy = <-ghProxyCh:
		case <-time.After(10 * time.Second):
			isGhProxy = false
		}

		// 策略 2：GitHub 代理 - 走第三方地址 -> 危险！必须禁用 Token (useToken: false)
		if isGhProxy {
			ghProxy := utils.GithubProxyUsed() // appcore-5-1：命中值走 atomic 快照，不读 GlobalConfig
			if err := tryOnce(latest, exe, ghProxy+latest.AssetURL, getProxyValURL(ghProxy, latest.ValidationAssetURL), true, "使用 GitHub 代理", false); err == nil {
				onSuccess()
				return true
			} else {
				slog.Error("策略更新失败", slog.String("strategy", "使用 GitHub 代理"), slog.Any("err", err))
				if aborted(err) {
					return false
				}
			}
		}

		// 策略 3：原始链接直连兜底 - 官方地址 -> 安全，允许带 Token (useToken: true)
		if err := tryOnce(latest, exe, latest.AssetURL, latest.ValidationAssetURL, true, "使用原始链接", true); err == nil {
			onSuccess()
			return true
		} else {
			slog.Error("策略更新失败", slog.String("strategy", "使用原始链接"), slog.Any("err", err))
		}
	} else {
		// 无系统代理时
		var isGhProxy bool
		select {
		case isGhProxy = <-ghProxyCh:
		case <-time.After(10 * time.Second):
			isGhProxy = false
		}

		// 策略 1：GitHub 代理 - 危险！禁用 Token (useToken: false)
		if isGhProxy {
			ghProxy := utils.GithubProxyUsed() // appcore-5-1：命中值走 atomic 快照，不读 GlobalConfig
			if err := tryOnce(latest, exe, ghProxy+latest.AssetURL, getProxyValURL(ghProxy, latest.ValidationAssetURL), true, "使用 GitHub 代理", false); err == nil {
				onSuccess()
				return true
			} else {
				slog.Error("策略更新失败", slog.String("strategy", "使用 GitHub 代理"), slog.Any("err", err))
				if aborted(err) {
					return false
				}
			}
		}

		// 策略 2：原始链接 - 安全，允许带 Token (useToken: true)
		if err := tryOnce(latest, exe, latest.AssetURL, latest.ValidationAssetURL, true, "使用原始链接", true); err == nil {
			onSuccess()
			return true
		} else {
			slog.Error("策略更新失败", slog.String("strategy", "使用原始链接"), slog.Any("err", err))
		}
	}

	slog.Error("所有更新策略均失败，请稍后重试或手动更新", slog.String("url", latest.AssetURL))
	return false
}

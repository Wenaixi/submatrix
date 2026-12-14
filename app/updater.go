package app

import (
	"context"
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
	// 检查是否一周内已提醒过同版本
	lastNotify.mu.Lock()
	prevVersion, prevTime := lastNotify.version, lastNotify.time
	lastNotify.mu.Unlock()
	if prevVersion == latest.Version() &&
		time.Since(prevTime) < 7*24*time.Hour {
		return
	}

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
		fmt.Printf("\033[32m🔎 详情查看: https://github.com/%s/%s\033[0m`n", releaseRepoOwner, releaseRepoName)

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

	// 更新提醒状态
	lastNotify.mu.Lock()
	lastNotify.version = latest.Version()
	lastNotify.time = time.Now()
	lastNotify.mu.Unlock()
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
func tryUpdateOnce(parentCtx context.Context, latest *selfupdate.Release,
	exe string, assetURL, validationURL string, clearProxy bool, label string, useToken bool,
) error {
	if clearProxy {
		slog.Info("清理系统代理", slog.String("strategy", label))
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

	ctx, cancel := context.WithTimeout(parentCtx, updateTimeout)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- updater.UpdateTo(ctx, &attemptRelease, exe)
	}()

	select {
	case <-ctx.Done():
		if ctx.Err() == context.DeadlineExceeded {
			slog.Error("更新超时，切换下一个策略", slog.String("strategy", label))
			return ctx.Err()
		}
		return ctx.Err()
	case err := <-errCh:
		return err
	}
}

// detectLatestRelease 探测最新版本并判断是否需要更新。
//
// 保留无参版本给既有调用点（定时任务），内部用 30s 超时兜底；
// 启动路径走 detectLatestReleaseCtx 自带同一上限，两条路径超时口径一致。
func (app *App) detectLatestRelease() (*selfupdate.Release, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return app.detectLatestReleaseCtx(ctx)
}

// detectLatestReleaseCtx 是带上下文的探测实现。
//
// 此前直接用 context.Background() 无超时：GitHub 黑洞时请求可以挂死在
// TCP 连接/响应读取上没有任何上限，调用方（启动路径）若同步等待就会
// 被整段拖住。调用方传入的 ctx 必须有界，30s 为约定上限。
func (app *App) detectLatestReleaseCtx(ctx context.Context) (*selfupdate.Release, bool, error) {
	token := config.GlobalConfig.GithubToken
	hasValidToken := utils.IsValidGitHubToken(token)

	// 清除系统代理
	if hasValidToken {
		isSysProxy.Store(utils.GetSysProxy())
	} else {
		utils.UnsetAllProxyEnvVars()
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
func (app *App) CheckUpdateAndRestart(silentUpdate bool) {
	// 更新尝试本身已有单策略超时（tryUpdateOnce 内部 2 分钟起），此处给
	// 探测段一个独立的 30s 上限：探测属于版本探测，和下载更新不是一回事，
	// 不能因为能下载就放任探测无限挂。
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	latest, needUpdate, err := app.detectLatestReleaseCtx(ctx)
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
	ghProxyCh := make(chan bool, 1)
	go func() { ghProxyCh <- utils.GetGhProxy() }()

	// 辅助函数：安全拼接代理URL，防止出现 "https://ghproxy.com/" 的废弃下载链接
	getProxyValURL := func(ghProxy, valURL string) string {
		if valURL == "" {
			return ""
		}
		return ghProxy + valURL
	}

	if isSysProxy.Load() {
		// 策略 1：系统代理 - 直连官方地址 -> 安全，允许带 Token (useToken: true)
		if err := tryUpdateOnce(ctx, latest, exe, latest.AssetURL, latest.ValidationAssetURL, false, "使用系统代理", true); err == nil {
			app.updateSuccess(currentVersion, latest.Version(), silentUpdate)
			return
		} else {
			slog.Error("策略更新失败", slog.String("strategy", "使用系统代理"), slog.Any("err", err))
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
			ghProxy := config.GlobalConfig.GithubProxy
			if err := tryUpdateOnce(ctx, latest, exe, ghProxy+latest.AssetURL, getProxyValURL(ghProxy, latest.ValidationAssetURL), true, "使用 GitHub 代理", false); err == nil {
				app.updateSuccess(currentVersion, latest.Version(), silentUpdate)
				return
			} else {
				slog.Error("策略更新失败", slog.String("strategy", "使用 GitHub 代理"), slog.Any("err", err))
			}
		}

		// 策略 3：原始链接直连兜底 - 官方地址 -> 安全，允许带 Token (useToken: true)
		if err := tryUpdateOnce(ctx, latest, exe, latest.AssetURL, latest.ValidationAssetURL, true, "使用原始链接", true); err == nil {
			app.updateSuccess(currentVersion, latest.Version(), silentUpdate)
			return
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
			ghProxy := config.GlobalConfig.GithubProxy
			if err := tryUpdateOnce(ctx, latest, exe, ghProxy+latest.AssetURL, getProxyValURL(ghProxy, latest.ValidationAssetURL), true, "使用 GitHub 代理", false); err == nil {
				app.updateSuccess(currentVersion, latest.Version(), silentUpdate)
				return
			} else {
				slog.Error("策略更新失败", slog.String("strategy", "使用 GitHub 代理"), slog.Any("err", err))
			}
		}

		// 策略 2：原始链接 - 安全，允许带 Token (useToken: true)
		if err := tryUpdateOnce(ctx, latest, exe, latest.AssetURL, latest.ValidationAssetURL, true, "使用原始链接", true); err == nil {
			app.updateSuccess(currentVersion, latest.Version(), silentUpdate)
			return
		} else {
			slog.Error("策略更新失败", slog.String("strategy", "使用原始链接"), slog.Any("err", err))
		}
	}

	slog.Error("所有更新策略均失败，请稍后重试或手动更新", slog.String("url", latest.AssetURL))
}

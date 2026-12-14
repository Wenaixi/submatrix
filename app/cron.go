package app

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/Wenaixi/submatrix/assets"
	"github.com/Wenaixi/submatrix/config"
	"github.com/creativeprojects/go-selfupdate"
	"github.com/robfig/cron/v3"
)

// 判断是否运行在 Docker 容器中
func isDocker() bool {
	if os.Getenv("RUNNING_IN_DOCKER") == "true" {
		return true
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		content := string(data)
		if strings.Contains(content, "docker") ||
			strings.Contains(content, "kubepods") ||
			strings.Contains(content, "containerd") {
			return true
		}
	}
	return false
}

// SetupUpdateTasks 初始化并启动所有后台更新任务（仅在程序启动时调用一次）
func (app *App) SetupUpdateTasks() {
	if app.updateCron == nil {
		app.updateCron = cron.New()
		app.updateCron.Start()
	}

	// 1. 程序启动时触发一次主程序的更新检测
	app.runStartupUpdateCheck()

	// 2. 独立注册各项定时任务
	app.UpdateSelfUpdateCron()
	app.UpdateGeoDBCron()
}

func (app *App) runStartupUpdateCheck() {
	enableSelfUpdate := config.GlobalConfig.EnableSelfUpdate
	updateOnStartup := config.GlobalConfig.UpdateOnStartup
	StartFromGUI := os.Getenv("START_FROM_GUI") != ""
	isDockerEnv := isDocker()

	if isDockerEnv {
		slog.Info("检测到运行在 Docker 容器中, 不执行主程序自动更新")
	}

	// 纯异步：不在这里等探测结果。
	//
	// 此前两条分支都先在子 goroutine 里跑、再在调用方同步等 <-done，
	// 等于还是同步。只有 GitHub 黑洞（连接挂死不返回）时 Initialize
	// 会被拖死：启动接口/监听全部推迟，而本检测结果对启动毫无用处——
	// /api/version 读到的 latestVersion 本就是 atomic.Value，不就绪时
	// 返回空即可。30s 超时由 detectLatestRelease 内部的 ctx 兜底，
	// 哪个分支先进都不会无限挂起。
	if !StartFromGUI && enableSelfUpdate && updateOnStartup && !isDockerEnv {
		go app.CheckUpdateAndRestart(false) // 启动时使用 false
	} else {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), startupUpdateProbeTimeout)
			defer cancel()
			if _, _, err := app.probeLatest(ctx); err != nil {
				slog.Warn("检测主程序更新错误", "error", err)
			}
		}()
	}
}

// probeLatest 是启动版本探测的可替身入口（仅测试替身）。
//
// 测试把 startupProbeForTest 替换为「挂起直到 ctx 取消或测试放行」的慢替身，
// 就能行为级验证 runStartupUpdateCheck 不阻塞返回，而不必真打 GitHub。
// 生产默认走真探测 detectLatestReleaseCtx，行为不变。
func (app *App) probeLatest(ctx context.Context) (*selfupdate.Release, bool, error) {
	if startupProbeForTest != nil {
		return startupProbeForTest(ctx)
	}
	return app.detectLatestReleaseCtx(ctx)
}

// startupProbeForTest 是仅供测试替换的慢探测替身钩子，生产恒为 nil。
var startupProbeForTest func(ctx context.Context) (*selfupdate.Release, bool, error)

// startupUpdateProbeTimeout 是启动版本探测的上限。
// 探测走 GitHub 公开 API，正常在秒级返回；30s 是「网络已经坏了」的
// 判定线，超过这个时间的结果对启动也没有意义。
const startupUpdateProbeTimeout = 30 * time.Second

// UpdateSelfUpdateCron 独立配置/更新主程序定时检测升级任务
func (app *App) UpdateSelfUpdateCron() {
	if app.updateCron == nil {
		return
	}
	// 如果已有任务，先移除，避免重复累加
	if app.idSelfUpdate != 0 {
		app.updateCron.Remove(app.idSelfUpdate)
	}

	schedule := config.GlobalConfig.CronCheckUpdate
	if schedule == "" {
		schedule = "0 12 * * 5" // 默认每周五 12 点
	}

	enableSelfUpdate := config.GlobalConfig.EnableSelfUpdate
	StartFromGUI := os.Getenv("START_FROM_GUI") != ""
	isDockerEnv := isDocker()

	if enableSelfUpdate {
		slog.Debug("主程序将定时更新并重启", "schedule", schedule)
	} else {
		slog.Debug("主程序将定时检测新版本(不自动更新)", "schedule", schedule)
	}

	id, err := app.updateCron.AddFunc(schedule, func() {
		if !app.checking.Load() {
			app.updateMu.Lock()
			defer app.updateMu.Unlock()

			if !StartFromGUI && enableSelfUpdate && !isDockerEnv {
				slog.Debug("定时检测主程序版本更新并自动升级...")
				updateDone := make(chan struct{})
				go func() {
					app.CheckUpdateAndRestart(true)
					close(updateDone)
				}()
				<-updateDone
			} else {
				slog.Debug("定时检测主程序新版本...")
				// 定时任务同样走 30s 上限的探测，与启动路径共用同一有界 ctx。
				// 不再开子 goroutine 再同步等——那等于还是同步，只是多绕一层。
				ctx, cancel := context.WithTimeout(context.Background(), startupUpdateProbeTimeout)
				_, _, err := app.detectLatestReleaseCtx(ctx)
				cancel()
				if err != nil {
					slog.Warn("检测主程序更新错误", "error", err)
				}
			}
		}
	})
	if err != nil {
		slog.Error("注册 定时检测版本更新 任务失败", "error", err)
		return
	}

	app.idSelfUpdate = id
	if entry := app.updateCron.Entry(id); entry.Valid() {
		slog.Debug("设置 主程序检测/更新 任务", "next", app.formatNextRunTime(entry.Next, app.updateCron.Location()))
	}
}

// UpdateGeoDBCron 独立配置 GeoLite2 数据库更新任务
func (app *App) UpdateGeoDBCron() {
	if app.updateCron == nil {
		return
	}
	if app.idGeoDB != 0 {
		app.updateCron.Remove(app.idGeoDB)
	}

	id, err := app.updateCron.AddFunc("0 12 * * 5", func() {
		if !app.checking.Load() {
			app.updateMu.Lock()
			defer app.updateMu.Unlock()
			slog.Debug("定时更新 GeoLite2 数据库...")
			if err := assets.UpdateGeoLite2DB(); err != nil {
				slog.Error("更新 GeoLite2 数据库失败", "error", err)
			}
		}
	})
	if err != nil {
		slog.Error("注册 GeoLite2 更新任务失败", "error", err)
		return
	}

	app.idGeoDB = id
	if entry := app.updateCron.Entry(id); entry.Valid() {
		slog.Debug("设置 GeoLite2 数据库更新 任务", "next", app.formatNextRunTime(entry.Next, app.updateCron.Location()))
	}
}

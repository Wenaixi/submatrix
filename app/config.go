package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/goccy/go-yaml"
	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// initConfigPath 初始化配置文件路径
func (app *App) initConfigPath() error {
	if app.configPath == "" {
		execPath := utils.GetPrivateStorageDir()
		configDir := filepath.Join(execPath, "config")

		if err := os.MkdirAll(configDir, 0o755); err != nil {
			return fmt.Errorf("创建配置目录失败: %w", err)
		}

		app.configPath = filepath.Join(configDir, "config.yaml")
	}
	return nil
}

// loadConfig 加载配置文件
func (app *App) loadConfig() error {
	yamlFile, err := os.ReadFile(app.configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return app.createDefaultConfig()
		}
		return fmt.Errorf("读取配置文件失败: %w", err)
	}

	// 为避免旧配置残留，反序列化到新的实例，然后替换全局配置
	// 先拷贝一份默认值
	newConfig := *config.OriginDefaultConfig
	if err := yaml.Unmarshal(yamlFile, &newConfig); err != nil {
		// 解析失败时尝试用上一次写入前的备份自愈。
		// 此前这里是直接返回错误，于是「POST /api/config 写入了非法 YAML」
		// 会让服务在下次启动时退出码 1、无限重启，且没有任何自动恢复路径。
		// 备份是 updateConfig 每次写盘前留下的，语义上就是「上一个已知可用的配置」。
		if recovered, bakPath := app.tryRecoverFromBackup(err); recovered {
			slog.Warn("配置文件解析失败，已从备份恢复", "backup", bakPath)
			// 递归一次：此时磁盘上已是备份内容，正常情况下必定解析成功。
			// 若仍失败则说明备份也坏了，继续走下面的返回错误。
			return app.loadConfig()
		}
		return fmt.Errorf("解析配置文件失败: %w", err)
	}
	*config.GlobalConfig = newConfig

	// 注入运行时字段：ConfigDir 用于 NewLocalSaver 计算默认输出路径。
	// yaml:"-" 保证其不被反序列化覆盖，此处每次加载后手动填充。
	config.GlobalConfig.ConfigDir = filepath.Dir(app.configPath)

	slog.Info("配置文件读取成功")
	return nil
}

// tryRecoverFromBackup 在配置解析失败时，用最近一份备份覆盖当前文件。
//
// 两道保护：
//   - 当前损坏的文件先改名保留（`.corrupt.<时间戳>`），不直接丢弃，
//     便于事后排查是「用户写坏了」还是「程序写坏了」。
//   - 备份本身必须能解析成功才采用，否则宁可继续报错，
//     避免用一份同样损坏的备份把好文件覆盖掉。
func (app *App) tryRecoverFromBackup(parseErr error) (bool, string) {
	matches, _ := filepath.Glob(app.configPath + ".bak.*")
	if len(matches) == 0 {
		return false, ""
	}

	// 按文件名倒序取最新一份（备份名带 yyyyMMdd-HHmmss，字典序即时间序）
	sort.Strings(matches)
	bakPath := matches[len(matches)-1]

	raw, err := os.ReadFile(bakPath)
	if err != nil {
		return false, ""
	}

	// 备份必须自己也能解析，才值得用来恢复
	probe := *config.OriginDefaultConfig
	if err := yaml.Unmarshal(raw, &probe); err != nil {
		slog.Error("备份文件同样无法解析，放弃自动恢复", "backup", bakPath, "err", err)
		return false, ""
	}

	// 保留损坏现场
	corruptPath := fmt.Sprintf("%s.corrupt.%s", app.configPath, time.Now().Format("20060102-150405"))
	if err := os.Rename(app.configPath, corruptPath); err != nil {
		slog.Error("保留损坏配置现场失败", "err", err)
		return false, ""
	}

	if err := writeFileAtomic(app.configPath, raw, 0o644); err != nil {
		slog.Error("从备份恢复配置失败", "err", err)
		return false, ""
	}

	slog.Error("原配置文件解析失败，已恢复备份", "original_error", parseErr, "corrupt_file", corruptPath)
	return true, bakPath
}

// createDefaultConfig 创建默认配置文件
func (app *App) createDefaultConfig() error {
	slog.Info("配置文件不存在，创建默认配置文件")

	tpl := string(config.DefaultConfigTemplate)

	// 定位未被注释的 sub-store-path 键并设置默认值
	lines := strings.Split(tpl, "\n")
	found := false
	for i, line := range lines {
		// 跳过整行注释
		ltrim := strings.TrimLeft(line, " \t")
		if ltrim == "" || strings.HasPrefix(ltrim, "#") {
			continue
		}
		if strings.HasPrefix(ltrim, "sub-store-path:") {
			found = true
			// 保留原有缩进与冒号后的空白
			indent := line[:len(line)-len(ltrim)]
			colonIdx := strings.Index(ltrim, ":")
			after := ltrim[colonIdx+1:] // 含原有空白与值
			afterTrimLeft := strings.TrimLeft(after, " \t")
			afterSpaces := after[:len(after)-len(afterTrimLeft)]
			raw := strings.TrimSpace(after)

			// 根据原逻辑判定是否需要生成随机路径
			needRandom := false
			if raw == "" || strings.HasPrefix(raw, "#") || raw == "\"\"" || raw == "''" {
				needRandom = true
			}

			val := strings.Trim(raw, "'\"")
			if val == "/" {
				needRandom = true
			}

			if needRandom {
				val = "/" + utils.GenerateRandomString(20)
			} else if !strings.HasPrefix(val, "/") {
				val = "/" + val
			}

			lines[i] = indent + "sub-store-path:" + afterSpaces + "\"" + val + "\""
			slog.Info("已设置 sub-store-path", "path", val)
			break
		}
	}

	if !found {
		// 模板中没有该键，追加在文件末尾
		if !strings.HasSuffix(tpl, "\n") {
			tpl += "\n"
		}
		tpl += "sub-store-path: \"/" + utils.GenerateRandomString(20) + "\"\n"
		lines = strings.Split(tpl, "\n")
	}

	tpl = strings.Join(lines, "\n")

	if err := os.WriteFile(app.configPath, []byte(tpl), 0o644); err != nil {
		return fmt.Errorf("写入默认配置文件失败: %w", err)
	}

	slog.Info("默认配置文件创建成功")
	slog.Info("请编辑配置文件", "路径", app.configPath)
	// 不再直接调用 os.Exit(0)：
	//   - CLI 模式：main.go 检测到 ErrFirstRun 后自行退出
	//   - GUI 模式：frontend/run.go 检测到 ErrFirstRun 后通知前端展示引导信息，不退出进程
	return ErrFirstRun
}

// initConfigWatcher 初始化配置文件监听。
//
// 两条路径同时工作，互为兜底：
//   - inotify：本机文件系统事件，100ms 防抖后触发，响应最快。
//   - 轮询：每 3s stat 一次 mtime。容器内 bind mount 的文件事件不会传进容器内核，
//     inotify 初始化成功也收不到事件，只靠 inotify 会静默失效，因此轮询必须无条件启动。
//
// 两者都调用 tryReloadByModTime()，用同一把锁与同一个 mtime 基准去重，不会重复重载。
func (app *App) initConfigWatcher() error {
	// 0. 记录启动时的 mtime 作为去重基准。
	// 不初始化的话 lastConfigMod 是零值，第一次轮询 tick 必然判定「mtime 前进了」，
	// 会在启动 3 秒后多触发一次 onConfigChange（重启 Sub-Store、重建 cron），
	// 造成服务被重复启动。
	if info, err := os.Stat(app.configPath); err == nil {
		app.lastConfigMod = info.ModTime()
	}

	// 1. 轮询无条件启动
	ctx, cancel := context.WithCancel(context.Background())
	app.watcherCancel = cancel
	go app.pollConfigFile(ctx)

	// 2. 尝试 inotify，失败只记日志，轮询仍在工作
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		slog.Warn("inotify 初始化失败，仅使用轮询监听",
			"error", err,
			"轮询间隔", "3s",
			"提示", "可通过 sysctl fs.inotify.max_user_instances=1024 提高内核限制",
		)
		return nil
	}

	app.watcher = watcher

	// 防抖定时器：避免 VSCode 等编辑器先写临时文件再覆盖产生的连续两次 write 事件。
	// 用 App 字段而不是局部变量，Shutdown 才能 Stop 掉尚未触发的回调。
	go func() {
		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if absPath, _ := filepath.Abs(app.configPath); event.Name != absPath {
					continue
				}
				// 兼容容器外修改
				if event.Op&(fsnotify.Write|fsnotify.Create) != 0 {
					app.debounceTimerMu.Lock()
					if app.debounceTimer != nil {
						app.debounceTimer.Stop()
					}

					// 创建新的定时器，延迟100ms执行
					app.debounceTimer = time.AfterFunc(100*time.Millisecond, func() {
						app.tryReloadByModTime()
					})
					app.debounceTimerMu.Unlock()
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				slog.Error("配置文件监听错误", "error", err)
			}
		}
	}()

	// 监听配置文件所在目录（兼容容器外修改）
	if err := watcher.Add(filepath.Dir(app.configPath)); err != nil {
		slog.Warn("添加 inotify 监听失败，仅使用轮询监听", "error", err, "轮询间隔", "3s")
		_ = watcher.Close()
		app.watcher = nil
		return nil
	}

	slog.Info("配置文件监听已启动", "机制", "inotify + 轮询(3s)")
	return nil
}

// pollConfigFile 定期 stat 配置文件，与 inotify 互为兜底。
// 容器内 bind mount 的文件事件到不了容器内核，这条路径才是容器里真正生效的那条。
// 通过传入的 ctx 控制生命周期，Shutdown() 时调用 app.watcherCancel() 即可退出。
func (app *App) pollConfigFile(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	slog.Info("配置文件轮询监听已启动", "path", app.configPath, "间隔", "3s")
	for {
		select {
		case <-ticker.C:
			app.tryReloadByModTime()
		case <-ctx.Done():
			slog.Info("配置文件轮询监听已停止")
			return
		}
	}
}

// tryReloadByModTime 是配置重载的唯一决策点。
//
// inotify 事件与轮询 tick 都经由这里，用 configModMu 串行化、用 lastConfigMod 去重：
// 只有 mtime 相对上一次重载确实前进时才真正执行 onConfigChange，
// 因此两个机制同时在线也不会重复重载。
//
// 注意：锁内只做 stat 与 mtime 比较（微秒级）。onConfigChange 里有
// ReStartSubStore 这类秒级阻塞调用，若持锁执行会把轮询 tick 与 inotify 事件
// 全部堵死，期间配置的后续修改只能排队。因此副作用在锁外执行，
// 用 reloading 的 CAS 保证「同一时刻只有一次重载在跑」。
//
// 返回值表示「本次是否真正完成了重载」：调用方（applyPendingReload）
// 据此决定是否可以清掉 pendingReload。抢到 reloading 却中途放弃时返回 false，
// 让调用方保持 pending，下一轮再试。
func (app *App) tryReloadByModTime() bool {
	app.configModMu.Lock()
	info, err := os.Stat(app.configPath)
	if err != nil {
		// 文件暂时不可读（编辑器替换中 / 被删除），跳过本轮，下次 tick 再试
		app.configModMu.Unlock()
		return false
	}
	if !info.ModTime().After(app.lastConfigMod) {
		app.configModMu.Unlock()
		return false
	}
	app.lastConfigMod = info.ModTime()
	app.configModMu.Unlock()

	// 已有一轮重载在执行，本次跳过：正在跑的那轮会读到同一个 mtime 的文件
	if !app.reloading.CompareAndSwap(false, true) {
		return false
	}
	defer app.reloading.Store(false)

	// 检测进行中时不要重载：loadConfig 是 `*config.GlobalConfig = newConfig` 的
	// 逐字段整结构覆盖，正在跑的那轮检测会在中途读到「一半新一半旧」的配置
	// （例如 URLs 已换成新订阅，超时还是旧值），且没有锁保护。
	// 变更为「等检测空闲后再应用」，若超时未空闲则记入 pending 由下一轮 tick 重试。
	if app.checking.Load() && !app.waitForIdle(10*time.Second) {
		slog.Info("检测仍在进行，配置变更将在本轮检测结束后应用")
		app.pendingReload.Store(true)
		return false
	}

	// Shutdown 已启动时不再应用变更：此时 Sub-Store/cron 可能已被停止，
	// 再触发 onConfigChange 会去重启已经关闭的服务。
	select {
	case <-app.ctx.Done():
		slog.Debug("应用已关闭，跳过配置重载")
		return false
	default:
	}

	slog.Info("配置文件发生变化，正在重新加载", "mtime", info.ModTime().Format("15:04:05"))
	app.onConfigChange()
	return true
}

// waitForIdle 等待当前检测结束，返回是否在超时前进入空闲。
// 同时监听 ctx：Shutdown 期间不该继续空等 10 秒。
func (app *App) waitForIdle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !app.checking.Load() {
			return true
		}
		select {
		case <-app.ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
	return !app.checking.Load()
}

// applyPendingReload 在检测结束后应用被延后的配置变更。
// 由 triggerCheck 的收尾阶段调用，保证「每轮检测只跑在同一份配置上」。
//
// 不在入口就清掉 pendingReload：原子 CAS 只负责「抢执行权」，
// 若抢到之后因 reloading 冲突 / stat 失败中途返回，配置变更就永久丢失了。
// 改为「真正执行完 onConfigChange 之后才清」，中途失败则让 pending 保持为 true，
// 下一轮 tick 会再次尝试。
func (app *App) applyPendingReload() {
	if !app.pendingReload.Load() {
		return
	}
	slog.Info("上一轮检测已结束，开始应用延后的配置变更")
	// 重新 stat 一次，取到检测期间的最新 mtime。
	// 清零后任何 mtime 都比较「更新」，确保 pending 期间的改动不会被漏掉。
	app.configModMu.Lock()
	app.lastConfigMod = time.Time{}
	app.configModMu.Unlock()

	if app.tryReloadByModTime() {
		app.pendingReload.Store(false)
	}
}

// onConfigChange 配置文件变化时的统一响应逻辑，由 inotify 事件或轮询共同调用。
// reloadConfigAfterSave 在「用户主动保存配置」之后立即重载并生效。
//
// 与文件监听路径（tryReloadByModTime）的区别：
//   - 监听路径会因「检测进行中」把变更推迟到 pendingReload，用户看到的是
//     「保存成功但没生效」；主动保存是用户的显式意图，应当立刻应用。
//   - 主动保存时内存里本来就是用户刚提交的内容，直接走 onConfigChange
//     让定时器、调度等副作用一并重配，与文件变更路径保持同一出口。
//
// 检测进行中时仍不覆盖内存配置（loadConfig 是无锁整结构覆盖），
// 但也不再静默推迟：把 pendingReload 置位，等本轮结束由 applyPendingReload 应用，
// 同时向调用方返回成功——配置已经落盘，语义上确实是保存成功了。
func (app *App) reloadConfigAfterSave() error {
	// 未走完整生命周期（测试直接构造的 App）时只重载配置内容，不重配定时器：
	// onConfigChange 会调用 app.setTimer()，那里依赖 app.ctx，而零值 App 没有 ctx。
	if app.ctx == nil {
		app.configModMu.Lock()
		app.lastConfigMod = time.Time{}
		app.configModMu.Unlock()
		return app.loadConfig()
	}

	if app.checking.Load() {
		app.pendingReload.Store(true)
		slog.Info("检测进行中，配置已落盘并标记为待应用，将在本轮检测结束后生效")
		return nil
	}

	app.onConfigChange()
	return nil
}

// onConfigChange 是配置变更的统一出口：重载配置并重配受影响的定时任务。
func (app *App) onConfigChange() {
	oldCronExpr := config.GlobalConfig.CronExpression
	// 【修复 2026-11-30】interval 有并发读写，读取也要在锁内。
	app.timerMu.Lock()
	oldInterval := app.interval
	app.timerMu.Unlock()

	oldUpdateSwitcher := config.GlobalConfig.EnableSelfUpdate
	oldCronCheckUpdateExpr := config.GlobalConfig.CronCheckUpdate

	if err := app.loadConfig(); err != nil {
		slog.Error("重新加载配置文件失败", "error", err)
		return
	}

	// 热重载后补一次 ensureAPIKey，与启动路径口径一致。
	//
	// 不加这一步的后果：用户在 WebUI 里把 api-key 清空后，启动路径会重新生成，
	// 但热重载路径不会 —— /api 侧拿空值与 header 比对恒失败（全部 401），
	// 而 /group 侧继续用启动时快照的旧 key 通过。两套口径从「不同凭据类型」
	// 进一步分裂成「不同密钥值」，脚本会一半 401 一半 200，极难排查。
	app.ensureAPIKey()

	// 【修复 2026-11-30】热重载时刷新可信代理白名单。
	//
	// configureTrustedProxies 原先只在 app.Initialize()（启动）时调用一次，
	// 于是运维在 WebUI 里改 trusted-proxy-ips、保存（热重载成功、日志显示已保存），
	// 分享限速与日志来源判定仍沿用启动时的旧表 —— 必须重启才生效。
	// 表象是「改完没反应」，极难排查。
	configureTrustedProxies(config.GlobalConfig.TrustedProxyIPs)

	// Sub-Store 已于 2026-11-25 移除：端口冲突校验、服务启停、路径管理
	// 全部不再需要。格式转换改由 save 包在本地完成。

	// 检查测活/测速调度（主测速流程调度）是否发生变化
	if oldCronExpr != config.GlobalConfig.CronExpression || oldInterval != config.GlobalConfig.CheckInterval {
		nextInterval := func() int {
			if config.GlobalConfig.CheckInterval <= 0 {
				return 2880
			}
			if config.GlobalConfig.CheckInterval <= 60 {
				return 60
			}
			return config.GlobalConfig.CheckInterval
		}()
		app.timerMu.Lock()
		app.interval = nextInterval
		app.timerMu.Unlock()
		slog.Warn("检测任务调度设置发生变化，正在重新配置定时器")
		app.setTimer()
	}

	// 检查后台 主程序 更新任务是否发生变化
	if oldCronCheckUpdateExpr != config.GlobalConfig.CronCheckUpdate || oldUpdateSwitcher != config.GlobalConfig.EnableSelfUpdate {
		slog.Warn("版本更新设置变化，重新配置主程序定时更新任务")
		app.UpdateSelfUpdateCron()
	}

}

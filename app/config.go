package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/fsnotify/fsnotify"
	"github.com/goccy/go-yaml"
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
	// 先拷贝一份默认值；默认配置里的非空切片必须深拷贝，
	// 否则发布出去的快照与 OriginDefaultConfig 共享底层数组，
	// 之后任何按元素修改都会同时污染默认模板与其它快照。
	newConfig := *config.OriginDefaultConfig
	newConfig.Platforms = append([]string(nil), newConfig.Platforms...)
	newConfig.NameBlocks = append([]config.NameBlock(nil), newConfig.NameBlocks...)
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
	// 归一化必须在发布之前完成：一旦 Store 出去，快照即视为不可变，
	// 再改就是并发读写的就地写（本轮修复的正是这一点）。
	//
	// 手写 YAML / WebUI 提交的枚举大小写不统一，而消费端（progress 的
	// "stage" 分支、minio 的 "dns"/"path" 分支）按 canonical 小写精确匹配。
	// 解码后统一归一一次，保证大写写法也走对应分支。
	newConfig.ProgressMode = config.NormalizeProgressMode(newConfig.ProgressMode)
	newConfig.S3BucketLookup = config.NormalizeS3BucketLookup(newConfig.S3BucketLookup)

	// 注入运行时字段：ConfigDir 用于 NewLocalSaver 计算默认输出路径。
	// yaml:"-" 保证其不被反序列化覆盖，此处每次加载后手动填充。
	newConfig.ConfigDir = filepath.Dir(app.configPath)

	// 一次原子发布完整快照：读者要么看到旧版本、要么看到新版本，
	// 绝不会读到「一半新一半旧」的字段。
	config.Store(&newConfig)

	slog.Info("配置文件读取成功")
	return nil
}

// rollbackConfigFromDisk 只做磁盘配置的快速加载（整结构替换），
// 不走 reloading CAS、不动定时器与 pendingReload。
// 供 GUI/启动期等已确认无并发重载的入口回滚内存到磁盘值用；
// 热重载/保存路径不要用它（走 ApplyConfigAfterSave 的 CAS 守卫）。
func (app *App) rollbackConfigFromDisk() error {
	return app.loadConfig()
}

// loadConfigIntoTemp 在临时副本上加载磁盘配置并返回结果，绝不触碰
// *全局配置（不整结构替换、不回写任何字段）。
// 供只需读取端口等少量字段的预探路径使用（如 CheckPortConflict）：
// 加载失败时返回 error，调用方据此区分「加载失败」与「端口占用」。
// 磁盘文件不存在时与 loadConfig 同口径返回默认配置副本（不写盘）。
func (app *App) loadConfigIntoTemp() (config.Config, error) {
	raw, err := os.ReadFile(app.configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return *config.OriginDefaultConfig, nil
		}
		return config.Config{}, fmt.Errorf("读取配置文件失败: %w", err)
	}
	loaded := *config.OriginDefaultConfig
	if err := yaml.Unmarshal(raw, &loaded); err != nil {
		return config.Config{}, fmt.Errorf("解析配置文件失败: %w", err)
	}
	return loaded, nil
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

	// 从新到旧逐份尝试（备份名带时间戳，字典序即时间序）。
	// 保留 2 份的用意就在这里：最新一份万一被外部因素破坏，还能退到上一份。
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))

	var bakPath string
	var raw []byte
	for _, candidate := range matches {
		content, readErr := os.ReadFile(candidate)
		if readErr != nil {
			continue
		}
		// 备份必须自己也能解析，才值得用来恢复
		probe := *config.OriginDefaultConfig
		if parseErr := yaml.Unmarshal(content, &probe); parseErr != nil {
			slog.Error("备份文件无法解析，尝试更早的一份", "backup", candidate, "err", parseErr)
			continue
		}
		bakPath, raw = candidate, content
		break
	}
	if bakPath == "" {
		slog.Error("没有可用的配置备份，放弃自动恢复")
		return false, ""
	}

	// 保留损坏现场
	corruptPath := fmt.Sprintf("%s.corrupt.%s", app.configPath, time.Now().Format("20060102-150405"))
	// 「改名保留现场 → 写入备份内容」整段进 configWriteMu（AC-01）：
	// 这是配置自愈的写回，与其他写者串行才不会出现「恢复覆盖了刚
	// 被并发保存写好的新配置」。本函数在 loadConfig 内被调用，
	// 而 loadConfig 本身不持 configWriteMu，故无嵌套。
	var recovered bool
	recoverErr := app.withConfigWrite(func() error {
		var err error
		recovered, err = app.recoverLocked(corruptPath, raw)
		return err
	})
	if recoverErr != nil {
		slog.Error(recoverErr.Error())
		return false, ""
	}
	if !recovered {
		return false, ""
	}

	slog.Error("原配置文件解析失败，已恢复备份", "original_error", parseErr, "corrupt_file", corruptPath)
	return true, bakPath
}

// recoverLocked 是配置自愈的锁内实现，调用方必须已持有 configWriteMu。
//
// 返回值有三种形态，放弃与失败必须分开表达：
//   - (true, nil)：已把损坏文件改名留档并写回备份内容
//   - (false, nil)：放弃，未做任何改动（文件不可读，或已能解析）
//   - (false, err)：改动过程中失败
//
// 不能用 error 表示放弃：withConfigWrite 返回 nil 时，调用方会继续打出
// 「已恢复备份」的假日志并返回 true。
//
// 锁内必须重读复查：进锁前 loadConfig 读到的是解析失败的内容，但并发保存
// （updateConfig 整段持 configWriteMu）可能在这之间已写回一份合法配置。
// 不复查就把刚保存的配置归档、再用更旧的备份覆盖，用户的新配置被静默丢弃。
//
// 已知边界：configWriteMu 只串行进程内的写者。外部编辑器、docker cp 等
// 直接改文件的写者不持这把锁，锁内复查到 rename 之间仍有窗口；
// 更宽的竞态本函数关不掉，被归档的配置会留在 .corrupt.<时间戳> 里兜底。
func (app *App) recoverLocked(corruptPath string, raw []byte) (bool, error) {
	current, err := os.ReadFile(app.configPath)
	if err != nil {
		// 文件已被删除或不可读：没有可归档的损坏现场，放弃自愈。
		slog.Info("配置文件不可读，放弃自愈", "path", app.configPath, "err", err)
		return false, nil
	}
	// 判据是「能否解析」而不是字节相等：并发写者若又写了一份损坏配置，
	// 自愈仍应进行；只有已经可解析才说明合法配置已落盘，必须放弃。
	probe := *config.OriginDefaultConfig
	if yaml.Unmarshal(current, &probe) == nil {
		slog.Info("配置文件已恢复为可解析状态，放弃自愈", "path", app.configPath)
		return false, nil
	}

	if err := os.Rename(app.configPath, corruptPath); err != nil {
		return false, fmt.Errorf("保留损坏配置现场失败: %w", err)
	}
	if err := writeFileAtomic(app.configPath, raw, 0o600); err != nil {
		return false, fmt.Errorf("从备份恢复配置失败: %w", err)
	}
	return true, nil
}

// createDefaultConfig 创建默认配置文件
func (app *App) createDefaultConfig() error {
	slog.Info("配置文件不存在，创建默认配置文件")

	tpl := string(config.DefaultConfigTemplate)

	// 首次创建也走原子写 + 同一把配置写锁（与 loadConfig 的自愈写回
	// 共用同一临界区定义），不再裸 os.WriteFile 整份覆写。
	if err := app.withConfigWrite(func() error {
		return writeFileAtomic(app.configPath, []byte(tpl), 0o600)
	}); err != nil {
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
	return app.reloadByModTime(false)
}

// reloadByModTime 是 tryReloadByModTime 的实际实现。
//
// force 为真时跳过「检测进行中就先等空闲」这一步。调用方是
// applyPendingReload：它在 triggerCheck 收尾阶段运行，而 checking 这时
// 必然为真（checking 的唯一释放点在 applyPendingReload 之后，见 app-core-17）。
// 不跳过的结果是每轮固定空等 10 秒后放弃，延后应用机制整条失效。
func (app *App) reloadByModTime(force bool) bool {
	ok, _ := app.reloadByModTimeInner(force)
	return ok
}

func (app *App) reloadByModTimeInner(force bool) (bool, time.Time) {
	app.configModMu.Lock()
	info, err := os.Stat(app.configPath)
	if err != nil {
		// 文件暂时不可读（编辑器替换中 / 被删除），跳过本轮，下次 tick 再试
		app.configModMu.Unlock()
		return false, time.Time{}
	}
	if !info.ModTime().After(app.lastConfigMod) {
		app.configModMu.Unlock()
		return false, time.Time{}
	}
	modTime := info.ModTime()
	app.configModMu.Unlock()

	// 必须先抢到 reloading 才推进 lastConfigMod：先消费 mtime 再抢 CAS 时，
	// 抢失败的那次变更会被记成「已处理」，后续轮询见 mtime 无前进而永不重试。
	// 抢不到不算失败：置 pendingReload 留待正在跑的那轮或 applyPendingReload
	// 应用；mtime 不动，下个轮询 tick（3s 间隔，无紧循环）会自然重试。
	if !app.reloading.CompareAndSwap(false, true) {
		app.pendingReload.Store(true)
		slog.Info("另一轮配置重载正在进行，本次变更已标记为待应用")
		return false, time.Time{}
	}
	app.configModMu.Lock()
	prevMod := app.lastConfigMod
	if modTime.After(app.lastConfigMod) {
		app.lastConfigMod = modTime
	}
	app.configModMu.Unlock()
	defer app.reloading.Store(false)

	// 检测进行中时不要重载：loadConfig 是 `一次原子快照发布` 的
	// 逐字段整结构覆盖，正在跑的那轮检测会在中途读到「一半新一半旧」的配置
	// （例如 URLs 已换成新订阅，超时还是旧值），且没有锁保护。
	// 变更为「等检测空闲后再应用」，若超时未空闲则记入 pending 由下一轮 tick 重试。
	if !force && app.checking.Load() && !app.waitForIdle(10*time.Second) {
		slog.Info("检测仍在进行，配置变更将在本轮检测结束后应用")
		// R7：等空闲超时同样要回滚 lastConfigMod（与下方 onConfigChange 失败分支同口径）。
		// 本轮没有应用任何变更，却已把 mtime 记成「已处理」：若本轮检测随后 panic，
		// triggerCheck 的收尾被 recover 跳过、applyPendingReload 不会执行，而轮询见
		// mtime 未前进也不再重试，pending 只能等下一轮收尾消费 —— 持续 panic 时
		// 变更无限期不生效。回滚后下个 tick 会拿同一变更自然重试。
		app.configModMu.Lock()
		if app.lastConfigMod.Equal(modTime) {
			app.lastConfigMod = prevMod
		}
		app.configModMu.Unlock()
		app.pendingReload.Store(true)
		return false, time.Time{}
	}

	// Shutdown 已启动时不再应用变更：此时 Sub-Store/cron 可能已被停止，
	// 再触发 onConfigChange 会去重启已经关闭的服务。
	select {
	case <-app.ctx.Done():
		slog.Debug("应用已关闭，跳过配置重载")
		return false, time.Time{}
	default:
	}

	slog.Info("配置文件发生变化，正在重新加载", "mtime", info.ModTime().Format("15:04:05"))
	// 【修复 2026-12-12】把重载结果透传出去：解析失败时返回 false，
	// 调用方（applyPendingReload）才不会清掉 pendingReload 把这次变更丢掉。
	// APPCORE-07：失败时回滚 mtime（若期间未被更新的变更推进）使下个 tick
	// 自然重试，并置 pendingReload 作兜底。文件一直坏着时仅每 3s 一行日志。
	if err := app.onConfigChange(); err != nil {
		app.configModMu.Lock()
		if app.lastConfigMod.Equal(modTime) {
			app.lastConfigMod = prevMod
		}
		app.configModMu.Unlock()
		app.pendingReload.Store(true)
		return false, modTime
	}
	return true, modTime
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
// reloadByModTimeWithModTime 与 reloadByModTime 同体，此处只记本次消费的
// modTime 供 applyPendingReload 在成功出口核对「是否仍为最新」。
func (app *App) reloadByModTimeWithModTime(force bool) (bool, time.Time) {
	ok, mt := app.reloadByModTimeInner(force)
	return ok, mt
}

// latestModTimeInPending 是 r8appcore-5 的核对谓词：本次成功消费的
// modTime 是否仍等于文件当前最新 mtime。相等才允许清 pendingReload；
// 若期间文件又被改更新（mtime 前进），说明有更新的 pending，误清会丢变更。
func (app *App) latestModTimeIsCurrent(modTime time.Time) bool {
	if app.configPath == "" || modTime.IsZero() {
		return false
	}
	info, err := os.Stat(app.configPath)
	if err != nil {
		return false
	}
	return info.ModTime().Equal(modTime)
}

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

	// 强制路径：此刻 checking 仍为真（它要等这里跑完才归零），
	// 走非强制分支会空等 10 秒后放弃，延后应用永远不生效。
	// r8appcore-5：清 pending 的条件是「本次 modTime 仍为文件最新」。
	// 本次重载期间若文件被再次修改（更晚的 pending 已置位），无条件清
	// 会把更新的变更标成已应用而永久丢弃，故加最新 mtime 核对。
	ok, modTime := app.reloadByModTimeWithModTime(true)
	if ok && app.latestModTimeIsCurrent(modTime) {
		app.pendingReload.Store(false)
	}
}

// ApplyConfigAfterSave 是「配置已成功落盘」之后的重载统一入口。
//
// 与文件监听路径（reloadByModTime）的关系：监听路径在检测进行中一律延后，
// 用户看到的是「保存成功但没生效」；本入口是用户的显式保存动作，
// 空闲时立刻应用，检测进行中则同样记 pending、等本轮结束应用。
//
// 调用约定（server.go 侧按此实现）：
//   - err != nil：内存态没跟上磁盘（加载/解析失败），HTTP 应返回 500，
//     文案「配置已写入但重载失败」，不要报成功。
//   - pending 为 true：配置已保存，但延后到本轮检测结束才生效。HTTP 仍应
//     返回 200，并带上 pending 标记，文案用
//     「配置已保存，本轮检测结束后生效」。这不是失败，也不能提示重启服务
//     —— 配置已经落盘，那句提示是假信息。
//   - pending 为 false 且 err 为 nil：已立即生效。
//
// 为什么抢 reloading 的 CAS：与轮询/inotify 重载互斥。loadConfig 做的是
// 整结构覆盖（一次原子快照发布）且无锁，两处并发执行会让
// 检测线程、share handler、updater 读到撕裂的配置，并重复执行
// setTimer/ensureAPIKey/configureTrustedProxies 这些副作用。
// 抢不到不算失败：配置已落盘，交给正在跑的那一轮或 pending 机制应用。
func (app *App) ApplyConfigAfterSave() (bool, error) {
	// loadMod 是本次加载开始前观察到的文件 mtime，成功出口只推进到它。
	// 若加载期间文件被再次改写，新 mtime 必然晚于 loadMod：绝不能把「更新的
	// mtime」标成已消费，否则 3s 轮询与 inotify 都认为无变化，那次写入永久丢失。
	loadMod := app.configModTime()
	// 未走完整生命周期（测试直接构造的 App）时只重载配置内容，不重配定时器：
	// onConfigChange 会调用 app.setTimer()，那里依赖 app.ctx，而零值 App 没有 ctx。
	if app.ctx == nil {
		app.configModMu.Lock()
		app.lastConfigMod = time.Time{}
		app.configModMu.Unlock()
		if err := app.loadConfig(); err != nil {
			return false, err
		}
		if !app.configModTime().Equal(loadMod) {
			app.pendingReload.Store(true)
			return false, nil
		}
		app.advanceLastConfigModTo(loadMod)
		return false, nil
	}

	if !app.reloading.CompareAndSwap(false, true) {
		app.pendingReload.Store(true)
		slog.Info("另一轮配置重载正在进行，本次变更已落盘并标记为待应用")
		return true, nil
	}
	// advanceTo 非零才在出口推进 mtime：只推进到「加载时观察到的值」，
	// 失败、加载期间文件再变、或检测进行中（见下方 checking 分支）时
	// 保持为零，让轮询能拿同一变更重试。
	// 这与 reloadByModTimeInner 失败分支回滚 mtime 是同一口径。
	var advanceTo time.Time
	defer func() {
		// r8appcore-4：成功出口在释放 reloading 前推进 lastConfigMod，
		// 使轮询不再把同一变更重复当作新变化重载一遍。
		// 推进必须在 reloading 仍持有时完成，与 reloadByModTime 的
		// 「先抢 CAS 再消费 mtime」顺序一致，避免中间窗口被轮询抢走。
		if !advanceTo.IsZero() {
			app.advanceLastConfigModTo(advanceTo)
		}
		app.reloading.Store(false)
	}()

	if app.checking.Load() {
		// r6appcore-1：这里刻意不推进 lastConfigMod。
		// pendingReload 的唯一消费者是检测收尾的 applyPendingReload，
		// 但它可能已经跑过（保存晚于收尾），或因抢不到 reloading 而放弃；
		// 此时若 mtime 已被消费，3s 轮询见「无新变化」不再重试，
		// 配置要等到下一轮检测才生效（最坏一个检测间隔）。
		// 保留 mtime 让轮询在检测结束后自然重试；重复重载是幂等的。
		app.pendingReload.Store(true)
		slog.Info("检测进行中，配置已落盘并标记为待应用，将在本轮检测结束后生效")
		return true, nil
	}

	if err := app.onConfigChange(); err != nil {
		// 内存态没跟上磁盘：保留 pending 兜底，mtime 不推进，
		// 下个轮询 tick 会拿同一变更重试（applyPendingReload 在检测结束时也会补救）。
		app.pendingReload.Store(true)
		return false, err
	}
	// 核对加载期间文件是否被外部改写：loadMod 之后的内容尚未应用，
	// 不推进 mtime 并置 pending，下一轮轮询会再拉一次。
	if cur := app.configModTime(); !cur.Equal(loadMod) {
		app.pendingReload.Store(true)
		slog.Info("配置在加载期间被再次修改，本次不推进 mtime，稍后重试")
		return false, nil
	}
	advanceTo = loadMod
	return false, nil
}

// configModTime 返回配置文件当前 mtime；路径为空或 stat 失败时返回零值。
func (app *App) configModTime() time.Time {
	if app.configPath == "" {
		return time.Time{}
	}
	info, err := os.Stat(app.configPath)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// advanceLastConfigModTo 在 configModMu 内把 lastConfigMod 推进到 captured
// （只前进不倒退）。captured 必须是加载前观察到的 mtime，不能在此重新 stat：
// 重新 stat 会把握手期间外部写入的新 mtime 记成已消费，那次变更就再也不会被应用。
// 调用方须已持有 reloading（或 ctx==nil 直调路径），保证推进与重载互斥。
func (app *App) advanceLastConfigModTo(captured time.Time) {
	if captured.IsZero() {
		return
	}
	app.configModMu.Lock()
	if captured.After(app.lastConfigMod) {
		app.lastConfigMod = captured
	}
	app.configModMu.Unlock()
}

// reloadConfigAfterSave 保留给 server.go 现有调用点，语义等同
// ApplyConfigAfterSave 但丢弃 pending 标记。
//
// 交接后应删除本函数：调用点必须改用 ApplyConfigAfterSave 的两个返回值，
// 否则「配置已保存但延后生效」会被渲染成「已保存并生效」（假成功）。
func (app *App) reloadConfigAfterSave() error {
	_, err := app.ApplyConfigAfterSave()
	return err
}

// onConfigChange 是配置变更的统一出口：重载配置并重配受影响的定时任务。
//
// 返回 error 表示本次变更没有被应用（加载或解析失败）。调用方据此决定
// 是否保留 pendingReload 等下一轮重试 —— 吞掉错误会让那次变更永久丢失。
func (app *App) onConfigChange() error {
	// 旧值取自同一快照，避免两次 Load 之间恰好热重载造成新旧混比。
	oldSnapshot := config.Current()
	oldCronExpr := oldSnapshot.CronExpression
	// 【修复 2026-11-30】interval 有并发读写，读取也要在锁内。
	app.timerMu.Lock()
	oldInterval := app.interval
	app.timerMu.Unlock()

	oldUpdateSwitcher := oldSnapshot.EnableSelfUpdate
	oldCronCheckUpdateExpr := oldSnapshot.CronCheckUpdate

	if err := app.loadConfig(); err != nil {
		slog.Error("重新加载配置文件失败", "error", err)
		return fmt.Errorf("重新加载配置文件失败: %w", err)
	}

	// 热重载后补一次 ensureCredentials，与启动路径口径一致。
	//
	// 不加这一步的后果：用户在 WebUI 里把 api-key 或 subscription-key 清空后，
	// 启动路径会重新生成，但热重载路径不会 —— /api 侧拿空值与 header 比对恒失败
	// （全部 401），而 /group 侧继续用启动时快照的旧 key 通过。两套口径从
	// 「不同凭据类型」进一步分裂成「不同密钥值」，脚本会一半 401 一半 200，极难排查。
	app.ensureCredentials()

	// 重载与凭据补齐之后取一次新快照，后续比较全部基于它。
	newSnapshot := config.Current()

	// 【修复 2026-11-30】热重载时刷新可信代理白名单。
	//
	// configureTrustedProxies 原先只在 app.Initialize()（启动）时调用一次，
	// 于是运维在 WebUI 里改 trusted-proxy-ips、保存（热重载成功、日志显示已保存），
	// 分享限速与日志来源判定仍沿用启动时的旧表 —— 必须重启才生效。
	// 表象是「改完没反应」，极难排查。
	configureTrustedProxies(newSnapshot.TrustedProxyIPs)

	// Sub-Store 已于 2026-11-25 移除：端口冲突校验、服务启停、路径管理
	// 全部不再需要。格式转换改由 save 包在本地完成。

	// 检查测活/测速调度（主测速流程调度）是否发生变化
	// appcore-10：两侧同为钳制后口径比较——app.interval 保存的是钳制值，
	// 若与裸 CheckInterval 比，配 5 时 60 != 5 每次重载都误判变化重建定时器。
	nextInterval := clampCheckInterval(newSnapshot.CheckInterval)
	if oldCronExpr != newSnapshot.CronExpression || oldInterval != nextInterval {
		app.timerMu.Lock()
		app.interval = nextInterval
		app.timerMu.Unlock()
		slog.Warn("检测任务调度设置发生变化，正在重新配置定时器")
		app.setTimer()
	}

	// 检查后台 主程序 更新任务是否发生变化
	if oldCronCheckUpdateExpr != newSnapshot.CronCheckUpdate || oldUpdateSwitcher != newSnapshot.EnableSelfUpdate {
		slog.Warn("版本更新设置变化，重新配置主程序定时更新任务")
		app.UpdateSelfUpdateCron()
	}

	return nil
}

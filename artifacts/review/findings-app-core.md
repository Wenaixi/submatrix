# app 核心模块只读代码审查发现

范围：app/app.go、app/config.go、app/config_migrate.go、app/config_redact_list.go、app/cron.go、app/sub_info.go、app/atomicfile.go、app/log.go、app/errors.go、app/gui.go、app/updater.go、app/monitor/memory.go。
方式：静态阅读 + 全仓交叉检索调用点（核对 updateConfig/saveGroupsHandler/toggleGroupHandler 的写盘路径、setTimer/triggerCheck 的锁边界、check 包计数重置、config 包字段作用域）。未修改任何源码，未执行 git 操作。
统计：共 15 条，P0 0 / P1 4 / P2 9 / P3 2，按严重度排序。

## app-core-01 [P1] writeFileAtomic 用固定 .tmp 名且不 fsync，并发保存会互相覆盖临时文件

- 文件：app/atomicfile.go:19
- 置信度：high
- 触发条件：两个并发 POST /api/config（或保存与其他写盘路径撞车）→ 同一 .tmp 被交错写入 → rename 发布混合内容

### 原文

```go
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	base := filepath.Base(path)

	// 用固定后缀命名临时文件，并在失败时清理，避免残留垃圾。
	tmpPath := filepath.Join(dir, base+".tmp")

	if err := os.WriteFile(tmpPath, data, perm); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
```

### 为什么是缺陷

所有写盘路径（updateConfig、saveGroupsHandler、toggleGroupHandler、migrateConfig、ensureSubStorePath/ensureAPIKeyPersisted）共用同一个 config.yaml.tmp。app/server.go 里没有任何 sync.Mutex（grep 命中为空），gin 又是并发处理请求：两个并发 POST /api/config 会同时 os.WriteFile 同一临时文件（先截断再写），随后各自 os.Rename。触发条件：两个标签页同时保存，或保存与热重载/启动迁移撞车。后果：rename 发布出去的是两次写入交错后的字节流，配置损坏；loadConfig 原有一条 .bak 自愈路径，但 backupConfigFile 在写新备份前会先删掉全部旧备份（atomicfile.go:62-65），写失败时连恢复点都没有。另外 WriteFile 之后没有 Sync，崩溃时序下 rename 可能先于数据落盘。

### 最小修复

改用唯一临时名并 fsync：tmp, err := os.CreateTemp(dir, base+".tmp-*")；tmpPath := tmp.Name() 后 defer os.Remove(tmpPath)；写完后 tmp.Sync()、tmp.Close()，再 os.Chmod(tmpPath, perm)，最后 os.Rename(tmpPath, path)。每个写者独占一个临时文件，rename 才是真正的原子替换。

## app-core-02 [P1] reloadConfigAfterSave 绕过 reloading CAS，与监听重载/并发保存同时整结构覆盖 GlobalConfig

- 文件：app/config.go:397
- 置信度：high
- 触发条件：两个并发保存请求，或保存与轮询重载撞车 → onConfigChange 并发 → 全结构体并发赋值

### 原文

```go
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
```

### 为什么是缺陷

app.reloading（app.go:48）的注释写明「保证同一时刻只有一轮 onConfigChange 在执行」，但只有 tryReloadByModTime（config.go:316）取了它；reloadConfigAfterSave 直接调 onConfigChange。server.go 的 /api/config、/api/groups、/api/groups/toggle 三个 handler 都走这条路，且 app/server.go 全文没有 sync.Mutex。触发条件：两个保存请求并发，或保存与 3 秒轮询/inotify 重载同时发生。后果：loadConfig 的 *config.GlobalConfig = newConfig（config.go:60）在两个 goroutine 里并发执行，而检测线程、share handler、updater 都在无锁读同一结构体，产生数据竞争与撕裂读（例如 URLs 已换新、timeout 还是旧值），并重复执行 setTimer/ensureAPIKey/configureTrustedProxies 这些副作用。

### 最小修复

在 reloadConfigAfterSave 进入副作用前抢同一把 CAS：if !app.reloading.CompareAndSwap(false, true) { return fmt.Errorf("配置正在重载，请稍后重试") }；紧接 defer app.reloading.Store(false)。位置放在 app.ctx == nil 分支之后、checking 判断之前，被拒的请求返回 409/500 而不是悄悄并发覆盖。

## app-core-03 [P1] 内存超限时无论新进程是否起来都 os.Exit(1)，重启失败即服务彻底停止

- 文件：app/monitor/memory.go:94
- 置信度：high
- 触发条件：内存超过 SUB_CHECK_MEM_LIMIT 且重启命令构造或启动失败

### 原文

```go
		// 重新启动自己
		cmd := getSelfCommand()
		if cmd != nil {
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				slog.Error("重启失败", "err", err)
			} else {
				slog.Warn("因为内存问题启动了新进程，二进制用户如果需要关闭请关闭此窗口/终端")
			}
		}

		// 退出当前进程
		os.Exit(1)
```

### 为什么是缺陷

SUB_CHECK_MEM_LIMIT 生效时每 30 秒检查一次内存。触发条件：os.Executable() 失败（getSelfCommand 返回 nil）或 cmd.Start() 失败（二进制被替换、权限不足、被杀软拦截）。两条失败分支都不 return，直接落到 os.Exit(1)：没有任何进程在跑，裸机/桌面部署就此消失（容器内还能靠 restart 策略捞回来）。这与该函数「超限自动重启」的目的正好相反，且只留一行 slog.Error。

### 最小修复

把退出改成「重启成功后」的动作：cmd := getSelfCommand() 后若 cmd == nil 则 slog.Error 后 return；cmd.Start() 失败也 slog.Error 后 return；只有 Start 成功才 os.Exit(1)。

## app-core-04 [P1] updateSuccess 先 Shutdown 再重启，却丢弃 restartSelf 的错误，重启失败即成永久停机

- 文件：app/updater.go:167
- 置信度：high
- 触发条件：自动更新写入新二进制后 restartSelf 返回错误

### 原文

```go
// updateSuccess 更新成功处理
func (app *App) updateSuccess(current string, latest string, silentUpdate bool) {
	slog.Info("更新成功，清理进程后重启...")
	err := app.Shutdown()
	if err != nil {
		slog.Error("自动更新进程关闭应用失败", "err", err)
	}

	// 发送更新成功通知
	utils.SendNotifySelfUpdate(current, latest)

	// 重启应用
	restartSelf(silentUpdate)
}
```

### 为什么是缺陷

顺序是「先关 HTTP/定时器/资源，再尝试重启」，但 restartSelf 的返回值被直接丢掉。触发条件：syscall.Exec 失败（go-selfupdate 替换二进制后权限丢失、路径被移动）、或 Windows 分支 cmd.Start 失败。后果：Shutdown 已经关掉 httpServer 与 ticker，进程既不退出也不重启，表现为「Web 面板连不上、检测不再运行」，日志里没有任何重启失败记录，用户只看到「更新成功」。

### 最小修复

if err := restartSelf(silentUpdate); err != nil { slog.Error("自动更新后重启失败，请手动启动", "err", err) }；更稳妥的是把 app.Shutdown() 挪到 restartSelf 成功之后，或失败时至少保留可诊断的日志与退出码。

## app-core-05 [P2] setTimer 的 shuttingDown 判断在锁外，关闭与热重载交错会重建 ticker 并泄漏 done

- 文件：app/app.go:356
- 置信度：medium
- 触发条件：配置热重载（setTimer）与 Shutdown 在同一时刻发生

### 原文

```go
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
```

### 为什么是缺陷

注释声称这一步挡住了「Shutdown 之后又拉起定时器」，但 shuttingDown 的读发生在 timerMu 之外，与 stopTimerLocked 的加锁段之间没有原子性。触发条件：setTimer 刚通过 359 行的判断，Shutdown 在另一 goroutine 立即 shuttingDown.Store(true) + stopTimerLocked（done 置 nil 后返回），随后 setTimer 继续 make 出新的 done 并走到 useIntervalTimer 建 ticker（那里只判 done == nil）。后果：进程已在退出流程里却多了一个不会被 stop 的 ticker goroutine，到点还会调 triggerCheck；GUI/ShutdownHook 路径不走 Run 的 defer，done 再也不会被 close，goroutine 与 ticker 一起泄漏。

### 最小修复

把判断移进锁内：先 app.stopTimerLocked()，再 app.timerMu.Lock()；锁内 if app.shuttingDown.Load() { Unlock; return }，否则 app.done = make(chan struct{})；最后 Unlock。判断与重建在同一临界区，Shutdown 要么看得到 done，要么 setTimer 直接退出。

## app-core-06 [P2] triggerCheck 在应用延后配置前就清掉 checking，留下一段可并发的配置替换窗口

- 文件：app/app.go:490
- 置信度：medium
- 触发条件：检测收尾清零 checking 的瞬间有新的检测触发（手动按钮 / 定时器 / 热重载）

### 原文

```go
	// 这里在 releaseMemory 之后、applyPendingReload 之前显式清零：
	// 既满足原注释「不要提前放行下一次检测」（releaseMemory 已完成，不存在
	// resolver 并发窗口），也让 applyPendingReload 看到正确的空闲状态。
	// 开头那个 defer 保留不动，它变成幂等的二次保险。
	app.checking.Store(false)

	// 本轮检测已彻底结束（内存也回收完），此时才应用检测期间累计的配置变更，
	// 保证下一轮检测跑在完整的新配置上。
	app.applyPendingReload()
}
```

### 为什么是缺陷

checking 同时承担两个语义：检测互斥，以及「现在允许覆盖 GlobalConfig」。checking 为假时 reloadConfigAfterSave / tryReloadByModTime 都会直接 loadConfig 整结构赋值。这里先 Store(false) 再 applyPendingReload → onConfigChange → loadConfig。触发条件：这几十微秒内恰好有手动触发（TriggerCheck）或 ticker 到点，triggerCheck 的 CompareAndSwap 成功，checkProxies 立刻开始 config.ResolveAllGroups(*config.GlobalConfig) 等读取，与此同时 applyPendingReload 正在 *config.GlobalConfig = newConfig。后果：新一轮检测读到新旧混合的配置（正是这段代码想避免的场景），并且是无锁数据竞争。

### 最小修复

新增 atomic.Bool reloadPending：applyPendingReload 前后置位/清零，tryReloadByModTime 走 force 分支绕过 waitForIdle；triggerCheck 入口在 CAS 之后先判 reloadPending 为真则直接 return。这样 checking 的归零可以挪到 applyPendingReload 之后，两个语义解耦。

## app-core-07 [P2] ensureSpeedTestURL 把行尾注释当成值，speed-test-url 后只写注释会被判为已配置

- 文件：app/config_migrate.go:630
- 置信度：high
- 触发条件：config.yaml 里 speed-test-url 只有行尾注释、没有实际值

### 原文

```go
	if foundIdx >= 0 {
		// 有该键：只在完全没有写值（如 `speed-test-url:` 后面空着）时才补，
		// 写成 `"""` 或具体地址都视为用户意图，保持原样。
		value := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[foundIdx]), "speed-test-url:"))
		if value != "" {
			return content, false
		}
		lines[foundIdx] = `speed-test-url: "random"` + cr
		return strings.Join(lines, "
"), true
	}
```

### 为什么是缺陷

空值判定没有剥行尾注释，也没有保留缩进。触发条件：配置写成 speed-test-url: # 关闭测速（只有注释没有值，YAML 解析结果是 null，SpeedTestURL == ""）。后果：value 取到 "# 关闭测速" 非空 → 迁移判定「用户已配置」而跳过；随后 config/group.go:197 的 CheckSpeed = global.SpeedTestURL != "" 让所有组静默关掉测速 —— 正是该函数与 CLAUDE.md §11 事故记录要消除的故障模式。次生问题：637 行用零缩进重写该行，若命中带缩进的同名键会把键挪到顶层、破坏 YAML 结构（当前该键只在顶层定义，风险较低）。

### 最小修复

先剥注释与引号再判空，并保留原缩进：取 line := lines[foundIdx]，indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]，raw := TrimSpace(TrimPrefix(TrimSpace(TrimSuffix(line,"\r")), "speed-test-url:"))；若 p := strings.Index(raw, " #"); p >= 0 则 raw = raw[:p]；再 if strings.Trim(strings.TrimSpace(raw), "\"'") != "" 时 return content, false；否则写 indent + 键行 + cr。

## app-core-08 [P2] 列表型敏感值按「下标」还原，用户删除或重排条目会把凭据静默串位

- 文件：app/config_redact_list.go:121
- 置信度：high
- 触发条件：在 WebUI 删除或重排 recipient-url 列表项后保存

### 原文

```go
		idx := 0
		submitted = mapListItems(submitted, k, func(indent, value string) string {
			// 无论用户是否编辑了这一项，都要推进 idx —— 位置对齐是按
			// **条目顺序**而非「占位符出现次序」。用户改了第 1 项，
			// 第 2 项对应的仍是磁盘第 2 项，idx 必须已经走过第 1 位。
			if idx >= len(diskItems) {
				// 提交的项比磁盘多：没有对应磁盘值，原样保留
				return indent + "- '" + value + "'"
			}
			diskVal := diskItems[idx]
			idx++
			if value != redactedPlaceholder {
				return indent + "- '" + value + "'" // 用户填了新值，按用户的来
			}
			return indent + "- '" + diskVal + "'"
		})
```

### 为什么是缺陷

redactListSecrets 把 recipient-url 每一项都换成同一个 ***REDACTED***，前端无法区分条目身份，只能靠提交顺序与磁盘顺序一一对应。触发条件：用户在设置页删掉中间一条通知渠道（或上下调换顺序）再保存。后果：占位符按新顺序与磁盘旧下标对齐 —— 删掉 B（磁盘 A,B,C）后配置变成 A,B 而不是 A,C，通知会发到用户以为已删除的渠道；UI 显示保存成功，无任何提示。这是「信息发错人」级别的静默错误。

### 最小修复

脱敏时把序号写进占位符（如 ***REDACTED#2***），还原时按序号取 diskItems[id-1]，而不是按出现顺序推进 idx；序号缺失或越界时保留原值（或拒绝保存），不要猜位置。

## app-core-09 [P2] onConfigChange 吞掉 loadConfig 失败，而 mtime 已被提前消费，本次变更永久丢失

- 文件：app/config.go:418
- 置信度：high
- 触发条件：外部编辑写入无法解析的 config.yaml，且无可用备份

### 原文

```go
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
```

### 为什么是缺陷

tryReloadByModTime 在 config.go:312 就执行了 app.lastConfigMod = info.ModTime()，之后才在 341 行调 onConfigChange；而 onConfigChange 无返回值，loadConfig 失败只打一条日志就 return。触发条件：用户用编辑器把 config.yaml 改出语法错误，且目录里没有可用备份（全新安装，或备份刚被 backupConfigFile 清空）。后果：本次修改被静默丢弃，lastConfigMod 已前进，后续轮询/inotify 认为「没有新变化」不再重试；applyPendingReload 也会因为 tryReloadByModTime 在失败后仍 return true（config.go:342）而清掉 pendingReload。用户看到「配置改了没生效」，只有一条 error 日志，直到下一次真正改动 mtime。

### 最小修复

让 onConfigChange 返回 error，把 loadConfig 的 error 透传出去；tryReloadByModTime 末尾改成 return app.onConfigChange() == nil，并在失败时把 app.lastConfigMod 置零，让下一 tick 重试。

## app-core-10 [P2] GUI 改端口用 os.WriteFile 直接覆写 config.yaml，绕过原子写与备份

- 文件：app/gui.go:166
- 置信度：high
- 触发条件：GUI 保存端口时进程被中断，或与 Web 端保存并发

### 原文

```go
func (app *App) savePortsToYAML(httpPort, subStorePort string) error {
	configPath := app.configPath
	if configPath == "" {
		return fmt.Errorf("找不到配置文件路径，无法持久化端口设置")
	}

	raw, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}

	updated := updatePortsInYAMLContent(string(raw), httpPort, subStorePort)

	if err := os.WriteFile(configPath, []byte(updated), 0o644); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	return nil
}
```

### 为什么是缺陷

同一仓库为配置写盘准备了 writeFileAtomic + backupConfigFile（app/atomicfile.go），此处却直接用 os.WriteFile 覆盖，既不备份也不原子。触发条件：桌面版在端口冲突提示里改端口时进程被杀/断电/磁盘写满；或与 Web 端 /api/config 保存并发（两者都读改写同一文件，后写者覆盖前者）。后果：留下半截 config.yaml，下次启动 yaml.Unmarshal 失败；该路径没有 .bak（backupConfigFile 只在 updateConfig 里调用），进程直接起不来。

### 最小修复

写前 if _, err := backupConfigFile(configPath); err != nil { slog.Warn(...) }，写用 if err := writeFileAtomic(configPath, []byte(updated), 0o644); err != nil { return ... }。

## app-core-11 [P2] nextCronTime 自写的匹配器只认数字语法，与调度器可接受的 cron 语法不一致

- 文件：app/sub_info.go:210
- 置信度：medium
- 触发条件：cron-expression 使用英文月份/星期名或 CRON_TZ= 前缀

### 原文

```go
	mins := expandCronField(minF, 0, 59)
	hours := expandCronField(hourF, 0, 23)
	doms := expandCronField(domF, 1, 31)
	months := expandCronField(monthF, 1, 12)
	dows := expandCronField(dowF, 0, 6)
	// 秒字段缺省时只在第 0 秒触发，与调度器默认行为一致
	var secs []int
	if secF != "" {
		secs = expandCronField(secF, 0, 59)
	} else {
		secs = []int{0}
	}

	domWild := domF == "*" || domF == "?"
	dowWild := dowF == "*" || dowF == "?"
```

### 为什么是缺陷

调度器（app.go:377）用 robfig/cron 的 SecondOptional|Descriptor 解析器注册任务，它同时接受月份/星期的英文缩写（JAN、MON）与 CRON_TZ=/TZ= 前缀；而 expandCronField（sub_info.go:303-362）只处理 */?/数字/a-b/*/n，非数字 token 走 strconv.Atoi 失败后被丢弃。触发条件：用户写 cron-expression: "0 3 * * MON"，或 "CRON_TZ=Asia/Shanghai 0 3 * * *"。后果：调度照常触发，但 nextCronTime 拿到空 dows → dayOK 恒 false → 扫满 366 天后返回 false → app.nextRunTime 退回 interval 口径，日志「下次检测时间」与 /sub-info 的 expire/next_update 全部算错。缺的证据：需要一条与 cron.NewParser(...).Parse(expr).Next(now) 对照的单测来确认 robfig 对这些写法的接受度（本机无 go 工具链，未能编译验证）。

### 最小修复

删掉手写匹配，直接复用调度器解析器：parser := cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)；sched, err := parser.Parse(expr)；err != nil 时 return from, false；否则 next := sched.Next(from)，IsZero 时 false，否则 (next, true)。放在 nextCronTime 开头，后续 expandCronField/intIn 分支即可删除。

## app-core-12 [P2] nextIn 假设秒集合升序，逗号字段写反顺序就算错下一次触发时间

- 文件：app/sub_info.go:286
- 置信度：high
- 触发条件：cron 字段内出现未排序的逗号列表（如 30,10）

### 原文

```go
// nextIn 在有序集合里找第一个大于 cur 的值。
func nextIn(values []int, cur int) (int, bool) {
	for _, v := range values {
		if v > cur {
			return v, true
		}
	}
	return 0, false
}
```

### 为什么是缺陷

expandCronField 按 strings.SplitSeq(field, ",") 的原序 append（sub_info.go:313-360），既不去重也不排序；nextIn 却依赖「有序」这一前提。触发条件：表达式写成降序或乱序列表，例如 "30,10 * * * *"，或 6 字段的 "45,15 * * * * *"。后果：当前秒数小于 30 时 nextIn 直接返回 30，真正的下一次（:10）被跳过 —— app.nextRunTime 与 /sub-info 的 expire 报一个晚于实际触发的时刻，而调度器按 robfig 的位图实现照常准点跑，两边对不上。

### 最小修复

在 expandCronField 末尾、return 之前加 slices.Sort(result) 与 result = slices.Compact(result)（文件已 import slices）。三行以内，顺带修掉重复值。

## app-core-13 [P2] Windows 自重启命令未给路径与参数加引号，含空格路径直接重启失败

- 文件：app/updater.go:194
- 置信度：high
- 触发条件：Windows 上更新后自动重启，且安装路径含空格或参数含特殊字符

### 原文

```go
func restartSelfWindows(exe string) error {
	args := strings.Join(os.Args[1:], " ")

	// 使用当前窗口并接收ctrl+c信号
	// command := fmt.Sprintf(`ping -n 1 127.0.0.1 >nul && %s %s`, exe, args)

	// 打开新控制台
	command := fmt.Sprintf(`start %s %s`, exe, args)
	cmd := exec.Command("cmd.exe", "/c", command)

	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "SUBS_CHECK_RESTARTED=1")

	if err := cmd.Start(); err != nil {
```

### 为什么是缺陷

start 命令行里的 exe 与 args 都是原样拼接，没有引号。触发条件：程序装在默认的 C:\Program Files (x86)\... 路径（含空格），或启动参数里带空格与 cmd 元字符（&、|、>）。后果：start C:\Program Files\app.exe 会把 C:\Program 当作窗口标题/命令名，cmd 报「找不到文件」，但 cmd.Start() 本身成功（真正执行的是 cmd.exe），代码随即 os.Exit(0) —— 老进程退出、新进程没起来，且错误随旧窗口关闭而丢失。参数不转义同时构成 shell 注入面（os.Args 由启动方控制）。

### 最小修复

不要经 cmd.exe 拼串：cmd := exec.Command(exe, os.Args[1:]...)，设好 Stdin/Stdout/Stderr 与 SUBS_CHECK_RESTARTED=1，cmd.Start() 失败时 return fmt.Errorf 而不是继续 os.Exit(0)。需要新控制台时用 syscall.SysProcAttr{CreationFlags: CREATE_NEW_CONSOLE}，不要再走 start。

## app-core-14 [P3] SUB_CHECK_MEM_MONITOR 设成 0/false 也会开启内存日志监控

- 文件：app/monitor/memory.go:40
- 置信度：high
- 触发条件：SUB_CHECK_MEM_MONITOR=0 / false / off

### 原文

```go
	// 添加内存使用情况监控
	if strings.ToLower(os.Getenv("SUB_CHECK_MEM_MONITOR")) != "" {
		go func() {
			var m runtime.MemStats
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()

			for range ticker.C {
```

### 为什么是缺陷

判据是「环境变量非空」而不是「为真」，代码还特意 ToLower，说明设计意图是解析布尔值。触发条件：部署脚本统一写 SUB_CHECK_MEM_MONITOR=0（或 false/off）想关掉监控。后果：监控照常每 30 秒打一整屏 MemStats（20 多个字段），日志被迅速灌满并触发 lumberjack 轮转，把真正的检测日志挤掉；用户按文档写 0 关闭却无效。

### 最小修复

先 strings.ToLower(strings.TrimSpace(os.Getenv(...)))，再 switch：""、0、false、off、no 一律视为关闭，其余值才启动 goroutine。

## app-core-15 [P3] subscription 的 next_update/expire 用未归一化的 check-interval，与调度器实际间隔不一致

- 文件：app/sub_info.go:144
- 置信度：high
- 触发条件：check-interval 配成小于 60 的正整数或 0

### 原文

```go
func calcNextResetTime(now time.Time) time.Time {
	if expr := strings.TrimSpace(config.GlobalConfig.CronExpression); expr != "" {
		if next, ok := nextCronTime(expr, now); ok {
			return next
		}
	}

	if interval := config.GlobalConfig.CheckInterval; interval > 0 {
		base := now
		if !check.CheckEndTime.IsZero() {
			base = check.CheckEndTime
		}
		return base.Add(time.Duration(interval) * time.Minute)
	}
```

### 为什么是缺陷

调度侧对间隔做了归一化：app.go:208-216 与 config.go:454-462 都是 <=0 → 2880、<=60 → 60。这里直接取原始 CheckInterval。触发条件：配置 check-interval: 30（或任意小于 60 的正整数），或 check-interval: 0 想走默认。后果：/sub-info 下发的 next_update、expire 与客户端显示的「下次重置」按 30 分钟算，实际调度器 60 分钟才跑；配 0 更会落到 2077-06-01 的兜底值，客户端认为订阅永不更新。

### 最小修复

抽出 normalizeCheckInterval(v int) int { if v <= 0 { return 2880 }; if v <= 60 { return 60 }; return v }，calcNextResetTime 与 app.go:208、config.go:454 三处共用，消除口径漂移。

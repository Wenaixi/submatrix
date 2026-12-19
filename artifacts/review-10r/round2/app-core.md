# R2 app-core 对抗复核（第二轮核实，只审不修）

方法：逐条回原文核行号/摘录，grep 调用方与消费方证伪。行号以工作树当前内容为准。`verdict=confirmed` 含严重度维持；`downgrade/upgrade` 注明新严重度。

## 逐条裁定

### APPCORE-01 [原 P1] 全局配置无锁整结构替换 — verdict=downgrade（P1→P2，fatal 说法证伪）
- 证据真实：`app/config.go:46` `newConfig := *config.OriginDefaultConfig`、`app/config.go:60` `*config.GlobalConfig = newConfig`，确无锁；自述在 `app/config.go:367-369`。
- 但致命崩溃机理不成立：`ProxyServerNameserverPolicy` 是 map 字段（`config/config.go:63`），整结构赋值只是换 map 头指针，不写 map 条目；Go 的 `fatal error: concurrent map read and map write` 要求同一 map 对象被并发写入。全仓该字段只有读：`check/mihomo.go:31,75-76`（len + range）、`check/check.go:560`（len）。`yaml.Unmarshal(&newConfig)` 写的是新结构体里新建的 map（`OriginDefaultConfig` 默认值 `config/config.go:273-282` 未给该 map 赋值，为 nil），不触碰旧 map。
- 现有防护 R1 低估了：写方有 `reloading` CAS 单飞（`app/config.go:355,493`），检测期延后（`:371-375,507-511`），`applyPendingReload` 在 `checking` 仍为真时执行（`app/app.go:564-565` 先 apply 后 `Store(false)`），检测线程 `app/app.go:648` 的整结构解引用拷贝基本被挡在门外。
- 残余真实风险：HTTP handler/updater 在非检测期无锁读标量/切片头可撕裂读（string/slice 头多字长），且存在绕过 CAS 与 checking 门的直连点 `app/server.go:1777,1910` 的 `_ = app.loadConfig()`（失败回滚，锁外）。这是数据竞争/撕裂读，不是 fatal。
- 时序要求：需重载瞬间恰有 handler 读同一字段；map fatal 需并发 map 写，本仓不存在该写点，故无法构造。

### APPCORE-02 [原 P1] 内存超限自重启端口交接死锁 — verdict=confirmed（P1 维持，且比原报告更糟）
- `app/monitor/memory.go:120` `cmd.Start()`、`memory.go:138` `waitNewProcessReady`、`memory.go:147` 就绪才 `os.Exit(1)` 属实；消费方 `app/server.go:240-245` 先 `net.Listen` 成功才 `monitor.MarkReady()` 属实；全仓无 SO_REUSEPORT（grep 零命中），同端口 Listen 必失败。
- 原报告漏了更硬的一环：就绪文件路径两边不对齐。旧进程（env 未设）等的是 `readyPathFunc(pid)` 的 pid 路径（`memory.go:176-181,235-236` → `submatrix-ready-<pid>.txt`，`:167-168`），子进程被注入的却是固定路径（`memory.go:309` `readyPathFunc(0)` → `submatrix-ready.txt`，`:170`），即使子进程能 Listen 也写不到旧进程等的文件。首代进程必然 30s 超时 → `memory.go:39-41` 返回 false 继续轮询 → 再孵子进程，重复进程自孵化成立。新进程 Listen 失败只是 goroutine 返回（`server.go:242-243`），`Run()` 照常触发检测，多进程并发写产物。

### APPCORE-03 [原 P1] 就绪文件固定路径陈旧误判 — verdict=downgrade（P1→P2）
- 事实成立：`waitNewProcessReady` 只判 `os.Stat` 存在（`memory.go:242-243`），不验内容；`WriteReadyFile` 明明写了 pid+时间（`memory.go:196`）读侧完全不用；全仓无删除就绪文件代码（grep 零命中）。
- 但范围被夸大：首代进程等的是 pid 专属路径（`memory.go:167-168`），陈旧文件命中需 pid 复用，概率低；固定路径误判只在进程本身带 `SUB_CHECK_MEM_READY_FILE`（即已被重启过的二代起）成立。
- 后果也被夸大：旧进程提前退出恰好释放端口，存活子进程随后 bind 大概率成功；「服务无人运行」需要子进程恰在初始化/bind 阶段再失败。机理真、后果链第二步弱，降 P2。

### APPCORE-04 [原 P2] Run() 两 goroutine 不退出 — verdict=confirmed
- `app/app.go:292-300` shareFlushTicker 用 `for range ticker.C`，`Stop()` 不关 channel；`app.go:307-311` checkChan 消费 goroutine 全仓无人 close；`TriggerCheck`（`app.go:486-493`）入口不判 `shuttingDown`，生产调用方 `app/server.go:1191` 可达；`Run` 未 Initialize 时 `<-app.stopCh`（`app.go:314`）对 nil channel 永久阻塞。触发（查询后救检测可经 checkAborted 跳过落盘，`app.go:693`，但白启一轮与 Shutdown 竞速属实）。

### APPCORE-05 [原 P2] Shutdown 不等在途检测 + cron.Stop 返回值丢弃 — verdict=confirmed
- `app/app.go:882-887,279-282,401` 多处 `old.Stop()` 丢弃返回 ctx 属实；`shutdownOnceBody`（`app.go:842-923`）只 `cancel()`（`:867`）+ HTTP 5s 关闭（`:894-896`）+ `Sleep(500ms)`（`:919`），不等 `checking` 落空。信号/更新重启均可达。

### APPCORE-06 [原 P2] 更新类 cron 注册非原子 — verdict=downgrade（P2→P3）
- 代码形状属实：`app/cron.go:128-133` 锁内读 ID、锁外 Remove，`:150` 锁外 AddFunc，`:172-175` 失败直接 return 保留陈旧 ID（GeoDB 段 `cron.go:191-220` 同形，原报告未点名）。
- 但并发面被高估：两个重载入口都被 `reloading` CAS 串行（`config.go:355,493`），`UpdateSelfUpdateCron` 的重载侧调用方（`config.go:600` onConfigChange）不会并发；只剩启动期 `SetupUpdateTasks`（`app.go:263`）与首轮轮询（3s）在数秒窗口重叠。AddFunc 失败留陈旧 ID 属实但下次 Remove 空转无害。孤儿任务需窄窗口交错，降 P3。

### APPCORE-07 [原 P2] 重载先消费 mtime、失败不置 pending — verdict=confirmed
- `app/config.go:360-364` 先推进 `lastConfigMod`，`:371-375` 检测忙分支置 pending（此分支正确），而 `:389` `onConfigChange` 失败返回 false 时不置 pending；`applyPendingReload`（`:437-457`）只认 pending 布尔。故瞬时读/解析失败那次变更在下次改文件前不重试。`tryRecoverFromBackup` 只救「有可用备份的解析失败」（`:52-57`），覆盖不了瞬时读失败。

### APPCORE-08 [原 P2] 更新探测无条件清进程 env 代理 — verdict=confirmed
- 属实且可达面比报告更大：`app/updater.go:366-370` 无 token 时探测即 `UnsetAllProxyEnvVars()`，启动探测路径 `app/cron.go:77-83` 每次启动（非自动更新分支）都跑；`utils/proxy.go:276-288` 删 8 个 env 变量 + 关空闲连接且无恢复点，策略段 `updater.go:291-294,534,543,561,570` 的 clearProxy=true 同样不可逆。容器要求清 PROXY 掩盖了宿主机 env 代理部署的影响面。

### APPCORE-09 [原 P2] 5s drain 放行 + 解锁后重启窗口 — verdict=downgrade（P2→P3）
- 代码属实：`app/updater.go:335-342` drain 限时 5s 后放行下一策略（同 exe 并发写窗口存在）；`:451-453` 成功先 unlock 再 restart。
- 但两处后果均被条件化：并发写需 `UpdateTo` goroutine 不理会 ctx 取消（库是否尊重 ctx 原报告存疑区 4 自认未核）；解锁后第二轮要先过 30s 探测段（`updater.go:458-459`）才谈下载，而 Windows 重启窗口是 HTTP 5s + 500ms（`app.go:896,919`），第二轮实际只能探到一半就随旧进程退出。且「先解锁再重启」是 2026-12-15 死锁修复的刻意锁序（`updater.go:437-442` 注释），有意取舍非疏漏。降 P3。

### APPCORE-10 [原 P2] Initialize 失败不回收 + HTTP 绑定失败被吞 — verdict=downgrade（P2→P3）
- 事实属实：`app/app.go:229` `initConfigWatcher` 先起轮询（`config.go:227`）与 inotify goroutine，`:236-238` `initHTTPServer` 失败直接 return 不关 watcher；HTTP 真绑定在 goroutine（`server.go:235-249`），失败只打日志，`Initialize` 已报成功。
- 降级理由：CLI 模式 main 随即退出，泄漏无实际叠加面；「GUI 重试叠加」在仓内无调用点（GUI 外壳在仓外，原报告自认）；预探 TOCTOU（`app/gui.go:134-136` checkPortFree bind-then-close）真实存在但窗口窄且 CLI 路径预探失败即 return（`app.go:216-225`）。留 P3 潜伏账。

### APPCORE-11 [原 P2] SetPorts 不换运行中监听 — verdict=downgrade（P2→P3，潜伏）
- 事实属实：`app/gui.go:162-164` 裸写 `GlobalConfig.ListenPort/SubStorePort` 后 return nil，运行中 server Addr 从未变更，`onConfigChange` 只重配定时器不重启 HTTP。唯一生产侧证据：仓内 grep 只有定义（`gui.go:142`）与测试调用，无生产调用方；`SubStorePort` 自移除后无消费点。原报告自定的「潜伏死代码」类别与 P2 并存偏高，降 P3。

### APPCORE-12 [原 P2] triggerCheck 无 recover — verdict=confirmed
- `app/app.go:516-520,578-582` defer 只复位 checking；`app/app.go` 全文 grep `recover()` 零命中（只有 `.Stop()` 命中）；三入口（ticker `:473-477`、cron `:424-425`、checkChan 派生 `:308-310`）均无上层 recover，panic 穿透即杀进程。概率取决于 check 包内部自救（其部分路径自带 recover），但 app 层缺口确凿。

### APPCORE-13 [原 P3] waitGoroutinesDrain 基线判据 — verdict=confirmed
- `app/app.go:799-811` 基线在清理后此刻取样（`:801`），判据 `current <= baseline/2 || current < 50`（`:806`）；常驻 goroutine ≥100 且未腰斩时等满 30s，期间 `checking=true`（`app.go:548` 调用点在释放前），且 `runtime.GC()+FreeOSMemory` 同步执行（`:784-786`）。原报告「固定空等」措辞略过：基线取样后多数情形第一圈即满足；只在存量偏大时成立，维持 P3。

### APPCORE-14 [原 P3] 错误吞没组 — verdict=confirmed
- `save.SaveGroup` 为 void 签名（`save/save.go:681`），`app/app.go:710-711` 无条件打「组检测完成」；`utils.ExecuteCallback` 返回 error（`utils/callback.go:39`，签名注释 `:37-38` 明示不静默），`app/app.go:761` 丢弃返回值；`app/atomicfile.go:107,113` Glob/Remove 错误静默；`app/app.go:889,897` lastErr 可被后者覆盖冲掉中间错误。四点均亲自核实。

### APPCORE-15 [原 P3] 迁移门控缺陷 — verdict=confirmed
- `app/config_migrate.go:99-120`：`KeepSuccessProxies`/`RenameNode` 均以顶层 typed view 指针非 nil 为门（view 定义 `:31,35`，无 Groups 字段），组内旧键永不迁移属实；`:151-158` `strings.Contains(content, deadKey+":")` 命中注释/字符串即 `needWrite=true` 并记 migrated，`dropKeyLine` 未变的情形下仍原子重写一次（启动期，无循环风险）。

### APPCORE-16 [原 P3] useIntervalTimer 对 interval<=0 无守卫 — verdict=confirmed（潜伏）
- `app/app.go:466` `time.NewTicker(time.Duration(app.interval) * time.Minute)`，锁内只判 `done==nil`（`:462`）；生产路径由 `clampCheckInterval`（`app.go:233,346-354`，钳制：<=0→2880、<=60→60）覆盖，当前无可达路径，判潜伏纵深缺口，维持 P3。

### APPCORE-17 [原 P3] GeoDB TryLock 立刻 Unlock — verdict=upgrade（P3→P2）
- 属实且后果比原报告（存疑区 5）更重：`app/cron.go:202-208` 临界段只有打日志，下载在锁外；核 `assets/maxmind_db_process.go:283-296`：`installMMDBDownload` 用固定名 `dbPath+".tmp"`（非唯一临时文件），先 `os.Remove` 再下载、校验后 Rename。两次并发回调会在同一 .tmp 上互覆，校验与 rename 撕裂可发布损坏库。原报告因未核该实现停在「浪费流量」下限，实测应为文件并发写撕裂。且 GeoDB cron 与自更新共用 `updateMu`（`app.go:101-104`），口径不一致属实。

### APPCORE-18 [原 P3] formatNextRunTime 时区整除截断 — verdict=confirmed
- `app/app.go:338-341` `offset/3600` 整数除法：UTC+5:30→`UTC+5`、+5:45→`UTC+5`、负半小时偏移向零截断。仅日志展示，维持 P3。

### APPCORE-D1 [原 P3] reloadConfigAfterSave 零调用陷阱包装 — verdict=confirmed（潜伏）
- `app/config.go:542-545` 定义在，仓内 grep 无生产调用点（仅定义与测试字符串断言 `app/fixes_appcore9_test.go:162`）；`server.go` 三处均已用 `ApplyConfigAfterSave` 双返回值（如 `server.go:1919`）。函数头注释（`config.go:540-541`）自认交接后删除。潜伏成立，维持 P3。

### APPCORE-D2 [原 P3] GetRouter 仓内零调用 — verdict=confirmed（潜伏）
- `app/app.go:321-324` 定义，仓内 grep 无调用点；直接交出内部 `*gin.Engine` 的风险描述成立，但仓外 GUI 用法未知，保持潜伏 P3 不升格。

### APPCORE-D3 [原 P3] Sub-Store 孤儿配置三处写入 — verdict=confirmed（潜伏）
- `app/config_migrate.go:637-640` 空端口时返回（触发面仅存量老配置）、`app/config.go:139-187` 首创注入随机 `sub-store-path` 并打 Info（`:175`）、`app/gui.go:163` SetPorts 写 SubStorePort，三处均亲自读到；字段本身保留在 `config/config.go:170-171` 仅兼容解析，子系统 §26 已移除。新装 config 多一条无消费键属实，维持 P3。

### APPCORE-D4 [原 P3] singbox 迁移段 — verdict=downgrade（证据降格：机理确认、死代码结论未证）
- 段落与改写属实：`app/config_migrate.go:160-236`，命中旧版时写 sinspired 远程 URL（`:182,185,216,219`），`rewriteSingboxBlock` 存在。
- 但「无生产消费方」原报告自认引用 CLAUDE 既有审计、未重 grep 全仓 singbox 消费点（其存疑区同口径），本轮亦无新证据可独立坐实该结论。保留 P3 潜伏账并标证据不足，不按确认死代码计。

### APPCORE-D5 [原 P3] BeforeExitHook 被赋空函数 — verdict=confirmed（潜伏）
- `app/app.go:245-246` 空赋值属实；`utils/signal.go:112-113` 兜底定时器在 Exit 前调用它。正常路径由 `Shutdown` 开头 Flush 覆盖（`app.go:846`），强退路径第一道清理被短路、后来者注册会被覆盖，维持 P3。

## 账目
- confirmed 15：02,04,05,07,08,12,13,14,15,16,18,D1,D2,D3,D5
- downgrade 7：01（P1→P2）、03（P1→P2）、06（P2→P3）、09（P2→P3）、10（P2→P3）、11（P2→P3）、D4（证据降格）
- upgrade 1：17（P3→P2）
- refuted 0
- 调整条数合计 8（7 降 1 升）
- 复核后 P1 清单：仅 APPCORE-02。
- 最被夸大的一条：APPCORE-01——「`fatal error: concurrent map read and map write`」无法构造（整结构赋值不写 map 条目、该 map 全仓只读 len/range、写方有 CAS+checking 双门），真实缺陷只是非检测期无锁撕裂读与两处锁外回滚直连点，P2 足矣。

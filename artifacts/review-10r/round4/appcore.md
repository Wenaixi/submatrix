# R4 · APPCORE fix-now 落地报告（02/03/05/07/08/12）

- 范围：仅 `decision-app.md` 中 APPCORE-02/03/05/07/08/12 六条，不扩范围。
- 写域：`app/app.go`、`app/cron*.go`（实际未改）、`app/monitor/**`、`app/updater*.go`、`app/config*.go`、`utils/proxy.go`（08 根因助手，decision 预估文件含之）、`app/server.go` 监听 goroutine 一段（02 必碰，见冲突栏）。
- 纪律：最小 diff、改到根、LF 行尾（CR 计数全 0，`git diff --ignore-all-space --stat` 与普通 diff 同量级，无污染）；每条留先能红的回归断言。未 commit、未 push。

## APPCORE-02 [P1] 内存超限自重启端口交接死锁 — done

- 改了什么：
  1. `waitNewProcessReady` 等待路径统一为 `readyPathFunc(0)`（与子进程注入的固定路径同源），删除 pid 路径等待分支；新增 `waitNewProcessReadyFrom(pid, startedAt)` 承接带 Start 时刻的校验。
  2. `checkMemory` 等待失败时先回收子进程（`cmd.Process.Kill()` + 等 `dead` 通道，5s 有界）再返回 false，禁止把未就绪子进程留在外面继续 `Run()`。
  3. `app/server.go` 监听 goroutine：就绪信号与绑端口解耦——先 `monitor.MarkReady()`，再进绑端口重试循环（失败每 200ms 重试、总时长约 40s），旧进程退出释放端口后子进程自然绑上；注释写明「就绪 = 子进程已初始化并将重试绑端口」及残余并发窗口。
- 文件：`app/monitor/memory.go`、`app/server.go`（仅监听 goroutine 段）
- 测试：`TestR9ReadyPathAlignsWithInjection`（源码锚点：`readyPathFunc(0)` / `cmd.Process.Kill()`）；`TestR9ReadyFileGate`（加固：就绪内容校验）；`TestR9StaleReadyFileRejected`（03 一并）。
- 验证：`go test ./app/monitor/ -run TestR9 -count=1` PASS（4/4）。

## APPCORE-03 [P2] 就绪文件陈旧误判（随 02 同批） — done

- 改了什么：`checkMemory` 在 `cmd.Start()` 前 `os.Remove(readyPathFunc(0))` 删陈旧文件；`waitNewProcessReadyFrom` 读内容校验 pid==子进程 pid 且时间戳不早于本次 Start（解析 `WriteReadyFile` 的 `"<pid> <RFC3339Nano>"`），两条都满足才就绪；`processAlive` 死判据保留。
- 文件：`app/monitor/memory.go`、`app/monitor/r9_ready_test.go`
- 测试：`TestR9StaleReadyFileRejected`——旧 pid 陈旧内容→false、本 pid 旧时间戳→false、本 pid 新鲜→true。
- 验证：同上 PASS。

## APPCORE-05 [P2] Shutdown 不等在途检测，cron.Stop() 返回值被丢弃 — done

- 改了什么：
  1. 新增 `stopCronAndWait(c, timeout)`（`<ctx.Done()` 等干净，有界超时打 Warn），替换 `Run` defer、`shutdownOnceBody`、`setTimer` 三处裸 `old.Stop()`（含 updateCron 两处），均在锁外调用。
  2. `shutdownOnceBody` 在 `cancel()` + `shuttingDown` 之后、HTTP 关闭之前加有界等待 `checking` 落空（`waitCheckingIdle`，与 HTTP 关闭共用 5s 总预算口径），超时 Warn 后继续。
- 文件：`app/app.go`、`app/fixes_r4_appcore_test.go`（新建）
- 测试：`TestR4StopCronAndWaitBounded`（阻塞 job 超时附近返回不挂死）、`TestR4WaitCheckingIdle`（预算内落空返回 true、永不落空在预算附近返回 false）。
- 验证：`go test ./app/ -run TestR4 -count=1` PASS。

## APPCORE-07 [P2] 重载先消费 mtime、失败不置 pending — done

- 改了什么：`reloadByModTimeInner` 推进 mtime 前保存 `prevMod`；结尾 `onConfigChange` 失败时回滚 `lastConfigMod` 为 `prevMod`（仅当仍等于本次 `modTime`，不覆盖更新变更的推进）并 `pendingReload.Store(true)`，下个 3s tick 自然重试。关闭期 `ctx.Done()` 分支不置 pending、不回滚（进程退出），与 decision 一致。
- 文件：`app/config.go`、`app/fixes_r4_appcore_test.go`
- 测试：`TestR4ReloadFailureRollsBackMtime`——非法 YAML + 未来 mtime → 返回 false 且 `lastConfigMod` 未推进、pending 置位；换合法内容再推 mtime 复调成功。
- 验证：PASS。

## APPCORE-08 [P2] 更新探测/策略无条件清进程 env 代理且不恢复 — done

- 改了什么：
  1. 探测路径：删除 `detectLatestReleaseCtx` 无 token 分支的 `UnsetAllProxyEnvVars()`；探测改走独立构造点 `newDirectGitHubClient`（本文件内直连口径单一出处 `directTransport()` Proxy=nil）。残余：go-selfupdate 的 `NewGitHubSource` 不暴露 HTTPClient 注入面，库内部默认 client 仍可能读 env——本批保证 app 侧不再清全局 env，库限制记未尽项。
  2. 策略段：`tryUpdateOnce` 的 `clearProxy` 改为快照→清除→`defer` 恢复成段；`utils/proxy.go` 新增 `SnapshotProxyEnv/RestoreProxyEnv`（覆盖被清 8 键含未设置状态，`proxyEnvMu` 内成段串行）。
- 文件：`app/updater.go`、`utils/proxy.go`、`app/fixes_r4_appcore_test.go`
- 测试：`TestR4ProxyEnvSnapshotRestoreRoundTrip`（8 键往返逐字一致含未设置）、`TestR4DetectDoesNotClearProxyEnv`（已取消 ctx + 无 token，修复前必红）、`TestR4TryUpdateOnceRestoresProxyEnv`（助手链行为 + defer 源码锚点；`selfupdate.Release.version` 未导出无法构造非空 Release 真跑，见报告注）。
- 验证：PASS。

## APPCORE-12 [P2] triggerCheck/triggerGroupCheck 无 recover — done

- 改了什么：抽共用助手 `deferRecoverCheck(app, released)`（`recover()` → Error 日志含 stack、`CurrentStepName` 置失败态、未 released 时复位 `checking` 并置 released），在两入口既有 defer 内第一行调用。注释写明只兜同 goroutine 的天花板。
- 文件：`app/app.go`、`app/fixes_r4_appcore_test.go`
- 测试：`TestR4DeferRecoverCheck`（panic 被吞、checking 复位、released 置位；正常返回不改变二者）、`TestR4RecoverInCheckEntries`（源码锚点：两入口 defer 各调一次且 `recover()` 命中 ≥1）。
- 验证：PASS。

## 验证汇总（PATH 加 C:/Users/Administrator/sdk/go1.26.5/bin）

```
go build ./...                          → 通过（无输出）
go vet ./app/... ./utils/...            → 通过（无输出）
go test ./app/monitor/ -run 'TestR9' -count=1 -v   → PASS (4/4)
go test ./app/ -run 'TestR4' -count=1 -v           → PASS (8/8)
gofmt -l 本批文件（新测试已格式化）      → 干净；app/server.go 一处既有长行（togStage）非本批，未动
LF 检查：六文件 CR 计数全 0
```

未跑 app 全量（慢 bcrypt 测试，按派工指令禁止）。

## 冲突

- APPCORE-02 第 2 步必碰 `app/server.go` 监听 goroutine（`initHTTPServer` 内一段）。改前已重读该段：另一代理（appweb）在同文件改的是静默日志中间件/凭据判据与预览分组路由，与监听 goroutine 不在同一函数，不冲突。
- 构建过程中一度出现 `proxy/group_fetch.go: "regexp" imported and not used`（另一代理在途改动，不在本代理写域），最终 `go build ./...` 已恢复通过，未触碰该文件。

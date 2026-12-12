# 同源缺陷横切报告（sibling-patterns）

扫描范围：`D:\newC\work\submatrix`，Go 220 个文件（含 `_test.go`）与 `frontend/src` 全部 TS/TSX。
方法：ops_grep 逐模式检索 + 逐条读原文行确认；每条 occurrence 均为亲眼读到的原行。
死路径判定只用两类硬证据：`//go:build` 构建标签排除，或该符号在本仓无调用者。

## 汇总

| 类 | 模式 | 命中 | 活/死 |
|---|---|---|---|
| 1 | swallowed-error | 13 | mixed（11 活 / 2 dead：android、ios 构建标签） |
| 2 | ignored-caller-context | 8 | live |
| 3 | http-status-ignored | 2 | live |
| 4 | unbounded-goroutine-or-collection | 2 | live |
| 5 | unchecked-index-or-deref | **0** | 无命中（已守卫清单见下） |
| 6 | 重复实现 | 6 族 / 21 处 | live |

---

## 1 被吞掉的错误（13）

最集中的两处是统计落盘与分析链：`SaveToStats` 的返回错误在四处被 `_ =` 丢弃，
后果不是「少一个文件」，而是「界面数据全 0 但检测时间正常」——2026-11-16 那次事故的直接放大器。

```
app/config_migrate.go:68      _ = yaml.Unmarshal(data, &view)
app/config_migrate.go:304     major, _ = strconv.Atoi(m[1])
app/config_migrate.go:305     minor, _ = strconv.Atoi(m[2])
app/config_migrate.go:58      return nil           // ReadFile 失败被当成「无需迁移」
check/analysis_stats.go:841   _ = method.SaveToStats(... "subs-analysis.yaml" ...)
check/analysis_stats.go:1175  _ = method.SaveToStats(... "subs-filter.yaml" ...)
proxy/proxies.go:917          _ = method.SaveToStats(... "sub-urls.yaml" "订阅净化")
proxy/proxies.go:920          _ = method.SaveToStats(... "sub-urls.yaml" "订阅排序")
check/proxy_dialer.go:89      _ = conn.SetDeadline(...)   // CONNECT 隧道可能永久阻塞
check/proxy_dialer.go:97      _ = conn.SetDeadline(time.Time{})
converter/script/globals.go:29..38   _ = e.SetGlobal(...) ×10   // 脚本全局静默缺失
utils/path_android.go:22      _ = json.Unmarshal(...)      // dead：//go:build android
utils/path_ios.go:21          _ = json.Unmarshal(...)      // dead：//go:build ios
```

排除项（避免误报）：`app/server.go` 六处 `_ = app.loadConfig()` 是失败分支的刻意回滚，
旁边都配了 slog；`atomicfile.go`/`save.go` 的 `_ = os.Remove(tmp)` 是清理；
`app/auth_api.go:66` 的 `_ = a.VerifyPassword("dummy...")` 是恒定时间比对，均不计入。

根修：统计落盘收敛为 `persistStats(name, doc) error` 并向上传播；迁移在 `migrateConfig` 入口判错。

---

## 2 忽略调用方 context（8）

`app/updater.go:302` 与 `:361` 是同一函数族的两处裸 `context.Background()`，GitHub API 半开连接可无限挂住；
`save/method/minio.go:36` 的上传同理。`http.DefaultClient` 的三处（maxmind、updatesubs×3）没有 Timeout。

`check/platform/speed.go:118` 与 `proxy/fetch.go:853` 属于「函数签名里根本没有 ctx」，
取消信号传不进去——force-close / 关机时正在跑的下载只能等超时。

---

## 3 HTTP 响应不判状态码（2）

Go 侧结论：**没有发现活代码漏判**。逐一核过 `Do()`/`Get()` 站点：proxy/info.go 四个函数、
save/method/{gist,webdav,cloudflare_r2}.go、save/save.go:149、utils/notify.go:277、
utils/updatesubs.go:52、assets/maxmind_db_process.go:165、check/proxy_dialer.go:102 都判了。

真正的问题是 `check/platform/google.go:82` 的 `_ = statusCode`：入参被丢弃，函数改用自己读到的状态码，
「参数已判状态码」是假象，后来人删掉入参或改判都会踩空。
TS 侧只有 LoginPage 的 `/admin/version` 绕过 `apiRequest` 直接 `fetch` 后 `.then(r => r.json())`，未判 `r.ok`。

---

## 4 无界 goroutine / 集合（2）

`app/app.go:292` 对每条 checkChan 信号 `go app.triggerCheck()`，无 WaitGroup，
靠 `checking.CompareAndSwap` 事后收敛（不是上限）。
`check/check.go:763` 每跨一个 gcThreshold 起一个 FreeOSMemory 协程，无等待。

明确排除：login_throttle 有 4096 条目上限且满时失败关闭；breaker map 带 TTL 且每轮 ClearCache；
globalAliveNodes / SubStats 每轮重置；lookupViaServers 用带缓冲 channel。

---

## 5 未校验索引 / 解引用（0 命中）

本轮**没有找到**未守卫的索引或解引用。所有高危点都复核过，逐条如下（第二轮核实请勿报成缺陷）：

| 位置 | 守卫 |
|---|---|
| check/check.go:745 `proxies[index]` | `if index >= int64(len(proxies))` |
| check/analysis_stats.go:1190 `runes[0..1]` | `if len(runes) != 2` |
| check/analysis_stats.go:574 `sortedURLs[0]` | `len(sortedURLs) > 0` |
| check/platform/tiktok.go:36 | `len(matches) >= 2` |
| check/platform/gemini.go:131 / google_loc.go:42 | `m == nil` 先返回 |
| check/platform/youtube.go:79 | `len(m) > 1` |
| check/platform/iprisk.go:67 | 注释记录了历史 panic，改 SplitN + len 判定 |
| converter/parser/uri.go:233 | `if len(parts) < 6 { return }` |
| app/config_redact_list.go:65 `raw[0]` | `if raw == "" { return }` |
| app/sub_info.go:205..207 `parts[0..5]` | `switch len(parts)` 分支内取用 |
| cmd/subctl/presets_cmds.go:45 `info[0]` | `presetCatalog` 类型是 `map[string][2]string`，定长数组编译期安全 |
| frontend AnalysisView.tsx:54 | `selectedGroup && perGroup[selectedGroup] ?` |
| frontend GroupsView.tsx:49 | `if (m)` |

注：`presetCatalog` 这条我最初按切片误判，读定义（`map[string][2]string`）后撤回，故本类记 0。

---

## 6 同一逻辑被复制多份（6 族 / 21 处）

### 6.1 组名校验 3 份 + 保留名表 2 份
`app/server.go:1412` 与 `save/save.go:384` 是**逐字相同**的正则，前端 `model.ts:100` 第三份；
`windowsReservedNames` 在 server.go:1419 与 save.go:389 各一张。改一处等于没改。

### 6.2 cron 解析器 2 份
`app/app.go:377` 与 `app/sub_info.go:186-188` 手抄同一组 `SecondOptional|...|Descriptor`。
前者决定「什么时候跑」，后者决定「界面上显示的下次时间」，漂移后会出现「显示 2:00、实际 4:00」。

### 6.3 测速开关 3 处
`config/group.go:197`、`:289`、`:270` 三处对「SpeedTestURL 为空即关闭测速」各写一遍，
且 197 与 289 的判定口径已经不同（一个有 TrimSpace）。

### 6.4 回环判定 2 份
`proxy/fetch.go:1152 isLoopbackLiteral` 与 `app/share_handler.go:282 isLoopbackHostname`，
后者的注释自己承认「与 proxy 包同口径」——注释不是共享代码。

### 6.5 YAML 行级改写/引号 4 套
`app/config.go:157`、`app/config_migrate.go:660`、`app/gui.go:229`、
`frontend/src/views/ConfigView.tsx:201`。第 9 节记录的 CRLF 事故（设置页全空）
就是这四套规则各自演化、其中一套写错正则导致的，典型「修一处等于没修」。

### 6.6 国旗码点范围 4 份
`proxy/rename.go:92`、`converter/processor/ops.go:164`、`converter/script/proxyutils.go:136`、
`check/analysis_stats.go:37`。范围一旦要扩（例如补 tag 字符），四处都得改。

---

## 最该「一次改到根」的前 5 条

1. **组名校验下沉 utils**：3 份正则 + 2 份保留名表，安全相关（路径穿越），且是当前最容易再分叉的。
2. **统计落盘错误统一传播**：4 处 `_ = SaveToStats`，直接决定「数据全 0 却显示检测成功」是否复发。
3. **cron 解析器单一实例**：2 处 flag 手抄，调度与展示口径已不同源。
4. **国旗码点常量 + 转换函数**：4 处硬编码 0x1F1E6，跨 rename/converter/stats 三个包。
5. **config_migrate 的 Unmarshal/Atoi 判错**：启动迁移静默失败会让所有存量配置停在旧格式，
   且没有任何日志线索（本次扫描里最隐蔽的一处）。

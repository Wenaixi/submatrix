# app/web 后端只读审查发现（11 个文件）

范围：app/server.go、app/gateway.go、app/auth.go、app/auth_api.go、app/login_throttle.go、app/share_handler.go、app/share_store.go、app/share_utils.go、app/shares_api.go、app/export_api.go、app/substore_removed.go。

统计：P1 2 条 / P2 7 条 / P3 3 条，共 12 条。

## app-web-01 [P1] shares.json 解析失败被静默吞掉，启动时的补齐逻辑随即用空列表覆盖磁盘，全部分享链接永久丢失

- 文件/行号：`app/share_store.go:520`
- 置信度：high

```go
func (s *ShareStore) load() {
	// 加载分享项
	if data, err := os.ReadFile(s.path); err == nil {
		var list []*Share
		if err := json.Unmarshal(data, &list); err == nil {
			for _, sh := range list {
				s.shares[sh.ID] = sh
			}
		}
	}
```

**为什么是缺陷**

load() 只处理 err == nil 的两条分支，json 解析失败（文件被截断、被手改、旧版本写入格式不同）时既不打日志也不报错，s.shares 保持空 map。紧接着 app.go:180-183 的 Initialize 会 GetShareStore() 后立刻 EnsureDefaultShares(groupNames())，只要有组就会 created>0 并调用 s.save() 把「只有默认分享」的列表原子写回 shares.json —— 损坏文件被覆盖，用户手建的所有分享码（已发出去的订阅链接）永久消失且无任何线索。同一函数下半段对 share_stats.json 的 Unmarshal 也是同一写法。

**触发条件与后果**

shares.json 被写坏或内容不是合法 JSON（断电、外部编辑、跨版本迁移）→ 下次启动 load 静默返回空 → EnsureDefaultShares 覆盖写盘 → 所有 /share/<code> 链接 403，统计也一并丢失，日志里一句提示都没有。

**最小修复**

把 `if err := json.Unmarshal(data, &list); err == nil` 改成显式 else：slog.Error 记录错误并把原文件改名为 shares.json.corrupt（保留现场），再让列表为空；统计文件同样处理。

## app-web-02 [P1] GET /api/logs 只要读日志出错就删除整份日志文件，而前端每 2 秒轮询该接口

- 文件/行号：`app/server.go:1026`
- 置信度：high

```go
	lines, err := ReadLastNLines(logPath, MaxLogLines)

	if err != nil {
		// 自动清理损坏日志
		slog.Warn("日志文件损坏，自动清理", "path", logPath, "error", err)

		// 删除损坏日志
		_ = os.Remove(logPath)
```

**为什么是缺陷**

ReadLastNLines 把「某一行超过 64KB」也当成错误返回（server.go:1191-1197 的 len(line) > maxLineSize 分支设置 scanErr），于是「有一条超长日志」和「文件真的损坏」在上层无法区分。上层选择的是 os.Remove + 重建空文件：一次瞬时可恢复的读取异常（单行超长、Windows 上日志被轮转/占用导致 os.Open 或 ReadString 失败）就抹掉整个日志。更糟的是 MonitorView.tsx:31 每 2000ms 轮询 getLogs，一旦触发就是「每 2 秒删一次」，且 Unix 上 slog 仍持有已删除 inode 的 fd，后续日志写进被 unlink 的文件，界面永远显示空。

**触发条件与后果**

任何一条日志 ≥64KB（错误信息里带了整段响应体/配置片段），或日志文件被外部轮转占用 → 打开监控页 → 日志文件被删除，历史与后续日志一起丢。

**最小修复**

把 err 分支改为只上报不删除：slog.Warn + c.JSON(200, gin.H{"logs": []string{"[日志读取失败]"}}) + return；同时把 ReadLastNLines 的超长行分支改为「跳过该行但不返回 error」，让可恢复与不可恢复分开。

## app-web-03 [P2] 脱敏还原按「出现顺序」配对，调整组顺序保存时会把密钥错配到别的组

- 文件/行号：`app/server.go:753`
- 置信度：medium

```go
func restoreRedactedSecrets(submitted, onDisk string) string {
	out := submitted
	for _, k := range sensitiveConfigKeys {
		re := regexp.MustCompile(`(?m)^(\s*`+regexp.QuoteMeta(k)+`\s*:\s*)(.+)$`)

		diskVals := collectScalarValues(onDisk, re)
		if len(diskVals) == 0 {
			continue
		}

		idx := 0
```

**为什么是缺陷**

注释里已经承认「同一标量键出现多次且值不同」的场景（最典型是每个组各自的 share-password），但实现只用「第 idx 个占位符 ← 磁盘第 idx 个值」对齐：提交文本里这些键的顺序一变（用户在 YAML 编辑器里上下移动组、或删掉前面一个组再补一个），配对的语义就全错。YAML 预检只看语法，占位符被换成另一个合法值照样能通过，于是 A 组的 share-password 被写进 B 组，界面提示保存成功。

**触发条件与后果**

配置里两个及以上组各自有敏感键（share-password 等）→ 用户在设置页调整组顺序后保存 → 值按旧顺序回填，密钥静默错配，各组分享密码互换。

**最小修复**

在按序还原前加一道守卫：同一键的 diskVals 去重后长度仍 >1（说明各条目值不同）就不做顺序猜测，让 restoreRedactedSecrets 返回 error，updateConfig 直接 400 提示「请直接编辑 config.yaml」；单值场景保持现有行为。

## app-web-04 [P2] mihomo.yaml 的 token 替换是死逻辑：产物里早已没有 wenxi-admin 字面量，轮换凭据后仍下发旧 token

- 文件/行号：`app/gateway.go:183`
- 置信度：high

```go
				content := string(data)
				// 动态替换 Provider 直链的基准网络地址与鉴权 Token。
				// 本机兜底端口必须按实际 listen-port 拼，硬编码 8199 在改端口后会整体失配。
				localBase := "http://127.0.0.1:" + config.ListenPortNumber(config.GlobalConfig.ListenPort)
				content = strings.ReplaceAll(content, localBase, baseURL)
				content = strings.ReplaceAll(content, strings.Replace(localBase, "http://", "https://", 1), baseURL)
				if token != "" && token != defaultAPIKeyLiteral {
					content = strings.ReplaceAll(content, "token="+defaultAPIKeyLiteral, "token="+token)
				}
```

**为什么是缺陷**

这段替换的前提是落盘文件里含有 token=wenxi-admin（常量 defaultAPIKeyLiteral）。但产物由 save.go:372-374 的 groupProviderURL 生成，那里写的是 config.SubscriptionToken() 的真实值，所以文件里出现的是 token=<真实凭据>。而 ReplaceAll 又只在 token != "wenxi-admin" 时执行 —— 即文件里必然不含该字面量，替换命中数恒为 0。注释所承诺的「落进客户端配置里的只会是当前订阅凭据」并不成立：token 是检测那一刻写死进文件的，管理员之后轮换 subscription-key，已生成的 mihomo.yaml 经 /group 继续把旧 token 发出去，客户端随即 401。

**触发条件与后果**

改 subscription-key 但还没跑新一轮检测 → 客户端拉 /group/<组>/mihomo.yaml → provider 直链里仍是旧 token → 拉 all.yaml 401，而面板显示配置已保存。

**最小修复**

不再依赖字面量，直接把产物里所有 token 参数重写为当前值：content = regexp.MustCompile(`token=[^&"#\s]+`).ReplaceAllString(content, "token="+url.QueryEscape(token))（token 非空时执行），并删掉 defaultAPIKeyLiteral 分支。

## app-web-05 [P2] 分享限流的 key 含调用方可控的 code，可被灌满 10000 条后触发失败关闭，令全站分享拉取与验证一律 429

- 文件/行号：`app/share_handler.go:61`
- 置信度：medium

```go
func allowRequest(ip, code string) bool {
	now := time.Now()
	key := rateKey{ip: ip, code: code}
	rateMu.Lock()
	defer rateMu.Unlock()

	// 容量保护：无论新建还是已有条目，只要表超限就清理一遍过期项。
	if len(rateMap) > rateMapMaxEntries {
		for k, v := range rateMap {
			if now.Sub(v.windowStart) > 10*time.Minute {
				delete(rateMap, k)
			}
		}
		// 清理后仍然超限：拒绝新 key，避免无界增长（与 login_throttle 的失败关闭同策略）
		if len(rateMap) > rateMapMaxEntries {
			if _, exists := rateMap[key]; !exists {
				return false
			}
		}
	}
```

**为什么是缺陷**

rateKey 的第二维来自 URL 路径里的 code，而 /share/:code/*filepath 只在 inputCode == code 时才调用 allowRequest（share_handler.go:431），攻击者把两处填成同一个随机串即可无限生成新 key。每个新 key 的 windowStart 都是「刚刚」，10 分钟清理条件一条都不成立，于是表能被灌到 10000+ 条并稳定保持超限。此后任何「新 key」都被 return false —— 包括正常访客的新分享码、以及 handleSubVerify/handleEncryptedShare 使用的 (ip,"sub-verify") 桶，全站分享下载与加密分享验证一起 429，恢复要等攻击停止且条目自然过期。

**触发条件与后果**

匿名攻击者循环请求 /share/<随机串>/all.yaml?code=<同一随机串> 一万次以上（不消耗 bcrypt，不受任何前置凭据限制）→ 全站新的分享拉取与 /sub/verify 全部 429。

**最小修复**

限流 key 只用来源 IP 加固定桶名（调用处改成 allowRequest(getClientIP(c), "share")），code 不进 key；容量守卫在 key 已存在时仍应放行，只对新建 key 关闭。

## app-web-06 [P2] Create 把内部 *Share 指针直接返回给 HTTP 层，与 Toggle 的加锁写形成数据竞争

- 文件/行号：`app/share_store.go:144`
- 置信度：medium

```go
	sh := &Share{
		ID:        code,
		GroupName: group,
		Enabled:   true,
		Note:      note,
		CreatedAt: now,
		ExpiresAt: expiresAt,
		Files:     files,
	}
	s.shares[code] = sh
	s.stats[code] = &ShareStats{
		ShareID: code,
		PerFile: make(map[string]int),
		seenIPs: make(map[string]struct{}),
	}
	s.dirty = true
	s.save() // 持锁态调用（save 已改为无锁内部版）
	slog.Info("分享已创建", "id", code, "组", group)
	return sh, nil
```

**为什么是缺陷**

同一个 *Share 既存进 s.shares（后续 Toggle/Delete 在写锁下改 Enabled、MigrateGroupName 改 GroupName），又被 return 出去由 shares_api.go:127-132 的 c.JSON 在锁外序列化。List()/Get() 都刻意做了 cp := *sh 拷贝，唯独 Create 没做 —— 创建分享的响应与另一个并发请求的停用/改名同时发生时，就是「加锁写 + 无锁读」的 data race（-race 会直接报），响应体也可能带出半更新状态。

**触发条件与后果**

POST /api/shares 与 POST /api/shares/toggle（或保存组配置触发 MigrateGroupName）并发 → 数据竞争；响应里 Enabled/GroupName 与实际落盘值可能不一致。

**最小修复**

在 return 前做值拷贝：cp := *sh; return &cp, nil（map 里仍存 sh 指针），与 List/Get 保持同一口径。

## app-web-07 [P2] toggleGroupHandler 在无锁状态下原地改 config.GlobalConfig，检测/读取协程同时读同一结构

- 文件/行号：`app/server.go:1611`
- 置信度：medium

```go
	found := false
	for i := range config.GlobalConfig.Groups {
		if config.GlobalConfig.Groups[i].Name == req.Name {
			config.GlobalConfig.Groups[i].Enabled = &req.Enabled
			found = true
			break
		}
	}
```

**为什么是缺陷**

config.GlobalConfig 是进程级共享结构，loadConfig 用 *config.GlobalConfig = newConfig 整份替换且没有锁（config.go:60），项目自己的结论是「检测中途重载会读到一半新一半旧」，因此才引入 pendingReload。这里却在请求协程里直接改 Groups[i].Enabled（指针字段），而检测流程、getGroupsHandler:1405、getNodesView:1111、shares_api.go:110 都在无锁读同一片内存 —— 典型的 data race，且与紧随其后的写盘/重载之间存在窗口：写盘失败时已 loadConfig 回滚，但成功路径里「内存先改、磁盘后写」的顺序让并发 GET /api/groups 能读到尚未落盘的 Enabled。saveGroupsHandler:1520 的 config.GlobalConfig.Groups = req.Groups 是同一类写法（整片切片头替换）。

**触发条件与后果**

行内开关切换（或保存组配置）与一次正在跑的检测/并发的 GET /api/groups 重叠 → 数据竞争；-race 构建直接 fatal，普通构建可能读到旧切片或新旧混合状态。

**最小修复**

不要在内存结构上原地改：先对副本操作 —— groups := append([]config.GroupConfig(nil), config.GlobalConfig.Groups...)，在副本里改 Enabled，用 marshalGroupsBlock(groups) 生成 block 写盘，成功后再靠 loadConfig() 整体替换；失败分支无需再回滚内存。

## app-web-08 [P2] saveGroupsHandler 忽略 loadConfig 的返回值，重载失败仍回「已保存并生效」

- 文件/行号：`app/server.go:1587`
- 置信度：high

```go
	_ = app.loadConfig()

	// 分享联动：改名迁移 → 剔除已删组的默认分享 → 为新组补齐默认分享。
	// 三步顺序不可换（注释见 ShareStore.SyncSharesWithGroups）。
	// 放在配置已落盘并重载之后，确保 groups 列表是最终生效的那一份。
	GetShareStore().SyncSharesWithGroups(groupNames(), req.Renames)

	c.JSON(http.StatusOK, gin.H{
		"message": "分组配置已保存并生效",
		"groups":  config.GlobalConfig.Groups,
	})
```

**为什么是缺陷**

updateConfig 在同一场景下是显式处理重载失败的（server.go:904-910：写盘成功但重载失败返回 500 并提示重启），saveGroupsHandler 却用 _ = 丢弃错误并照常回 200「已保存并生效」。loadConfig 会因磁盘内容解析失败、配置字段非法等原因返回 error，此时内存里仍是旧 groups：后续检测按旧组跑、/api/groups 返回旧列表，而前端已经按新列表渲染并提示成功。同一函数里三处失败分支都调用 loadConfig 做回滚，只有成功路径这一处不看错误，属于典型的「写盘成功 = 宣告成功」误判。

**触发条件与后果**

组配置写到磁盘后 loadConfig 解析失败（例如组名/URL 通过了本 handler 校验但触发了配置层其它约束，或写盘与外部修改竞争）→ 接口 200 + message 已生效，实际运行的是旧配置，用户以为生效了。

**最小修复**

改成与 updateConfig 一致：if err := app.loadConfig(); err != nil { slog.Error(...); c.JSON(http.StatusInternalServerError, gin.H{"error": "配置已写入磁盘，但重新加载失败，请重启服务: "+err.Error()}); return }。

## app-web-09 [P2] getClientIP 从右往左跳过私网候选，可信代理场景下反而采信了攻击者伪造的 XFF 条目

- 文件/行号：`app/share_handler.go:103`
- 置信度：medium

```go
	remoteHost, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		remoteHost = c.Request.RemoteAddr
	}

	if isTrustedProxy(remoteHost) {
		xff := c.GetHeader("X-Forwarded-For")
		if xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.TrimSpace(parts[i])
				if cand != "" && !isPrivateIP(cand) {
					return cand
				}
			}
		}
	}
	return remoteHost
```

**为什么是缺陷**

注释写的是「若为私有/回环则忽略（防伪造）」，但实现是「跳过私网候选继续往左找」，而左边的条目完全由客户端控制。当可信代理（内网 nginx/traefik、或被设为可信的 cloudflared）转发的真实客户端是私网地址时，XFF 形如「1.2.3.4, 192.168.1.50」——真实来源被 isPrivateIP 跳过，函数返回攻击者自填的 1.2.3.4。登录限流（login_throttle）、分享限流与统计全部基于这个值，伪造一个公网 IP 即每次请求都是新来源，永远触发不了封禁。

**触发条件与后果**

配置了 trusted-proxy-ips 且真实客户端为内网地址（局域网反代/内网设备经隧道访问）→ 客户端自带 X-Forwarded-For: <任意公网 IP> → 限流按伪造 IP 计数，暴力破解不设限、统计失真。

**最小修复**

只取最右侧（代理追加的那一个）并校验：last := strings.TrimSpace(parts[len(parts)-1]); if last != "" && !isPrivateIP(last) { return last }; 不改用左侧条目，私网时回退 remoteHost。

## app-web-10 [P3] createShareHandler 在未配置分组时放行任意组名，创建的分享必然 403

- 文件/行号：`app/shares_api.go:104`
- 置信度：high

```go
	if req.Group == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "必须指定分享的组"})
		return
	}
	// 校验组存在
	groupExists := false
	for _, g := range config.GlobalConfig.Groups {
		if g.Name == req.Group {
			groupExists = true
			break
		}
	}
	if !groupExists {
		// 默认组（无 groups 配置时）也允许分享
		if len(config.GlobalConfig.Groups) == 0 {
			groupExists = true
		}
	}
```

**为什么是缺陷**

Groups 为空时把 groupExists 置 true，等于跳过全部校验，req.Group 原样存进 Share.GroupName。而读取侧 serveShareFile（share_handler.go:332）先用 groupNamePattern 校验组名、再 os.Stat(output/groups/<name>/all.yaml)：任何形如 "../x"、"默认组"、含空格的组名都会 403 或 404。接口却返回 200 与一条 buildShareLink 生成的「可用」链接，用户拿到的订阅地址永远拉不到东西。

**触发条件与后果**

配置里没有任何 groups（首次部署/全部删除）→ 手动创建分享时随便填一个组名 → 接口 200 + 链接，客户端拉取恒 403/404，且该分享会一直留在列表里无法自愈。

**最小修复**

删掉 len(Groups)==0 的放行分支；空配置场景应显式拒绝（400「尚未配置任何分组」），或在放行前至少用 groupNamePattern.MatchString(req.Group) 与目录存在性校验一遍。

## app-web-11 [P3] silentLoggerMiddleware 的静默条件对订阅 token 持有者成立，扫描/探测可完全不进访问日志

- 文件/行号：`app/server.go:325`
- 置信度：medium

```go
func (app *App) silentLoggerMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		marked := c.Request.URL.Query().Get(QueryFromCheck) == "true" ||
			strings.EqualFold(c.GetHeader(HeaderFromCheck), "true")
		if marked && hasValidInternalCredential(c) {
			c.Next()
			return
		}
		gin.Logger()(c)
	}
}
```

**为什么是缺陷**

hasValidInternalCredential 比对的是 config.SubscriptionToken()，也就是每一份发出去的订阅产物里都带着的那把凭据。因此任何订阅使用者只要在请求上加 ?from_subs_check_pro=true&token=<订阅 token>，其访问就不写访问日志 —— 包括对 /api/* 的 401 探测、对 /group/* 的目录猜测。本次修复的动机是「外部伪造者没有凭据即无法静默」，但危机点只是从「无凭据者」上移到了「低权限订阅持有者」，取证盲区依然存在，且正好落在最需要留痕的越权探测上。

**触发条件与后果**

订阅使用者带合法订阅 token + 标记参数扫描 /api/* → 全部请求从访问日志消失，事后无法从日志还原探测路径。

**最小修复**

静默只对「订阅产物之外的内部自拉」成立：条件里加 !strings.HasPrefix(c.Request.URL.Path, "/api/")（或改成只匹配 /group/* 与自身拉取用到的路径），管理接口一律留痕。

## app-web-12 [P3] 初始密码生成用 % 取模引入字符分布偏差

- 文件/行号：`app/auth.go:164`
- 置信度：high

```go
func randomPassword(n int) (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	out := make([]byte, n)
	for i := range out {
		b, err := randomBytes(1)
		if err != nil {
			return "", err
		}
		out[i] = charset[int(b[0])%len(charset)]
	}
	return string(out), nil
}
```

**为什么是缺陷**

256 % 62 = 8，字节值 0-7 对应的字符各被抽中 5 次，其余 54 个字符 4 次，前 8 个字符概率高 25%。16 位密码下整体熵损失很小（约 0.02 bit/字符），但它与文件头「用 crypto/rand 而非 math/rand：初始密码不可预测」的设计目标不完全一致，属于随机数处理上的可修正偏差；同一模式若被复制到更短的 token 生成处会放大。

**触发条件与后果**

统计大量随机密码的字符分布即可观察到前 8 个字符超额出现；对 16 位密码不改变实际强度量级。

**最小修复**

拒绝采样：const limit = 256 - 256%len(charset); 循环内 if int(b[0]) >= limit { continue }；或直接用 crypto/rand.Int(rand.Reader, big.NewInt(62)) 取值。


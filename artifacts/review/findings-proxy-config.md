# proxy / proxy-parse / config 只读代码审查发现

审查范围：proxy 根目录全部 .go（fetch / group_fetch / info / proxies / rename / shuffle）、proxy/parse/ 全部、config/config.go、config/group.go。
共 13 条：P1 3、P2 7、P3 3。全程只读，未修改任何源码。

## 1. [P1] ws-headers 字符串被原样塞进 ws-opts.headers，产物节点类型非法，客户端会拒绝整份订阅

- id: `proxy-config-01`
- 文件: `proxy/parse/normalize.go` 第 155 行
- 置信度: high

原文：

````go
	if hasPath {
		wsOpts["path"] = pathV
	}
	if hasHead {
		wsOpts["headers"] = headV
	}

	m["ws-opts"] = wsOpts
	if _, ok := m["network"]; !ok {
		m["network"] = "ws"
	}
````

**为什么是缺陷**

ws-headers 的唯一生产者是 proxy/parse/convert.go:1263（Surge / Quantumult X 的 ws-headers=Host:xxx，写入的是字符串），这里不做类型判断直接搬进 ws-opts.headers。Mihomo 的 ws-opts.headers 期望 map[string]string，产物 YAML 出现 headers: "Host: a.com" 时该 proxy 反序列化报 cannot unmarshal !!str into map[string]string；本项目只产出 mihomo.yaml 与 provider 直链，provider 型订阅会整份加载失败，而不只是丢一个节点。同一份输入在 converter/parser/pairlist.go:263-264 被正确包成 {"headers": {"Host": v}}，说明两处解析器没对齐。附带后果：utils/dedup.go:40 的 opts["headers"].(map[string]any) 断言失效，Host 不进指纹，同 IP 不同 CDN host 的节点会被误判重复丢掉一个。

**触发条件**

订阅里出现 Surge/Surfboard/QuanX 行式节点，如 `节点 = vmess, 1.2.3.4, 443, ..., ws=true, ws-headers=Host:cdn.example.com`（ParseBracketKVProxies 正是为这种格式写的）；该节点进入 all.yaml / mihomo.yaml 后客户端加载配置报错。

**最小修复**

在 normalize.go 里按类型归一化，字符串形态拆成 Host 头：
```go
if hasHead {
	switch hv := headV.(type) {
	case string:
		if _, v, ok := strings.Cut(hv, ":"); ok {
			wsOpts["headers"] = map[string]any{"Host": strings.TrimSpace(v)}
		} else {
			wsOpts["headers"] = map[string]any{"Host": strings.TrimSpace(hv)}
		}
	default:
		wsOpts["headers"] = headV
	}
}
```

## 2. [P1] 订阅拉取的 Transport 永久关闭证书校验，节点凭据与订阅 token 可被中间人截获

- id: `proxy-config-02`
- 文件: `proxy/fetch.go` 第 754 行
- 置信度: high

原文：

````go
	transport := &http.Transport{
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true},
		MaxIdleConns:        100,              // 全局最大空闲连接
		MaxIdleConnsPerHost: 20,               // 每个 Host 最大空闲连接
		IdleConnTimeout:     90 * time.Second, // 空闲超时
		DisableKeepAlives:   false,            // 开启长连接复用
````

**为什么是缺陷**

所有订阅下载（含 uuid/password/psk、机场账号、以及拼了 ?token= 的本机 /group/* 产物）都走这个 Transport，且证书校验被无条件关闭。任何能插入证书的位置（公共 WiFi、企业透明代理、被劫持的 system-proxy/fetch-proxy、被 DNS 投毒的 ghproxy 域名）都能完整读取订阅内容与订阅 token，客户端完全无感，连一条日志都不会有。同时 classifyTransportError（fetch.go:222-234）为 x509.UnknownAuthorityError / HostnameError / CertificateInvalidError 准备的 failPermanent 分支永远不可能命中，防护与它的注释一起作废。fetch.go:597-641 用大量代码堵 SSRF（防订阅源被劫持），同一信任链上的证书校验却是关的，方向矛盾。

**触发条件**

配置 system-proxy 或组级 fetch-proxy 指向不受信代理（宿主机 Clash、公共代理），或网络路径存在 TLS 中间设备；订阅明文可被读取与篡改（改成指向攻击者节点的订阅）。

**最小修复**

默认校验证书，按需显式放行：
```go
insecure := config.GlobalConfig.AllowInsecureSubURL // 新配置项，默认 false
transport := &http.Transport{
	TLSClientConfig:     &tls.Config{InsecureSkipVerify: insecure},
```
（等价最小改法：InsecureSkipVerify 直接置 false，自签站点改用 fetch-proxy 或换证书。）

## 3. [P1] 最先执行的 Sing-Box 解析器对含 outbounds 子串的整份订阅做全量 unmarshal，绕过分块解析的内存上限

- id: `proxy-config-03`
- 文件: `proxy/parse/convert.go` 第 45 行
- 置信度: medium

原文：

````go
func ParseSingBoxWithMetadata(data []byte) []map[string]any {
	// 快速特征检测：必须包含 outbounds 关键字
	if !bytes.Contains(data, []byte("outbounds")) {
		return nil
	}
	...
	// 2. 解析 JSON/YAML
	var config map[string]any
	// 使用 yaml.Unmarshal 因为它兼容 JSON 且容错性更好
	if err := yaml.Unmarshal(cleanBuf.Bytes(), &config); err != nil {
		return nil
	}
````

**为什么是缺陷**

该函数在 parse.go:54 与 stream.go:40 都是第一个被调用的解析器，唯一门槛是正文出现子串 outbounds。命中后先用 71-85 行把整份数据复制进 cleanBuf（内存 +1 倍），再对整份文档 yaml.Unmarshal（yamlchunk.go:12-15 自述 goccy 峰值约为原文 100~150 倍）。这恰是 stream.go / yamlchunk.go 用 500 节点分块拼命规避的 DoS 放大：分块只在它之后才尝试，所以放大发生在防护之前，防护等于不存在。一份 50MB（SubUrlMaxSizeMB 默认上限）的普通 Clash 订阅，只要某个节点名或注释出现 outbounds，就会在分块前先做一次 GB 级 AST 构建。

**触发条件**

恶意或超大订阅（公网免费源，无需凭据）正文包含 outbounds 子串，例如节点名 `outbounds-hk`、注释 `# sing-box outbounds`；配合默认 50MB 上限即可触达 OOM kill。

**最小修复**

收紧触发条件，并让超大数据跳过整体解析：
```go
if len(data) > 8<<20 { // 超过 8MB 交给分块/行级路径，避免 AST 放大
	return nil
}
if rest := bytes.TrimLeft(data, " \t\r\n"); len(rest) == 0 || rest[0] != '{' {
	return nil
}
```

## 4. [P2] 乱序函数里 changed 声明在 pass 外层，每轮只有第一个冲突点能走次优替换分支

- id: `proxy-config-04`
- 文件: `proxy/shuffle.go` 第 111 行
- 置信度: high

原文：

````go
	for pass := 0; pass < cfg.Passes; pass++ {
		changed := false
		// 每次 pass 重置 lastPos map，记录各 GroupKey 最近一次出现的位置
		lastPos := make(map[string]int, n)
...
				// 如果没找到完美的，但找到了相对较好的，且满足间距要求，则替换
				if !changed && bestJ != -1 {
					if checkSpacing(lastPos, i+1, metas[bestJ]) {
						swap(items, metas, i+1, bestJ)
						changed = true
						m2 = metas[i+1]
					}
				}
````

**为什么是缺陷**

changed 在 for i 循环外声明，一次 pass 内只要发生过一次 score < Threshold 的完美交换，它就恒为 true；后续每个冲突点的 `if !changed && bestJ != -1` 全部短路，次优候选替换只在每轮第一个冲突处生效。真实订阅里冲突对远不止 1 个（check.go:360-374 给 15k 节点算出 MinSpacing≈1000），结果是绝大多数相邻同 /24 段节点保留原样，打散目标落空——而打散的目的正是降低相邻同段节点被同时测死的概率（check.go:362 注释）。

**触发条件**

任一次乱序中冲突对数量 >= 2（几乎必然），且第二个冲突点没有 score < Threshold 的完美候选（相似节点成批出现时常见）。

**最小修复**

把标记改成冲突点局部的：
```go
if conflict {
	swapped := false
	if score < cfg.Threshold { swap(items, metas, i+1, j); swapped = true; m2 = mj; changed = true; break }
	if !swapped && bestJ != -1 { ... }
}
```
（外层 changed 只保留给 `if !changed { break }` 的整轮收敛判断。）

## 5. [P2] 日期占位符链接一律返回 ErrIgnore，真实失败原因（403/5xx/证书）被丢弃且不上报

- id: `proxy-config-05`
- 文件: `proxy/fetch.go` 第 535 行
- 置信度: high

原文：

````go
		// 日期占位符的语义是尝试今天和昨天，不再额外重复整轮请求。
		// ErrIgnore 假定声明于包中其它文件，若非如此请自补定义
		if hasPlaceholder {
			return nil, ErrIgnore
		}

		if !retryable {
			break
		}
````

**为什么是缺陷**

只要 URL 含日期占位符，无论 lastErr 是 403、500、DNS 不存在还是证书错误，都在这里被替换成 ErrIgnore，546-554 行的真实错误上报完全不可达。两条下游链路都因此丢信息：(1) proxy/proxies.go:676-687 对 ErrIgnore 既不打日志也不写 SubStats.ErrMsg，订阅在质检报告里只剩一条 Total=0、原因空洞的记录；(2) proxy/proxies.go:512-518 把任何 ErrIgnore 记成「日期占位符链接今日/昨日均不可用」，即便真实原因是 403 —— 正是 hasDatePlaceholder 注释（fetch.go:1091-1096）声称已修掉的那类误归因，只是换了个触发位置。

**触发条件**

订阅地址形如 `https://host/sub?token=xxx&date=${ymd}`，而源站当天返回 403/500 或域名解析失败；排障时看到的是「今日/昨日均不可用」，真实网络错误被隐藏。

**最小修复**

只在确实属于「404/410 这类日期候选耗尽」时返回 ErrIgnore：
```go
if hasPlaceholder {
	var se *statusError
	if errors.As(lastErr, &se) && (se.code == http.StatusNotFound || se.code == http.StatusGone) {
		return nil, ErrIgnore
	}
	return nil, lastErr
}
```

## 6. [P2] UA 池只有一个元素，重试轮次从不更换 UA，与分类器的换 UA 语义相反

- id: `proxy-config-06`
- 文件: `proxy/fetch.go` 第 452 行
- 置信度: high

原文：

````go
	// UA 列表池：统一使用 clash-verge，部分订阅站只认这个 UA（其它 UA 会 403 或返回空节点）
	uaList := []string{
		"clash-verge/v1.6.0",
	}

	// GitHub 地址使用浏览器 ua 和curl
	if isGitHubContentURL(parsedURL) {
		uaList = []string{
			convert.RandUserAgent(),
		}
	}
...
		ua := uaList[round%len(uaList)]
````

**为什么是缺陷**

两个分支的 uaList 都只有一个元素，uaList[round%len(uaList)] 恒等于同一个 UA，轮次之间 UA 完全相同。而 failTransient 的定义（fetch.go:166）明写「瞬时错误，重试（并换 UA）可能成功」，401/403 也被归入 failTransient 并触发整轮重试：被 UA 黑名单挡住的订阅会白白重试 SubUrlsReTry 轮、每轮再 sleep SubUrlsRetryInterval 秒，全程占用一个 fetch 并发槽位，最后仍然失败。项目自身记录过「某站只认 clash-verge、其它 UA 返回空壳」，反过来说明 UA 白名单是真实存在的门，池里只留一个值等于放弃这条策略。

**触发条件**

订阅站对 UA 做白名单（只认浏览器 UA 或只认某个 clash 版本），当前 UA 命中黑名单返回 403/空壳，重试完全无法改变结果，只延长失败耗时。

**最小修复**

池里放多个不同 UA，让轮次真正轮换：
```go
uaList := []string{
	"clash-verge/v1.6.0",
	"clash.meta/v1.19.0",
	convert.RandUserAgent(),
}
```

## 7. [P2] 指纹在命中 password 后不再写 username，同密码不同账号被静默合并

- id: `proxy-config-07`
- 文件: `utils/dedup.go` 第 88 行
- 置信度: medium

原文：

````go
	// 身份凭证 (核心 ID)
	foundCred := writeStringWithPrefix(&sb, p, "uuid", "id:")
	if !foundCred {
		foundCred = writeStringWithPrefix(&sb, p, "password", "pw:")
	}
	if !foundCred {
		writeStringWithPrefix(&sb, p, "psk", "psk:")
		writeStringWithPrefix(&sb, p, "token", "tok:")
		writeStringWithPrefix(&sb, p, "username", "usr:")
	}
````

**为什么是缺陷**

username 只在前三个凭据字段都不存在时才入指纹。对 socks5/http 节点（username+password 是标准组合），一旦 password 命中，用户名完全不参与 key：`socks5://u1:pw@1.2.3.4:1080` 与 `socks5://u2:pw@1.2.3.4:1080` 得到同一 key，被 utils.DeduplicateNodes 丢掉一个，且 DeduplicateNodes 不打任何日志。这与项目既定不变式「同 IP 不同账号保留」直接冲突；该文件 12-06 刚为「凭据不得转小写」做过同类修正，说明这条语义是被刻意维护的。

**触发条件**

同一台服务器发放多个「同密码、不同用户名」的 socks5/http 账号（自建多用户 socks、部分机场的 HTTP 上游即此形态），去重后节点数量凭空减少且无日志。

**最小修复**

把 username 从条件分支里提出来，无条件写入：
```go
writeStringWithPrefix(&sb, p, "username", "usr:")
```
放在三层 if 之后单独一行，其它逻辑不动。

## 8. [P2] FindGroupByTagOrURL 未匹配时回退到 priority 最高的真实组，把该组检测代理与协议过滤套到无关订阅上

- id: `proxy-config-08`
- 文件: `config/group.go` 第 342 行
- 置信度: medium

原文：

````go
func FindGroupByTagOrURL(tag, subURL string) ResolvedGroupConfig {
	cfg := Config{}
	if GlobalConfig != nil {
		cfg = *GlobalConfig
	}
	groups := ResolveAllGroups(cfg)
	for _, g := range groups {
		if tag != "" && g.Name == tag {
			return g
		}
		for _, u := range g.URLs {
			if u == subURL {
				return g
			}
		}
	}
	if len(groups) > 0 {
		return groups[0]
	}
````

**为什么是缺陷**

函数注释说的是「未匹配则返回全局默认组配置」，实际返回 groups[0] —— 一个带真实 Proxy / FilterProtocols / MinSpeed / SuccessLimit 的业务组（ResolveAllGroups 已按 priority 排序）。调用点 proxy/proxies.go:786-793 直接使用它的 MatchesProtocol 与 Proxy：未匹配订阅会被套上别组的检测代理（若 groups[0] 配了 proxy: http://host.docker.internal:10801，其全部节点测活失败、可用数归零），或被别组的 filter-protocols 静默丢弃（日志只有「协议过滤命中」）。匹配还是 URL 字符串全等比较，任何规范化差异（尾部空格、被 NormalizeGitHubRawURL 改写、带/不带 #fragment）都会掉进这个回退分支。config/group_test.go:118-132 把该回退固化成契约，说明这是设计缺口而非笔误。

**触发条件**

同时配置全局 sub-urls 与 groups，且某个全局订阅 URL 与任何组 urls 都不完全相等。当前唯一调用点所在入口 GetProxies 无调用者（grep 仅 proxies.go:280 定义处），属潜在缺陷；该入口一旦恢复即为活跃缺陷。

**最小修复**

未匹配时返回中性组，不让业务组参数外溢：
```go
if len(groups) > 0 {
	neutral := ResolveGroup(GroupConfig{}, cfg)
	neutral.Name = "default"
	neutral.Proxy = ""
	neutral.FilterProtocols = nil
	return neutral
}
```

## 9. [P2] 绝对地址组间引用不追加订阅 token，公网入口写法必然 401；相对路径却会追加

- id: `proxy-config-09`
- 文件: `proxy/group_fetch.go` 第 173 行
- 置信度: medium

原文：

````go
	// 绝对地址：拒绝 127.0.0.1 / localhost 等本机地址（避免组间引用写成回环）
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		if utils.IsLocalURL(u) {
			return "", fmt.Errorf("组 URL 不允许指向本机地址: %s（相对路径请写成 /group/<name>/all.yaml）", u)
		}
		return u, nil
	}

	// 相对路径：必须以 / 开头
	if !strings.HasPrefix(u, "/") {
		return "", fmt.Errorf("组 URL 既不是绝对地址也不是相对路径: %s", u)
	}
````

**为什么是缺陷**

绝对地址分支直接 return u，完全跳过 204-215 行的 token 拼接；只有相对路径分支才补 ?token=。而部署文档推荐用公网绝对地址（CLAUDE.md 第 5 节：显式填本机地址会被拒绝，公网入口为 https://sub-s.wenxi.dev）。于是 `urls: [https://sub-s.wenxi.dev/group/free-a/all.yaml]`（聚合组最常见写法）请求不带 token，被网关 UnifiedAuthMiddleware 判 401，聚合组一个节点都拿不到；改写成 `/group/free-a/all.yaml` 立刻正常。同一语义两个分支行为相反，用户只能靠试错发现。

**触发条件**

聚合组用绝对公网地址引用本程序自己的 /group/* 产物，且配置了 api-key / subscription-key；拉取全部 401，组内可用节点 0。

**最小修复**

把 token 拼接抽成两个分支共用的一步，且只在目标与本程序入口同源时拼接：
```go
full := u
token := config.SubscriptionToken()
if token != "" && sameOriginAsSelf(u) {
	if parsed, err := neturl.Parse(full); err == nil && parsed.Query().Get("token") == "" {
		q := parsed.Query(); q.Set("token", token); parsed.RawQuery = q.Encode(); full = parsed.String()
	}
}
return full, nil
```

## 10. [P2] 总入口写 sub_url 时未脱敏，与组路径的 stripQuery 口径分叉，订阅 token 会落进产物

- id: `proxy-config-10`
- 文件: `proxy/proxies.go` 第 804 行
- 置信度: medium

原文：

````go
		// sub_url 是下游（统计、报告）会用到的节点属性，需要保留在节点上；
		// 保留级别与去重键则随批次传递，不写进节点 map。
		node["sub_url"] = urlStr
````

**为什么是缺陷**

组路径（proxy/group_fetch.go:110）明确写成 `node["sub_url"] = stripQuery(fetchURL)`，并有整段注释说明「sub_url 会进 history.yaml，必须清 userinfo 与 query」；同一项目的主入口这里写原始 urlStr。urlStr 来自 config.GlobalConfig.SubUrls，机场订阅普遍是 `https://host/api/v1/client/subscribe?token=xxx` 形态，于是 token 沿 sub_url 进入 check 层（check/check.go:2048、analysis_stats.go:298）最终落进 history.yaml。app/gateway.go:27 与 app/share_handler.go:26 都把「history.yaml 的 sub_url 含 token」当作必须禁止对外分享的理由，本处却主动制造这种数据。

**触发条件**

配置里 sub-urls 带 ?token=（绝大多数机场订阅），经 GetProxies 路径处理；产物 history.yaml / 统计报告出现完整订阅地址与令牌。当前 GetProxies 无调用者，属潜在缺陷，路径一旦恢复即泄漏。

**最小修复**

与组路径统一口径，复用已有脱敏函数：
```go
node["sub_url"] = stripQuery(urlStr)
```

## 11. [P3] GetCFProxy / GetEdgeOneProxy 构造 req 并设 UA，却用 httpClient.Get(url) 发请求，UA 从未发出

- id: `proxy-config-11`
- 文件: `proxy/info.go` 第 202 行
- 置信度: high

原文：

````go
func GetCFProxy(httpClient *http.Client) (loc string, ip string) {
	url := "https://www.cloudflare.com/cdn-cgi/trace"
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		slog.Debug("创建请求失败", "error", err)
		return
	}
	req.Header.Set("User-Agent", convert.RandUserAgent())
	resp, err := httpClient.Get(url)
````

**为什么是缺陷**

req 被创建、设了随机浏览器 UA，然后被丢弃；实际请求由 httpClient.Get(url) 重新构造，发出的是 Go 默认 UA `Go-http-client/1.1`。GetEdgeOneProxy（info.go:157-174）是同一个写法。后果：注释与代码意图不符，对接边缘函数/CDN 探测点时对端若按 UA 拦截或分流会拿到不同结果；每次调用还多分配一个 request 对象。同文件 GetIPLark/GetMe 用的是 httpClient.Do(req)，说明正确写法就在同一文件里。

**触发条件**

ISP/位置检测走 GetCFProxy 或 GetEdgeOneProxy 分支，且对端对默认 UA 返回不同内容或 403。

**最小修复**

改用已构造好的 req：
```go
resp, err := httpClient.Do(req)
```
GetCFProxy 与 GetEdgeOneProxy 各改一行。

## 12. [P3] ShuffleConfig.Rand 声明了却从未被使用，文档承诺的可复现随机源不存在

- id: `proxy-config-12`
- 文件: `proxy/shuffle.go` 第 10 行
- 置信度: high

原文：

````go
type ShuffleConfig struct {
	Threshold  float64    // 相邻相似度阈值，IPv4 /24 ≈ 0.75
	Passes     int        // 改善轮数（1~3）
	MinSpacing int        // 同一 IPv4 /24 的最小间距；<=0 关闭
	ScanLimit  int        // 冲突向前扫描的最大距离
	Rand       *rand.Rand // 随机数，为空则使用 time.Now().UnixNano()
}
````

**为什么是缺陷**

全函数只有 rand.Shuffle（math/rand/v2 全局源，shuffle.go:90），cfg.Rand 没有任何读取点。注释承诺「传入 Rand 即可固定随机」，实际传入完全不生效：想复现一次乱序结果（排障、对比两次检测的节点顺序、单测断言顺序）做不到。而乱序结果直接影响测速顺序与「相邻同段被同时测死」的概率，属于影响可诊断性的语义缺口。

**触发条件**

调用方（check/check.go:363-364 未设 Rand；任何测试或未来固定种子的场景）传入 Rand 期望可复现，实际顺序每次不同。

**最小修复**

要么用起来，要么删字段。最小改法（用起来）：
```go
shuffle := rand.Shuffle
if cfg.Rand != nil {
	shuffle = cfg.Rand.Shuffle
}
shuffle(n, func(i, j int) { swap(items, metas, i, j) })
```

## 13. [P3] guardDialer 注释承诺「裸主机名只放行监听端口」，代码却是整机全端口放行

- id: `proxy-config-13`
- 文件: `proxy/fetch.go` 第 620 行
- 置信度: medium

原文：

````go
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		// 兼容只登记主机名（无端口）的旧条目：仅当端口与本机监听端口一致时才放行。
		if allowed[host] {
			return nil
		}
		ip := net.ParseIP(host)
````

**为什么是缺陷**

注释承诺「仅当端口与本机监听端口一致时才放行」，实际 `allowed[host]` 命中就直接 return nil，端口完全没参与判断——只要白名单出现一条裸主机条目，就等于对该主机放行全部端口。这正是 2026-11-26 加固注释（fetch.go:643-651、610-616）声明要杜绝的形态：「订阅源被 302 到 http://127.0.0.1:6379/history 时也能连上 Redis」。当前 dialGuardAllowlist 只写 host:port，所以这是一段死防御；但它将来极易被按注释本意复用，一旦有人登记裸主机名，SSRF 防护整体失效且无人察觉。

**触发条件**

将来任何一处向 testEndpoints 或 dialGuardAllowlist 登记裸主机名（注释明确把该用法写成受支持），此后任意端口的内网连接都会被放行。

**最小修复**

按端口判断，落实注释：
```go
if allowed[host] {
	if _, ok := allowed[net.JoinHostPort(host, port)]; ok {
		return nil
	}
	return fmt.Errorf("拒绝连接到未放行端口: %s:%s", host, port)
}
```

# save / converter 只读代码审查发现清单

审查范围：`save/save.go`、`save/multiformat.go`、`save/method/*`、`converter/{model,parser,processor,producer,script}`。仅记录缺陷，未修改任何源码。

总计 13 条：P1 × 3，P2 × 8，P3 × 2。
## save-converter-01 [P1] vlessToURI 丢弃 reality-opts，REALITY 节点导出成 URI 后必然握手失败

- 文件：`converter/producer/uri.go:111`
- 置信度：high

```go
	if p.Get("tls") == true {
		q.Set("security", "tls")
	}
	if sni := p.GetString("servername"); sni != "" {
		q.Set("sni", sni)
	}
	if flow := p.GetString("flow"); flow != "" {
		q.Set("flow", flow)
	}
	if fp := p.GetString("client-fingerprint"); fp != "" {
		q.Set("fp", fp)
	}
	return fmt.Sprintf("vless://%s@%s:%d?%s#%s", p.GetString("uuid"), p.Server(), p.Port(), q.Encode(), name)
```

**为什么是缺陷**：解析层把 security=reality 落成 tls=true + reality-opts{public-key,short-id}（converter/parser/uri.go:554-571），sing-box 生产者也在消费同一字段（converter/producer/singbox.go:138-147），说明该字段就是模型的一部分。但 vlessToURI 只判断 p.Get("tls")，输出 security=tls 而完全不带 pbk/sid/spx，REALITY 必需参数全部丢失。触发：组内存在 REALITY 节点，客户端取 URI / Shadowrocket / ShadowrocketBase64 / V2Ray 产物 -> 客户端按普通 TLS 连接服务端 REALITY 端口 -> 握手被拒，节点不可用；而产物语法合法、无任何报错，排查时只会怀疑节点失效。

**触发条件**：组内存在带 reality-opts 的 vless 节点，导出 shadowrocket.conf 或 base64.txt

**最小修复**：

```go
在 vlessToURI 的 tls 分支后补：
if ro, ok := p.Get("reality-opts").(map[string]any); ok {
	q.Set("security", "reality")
	if pbk, ok := ro["public-key"].(string); ok { q.Set("pbk", pbk) }
	if sid, ok := ro["short-id"].(string); ok && sid != "" { q.Set("sid", sid) }
}
```

## save-converter-02 [P1] ProxyUtils.download 直连任意 URL，无协议与内网校验，脚本可打云元数据与内网服务

- 文件：`converter/script/proxyutils.go:184`
- 置信度：high

```go
func utilsDownload(url string) string {
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20)) // 最多 10MB
	if err != nil {
		return ""
	}
	return string(b)
```

**为什么是缺陷**：ProxyUtils 被注入到每个脚本的全局（converter/script/globals.go:31），URL 完全由脚本文本决定，而脚本文本来自订阅配置里的 Script Operator（外部可控）。本仓同类的出站流量在 proxy/fetch.go 有 guardDialer 保护，这里只有 15s 超时。触发：脚本里写 ProxyUtils.download("http://169.254.169.254/latest/meta-data/") 或任意内网 http 地址 -> 返回体被脚本读取并可写进节点名/all.yaml，构成 SSRF 与信息外带；无 scheme 与 port 限制还能被用来探测内网存活。engine.go:9-13 的包注释自己把这一点列为接入前置条件。

**触发条件**：订阅配置里带 Script Operator，脚本调用 ProxyUtils.download 指向内网或元数据地址

**最小修复**：

```go
入口处收口：
u, err := url.Parse(url)
if err != nil || (u.Scheme != "http" && u.Scheme != "https") || utils.IsLocalURL(url) {
	return ""
}
```

## save-converter-03 [P1] RunString 无 Interrupt 与超时，脚本死循环永久占住 goroutine 且无法取消

- 文件：`converter/script/engine.go:184`
- 置信度：high

```go
// RunString 执行一段脚本代码。
func (e *Engine) RunString(code string) (goja.Value, error) {
	v, err := e.rt.RunString(code)
	if err != nil {
		return nil, fmt.Errorf("脚本执行失败: %w", err)
	}
	return v, nil
}
```

**为什么是缺陷**：goja 只在 Interrupt() 被调用时才退出执行，这里既没有 context 也没有 timer，RunString 一旦陷入 while(true){} 永不返回。调用它的 operator 逐节点 New 引擎（converter/script/operator.go:82-92），且 processor.Run 在 HTTP 请求路径上同步执行，于是单个恶意/写坏的脚本会永久占用请求 goroutine 并打满一个核，进程不重启无法恢复。包注释（engine.go:9-11）明确把“没有 Interrupt 与超时限制”列为已知缺陷。

**触发条件**：脚本内容含 while(true){} 或超长循环

**最小修复**：

```go
执行前挂定时中断：
t := time.AfterFunc(5*time.Second, func() { e.rt.Interrupt("script timeout") })
defer func() { t.Stop(); e.rt.ClearInterrupt() }()
```

## save-converter-04 [P2] Regex Rename Operator 缺空 pattern 守卫，空正则把全部节点名逐字符插花

- 文件：`converter/processor/filters.go:156`
- 置信度：high

```go
// regexRename 按正则重命名节点。
func regexRename(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	pattern := argString(args, "pattern", "regex")
	replacement := argString(args, "replacement", "replace")
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
```

**为什么是缺陷**：argString 取不到 pattern 时为空串，regexp.Compile("") 是合法正则，ReplaceAllString 会在字符串每个位置匹配一次，于是 "HK" 变成 "XHXKX"。同文件 regexFilter（13-21 行）与 regexDiscard（37-42 行）都为此写了显式守卫并在注释里说明空正则的危害，rename 这一支漏了。触发：前端/覆写里算子 args 漏填 pattern -> 整批节点名被污染，且返回 err==nil，调用方与日志都看不出异常，产物直接带着错误名字发出去。

**触发条件**：process 数组里存在 {type:"Regex Rename Operator", args:{replacement:"X"}} 但无 pattern

**最小修复**：

```go
在 Compile 之前加：
if pattern == "" {
	return ps, nil
}
```

## save-converter-05 [P2] decodeBase64IfNeeded 把明文 remarks/protoparam 当 base64 解，SSR 名字与协议参数被静默改坏

- 文件：`converter/parser/uri.go:701`
- 置信度：medium

```go
	return out, err == nil
}

func decodeBase64IfNeeded(s string) string {
	if d, err := decodeBase64Loose(s); err == nil && d != "" && !strings.ContainsAny(d, "\x00\x01") {
		return d
	}
	return s
}
```

**为什么是缺陷**：decodeBase64Loose 会自动补 padding，因此长度合适的普通 ASCII 都能“成功”解码；守卫只排除 \x00/\x01，可打印乱码照过。用同一算法实测："origin" -> \xa2\xb8\xa0\x8a，"US01" -> "Q-5"，"HK1" -> \x1c\xad。parseSSR 三处消费它（245 remarks、248 obfs-param、251 protoparam）。触发：ssr:// 的 remarks/protoparam 写明文（不少转换器就这么生成）-> 节点名变 "Q-5"、protocol-param 变乱码 -> SSR 握手参数被篡改，节点连不上，日志无任何线索。

**触发条件**：订阅里 ssr:// 链接的 ?remarks=US01 或 ?protoparam=origin 为明文

**最小修复**：

```go
加“解出来必须是可打印 UTF-8”的判据：
if d, err := decodeBase64Loose(s); err == nil && utf8.ValidString(d) &&
	!strings.ContainsFunc(d, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
	return d
}
```

## save-converter-06 [P2] history.yaml 只在池非空时写入，池被过滤空后磁盘残留上一轮历史池

- 文件：`save/save.go:613`
- 置信度：high

```go
			pool = append(pool, sanitizeProxyForYAML(stripInternalState(p)))
		}
		if len(pool) > 0 {
			deduped := deduplicateByProxyKey(pool)
			if data, err := yaml.Marshal(map[string]any{"proxies": deduped}); err != nil {
				slog.Error("序列化组历史池失败", "组", grp.Name, "err", err)
			} else {
				writeGroupFile(filepath.Join(groupDir, "history.yaml"), data)
			}
		}
```

**为什么是缺陷**：同一次落盘里 all-raw.yaml 与 nodes-view.json 已按 571-576 行注释改成无条件写（注释要求三者口径一致），但 history 段仍保留 `if len(pool) > 0`，且 604-607 行会把命中 filter-protocols 的节点全部 continue 掉。触发：组内历史节点全被协议过滤，或本轮历史池为空 -> history.yaml 保留旧文件，而 all-raw/nodes-view 已是空集 -> 客户端/前端同时读到两套矛盾状态；旧 history.yaml 还会被下一轮 scoreAndRecycle 当成有效历史继续续命，等于软禁用没有真正生效。

**触发条件**：组配置 filter-protocols 命中历史池全部节点，或本轮历史池为空

**最小修复**：

```go
把写盘放到守卫之外，空池也落盘：
deduped := deduplicateByProxyKey(pool)
if data, err := yaml.Marshal(map[string]any{"proxies": deduped}); err != nil { ... } else { writeGroupFile(...) }
```

## save-converter-07 [P2] 平台不支持现存全部协议时多格式产物既不更新也不删除，旧文件继续分发已死节点

- 文件：`save/multiformat.go:63`
- 置信度：high

```go
	wrote := false
	for _, t := range multiFormatTargets {
		data, err := producer.Produce(ps, t.target, opts)
		if err != nil {
			slog.Warn("生成客户端配置失败", "组", grp.Name, "格式", t.desc, "err", err)
			continue
		}
		if len(data) == 0 {
			continue
		}
		// 【修复 2026-12-04】改走原子写（DO-03）。
		// 主产物早就是「临时文件 + rename」，多格式产物却直接 os.WriteFile：
		// 进程在写 surge.conf 中途被杀时留下半截文件，客户端导入直接解析失败。
		// 用 WriteFileAtomic（失败只记 Warn，因为多格式是增强而非必需）。
		if !writeGroupFileAtomic(filepath.Join(dir, t.file), data) {
			continue
		}
		wrote = true
	}
```

**为什么是缺陷**：produce 成功但 data 为空时只 continue（70-72 行），既不写也不删目标文件。各平台白名单不同（如 Surge 只认 ss/vmess/trojan/http/socks5/vless/hysteria2），组内换成 tuic/ssr 后 surge.conf 本轮产出为空。触发：上一轮写过 surge.conf，本轮节点全部变成 Surge 不支持的协议 -> surge.conf 保留上一轮的节点列表，客户端按它连的全是已淘汰节点，而 all.yaml 已是新的；与 32-38 行注释声称的“每个平台一份对应配置”直接矛盾，且没有任何日志。

**触发条件**：组内节点协议本轮全部落在某目标平台白名单之外

**最小修复**：

```go
空产出时清掉旧文件：
if len(data) == 0 {
	_ = os.Remove(filepath.Join(dir, t.file))
	continue
}
```

## save-converter-08 [P2] surge/loon/qx 不输出 hysteria2 的 obfs/obfs-password，salamander 混淆节点在这三种配置里连不上

- 文件：`converter/producer/surge.go:108`
- 置信度：medium

```go
		return name + " = " + strings.Join(parts, ", "), true

	case "hysteria2":
		parts := []string{"hysteria2", sanitizeLineValue(p.Server()), itoa(p.Port()), "password=" + sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sanitizeLineValue(sni))
		}
		return name + " = " + strings.Join(parts, ", "), true
```

**为什么是缺陷**：同一缺陷在 sing-box 生产者已修并留下证据（converter/producer/singbox.go:84-94 注释写明“带 salamander 混淆的节点转成 sing-box 后连不上”），但 surgeLine(110-115)、loonLine(108-113)、qxLine(97-101) 仍只写 password + sni。触发：源里 obfs=salamander 的 hysteria2 节点 -> 三种行式产物给出无混淆参数的节点，客户端按无混淆握手，服务端期望混淆 -> 全部失败；而同一节点的 mihomo.yaml 与 URI 是对的，排查时极易误判为节点本身失效。

**触发条件**：节点带 obfs=salamander + obfs-password，客户端取 surge.conf / loon.conf / qx.conf

**最小修复**：

```go
case "hysteria2" 里补两行（Loon/QX 同口径字段名为 obfs / obfs-password）：
if o := p.GetString("obfs"); o != "" {
	parts = append(parts, "obfs="+sanitizeLineValue(o))
	parts = append(parts, "obfs-password="+sanitizeLineValue(p.GetString("obfs-password")))
}
```

## save-converter-09 [P2] loon/qx 的 SSR 分支把 protocol/obfs 原样拼进行式配置，可注入伪参数或伪节点行

- 文件：`converter/producer/loon.go:56`
- 置信度：high

```go
	case "ssr":
		parts := []string{"ShadowsocksR", sanitizeLineValue(p.Server()), itoa(p.Port()), sanitizeLineValue(cipherOf(p)), sanitizeLineValue(p.GetString("password"))}
		if proto := p.GetString("protocol"); proto != "" {
			parts = append(parts, "protocol="+proto)
		}
		if obfs := p.GetString("obfs"); obfs != "" {
			parts = append(parts, "obfs="+obfs)
		}
		return name + " = " + strings.Join(parts, ","), true
```

**为什么是缺陷**：同函数其余所有外部值都走 sanitizeLineValue，producer.go:158-183 的注释明确写了“逗号是参数分隔符、换行就是新起一条记录”。loonLine 59/62 与 qxLine 52/55 却直接 `"protocol="+proto` / `"obfs="+obfs`。触发：订阅源（外部可控）给出 obfs 或 protocol 值含 "\n" 或 "," -> loon.conf / qx.conf 里凭空多出一条伪造的代理行，或注入额外参数（如追加 ,udp=true），配置被污染且下游无校验。

**触发条件**：SSR 节点的 protocol / obfs 字段含换行或逗号

**最小修复**：

```go
两处都包 sanitizeLineValue：
parts = append(parts, "protocol="+sanitizeLineValue(proto))
parts = append(parts, "obfs="+sanitizeLineValue(obfs))
```

## save-converter-10 [P2] produceURI 单节点失败静默 continue，Shadowrocket/Base64 产物整批丢节点而调用方以为成功

- 文件：`converter/producer/uri.go:14`
- 置信度：high

```go
func produceURI(ps []model.Proxy, _ Options) ([]byte, error) {
	var b strings.Builder
	for _, p := range ps {
		uri, err := nodeToURI(p)
		if err != nil {
			continue // 单节点失败不中断整批
		}
		b.WriteString(uri)
		b.WriteString("\n")
	}
	return []byte(b.String()), nil
}
```

**为什么是缺陷**：nodeToURI 对未实现协议返回 error（54 行），produceURI 只 continue，不日志不计数，最终返回 err==nil。save/multiformat.go 因此把“50 个节点只写出 6 个”当成成功并打印正常落盘。触发：组内混有 ssr / hysteria / socks5 等 URI 生产者未实现的协议 -> shadowrocket.conf 与 base64 订阅少节点，日志全绿，用户只能靠肉眼比对发现。

**触发条件**：组内存在 ssr/hysteria/socks5 等协议，导出 Shadowrocket 或 Base64

**最小修复**：

```go
计数并告警：
var skipped int
... skipped++ ...
if skipped > 0 { slog.Warn("URI 产物跳过不支持的协议", "数量", skipped) }
```

## save-converter-11 [P3] NewWebDAVUploader 解析失败返回 nil，UploadToWebDAV 不判空直接调用方法会空指针 panic

- 文件：`save/method/webdav.go:29`
- 置信度：high

```go
// NewWebDAVUploader 创建新的 WebDAV 上传器
func NewWebDAVUploader() *WebDAVUploader {
	webdavURL := config.GlobalConfig.WebDAVURL
	if _, err := url.Parse(webdavURL); err != nil {
		slog.Error("WebDAV URL 配置错误，无法解析", "url", webdavURL, "error", err)
		return nil
	}

	transport := &http.Transport{}
```

**为什么是缺陷**：url.Parse 出错时 32-34 行 return nil，而 UploadToWebDAV（75-77 行）不判空就 uploader.Upload(...)，方法内第一句访问 w.baseURL 立即 panic。触发：webdav-url 含非法转义（如 "%"）且有人调用上传 -> 进程崩溃。当前全仓已无生产调用方（method.* 只剩 NewLocalSaver / SaveToStats 被调用），属潜伏缺陷，一旦接线即触发。

**触发条件**：webdav-url 非法 + 任一上传调用

**最小修复**：

```go
入口判空：
if uploader == nil {
	return fmt.Errorf("webdav 地址无法解析: %s", config.GlobalConfig.WebDAVURL)
}
```

## save-converter-12 [P3] gistAPIURL 是包级可变全局，每次构造都被改写且永不复位，同时构成无锁读写竞态

- 文件：`save/method/gist.go:44`
- 置信度：medium

```go
// NewGistUploader 创建新的 Gist 上传器
func NewGistUploader() *GistUploader {
	if config.GlobalConfig.GithubAPIMirror != "" {
		gistAPIURL = config.GlobalConfig.GithubAPIMirror + "/gists"
	}

```

**为什么是缺陷**：46-48 行在 NewGistUploader 里写包级变量，doUpload -> createRequest（175 行）读它，没有任何同步。触发：①配置里曾填 github-api-mirror 之后清空 -> 仍打到旧镜像（mirror 带尾部斜杠时还会拼出 //gists）；②配置热重载与上传并发 -> 数据竞争，race detector 必报。

**触发条件**：配置先设后清 github-api-mirror，或热重载期间并发上传

**最小修复**：

```go
收进结构体：
base := "https://api.github.com/gists"
if m := config.GlobalConfig.GithubAPIMirror; m != "" { base = strings.TrimRight(m, "/") + "/gists" }
... GistUploader{apiURL: base}
```

## save-converter-13 [P2] 零可用轮次连 mihomo.yaml 一起跳过，轮换 api-key 后该组 provider 直链带着旧 token 恒 401

- 文件：`save/save.go:552`
- 置信度：medium

```go
	//    回归 TestSaveGroupAllSkipped 断言的是「all.yaml 存在且 proxies 为空」。
	allYamlExists := false
	if _, statErr := os.Stat(filepath.Join(groupDir, "all.yaml")); statErr == nil {
		allYamlExists = true
	}
	if skipPrimaryArtifacts && allYamlExists {
		slog.Warn("已有 all.yaml 且本轮无可用节点，保留其磁盘现状不覆盖", "组", grp.Name)
	} else {
		if writeGroupYAML(grp, proxiesList) {
			slog.Info("组产物已落盘", "组", grp.Name, "节点", len(proxiesList), "历史", len(historyPool))
		} else {
			// 主产物未写全（磁盘满/权限不足等），不打印成功日志误导排障
			slog.Error("组产物落盘不完整", "组", grp.Name)
		}
	}
```

**为什么是缺陷**：mihomo.yaml 是唯一携带 provider token 的产物（groupProviderURL 在 355-374 行拼 ?token=）。skipPrimaryArtifacts 为真且 all.yaml 已存在时，557-559 把 all.yaml 与 mihomo.yaml 一并跳过，磁盘上那份仍写死旧 token。触发：管理员轮换 api-key（订阅链接随之更换）恰好碰上该组本轮零可用 -> 客户端继续拿到带旧 token 的 mihomo.yaml，拉 provider 得 401，直到出现一次有 alive 节点的轮次才自愈；期间只有一条 Warn，前端仍显示检测成功。

**触发条件**：轮换 api-key 后该组本轮零可用节点

**最小修复**：

```go
跳过分支里用磁盘现存节点重建 mihomo.yaml：
if skipPrimaryArtifacts && allYamlExists {
	if raw, err := os.ReadFile(filepath.Join(groupDir, "all.yaml")); err == nil {
		var doc struct{ Proxies []map[string]any `yaml:"proxies"` }
		if yaml.Unmarshal(raw, &doc) == nil {
			_ = writeGroupYAML(grp, doc.Proxies)
		}
	}
}
```

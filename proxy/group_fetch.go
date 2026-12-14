package proxies

import (
	"fmt"
	"log/slog"
	neturl "net/url"
	"regexp"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/proxy/parse"
	"github.com/Wenaixi/submatrix/utils"
)

// ProbeResult 是单条来源试拉预检的结果（供 app 层预检接口原样透出）。
type ProbeResult struct {
	Kind  string `json:"kind"` // url | local
	Ref   string `json:"ref"`  // 远程为净地址（已剥 token），本地为 local://<组名>
	OK    bool   `json:"ok"`
	Nodes int    `json:"nodes"`
	Error string `json:"error,omitempty"`
}

// ProbeGroupSources 对一组的全部来源（远程 URLs + 本地内容）逐条试拉：
// 远程复用 FetchSubsDataWithProxy 策略链（SSRF/重定向/体积防护不变），
// 本地直接走 fetchGroupLocalContent。只读，不写统计、不写产物。
func ProbeGroupSources(grp config.ResolvedGroupConfig) []ProbeResult {
	var results []ProbeResult
	for _, rawURL := range grp.URLs {
		u := strings.TrimSpace(rawURL)
		if u == "" || strings.HasPrefix(u, "#") {
			continue
		}
		fetchURL, err := expandGroupRelativeURL(u)
		if err != nil {
			results = append(results, ProbeResult{Kind: "url", Ref: stripQuery(u), Error: err.Error()})
			continue
		}
		data, err := FetchSubsDataWithProxy(fetchURL, grp.FetchProxy)
		if err != nil {
			results = append(results, ProbeResult{Kind: "url", Ref: stripQuery(fetchURL), Error: redactErrURL(err).Error()})
			continue
		}
		nodes, err := fetchGroupSubscription(data, fetchURL)
		if err != nil {
			results = append(results, ProbeResult{Kind: "url", Ref: stripQuery(fetchURL), Error: "解析失败: " + err.Error()})
			continue
		}
		results = append(results, ProbeResult{Kind: "url", Ref: stripQuery(fetchURL), OK: true, Nodes: len(nodes)})
	}
	if strings.TrimSpace(grp.LocalContent) != "" {
		localKey := "local://" + grp.Name
		nodes, err := fetchGroupLocalContent(grp.LocalContent, localKey)
		if err != nil {
			results = append(results, ProbeResult{Kind: "local", Ref: localKey, Error: "解析失败: " + err.Error()})
		} else {
			results = append(results, ProbeResult{Kind: "local", Ref: localKey, OK: true, Nodes: len(nodes)})
		}
	}
	return results
}

// fetchGroupLocalContent 解析本地导入文本：现有解析器一次只认一种格式
//（命中即返回），本地内容支持多段混写（节点 URI 多行 + Base64 段 + YAML 片段），
// 因此按空行切段逐段走 fetchGroupSubscription 再合并。全程无状态，不碰远程链路。
func fetchGroupLocalContent(content, subURL string) ([]map[string]any, error) {
	var all []map[string]any
	var lastErr error
	segments := 0
	for _, seg := range strings.Split(content, "\n\n") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		segments++
		nodes, err := fetchGroupSubscription([]byte(seg), subURL)
		if err != nil {
			lastErr = err
			continue
		}
		all = append(all, nodes...)
	}
	if len(all) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("本地内容无可识别节点（共 %d 段）", segments)
	}
	return all, nil
}

// fetchGroupSubscription 解析组订阅：优先走流式解析（避免完整 AST 峰值内存放大，
// 修掉 50MB 订阅 → 4.5GB 内存的 DoS）；流式未识别格式时回退到整体解析，行为与改动前一致。
func fetchGroupSubscription(data []byte, subURL string) ([]map[string]any, error) {
	var nodes []map[string]any
	stats, err := parse.ParseSubscriptionDataStream(data, subURL, func(node map[string]any) bool {
		if node != nil {
			nodes = append(nodes, node)
		}
		return true
	})
	if err == nil && stats != nil && len(nodes) > 0 {
		return nodes, nil
	}
	// 兜底：流式未识别（或空结果）时走原来的整体解析
	return parse.ParseSubscriptionData(data, subURL)
}

// FetchGroupProxies 按单个组的配置拉取其全部 URL，合并去重后返回节点列表。
//
// 与全局 GetProxies 的差异：
//   - 只拉取本组的 URLs（不涉及 sub-urls-remote / last-result / history）
//   - 按组协议过滤（grp.MatchesProtocol）在此处完成
//   - 每个 URL 独立拉取，失败只记 Warn 不中断
//   - 组内跨 URL 用凭证指纹去重（同 IP 不同账号保留）
//
// 返回节点列表与原始节点计数（去重前）。
func FetchGroupProxies(grp config.ResolvedGroupConfig) ([]map[string]any, int, error) {
	if len(grp.URLs) == 0 && strings.TrimSpace(grp.LocalContent) == "" {
		return nil, 0, fmt.Errorf("组 %s 没有配置任何订阅来源（URL 与本地内容皆为空）", grp.Name)
	}

	var all []map[string]any
	rawCount := 0
	var lastErr error

	for _, rawURL := range grp.URLs {
		u := strings.TrimSpace(rawURL)
		if u == "" || strings.HasPrefix(u, "#") {
			continue
		}

		fetchURL, err := expandGroupRelativeURL(u)
		if err != nil {
			// 存入即脱敏：lastErr 最终经 :276 redactErrURL 返回给 check.Wrap 日志，
			// 但存入时已脱敏可防任何未来上层直接打原始 url.Error（Unwrap 链保留）。
			slog.Warn("组 URL 展开失败，跳过", "组", grp.Name, "url", stripQuery(u), "err", redactErrURL(err))
			lastErr = redactErrURL(err)
			continue
		}

		data, err := FetchSubsDataWithProxy(fetchURL, grp.FetchProxy)
		if err != nil {
			// 日志必须用 stripQuery：fetchURL 展开时已拼入全局 APIKey（?token=xxx），
			// 直接打印会把密钥明文写进日志文件。
			slog.Warn("组订阅拉取失败，跳过", "组", grp.Name, "url", stripQuery(fetchURL), "err", redactErrURL(err))
			lastErr = redactErrURL(err)
			// 拉取失败也要在统计里留痕，否则报告里该订阅源会整条消失
			statKey := stripQuery(fetchURL)
			SubStatsMutex.Lock()
			st := SubStats[statKey]
			st.ErrMsg = redactErrURL(err).Error()
			SubStats[statKey] = st
			SubStatsMutex.Unlock()
			continue
		}

		nodes, err := fetchGroupSubscription(data, fetchURL)
		if err != nil {
			slog.Warn("组订阅解析失败，跳过", "组", grp.Name, "url", stripQuery(fetchURL), "err", redactErrURL(err))
			lastErr = redactErrURL(err)
			// 与拉取失败分支对称留痕：否则报告里该源只剩 0 节点，
			// 无法区分「源挂了」还是「格式不认识」。
			statKey := stripQuery(fetchURL)
			SubStatsMutex.Lock()
			st := SubStats[statKey]
			st.ErrMsg = redactErrURL(err).Error()
			SubStats[statKey] = st
			SubStatsMutex.Unlock()
			continue
		}

		// 单 URL 内清洗：字段归一化、有效性校验
		valid := 0
		for _, node := range nodes {
			rawCount++
			if node == nil {
				continue
			}
			typ := strings.ToLower(fmt.Sprintf("%v", node["type"]))
			if typ == "" || typ == "invalid" {
				continue
			}
			// 组协议过滤：命中的节点不丢弃，打 skipped 标记保留（不检测但落盘）。
			// _state 是给前端看的统一状态字段：alive / skipped(协议禁用) / slow(速度禁用)。
			// 死节点不进任何产物，因此没有 dead 状态。
			if grp.MatchesProtocol(typ) {
				node["skipped"] = true
				node["_state"] = "skipped"
				node["_state_reason"] = "协议 " + typ + " 在过滤列表内"
			}
			// 字段语义修正；返回 false 表示该节点无效
			if !parse.NormalizeNode(node) {
				continue
			}
			// 打上归属标记，供下游统计与报告使用
			// 注意：sub_url 存不含 token 的净地址，避免令牌泄漏到落盘产物
			node["sub_url"] = stripQuery(fetchURL)
			all = append(all, node)
			valid++
		}
		// 统计订阅源：Total 供质检报告算存活率，Size 供报告展示体积。
		// 按组拉取不经过 GetProxies，这里不写的话报告里会出现 Success>Total 的错乱
		// （Success 由 GenerateAnalysisReport 另路累加，Total 缺失就只剩除零保护后的 1）。
		//
		// 用「取较大值」而不是累加：同一订阅链接可能被多个组引用（如 free-a 与 free-b
		// 共用 5 个源），累加会让 Total 与 Success 都按组重复计数。取最大值保证
		// Total 始终代表「该订阅源自身有多少节点」，与 Success 的口径一致。
		statKey := stripQuery(fetchURL)
		SubStatsMutex.Lock()
		st := SubStats[statKey]
		if valid > st.Total {
			st.Total = valid
		}
		if len(data) > st.Size {
			st.Size = len(data)
		}
		st.ErrMsg = ""
		SubStats[statKey] = st
		SubStatsMutex.Unlock()

		slog.Info("组订阅已拉取", "组", grp.Name, "url", stripQuery(fetchURL), "节点数", valid)
	}

	// 本地内容一路：与远程结果走同一清洗/统计/去重口径。本地来源键用
	// local://<组名>，与任何远程 URL 不碰撞，报告里也能独立成行。
	if strings.TrimSpace(grp.LocalContent) != "" {
		localKey := "local://" + grp.Name
		localNodes, perr := fetchGroupLocalContent(grp.LocalContent, localKey)
		if perr != nil {
			slog.Warn("组本地内容解析失败，跳过", "组", grp.Name, "err", redactErrURL(perr))
			lastErr = redactErrURL(perr)
			SubStatsMutex.Lock()
			st := SubStats[localKey]
			st.ErrMsg = redactErrURL(perr).Error()
			SubStats[localKey] = st
			SubStatsMutex.Unlock()
		} else {
			valid := 0
			for _, node := range localNodes {
				rawCount++
				if node == nil {
					continue
				}
				typ := strings.ToLower(fmt.Sprintf("%v", node["type"]))
				if typ == "" || typ == "invalid" {
					continue
				}
				if grp.MatchesProtocol(typ) {
					node["skipped"] = true
					node["_state"] = "skipped"
					node["_state_reason"] = "协议 " + typ + " 在过滤列表内"
				}
				if !parse.NormalizeNode(node) {
					continue
				}
				node["sub_url"] = localKey
				all = append(all, node)
				valid++
			}
			SubStatsMutex.Lock()
			st := SubStats[localKey]
			if valid > st.Total {
				st.Total = valid
			}
			if len(grp.LocalContent) > st.Size {
				st.Size = len(grp.LocalContent)
			}
			st.ErrMsg = ""
			SubStats[localKey] = st
			SubStatsMutex.Unlock()
			slog.Info("组本地内容已解析", "组", grp.Name, "节点数", valid)
		}
	}

	if len(all) == 0 {
		if lastErr != nil {
			return nil, rawCount, fmt.Errorf("组 %s 全部 URL 拉取失败: %w", grp.Name, redactErrURL(lastErr))
		}
		return nil, rawCount, fmt.Errorf("组 %s 未获取到任何节点", grp.Name)
	}

	// 组内跨 URL 去重：凭证指纹（同 IP 不同账号保留），保留先出现的 URL 版本
	deduped := utils.DeduplicateNodes(all)
	// 清理去重缓存字段，避免污染输出
	for _, n := range deduped {
		utils.DeleteNodeKey(n)
	}
	// 同名节点追加序号，避免客户端冲突
	utils.RenameDuplicateNodes(deduped)

	slog.Info("组节点合并完成", "组", grp.Name,
		"原始", rawCount, "合并去重后", len(deduped))

	return deduped, rawCount, nil
}

// expandGroupRelativeURL 把组内相对路径展开为可拉取的绝对地址。
//
// 支持两种写法：
//   - 绝对地址（http:// 或 https:// 开头）：原样返回，但拒绝指向本机环回的地址
//   - 相对路径（/ 开头）：拼接 public-url（未配置则以本机 listen-port 兜底）+ 路径 + token
//
// public-url 未配置时回退 http://127.0.0.1:<listen-port>：
// 这是服务端拉取自己产物的场景，回环是预期行为，不构成外部回环风险。
func expandGroupRelativeURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return "", fmt.Errorf("URL 为空")
	}

	// 绝对地址：拒绝 127.0.0.1 / localhost 等本机地址（避免组间引用写成回环）。
	//
	// 本机判定必须用纯文本 isLoopbackLiteral：utils.IsLocalURL 在 DNS 解析失败时
	// 保守返回 true，一次 DNS 抖动就会把公网组 URL 误判成本机并直接拒掉，
	// 而且每次展开还要同步做一次最长 5 秒的 DNS 查询。
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		if isLoopbackLiteral(u) {
			return "", fmt.Errorf("组 URL 不允许指向本机地址: %s（相对路径请写成 /group/<name>/all.yaml）", u)
		}
		return expandAbsoluteGroupURL(u)
	}

	// 相对路径：必须以 / 开头
	if !strings.HasPrefix(u, "/") {
		return "", fmt.Errorf("组 URL 既不是绝对地址也不是相对路径: %s", u)
	}

	base := strings.TrimRight(strings.TrimSpace(config.GlobalConfig.PublicURL), "/")
	// 显式配置了 public-url 却指向本机，仍视为误配并拒绝，
	// 避免把「想配公网域名却填了 127.0.0.1」的配置静默跑通。
	if base != "" && isLoopbackLiteral(base) {
		return "", fmt.Errorf("public-url 指向本机地址，无法用于组间引用: %s", base)
	}
	if base == "" {
		base = config.LocalBaseURL()
	}

	// 相对路径一定指向本程序自己，直接拼订阅 token（与绝对地址共用同一出口）。
	// 组间引用同样是「拉订阅」，用订阅凭据而非管理凭据：
	// token 会随产物外泄，它绝不能同时具备 /api 的写权限。
	return appendSubscriptionToken(base + u)
}

// expandAbsoluteGroupURL 处理绝对地址：本程序自己的订阅产物补 token，第三方源原样返回。
//
// 相对路径会补 ?token=，绝对地址原先直接 return，两条分支行为相反：
// 聚合组按文档写公网入口（https://<域名>/group/<组>/all.yaml）时请求不带凭据，
// 网关 fail-closed 判 401，整组 0 节点，且没有任何提示。
//
// 但也绝不能「凡绝对地址就拼 token」——那等于把订阅令牌发给第三方订阅源。
// 因此只对「路径就是本程序 /group/<组>/<产物>.yaml」且「主机与 public-url
// 或本机监听地址一致」的地址拼；同源判不出来时明确报错，而不是静默 401。
func expandAbsoluteGroupURL(u string) (string, error) {
	if !isGroupArtifactURL(u) {
		return u, nil
	}
	if !sameOriginAsSelf(u) {
		return "", fmt.Errorf(
			"组 URL 是本程序的订阅产物路径，但主机与该入口不同源，无法附加订阅凭据"+
				"（直接拉取会 401，整组 0 节点）：%s\n"+
				"请改写成相对路径 /group/<name>/all.yaml（推荐，自动带 token），"+
				"或把 public-url 配成本程序的实际入口域名（当前: %s）",
			u, configuredPublicURL())
	}
	return appendSubscriptionToken(u)
}

// groupArtifactPath 匹配本程序产出的订阅产物路径：/group/<组名>/<产物>.yaml。
var groupArtifactPath = regexp.MustCompile(`^/group/[A-Za-z0-9_-]+/(all|all-raw|mihomo|history)\.yaml$`)

func isGroupArtifactURL(raw string) bool {
	parsed, err := neturl.Parse(raw)
	if err != nil {
		return false
	}
	return groupArtifactPath.MatchString(parsed.Path)
}

// configuredPublicURL 仅用于错误文案：未配置时要说清楚「未配置」。
func configuredPublicURL() string {
	if config.GlobalConfig == nil {
		return "未配置"
	}
	if p := strings.TrimSpace(config.GlobalConfig.PublicURL); p != "" {
		return p
	}
	return "未配置"
}

// sameOriginAsSelf 判断绝对地址是否指向本程序自己的入口（主机 + 有效端口一致）。
// 只对同源地址附加订阅 token：第三方订阅源拿到 token 等于把凭据送出去。
func sameOriginAsSelf(raw string) bool {
	parsed, err := neturl.Parse(raw)
	if err != nil || parsed.Host == "" {
		return false
	}
	origins := []string{config.LocalBaseURL()}
	if config.GlobalConfig != nil {
		if p := strings.TrimSpace(config.GlobalConfig.PublicURL); p != "" {
			origins = append(origins, p)
		}
	}
	for _, o := range origins {
		op, err := neturl.Parse(o)
		if err != nil || op.Host == "" {
			continue
		}
		if strings.EqualFold(op.Hostname(), parsed.Hostname()) && effectivePort(op) == effectivePort(parsed) {
			return true
		}
	}
	return false
}

// effectivePort 取 URL 的有效端口，缺省按 scheme 归一（http 80 / https 443）。
func effectivePort(u *neturl.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}

// appendSubscriptionToken 把订阅 token 拼进查询串，保留 fragment。
//
// 同源/相对路径调用点无条件覆盖：带旧 token 时必须轮换到当前 SubscriptionToken()，
// 旧版「非空不覆盖」会让 token 永不更新、聚合引用长期 401。
// 必须走 url.Parse + RawQuery：直接字符串拼接时，若 URL 自带 #fragment
// （如 /group/free/all.yaml#free），token 会被拼到 # 之后，永不随请求发送。
func appendSubscriptionToken(full string) (string, error) {
	token := config.SubscriptionToken()
	if token == "" {
		return full, nil
	}
	parsed, err := neturl.Parse(full)
	if err != nil {
		return "", fmt.Errorf("组 URL 解析失败: %w", err)
	}
	q := parsed.Query()
	q.Set("token", token)
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

// stripQuery 去掉 URL 的查询参数（?token=xxx 等），用于落盘前脱敏。
// stripQuery 把订阅 URL 归一成「不含凭据」的形态，用于日志、统计键与 sub_url 落盘。
//
// 【2026-11-26 加固】原实现只截断 `?` 之后的内容，
// 对 `https://user:pass@host/sub` 这种 userinfo 形态完全无效 ——
// 账号密码会原样进入日志、SubStats 的键，以及 history.yaml 的 sub_url（会落盘）。
// 现在走 url.Parse + Redacted()，同时剥掉查询串与 userinfo，并保留 fragment
// （组间引用常用 `#tag` 标记来源，剥掉会让不同来源的统计键混在一起）。
//
// 【修复 2026-12-04】上一版注释说的「Redacted() 同时剥掉 userinfo」是错的。
// 实测 Go 1.27：
//
//	https://user:pass@host/sub  → https://user:xxxxx@host/sub   （只遮密码位）
//	https://secrettoken@host/sub → https://secrettoken@host/sub （原样返回！）
//
// 机场常用 `https://<token>@host/` 把凭据放在用户名位，那种形态下
// Redacted() 完全不遮，token 会顺着 sub_url 进 history.yaml。
// 因此这里显式把 User 置空，而不是依赖 Redacted()。
//
// 解析失败时退回原来的字符串截断，保证行为不至于更差。
func stripQuery(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil {
		if idx := strings.IndexByte(raw, '?'); idx >= 0 {
			return raw[:idx]
		}
		return raw
	}
	u.RawQuery = ""
	// 显式清空 userinfo，而不是依赖 Redacted()。
	// Redacted() 只遮 `user:pass` 的密码位，对 `https://<token>@host/`
	// 这种「凭据放在用户名位」的形态原样返回（详见上方实测注释）。
	u.User = nil
	return u.Redacted()
}

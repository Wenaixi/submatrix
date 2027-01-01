package proxies

import (
	"context"
	"fmt"
	"log/slog"
	neturl "net/url"
	"strings"
	"sync"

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
	// FailKind 只记错误类型（不记正文/凭据），FailedNodes 为分块坏节点数。
	FailKind    string `json:"failKind,omitempty"`
	FailedNodes int    `json:"failedNodes,omitempty"`
}

// failKindOf 把解析错误归为短类型词，供预检与统计留痕（不记正文）。
func failKindOf(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "未知格式"):
		return "未知格式"
	case strings.Contains(msg, "别名"):
		return "YAML别名"
	case strings.Contains(msg, "过大") || strings.Contains(msg, "超过"):
		return "体积超限"
	default:
		return "解析失败"
	}
}

// fetchProxyForGroup 按三态选拉取代理：显式才独占，继承则走默认策略链（空参）。
func fetchProxyForGroup(grp config.ResolvedGroupConfig) string {
	if grp.FetchProxyExplicit {
		return strings.TrimSpace(grp.FetchProxy)
	}
	return ""
}

// ProbeGroupSources 对一组的全部来源（远程 URLs + 本地内容）逐条试拉：
// 远程复用 FetchSubsDataWithProxy 策略链（SSRF/重定向/体积防护不变），
// 本地直接走 fetchGroupLocalContent。只读，不写统计、不写产物。
//
// 无上下文的便捷入口，行为与 ProbeGroupSourcesContext 完全一致。
func ProbeGroupSources(grp config.ResolvedGroupConfig) ([]ProbeResult, int) {
	return ProbeGroupSourcesContext(context.Background(), grp)
}

// ProbeGroupSourcesContext 同 ProbeGroupSources，但整轮拉取可被 ctx 取消：
// 客户端断开或请求超时后立即停止后续来源，不再空跑。
func ProbeGroupSourcesContext(ctx context.Context, grp config.ResolvedGroupConfig) ([]ProbeResult, int) {
	// 每条来源的 Nodes 是「源内清洗去重后」的可拉取节点数（页面文案「可拉取」）；
	// 跨源去重后的总数单独返回，与 FetchGroupProxies 的返回长度同口径。
	// 为什么不把跨源贡献塞进单条来源：整条都与其它来源重复时贡献为 0，
	// 会被误报成解析失败，而它其实拉取成功。
	probeKeys := make(map[string]struct{})
	// countUsable 返回源内可拉取数与清洗失败数：FailedNodes 因此同时覆盖
	// 解析失败与「解析出来但清洗不通过」两类，不再把畸形节点当纯成功。
	// 跨源总数改用指纹集合增量累计，不再保留全部原始节点到最后一并清洗去重。
	countUsable := func(nodes []map[string]any) (usable, invalid int) {
		cleaned, invalid := cleanNodes(nodes)
		deduped := dedupGroupNodes(cleaned)
		for _, n := range deduped {
			probeKeys[utils.GenerateProxyKey(n)] = struct{}{}
		}
		return len(deduped), invalid
	}

	var results []ProbeResult
	for _, rawURL := range grp.URLs {
		if ctx.Err() != nil {
			results = append(results, ProbeResult{Kind: "url", Ref: "已取消", Error: "已取消: " + ctx.Err().Error(), FailKind: "已取消"})
			break
		}
		u := strings.TrimSpace(rawURL)
		if u == "" || strings.HasPrefix(u, "#") {
			continue
		}
		fetchURL, err := expandGroupRelativeURL(u)
		if err != nil {
			results = append(results, ProbeResult{Kind: "url", Ref: canonicalSubStatKey(u), Error: redactErrURL(err).Error(), FailKind: failKindOf(err)})
			continue
		}
		data, err := fetchSubsDataWithProxy(ctx, fetchURL, fetchProxyForGroup(grp), grp.FetchProxyExplicit)
		if err != nil {
			results = append(results, ProbeResult{Kind: "url", Ref: canonicalSubStatKey(fetchURL), Error: redactErrURL(err).Error(), FailKind: failKindOf(err)})
			continue
		}
		nodes, failed, err := fetchGroupSubscriptionWithFail(data, fetchURL)
		usable, invalid := countUsable(nodes)
		if err != nil {
			// err!=nil 但已有可用节点：保留节点并汇总提示，不得整条丢弃。
			pr := ProbeResult{Kind: "url", Ref: canonicalSubStatKey(fetchURL), Nodes: usable, FailedNodes: failed + invalid, FailKind: failKindOf(err), Error: "解析失败: " + redactErrURL(err).Error()}
			if usable > 0 {
				pr.OK = true
				pr.FailKind = "部分节点失败"
				pr.Error = fmt.Sprintf("部分节点失败: %s（失败 %d，已取好节点 %d 个）", failKindOf(err), failed, usable)
			}
			results = append(results, pr)
			continue
		}
		// 统一口径（与本地一致）：有可拉取节点才 OK=true（totalNodes 单独按跨源去重计），
		// 但带 FailedNodes/FailKind/Error 提示，避免页面纯绿误导；全无效/空壳/空 body 均 OK=false。
		pr := ProbeResult{Kind: "url", Ref: canonicalSubStatKey(fetchURL), Nodes: usable, FailedNodes: failed + invalid}
		shell := EmptyShellMessage(usable, len(data), failed, invalid, nil)
		switch {
		case len(nodes) == 0 && len(strings.TrimSpace(string(data))) == 0:
			pr.FailKind = "空响应"
			pr.Error = "上游返回空内容"
		case shell != "":
			// 空壳判据统一由 EmptyShellMessage 给出，与正式拉取链同源。
			pr.FailKind = "解析失败"
			pr.Error = shell
		case failed > 0:
			pr.OK = true
			pr.FailKind = "部分节点失败"
			pr.Error = fmt.Sprintf("部分节点失败: %d 个节点无法解析（已取好节点 %d 个）", failed, usable)
		default:
			pr.OK = true
		}
		results = append(results, pr)
	}
	if strings.TrimSpace(grp.LocalContent) != "" {
		localKey := "local://" + grp.Name
		nodes, failed, segErrs, segOK, err := fetchGroupLocalContentFull(grp.LocalContent, localKey)
		usable, invalid := countUsable(nodes)
		if err != nil {
			// B 口径：部分分段失败但仍有好节点 → OK=true 带提示并保留 Nodes；
			// 全坏（0 节点）→ OK=false。fetchGroupLocalContentFull 部分失败返回 nodes+err。
			r := ProbeResult{Kind: "local", Ref: localKey, Nodes: usable, FailedNodes: failed + invalid}
			if usable > 0 {
				r.OK = true
				if len(segErrs) > 0 {
					r.FailKind = "部分分段失败"
					r.Error = fmt.Sprintf("部分分段失败: %d/%d 段（%s，已取好节点 %d 个）", len(segErrs), len(segErrs)+segOK, joinFailKinds(segErrs), usable)
					if r.FailedNodes == 0 {
						r.FailedNodes = len(segErrs)
					}
				} else {
					r.FailKind = failKindOf(err)
					r.Error = "解析失败: " + redactErrURL(err).Error()
				}
			} else {
				r.Error = "解析失败: " + redactErrURL(err).Error()
				r.FailKind = failKindOf(err)
				if len(segErrs) > 0 {
					r.FailKind = "部分分段失败"
				}
			}
			results = append(results, r)
		} else {
			// 与远程统一口径：有可拉取节点才 OK=true 带提示；全无效/全段失败/空壳才 OK=false。
			r := ProbeResult{Kind: "local", Ref: localKey, Nodes: usable, FailedNodes: failed + invalid}
			r.OK = usable > 0
			if usable == 0 && failed == 0 {
				// 本地空壳残余：空内容/无可识别节点且无失败计数时此前 OK=true，走空壳假成功。
				// 判据与文案统一走 EmptyShellMessage（与远程链、正式链同源）。
				r.FailKind = "空响应"
				r.Error = EmptyShellMessage(usable, len(grp.LocalContent), failed, invalid, nil)
			}
			if usable == 0 && failed > 0 {
				r.FailKind = "解析失败节点"
				r.Error = fmt.Sprintf("解析失败节点 %d，无可用节点", failed)
			}
			if len(segErrs) > 0 && usable > 0 {
				r.Error = fmt.Sprintf("部分分段失败: %d/%d 段（%s）", len(segErrs), len(segErrs)+segOK, joinFailKinds(segErrs))
				r.FailKind = "部分分段失败"
				if failed == 0 {
					r.FailedNodes = len(segErrs)
				}
			}
			// 本地整份短路残余：nodes>0、failed>0、err=nil 时此前纯绿无提示。
			if usable > 0 && failed > 0 && r.FailKind == "" {
				r.FailKind = "部分节点失败"
				r.Error = fmt.Sprintf("部分节点失败: %d 个节点无法解析（已取好节点 %d 个）", failed, usable)
			}
			results = append(results, r)
		}
	}
	return results, len(probeKeys)
}

// EmptyShellMessage 判定「空壳响应」并返回统一文案；非空壳返回空串。
//
// 空壳 = 拉取成功（HTTP 200）、内容非空、解析不报错，但一个可用节点都没拿到。
// 这是本仓最隐蔽的失败形态：四类失败计数（分块失败 / 清洗无效 / 解析错误 /
// 空 body）全部为零，于是任何「谁有计数就写谁」的拼接逻辑都得到空串，
// 来源在统计里显示「0 节点、无原因」，用户分不清是链接失效、代理不通还是空壳。
//
// 为什么必须收成一个 Module：正式拉取链（FetchGroupProxies）与预检链
// （ProbeGroupSourcesContext）各有一份失败分类。预检链识别了空壳，正式链没有，
// 同一份输入在「测试导入」里报空壳、在真实检测里静默——同一语义两份实现
// 必然会漂移（§63.2 复核已证实这条）。两个消费方都已存在，说明这个 seam 是真的。
//
// 参数口径：
//   - usableNodes：清洗后可用节点数（正式链传 valid，预检链传去重后 usable）。
//     两者估算方式略有差别，但「是否为 0」这个判据一致，这正是本函数只判零的原因。
//   - rawBodyLen：原始响应体字节数。0 表示彻底空 body，属另一个分支（解析会报错）。
//   - chunkFailed / invalid：分块失败与清洗无效计数，非零就说明失败已有痕迹。
//   - err：解析错误，非 nil 说明失败已有痕迹。
func EmptyShellMessage(usableNodes, rawBodyLen, chunkFailed, invalid int, err error) string {
	if usableNodes > 0 || chunkFailed > 0 || invalid > 0 || err != nil {
		return ""
	}
	// 彻底空 body 会在解析层报「未知格式」，不属于静默空壳；
	// 这里仍返回空串，让调用方走各自原有的空响应分支。
	if rawBodyLen == 0 {
		return ""
	}
	// 文案用中性的「来源」而不是「上游」：远程订阅与本地粘贴走同一个判据，
	// 两处若各写一句文案，改一处忘一处就会重演「同一语义两份实现」。
	return "解析失败: 来源返回无可识别节点（空壳响应）"
}

// subStatErrParts 把远程/本地三类计数拼成 ErrMsg 片段，互不掩盖：
// 分块/行级失败节点数、清洗无效节点数、解析错误汇总。哪类为零就不写哪类，
// 三类同现时全拼；err 优先带类型与脱敏正文（正文经 redactErrURL 处理，无凭据）。
func subStatErrParts(chunkFailed, invalid int, err error) []string {
	var parts []string
	if chunkFailed > 0 {
		parts = append(parts, fmt.Sprintf("失败节点 %d", chunkFailed))
	}
	if invalid > 0 {
		parts = append(parts, fmt.Sprintf("解析无效节点 %d", invalid))
	}
	if err != nil {
		parts = append(parts, fmt.Sprintf("%s: %s", failKindOf(err), redactErrURL(err).Error()))
	}
	return parts
}

// mergeSubStatErrMsg 合并同 URL 多组共用键的 ErrMsg：已有失败不得被后写成功清零掩盖。
// 按片段（；/; 分隔）做集合去重合并，保留双方全部不同片段；不能用子串包含判断，
// 否则「解析无效节点 1」会被「解析无效节点 12」误判为已覆盖而丢段。
// 新片段为空时保留旧 ErrMsg（成功不误清已有失败）。
func mergeSubStatErrMsg(old, next string) string {
	old = strings.TrimSpace(old)
	next = strings.TrimSpace(next)
	if next == "" {
		return old
	}
	if old == "" {
		return next
	}
	parts := make([]string, 0, 8)
	seen := make(map[string]bool, 8)
	add := func(s string) {
		for _, p := range strings.FieldsFunc(s, func(r rune) bool {
			return r == '；' || r == ';' || r == '\n'
		}) {
			p = strings.TrimSpace(p)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			parts = append(parts, p)
		}
	}
	add(next)
	add(old)
	if len(parts) == 0 {
		return old
	}
	return strings.Join(parts, "；")
}

// canonicalSubStatKey 把订阅地址归一成统计键：相对路径按实际拉取基准补全为绝对
// 地址后再脱敏，使同一来源以相对/绝对两种写法出现时落到 SubStats 同一行。
func canonicalSubStatKey(raw string) string {
	u := strings.TrimSpace(raw)
	if strings.HasPrefix(u, "/") {
		base := strings.TrimRight(strings.TrimSpace(publicURL()), "/")
		if base == "" {
			base = config.LocalBaseURL()
		}
		return stripQuery(base + u)
	}
	return stripQuery(u)
}

// CanonicalSourceKey 导出订阅源的归一净键（与节点落盘的 sub_url 同口径：
// 相对站内引用按全局入口展开，去掉查询串与 userinfo，绝不带凭据）。
// 供 app 层统计接口把配置里的 URL 与 nodes-view 节点来源对齐。
func CanonicalSourceKey(raw string) string {
	return canonicalSubStatKey(raw)
}

// subStatErrParts 之后的失败分支复用同一合并口径（失败留痕不被成功覆盖）。
func joinFailKinds(errs []error) string {
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		parts = append(parts, failKindOf(e))
	}
	return strings.Join(parts, "、")
}

// fetchGroupLocalContent 解析本地导入文本：先规范 CRLF→LF 并整份优先解析，
// 失败再按空行切段逐段走 fetchGroupSubscription 再合并。
// 任一段成功不再吞其余段错误：错误汇总成一条错误回显，全程无状态，不碰远程链路。
func fetchGroupLocalContent(content, subURL string) ([]map[string]any, error) {
	nodes, _, _, _, err := fetchGroupLocalContentFull(content, subURL)
	return nodes, err
}

// fetchGroupLocalContentFull 返回本地内容各分段的真实成功数 segOK，替代旧 countSegOK 的 0/1 粗估。
// 整份短路成功时计 1 段成功；分段路径逐段计数成功/失败。
func fetchGroupLocalContentFull(content, subURL string) (nodes []map[string]any, failed int, segErrs []error, segOK int, err error) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	// 整份优先：单段内容整份直接成功；多段混写时整份解析只认一种格式，
	// 会漏掉其余段，因此只有 preferWholeParse 判定「各段仍是同一格式或续行」
	// 时才整份短路，否则按空行切段逐段解析再合并。
	if preferWholeParse(normalized) {
		if whole, wfailed, ferr := fetchGroupSubscriptionWithFail([]byte(normalized), subURL); ferr == nil && len(whole) > 0 {
			return whole, wfailed, nil, 1, nil
		}
	}
	var all []map[string]any
	segments := 0
	for _, seg := range strings.Split(normalized, "\n\n") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		segments++
		segNodes, segFailed, serr := fetchGroupSubscriptionWithFail([]byte(seg), subURL)
		failed += segFailed
		if serr != nil {
			segErrs = append(segErrs, serr)
			continue
		}
		segOK++
		all = append(all, segNodes...)
	}
	if len(all) == 0 {
		if len(segErrs) > 0 {
			return nil, failed, segErrs, segOK, fmt.Errorf("本地内容全部分段失败（共 %d 段，失败 %d 段：%s）", segments, len(segErrs), joinFailKinds(segErrs))
		}
		return nil, failed, segErrs, segOK, fmt.Errorf("本地内容无可识别节点（共 %d 段）", segments)
	}
	if len(segErrs) > 0 {
		err = fmt.Errorf("本地内容部分分段失败（成功 %d 段，失败 %d 段：%s）", segments-len(segErrs), len(segErrs), joinFailKinds(segErrs))
		return all, failed, segErrs, segOK, err
	}
	return all, failed, segErrs, segOK, nil
}

// preferWholeParse 判断本地内容能否先尝试整份解析。
//
// 整份解析只认一种格式：多格式混写时其余段会被静默丢弃。因此只有当所有分段
// 看起来仍是同一种格式、或只是上一段的续行（YAML 列表项、缩进行）时才整份优先；
// 一旦出现另一种可识别格式（URI / YAML 键 / Base64），或出现既无格式签名
// 又不是续行的新段，就按空行切段逐段解析再合并。
func preferWholeParse(s string) bool {
	segs := strings.Split(s, "\n\n")
	first := ""
	for _, seg := range segs {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		first = segmentFormat(seg)
		break
	}
	if first == "" {
		// 首段无法识别：整份试一次，失败自然回落分段。
		return true
	}
	for _, seg := range segs {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		f := segmentFormat(seg)
		if f == first || (f == "" && isContinuationSegment(seg)) {
			continue
		}
		return false
	}
	return true
}

// segmentFormat 返回段首有效行呈现的格式签名：uri / yaml / base64；无法识别返回空串。
func segmentFormat(seg string) string {
	for raw := range strings.SplitSeq(seg, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch {
		case uriSchemeLine(line):
			return "uri"
		case yamlKeyLine(line):
			return "yaml"
		case base64Line(line):
			return "base64"
		}
		return ""
	}
	return ""
}

// isContinuationSegment 判断无格式签名的段是否像上一段的续行：
// YAML 的列表项（"- "）或缩进内容都属同一份文档，不是新格式。
func isContinuationSegment(seg string) bool {
	for raw := range strings.SplitSeq(seg, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") ||
			strings.HasPrefix(line, "- ") || line == "-"
	}
	return true
}

// uriSchemeLine 判断是否是订阅 URI 行（scheme://...）。
func uriSchemeLine(line string) bool {
	idx := strings.Index(line, "://")
	if idx <= 0 {
		return false
	}
	for _, r := range line[:idx] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

// yamlKeyLine 判断是否是 YAML 键行（key: 或 key: 值），排除 scheme:// 的冒号。
func yamlKeyLine(line string) bool {
	idx := strings.IndexByte(line, ':')
	if idx <= 0 {
		return false
	}
	if idx+1 < len(line) && line[idx+1] != ' ' && line[idx+1] != '\t' {
		return false
	}
	for _, r := range line[:idx] {
		if !(r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// base64Line 判断是否是 Base64 段（足够长的纯 Base64 字符行）。
func base64Line(line string) bool {
	s := strings.TrimRight(line, "=")
	if len(s) < 16 || len(line)-len(s) > 2 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '+' || r == '/') {
			return false
		}
	}
	return true
}

// fetchGroupSubscription 解析组订阅：优先走流式解析（避免完整 AST 峰值内存放大，
// 修掉 50MB 订阅 → 4.5GB 内存的 DoS）；流式未识别格式时回退到整体解析，行为与改动前一致。
func fetchGroupSubscription(data []byte, subURL string) ([]map[string]any, error) {
	nodes, _, err := fetchGroupSubscriptionWithFail(data, subURL)
	return nodes, err
}

func fetchGroupSubscriptionWithFail(data []byte, subURL string) ([]map[string]any, int, error) {
	// P1/P2：每次调用各建一个计数器，流式与兜底互不串扰；胜出路那份替换、另一份作废，
	// 绝不把流式已计数的坏项在兜底里再数一遍（端到端 3 全坏时 failed 必为 3，不是 6）。
	streamFC := parse.NewFailCounter()
	fallbackFC := parse.NewFailCounter()
	var nodes []map[string]any
	stats, serr := parse.ParseSubscriptionDataStreamWithCounter(data, subURL, func(node map[string]any) bool {
		if node != nil {
			nodes = append(nodes, node)
		}
		return true
	}, streamFC)
	chunkFailed := 0
	if stats != nil {
		chunkFailed = stats["ChunkFailed"]
	}
	streamFailed := chunkFailed + streamFC.Load()
	if serr == nil && stats != nil && len(nodes) > 0 {
		// 流式胜出：只认流式计数（chunkFail 与行级失败，行级已含在 streamFC）。
		return nodes, streamFailed, nil
	}
	// 兜底胜出（含流式部分节点被兜底完整重解析的情形）：计数以兜底那份替换，
	// 只认兜底计数；流式 ChunkFailed 不再残留叠加。
	out, fallbackFailed, perr := parse.ParseSubscriptionDataWithCounter(data, subURL, fallbackFC)
	// 计数口径须与 kept 来源一致：
	//   - 兜底产出或兜底报错但空节点（保留来源为兜底路）→ fallbackFailed；
	//   - 兜底成功但 0 节点、回落流式已 yield 节点 → streamFailed。
	// 兜底胜出时流式 ChunkFailed 作废，避免同一批坏项双计。
	if perr != nil {
		if len(out) > 0 {
			return out, fallbackFailed, perr
		}
		// 兜底也空节点（保留来源为兜底路）：计数同源用兜底那份，
		// 不再把流式已作废的 ChunkFailed/行级计数混进来。
		return nodes, fallbackFailed, perr
	}
	if len(out) == 0 {
		// 兜底成功但 0 节点：回落流式已 yield 节点时计数认流式路；流式也无节点时认兜底路计数。
		if len(nodes) > 0 {
			return nodes, streamFailed, nil
		}
		return nodes, fallbackFailed, nil
	}
	return out, fallbackFailed, nil
}

// inboundNodeType 返回上游节点的小写协议名；ok=false 表示必然无效
// （nil、缺 type、type=invalid）。其余字段归一与校验由 parse.NormalizeNode 负责。
// 预检与正式拉取共用这一判据，避免两边对「什么算一个节点」各有一套口径。
func inboundNodeType(node map[string]any) (string, bool) {
	if node == nil {
		return "", false
	}
	typ := strings.ToLower(fmt.Sprintf("%v", node["type"]))
	if typ == "" || typ == "invalid" {
		return "", false
	}
	return typ, true
}

// dedupGroupNodes 组内跨源去重（凭证指纹，同 IP 不同账号保留），
// 并清理去重缓存字段，避免污染输出。
func dedupGroupNodes(nodes []map[string]any) []map[string]any {
	deduped := utils.DeduplicateNodes(nodes)
	for _, n := range deduped {
		utils.DeleteNodeKey(n)
	}
	return deduped
}

// cleanNodes 按正式拉取同一判据清洗节点，并回报被丢弃的畸形/无效条数。
// invalid 是「解析成功但清洗失败」的数量（nil、缺 type、type=invalid、
// NormalizeNode 校验失败），与 FetchGroupProxies 累计进 ErrMsg 的 invalid 同口径。
func cleanNodes(nodes []map[string]any) (cleaned []map[string]any, invalid int) {
	cleaned = make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		if _, ok := inboundNodeType(node); !ok {
			invalid++
			continue
		}
		if !parse.NormalizeNode(node) {
			invalid++
			continue
		}
		cleaned = append(cleaned, node)
	}
	return cleaned, invalid
}

// cleanAndDedupNodes 是预检复用的纯函数：按正式拉取同一判据清洗后跨源去重。
//
// 正式路径因为要顺带累计 SubStats、打 skipped 标记而保留逐节点循环，
// 但「协议有效性 + NormalizeNode」与最终去重都调用同一组助手，
// 预检 total 因此与 FetchGroupProxies 返回的节点数同口径。
func cleanAndDedupNodes(nodes []map[string]any) []map[string]any {
	cleaned, _ := cleanNodes(nodes)
	return dedupGroupNodes(cleaned)
}

// groupFetchConcurrency 是组订阅逐 URL 拉取的并发上限。
const groupFetchConcurrency = 4

// groupURLPrefetch 是单条 URL 的预取结果，每条只写自己的槽位，由合并阶段按序读取。
type groupURLPrefetch struct {
	fetchURL  string
	expandErr error
	data      []byte
	err       error
}

// fetchGroupSubURL 是单条组订阅的拉取出口，抽成包级变量供测试注入可控延迟与错误；
// 生产路径恒为 fetchSubsDataWithProxy（带三态显式标记）。
var fetchGroupSubURL = func(rawURL, proxyURL string, proxyExplicit bool) ([]byte, error) {
	return fetchSubsDataWithProxy(context.Background(), rawURL, proxyURL, proxyExplicit)
}

// nodeTypeAllowed 判断协议是否在全局 node-type 白名单内。
// 白名单为空 = 不限制；大小写与空白不敏感，与 inboundNodeType 返回的小写协议名对齐。
func nodeTypeAllowed(typ string) bool {
	cur := config.Current()
	if cur == nil || len(cur.NodeType) == 0 {
		return true
	}
	for _, want := range cur.NodeType {
		if strings.EqualFold(strings.TrimSpace(want), typ) {
			return true
		}
	}
	return false
}

// markProtocolSkip 按组级 filter-protocols 与全局 node-type 白名单打跳过标记。
// 命中只标记不丢弃：节点仍落盘 all-raw.yaml，取消过滤即可恢复。
func markProtocolSkip(node map[string]any, typ string, grp config.ResolvedGroupConfig) {
	reason := ""
	switch {
	case grp.MatchesProtocol(typ):
		reason = "协议 " + typ + " 在过滤列表内"
	case !nodeTypeAllowed(typ):
		reason = "协议 " + typ + " 不在 node-type 白名单内"
	default:
		return
	}
	node["skipped"] = true
	node["_state"] = "skipped"
	node["_state_reason"] = reason
	node[utils.NodeStateReasonCodeKey] = utils.NodeSkipReasonProtocolFilter
}

// SourceOutcome 是本次组拉取中单个来源的公开净键与已脱敏错误汇总。
type SourceOutcome struct {
	Source string
	Error  string
}

// GroupFetchResult 是单次 FetchGroupProxies 调用的组内结果，不跨调用共享。
type GroupFetchResult struct {
	Nodes    []map[string]any
	RawCount int
	Sources  []SourceOutcome
}

// FetchGroupProxies 按单个组的配置拉取其全部 URL，合并去重后返回节点列表。
//
//   - 只拉取本组的 URLs（不涉及 sub-urls-remote / last-result / history）
//   - 按组协议过滤（grp.MatchesProtocol）在此处完成
//   - 每个 URL 独立拉取，失败只记 Warn 不中断
//   - 组内跨 URL 用凭证指纹去重（同 IP 不同账号保留）
//
// 返回节点列表、原始节点计数（去重前）与本次拉取的组内来源结果。
func FetchGroupProxies(grp config.ResolvedGroupConfig) (GroupFetchResult, error) {
	if len(grp.URLs) == 0 && strings.TrimSpace(grp.LocalContent) == "" {
		return GroupFetchResult{}, fmt.Errorf("组 %s 没有配置任何订阅来源（URL 与本地内容皆为空）", grp.Name)
	}

	var all []map[string]any
	rawCount := 0
	var lastErr error

	// 本次调用的来源结果按净键首次出现顺序合并；与全局 SubStats 分开维护，
	// 不读取其中可能残留的上一组或上一轮错误。
	var sourceOrder []string
	sourceByKey := make(map[string]*SourceOutcome)
	recordSource := func(statKey, errMsg string) {
		if statKey == "" {
			return
		}
		out, ok := sourceByKey[statKey]
		if !ok {
			out = &SourceOutcome{Source: statKey}
			sourceByKey[statKey] = out
			sourceOrder = append(sourceOrder, statKey)
		}
		if msg := strings.TrimSpace(errMsg); msg != "" {
			out.Error = mergeSubStatErrMsg(out.Error, msg)
		}
	}
	sourceOutcomes := func() []SourceOutcome {
		out := make([]SourceOutcome, 0, len(sourceOrder))
		for _, key := range sourceOrder {
			out = append(out, *sourceByKey[key])
		}
		return out
	}

	// 待拉取的 URL：去空白行与注释行，与串行版的过滤口径一致。
	items := make([]string, 0, len(grp.URLs))
	for _, rawURL := range grp.URLs {
		u := strings.TrimSpace(rawURL)
		if u == "" || strings.HasPrefix(u, "#") {
			continue
		}
		items = append(items, u)
	}

	// 并发预取：每个 URL 一个槽位，结果只写自己的槽位，合并阶段再按输入顺序消费，
	// 因此节点顺序、统计与日志顺序都与串行版完全一致。
	//
	// window 是并发窗口，且在「合并之后」才释放（见 advance）：已拉完但还没合并的
	// 结果最多 groupFetchConcurrency 份，内存峰值 = 窗口份数 × 单份上限
	// （单份仍受 currentMaxSubscriptionBytes 限制），不随 URL 总数增长。
	//
	// 取消语义：本函数没有 ctx 参数（改签名会越界到 check.go 调用点），
	// 每条拉取自身受 SubUrlsTimeout 约束；合并阶段总是等齐所有槽位并 wg.Wait，
	// 因此不会遗留 goroutine。
	prefetched := make([]groupURLPrefetch, len(items))
	slots := make([]chan struct{}, len(items))
	for i := range slots {
		slots[i] = make(chan struct{})
	}
	window := make(chan struct{}, groupFetchConcurrency)
	var wg sync.WaitGroup
	next := 0
	launch := func() {
		window <- struct{}{}
		i := next
		next++
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := groupURLPrefetch{}
			fetchURL, err := expandGroupRelativeURL(items[i])
			if err != nil {
				p.expandErr = err
			} else {
				p.fetchURL = fetchURL
				p.data, p.err = fetchGroupSubURL(fetchURL, fetchProxyForGroup(grp), grp.FetchProxyExplicit)
			}
			prefetched[i] = p
			close(slots[i])
		}()
	}
	for next < len(items) && next < groupFetchConcurrency {
		launch()
	}

	// advance 是循环后置语句：每条合并完成后释放窗口并补位下一条。
	// 后置语句在 continue 分支同样执行，因此任何分支都不会漏释放（漏了就会死锁）。
	advance := func(i int) int {
		prefetched[i] = groupURLPrefetch{} // 释放已合并的原始响应体
		<-window
		if next < len(items) {
			launch()
		}
		return i + 1
	}

	for i := 0; i < len(items); i = advance(i) {
		<-slots[i]
		u := items[i]

		fetchURL, err := prefetched[i].fetchURL, prefetched[i].expandErr
		if err != nil {
			// 存入即脱敏：lastErr 最终经 :276 redactErrURL 返回给 check.Wrap 日志，
			// 但存入时已脱敏可防任何未来上层直接打原始 url.Error（Unwrap 链保留）。
			slog.Warn("组 URL 展开失败，跳过", "组", grp.Name, "url", stripQuery(u), "err", redactErrURL(err))
			lastErr = redactErrURL(err)
			// 与拉取/解析失败分支对称留痕：否则展开失败的源在报告里整条消失。
			statKey := canonicalSubStatKey(u)
			errMsg := fmt.Sprintf("%s: %s", failKindOf(err), redactErrURL(err).Error())
			recordSource(statKey, errMsg)
			SubStatsMutex.Lock()
			st := SubStats[statKey]
			st.ErrMsg = mergeSubStatErrMsg(st.ErrMsg, errMsg)
			SubStats[statKey] = st
			SubStatsMutex.Unlock()
			continue
		}

		data, err := prefetched[i].data, prefetched[i].err
		if err != nil {
			// 日志必须用 stripQuery：fetchURL 展开时已拼入全局 APIKey（?token=xxx），
			// 直接打印会把密钥明文写进日志文件。
			slog.Warn("组订阅拉取失败，跳过", "组", grp.Name, "url", stripQuery(fetchURL), "err", redactErrURL(err))
			lastErr = redactErrURL(err)
			// 拉取失败也要在统计里留痕，否则报告里该订阅源会整条消失
			statKey := canonicalSubStatKey(fetchURL)
			errMsg := fmt.Sprintf("%s: %s", failKindOf(err), redactErrURL(err).Error())
			recordSource(statKey, errMsg)
			SubStatsMutex.Lock()
			st := SubStats[statKey]
			st.ErrMsg = mergeSubStatErrMsg(st.ErrMsg, errMsg)
			SubStats[statKey] = st
			SubStatsMutex.Unlock()
			continue
		}

		nodes, chunkFailed, err := fetchGroupSubscriptionWithFail(data, fetchURL)
		if err != nil && len(nodes) == 0 {
			slog.Warn("组订阅解析失败，跳过", "组", grp.Name, "url", stripQuery(fetchURL), "err", redactErrURL(err), "类型", failKindOf(err), "失败节点", chunkFailed)
			lastErr = redactErrURL(err)
			statKey := canonicalSubStatKey(fetchURL)
			errMsg := fmt.Sprintf("%s（失败节点 %d）: %s", failKindOf(err), chunkFailed, redactErrURL(err).Error())
			recordSource(statKey, errMsg)
			SubStatsMutex.Lock()
			st := SubStats[statKey]
			st.ErrMsg = mergeSubStatErrMsg(st.ErrMsg, errMsg)
			SubStats[statKey] = st
			SubStatsMutex.Unlock()
			continue
		}
		if err != nil {
			// err!=nil 但已有部分节点：保留节点，错误汇总进后续 ErrMsg，不整条丢弃。
			slog.Warn("组订阅部分节点解析失败，保留已取节点", "组", grp.Name, "url", stripQuery(fetchURL), "err", redactErrURL(err), "类型", failKindOf(err), "失败节点", chunkFailed, "保留节点", len(nodes))
		}
		if chunkFailed > 0 {
			slog.Warn("组订阅部分分块解析失败", "组", grp.Name, "url", stripQuery(fetchURL), "分块失败节点", chunkFailed)
		}

		// 单 URL 内清洗：字段归一化、有效性校验
		valid := 0
		invalid := 0
		rawBefore := rawCount
		// fetchURL 在本轮循环内不变，脱敏只算一次（stripQuery 走 url.Parse，逐节点算纯属浪费）。
		subURL := stripQuery(fetchURL)
		for _, node := range nodes {
			rawCount++
			typ, ok := inboundNodeType(node)
			if !ok {
				invalid++
				continue
			}
			// 组协议过滤：命中的节点不丢弃，打 skipped 标记保留（不检测但落盘）。
			// _state 是给前端看的统一状态字段：alive / skipped(协议禁用) / slow(速度禁用)。
			// 死节点不进任何产物，因此没有 dead 状态。
			// R8 check NEW-1：拉取总入口先无条件删除上游可能伪造的状态键，
			// 再按本组协议过滤重写本程序口径（与 check 层 sanitizeInboundState 总闸一致）。
			delete(node, "_state")
			delete(node, "_state_reason")
			delete(node, utils.NodeStateReasonCodeKey)
			delete(node, "skipped")
			markProtocolSkip(node, typ, grp)
			// 字段语义修正；返回 false 表示该节点无效
			if !parse.NormalizeNode(node) {
				invalid++
				continue
			}
			// 打上归属标记，供下游统计与报告使用
			// 注意：sub_url 存不含 token 的净地址，避免令牌泄漏到落盘产物
			node["sub_url"] = subURL
			all = append(all, node)
			valid++
		}
		_ = rawBefore
		// 统计订阅源：Total 供质检报告算存活率，Size 供报告展示体积。
		// 按组拉取不写这里的话报告里会出现 Success>Total 的错乱
		// （Success 由 GenerateAnalysisReport 另路累加，Total 缺失就只剩除零保护后的 1）。
		//
		// 用「取较大值」而不是累加：同一订阅链接可能被多个组引用（如 free-a 与 free-b
		// 共用 5 个源），累加会让 Total 与 Success 都按组重复计数。取最大值保证
		// Total 始终代表「该订阅源自身有多少节点」，与 Success 的口径一致。
		// 分块失败节点只记计数进 ErrMsg，不记正文/凭据。
		statKey := canonicalSubStatKey(fetchURL)
		SubStatsMutex.Lock()
		st := SubStats[statKey]
		if valid > st.Total {
			st.Total = valid
		}
		if len(data) > st.Size {
			st.Size = len(data)
		}
		rawThis := rawCount - rawBefore
		_ = rawThis
		// 三类计数拼接不互掩：chunkFailed（分块/行级）+ invalid（清洗无效）+ err 汇总同现。
		parts := subStatErrParts(chunkFailed, invalid, err)
		if len(parts) == 0 {
			// 三类全零但一个可用节点都没有 = 空壳响应。此前这里直接落空串，
			// 来源在 /api/groups/stats 里显示「0 节点、无原因」，用户无从判断
			// 是链接失效、代理不通还是空壳。判据与预检链同源（EmptyShellMessage）。
			if msg := EmptyShellMessage(valid, len(data), chunkFailed, invalid, err); msg != "" {
				parts = append(parts, msg)
			}
		}
		recordSource(statKey, strings.Join(parts, "；"))
		if len(parts) > 0 {
			st.ErrMsg = mergeSubStatErrMsg(st.ErrMsg, strings.Join(parts, "；"))
		} else {
			st.ErrMsg = mergeSubStatErrMsg(st.ErrMsg, "")
		}
		SubStats[statKey] = st
		SubStatsMutex.Unlock()

		slog.Info("组订阅已拉取", "组", grp.Name, "url", stripQuery(fetchURL), "节点数", valid)
	}
	wg.Wait()

	// 本地内容一路：与远程结果走同一清洗/统计/去重口径。本地来源键用
	// local://<组名>，与任何远程 URL 不碰撞，报告里也能独立成行。
	// 本地分段失败同样留痕：部分成功时节点仍并入，错误汇总写进 ErrMsg（只记类型与计数）。
	if strings.TrimSpace(grp.LocalContent) != "" {
		localKey := "local://" + grp.Name
		localNodes, localFailed, segErrs, _, perr := fetchGroupLocalContentFull(grp.LocalContent, localKey)
		if perr != nil && len(localNodes) == 0 {
			slog.Warn("组本地内容解析失败，跳过", "组", grp.Name, "err", redactErrURL(perr), "类型", failKindOf(perr), "分块失败节点", localFailed)
			lastErr = redactErrURL(perr)
			errMsg := fmt.Sprintf("%s（失败节点 %d）: %s", failKindOf(perr), localFailed, redactErrURL(perr).Error())
			recordSource(localKey, errMsg)
			SubStatsMutex.Lock()
			st := SubStats[localKey]
			st.ErrMsg = mergeSubStatErrMsg(st.ErrMsg, errMsg)
			SubStats[localKey] = st
			SubStatsMutex.Unlock()
		} else {
			if perr != nil {
				slog.Warn("组本地内容部分分段失败", "组", grp.Name, "err", redactErrURL(perr), "失败段数", len(segErrs), "分块失败节点", localFailed)
			}
			valid := 0
			invalid := 0
			rawBefore := rawCount
			for _, node := range localNodes {
				rawCount++
				typ, ok := inboundNodeType(node)
				if !ok {
					invalid++
					continue
				}
				// R8 check NEW-1：本地路与远程路同口径，先无条件删除上游伪造状态键。
				delete(node, "_state")
				delete(node, "_state_reason")
				delete(node, utils.NodeStateReasonCodeKey)
				delete(node, "skipped")
				markProtocolSkip(node, typ, grp)
				if !parse.NormalizeNode(node) {
					invalid++
					continue
				}
				node["sub_url"] = localKey
				all = append(all, node)
				valid++
			}
			_ = rawBefore
			SubStatsMutex.Lock()
			st := SubStats[localKey]
			if valid > st.Total {
				st.Total = valid
			}
			if len(grp.LocalContent) > st.Size {
				st.Size = len(grp.LocalContent)
			}
			rawThis := rawCount - rawBefore
			_ = rawThis
			parts := subStatErrParts(localFailed, invalid, perr)
			if len(parts) == 0 {
				// 与远程路同口径：本地内容解析成功但一个可用节点都没拿到，
				// 属空壳（粘贴了错格式的文本、或只有注释行），必须留痕。
				if msg := EmptyShellMessage(valid, len(grp.LocalContent), localFailed, invalid, perr); msg != "" {
					parts = append(parts, msg)
				}
			}
			recordSource(localKey, strings.Join(parts, "；"))
			if len(parts) > 0 {
				st.ErrMsg = mergeSubStatErrMsg(st.ErrMsg, strings.Join(parts, "；"))
			} else {
				st.ErrMsg = mergeSubStatErrMsg(st.ErrMsg, "")
			}
			SubStats[localKey] = st
			SubStatsMutex.Unlock()
			slog.Info("组本地内容已解析", "组", grp.Name, "节点数", valid)
		}
	}

	if len(all) == 0 {
		out := GroupFetchResult{RawCount: rawCount, Sources: sourceOutcomes()}
		if lastErr != nil {
			return out, fmt.Errorf("组 %s 全部 URL 拉取失败: %w", grp.Name, redactErrURL(lastErr))
		}
		return out, fmt.Errorf("组 %s 未获取到任何节点", grp.Name)
	}

	// 组内跨 URL 去重：凭证指纹（同 IP 不同账号保留），保留先出现的 URL 版本。
	// 与预检共用 dedupGroupNodes，保证两边长度口径一致。
	deduped := dedupGroupNodes(all)
	// 同名节点追加序号，避免客户端冲突
	utils.RenameDuplicateNodes(deduped)

	slog.Info("组节点合并完成", "组", grp.Name,
		"原始", rawCount, "合并去重后", len(deduped))

	return GroupFetchResult{Nodes: deduped, RawCount: rawCount, Sources: sourceOutcomes()}, nil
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
	// 执行层同口径校验：相对路径必须是本程序产物形态 /group/<组>/(all|all-raw|mihomo).yaml，
	// 否则（任意相对路径、../ 穿越等）直接拒绝，不拼 token、不_expand 成可拉取地址。
	// 与保存层 ValidateSubURL 共用同一正则口径（config.groupArtifactRelConfig，
	// 这里通过 config.ValidateSubURL 复用，避免两份各自漂移）。
	if err := config.ValidateSubURL(u); err != nil {
		return "", fmt.Errorf("组内相对引用不合法: %w", err)
	}

	base, external := config.ExternalBaseURL()
	if !external {
		// 显式回环等同未配置：仍回退本机自拉，只提示这是误配。
		// 不能让「写了 127.0.0.1」比「什么都不写」更糟（此前这里直接报错）。
		if raw := strings.TrimSpace(publicURL()); raw != "" {
			slog.Warn("public-url 指向本机地址，按未配置处理，组间引用回退本机自拉",
				"public-url", raw, "回退", config.LocalBaseURL())
		}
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
// PROXY-4：判定收敛到 config.GroupArtifactRelPath 一处，history 不算产物路径
// （相对与绝对同源形态一致拒绝，见 config 注释），不再自带一份含 history 的正则。
var groupArtifactPath = config.GroupArtifactRelPath

func isGroupArtifactURL(raw string) bool {
	parsed, err := neturl.Parse(raw)
	if err != nil {
		return false
	}
	return groupArtifactPath.MatchString(parsed.Path)
}

// publicURL 是全局配置.PublicURL 的 nil 安全 getter（与同文件既有守卫同口径）。
func publicURL() string {
	if config.Current() == nil {
		return ""
	}
	return config.Current().PublicURL
}

// configuredPublicURL 仅用于错误文案：未配置时要说清楚「未配置」。
func configuredPublicURL() string {
	if config.Current() == nil {
		return "未配置"
	}
	if p := strings.TrimSpace(config.Current().PublicURL); p != "" {
		return p
	}
	return "未配置"
}

// sameOriginAsSelf 判断绝对地址是否指向本程序自己的入口（scheme + 主机 + 有效端口一致）。
// 只对同源地址附加订阅 token：第三方订阅源拿到 token 等于把凭据送出去。
//
// scheme 必须比：只比 effectivePort 会把 http://host 与 https://host
// 在端口都归一成数值时误判同源（http 显式 :443 的 effectivePort 也是 "443"），
// 于是 http 形态的地址会被当成 https 入口拼上 token。scheme 大小写不敏感。
func sameOriginAsSelf(raw string) bool {
	parsed, err := neturl.Parse(raw)
	if err != nil || parsed.Host == "" {
		return false
	}
	origins := []string{config.LocalBaseURL()}
	if config.Current() != nil {
		if p := strings.TrimSpace(config.Current().PublicURL); p != "" {
			origins = append(origins, p)
		}
	}
	for _, o := range origins {
		op, err := neturl.Parse(o)
		if err != nil || op.Host == "" {
			continue
		}
		if strings.EqualFold(op.Scheme, parsed.Scheme) &&
			strings.EqualFold(op.Hostname(), parsed.Hostname()) &&
			effectivePort(op) == effectivePort(parsed) {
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
		return "", fmt.Errorf("订阅凭据未配置（凭据未配置）: 无法为组间引用附加订阅 token，请先配置 subscription-key")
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
// 解析失败时退回字符串截断；串含 `@` 时绝不原样返回（PROXY-8）：
// userinfo 形态的凭据（<token>@host）会在此原样漏进日志/落盘，
// 退回 scheme://host 抽取，无 scheme 则用固定占位 `invalid-url`，与成功路径 u.User=nil 对齐。
func stripQuery(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil {
		if idx := strings.IndexByte(raw, '?'); idx >= 0 {
			head := raw[:idx]
			if strings.Contains(head, "@") {
				return stripFailedURLHost(head)
			}
			return head
		}
		if strings.Contains(raw, "@") {
			return stripFailedURLHost(raw)
		}
		return raw
	}
	// 先记住改造前的形态：下面的「无内容可脱敏就原样返回」要靠它判断，
	// 清空之后再读 RawQuery 恒为空，判断会失效（会漏掉该脱敏的 query）。
	hadQuery := u.RawQuery != ""
	hadUser := u.User != nil
	u.RawQuery = ""
	// 显式清空 userinfo，而不是依赖 Redacted()。
	// Redacted() 只遮 `user:pass` 的密码位，对 `https://<token>@host/`
	// 这种「凭据放在用户名位」的形态原样返回（详见上方实测注释）。
	u.User = nil
	// 没有可脱敏内容时返回原串，不经过 u.Redacted() 重建。
	//
	// 原因（端到端实测暴露）：urlInErrText 的 `[^\s"'<>]+` 会把紧跟在 URL
	// 后面的中文一起吞进来（错误文案形如
	// `http://127.0.0.1:1/never.yaml（相对路径请写成 ...）`，两者之间只有空格）。
	// 重建 URL 时 Go 会对非 ASCII 的 path 做百分号编码，用户看到的是
	// `never.yaml%EF%BC%88%E7%9B%B8%E5%AF%B9...` 这种乱码，读不懂错在哪。
	// 「没有 query 也没有 userinfo」意味着没什么要脱敏的，原样返回即可，
	// 既保住可读性，也不会漏掉需要隐藏的部分。
	if !hadQuery && !hadUser {
		return raw
	}
	return u.Redacted()
}

// stripFailedURLHost 从解析失败且含 `@` 的串里抽取 scheme://host 形态（PROXY-8），
// userinfo 凭据部分整体丢弃；无 scheme 时返回固定占位。
func stripFailedURLHost(s string) string {
	i := strings.Index(s, "://")
	if i < 0 {
		return "invalid-url"
	}
	scheme := s[:i]
	rest := s[i+3:]
	// stripFailedURLHost 只应被含 @ 的串调用；无 scheme 无法定位凭据边界，直接占位。
	at := strings.Index(rest, "@")
	if at < 0 {
		return "invalid-url"
	}
	hostport := rest[at+1:]
	if j := strings.IndexAny(hostport, "/?#"); j >= 0 {
		hostport = hostport[:j]
	}
	if hostport == "" {
		return "invalid-url"
	}
	return scheme + "://" + hostport
}

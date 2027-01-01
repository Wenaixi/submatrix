package check

import (
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/goccy/go-yaml"
)

// loadGroupHistory 读取某组上一轮的历史节点池（groups/<组名>/history.yaml）。
//
// 历史池里是「测过、有健康分但没出线」的节点。把它们并入下一轮检测重新评估，
// 是因为上一轮可能只是网络抖动、或速度略低于当时的门槛。不并入的话，
// 每轮检测都从订阅源重新开始，跨轮次的评分积累就白费了——
// 这正是组配置里 use-history-result 这个开关存在的意义。
//
// 放在 check 包而不是 save 包：save 导入 check（SaveGroup 吃 []check.Result），
// 反向导入会形成循环。这里只借用 save/method 定位产物目录，它不依赖 check。
func loadGroupHistory(groupName string) []map[string]any {
	if groupName == "" {
		return nil
	}
	saver, err := method.NewLocalSaver()
	if err != nil {
		slog.Debug("历史节点池：无法定位产物目录，跳过并入", "组", groupName, "err", err)
		return nil
	}

	path := filepath.Join(saver.OutputPath, "groups", groupName, "history.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		// 首次检测、上一轮零可用时都没有该文件，属正常情况
		return nil
	}

	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		slog.Warn("历史节点池解析失败，本轮跳过并入", "组", groupName, "err", err)
		return nil
	}

	out := make([]map[string]any, 0, len(doc.Proxies))
	for _, p := range doc.Proxies {
		if p == nil {
			continue
		}
		// 这些字段记录的是「上一轮为什么没出线」。原样带进新一轮会被
		// distributeJobs 当成「协议被过滤」直接放行（skipped 直通），
		// 等于把「上轮失败」伪造成「本轮通过」。
		delete(p, "_state")
		delete(p, "_state_reason")
		delete(p, utils.NodeStateReasonCodeKey)
		delete(p, "skipped")
		// history_score 刻意保留：scoreAndRecycle 靠它给节点续命。
		// 名字必须还原成机场原名再参与新一轮：history.yaml 里存的是上一轮的
		// **成品名**（形如 🇭🇰香港HK²_1|免费A），若原样当原始名喂给命名链，
		// 新一轮会把国家/角标/后缀再拼一遍，得到
		// 🇭🇰香港HK²_1|免费A|HK²|免费A 这种滚雪球名字。
		// raw_name 是机场原始名，落盘时保留着，用它覆盖最准确。
		if raw, ok := p["raw_name"].(string); ok && raw != "" {
			p["name"] = raw
		}
		// history_score 归一成 int：goccy 把 YAML 整数解成 uint64。
		// 口径统一在 utils.NormalizeHistoryScore；认不出按 0（与排序一致），
		// 缺失则不写键，保留「从未有分数」与「真实 0 分」的区别。
		normalizeLoadedHistoryScore(p)
		if name, _ := p["name"].(string); name == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}

// historyScoreValue 是 check 包读取 history_score 的唯一入口。
// ok=false 表示没有可信分数，调用方按缺失处理，不能当成真实的 0 分。
func historyScoreValue(p map[string]any) (int, bool) {
	return utils.NormalizeHistoryScore(p["history_score"])
}

// historyScoreOrZero 是「无分数等价于 0」的口径：排序键与载入共用。
func historyScoreOrZero(p map[string]any) int {
	n, _ := historyScoreValue(p)
	return n
}

// initialHistoryScore 是评分起点的口径：缺失或非法时首次打分从 10 起，
// 与收拢前 scoreAndRecycle 的默认语义一致。
func initialHistoryScore(p map[string]any) int {
	if n, ok := historyScoreValue(p); ok {
		return n
	}
	return 10
}

// normalizeLoadedHistoryScore 就地归一载入的历史分：
// 有键才写（缺失保持缺失），认不出写 0（与收拢前一致）。
func normalizeLoadedHistoryScore(p map[string]any) {
	if _, ok := p["history_score"]; ok {
		p["history_score"] = historyScoreOrZero(p)
	}
}

// sortHistoryPoolByScore 按历史分降序排列历史池，最高分的排在最前。
func sortHistoryPoolByScore(pool []map[string]any) {
	sort.Slice(pool, func(i, j int) bool {
		return historyScoreOrZero(pool[i]) > historyScoreOrZero(pool[j])
	})
}

// trustedHistoryKey 是历史节点的内部可信标记键，值为本实例随机令牌。
//
// 历史节点带有 history_score 与 raw_name，这两个字段在入站清洗时会被删除
// （防订阅源伪造）。merge 入组时以 ProxyChecker 实例的随机令牌打标，清洗仅当
// 标记值等于该实例令牌才保留两键并随即删标记。bool_true 等自带值一律不命中。
// 键名带下划线前缀：save 层的 stripInternalState 会剥除所有 _ 前缀键，不进产物。
const trustedHistoryKey = "_trusted_history"

// historySourceKey 是入站清洗确认「本实例历史池」身份后留下的来源凭据，值即实例令牌。
//
// 为什么需要第二个键：trustedHistoryKey 的令牌必须在入站清洗时销毁（不得下流），
// 但 scoreAndRecycle 还要知道节点是否来自历史池——只按 sub_url 猜会漏掉
// 普通订阅（https://...）载入的历史节点，使失败/取消既不扣分也不回收。
// 这里把同一随机令牌转存到本键，打分入口校验相等后立即消费；下划线前缀
// 保证漏消费时也会被落盘层剥除，随机令牌保证订阅源无法伪造。
const historySourceKey = "_history_source"

// maxHistoryScore 是历史分上限，与 scoreAndRecycle 写回时的上限同口径。
const maxHistoryScore = 20

// takeHistoryProvenance 消费节点上的历史来源凭据，返回它是否确由本实例历史池并入。
// 正常路径读清洗时写入的 historySourceKey；尚未清洗、仍带合法 trustedHistoryKey
// 的直接调用也认。任何值不等于本实例令牌的凭据一律删除，并沿用入口防线删掉
// 同节点伪造的 history_score / raw_name。
func takeHistoryProvenance(proxy map[string]any, trustedToken string) bool {
	valid := func(v any) bool {
		s, ok := v.(string)
		return ok && trustedToken != "" && s == trustedToken
	}
	fromHistory := false
	if v, exists := proxy[trustedHistoryKey]; exists {
		delete(proxy, trustedHistoryKey)
		if valid(v) {
			fromHistory = true
		} else {
			delete(proxy, "history_score")
			delete(proxy, "raw_name")
		}
	}
	if v, exists := proxy[historySourceKey]; exists {
		delete(proxy, historySourceKey)
		if valid(v) {
			fromHistory = true
		} else {
			delete(proxy, "history_score")
			delete(proxy, "raw_name")
		}
	}
	return fromHistory
}

// claimInboundHistory 在入站清洗时认领本实例历史池来源。
// 先删源端自带的 historySourceKey，再消费可信标记：仅当标记为非空实例令牌的字符串时，
// 留下同值的 historySourceKey 供评分入口消费；否则删掉伪造的 history_score 与 raw_name。
// 不碰 _state、group_proxy 与 sub_url。
func claimInboundHistory(proxy map[string]any, trustedToken string) {
	delete(proxy, historySourceKey)
	tokenVal, _ := proxy[trustedHistoryKey].(string)
	trusted := trustedToken != "" && tokenVal == trustedToken
	delete(proxy, trustedHistoryKey)
	if trusted {
		proxy[historySourceKey] = trustedToken
		return
	}
	delete(proxy, "history_score")
	delete(proxy, "raw_name")
}

// recordHistoryOutcome 消费历史来源并计算健康分。
// 入口先经 takeHistoryProvenance 校验并消费凭据；旧本机回环 /history.yaml 或 /all.yaml
// 的聚合产物节点继续按 URL 兜底识别。非历史节点失败直接丢弃；正分才剥离 group_proxy
// 并写回 history_score。返回 true 表示已回收到可投递状态，由调用方投递 historyChan。
func recordHistoryOutcome(proxy map[string]any, trustedToken, state string, speed int, result *Result) bool {
	isHistory := takeHistoryProvenance(proxy, trustedToken)

	// 旧局部回灌口径仍保留：本机回环 URL 的历史/聚合产物节点（过去按 sub_url 识别）。
	// 新历史池载入的节点保留原始订阅 URL（通常 https://...），不能靠 URL 判据，
	// 否则失败/取消既不计分也不回收，use-history-result 的衰减与续命对普通组失效。
	if !isHistory {
		urlStr, _ := proxy["sub_url"].(string)
		isLocalHistoryURL := strings.Contains(urlStr, "127.0.0.1") ||
			strings.Contains(urlStr, "localhost") ||
			strings.Contains(urlStr, "::1")
		isHistory = isLocalHistoryURL &&
			(strings.Contains(urlStr, "/history.yaml") || strings.Contains(urlStr, "/all.yaml"))
	}

	// 如果是全新抓取来的节点，且本次检测失败，直接无视不记录入历史
	if !isHistory && state != "success" {
		return false
	}

	// 提取当前分数：统一口径归一，首次打分（缺失/非法）赋予初始值 10
	score := initialHistoryScore(proxy)

	// 动态调整分值
	switch state {
	case "alive_fail":
		score -= 2 // 连通性彻底断开，重罚 (-2)
	case "speed_fail":
		score -= 1 // 速度不达标，轻罚 (-1)
	case "success":
		score += 1 // 存活奖励 (+1)
		// 速度奖励附加
		if speed > 50*1024*1024 { // > 50MB/s 额外 +2
			score += 2
		} else if speed > 20*1024*1024 { // > 20MB/s 额外 +1
			score += 1
		}
		// 流媒体与AI高质量奖励附加
		if result != nil && (result.Openai || result.OpenaiWeb || result.Netflix || result.Disney || result.Gemini.Region != "") {
			score += 1
		}
	case "untested":
		// 未测试(例如达到上限提前终止或被地区强行过滤)，不增不减，保留原分数
	}

	// 锁定最高分限制
	if score > maxHistoryScore {
		score = maxHistoryScore
	}

	// 如果扣除后大于 0 就能留在历史库中
	if score > 0 {
		// 入池前剥离 group_proxy：历史池走的是与 results 不同的路径，
		// CleanupMetadata 只清理 pc.results，覆盖不到这里。
		// 该字段是组级前置代理的完整 URL，可能含 user:pass，而 history.yaml 会落盘分发。
		// 注意 sub_url / history_score 必须保留，历史池靠它们做归属与评分复用。
		delete(proxy, "group_proxy")
		proxy["history_score"] = score
		return true
	}
	return false
}

// mergeHistoryPool 把历史节点并入本轮候选池，按物理指纹去重，并按当前组协议过滤重打 skipped。
//
// 本轮订阅源带来的节点优先：同一个节点如果这次也拉到了，用新鲜数据
// （端口/凭据/SNI 可能已经变了），历史那份直接丢弃。只有本轮没拉到的
// 历史节点才补进来。
//
// 历史节点上一轮没被生成时没有 skipped 标记。若本轮组过滤了其协议，
// 必须重打 skipped，否则它会走完整检测误进入 all.yaml。
func mergeHistoryPoolWithGroupToken(current []map[string]any, history []map[string]any, grp config.ResolvedGroupConfig, trustedToken string) []map[string]any {
	if len(history) == 0 {
		return current
	}
	seen := make(map[string]map[string]any, len(current)+len(history))
	for _, p := range current {
		key := utils.GenerateProxyKey(p)
		if _, exists := seen[key]; !exists {
			seen[key] = p
		}
	}
	merged := current
	added := 0
	skippedAdded := 0
	inherited := 0
	for _, p := range history {
		key := utils.GenerateProxyKey(p)
		if cur, exists := seen[key]; exists {
			// 同指纹：本轮订阅源数据优先（端口/凭据/SNI 可能已变），但仍在源的
			// 活跃节点必须继承历史分，否则每轮从 10 重算，跨轮累计与衰减失效。
			// 只在本实例令牌下继承：合法历史分必须经令牌打标才能在入站清洗存活；
			// raw_name 由本轮命名链重新捕获，不把当前或历史自带的原名借可信通道放行。
			// 只继承正分：loadGroupHistory 会把非法值归一成 0，0/负分不是可继承的健康分，
			// 覆盖 current 反而会让它错过默认的 10 分起点。上限与评分写回同口径。
			if cur != nil && trustedToken != "" {
				if score, ok := historyScoreValue(p); ok && score > 0 {
					if score > maxHistoryScore {
						score = maxHistoryScore
					}
					cur["history_score"] = score
					delete(cur, "raw_name")
					cur[trustedHistoryKey] = trustedToken
					inherited++
				}
			}
			continue
		}
		// 历史已补入的 key 用 nil 占位：后续同指纹历史条目只跳过，
		// 不能被当成 current 继承（否则会改写已补入节点的分数与令牌）。
		seen[key] = nil
		// 打可信标记：本节节点来自本机 history.yaml（见 loadGroupHistory），
		// 其 history_score 与 raw_name 是上一轮检测的真实记录，须在入站清洗时保留。
		// 标记值为本实例随机令牌；订阅源自带 bool/猜测值会在清洗时被删并删两键。
		// 令牌为空（无实例上下文的历史合并，如单元直调）时不打标，清洗走默认删键。
		if trustedToken != "" {
			p[trustedHistoryKey] = trustedToken
		}
		if pType, _ := p["type"].(string); grp.MatchesProtocol(pType) {
			p["skipped"] = true
			p["_state"] = "skipped"
			p["_state_reason"] = "协议命中本轮过滤"
			p[utils.NodeStateReasonCodeKey] = utils.NodeSkipReasonProtocolFilter
			skippedAdded++
		}
		merged = append(merged, p)
		added++
	}
	if added > 0 || inherited > 0 {
		slog.Info("已并入历史节点", "数量", added, "其中本轮过滤跳过", skippedAdded, "继承历史分", inherited, "历史池总数", len(history))
	}
	return merged
}

func mergeHistoryPoolWithGroup(current []map[string]any, history []map[string]any, grp config.ResolvedGroupConfig) []map[string]any {
	return mergeHistoryPoolWithGroupToken(current, history, grp, "")
}

func mergeHistoryPool(current []map[string]any, history []map[string]any) []map[string]any {
	return mergeHistoryPoolWithGroup(current, history, config.ResolvedGroupConfig{})
}

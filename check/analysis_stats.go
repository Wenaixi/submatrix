package check

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Wenaixi/submatrix/config"
	proxyutils "github.com/Wenaixi/submatrix/proxy"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
)

var (
	// 通用国旗匹配: 匹配 🇺🇸, 🇯🇵 等
	reFlag = regexp.MustCompile(`[\x{1F1E6}-\x{1F1FF}]{2}`)
)

// LastCheckResultStr 用于给 GUI 状态栏展示
var LastCheckResultStr atomic.Value

// globalAliveNodes 收集「本轮检测中所有组的可用节点」，按物理指纹去重。
//
// 为什么需要它：GenerateAnalysisReport 是 ProxyChecker 的方法，只统计本组结果，
// 而报告文件是固定文件名、每组覆盖一次，因此最终留下的 global_analysis
// 只反映最后检测的那一组。而用户看到的「地区分布」应该是所有组合并去重后的全貌。
//
// 去重键用 utils.GenerateProxyKey（server + 端口 + 凭据 + SNI/Host 的物理指纹），
// 同一节点被多个组引用时只算一次；同 IP 不同账号会保留为不同节点。
var (
	globalAliveMu    sync.Mutex
	globalAliveNodes = make(map[string]globalAliveNode)
	globalAliveOrder []string // 保留插入顺序，让报告输出稳定可复现
)

type globalAliveNode struct {
	Name  string
	Type  string
	Speed int
	// Tag 是节点的结构化位置标签（见 NodeTag）。全局报告在检测流水线结束后
	// 才生成，那时 Result 已经不在手边，只能靠这里留存的结构化信息回退。
	// 零值表示「没有结构化信息」，统计层会按老规矩从名字里解析。
	Tag NodeTag
	// Groups 记录这个物理节点被哪些组引用过。
	// 同一个节点可能同时出现在 free-a 与 all-in-one（后者聚合了前者产物），
	// 有这个字段才能按组给出各自的地区分布。
	Groups []string
}

// ResetGlobalAliveNodes 清空全局节点集合与轮级检测统计，每轮完整检测开始时调用一次。
func ResetGlobalAliveNodes() {
	resetRoundStats()
	globalAliveMu.Lock()
	globalAliveNodes = make(map[string]globalAliveNode)
	globalAliveOrder = nil
	globalAliveMu.Unlock()
	globalGroupThresholdMu.Lock()
	globalReportMinSpeed = 0
	globalReportSuccessLimit = 0
	globalGroupThresholds = make(map[string]struct {
		minSpeed     int
		successLimit int64
	})
	globalAnySpeedEnabled = false
	globalGroupThresholdMu.Unlock()
}

// CollectGroupAliveNodes 把某一组的可用节点并入全局集合（按物理指纹去重）。
//
// groupName 用于记录归属：节点首次出现时创建条目，之后被别的组再次引用时
// 只把组名追加进 Groups，不重复计入节点总数。
func CollectGroupAliveNodes(results []Result, groupName string) {
	globalAliveMu.Lock()
	defer globalAliveMu.Unlock()

	// 每轮首次收集时按本组结果数预分配：map 与顺序表从 0 扩容到数千项
	// 的拷贝成本占该函数分配的大头。集合非空时（后续组）绝不能重置。
	if len(globalAliveNodes) == 0 {
		globalAliveNodes = make(map[string]globalAliveNode, len(results))
		globalAliveOrder = make([]string, 0, len(results))
	}

	for _, r := range results {
		if r.Proxy == nil {
			continue
		}
		// 【修复 2026-11-30】slow 节点不算「可用」。
		// 判据与 save 层 countAlive 同口径，统一走 isAliveResult，
		// 避免全局收集与单组报告两份判据漂移（含 skipped:bool 回退）。
		if !isAliveResult(r) {
			continue
		}
		key := utils.GenerateProxyKey(r.Proxy)
		if key == "" {
			continue
		}
		if existing, exists := globalAliveNodes[key]; exists {
			// 节点已存在：只补缺信息（速度取最大、名字空时回填），不覆写已有非空。
			changed := false
			if r.Speed > existing.Speed {
				existing.Speed = r.Speed
				changed = true
			}
			if existing.Name == "" {
				if name, _ := r.Proxy["name"].(string); name != "" {
					existing.Name = name
					changed = true
				}
			}
			if existing.Type == "" {
				if pType, _ := r.Proxy["type"].(string); pType != "" {
					existing.Type = pType
					changed = true
				}
			}
			// Tag 同样只补缺：结构化角标在检测期确定，后出现的组通常带同样的值，
			// 先到的那次已经写好了，没必要覆写（覆写反而可能丢掉先到的更完整信息）。
			if existing.Tag.Tag == "" && r.CountryCodeTag != "" {
				existing.Tag.Tag = r.CountryCodeTag
				changed = true
			}
			if existing.Tag.Country == "" && r.Country != "" {
				existing.Tag.Country = r.Country
				changed = true
			}
			if groupName != "" && !containsStr(existing.Groups, groupName) {
				existing.Groups = append(existing.Groups, groupName)
				changed = true
			}
			if changed {
				globalAliveNodes[key] = existing
			}
			continue
		}
		name, _ := r.Proxy["name"].(string)
		pType, _ := r.Proxy["type"].(string)
		node := globalAliveNode{
			Name:  name,
			Type:  pType,
			Speed: r.Speed,
			Tag:   NodeTag{Country: r.Country, Tag: r.CountryCodeTag},
		}
		if groupName != "" {
			node.Groups = []string{groupName}
		}
		globalAliveNodes[key] = node
		globalAliveOrder = append(globalAliveOrder, key)
	}
}

// containsStr 判断字符串切片是否已包含目标值（组名数量很少，线性足够了）。
func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// NodeState 是节点状态的判定 Module：`_state` 优先；缺失/空时回退看
// skipped:bool；两者都缺省视为 alive。
//
// 为什么必须只有一个实现：协议过滤节点走 skipped:bool 直通
// （check.go distributeJobs），没有 _state；只认 _state 会把它误判成 alive，
// 于是同一批节点在 all.yaml 里被排除、在 nodes-view.json 里却被算作可用。
// 这条口径分叉真实发生过（save.buildNodeViewPayload 曾经自己写一份只认
// `_state` 的实现），所以现在判定统一收在这里，任何消费方都调用它，
// 不得自行复刻。
//
// 入参是节点 map 而不是 Result，因为消费方有两类：检测层手中是 Result，
// 落盘层与前端视图手中已经是 map。两者共用同一内核，避免再出现第三份。
func NodeState(proxy map[string]any) string {
	if proxy == nil {
		return ""
	}
	st, _ := proxy["_state"].(string)
	if st != "" {
		return st
	}
	if skipped, _ := proxy["skipped"].(bool); skipped {
		return "skipped"
	}
	return "alive"
}

// isAliveResult 判定结果是否算可用节点。判据委托 NodeState，
// 保证与落盘层、前端视图层完全同口径。
func isAliveResult(r Result) bool {
	if r.Proxy == nil {
		return false
	}
	return NodeState(r.Proxy) == "alive"
}

// IsAliveResult 是 isAliveResult 的导出形态：save 层的端口闸与零可用守卫
// 需要同一判据，但实现只能有一份（就在下面）。外部包一律调用它，
// 不得自行复刻 `_state` 优先、缺失回退 skipped:bool 的逻辑。
func IsAliveResult(r Result) bool {
	return isAliveResult(r)
}

// CountAlive 统计结果集中「真正可用」的节点数，判据与 isAliveResult 完全一致：
// slow、skipped（_state 或 skipped:bool）与地区过滤节点都不计入。
// save 层 countAlive 与 app 层的可用数日志统一委托这里，避免多处口径分叉。
func CountAlive(results []Result) int {
	n := 0
	for _, r := range results {
		if isAliveResult(r) {
			n++
		}
	}
	return n
}

// GlobalAliveCount 返回当前全局去重后的可用节点数。
func GlobalAliveCount() int {
	globalAliveMu.Lock()
	defer globalAliveMu.Unlock()
	return len(globalAliveNodes)
}

// AnalysisStats 统计结构
type AnalysisStats struct {
	Total      int
	Types      map[string]int
	Countries  map[string]int
	CFIncon    map[string]int // ⁰ (不一致)
	CFCon      map[string]int // ¹⁺ (一致)
	CFBlock    map[string]int // ⁻¹ (proxyIP 异常)
	NonCF      map[string]int // ² (独立VPS)
	Media      map[string]int
	SpeedSum   int // 速度总和
	SpeedCount int // 参与测速数量
}

func newAnalysisStats() *AnalysisStats {
	return &AnalysisStats{
		Types:     make(map[string]int),
		Countries: make(map[string]int),
		CFIncon:   make(map[string]int),
		CFCon:     make(map[string]int),
		CFBlock:   make(map[string]int),
		NonCF:     make(map[string]int),
		Media:     make(map[string]int),
	}
}

// NodeTag 是节点的结构化位置标签，供统计层在「名字里解析不出角标」时回退。
//
// Country 是两位 ISO 码（如 "HK"）；Tag 是带角标的国家码（如 "HK²"）。
// 两者都来自检测结果 Result，不是从成品名反推的。
//
// 为什么单独抽一个类型而不是直接传 Result：统计层还接受「只有成品名」的历史
// 数据（全局去重池 globalAliveNode 只存 Name/Type/Speed），它拿不到 Result。
// 用一个可选的小结构体，让「有结构化信息就回退、没有就按老规矩解析名字」
// 这件事在签名上说得清楚，而不是靠调用方记得传。
type NodeTag struct {
	Country string
	Tag     string
}

// splitCountryTag 把结构化角标（如 "HK²"）拆成 (类别, 两位国家码)。
//
// 这不是新造一套角标语义：类别判定直接复用 classifyByTag 对「两位 ASCII + 标记符」
// 的单点判定，保证结构化输入与从名字解析出来的结论完全同源。
// 具体做法——把 tag 原样喂给 classifyByTag：它本来就接受 "HK²" 这种形态，
// 所以这里只负责「tag 为空 / 不符合两位 ASCII 前缀时返回空」。
//
// 为什么不自己 switch 标记符：那会是第二份角标字符表，改一处忘一处，
// 正是本轮反复在修的「同一语义两份实现」。
func splitCountryTag(tag string) (category, countryCode string) {
	cat, code := classifyByTag(tag)
	if code == "" {
		return "", ""
	}
	return cat, code
}

// classifyByTag 按角标归类节点，返回 (类别, 国家代码)。
// 四类互斥，按信号强度优先级只取第一个命中的：
// block(⁻¹) > incon(⁰) > consistent(¹⁺) > nonCF(²)。
//
// 必须互斥的原因：机场会用复合标注表达「主状态 + 附加状态」，
// 例如 🇺🇸US¹-US⁰_1（CF 一致、但 IP 不一致）。若四类各自独立匹配，
// 同一个节点会被计入两次，地区分布之和大于实际节点数（实测稳定多 2）。
//
// 实现为单次扫描而不是四条正则：每个位置只判「前导非大写 ASCII + 两个大写字母
// + 标记符」，与原正则的左端起匹配逐一对应（同类取最左，跨类取最高优先级），
// 但不经过回溯引擎。标记符集合与原正则字符类完全一致：
// block 为 U+207B U+00B9、incon 为 U+2070、
// consistent 为 U+00B9 或 U+00B3-U+206F 或 U+2071-U+2079 或 U+207A、nonCF 为 U+00B2。
func classifyByTag(name string) (category, countryCode string) {
	best := 0
	for i := 0; i+2 < len(name); i++ {
		if name[i] < 'A' || name[i] > 'Z' || name[i+1] < 'A' || name[i+1] > 'Z' {
			continue
		}
		// 原正则的 (?:^|[^A-Z])：前一个字节若是 UTF-8 多字节字符的一部分，
		// 必 >= 0x80，不可能是 ASCII 大写字母，与原按 rune 判定的结论一致。
		if i > 0 && name[i-1] >= 'A' && name[i-1] <= 'Z' {
			continue
		}
		tail := name[i+2:]
		r, size := utf8.DecodeRuneInString(tail)
		cat, pri := "", 0
		switch {
		case r == 0x207B: // ⁻，block 需要紧跟 ¹
			if r2, _ := utf8.DecodeRuneInString(tail[size:]); r2 == 0x00B9 {
				cat, pri = "block", 4
			}
		case r == 0x2070: // ⁰
			cat, pri = "incon", 3
		case r == 0x00B9 || (r >= 0x00B3 && r <= 0x206F) || (r >= 0x2071 && r <= 0x2079) || r == 0x207A:
			cat, pri = "con", 2
		case r == 0x00B2: // ²
			cat, pri = "noncf", 1
		}
		if pri > best {
			best = pri
			category, countryCode = cat, name[i:i+2]
		}
	}
	return category, countryCode
}

// applyNodeToStats 把单个可用节点计入统计。
// 双旗语义：节点名含多个国旗时只计首旗为主地区（reFlag.FindString 只取第一个），
// 次旗静默丢弃。这是有意选择：双计会破坏 sum(Countries)==Total 不变式，不要改 FindAll 双计。
//
// 抽成独立函数是为了让「单组报告」与「全局合并报告」共用同一套解析口径：
// 地区来自节点名里的国旗/角标（机场宣称的地区），协议来自 type 字段，
// 流媒体/AI 解锁来自名称特征。两处若各写一套正则，口径迟早会分叉。
//
// tag 是节点的结构化位置标签（Result.Country / CountryCodeTag）。
// 为什么需要它：CF 四类角标（block/incon/con/noncf）只能从「两位大写 ASCII
// + 上标标记」里认出来，而命名块模式产出的名字是 `🇭🇰 香港²`（国旗 + 空格 +
// 中文名 + 上标），国家码已经变成国旗码点、名字里没有 ASCII，于是四类全丢，
// 全部并进 Countries。传 tag 之后，名里解析不出角标时回退到结构化字段。
// 传零值（tag 全空）时行为与改造前完全一致，旧调用点与旧测试不受影响。
func applyNodeToStats(s *AnalysisStats, name, pType string, speed int, speedON bool, tag NodeTag) {
	s.Total++
	s.Types[pType]++

	// 如果有速度则累计平均速度
	if speedON && speed > 0 {
		s.SpeedSum += speed
		s.SpeedCount++
	}

	// 节点属性识别
	//
	// 四类角标必须互斥：一个节点只按「第一个命中的」归类。
	// 机场会用复合标注表达「主状态 + 附加状态」，例如 🇺🇸US¹-US⁰_1
	// （CF 一致、但 IP 不一致）。若四个正则各自独立匹配，同一个节点会给
	// Countries 加两次，导致地区之和比 Total 多（实测每轮稳定多 2）。
	// 优先级按「信号强度」排：block(⁻¹) > incon(⁰) > consistent(¹⁺) > nonCF(²)。
	category, countryCode := classifyByTag(name)
	// 回退：名里解析不出角标，但检测结果带着结构化角标（块模式就是这一种）。
	//
	// 判据必须严格——只有「名字里完全没有角标」才回退，否则会盖掉名字里
	// 更精确的信息（复合角标 US¹-US⁰ 只有名字里能表达，tag 里只剩主状态）。
	// 所以这里用 countryCode == "" 而不是 category == ""。
	if countryCode == "" && tag.Tag != "" {
		if cat, code := splitCountryTag(tag.Tag); code != "" {
			category, countryCode = cat, code
		}
	}
	// 仍然没有角标，但结构化字段给了纯国家码（无上标）：
	// 只补国家、不归入四类角标——没有角标就是 noncf 之外的「未知 CF 状态」，
	// 按既有语义应从国旗分支计入 Countries，这里只填 countryCode 让它走同一条路。
	if countryCode == "" && tag.Country != "" {
		countryCode = tag.Country
		category = ""
	}
	if countryCode != "" {
		switch category {
		case "block":
			s.CFBlock[countryCode]++
		case "incon":
			s.CFIncon[countryCode]++
		case "con":
			s.CFCon[countryCode]++
		case "noncf":
			s.NonCF[countryCode]++
		}
		s.Countries[countryCode]++
	}

	// 如果没有上角标，从国旗 Emoji 提取
	if countryCode == "" {
		matched := false
		if flag := reFlag.FindString(name); flag != "" {
			if code := flagToCode(flag); code != "" {
				s.Countries[code]++
				matched = true
			}
		}
		// 既无角标也无国旗：典型是 🏴‍☠️（海盗旗，多码点组合 emoji）这类
		// 机场用来标记「匿名/未知地区」的节点。显式记入 Unknown，
		// 保证「地区分布各项之和 == Total」，否则这些节点会静默消失，
		// 让统计看起来总是差几个人对不上。
		if !matched {
			s.Countries["Unknown"]++
		}
	}

	// AI解锁
	// 用一次 ToLower + 子串判断代替 (?i) 正则。唯一与 regexp 简单折叠不一致的
	// 字符是土耳其大写 İ（U+0130）：它的小写映射是 ASCII i，但 regexp 不把 İ
	// 视为 i。把 İ 换成同样不匹配任何模式的 NUL 再转换，保持严格等价
	// （已对 Unicode 全范围核对：其余小写后落入模式字母的字符都在折叠轨道内）。
	lower := strings.ToLower(strings.ReplaceAll(name, "\u0130", "\x00"))
	if strings.Contains(lower, "gpt") {
		if strings.Contains(name, "GPT⁺") {
			s.Media["GPT+"]++
		} else {
			s.Media["GPT"]++
		}
	}
	if strings.Contains(lower, "gm") || strings.Contains(lower, "gemini") {
		s.Media["Gemini"]++
	}
	if strings.Contains(lower, "cp") || strings.Contains(lower, "copilot") {
		s.Media["Copilot"]++
	}
	// 流媒体解锁
	if strings.Contains(lower, "nf") || strings.Contains(lower, "netflix") {
		s.Media["Netflix"]++
	}
	if strings.Contains(lower, "yt") || strings.Contains(lower, "youtube") {
		s.Media["YouTube"]++
	}
	if strings.Contains(lower, "tk") || strings.Contains(lower, "tiktok") {
		s.Media["TikTok"]++
	}
	if strings.Contains(lower, "d+") || strings.Contains(lower, "disney") {
		s.Media["Disney+"]++
	}
}

// GenerateAnalysisReport 生成节点质量分析报告
func (pc *ProxyChecker) GenerateAnalysisReport() {
	// 统计可用节点数量。
	//
	// 同一订阅链接可能被多个组引用（如 free-a 与 free-b 共用 5 个源），
	// 若逐条 ++ 累加，Success 会按组重复计数，与「取最大值」口径的 Total 不一致，
	// 导致存活率虚高。这里先汇总本组对该 URL 的可用数，再与已有值取较大者。
	localSuccess := make(map[string]int)
	for _, result := range pc.results {
		if isAliveResult(result) {
			if subURL, ok := result.Proxy["sub_url"].(string); ok {
				localSuccess[subURL]++
			}
		}
	}
	if len(localSuccess) > 0 {
		proxyutils.SubStatsMutex.Lock()
		for subURL, n := range localSuccess {
			stats := proxyutils.SubStats[subURL]
			if n > stats.Success {
				stats.Success = n
			}
			proxyutils.SubStats[subURL] = stats
		}
		proxyutils.SubStatsMutex.Unlock()
	}

	globalAnalysis := newAnalysisStats()
	subAnalysis := make(map[string]*AnalysisStats)

	for _, result := range pc.results {
		if !isAliveResult(result) {
			continue
		}

		subURL, _ := result.Proxy["sub_url"].(string)
		pType, _ := result.Proxy["type"].(string)
		name, _ := result.Proxy["name"].(string)
		tag := NodeTag{Country: result.Country, Tag: result.CountryCodeTag}

		applyNodeToStats(globalAnalysis, name, pType, result.Speed, speedON, tag)
		if subURL != "" {
			if _, ok := subAnalysis[subURL]; !ok {
				subAnalysis[subURL] = newAnalysisStats()
			}
			applyNodeToStats(subAnalysis[subURL], name, pType, result.Speed, speedON, tag)
		}
	}

	// 排序
	// sortedURLs := make([]string, 0, len(subAnalysis))
	// for u := range subAnalysis {
	// 	sortedURLs = append(sortedURLs, u)
	// }

	// 从 SubStats 获取所有订阅 URL，包含成功率为 0 的订阅。
	//
	// 这里不加 SubStatsMutex：调用链路保证此时没有并发写者——
	// GenerateAnalysisReport 在 run() 的流水线全部结束（wg.Wait + 收敛等待）
	// 之后才被调用，Job.Close 的写入早已停止；WriteGlobalAnalysisReport
	// 由 app 层在全部组检测完成后调用，同理。
	// 若将来把统计逻辑挪到并发区，必须补锁。
	sortedURLs := make([]string, 0, len(proxyutils.SubStats))
	for u := range proxyutils.SubStats {
		sortedURLs = append(sortedURLs, u)
	}
	slices.SortFunc(sortedURLs, func(a, b string) int {
		statA, statB := proxyutils.SubStats[a], proxyutils.SubStats[b]
		rateA := float64(statA.Success) / float64(max(1, statA.Total))
		rateB := float64(statB.Success) / float64(max(1, statB.Total))
		return cmpFloat(rateB, rateA)
	})

	// 中止轮不落盘正式统计：强制关闭 / 进程关闭时 run 仍会走到这里，
	// 而 app 层对中止轮明确跳过 SaveGroup 与 WriteGlobalAnalysisReport
	// （见 app.checkAborted）。若这里照常写，subs-analysis.yaml 与
	// subs-filter.yaml 会被残缺一轮覆盖，上一份完整报告不可找回。
	// 判据必须是 ForceClose：达到成功上限时流水线同样会 cancel，
	// 那不是中止，那一轮的结果应当正常落盘。
	if !ForceClose.Load() {
		// 并保存订阅成功率统计并打印成功率过低日志
		checkSubsSuccessRate(subAnalysis, sortedURLs)
		// 保存深度分析报告（单组：不输出 per_group_geography，perGroup 传 nil）
		saveDetailedAnalysis(globalAnalysis, subAnalysis, sortedURLs, 0, nil, pc.grp.MinSpeed, int64(pc.grp.SuccessLimit), pc.grp.CheckSpeed, nil)
	}

	// 终端输出总结
	logSummary(globalAnalysis)

	// 获取最终处理的节点总数 (直接复用上面报告里计算 checkCount 的逻辑)
	checkCount := Progress.Load()
	if config.Current().ProgressMode == "stage" || ForceClose.Load() || Successlimited.Load() {
		checkCount = AliveCount.Load()
	}

	// 组装要在 GUI 菜单栏展示的一行内容
	// 例如："上次检测: 15:38 | 可用: 100/300 | 耗时: 1分30秒 | 消耗:  "
	guiLine := fmt.Sprintf("%s丨%s丨%s · %d/%d",
		time.Now().Format("15:04"), // 只显示 时:分 比较紧凑
		prettyDuration(CheckDuration),
		CheckTrafficTotal,
		globalAnalysis.Total, // 成功可用的节点数
		int(checkCount),      // 检测的总节点数
	)

	// 存入全局变量供 GUI 读取
	LastCheckResultStr.Store(guiLine)

	// 把本组的订阅源统计累积到全局，供最终合并报告复用。
	// 必须在 saveDetailedAnalysis 之后、且 subAnalysis 仍有效时执行。
	recordGlobalGroupThreshold(pc.grp.Name, pc.grp.MinSpeed, int64(pc.grp.SuccessLimit))
	mergeSubAnalysis(subAnalysis)
}

// 全局订阅源统计：各组 GenerateAnalysisReport 把自己算好的 subAnalysis
// 累积到这里，供 WriteGlobalAnalysisReport 直接复用。
//
// 为什么不能从全局去重节点重建：节点的 sub_url 是「该节点来自哪个原始订阅源」
// （如 raw.githubusercontent.com/...），而 SubStats 的键是「本组拉取过哪些 URL」
// （聚合组拉的是前组的产物地址 sub-s.wenxi.dev/group/...）。两者是完全不同的
// URL 集合，实测交集为 0。硬按 sub_url 归类会让所有源都掉进 subs_ranking_bad。
//
// 合并口径与 SubStats 一致：同一 URL 在多组出现时取「较大的那份」，
// 避免聚合组与原始组重复计入。
var (
	globalSubAnalysisMu sync.Mutex
	globalSubAnalysis   = make(map[string]*AnalysisStats)
)

// ResetGlobalSubAnalysis 清空全局订阅源统计，每轮检测开始时调用。
func ResetGlobalSubAnalysis() {
	globalSubAnalysisMu.Lock()
	globalSubAnalysis = make(map[string]*AnalysisStats)
	globalSubAnalysisMu.Unlock()
}

// mergeSubAnalysis 把一组的订阅源统计并入全局，同 URL 取较大者。
//
// 所有权约定：本函数把 local 中的 *AnalysisStats 指针直接交给全局单例，
// 调用方在此之后**不得再修改** local 里的对象（否则全局报告会静默变异）。
// 当前唯一调用点 GenerateAnalysisReport 在 merge 之后立即返回，符合该约定。
// 若将来需要在 merge 之后继续加工本组统计，必须先深拷贝一份再改。
func mergeSubAnalysis(local map[string]*AnalysisStats) {
	globalSubAnalysisMu.Lock()
	defer globalSubAnalysisMu.Unlock()
	for u, st := range local {
		if st == nil {
			continue
		}
		cur, ok := globalSubAnalysis[u]
		if !ok || cur == nil {
			globalSubAnalysis[u] = st
			continue
		}
		// 取「节点更多」的那份：同一个 URL 在不同组里节点数应相同，
		// 不一致时取大值，与 SubStats 的 Total/Success 取最大值口径保持一致。
		if st.Total > cur.Total {
			globalSubAnalysis[u] = st
		}
	}
}

// WriteGlobalAnalysisReport 用「所有组合并去重后」的可用节点重写报告。
//
// 背景：GenerateAnalysisReport 是单组的，每组检测结束时调用一次并把
// stats/subs-analysis.yaml 整个覆盖，因此磁盘上最终只剩最后一组的 global_analysis。
// 而报告里的「地区分布 / 协议分布 / 解锁情况」在用户看来应该是全部组的全貌。
//
// 本函数在所有组检测完成后调用一次：global_analysis 用全局去重节点重算，
// 订阅源级数据（subs_ranking）直接复用各组累积的 globalSubAnalysis
// （不能用去重节点的 sub_url 重建，两者 URL 集合完全不同，实测交集为 0）。
func WriteGlobalAnalysisReport(totalPulled int) {
	globalAliveMu.Lock()
	keys := make([]string, len(globalAliveOrder))
	copy(keys, globalAliveOrder)
	nodes := make(map[string]globalAliveNode, len(globalAliveNodes))
	for k, v := range globalAliveNodes {
		nodes[k] = v
	}
	globalAliveMu.Unlock()

	if len(keys) == 0 {
		slog.Warn("全局报告跳过：本轮没有任何可用节点")
		return
	}

	globalAnalysis := newAnalysisStats()
	// 按组统计：每个组一份独立的 AnalysisStats。
	// 注意口径：同一节点可能被多个组引用（如 all-in-one 聚合 free-a 的产物），
	// 因此「各组之和」会大于「全组去重后的总数」——这是刻意的，
	// 每个组视图内部各自去重，组间不去重，才符合「我想看这个组有什么」的直觉。
	perGroup := make(map[string]*AnalysisStats)
	for _, k := range keys {
		n := nodes[k]
		// 这里传 speedON=true 而不是包级 speedON：
		// 包级 speedON 只反映「最后一组」的 check-speed 开关（每组覆盖），
		// 各组配置不同时会把前面组已测出的速度全部丢弃。
		// applyNodeToStats 内部还会判 speed > 0，所以「没测速的组」其节点
		// Speed 为 0，自然不会污染平均速度——按数据判定比按配置判定更准。
		applyNodeToStats(globalAnalysis, n.Name, n.Type, n.Speed, true, n.Tag)

		for _, g := range n.Groups {
			if _, ok := perGroup[g]; !ok {
				perGroup[g] = newAnalysisStats()
			}
			applyNodeToStats(perGroup[g], n.Name, n.Type, n.Speed, true, n.Tag)
		}
	}

	// 逐节点自检只在总和确实不一致时才跑（正常情况零开销）：
	// 重新逐个统计，找出「单个节点贡献≠1」的那几个，直接打印节点名——
	// 否则日志只有一句「差额 2」，无法定位是哪两个节点。
	{
		sum := 0
		for _, v := range globalAnalysis.Countries {
			sum += v
		}
		if sum != globalAnalysis.Total {
			for _, k := range keys {
				n := nodes[k]
				probe := newAnalysisStats()
				applyNodeToStats(probe, n.Name, n.Type, n.Speed, true, n.Tag)
				pc := 0
				for _, v := range probe.Countries {
					pc += v
				}
				if pc != probe.Total {
					slog.Error("单个节点地区计数不对称",
						"name", n.Name, "type", n.Type,
						"total", probe.Total, "countries_sum", pc,
						"countries", probe.Countries)
				}
			}
		}
	}
	// 不变式兜底：地区分布之和必须等于节点总数。
	// 具体修正逻辑见 reconcileCountries（全局与 per_group 共用同一口径）。
	reconcileCountries(globalAnalysis)

	// 【修复 2026-11-30】per_group 视图也要过同一套不变式兜底。
	//
	// 原先这套双向修正只作用于 globalAnalysis，perGroup 完全没有。
	// 后果：节点名含两个国旗（如机场常用的 🇭🇰🇸🇬 HK-SG 中转_1）时，
	// applyNodeToStats 会逐个累加两个地区而 Total 只加一次 →
	// perGroup 的 sum=2 / total=1。全局视图有兜底显示正常、按组视图没有，
	// 两个视图对同一组给出不同数字。
	for _, st := range perGroup {
		if st != nil {
			reconcileCountries(st)
		}
	}

	// 订阅源级统计取自各组累积结果（每组的 GenerateAnalysisReport 已 merge 进来）
	globalSubAnalysisMu.Lock()
	subAnalysis := make(map[string]*AnalysisStats, len(globalSubAnalysis))
	for u, st := range globalSubAnalysis {
		subAnalysis[u] = st
	}
	globalSubAnalysisMu.Unlock()

	// 订阅源级数据沿用当前 SubStats（已是跨组共享、按 URL 取最大值）
	sortedURLs := make([]string, 0, len(proxyutils.SubStats))
	proxyutils.SubStatsMutex.Lock()
	for u := range proxyutils.SubStats {
		sortedURLs = append(sortedURLs, u)
	}
	proxyutils.SubStatsMutex.Unlock()

	// 用与本组报告一致的排序口径
	slices.SortFunc(sortedURLs, func(a, b string) int {
		proxyutils.SubStatsMutex.Lock()
		statA, statB := proxyutils.SubStats[a], proxyutils.SubStats[b]
		proxyutils.SubStatsMutex.Unlock()
		rateA := float64(statA.Success) / float64(max(1, statA.Total))
		rateB := float64(statB.Success) / float64(max(1, statB.Total))
		return cmpFloat(rateB, rateA)
	})

	// 补齐「没有可用节点」的订阅源：它们仍应出现在 subs_ranking_bad 里，
	// saveDetailedAnalysis 用 subs[u] == nil 区分好/坏榜单，所以这里只补空条目。
	matched := 0
	for _, u := range sortedURLs {
		if st, ok := subAnalysis[u]; ok && st != nil {
			matched++
		} else {
			subAnalysis[u] = nil
		}
	}
	slog.Info("全局报告订阅源匹配情况",
		"subAnalysis键数", len(subAnalysis), "sortedURLs数", len(sortedURLs), "匹配数", matched)
	if matched == 0 && len(sortedURLs) > 0 {
		// 只在全军覆没时才打样本，避免日志噪音
		for u := range subAnalysis {
			slog.Warn("subAnalysis 样本键", "key", u)
			break
		}
		slog.Warn("sortedURLs 样本键", "key", sortedURLs[0])
	}

	start, duration, up, down, total := roundCheckInfo()
	saveDetailedAnalysis(globalAnalysis, subAnalysis, sortedURLs, totalPulled, perGroup, effectiveMinSpeedForGlobal(), effectiveSuccessLimitForGlobal(), anyGroupSpeedEnabled(),
		&checkInfoSnapshot{
			start:    start,
			end:      start.Add(duration),
			duration: duration,
			up:       up,
			down:     down,
			total:    total,
		})
	slog.Info("全局合并报告已生成",
		"去重可用节点", globalAnalysis.Total,
		"全组拉取总数", totalPulled,
		"分组数", len(perGroup),
		"覆盖地区数", len(globalAnalysis.Countries))
}

// globalReportThresholds 汇总全局报告门槛：按 globalAliveNodes 里记录的组名回查，
// 组级值由上层在合并时注入到 globalGroupThresholds；无记录时回退包内已汇总值。
var (
	globalReportMinSpeed     int
	globalReportSuccessLimit int64
	globalGroupThresholdMu   sync.Mutex
	globalGroupThresholds    = make(map[string]struct {
		minSpeed     int
		successLimit int64
	})
	globalAnySpeedEnabled bool
)

func recordGlobalGroupThreshold(group string, minSpeed int, successLimit int64) {
	if group == "" {
		return
	}
	globalGroupThresholdMu.Lock()
	defer globalGroupThresholdMu.Unlock()
	globalGroupThresholds[group] = struct {
		minSpeed     int
		successLimit int64
	}{minSpeed: minSpeed, successLimit: successLimit}
	if minSpeed > globalReportMinSpeed {
		globalReportMinSpeed = minSpeed
	}
	if successLimit > globalReportSuccessLimit {
		globalReportSuccessLimit = successLimit
	}
	if speedON {
		globalAnySpeedEnabled = true
	}
}

func recordGlobalGroupSpeedEnabled(enabled bool) {
	if !enabled {
		return
	}
	globalGroupThresholdMu.Lock()
	globalAnySpeedEnabled = true
	globalGroupThresholdMu.Unlock()
}

func anyGroupSpeedEnabled() bool {
	globalGroupThresholdMu.Lock()
	defer globalGroupThresholdMu.Unlock()
	return globalAnySpeedEnabled
}

func effectiveMinSpeedForGlobal() int {
	globalGroupThresholdMu.Lock()
	defer globalGroupThresholdMu.Unlock()
	return globalReportMinSpeed
}
func effectiveSuccessLimitForGlobal() int64 {
	globalGroupThresholdMu.Lock()
	defer globalGroupThresholdMu.Unlock()
	return globalReportSuccessLimit
}

// saveDetailedAnalysis 输出包含总结和可视化数据的报告。
// checkCountOverride > 0 时用它作为「探测节点总数」，
// 全局报告需要传全组累加值：包级 Progress 只保留最后一组的值，
// 若沿用会让前端「存活率 = 全局可用 / 单组测活」算出 900%+ 的荒谬数字。
//
// perGroup 非 nil 时追加 per_group_geography 段，供前端按组切换查看。
// 单组报告传 nil（那时只有本组数据，没有「按组筛选」的概念）。
// checkInfoSnapshot 是 check_info 段使用的时间/流量口径。
// nil 表示沿用包级组级值（单组报告）；全局报告传整轮快照，
// 否则报告里的时间与流量只会是最后一组的值。
type checkInfoSnapshot struct {
	start    time.Time
	end      time.Time
	duration time.Duration
	up       uint64
	down     uint64
	total    uint64
}

func saveDetailedAnalysis(global *AnalysisStats,
	subs map[string]*AnalysisStats,
	sortedURLs []string,
	checkCountOverride int,
	perGroup map[string]*AnalysisStats,
	effectiveMinSpeed int,
	effectiveSuccessLimit int64,
	anySpeedEnabled bool,
	checkInfo *checkInfoSnapshot) {
	// 单组路径也要过不变式兜底：双旗等形态已在 applyNodeToStats 收口，
	// 这里复用同一 reconcile 兜住历史/异常计数，避免单组与全局口径分叉。
	if global != nil {
		reconcileCountries(global)
	}
	for _, st := range subs {
		if st != nil {
			reconcileCountries(st)
		}
	}
	var sb strings.Builder
	sb.WriteString("# 检测结果分析报告\n")
	sb.WriteString("# 生成时间: ")
	sb.WriteString(time.Now().Format(time.DateTime))
	sb.WriteString("\n\n")

	// 时间/流量口径：单组报告用包级组级值，全局报告用整轮快照。
	checkStart, checkEnd, checkDuration := CheckStartTime, GetCheckEndTime(), CheckDuration
	checkUP, checkDown, checkTotal := UP.Load(), DOWN.Load(), TotalBytes.Load()
	checkTraffic := CheckTrafficTotal
	if checkInfo != nil {
		checkStart, checkEnd, checkDuration = checkInfo.start, checkInfo.end, checkInfo.duration
		checkUP, checkDown, checkTotal = checkInfo.up, checkInfo.down, checkInfo.total
		checkTraffic = utils.FormatTraffic(checkTotal)
	}

	// 1. 总结性文案 (用于快速预览)
	sb.WriteString("summary: |\n")
	summary := generateSummary(global, effectiveMinSpeed, anySpeedEnabled, checkDuration, checkTraffic)
	sb.WriteString("  ")
	sb.WriteString(summary)
	sb.WriteString("\n\n")

	checkCount := Progress.Load()
	if config.Current().ProgressMode == "stage" || ForceClose.Load() || Successlimited.Load() {
		checkCount = AliveCount.Load()
	}
	// 全局报告用调用方给的「全组累加值」，避免与 alive_count 口径不一致
	if checkCountOverride > 0 {
		checkCount = uint32(checkCountOverride)
	}

	sb.WriteString("check_info:\n")
	sb.WriteString("  check_time: ")
	sb.WriteString(prettyTime(checkStart))
	sb.WriteString("\n")
	sb.WriteString("  check_time_raw: ")
	sb.WriteString(checkStart.Format(time.RFC3339))
	sb.WriteString("\n")
	sb.WriteString("  check_end_time_raw: ")
	sb.WriteString(checkEnd.Format(time.RFC3339))
	sb.WriteString("\n")
	sb.WriteString("  check_duration: ")
	sb.WriteString(prettyDuration(checkDuration))
	sb.WriteString("\n")
	sb.WriteString("  check_duration_raw: ")
	sb.WriteString(strconv.FormatInt(int64(checkDuration.Seconds()), 10))
	sb.WriteString("\n")
	sb.WriteString("  check_count: ")
	sb.WriteString(prettyTotal(int(checkCount)))
	sb.WriteString("\n")
	sb.WriteString("  check_count_raw: ")
	sb.WriteString(strconv.Itoa(int(checkCount)))
	sb.WriteString("\n")
	sb.WriteString("  check_traffic_total: ")
	sb.WriteString(checkTraffic)
	sb.WriteString("\n")
	sb.WriteString("  check_traffic_total_raw: ")
	sb.WriteString(strconv.FormatUint(checkTotal, 10))
	sb.WriteString("\n")
	sb.WriteString("  check_traffic_upload_raw: ")
	sb.WriteString(strconv.FormatUint(checkUP, 10))
	sb.WriteString("\n")
	sb.WriteString("  check_traffic_download_raw: ")
	sb.WriteString(strconv.FormatUint(checkDown, 10))
	sb.WriteString("\n")
	// 计算本次检测所有订阅文件的大小
	var totalSubSize uint64
	for _, stat := range proxyutils.SubStats {
		totalSubSize += uint64(stat.Size)
	}
	sb.WriteString("  total_subs_size: ")
	sb.WriteString(utils.FormatTraffic(totalSubSize))
	sb.WriteString("\n")
	sb.WriteString("  total_subs_size_raw: ")
	sb.WriteString(strconv.FormatUint(totalSubSize, 10))
	sb.WriteString("\n")

	var speedText string
	if anySpeedEnabled {
		speedText = strconv.Itoa(effectiveMinSpeed)
	} else {
		speedText = "0"
	}
	sb.WriteString("  check_min_speed: ")
	sb.WriteString(speedText)
	sb.WriteString("\n")
	sb.WriteString("  check_success_limit: ")
	sb.WriteString(strconv.FormatInt(effectiveSuccessLimit, 10))
	sb.WriteString("\n")
	sb.WriteString("\n")

	// 2. 全局统计 (可视化友好结构)
	sb.WriteString("global_analysis:\n")
	sb.WriteString("  alive_count: ")
	sb.WriteString(strconv.Itoa(global.Total))
	sb.WriteString("\n")
	sb.WriteString("  geography_distribution:")
	sb.WriteString(formatMap(global.Countries, "    "))
	sb.WriteString("\n")
	sb.WriteString("  protocol_distribution:")
	sb.WriteString(formatMap(global.Types, "    "))
	sb.WriteString("\n")

	sb.WriteString("  quality_metrics:\n")
	ratio := float64(getSum(global.CFCon)) / float64(max(1, global.Total)) * 100
	sb.WriteString("    cf_consistent_ratio: ")
	sb.WriteString(strconv.FormatFloat(ratio, 'f', 1, 64))
	sb.WriteString("%\n")

	sb.WriteString("    cf_details:\n")
	sb.WriteString("      consistent_¹⁺:")
	sb.WriteString(formatMap(global.CFCon, "        "))
	sb.WriteString("\n")
	sb.WriteString("      inconsistent_⁰:")
	sb.WriteString(formatMap(global.CFIncon, "        "))
	sb.WriteString("\n")
	sb.WriteString("      blocked_⁻¹:")
	sb.WriteString(formatMap(global.CFBlock, "        "))
	sb.WriteString("\n")
	sb.WriteString("    vps_details_²:")
	sb.WriteString(formatMap(global.NonCF, "      "))
	sb.WriteString("\n")

	// per_group_geography：每个组各自的可用节点数与地区分布，供前端下拉切换查看。
	// 口径说明（写进报告注释，避免使用者误解）：
	// 同一节点可能被多个组引用（如 all-in-one 聚合 free-a 的产物），
	// 因此「各组 alive 之和」会大于全局去重后的 alive_count。
	// 每个组内部各自去重、组间不去重——这才符合「这个组里有什么节点」的语义。
	if len(perGroup) > 0 {
		sb.WriteString("\nper_group_geography:\n")
		// 组名按字典序输出，保证报告稳定可复现
		groupNames := make([]string, 0, len(perGroup))
		for g := range perGroup {
			groupNames = append(groupNames, g)
		}
		slices.Sort(groupNames)
		for _, g := range groupNames {
			st := perGroup[g]
			if st == nil {
				continue
			}
			sb.WriteString("  ")
			sb.WriteString(strconv.Quote(g))
			sb.WriteString(":\n")
			sb.WriteString("    alive: ")
			sb.WriteString(strconv.Itoa(st.Total))
			sb.WriteString("\n")
			sb.WriteString("    geography_distribution:")
			sb.WriteString(formatMap(st.Countries, "      "))
			sb.WriteString("\n")
			sb.WriteString("    protocol_distribution:")
			sb.WriteString(formatMap(st.Types, "      "))
			sb.WriteString("\n")
		}
	}

	// 3. 订阅排行与明细
	sb.WriteString("\nsubs_ranking:\n")

	var sbBad strings.Builder
	sbBad.WriteString("\nsubs_ranking_bad:\n")
	for _, u := range sortedURLs {
		st := subs[u] // 可能是 nil
		pStat := proxyutils.SubStats[u]
		rate := float64(pStat.Success) / float64(max(1, pStat.Total))

		if st != nil {
			sb.WriteString("  - url: ")
			// URL 必须 Quote：订阅地址可能带 #（组间引用常用 /group/x/all.yaml#tag），
			// YAML 会把裸写的 # 之后当成注释，导致该行截断。
			sb.WriteString(strconv.Quote(u))
			sb.WriteString("\n")
			sb.WriteString("    stats: { rate: ")
			sb.WriteString(strconv.FormatFloat(rate*100, 'f', 4, 64))
			sb.WriteString("%, success: ")
			sb.WriteString(strconv.Itoa(pStat.Success))
			sb.WriteString(", total: ")
			sb.WriteString(strconv.Itoa(pStat.Total))
			sb.WriteString(" }\n")
			// 输出平均速度
			if anySpeedEnabled && st.SpeedCount > 0 {
				avgSpeed := st.SpeedSum / st.SpeedCount
				sb.WriteString("    avg_speed: ")
				if avgSpeed < 100 {
					sb.WriteString(strconv.Itoa(avgSpeed))
					sb.WriteString(" KB/s\n")
				} else {
					sb.WriteString(strconv.FormatFloat(float64(avgSpeed)/1024, 'f', 1, 64))
					sb.WriteString(" MB/s\n")
				}
			}
			// 输出流量
			if pStat.Traffic > 0 {
				sb.WriteString("    traffic: ")
				sb.WriteString(utils.FormatTraffic(pStat.Traffic))
				sb.WriteString("\n")
			}
			// 输出该订阅文件的大小
			if pStat.Size > 0 {
				sb.WriteString("    file_size: ")
				sb.WriteString(utils.FormatTraffic(uint64(pStat.Size)))
				sb.WriteString("\n")
			}
			sb.WriteString("    protocols: { ")
			sb.WriteString(formatMapToInline(st.Types))
			sb.WriteString(" }\n")
			sb.WriteString("    locations: { ")
			sb.WriteString(formatMapToInline(st.Countries))
			sb.WriteString(" }\n")
			sb.WriteString("    top_locations: [")
			sb.WriteString(getTopKeys(st.Countries, 3))
			sb.WriteString("]\n")
		} else {
			sbBad.WriteString("  - url: ")
			sbBad.WriteString(strconv.Quote(u))
			sbBad.WriteString("\n")
			sbBad.WriteString("    stats: { rate: ")
			sbBad.WriteString(strconv.FormatFloat(rate*100, 'f', 4, 64))
			sbBad.WriteString("%, success: ")
			sbBad.WriteString(strconv.Itoa(pStat.Success))
			sbBad.WriteString(", total: ")
			sbBad.WriteString(strconv.Itoa(pStat.Total))
			sbBad.WriteString(" }\n")
			// 输出消耗的流量
			if pStat.Traffic > 0 {
				sbBad.WriteString("    traffic: ")
				sbBad.WriteString(utils.FormatTraffic(pStat.Traffic))
				sbBad.WriteString("\n")
			}
			// 输出该订阅文件的大小
			if pStat.Size > 0 {
				sbBad.WriteString("    file_size: ")
				sbBad.WriteString(utils.FormatTraffic(uint64(pStat.Size)))
				sbBad.WriteString("\n")
			}
			// 写入明确的失效原因
			// 必须用 strconv.Quote：ErrMsg 常是 Go 标准库的错误文本，
			// 形如 `Get "https://...": EOF`，本身自带双引号。
			// 手工用 "..." 包裹时内部引号不转义，YAML 会在此处截断成非法结构，
			// 导致整份报告解析失败、接口退化成只返回原始字符串（前端统计全 0）。
			if pStat.ErrMsg != "" {
				sbBad.WriteString("    error: ")
				sbBad.WriteString(strconv.Quote(pStat.ErrMsg))
				sbBad.WriteString("\n")
			}
		}
	}

	// 4. 远程订阅清单：每个清单拉取到的订阅链接及其归属关系。
	// 链接自身的统计（成功率/协议/地区/错误原因）已在上方 subs_ranking / subs_ranking_bad 中，
	// 前端按 URL 关联后展示在对应的远程订阅下方，这里不重复存一份。
	// 【r8proxyconf-4 删除】原 remote_subs 段为死链（无写入点、恒空），已删。
	if err := saveStats([]byte(sb.String()+sbBad.String()), "subs-analysis.yaml", "分析结果"); err != nil {
		slog.Error("保存统计报告失败", "file", "subs-analysis.yaml", "error", err)
	}
}

// saveStats 落盘入口；抽成变量便于测试注入失败断言不静默吞错。
var saveStats = method.SaveToStats

// generateSummary 生成单段落详细摘要
func generateSummary(s *AnalysisStats, effectiveMinSpeed int, anySpeedEnabled bool, duration time.Duration, traffic string) string {
	if s.Total == 0 {
		return "未探测到有效节点数据，请检查订阅源。"
	}

	// 1. 基础统计
	topCountry := getTopKeys(s.Countries, 1)
	cfConCount := getSum(s.CFCon)
	cfRatio := float64(cfConCount) / float64(max(1, s.Total)) * 100
	vpsCount := getSum(s.NonCF)
	vpsRatio := float64(vpsCount) / float64(max(1, s.Total)) * 100

	// 2. 线路特征描述
	lineFeature := "线路分布多样"
	if cfRatio > 70 {
		lineFeature = "以 Cloudflare 中转代理为主"
	} else if vpsRatio > 50 {
		lineFeature = "以 VPS 为主"
	}

	// 3. 分类获取流媒体和 AI 的前几名
	topMedia := getTopFiltered(s.Media, []string{"Netflix", "YouTube", "Disney+", "TikTok"}, 5)
	topAI := getTopFiltered(s.Media, []string{"GPT", "GPT+", "Gemini", "Copilot"}, 4)

	var speedText string
	if anySpeedEnabled {
		speedText = "，设置速度下限 " + strconv.Itoa(effectiveMinSpeed) + " KB/s"
	} else {
		speedText = "，未开启下载测速"
	}

	return "用时 " + prettyDuration(duration) +
		",消耗流量 " + traffic +
		", 检测到 " + prettyTotal(s.Total) + " 个可用节点" + speedText + "。" +
		"覆盖 " + strconv.Itoa(len(s.Countries)) + " 个国家/地区 [Top: " + topCountry + "]; " +
		lineFeature + " [CF 中转 " + strconv.FormatFloat(cfRatio, 'f', 1, 64) +
		"%, VPS " + strconv.FormatFloat(vpsRatio, 'f', 1, 64) + "%]; " +
		"流媒体解锁: [" + topMedia + "]; AI 解锁[" + topAI + "]; " +
		"代理协议: " + getTopKeys(s.Types, 10) + "。"
}

// logSummary 终端结构化输出
func logSummary(s *AnalysisStats) {
	if s.Total == 0 {
		slog.Warn("分析完成：未发现有效节点")
		return
	}

	cfRatio := float64(getSum(s.CFCon)) / float64(max(1, s.Total)) * 100
	vpsRatio := float64(getSum(s.NonCF)) / float64(max(1, s.Total)) * 100

	slog.Info("检测摘要",
		"耗时", prettyDuration(CheckDuration),
		"CF", strconv.FormatFloat(cfRatio, 'f', 0, 64)+"%",
		"VPS", strconv.FormatFloat(vpsRatio, 'f', 0, 64)+"%",
		// "媒体解锁", getTopFiltered(s.Media, []string{"Netflix", "YouTube", "Disney+", "TikTok"}, 5),
		// "AI解锁", getTopFiltered(s.Media, []string{"GPT", "GPT+", "Gemini"}, 3),
		"协议", getTopKeys(s.Types, 10),
	)
}

// 工具函数
func prettyTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("01-02 15:04") // 月-日 时:分
}

func prettyDuration(d time.Duration) string {
	sec := int(d.Seconds())
	switch {
	case sec >= 3600:
		// 超过 60 分钟只显示分钟
		return strconv.Itoa(sec/60) + "分"
	case sec >= 60:
		return strconv.Itoa(sec/60) + "分 " + strconv.Itoa(sec%60) + "秒"
	default:
		return strconv.Itoa(sec) + "秒"
	}
}

func prettyTotal(n int) string {
	switch {
	case n >= 1000000:
		return strconv.Itoa(n/10000) + "万"
	case n >= 10000:
		return strconv.FormatFloat(float64(n)/10000.0, 'f', 1, 64) + "万"
	default:
		return strconv.Itoa(n)
	}
}

// getTopFiltered 根据白名单过滤并返回前 N 个统计项
func getTopFiltered(m map[string]int, filter []string, limit int) string {
	type kv struct {
		K string
		V int
	}
	var filtered []kv
	filterMap := make(map[string]bool)
	for _, f := range filter {
		filterMap[f] = true
	}

	for k, v := range m {
		// 检查是否在过滤名单内 (如果是 GPT-US 等前缀匹配也可在此调整)
		if filterMap[k] || strings.HasPrefix(k, "YT") || strings.HasPrefix(k, "TK") {
			filtered = append(filtered, kv{k, v})
		}
	}

	slices.SortFunc(filtered, func(a, b kv) int {
		if a.V != b.V {
			return b.V - a.V
		}
		return strings.Compare(a.K, b.K)
	})

	var parts []string
	for i := 0; i < len(filtered) && i < limit; i++ {
		parts = append(parts,
			filtered[i].K+":"+strconv.Itoa(filtered[i].V),
		)
	}

	if len(parts) == 0 {
		return "无"
	}
	return strings.Join(parts, ", ")
}

func formatMap(m map[string]int, indent string) string {
	if len(m) == 0 {
		return " {}"
	}
	type kv struct {
		K string
		V int
	}
	var res []kv
	for k, v := range m {
		res = append(res, kv{k, v})
	}
	slices.SortFunc(res, func(a, b kv) int {
		if a.V != b.V {
			return b.V - a.V
		}
		return strings.Compare(a.K, b.K)
	})
	var out strings.Builder
	out.WriteString("\n")
	for _, item := range res {
		fmt.Fprintf(&out, "%s%s: %d\n", indent, item.K, item.V)
	}
	return strings.TrimRight(out.String(), "\n")
}

// formatMapToInline 将 map 转换为内联字符串: "ss: 10, trojan: 5"
func formatMapToInline(m map[string]int) string {
	if len(m) == 0 {
		return ""
	}
	type kv struct {
		K string
		V int
	}
	var res []kv
	for k, v := range m {
		res = append(res, kv{k, v})
	}
	// 按数量降序排列
	slices.SortFunc(res, func(a, b kv) int {
		if a.V != b.V {
			return b.V - a.V
		}
		return strings.Compare(a.K, b.K)
	})

	var parts []string
	for _, item := range res {
		parts = append(parts, item.K+": "+strconv.Itoa(item.V))
	}

	return strings.Join(parts, ", ")
}

func getTopKeys(m map[string]int, limit int) string {
	if len(m) == 0 {
		return ""
	}
	type kv struct {
		K string
		V int
	}
	var res []kv
	for k, v := range m {
		res = append(res, kv{k, v})
	}
	slices.SortFunc(res, func(a, b kv) int {
		if a.V != b.V {
			return b.V - a.V
		}
		return strings.Compare(a.K, b.K)
	})
	var keys []string
	for i := 0; i < len(res) && i < limit; i++ {
		keys = append(keys, res[i].K)
	}
	return strings.Join(keys, "|")
}

func getSum(m map[string]int) int {
	s := 0
	for _, v := range m {
		s += v
	}
	return s
}

// checkSubsSuccessRate 将成功率筛选与协议统计整合输出
func checkSubsSuccessRate(subs map[string]*AnalysisStats, sortedURLs []string) {
	threshold := config.Current().SuccessRate
	var goodPart, lowPart, zeroPart strings.Builder

	// 1. 遍历并分类
	for _, u := range sortedURLs {
		st := subs[u]
		pStat := proxyutils.SubStats[u]

		rate := 0.0
		if pStat.Total > 0 {
			rate = float64(pStat.Success) / float64(pStat.Total)
		}

		// 构造协议字符串
		protoStr := ""
		if st != nil && len(st.Types) > 0 {
			type kv struct {
				k string
				v int
			}
			var protos []kv
			for k, v := range st.Types {
				protos = append(protos, kv{k, v})
			}
			slices.SortFunc(protos, func(a, b kv) int { return b.v - a.v })

			var protoParts []string
			for _, p := range protos {
				protoParts = append(protoParts, p.k+": "+strconv.Itoa(p.v))

			}
			protoStr = "[" + strings.Join(protoParts, "; ") + "]"
		}

		// 格式化行：- "URL" # 46.667% (7/15) ; vless: 8
		// URL 必须 Quote：订阅地址可能带 #（组间引用常用 /group/x/all.yaml#tag），
		// YAML 会把裸写的 # 之后当成注释，导致该行被截断（与 subs-analysis.yaml 同源问题）。
		line := "  - " + strconv.Quote(u) + " # " + strconv.FormatFloat(rate*100, 'f', 4, 64) + "% (" + strconv.Itoa(pStat.Success) + "/" + strconv.Itoa(pStat.Total) + ")" + protoStr + "\n"

		// 分类逻辑
		switch {
		case pStat.Success == 0:
			zeroPart.WriteString(line)

		case rate < threshold:
			slog.Warn("订阅成功率过低: "+u,
				"Rate", strconv.FormatFloat(rate*100, 'f', 1, 64)+"%",
				"Count", strconv.Itoa(pStat.Success)+"/"+strconv.Itoa(pStat.Total),
			)
			lowPart.WriteString(line)

		default:
			goodPart.WriteString(line)
		}
	}

	// 2. 组装最终 YAML 内容
	var finalSB strings.Builder
	finalSB.WriteString("# 订阅质量统计报告\n")
	finalSB.WriteString("# 生成时间: ")
	finalSB.WriteString(time.Now().Format(time.DateTime))
	finalSB.WriteString("\n\n")

	if goodPart.Len() > 0 {
		finalSB.WriteString("# 达标订阅列表 (>=")
		finalSB.WriteString(strconv.FormatFloat(threshold*100, 'f', 2, 64))
		finalSB.WriteString("%)\nsub-urls:\n")
		finalSB.WriteString(goodPart.String())
		finalSB.WriteString("\n")
	}

	if lowPart.Len() > 0 {
		finalSB.WriteString("# 未达标订阅列表 (<")
		finalSB.WriteString(strconv.FormatFloat(threshold*100, 'f', 2, 64))
		finalSB.WriteString("%)\nsub-urls-low:\n")
		finalSB.WriteString(lowPart.String())
		finalSB.WriteString("\n")
	}

	if zeroPart.Len() > 0 {
		finalSB.WriteString("# 成功率为 0 的订阅\nsub-urls-bad:\n")
		finalSB.WriteString(zeroPart.String())
	}

	// 3. 保存文件
	if err := saveStats([]byte(finalSB.String()), "subs-filter.yaml", "订阅统计"); err != nil {
		slog.Error("保存订阅统计失败", "file", "subs-filter.yaml", "error", err)
	}
}

// flagToCode 将 Emoji 国旗转换为两位 ISO 国家代码 (例如 🇯🇵 -> JP)
func flagToCode(flag string) string {
	runes := []rune(flag)
	if len(runes) != 2 {
		return ""
	}
	// Regional Indicator Symbol A is U+1F1E6. 'A' is U+0041.
	// Difference is 0x1F1A5
	c1 := runes[0] - 0x1F1A5
	c2 := runes[1] - 0x1F1A5
	return string([]rune{c1, c2})
}

// 辅助函数
func cmpFloat(a, b float64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// CleanupMetadata 清理元数据，并为输出结果进行 map 隔离复制
func (pc *ProxyChecker) CleanupMetadata() {
	for i, result := range pc.results {
		if result.Proxy != nil {
			// 1. 创建一个新的干净 Map (浅拷贝)
			cleanProxy := make(map[string]any, len(result.Proxy))

			// 2. 将除了需要清理的元数据之外的字段复制到新 Map
			//
			// group_proxy 必须剥离：它是组级前置代理的完整 URL，可能含
			// http://user:pass@host 形式的账密，而这些 Map 会落盘到
			// all.yaml / all-raw.yaml / history.yaml 并对外分发。
			for k, v := range result.Proxy {
				if k == "sub_url" || k == "history_score" || k == "group_proxy" {
					continue
				}
				cleanProxy[k] = v
			}

			// 3. 将新 Map 替换回 results 数组中
			// 这样 all.yaml 会用这个干净的 Map
			// 而 history.yaml 依然保留着最初拥有 sub_url 和 history_score 的完整 Map
			pc.results[i].Proxy = cleanProxy
		}
	}
}

// reconcileCountries 把 Countries 之和双向修正到与 Total 相等。
//
// 不变式：sum(geography_distribution) == alive_count。
// 历史成因（复合角标 US¹-US⁰ 被多条正则重复计数）已在 classifyByTag 里修掉，
// 但「节点名含两个国旗」这类新形态仍会让 sum 偏大（🇭🇰🇸🇬 HK-SG 中转_1 给
// Countries 加两次而 Total 只加一次）。本函数是最后一道防线：
// 把差额双向修正让前端「地区之和」始终对得上，同时打 Error 保留线索。
//
// 为什么全局与 per_group 都要调用：全局视图早就有这段兜底，per_group 没有，
// 于是同一组在两个视图里显示不同数字。抽成函数后两处共用同一口径，不会再分叉。
func reconcileCountries(st *AnalysisStats) {
	if st == nil {
		return
	}
	sum := 0
	for _, v := range st.Countries {
		sum += v
	}
	diff := sum - st.Total
	if diff == 0 {
		return
	}
	slog.Error("地区统计不一致，差额计入 Unknown", "total", st.Total, "countries_sum", sum, "diff", diff)
	// 双向修正：多计时从 Unknown 扣（不足则从最大地区扣），少计时补进 Unknown。
	// 只在上限方向补、超计方向删键的做法会让 sum 依然对不上，
	// 前端看到的仍是错数字，只是把 bug 藏进了日志。
	if diff > 0 {
		remain := diff
		if cur := st.Countries["Unknown"]; cur > 0 {
			cut := min(cur, remain)
			st.Countries["Unknown"] = cur - cut
			remain -= cut
		}
		if st.Countries["Unknown"] <= 0 {
			delete(st.Countries, "Unknown")
		}
		for remain > 0 {
			topKey, topVal := "", 0
			for k, v := range st.Countries {
				if v > topVal || (v == topVal && topKey != "" && k > topKey) {
					topKey, topVal = k, v
				}
			}
			if topKey == "" {
				break
			}
			cut := min(topVal, remain)
			st.Countries[topKey] -= cut
			remain -= cut
			if st.Countries[topKey] <= 0 {
				delete(st.Countries, topKey)
			}
		}
	} else {
		st.Countries["Unknown"] += -diff
	}
	if st.Countries["Unknown"] <= 0 {
		delete(st.Countries, "Unknown")
	}
}

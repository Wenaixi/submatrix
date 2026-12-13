package config

import (
	"net"
	"sort"
	"strconv"
	"strings"
)

// DefaultListenPort 是监听端口缺省值（纯数字，不含冒号），与 config.Config 默认值一致。
const DefaultListenPort = "8199"

// ListenPortNumber 从 listen-port 配置值中提取纯端口号。
// 兼容 ":8199"、"8199"、"0.0.0.0:8199"、"127.0.0.1:8199" 等写法；
// 无法解析时回退 DefaultListenPort，保证调用方永远拿到可拼接的端口。
func ListenPortNumber(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DefaultListenPort
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 65535 {
		return s
	}
	if _, port, err := net.SplitHostPort(s); err == nil {
		if n, err := strconv.Atoi(port); err == nil && n > 0 && n <= 65535 {
			return port
		}
		return DefaultListenPort
	}
	if strings.HasPrefix(s, ":") {
		if n, err := strconv.Atoi(s[1:]); err == nil && n > 0 && n <= 65535 {
			return s[1:]
		}
	}
	return DefaultListenPort
}

// LocalBaseURL 返回后台自拉本机订阅时使用的基准地址（无尾部斜杠）。
// 供 public-url 未配置时的组间引用回退，以及本地导入场景的 provider 直链兜底。
func LocalBaseURL() string {
	port := DefaultListenPort
	if GlobalConfig != nil {
		port = ListenPortNumber(GlobalConfig.ListenPort)
	}
	return "http://127.0.0.1:" + port
}

// SubscriptionToken 返回用于订阅链接的 token。
//
// 这是「下发给客户端的订阅凭据」的唯一出口——save 层写 provider 直链、
// export 接口拼导出链接、gateway 校验 /group/* 都必须走它，
// 否则又会出现「一处用 subscription-key、一处用 api-key」的分叉。
//
// 规则：只返回 subscription-key，永不回退 api-key。
//
// 【安全修复 2026-12-13】此前留空会退回 api-key，而 save 层把这个值写进
// 每一份 mihomo.yaml 的 provider 直链 —— 拿到任意一条订阅链接即拿到
// /api 的全部管理权限。现在未配置时返回空串：由 app 层的 ensureCredentials
// 在启动与热重载时自动生成并写回配置，空值期间订阅端点按「凭据未配置」
// 失败关闭（503），不做任何静默降级。
func SubscriptionToken() string {
	if GlobalConfig == nil {
		return ""
	}
	return strings.TrimSpace(GlobalConfig.SubscriptionKey)
}

// IsSubscriptionOnlyKey 判断某个 key 是否只被授权用于订阅。
//
// 用于 /api 管理中间件的拒绝分支：若用户把同一串值同时写进
// api-key 与 subscription-key，这里返回 false（它是管理凭据，
// 用户显式选择了两者等同，不再强行拆分）。
// 只有「subscription-key 与 api-key 不同」时才认定它低权限。
func IsSubscriptionOnlyKey(key string) bool {
	if GlobalConfig == nil || key == "" {
		return false
	}
	sub := strings.TrimSpace(GlobalConfig.SubscriptionKey)
	if sub == "" {
		return false
	}
	return sub == key && strings.TrimSpace(GlobalConfig.APIKey) != sub
}

// 规则集预设标识符定义
const (
	RulePresetProFull    = "pro_full"    // 默认完整规则模板 (PRO 全量，126 策略组 + 流媒体 + AI 全分流)
	RulePresetProLite    = "pro_lite"    // 精简规则模板 (PRO-Lite 核心轻量)
	RulePresetACL4SSR    = "acl4ssr"     // 经典 ACL4SSR 在线全量规则集
	RulePresetDirectPure = "direct_pure" // 纯节点直通 (仅节点列表，不带策略组)
	RulePresetCustom     = "custom"      // 自定义外部/内部链接 (使用 OverwriteURL)

	// 以下为 2026-12-13 新增：骨架 + 规则包的组合预设。
	// 三者共用 Mihomo-Base.yaml 骨架（端口/DNS/TUN/策略组），
	// 只替换 rule-providers 与 rules 两段，因此新增一套只需加一个规则包文件。
	RulePresetMRS     = "mrs"     // 官方 MRS 规则集（MetaCubeX meta-rules-dat，二进制格式，加载最快）
	RulePresetSukka   = "sukka"   // SukkA ruleset（质量最高，但仅有 text 格式，无 MRS）
	RulePresetMinimal = "minimal" // 极简：零第三方依赖，只用内置 GEOIP/GEOSITE
)

// IsRulePackPreset 判断预设是否走「骨架 + 规则包」的新路径。
func IsRulePackPreset(preset string) bool {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case RulePresetMRS, RulePresetSukka, RulePresetMinimal:
		return true
	}
	return false
}

// GroupDefaultTimeout 是组级测活连接超时的默认值（毫秒）。
// 组级 timeout <= 0 时统一取该值；全局 Config.Timeout 已废弃，不再参与计算。
const GroupDefaultTimeout = 8000

// GroupConfig 代表用户在 config.yaml 的 groups 节点下定义的单组配置
type GroupConfig struct {
	Name               string   `json:"name" yaml:"name"`
	Remark             string   `json:"remark" yaml:"remark"`
	Enabled            *bool    `json:"enabled" yaml:"enabled"`
	CheckAlive         *bool    `json:"check_alive" yaml:"check-alive"`
	CheckSpeed         *bool    `json:"check_speed" yaml:"check-speed"`
	MinSpeed           *int     `json:"min_speed" yaml:"min-speed"`
	MediaCheck         *bool    `json:"media_check" yaml:"media-check"`
	EnhancedTag        *bool    `json:"enhanced_tag" yaml:"enhanced-tag"`
	NodePrefix         *string  `json:"node_prefix" yaml:"node-prefix"`
	Suffix             *string  `json:"suffix" yaml:"suffix"`
	// UnifyName 统一命名：开启后同组所有节点都用同一个基础名（取 node-prefix 或组名），
	// 由 RenameDuplicateNodes 自动追加 -1 / -2 序号。
	// 与 NodePrefix 的区别：前缀只是加在 Rname(国家,角标) 前面，
	// 统一命名则完全丢弃国家/角标，得到 mtf-1、mtf-2 这种整齐的名字。
	UnifyName *bool `json:"unify_name" yaml:"unify-name"`
	ISPCheck           *bool    `json:"isp_check" yaml:"isp-check"`
	// ISPMode 组级 ISP 检测模式覆盖（auto/local/off），留空继承全局。
	ISPMode *string `json:"isp_mode" yaml:"isp-mode"`
	DropOnFail         *bool    `json:"drop_on_fail" yaml:"drop-on-fail"`
	RulePreset         string   `json:"rule_preset" yaml:"rule-preset"`
	OverwriteURL       string   `json:"overwrite_url" yaml:"overwrite-url"`
	Timeout            int      `json:"timeout" yaml:"timeout"`
	// DownloadTimeout 与 MediaCheckTimeout 是组级覆盖项。
	// 全局 Config 里已有同名字段；这里用指针三态：nil 继承全局，
	// 显式 0 表示「用 0」（即不额外等待），组级值有意覆盖时才生效。
	DownloadTimeout    *int     `json:"download_timeout" yaml:"download-timeout"`
	MediaCheckTimeout  *int     `json:"media_check_timeout" yaml:"media-check-timeout"`
	URLs               []string `json:"urls" yaml:"urls"`
	Proxy              string   `json:"proxy" yaml:"proxy"`
	FetchProxy         string   `json:"fetch_proxy" yaml:"fetch-proxy"`
	FilterProtocols    []string `json:"filter_protocols" yaml:"filter-protocols"`
	SuccessLimit       *int32   `json:"success_limit" yaml:"success-limit"`
	DownloadMB         *int     `json:"download_mb" yaml:"download-mb"`
	Priority           int      `json:"priority" yaml:"priority,omitempty"`
}

// ResolvedGroupConfig 级联继承全局配置后的最终可执行组配置
type ResolvedGroupConfig struct {
	Name               string
	Remark             string
	Enabled            bool
	CheckAlive         bool
	CheckSpeed         bool
	MinSpeed           int
	MediaCheck         bool
	EnhancedTag        bool
	DropOnFail         bool
	RulePreset         string
	OverwriteURL       string
	Timeout            int
	URLs               []string
	Proxy              string
	FetchProxy         string
	FilterProtocols    []string
	SuccessLimit       int32
	DownloadMB         int
	// 组级继承的全局超时（秒）。与 DownloadMB 同口径：组级非 nil 即采纳。
	DownloadTimeout    int
	MediaCheckTimeout  int
	Priority           int

	// 组级继承的全局字段（检测层参数化所需）
	SpeedTestURL string
	Platforms    []string
	NodePrefix   string
	Suffix       string
	UnifyName    bool
	ISPCheck     bool
	// ISPMode 生效的 ISP 检测模式（auto/local/off），组级可覆盖全局。
	ISPMode string
}

// MatchesProtocol 检查指定协议是否属于本组配置过滤排除的协议
func (r ResolvedGroupConfig) MatchesProtocol(protocol string) bool {
	proto := strings.ToLower(strings.TrimSpace(protocol))
	for _, fp := range r.FilterProtocols {
		if strings.ToLower(strings.TrimSpace(fp)) == proto {
			return true
		}
	}
	return false
}

// ResolveGroup 将单组配置与全局配置级联合并
func ResolveGroup(g GroupConfig, global Config) ResolvedGroupConfig {
	enabled := true
	if g.Enabled != nil {
		enabled = *g.Enabled
	}
	proxy := strings.TrimSpace(g.Proxy)
	// 拉取代理（fetch-proxy）与检测代理（proxy）相互独立：
	// 组内显式配置优先，未配置时回退全局 system-proxy，保持旧行为不变。
	fetchProxy := strings.TrimSpace(g.FetchProxy)
	if fetchProxy == "" {
		fetchProxy = strings.TrimSpace(global.SystemProxy)
	}
	filterProtocols := []string{"http"} // 默认过滤 http 协议
	if g.FilterProtocols != nil {
		filterProtocols = g.FilterProtocols
	}

	rulePreset := strings.TrimSpace(g.RulePreset)
	if rulePreset == "" {
		rulePreset = RulePresetACL4SSR // 默认使用 ACL4SSR 经典分流（与首尔部署一致）
	}

	res := ResolvedGroupConfig{
		Name:            g.Name,
		Remark:          g.Remark,
		Enabled:         enabled,
		CheckAlive:      true,
		CheckSpeed:      global.SpeedTestURL != "",
		MinSpeed:        global.MinSpeed,
		MediaCheck:      global.MediaCheck,
		Priority:        g.Priority,
		EnhancedTag:     global.EnhancedTag,
		DropOnFail:      true,
		RulePreset:      rulePreset,
		OverwriteURL:    g.OverwriteURL,
		Timeout:         GroupDefaultTimeout,
		URLs:            g.URLs,
		Proxy:           proxy,
		FetchProxy:      fetchProxy,
		FilterProtocols: filterProtocols,
		// 组级继承的全局字段（检测层参数化所需）
		SpeedTestURL: global.SpeedTestURL,
		Platforms:    global.Platforms,
		NodePrefix:   global.NodePrefix,
		Suffix:       global.Suffix,
		UnifyName:    global.UnifyName,
		ISPCheck:     global.ISPCheck,
		ISPMode:      global.ISPMode,
	}

	if g.CheckAlive != nil {
		res.CheckAlive = *g.CheckAlive
	}
	if g.CheckSpeed != nil {
		res.CheckSpeed = *g.CheckSpeed
	}
	if g.MinSpeed != nil {
		res.MinSpeed = *g.MinSpeed
	}
	if g.MediaCheck != nil {
		res.MediaCheck = *g.MediaCheck
	}
	if g.EnhancedTag != nil {
		res.EnhancedTag = *g.EnhancedTag
	}
	if g.NodePrefix != nil {
		res.NodePrefix = *g.NodePrefix
	}
	if g.Suffix != nil {
		res.Suffix = *g.Suffix
	}
	if g.UnifyName != nil {
		res.UnifyName = *g.UnifyName
	}
	if g.ISPCheck != nil {
		res.ISPCheck = *g.ISPCheck
	}
	// 组级 isp-mode：非 nil 即采纳（与同函数其它三态字段口径一致），
	// 空串仍视作「继承全局」，避免 yaml 里写 `isp-mode: ""` 把模式悄悄清空。
	if g.ISPMode != nil && strings.TrimSpace(*g.ISPMode) != "" {
		res.ISPMode = strings.TrimSpace(*g.ISPMode)
	}
	if g.DropOnFail != nil {
		res.DropOnFail = *g.DropOnFail
	}
	if g.Timeout > 0 {
		res.Timeout = g.Timeout
	}
	res.SuccessLimit = global.SuccessLimit
	if g.SuccessLimit != nil {
		res.SuccessLimit = *g.SuccessLimit
	}
	res.DownloadMB = global.DownloadMB
	// 【修复 2026-11-30】与同函数其它三态字段口径统一：非 nil 即采纳，显式 0 生效。
	//
	// 此前写的是 `if g.DownloadMB != nil && *g.DownloadMB > 0`，
	// 于是组级 `download-mb: 0`（意图「本组不限制下载量」）被静默丢弃、回落全局值，
	// 而同一函数里的 min-speed / success-limit / check-speed 等全部用 `!= nil` 三态
	// （显式 0 生效）。同一份配置里两种语义并存，用户无法通过组级关闭下载限制。
	if g.DownloadMB != nil {
		res.DownloadMB = *g.DownloadMB
	}

	// 两个超时同样是三态：nil 继承全局，显式值（含 0）生效。
	res.DownloadTimeout = global.DownloadTimeout
	if g.DownloadTimeout != nil {
		res.DownloadTimeout = *g.DownloadTimeout
	}
	res.MediaCheckTimeout = global.MediaCheckTimeout
	if g.MediaCheckTimeout != nil {
		res.MediaCheckTimeout = *g.MediaCheckTimeout
	}

	// 测速地址为空时必须关闭测速，否则测速环节会构造空 URL 请求并必然失败。
	// 放在所有组级覆盖之后，确保无论哪一层把 check-speed 打开，都会被这条约束兜住：
	// 没有可用的测速目标，测速就无从谈起，开着只会把本来可用的节点判成 speed_fail。
	if strings.TrimSpace(res.SpeedTestURL) == "" {
		res.CheckSpeed = false
	}

	return res
}

// ResolveAllGroups 解析全局配置并导出所有生效的组配置
func ResolveAllGroups(global Config) []ResolvedGroupConfig {
	if len(global.Groups) == 0 {
		cleanUrls := filterCleanUrls(global.SubUrls)
		return []ResolvedGroupConfig{
			{
				Name:               "default",
				Remark:             "默认组",
				Enabled:            true, // 必须显式写：布尔零值是 false，app/app.go 会跳过禁用组
				CheckAlive:         true,
				// 与 ResolveGroup 保持一致：测速地址为空时不得开启测速，
				// 否则测速环节会构造空 URL 请求并必然失败，把可用节点全判成 speed_fail。
				CheckSpeed:         strings.TrimSpace(global.SpeedTestURL) != "",
				MinSpeed:           global.MinSpeed,
				Timeout:            GroupDefaultTimeout,
				DropOnFail:         true,
				MediaCheck:         global.MediaCheck,
				EnhancedTag:        global.EnhancedTag,
				RulePreset:         RulePresetACL4SSR,
				OverwriteURL:       "",
				URLs:               cleanUrls,
				Proxy:              "",
				FetchProxy:         global.SystemProxy,
				FilterProtocols:    []string{"http"},
				SuccessLimit:       global.SuccessLimit,
				DownloadMB:         global.DownloadMB,
				DownloadTimeout:    global.DownloadTimeout,
				MediaCheckTimeout:  global.MediaCheckTimeout,
				// 组级继承（default 组等价于全局配置）
				SpeedTestURL: global.SpeedTestURL,
				Platforms:    global.Platforms,
				NodePrefix:   global.NodePrefix,
				Suffix:       global.Suffix,
				UnifyName:    global.UnifyName,
				ISPCheck:     global.ISPCheck,
			},
		}
	}

	res := make([]ResolvedGroupConfig, 0, len(global.Groups))
	for _, g := range global.Groups {
		res = append(res, ResolveGroup(g, global))
	}
	sortResolvedGroups(res)
	return res
}

// sortResolvedGroups 按 Priority 升序稳定排序（priority 相同保持配置声明顺序）。
func sortResolvedGroups(groups []ResolvedGroupConfig) {
	sort.SliceStable(groups, func(i, j int) bool {
		return groups[i].Priority < groups[j].Priority
	})
}


func filterCleanUrls(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		s := strings.TrimSpace(u)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// FindGroupByTagOrURL 在所有有效分组中匹配所属组，若未匹配则返回全局默认组配置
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
	return ResolveGroup(GroupConfig{}, cfg)
}


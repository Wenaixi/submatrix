package config

import (
	"fmt"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// DefaultListenPort 是监听端口缺省值（纯数字，不含冒号），与 config.Config 默认值一致。
const DefaultListenPort = "8199"

// ParseListenPort 严格解析 listen-port：接受 "8199"、":8199"、"host:8199"
// （含 IPv6 方括号形态），端口必须是 1-65535 的十进制整数，返回纯端口号。
// 校验层（subctl collectProblems）与运行期（ListenPortNumber）共用此判据，
// 避免 ":70000" 通过校验却在运行期静默回落到默认端口。
func ParseListenPort(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("listen-port 为空")
	}
	port := s
	if strings.HasPrefix(s, ":") {
		port = s[1:]
	} else if _, p, err := net.SplitHostPort(s); err == nil {
		port = p
	} else if strings.Contains(s, ":") {
		return "", fmt.Errorf("listen-port 不是合法的 host:port 写法: %s", s)
	}
	if port == "" || strings.TrimLeft(port, "0123456789") != "" {
		return "", fmt.Errorf("listen-port 端口必须是 1-65535 的整数: %s", s)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("listen-port 端口必须是 1-65535 的整数: %s", s)
	}
	return port, nil
}

// ListenPortNumber 从 listen-port 配置值中提取纯端口号。
// 兼容 ":8199"、"8199"、"0.0.0.0:8199"、"127.0.0.1:8199" 等写法；
// 无法解析时回退 DefaultListenPort，保证调用方永远拿到可拼接的端口。
func ListenPortNumber(raw string) string {
	if port, err := ParseListenPort(raw); err == nil {
		return port
	}
	return DefaultListenPort
}

// IsLoopbackBaseURL 判断基准地址是否指向本机（回环 / 未指定 / localhost 字面量）。
//
// 纯文本判定，绝不做 DNS 解析：解析失败时把公网地址误判成本机会让自拉回退
// 指向错误目标，而离线环境下 DNS 本来就不可靠。
func IsLoopbackBaseURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	host := s
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		if u.Hostname() == "" {
			// 形如 http://:8199：有 authority 但主机为空。
			// 空主机在拨号语义下就是本机，与回环同判。
			return true
		}
		host = u.Hostname()
	} else if h, _, err := net.SplitHostPort(s); err == nil {
		host = h
	}
	// 去方括号后交给全仓唯一实现：兼容 inet_aton 点分写法
	// （127.1、0177.0.0.1、0x7f.1、2130706433）与尾点写法。
	return IsLoopbackHostLiteral(strings.Trim(host, "[]"))
}

// ValidatePublicBaseURL 校验 public-url 配置值，空值合法（表示未配置）。
//
// 非空时要求：http(s) 绝对地址、host 非空、无 userinfo、不含空白/引号/#
// /?/反斜杠等会破坏 YAML/URL 拼接的字符，且**不带路径前缀**。
//
// 为什么拒绝 path 前缀（save-converter-07 裁决）：provider 直链、分享与
// 导出链接、组间引用都由基址拼 /group/... 生成，反代若不剥前缀这些地址
// 必然 401；剥不剥前缀取决于部署形态，程序不能猜，因此明确不支持前缀，
// 在保存入口就给出清晰错误，而不是运行期静默失效。
//
// 与 ValidPublicBaseURL 的区别只有空值：本函数把空值当「未配置」放行，
// 供保存入口校验可选字段；ExternalBaseURL 还需要一个可用的地址，
// 因此仍用布尔版（空值算不可用）。
func ValidatePublicBaseURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '"' || r == '\'' || r == '#' || r == '?' || r == '\\' {
			return fmt.Errorf("public-url 含非法字符（空白、引号、#、?、反斜杠）: %s", s)
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("public-url 不是合法 URL: %s", s)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("public-url 必须以 http:// 或 https:// 开头: %s", s)
	}
	// 必须看 Hostname 而不是 Host：http://:8199 的 Host 是 ":8199"（非空），
	// 但主机名其实是空的，拼出的直链指不到任何主机。
	if u.Hostname() == "" {
		return fmt.Errorf("public-url 缺少主机名: %s", s)
	}
	// userinfo 会让直链变成带凭据的 URL，且 provider 拉取时无人填写，拒掉更安全
	if u.User != nil {
		return fmt.Errorf("public-url 不能包含用户名或密码: %s", s)
	}
	// 端口：url.Parse 只要求端口是数字，不校验范围（:99999、:0 都能解析），
	// 越界端口会一路写进客户端直链，客户端必然连不上。判据与 ParseListenPort 一致。
	// 显式空端口（http://host:）同样拒绝：它会被当作默认端口拨号，与实际服务不符。
	if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("public-url 端口为空: %s", s)
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("public-url 端口必须是 1-65535 的整数: %s", s)
		}
	}
	// 根路径（空或单个 /）允许；任何更深路径都拒绝。
	// 用 EscapedPath 而非 Path：%2F 这类编码路径解码后可能看似根路径。
	if p := strings.Trim(u.EscapedPath(), "/"); p != "" {
		return fmt.Errorf("public-url 不支持路径前缀（只能是协议+主机+端口，可带尾部 /）: %s", s)
	}
	return nil
}

// ValidPublicBaseURL 判断 public-url 能否作为对外分发的基准地址：
// 非空且通过 ValidatePublicBaseURL 的全部检查。
//
// 这是全仓唯一口径：ExternalBaseURL 用它把关，save 层拼 provider 直链与
// 网关/导出/分享/组间引用都经 ExternalBaseURL 收敛，不再各写一份。
func ValidPublicBaseURL(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	return ValidatePublicBaseURL(raw) == nil
}

// ExternalBaseURL 返回可对外分发的基准地址（无尾部斜杠）。
//
// ok=false 表示「没有可用的外部地址」：未配置、显式配置成回环/本机字面量，
// 或字符集/scheme/host 不合规（含引号、空格、空 host 等会破坏客户端 YAML 的写法）。
// 显式回环刻意等同未配置，而不是更糟的拒绝：调用方应回退 LocalBaseURL
// 或按请求推导，让「想配公网却填了 127.0.0.1」的误配仍能自拉跑通并有警告。
func ExternalBaseURL() (string, bool) {
	raw := strings.TrimSpace(Current().PublicURL)
	if !ValidPublicBaseURL(raw) || IsLoopbackBaseURL(raw) {
		return "", false
	}
	return strings.TrimRight(raw, "/"), true
}

// LocalBaseURL 返回后台自拉本机订阅时使用的基准地址（无尾部斜杠）。
// 供 public-url 未配置时的组间引用回退，以及本地导入场景的 provider 直链兜底。
func LocalBaseURL() string {
	port := ListenPortNumber(Current().ListenPort)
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
	return strings.TrimSpace(Current().SubscriptionKey)
}

// IsSubscriptionOnlyKey 判断某个 key 是否只被授权用于订阅。
//
// 用于 /api 管理中间件的拒绝分支：若用户把同一串值同时写进
// api-key 与 subscription-key，这里返回 false，等值期间不授予任何管理权限。
// 注意等值只是「尚未拆分」的瞬时状态：app 层的 ensureCredentials 会在启动与
// 热重载时把等值配置拆成两个不同凭据并写回磁盘（见 app/server.go 的
// ensureSubscriptionKey），不会永久保持等同。
// 只有「subscription-key 与 api-key 不同」时才认定它低权限。
func IsSubscriptionOnlyKey(key string) bool {
	if key == "" {
		return false
	}
	cfg := Current()
	sub := strings.TrimSpace(cfg.SubscriptionKey)
	if sub == "" {
		return false
	}
	return sub == key && strings.TrimSpace(cfg.APIKey) != sub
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

// DefaultRulePreset 是 rule-preset 缺省值，全仓唯一出处：ResolveGroup、
// ResolveAllGroups 与 subctl 展示共用它，禁止再手写字面量各说各话。
//
// 2026-12-27 由 acl4ssr 改为 mrs：acl4ssr 把 GoogleCN 直连排在 AI 规则之前，
// www.gstatic.com / fonts.gstatic.com / update.googleapis.com 被提前直连，
// 导致 AI Studio 页面框架出来了但资源全挂；且它把 GitHub/Steam 混进中文组。
// mrs 是骨架 + 规则包，AI 专项排在通用 google 与直连之前，品牌组各自独立。
//
// 显式写了 acl4ssr 的老配置不受影响（EffectiveRulePreset 只对空值回落）。
const DefaultRulePreset = RulePresetMRS

// EffectiveRulePreset 返回 preset 的生效值：去空白转小写，空值回落 DefaultRulePreset。
func EffectiveRulePreset(preset string) string {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		return DefaultRulePreset
	}
	return p
}

// 已知 ISP 检测模式（与 proxy 层 ISPModeOf 的三档口径一致；config 不能反向
// import proxy，故在此收敛名单供 validate/set 校验，空值视为未配置走默认）。
func KnownISPModes() []string { return []string{"auto", "local", "off"} }

// IsKnownISPMode 判断 isp-mode 是否合法（大小写/空白不敏感，空值视为合法）。
func IsKnownISPMode(mode string) bool {
	p := strings.ToLower(strings.TrimSpace(mode))
	if p == "" {
		return true
	}
	for _, k := range KnownISPModes() {
		if p == k {
			return true
		}
	}
	return false
}

// KnownProgressModes 返回合法 progress-mode 取值（空值视为未配置走默认）。
// 来源：check/progress.go 的 refresh() switch 只认 "stage"，其余（含空/auto）走 refreshDynamic。
func KnownProgressModes() []string { return []string{"auto", "stage"} }

// IsKnownProgressMode 判断 progress-mode 是否合法（大小写/空白不敏感，空值合法）。
func IsKnownProgressMode(mode string) bool {
	p := strings.ToLower(strings.TrimSpace(mode))
	if p == "" {
		return true
	}
	for _, k := range KnownProgressModes() {
		if p == k {
			return true
		}
	}
	return false
}

// KnownS3BucketLookups 返回合法 s3-bucket-lookup 取值（空值视为未配置走 auto）。
// 来源：save/method/minio.go 的 switch 只认 dns/path/auto，default 回落 auto。
func KnownS3BucketLookups() []string { return []string{"dns", "path", "auto"} }

// IsKnownS3BucketLookup 判断 s3-bucket-lookup 是否合法（大小写/空白不敏感，空值合法）。
func IsKnownS3BucketLookup(mode string) bool {
	p := strings.ToLower(strings.TrimSpace(mode))
	if p == "" {
		return true
	}
	for _, k := range KnownS3BucketLookups() {
		if p == k {
			return true
		}
	}
	return false
}

// KnownPlatforms 返回合法 platforms 元素全集。
// 来源：check/check.go 的 checkOnePlatform switch（真正执行检测的平台）与
// platformTagsFor switch（产出节点标签的平台）取并集，两处一致、无多余项。
func KnownPlatforms() []string {
	return []string{"x", "openai", "copilot", "netflix", "disney", "youtube", "gemini", "tiktok", "iprisk"}
}

// IsKnownPlatform 判断单个 platforms 元素是否合法（大小写/空白不敏感；空元素非法）。
func IsKnownPlatform(p string) bool {
	plat := strings.ToLower(strings.TrimSpace(p))
	if plat == "" {
		return false
	}
	for _, k := range KnownPlatforms() {
		if plat == k {
			return true
		}
	}
	return false
}

// NormalizeProgressMode 归一 progress-mode 为 canonical 小写（空值原样）。
// 消费端 switch 精确匹配小写：校验放行大小写变体后，不归一就会落进 default 分支。
func NormalizeProgressMode(mode string) string { return strings.ToLower(strings.TrimSpace(mode)) }

// NormalizeS3BucketLookup 归一 s3-bucket-lookup 为 canonical 小写（空值原样）。
func NormalizeS3BucketLookup(mode string) string { return strings.ToLower(strings.TrimSpace(mode)) }

// NormalizePlatforms 归一每个平台元素为 canonical 小写并去空白（nil 保持 nil）。
func NormalizePlatforms(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, p := range in {
		out[i] = strings.ToLower(strings.TrimSpace(p))
	}
	return out
}

// NormalizeISPMode 归一 isp-mode 为 canonical 小写（空值原样）。
// 消费端 ISPModeOf 已做 ToLower，但落盘归一后全局/组级两处口径一致。
func NormalizeISPMode(mode string) string { return strings.ToLower(strings.TrimSpace(mode)) }

// ValidateGlobalEnums 校验全局配置的枚举字段（isp-mode、progress-mode、
// s3-bucket-lookup、platforms、name-blocks），按固定顺序返回全部问题。
//
// WebUI 的整份 YAML 保存与 subctl 的 validate/set 共用这一份判据与文案，
// 避免保存入口漏检后运行期静默过滤/回落。前三个字符串枚举的空串、以及
// nil/空切片合法；name-blocks 的类型大小写严格（countryTag 属兼容白名单）。
func ValidateGlobalEnums(cfg Config) []string {
	var problems []string
	if !IsKnownISPMode(cfg.ISPMode) {
		problems = append(problems, fmt.Sprintf("全局 isp-mode 未知: %s（合法值: %s）", cfg.ISPMode, strings.Join(KnownISPModes(), ", ")))
	}
	if !IsKnownProgressMode(cfg.ProgressMode) {
		problems = append(problems, fmt.Sprintf("全局 progress-mode 未知: %s（合法值: %s）", cfg.ProgressMode, strings.Join(KnownProgressModes(), ", ")))
	}
	if !IsKnownS3BucketLookup(cfg.S3BucketLookup) {
		problems = append(problems, fmt.Sprintf("全局 s3-bucket-lookup 未知: %s（合法值: %s）", cfg.S3BucketLookup, strings.Join(KnownS3BucketLookups(), ", ")))
	}
	for _, p := range cfg.Platforms {
		if !IsKnownPlatform(p) {
			problems = append(problems, fmt.Sprintf("全局 platforms 未知平台: %s（合法值: %s）", p, strings.Join(KnownPlatforms(), ", ")))
		}
	}
	for _, b := range cfg.NameBlocks {
		if !IsKnownNameBlockType(b.Type) {
			problems = append(problems, fmt.Sprintf("全局 name-blocks 未知类型: %s（合法值: %s）", b.Type, strings.Join(KnownNameBlockTypes(), ", ")))
		}
	}
	return problems
}

// KnownRulePresets 返回合法 rule-preset 取值全集（空值不算，保存时回退默认）。
func KnownRulePresets() []string {
	return []string{
		RulePresetProFull, RulePresetProLite, RulePresetACL4SSR,
		RulePresetDirectPure, RulePresetCustom,
		RulePresetMRS, RulePresetSukka, RulePresetMinimal,
	}
}

// IsKnownRulePreset 判断预设标识是否合法（大小写/空白不敏感；空值视为合法，走默认回退）。
func IsKnownRulePreset(preset string) bool {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		return true
	}
	for _, k := range KnownRulePresets() {
		if p == k {
			return true
		}
	}
	return false
}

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

// 三个探测参数的默认值。
//
// 它们取代了原先「组级留空就回落到全局 Config」的语义：全局那份在组抽屉里
// 不可见，用户无法判断自己填的值最终会不会被覆盖。现在每个组只有
// 「组级值」与「这里的默认值」两层，看到什么就是什么。
//
// 流量上限的 0 是有效语义（不限制，speed.go 的 networkLimitedReader 对 0 不限速）；
// 两个超时的 0 不是有效语义（会立刻超时把所有节点判失败），故回落判据不同。
const (
	GroupDefaultDownloadTimeout   = 10 // 测速下载超时（秒）
	GroupDefaultMediaCheckTimeout = 10 // 流媒体检测超时（秒）
	GroupDefaultDownloadMB        = 0  // 单节点测速流量上限（MB），0 = 不限制
)

// 节点名块类型。节点名不再由「统一命名 / 增强角标 / 前缀」三选一的 switch
// 决定形态，而是由一串有序的块拼出来：块放在哪，它的产物就落在名的哪个位置，
// 序号（index）也不例外——这正是旧实现把序号补在整串标签之后、
// 产出 mtf|免费A-1 而不是 mtf-1|免费A 的根因。
const (
	NameBlockCountry = "country" // 国旗 + 国家中文名，如 🇭🇰 香港
	// NameBlockCountryTag 是旧版独立角标块（如 HK² / HK¹⁺）。
	// 现在角标并入 country 块：遇到该类型时归一为 EnhancedTag=true 并移除本块，
	// 保留常量只为兼容读取旧配置与校验入口。
	NameBlockCountryTag = "countryTag"
	NameBlockGroupName  = "groupName" // 组名（grp.Name）
	NameBlockRawName    = "rawName"   // 机场原始名（raw_name）
	NameBlockSpeed      = "speed"     // 测速结果，如 1.2MB/s
	// NameBlockPlatform 是旧版聚合平台块：按全局 platforms 清单在一个位置输出全部标签。
	// 与厂商块（platform-<厂商>）同时出现时会被归一移除，仅剩聚合块时保持旧语义。
	NameBlockPlatform = "platform"
	NameBlockISP      = "isp"    // 出口 ISP 类型，如家宽 / 机房
	NameBlockIndex    = "index"  // 去重序号，由 save 层按块位置填入
	NameBlockCustom   = "custom" // 用户自定义文本（Text 字段）
)

// DefaultNameSeparator 是块之间的默认分隔符。
const DefaultNameSeparator = "|"

// platformBlockPrefix 是厂商独立平台块类型的前缀：platform-<厂商>。
const platformBlockPrefix = "platform-"

// PlatformNameBlockType 返回某检测厂商对应的独立块类型（如 platform-openai）。
// 每个厂商块同时承担两件事：在名字的该位置输出该厂商标签，并让该组只检测块内列出的厂商。
func PlatformNameBlockType(platform string) string {
	return platformBlockPrefix + strings.ToLower(strings.TrimSpace(platform))
}

// NameBlockPlatformVendor 判断块类型是否为某厂商的独立平台块，并返回厂商名。
func NameBlockPlatformVendor(blockType string) (string, bool) {
	t := strings.TrimSpace(blockType)
	if !strings.HasPrefix(t, platformBlockPrefix) {
		return "", false
	}
	vendor := strings.TrimPrefix(t, platformBlockPrefix)
	if !IsKnownPlatform(vendor) {
		return "", false
	}
	return vendor, true
}

// knownNameBlockTypes 是块类型全集的包级不可变缓存。
// sync.OnceValue 保证只构建一次且并发安全；返回值只读，任何调用方都不得修改。
var knownNameBlockTypes = sync.OnceValue(func() []string {
	platforms := KnownPlatforms()
	out := make([]string, 0, 9+len(platforms))
	out = append(out,
		NameBlockCountry, NameBlockCountryTag, NameBlockGroupName, NameBlockRawName,
		NameBlockSpeed, NameBlockPlatform, NameBlockISP, NameBlockIndex, NameBlockCustom,
	)
	for _, p := range platforms {
		out = append(out, PlatformNameBlockType(p))
	}
	return out
})

// KnownNameBlockTypes 返回合法块类型全集。
// 每次返回独立副本：调用方可自由修改，不会污染内部缓存。
func KnownNameBlockTypes() []string {
	return slices.Clone(knownNameBlockTypes())
}

// IsKnownNameBlockType 判断块类型是否合法。
// 这是命名热路径，直接读不可变缓存，不产生分配。
func IsKnownNameBlockType(t string) bool {
	for _, k := range knownNameBlockTypes() {
		if t == k {
			return true
		}
	}
	return false
}

// NormalizeNameBlocks 把块列表归一为当前语义：
//   - 旧 countryTag 块移除，并报告 legacyCountryTag=true（调用方据此启用 EnhancedTag）；
//   - 未知类型丢弃；
//   - 同一厂商块重复出现时只保留第一个；
//   - 只要存在厂商独立块，就移除旧聚合 platform 块，并把 vendors 按首次出现顺序返回；
//   - 只有旧聚合块时保留它，vendors 为空（继续使用全局 platforms 清单）。
//
// nil 输入保持 nil、显式空切片保持非 nil 空切片：三态（未配/显式空/有块）不能抹平。
func NormalizeNameBlocks(blocks []NameBlock) (out []NameBlock, vendors []string, legacyCountryTag bool) {
	if blocks == nil {
		return nil, nil, false
	}
	out = make([]NameBlock, 0, len(blocks))
	seenVendor := make(map[string]bool)
	hasVendor := false
	for _, b := range blocks {
		if b.Type == NameBlockCountryTag {
			legacyCountryTag = true
			continue
		}
		if vendor, ok := NameBlockPlatformVendor(b.Type); ok {
			hasVendor = true
			if seenVendor[vendor] {
				continue
			}
			seenVendor[vendor] = true
			vendors = append(vendors, vendor)
			out = append(out, b)
			continue
		}
		if !IsKnownNameBlockType(b.Type) {
			continue
		}
		out = append(out, b)
	}
	if !hasVendor {
		return out, nil, legacyCountryTag
	}
	// 有厂商独立块时，旧聚合块只会在同一位置重复输出全部平台标签，必须去掉。
	filtered := out[:0]
	for _, b := range out {
		if b.Type == NameBlockPlatform {
			continue
		}
		filtered = append(filtered, b)
	}
	out = filtered
	return out, vendors, legacyCountryTag
}

// NameIndexPlaceholder 是 index 块在拼装阶段的占位符。
//
// check 层不知道一个节点最终会排第几（那取决于整组有几个同形态节点，
// 且要在 save 层统一编号），所以这里先放占位符；
// save 层按「去掉占位符后的名字」分组，把占位符换成该组内递增的序号。
// 这样序号永远紧贴 index 块所在位置，而不是被追加到整串标签末尾。
//
// 用 NUL 包裹是为了任何真实节点名都不可能撞上它。
const NameIndexPlaceholder = "\x00index\x00"

// NameBlock 是节点名的一个组成部分。
type NameBlock struct {
	// Type 取值见上方 NameBlock* 常量；edit 层保留原样，未知类型在拼装时被跳过。
	Type string `json:"type" yaml:"type"`
	// Text 仅 custom 块使用，写什么就拼什么。
	Text string `json:"text,omitempty" yaml:"text,omitempty"`
}

// GroupConfig 代表用户在 config.yaml 的 groups 节点下定义的单组配置
type GroupConfig struct {
	Name        string  `json:"name" yaml:"name"`
	Remark      string  `json:"remark" yaml:"remark"`
	Enabled     *bool   `json:"enabled" yaml:"enabled"`
	CheckAlive  *bool   `json:"check_alive" yaml:"check-alive"`
	CheckSpeed  *bool   `json:"check_speed" yaml:"check-speed"`
	MinSpeed    *int    `json:"min_speed" yaml:"min-speed"`
	MediaCheck  *bool   `json:"media_check" yaml:"media-check"`
	EnhancedTag *bool   `json:"enhanced_tag" yaml:"enhanced-tag"`
	NodePrefix  *string `json:"node_prefix" yaml:"node-prefix"`
	Suffix      *string `json:"suffix" yaml:"suffix"`
	// UnifyName 统一命名：开启后同组所有节点都用同一个基础名（取 node-prefix 或组名），
	// 由 RenameDuplicateNodes 自动追加 -1 / -2 序号。
	// 与 NodePrefix 的区别：前缀只是加在 Rname(国家,角标) 前面，
	// 统一命名则完全丢弃国家/角标，得到 mtf-1、mtf-2 这种整齐的名字。
	UnifyName *bool `json:"unify_name" yaml:"unify-name"`
	ISPCheck  *bool `json:"isp_check" yaml:"isp-check"`
	// ISPMode 组级 ISP 检测模式覆盖（auto/local/off），留空继承全局。
	ISPMode      *string `json:"isp_mode" yaml:"isp-mode"`
	DropOnFail   *bool   `json:"drop_on_fail" yaml:"drop-on-fail"`
	RulePreset   string  `json:"rule_preset" yaml:"rule-preset"`
	OverwriteURL string  `json:"overwrite_url" yaml:"overwrite-url"`
	Timeout      int     `json:"timeout" yaml:"timeout"`
	// DownloadTimeout 与 MediaCheckTimeout 是组级覆盖项。
	// 全局 Config 里已有同名字段；这里用指针：显式 0 不是有效语义（立即超时会误判全节点失败），
	// 未配置/填 0/负数一律回落默认 10s，与 ResolveGroup 的 >0 判定同口径。
	DownloadTimeout   *int     `json:"download_timeout" yaml:"download-timeout"`
	MediaCheckTimeout *int     `json:"media_check_timeout" yaml:"media-check-timeout"`
	URLs              []string `json:"urls" yaml:"urls"`
	// LocalContent 本地导入文本：节点 URI 多行 / Base64 / 整份 YAML 混写。
	// 空 = 无本地来源；检测时与 URLs 一起喂给同一解析编排。
	LocalContent string `json:"local_content" yaml:"local-content"`
	Proxy        string `json:"proxy" yaml:"proxy"`
	// FetchProxy 三态：nil = 继承全局（走默认策略链）；
	// 非 nil（含空串）= 组级显式（空串表示强制直连，只认 "" 为直连，不走全局 system-proxy）。
	FetchProxy      *string  `json:"fetch_proxy" yaml:"fetch-proxy"`
	FilterProtocols []string `json:"filter_protocols" yaml:"filter-protocols"`
	SuccessLimit    *int32   `json:"success_limit" yaml:"success-limit"`
	DownloadMB      *int     `json:"download_mb" yaml:"download-mb"`
	// UseHistoryResult 决定本轮检测是否并入上一轮的历史节点池
	// （groups/<组名>/history.yaml）。三态：nil 用默认（开）、显式 false 关闭。
	//
	// 历史池里是「上一轮测过、有健康分但没出线」的节点：可能是那轮网络抖动、
	// 也可能只是速度略低于门槛。它们值得再给一次机会，所以默认开启。
	UseHistoryResult *bool `json:"use_history_result" yaml:"use-history-result"`
	Priority         int   `json:"priority" yaml:"priority,omitempty"`

	// NameBlocks 有序节点名块列表。留空（nil）表示继承全局配置；
	// 显式写成 `name-blocks: []` 表示本组不用块，回退旧命名规则。
	NameBlocks []NameBlock `json:"name_blocks" yaml:"name-blocks"`
	// Separator 块之间的分隔符，留空（nil）表示继承全局，默认 "|"。
	Separator *string `json:"separator" yaml:"separator"`
	// RuleOverrides 每组规则覆盖：providers 按名浅合并进预设的 rule-providers，
	// rules 非空整段替换预设 rules。两者皆空 = 用预设默认（nil 与显式空同口径）。
	RuleOverrides *RuleOverrides `json:"rule_overrides" yaml:"rule-overrides"`
}

// RuleOverrides 是每组规则覆盖的结构契约（spec 4.1 写死）：
//   - Providers: provider 名 → 部分字段，渲染时与预设同名条目浅合并
//     （只允许 type/behavior/format/url/interval/proxy/path/header 字段，
//     未知字段在装配期报错，不静默塞进产物）。
//   - Rules: 完整规则行列表，非空时整段替换预设 rules。
type RuleOverrides struct {
	Providers map[string]map[string]any `json:"providers" yaml:"providers"`
	Rules     []string                  `json:"rules" yaml:"rules"`
}

// EffectiveNameBlocks 返回本组实际生效的块列表。
// 静默过滤仅作运行时兜底（防拼装层空段）：入口校验（subctl set/validate、
// WebUI 保存）须先以 IsKnownNameBlockType 拦截未知类型，禁止坏值靠这里
// 被悄悄丢弃——兜底是最后防线，不是校验的替代。
// nil / 空列表都视为「没配块」——这与「配了但全是无效块」在拼装层是同一个结果，
// 调用方据此决定是否回退旧命名逻辑。
func (r ResolvedGroupConfig) EffectiveNameBlocks() []NameBlock {
	if len(r.NameBlocks) == 0 {
		return nil
	}
	// 只留下类型已知的块，避免未知类型在拼装层产生空段。
	// 全未知时返回 nil（走旧命名规则）：返回空非 nil 切片会让块模式写空名。
	valid := make([]NameBlock, 0, len(r.NameBlocks))
	for _, b := range r.NameBlocks {
		if b.Type == NameBlockCountryTag {
			continue
		}
		if IsKnownNameBlockType(b.Type) {
			valid = append(valid, b)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	return valid
}

// applyNameBlockSemantics 对已合并全局/组级覆盖的解析结果做块语义归一：
//   - 旧 countryTag 块 → EnhancedTag=true 并移除该块（角标作用到国家块）；
//   - 出现厂商独立块 → 检测平台清单 Platforms 收敛为块内厂商（按出现顺序）；
//     没有厂商块时保留继承来的 Platforms（旧聚合块或旧命名分支继续生效）。
//
// 唯一调用点是 ResolveGroup：默认组（无 groups 的兼容分支）也经由它解析，
// 因此检测层拿到的 Platforms 与命名层实际会输出的厂商块始终是同一份清单。
func applyNameBlockSemantics(res *ResolvedGroupConfig) {
	if res.NameBlocks == nil {
		return
	}
	out, vendors, legacyCountryTag := NormalizeNameBlocks(res.NameBlocks)
	if legacyCountryTag {
		res.EnhancedTag = true
	}
	if len(vendors) > 0 {
		res.Platforms = vendors
	} else if len(out) > 0 {
		// 块模式显式列表里既没有厂商块，也没有旧聚合 platform 块（例如用户删光了
		// 所有平台块）：本轮不检测任何平台。仅当列表为空（legacy 命名分支）或
		// 仍保留旧聚合块时，才继续使用全局 platforms 清单。
		hasAggregate := false
		for _, b := range out {
			if b.Type == NameBlockPlatform {
				hasAggregate = true
				break
			}
		}
		if !hasAggregate {
			res.Platforms = nil
		}
	}
	res.NameBlocks = out
}

// EffectiveSeparator 返回生效的块分隔符。
// 未显式配置（SeparatorExplicit=false）且值为空时取默认 "|"；
// 组级显式空串（SeparatorExplicit=true、Separator=""）表示不要分隔符，原样返回空串。
func (r ResolvedGroupConfig) EffectiveSeparator() string {
	if r.Separator == "" && !r.SeparatorExplicit {
		return DefaultNameSeparator
	}
	return r.Separator
}

// ResolvedGroupConfig 级联继承全局配置后的最终可执行组配置
type ResolvedGroupConfig struct {
	Name         string
	Remark       string
	Enabled      bool
	CheckAlive   bool
	CheckSpeed   bool
	MinSpeed     int
	MediaCheck   bool
	EnhancedTag  bool
	DropOnFail   bool
	RulePreset   string
	OverwriteURL string
	Timeout      int
	URLs         []string
	LocalContent string
	Proxy        string
	FetchProxy   string
	// FetchProxyExplicit 区分三态：true = 组级显式 fetch-proxy（只走该代理）；
	// false = 继承全局（走默认策略链含直连兜底）。显式空串时 FetchProxy="" 且 Explicit=true，
	// 表示强制直连（不走 system-proxy），与「未配置」严格区分。
	FetchProxyExplicit bool
	FilterProtocols    []string
	SuccessLimit       int32
	DownloadMB         int
	// 测速下载超时与流媒体检测超时的生效值（秒）。
	// 两者不再从全局配置派生，各自只有「组级配置」与「内置默认值」两层。
	DownloadTimeout   int
	MediaCheckTimeout int
	// UseHistoryResult 生效值：本轮是否并入上一轮的历史节点池。
	UseHistoryResult bool
	Priority         int

	// 组级继承的全局字段（检测层参数化所需）
	SpeedTestURL string
	Platforms    []string
	NodePrefix   string
	Suffix       string
	UnifyName    bool
	ISPCheck     bool
	// ISPMode 生效的 ISP 检测模式（auto/local/off），组级可覆盖全局。
	ISPMode string

	// NameBlocks 生效的节点名块列表（已做过类型过滤，空表示走旧命名规则）
	NameBlocks []NameBlock
	// Separator 生效的块分隔符
	Separator string
	// SeparatorExplicit 仿 FetchProxyExplicit：组级/全局显式配置过 separator 时为 true，
	// 显式空串据此不再被 EffectiveSeparator 压成默认 "|"。
	SeparatorExplicit bool
	// RuleOverrides 本组规则覆盖（nil = 用预设默认）
	RuleOverrides *RuleOverrides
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

// cloneAnyValue 递归深拷贝 any 值中的容器（map/slice/array/指针，不限层数）。
// RuleOverrides.Providers 的 value 含 headers 等嵌套结构，且可能携带
// []string / map[string]string / map[string][]string 等强类型容器；
// 用反射统一递归，保留 nil 与非 nil 空容器的区别（避免把显式空拷贝成 nil）。
func cloneAnyValue(v any) any {
	if v == nil {
		return nil
	}
	return cloneReflectValue(reflect.ValueOf(v)).Interface()
}

// cloneReflectValue 是 cloneAnyValue 的反射实现。
func cloneReflectValue(v reflect.Value) reflect.Value {
	if !v.IsValid() {
		return v
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(cloneReflectValue(v.Elem()))
		return out
	case reflect.Map:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), cloneReflectValue(iter.Value()))
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(cloneReflectValue(v.Index(i)))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(cloneReflectValue(v.Index(i)))
		}
		return out
	case reflect.Ptr:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(cloneReflectValue(v.Elem()))
		return out
	default:
		return v
	}
}

// cloneRuleOverrides 深拷贝规则覆盖：Providers 逐层递归拷贝、Rules 切片拷一份。
func cloneRuleOverrides(o *RuleOverrides) *RuleOverrides {
	if o == nil {
		return nil
	}
	out := &RuleOverrides{}
	if o.Rules != nil {
		out.Rules = make([]string, len(o.Rules))
		copy(out.Rules, o.Rules)
	}
	if o.Providers != nil {
		out.Providers = make(map[string]map[string]any, len(o.Providers))
		for name, fields := range o.Providers {
			if fields == nil {
				out.Providers[name] = nil
				continue
			}
			cp := make(map[string]any, len(fields))
			for k, v := range fields {
				cp[k] = cloneAnyValue(v)
			}
			out.Providers[name] = cp
		}
	}
	return out
}

// cloneStrings 拷一份字符串切片（nil 保持 nil，区分未配与显式空）。
func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// CloneResolved 对出口切片/指针做深拷贝后再返回：调用方改 URLs/FilterProtocols/
// Platforms/NameBlocks 元素或 RuleOverrides 内部 map 时，不回写 g/global。
// 同时归一枚举大小写：Platforms 每元素小写（消费端精确匹配），ISPMode 小写。
func (r ResolvedGroupConfig) CloneResolved() ResolvedGroupConfig {
	r.URLs = cloneStrings(r.URLs)
	r.FilterProtocols = cloneStrings(r.FilterProtocols)
	r.Platforms = NormalizePlatforms(r.Platforms)
	r.ISPMode = NormalizeISPMode(r.ISPMode)
	if r.NameBlocks != nil {
		blocks := make([]NameBlock, len(r.NameBlocks))
		copy(blocks, r.NameBlocks)
		r.NameBlocks = blocks
	}
	r.RuleOverrides = cloneRuleOverrides(r.RuleOverrides)
	return r
}

// ResolveGroup 将单组配置与全局配置级联合并
func ResolveGroup(g GroupConfig, global Config) ResolvedGroupConfig {
	enabled := true
	if g.Enabled != nil {
		enabled = *g.Enabled
	}
	proxy := strings.TrimSpace(g.Proxy)
	// 拉取代理（fetch-proxy）与检测代理（proxy）相互独立，三态区分：
	// 组级显式值只走该代理（含空串强制直连）；nil（未配置）则继承全局，走默认策略链（含直连兜底），
	// 不在这里提前压平为全局 system-proxy。
	fetchProxy := ""
	fetchProxyExplicit := false
	if g.FetchProxy != nil {
		fetchProxy = strings.TrimSpace(*g.FetchProxy)
		// 显式空串 = 强制直连的合法显式值，不得被判成「未配置」。
		fetchProxyExplicit = true
	}
	filterProtocols := []string{"http"} // 默认过滤 http 协议
	if g.FilterProtocols != nil {
		filterProtocols = g.FilterProtocols
	}

	rulePreset := EffectiveRulePreset(g.RulePreset)

	res := ResolvedGroupConfig{
		Name:               g.Name,
		Remark:             g.Remark,
		Enabled:            enabled,
		CheckAlive:         true,
		CheckSpeed:         global.SpeedTestURL != "",
		MinSpeed:           global.MinSpeed,
		MediaCheck:         global.MediaCheck,
		Priority:           g.Priority,
		EnhancedTag:        global.EnhancedTag,
		DropOnFail:         true,
		RulePreset:         rulePreset,
		OverwriteURL:       g.OverwriteURL,
		Timeout:            GroupDefaultTimeout,
		URLs:               g.URLs,
		LocalContent:       g.LocalContent,
		Proxy:              proxy,
		FetchProxy:         fetchProxy,
		FetchProxyExplicit: fetchProxyExplicit,
		FilterProtocols:    filterProtocols,
		// 组级继承的全局字段（检测层参数化所需）
		SpeedTestURL: global.SpeedTestURL,
		Platforms:    global.Platforms,
		NodePrefix:   global.NodePrefix,
		Suffix:       global.Suffix,
		UnifyName:    global.UnifyName,
		ISPCheck:     global.ISPCheck,
		ISPMode:      global.ISPMode,
		// 块列表走继承：全局配了就一直生效，组级可整体替换。
		// 全局 Separator 是普通 string，无从区分未配与显式空，沿用旧口径：
		// 空 = 未配走默认，非空原样继承；显式空只能由组级 *string 表达。
		NameBlocks:    global.NameBlocks,
		Separator:     global.Separator,
		RuleOverrides: g.RuleOverrides,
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
	// 组级 isp-mode：非 nil 即生效（与同函数其它三态字段口径一致）。
	// 显式空串归一为 ""，在消费端 ISPModeOf 口径下等同 auto（不是 off）；
	// nil 才表示「未配置、继承全局」。
	if g.ISPMode != nil {
		res.ISPMode = NormalizeISPMode(*g.ISPMode)
	}

	// 块列表：nil 才继承全局，显式空列表（[]NameBlock{}）表示本组不用块。
	// 用 len 判空会丢掉「显式清空」这一意图，用户无法通过组级配置退回旧命名规则。
	if g.NameBlocks != nil {
		res.NameBlocks = g.NameBlocks
	}
	if g.Separator != nil {
		res.Separator = *g.Separator
		res.SeparatorExplicit = true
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
	// 测速流量上限：组级非 nil 即采纳（显式 0 表示不限制，是有效值）。
	// 未配置时用内置默认值 0，不再从全局配置派生——全局那份在界面上看不到，
	// 保留它只会让「我明明填了 0 却还在限速」这类问题无从排查。
	res.DownloadMB = GroupDefaultDownloadMB
	if g.DownloadMB != nil {
		res.DownloadMB = *g.DownloadMB
	}

	// 两个超时：组级填正值即采纳；未配置、填 0 或填负数都回落默认（显式 0 不是有效语义）。
	// 超时的 0 不是有效语义（会立刻超时把所有节点判失败），因此这里与流量上限
	// 的「显式 0 生效」不同，必须按 > 0 判定。
	res.DownloadTimeout = GroupDefaultDownloadTimeout
	if g.DownloadTimeout != nil && *g.DownloadTimeout > 0 {
		res.DownloadTimeout = *g.DownloadTimeout
	}
	res.MediaCheckTimeout = GroupDefaultMediaCheckTimeout
	if g.MediaCheckTimeout != nil && *g.MediaCheckTimeout > 0 {
		res.MediaCheckTimeout = *g.MediaCheckTimeout
	}

	// 历史节点池默认开启：它让「上一轮只是抖动/略慢」的节点有机会复检，
	// 不并入的话每次检测都从订阅源重新开始，跨轮次的评分积累就白费了。
	res.UseHistoryResult = true
	if g.UseHistoryResult != nil {
		res.UseHistoryResult = *g.UseHistoryResult
	}

	// 测速地址为空时必须关闭测速，否则测速环节会构造空 URL 请求并必然失败。
	// 放在所有组级覆盖之后，确保无论哪一层把 check-speed 打开，都会被这条约束兜住：
	// 没有可用的测速目标，测速就无从谈起，开着只会把本来可用的节点判成 speed_fail。
	if strings.TrimSpace(res.SpeedTestURL) == "" {
		res.CheckSpeed = false
	}

	// 块语义归一放在所有组级覆盖之后，确保它看到的是最终生效的 EnhancedTag / 块列表。
	applyNameBlockSemantics(&res)

	return res.CloneResolved()
}

// ResolveAllGroups 解析全局配置并导出所有生效的组配置。
//
// 没有 groups 的老配置（只写了 sub-urls）也要有组可跑：这里造一个「默认组」，
// 走与普通组**同一个 ResolveGroup**。ResolveGroup 的「未配置就继承全局」语义
// 恰好就是默认组要的全部语义，不必再手写一份字段对照表。
//
// 此前这里是一份 31 个字段的 ResolvedGroupConfig 字面量（与 ResolveGroup 逐字
// 对应的手抄本）。两份实现行为等价，但每加一个组级字段都要记得改两处——
// 这正是本仓 NodeState 三份实现漂移过的同型风险。现在只有一份实现，
// 守卫见 config/resolve_all_groups_single_source_test.go。
func ResolveAllGroups(global Config) []ResolvedGroupConfig {
	if len(global.Groups) == 0 {
		return []ResolvedGroupConfig{ResolveGroup(GroupConfig{
			Name:   "default",
			Remark: "默认组",
			// 老配置的订阅源列表：空白条目在解析前过滤掉（历史行为）。
			URLs: filterCleanUrls(global.SubUrls),
		}, global)}
	}

	res := make([]ResolvedGroupConfig, 0, len(global.Groups))
	for _, g := range global.Groups {
		res = append(res, ResolveGroup(g, global))
	}
	sortResolvedGroups(res)
	return res
}

// EffectiveGroups 返回对外可见的生效组：显式 groups 交给 ResolveAllGroups 解析；
// 仅当没有 groups 且老配置 sub-urls 至少有一条非空条目时，返回合成的 default 组；
// 零配置（既无 groups 也无 sub-urls）返回空。
//
// 与 ResolveAllGroups 的差别只在零配置：检测与导出的既有兜底是「空配置也可能有
// 一个 default 组」（已被测试锁死），API 读取层则必须用本函数判断组是否存在——
// 否则未配置时会凭空冒出一个可以建分享、取统计的 default 组。
func EffectiveGroups(global Config) []ResolvedGroupConfig {
	if len(global.Groups) > 0 {
		return ResolveAllGroups(global)
	}
	if len(filterCleanUrls(global.SubUrls)) == 0 {
		return nil
	}
	return ResolveAllGroups(global)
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

var groupNamePatternConfig = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

var windowsReservedConfig = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// GroupArtifactRelPath 是全仓唯一的相对产物路径判定（PROXY-4 收敛）：
// 仅 /group/<组名>/(all|all-raw|mihomo).yaml，history 不算可引用产物路径
// （它含上游 sub_url，禁止对外分发，相对引用 history 在保存与运行时一致拒绝）。
// 可带可选 ?query 与 #fragment，与 appendSubscriptionToken 保留 fragment 对齐。
var GroupArtifactRelPath = regexp.MustCompile(`^/group/[A-Za-z0-9_-]+/(all|all-raw|mihomo)\.yaml([?#].*)?$`)

var groupArtifactRelConfig = GroupArtifactRelPath

// IsLoopbackLiteralURL 纯文本判断 URL 是否指向回环字面量，不做 DNS 解析（PROXY-4）。
// 主机字面量的唯一实现在 IsLoopbackHostLiteral（config/inet_aton.go）：
// localhost / 127.0.0.0/8 / ::1 / 0.0.0.0/::，含整数/十六进制/点分八进制与
// v4-mapped 形态。import 方向 config 被 utils/proxy 依赖，故判定落在 config，
// utils.IsLoopbackLiteralURL 与 proxy.isLoopbackIPLiteral 均转调此处同口径。
func IsLoopbackLiteralURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		if u2, err2 := url.Parse("http://" + raw); err2 == nil {
			u = u2
		} else {
			return false
		}
	}
	return IsLoopbackHostLiteral(u.Hostname())
}

// ValidateGroupName 校验组名：^[A-Za-z0-9_-]+$ 且非 Windows 保留名（CON/PRN/AUX/NUL/COM1-9/LPT1-9）。
func ValidateGroupName(name string) error {
	if name == "" {
		return fmt.Errorf("组名不能为空")
	}
	if !groupNamePatternConfig.MatchString(name) {
		return fmt.Errorf("组名只能包含字母、数字、下划线、连字符: %s", name)
	}
	if windowsReservedConfig[strings.ToUpper(name)] {
		return fmt.Errorf("组名不能使用 Windows 保留设备名: %s", name)
	}
	return nil
}

// ValidateSubURL 校验订阅地址：http/https 绝对地址，或 /group/<组名>/(all|all-raw|mihomo).yaml 相对形态。
// 与 app 层 isValidSubURL 口径一致；本地内容形态的校验由调用方另行处理。
func ValidateSubURL(raw string) error {
	u := strings.TrimSpace(raw)
	if u == "" {
		return fmt.Errorf("订阅 URL 为空")
	}
	if strings.HasPrefix(u, "/") {
		if groupArtifactRelConfig.MatchString(u) {
			return nil
		}
		return fmt.Errorf("组内引用只允许 /group/<组名>/(all|all-raw|mihomo).yaml 相对路径: %s", u)
	}
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		parsed, err := url.Parse(u)
		// Host 非空不代表有主机名：http://:8199/x 的 Host=":8199"、Hostname()=""，
		// Dial(":8199") 会落到本机。必须以 Hostname() 判空。
		if err != nil || parsed.Hostname() == "" {
			return fmt.Errorf("订阅 URL 缺少主机名: %s", u)
		}
		if IsLoopbackLiteralURL(u) {
			return fmt.Errorf("订阅 URL 不允许指向本机回环地址（组间引用请写相对路径 /group/<组名>/all.yaml）: %s", u)
		}
		return nil
	}
	return fmt.Errorf("订阅 URL 仅允许 http/https 或 /group/<组名>/<产物>.yaml 相对路径: %s", u)
}

// 【r8proxyconf-5 删除】FindGroupByTagOrURL 原未匹配回退到 priority 最高的真实组，
// 会把该组的检测代理/协议过滤套到无关订阅上（潜伏外溢）。其唯一调用点位于已
// 无调用者的旧全局入口死链上，当前不可达。已删除函数本身（及锁定回退语义的测试），
// 潜伏外溢随之解除；后续若需组归属判定，应直接按组名/URL 精确匹配并在未匹配时
// 返回空组（默认配置），不得回退真实组。

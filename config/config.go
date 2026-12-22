// Package config 解析配置文件
package config

import (
	_ "embed"
	"sync/atomic"
)

type SingBoxConfig struct {
	Version string `yaml:"version"`
	JSON    string `yaml:"json"`
	JS      string `yaml:"js"`
}

type ResolveDomainConfig struct {
	Enable      bool   `yaml:"enable"`
	Provider    string `yaml:"provider"`
	CustomURL   string `mapstructure:"custom-url" yaml:"custom-url"`
	Type        string `yaml:"type"`
	Cache       string `yaml:"cache"`
	CacheTTL    int    `yaml:"cache-ttl"`
	Edns        string `yaml:"edns"`
	Concurrency int    `yaml:"concurrency"`
	Timeout     int    `yaml:"timeout"`
}

// SubProcessConfig sub 订阅的操作配置。
type SubProcessConfig struct {
	// ResolveDomain DNS解析配置
	// NodeSplit=true 时自动隐式开启
	ResolveDomain ResolveDomainConfig `yaml:"resolve-domain"`

	// NodeSplit 开启节点裂变（将多 IP 展开为独立节点）
	// 为 true 时自动前置开启 ResolveDomain
	NodeSplit bool `yaml:"node-split"`

	// RegexFilterKeep true=保留匹配节点（白名单），false=丢弃匹配节点（黑名单）
	RegexFilterKeep bool `yaml:"regex-filter-keep"`

	// RegexFilter 正则筛选表达式列表，nil/空 = 不启用
	RegexFilter []string `yaml:"regex-filter"`

	// RegexSort 正则排序表达式列表（固定 asc），nil/空 = 不启用
	RegexSort []string `yaml:"regex-sort"`

	// SubInfo 注入订阅流量信息节点
	// - 已存在：仅保留，不覆盖用户对 content / arguments 的修改
	// - 不存在且为 true：注入默认脚本
	SubInfo bool `yaml:"sub-info"`
}

type Config struct {
	PrintProgress   bool   `yaml:"print-progress"`
	ProgressMode    string `yaml:"progress-mode"`
	Concurrent      int    `yaml:"concurrent"`
	AliveConcurrent int    `yaml:"alive-concurrent"`
	SpeedConcurrent int    `yaml:"speed-concurrent"`
	MediaConcurrent int    `yaml:"media-concurrent"`
	EnableIPv6      bool   `yaml:"ipv6"`
	// 节点检测自定义 DNS 配置
	NameServer            []string `yaml:"nameserver"`
	ProxyServerNameserver []string `yaml:"proxy-server-nameserver"`
	// 专用于解析节点域名的策略
	ProxyServerNameserverPolicy map[string]any `mapstructure:"proxy-server-nameserver-policy" yaml:"proxy-server-nameserver-policy" json:"proxy-server-nameserver-policy"`

	CheckInterval  int    `yaml:"check-interval"`
	CronExpression string `yaml:"cron-expression"`
	// Timeout 已废弃（v2026-11-21 起）：组级连接超时改由每组 timeout 控制，
	// 缺省取 config.GroupDefaultTimeout。字段保留仅为兼容旧配置与 YAML 解析，
	// 不再参与任何超时计算；请改用每个 group 的 timeout。
	Timeout              int     `yaml:"timeout"`
	SpeedTestURL         string  `yaml:"speed-test-url"`
	TotalSpeedLimit      int     `yaml:"total-speed-limit"`
	Threshold            float32 `yaml:"threshold"`
	GCThreshold          int64   `yaml:"gc-threshold"`
	MinSpeed             int     `yaml:"min-speed"`
	FilterRegex          string  `yaml:"filter-regex"`
	SaveMethod           string  `yaml:"save-method"`
	WebDAVURL            string  `yaml:"webdav-url"`
	WebDAVUsername       string  `yaml:"webdav-username"`
	WebDAVPassword       string  `yaml:"webdav-password"`
	GithubToken          string  `yaml:"github-token"`
	GithubGistID         string  `yaml:"github-gist-id"`
	GithubAPIMirror      string  `yaml:"github-api-mirror"`
	WorkerURL            string  `yaml:"worker-url"`
	WorkerToken          string  `yaml:"worker-token"`
	S3Endpoint           string  `yaml:"s3-endpoint"`
	S3AccessID           string  `yaml:"s3-access-id"`
	S3SecretKey          string  `yaml:"s3-secret-key"`
	S3Bucket             string  `yaml:"s3-bucket"`
	S3UseSSL             bool    `yaml:"s3-use-ssl"`
	S3BucketLookup       string  `yaml:"s3-bucket-lookup"`
	SubUrlsReTry         int     `yaml:"sub-urls-retry"`
	SubUrlsRetryInterval int     `yaml:"sub-urls-retry-interval"`
	SubUrlsTimeout       int     `yaml:"sub-urls-timeout"`
	SubUrlMaxSizeMB      int     `yaml:"sub-url-max-size-mb"`

	// AllowInsecureSubURL 允许订阅拉取跳过 TLS 证书校验（默认 false）。
	//
	// 订阅内容含节点凭据（uuid / password / psk）与拼在查询串里的订阅令牌。
	// 跳过校验后，公共 WiFi、企业透明代理、被劫持的 system-proxy 或
	// fetch-proxy 都能明文读取并篡改。仅自签证书或内网自建订阅源才显式开启。
	AllowInsecureSubURL bool `yaml:"allow-insecure-sub-url"`

	// SubsParseBatch 每批次发往去重队列的节点数
	// 生产者攒够该数量后整批发送，消费者逐批接收处理。
	// 在两次 FreeOSMemory 之间，流水线最多同时驻留 (并发数 + chanBuf) × batchSize 个节点。
	// 太小→channel 调度频繁；太大→流水线底座内存随之线性增大。
	// 默认 3000
	SubsParseBatch int `yaml:"subs-parse-batch"`

	// SubsDedupeBatch 消费者每处理多少节点触发一次 debug.FreeOSMemory()，控制内存归还 OS 的频率。
	// 越小→归还越频繁，峰值越低，GC 停顿越多；越大→峰值越高，停顿越少。
	// 默认 100000，建议范围 20000–500000。0 或负数视为默认值。
	SubsDedupeBatch int `yaml:"subs-dedupe-batch"`

	// MemoryLimitMB 设置 Go 运行时软内存上限（GOMEMLIMIT，单位 MB）。
	// 0 = 不显式配置，按以下优先级自动决定：
	//   Docker 容器：GOMEMLIMIT 环境变量 > cgroup 内存限制(打七五折)
	//   普通主机：系统物理内存打七五折
	MemoryLimitMB int `yaml:"memory-limit-mb"`

	// GCPercent 对应 Go 的 GOGC：堆允许长到存活对象的多少倍才触发下一次 GC，
	// 不是"空闲内存百分比"。值越小 GC 越频繁、内存峰值越低、CPU 开销略增。
	// 默认 70（Go 默认是 100）。<=0 时使用 Go 默认值 100。
	// 注意：真正防止 OOM 的是 MemoryLimitMB；这个只是日常情况下的内存/CPU 取舍旋钮。
	GCPercent int `yaml:"gc-percent"`

	NetGuard bool `yaml:"net-guard"`

	// AllowPrivateTargets 允许测活拨号到本机/内网/链路本地地址。
	//
	// 默认 false：节点列表来自外部订阅源，是不可信数据；放行等于把检测流程
	// 变成内网端口扫描器（server 指向 127.0.0.1:6379 的节点会被「测活」）。
	//
	// 仅当你订阅的是自建内网中转节点（如局域网里的 hysteria 中转）时才置 true。
	AllowPrivateTargets bool `yaml:"allow-private-targets"`

	SubUrlsRemote   []string      `yaml:"sub-urls-remote"`
	SubUrls         []string      `yaml:"sub-urls"`
	Groups          []GroupConfig `yaml:"groups"`
	SuccessRate     float64       `yaml:"success-rate"`
	MihomoAPIURL    string        `yaml:"mihomo-api-url"`
	MihomoAPISecret string        `yaml:"mihomo-api-secret"`
	ListenPort      string        `yaml:"listen-port"`
	PublicURL       string        `yaml:"public-url" json:"public_url"`
	RenameNode      bool          `yaml:"rename-node"`

	// Deprecated: 全局产物已删除，本字段不再生效（保留仅为兼容旧配置）
	UseLastResult bool `yaml:"use-last-result"`

	// Deprecated: 全局产物已删除，本字段不再生效（保留仅为兼容旧配置）
	UseHistoryResult bool `yaml:"use-history-result"`

	OutputDir string `yaml:"output-dir"`
	// ConfigDir 运行时由 app.loadConfig 注入，值为当前配置文件所在目录。
	// 不参与 YAML 序列化，仅供 save/method/local.go 计算默认输出路径使用。
	ConfigDir        string   `yaml:"-"`
	AppriseAPIServer string   `yaml:"apprise-api-server"`
	RecipientURL     []string `yaml:"recipient-url"`
	NotifyTitle      string   `yaml:"notify-title"`
	// 以下 Sub-Store 相关字段已于 2026-11-25 废弃。
	// Sub-Store 整体移除后，格式转换改由 converter 包在本地完成。
	// 字段保留只为兼容旧配置文件：现有 config.yaml 里这些键仍能正常解析，
	// 不会报错，也不产生任何行为。新配置不需要写它们。
	SubStoreUpdateCron   string `yaml:"sub-store-update-cron"`
	SubStoreUpdateNotify bool   `yaml:"sub-store-update-notify"`
	SubStorePort         string `yaml:"sub-store-port"`
	SubStorePath         string `yaml:"sub-store-path"`
	SubStorePanelHidden  bool   `yaml:"sub-store-panel-hidden"`
	SubStoreSyncCron     string `yaml:"sub-store-sync-cron"`
	SubStorePushService  string `yaml:"sub-store-push-service"`
	SubStoreProduceCron  string `yaml:"sub-store-produce-cron"`
	MihomoOverwriteURL   string `yaml:"mihomo-overwrite-url"`

	// ISPCheck 是否开启出口 ISP 类型检测（机房/住宅/移动/商宽/教育/政府/银行等）
	//
	// 语义（2026-12-13 起）：它只是「是否在节点名里显示 ISP 标签」的开关，
	// 不再隐含「必须有付费 API key」。判定只走零密钥的在线免费源
	//（本地 ASN 库更新与降级路径已删除，见 r8glue-11）。
	ISPCheck bool `yaml:"isp-check"`

	// ISPMode 决定 ISP 判定走哪条路径：
	//   auto（默认）：在线免费源判定
	//   local       ：历史值，本地降级删除后与 auto 等价（仅兼容存量配置）
	//   off         ：完全不查 ISP 类型
	ISPMode string `yaml:"isp-mode"`

	// ISPTimeout 是 ISP 检查的超时时间，单位为秒
	ISPTimeout int `yaml:"isp-timeout"`

	// 以下四个渠道的 apikey 均为可选：留空则该渠道自动跳过，不参与轮询。
	// 建议至少配置 2 个渠道，通过轮询F叠加每日免费额度，并在某一渠道
	// 请求失败（超额 / 网络错误）时自动切换到下一个渠道。

	// ISPCheckAPIKeyIPAPI ipapi.is 的 apikey（https://ipapi.is）
	// 免费额度：注册后每天 1000 次
	ISPCheckAPIKeyIPAPI string `yaml:"isp-check-api-key-ipapi"`

	// ISPCheckAPIKeyProxyCheck proxycheck.io 的 apikey（https://proxycheck.io）
	// 免费额度：每天 1000 次（另有约 5 倍的突发令牌可用）
	ISPCheckAPIKeyProxyCheck string `yaml:"isp-check-api-key-proxycheck"`

	// ISPCheckAPIKeyIPLocate iplocate.io 的 apikey（https://iplocate.io）
	// 免费额度：每天 1000 次，免费版与付费版字段完全一致
	ISPCheckAPIKeyIPLocate string `yaml:"isp-check-api-key-iplocate"`

	// ISPCheckAPIKeyIPData ipdata.co 的 apikey（https://ipdata.co）
	// 免费额度：每天 1500 次（或每月 45000 次）
	ISPCheckAPIKeyIPData string `yaml:"isp-check-api-key-ipdata"`

	MediaCheck            bool     `yaml:"media-check"`
	Platforms             []string `yaml:"platforms"`
	MaxMindDBUpdateNotify bool     `yaml:"maxmind-db-update-notify"`
	MaxMindDBPath         string   `yaml:"maxmind-db-path"`
	DropBadCfNodes        bool     `yaml:"drop-bad-cf-nodes"`
	EnhancedTag           bool     `yaml:"enhanced-tag"`
	SuccessLimit          int32    `yaml:"success-limit"`
	NodePrefix            string   `yaml:"node-prefix"`
	// Suffix 全局默认的节点名后缀（组级可覆盖），与 node-prefix 对称。
	Suffix string `yaml:"suffix"`
	// UnifyName 全局默认的统一命名开关（组级可覆盖）
	UnifyName bool `yaml:"unify-name"`
	// NameBlocks 全局默认的节点名块列表（组级可整体覆盖）。
	// 为空表示沿用下面这些旧字段决定的命名规则，直到配置迁移完成。
	NameBlocks []NameBlock `yaml:"name-blocks"`
	// Separator 块之间的分隔符，留空取默认 "|"（全局层普通 string 无法区分
	// 未配与显式空，显式空只能由组级 *string 表达，见 SeparatorExplicit）。
	Separator   string   `yaml:"separator"`
	NodeType    []string `yaml:"node-type"`
	NodeLoc     []string `yaml:"node-loc"`
	EnableWebUI bool     `yaml:"enable-web-ui"`
	// APIKey 是管理凭据（机器可调用 /api，也能被脚本用作 X-API-Key）。
	APIKey string `yaml:"api-key"`
	// SubscriptionKey 是只用于订阅下发的低权限凭据。
	//
	// 为什么要独立：订阅产物（mihomo.yaml 的 proxy-providers 直链）必须内嵌
	// 一个 token 客户端才能拉到 all.yaml，这个值天然会外泄给每个订阅使用者。
	// 若它就是 APIKey，则拿到任意一条订阅链接即可重写整份服务器配置。
	//
	// 语义：不回退、留空自动生成、未配时失败关闭。
	//   - 永不回退到 APIKey：SubscriptionToken() 只返回本字段。
	//   - 留空时由 ensureCredentials 在启动与热重载时自动生成并落盘。
	//   - 未配置（生成前）订阅端点失败关闭，不做任何静默降级。
	SubscriptionKey string `yaml:"subscription-key"`
	SharePassword   string `yaml:"share-password"`

	// TrustedProxyIPs 可信代理 IP 白名单（如 Cloudflare 边缘 IP 段）。
	// 非空时分享限速/统计仅在来源命中白名单时才信任 X-Forwarded-For，防伪造绕过。
	TrustedProxyIPs []string `yaml:"trusted-proxy-ips"`

	CallbackScript   string   `yaml:"callback-script"`
	SystemProxy      string   `yaml:"system-proxy"`
	GithubProxy      string   `yaml:"github-proxy"`
	GithubProxyGroup []string `yaml:"ghproxy-group"`
	EnableSelfUpdate bool     `yaml:"update"`
	UpdateOnStartup  bool     `yaml:"update-on-startup"`
	CronCheckUpdate  string   `yaml:"cron-check-update"`
	Prerelease       bool     `yaml:"prerelease"`
	UpdateTimeout    int      `yaml:"update-timeout"`

	// Singbox 支持最新版和 iOS 兼容版
	SingboxLatest SingBoxConfig `yaml:"singbox-latest"`

	// SingboxExtra 由于singbox各个版本配置不同，额外配置很有用
	SingboxExtra SingBoxConfig `yaml:"singbox-extra"`

	// SubProcess sub 订阅操作配置
	SubProcess SubProcessConfig `yaml:"sub-process"`
}

var OriginDefaultConfig = &Config{
	ListenPort:         ":" + DefaultListenPort,
	NotifyTitle:        "🔔 节点状态更新",
	MihomoOverwriteURL: "http://127.0.0.1:" + DefaultListenPort + "/Mihomo-Rules-CDN.yaml",
	Platforms: []string{
		"iprisk",
		"openai",
		"gemini",
		"youtube",
	},
	// 自更新默认关闭。
	//
	// 原因：自更新依赖 GitHub Release 资产（<prefix>_<version>_checksums.txt 与
	// 对应平台压缩包）。本仓目前尚未发布任何 Release，开着它只会让
	// 「检测更新」永远拿不到结果，用户容易误以为是网络问题。
	// 等真正发布了带 checksum 的 Release 之后，再由用户显式开启。
	EnableSelfUpdate: false,
	CronCheckUpdate:  "0 0,9,21 * * *",

	Threshold:   0.75,
	GCThreshold: 20000,

	// 每个线程获取3000个节点时进入一次去重队列
	SubsParseBatch: 3000,

	// 10 万原始节点触发一次；百万量级约 10 次 GC，CPU 开销可忽略
	SubsDedupeBatch: 100000,

	SubUrlMaxSizeMB: 50,

	// 零值即安全默认；显式写出，避免以后被当成「可以默认放开」的开关。
	AllowInsecureSubURL: false,

	NetGuard: false,

	UseLastResult:    false,
	UseHistoryResult: false,

	// Sub-Store 资源默认每周五更新
	SubStoreUpdateCron: "14 13 * * 5",

	// 默认开启 Sub-Store 更新通知
	SubStoreUpdateNotify: true,

	// Sub-Store 已于 2026-11-25 移除，端口默认留空。
	// 保留字段仅为了兼容旧配置文件的解析，不再启动任何内置服务。
	SubStorePort: "",

	SubProcess: SubProcessConfig{
		ResolveDomain: ResolveDomainConfig{
			Enable:      false,
			Provider:    "Ali",
			Type:        "IPv4",
			Cache:       "enabled",
			CacheTTL:    3600,
			Edns:        "",
			Concurrency: 10,
			Timeout:     8000,
		},
		NodeSplit:       false,
		RegexFilterKeep: true, // 默认白名单
		SubInfo:         false,
	},

	NameBlocks: []NameBlock{
		{Type: NameBlockCountry},
		{Type: NameBlockIndex},
		{Type: NameBlockSpeed},
		{Type: NameBlockPlatform},
		{Type: NameBlockISP},
		{Type: NameBlockCustom},
	},

	ISPTimeout: 5, // 默认 5 秒，最高 15 秒
}

// globalConfig 保存当前生效配置的不可变快照。
//
// 读取方一律通过 Current 取一次快照，写入方通过 Store/Update 原子发布新快照。
// 已发布的快照绝不再原地修改：热重载、WebUI 保存、端口变更都走 copy-on-write，
// 否则并发读者会读到半新半旧的字段（string/切片头撕裂可致越界读甚至崩溃）。
var globalConfig atomic.Pointer[Config]

func init() {
	// 保证 Current 永远返回非 nil：未加载时是零值配置，
	// 与旧实现（初始为空配置而非 nil）的语义一致。
	globalConfig.Store(&Config{})
}

// Current 返回当前生效配置的一致快照。
//
// 每次调用原子地取一次当前版本，同一份快照内的字段互相一致。
// 返回的 *Config 只读：要修改必须用 Update/Mutate 在副本上进行，
// 不得直接改它的字段或它引用的切片/map 元素。
func Current() *Config { return globalConfig.Load() }

// Store 原子发布一份完整配置快照。
//
// 调用方必须保证 cfg 已完全构造并归一化，发布后不再修改它
// （含它引用的切片与 map）。nil 视为零值配置。
func Store(cfg *Config) {
	if cfg == nil {
		cfg = &Config{}
	}
	globalConfig.Store(cfg)
}

// Update 基于当前快照做 copy-on-write 修改并原子发布，返回新快照。
//
// fn 收到的是副本，可以随意改；返回 nil 表示发布零值配置。
// 若并发有其他写者先发布，本轮修改作废并基于最新快照重试（CAS）。
func Update(fn func(*Config) *Config) *Config {
	for {
		cur := Current()
		next := fn(cur.Clone())
		if next == nil {
			next = &Config{}
		}
		if globalConfig.CompareAndSwap(cur, next) {
			return next
		}
	}
}

// Mutate 是 Update 的便捷形态：直接修改传入的副本，无需自己返回。
func Mutate(fn func(*Config)) *Config {
	return Update(func(c *Config) *Config {
		fn(c)
		return c
	})
}

// Clone 返回配置的浅拷贝。
//
// 浅拷贝意味着切片/map 与原件共享底层数据：调用方只能整体替换字段
// （c.Groups = ...），绝不能按元素修改（c.Groups[i] = ...），
// 否则会改到已发布的快照。需要按元素改时先复制该切片再替换。
func (c *Config) Clone() *Config {
	if c == nil {
		return &Config{}
	}
	cp := *c
	return &cp
}

//go:embed config.yaml.example
var DefaultConfigTemplate []byte

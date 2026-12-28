package main

import (
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/urfave/cli/v2"

	"github.com/Wenaixi/submatrix/config"
)

func yamlMarshal(v any) (string, error) {
	out, err := yaml.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("序列化取值失败: %w", err)
	}
	return string(out), nil
}

// credentialWarnings 返回启动自愈类凭据警告（与 ensureCredentials 同口径）：
// api-key 空、subscription-key 空或与 api-key 等值都只警告、不计 problems。
// 走全局统一出口，validate 与 set/toggle 保存前校验共用同一判据。
func credentialWarnings(cfg *config.Config) []string {
	var warns []string
	if strings.TrimSpace(cfg.APIKey) == "" {
		warns = append(warns, "api-key 为空，启动时将自动生成（环境变量 API_KEY 优先）")
	}
	if strings.TrimSpace(cfg.SubscriptionKey) == "" {
		warns = append(warns, "subscription-key 为空，启动时将自动生成独立凭据（永不回退 api-key）")
	} else if strings.TrimSpace(cfg.SubscriptionKey) == strings.TrimSpace(cfg.APIKey) {
		warns = append(warns, "subscription-key 与 api-key 等值，隔离未生效，启动时将自动拆分生成独立凭据")
	}
	return warns
}

// collectProblems 收集配置的全部问题项（validate 与 set/toggle 保存前校验共用）。
// 已知口径变化（见回报）：
//   - api-key 空从 problems 改为警告（与 ensureCredentials 一致：启动生成并落盘）；
//   - 新增全局 sub-urls/sub-urls-remote 逐条校验（原来 validate 只查组 urls，
//     全局不合法地址此前无人拦）；
//   - 新增 progress-mode/s3-bucket-lookup/platforms 已知值校验（R2 白名单来自消费端）。
func collectProblems(cfg *config.Config) []string {
	var problems []string
	if _, err := config.ParseListenPort(cfg.ListenPort); err != nil {
		problems = append(problems, err.Error())
	}
	// public-url 是订阅直链的基准，WebUI 保存走同一校验；
	// 此前 subctl 不查，坏值（如端口越界）能经 set/validate 落盘。
	if err := config.ValidatePublicBaseURL(cfg.PublicURL); err != nil {
		problems = append(problems, err.Error())
	}
	if !config.IsKnownISPMode(cfg.ISPMode) {
		problems = append(problems, fmt.Sprintf("全局 isp-mode 未知: %s（合法值: %s）", cfg.ISPMode, strings.Join(config.KnownISPModes(), ", ")))
	}
	if !config.IsKnownProgressMode(cfg.ProgressMode) {
		problems = append(problems, fmt.Sprintf("全局 progress-mode 未知: %s（合法值: %s）", cfg.ProgressMode, strings.Join(config.KnownProgressModes(), ", ")))
	}
	if !config.IsKnownS3BucketLookup(cfg.S3BucketLookup) {
		problems = append(problems, fmt.Sprintf("全局 s3-bucket-lookup 未知: %s（合法值: %s）", cfg.S3BucketLookup, strings.Join(config.KnownS3BucketLookups(), ", ")))
	}
	for _, p := range cfg.Platforms {
		if !config.IsKnownPlatform(p) {
			problems = append(problems, fmt.Sprintf("全局 platforms 未知平台: %s（合法值: %s）", p, strings.Join(config.KnownPlatforms(), ", ")))
		}
	}
	for _, b := range cfg.NameBlocks {
		if !config.IsKnownNameBlockType(b.Type) {
			problems = append(problems, fmt.Sprintf("全局 name-blocks 未知类型: %s（合法值: %s）", b.Type, strings.Join(config.KnownNameBlockTypes(), ", ")))
		}
	}
	// 全局订阅地址同组 urls 口径逐条校验，但仅在没有分组时真正被使用；
	// 有分组时全局 sub-urls / sub-urls-remote 会被忽略，坏值不应阻塞组配置保存。
	if len(cfg.Groups) == 0 {
		for _, u := range cfg.SubUrls {
			if err := config.ValidateSubURL(strings.TrimSpace(u)); err != nil {
				problems = append(problems, fmt.Sprintf("全局 sub-urls 不合法 %s: %s", redactURLForPrint(u), redactErrorText(err.Error())))
			}
		}
		for _, u := range cfg.SubUrlsRemote {
			if err := config.ValidateSubURL(strings.TrimSpace(u)); err != nil {
				problems = append(problems, fmt.Sprintf("全局 sub-urls-remote 不合法 %s: %s", redactURLForPrint(u), redactErrorText(err.Error())))
			}
		}
	}
	hasLocal := false
	for _, g := range cfg.Groups {
		if strings.TrimSpace(g.LocalContent) != "" {
			hasLocal = true
			break
		}
	}
	if len(cfg.SubUrls) == 0 && len(cfg.Groups) == 0 && len(cfg.SubUrlsRemote) == 0 && !hasLocal {
		problems = append(problems, "没有任何订阅来源（sub-urls / groups / sub-urls-remote 全空）")
	}

	seen := make(map[string]bool)
	for _, g := range cfg.Groups {
		if strings.TrimSpace(g.Name) == "" {
			problems = append(problems, "存在组名为空的组")
		} else if err := config.ValidateGroupName(g.Name); err != nil {
			problems = append(problems, "组名不合法: "+g.Name+": "+redactErrorText(err.Error()))
		}
		// 产物目录 output/groups/<name>/ 在 Windows 与默认 macOS 上大小写不敏感：
		// A 与 a 会落进同一目录互相覆盖，/group/A/ 与 /group/a/ 读到同一份产物。
		// 因此唯一性按小写归一比较，而不是按字面量。
		nameKey := strings.ToLower(g.Name)
		if seen[nameKey] {
			problems = append(problems, "组名重复（大小写不敏感）: "+g.Name)
		}
		seen[nameKey] = true
		if !config.IsKnownRulePreset(g.RulePreset) {
			problems = append(problems, fmt.Sprintf("组 %s 未知 rule-preset: %s", g.Name, g.RulePreset))
		}
		if g.ISPMode != nil && !config.IsKnownISPMode(*g.ISPMode) {
			problems = append(problems, fmt.Sprintf("组 %s 未知 isp-mode: %s（合法值: %s）", g.Name, *g.ISPMode, strings.Join(config.KnownISPModes(), ", ")))
		}
		for _, b := range g.NameBlocks {
			if !config.IsKnownNameBlockType(b.Type) {
				problems = append(problems, fmt.Sprintf("组 %s name-blocks 未知类型: %s（合法值: %s）", g.Name, b.Type, strings.Join(config.KnownNameBlockTypes(), ", ")))
			}
		}
		for _, u := range g.URLs {
			if err := config.ValidateSubURL(u); err != nil {
				problems = append(problems, fmt.Sprintf("组 %s 订阅 URL 不合法 %s: %s", g.Name, redactURLForPrint(u), redactErrorText(err.Error())))
			}
		}
		// 禁用组不参与「无订阅源」判定：它本来就不会参与检测，
		// 用户保留一个空 URL 的禁用组不应阻塞其它组的保存/启停。
		enabled := g.Enabled == nil || *g.Enabled
		if enabled && len(g.URLs) == 0 && strings.TrimSpace(g.LocalContent) == "" {
			problems = append(problems, "组 "+g.Name+" 没有任何订阅 URL")
		}
	}
	return problems
}

// validateCmd 校验配置文件语法与关键字段
var validateCmd = &cli.Command{
	Name:  "validate",
	Usage: "校验配置文件的语法与关键字段",
	Action: func(c *cli.Context) error {
		cfg, err := loadConfig(c.String("config"))
		if err != nil {
			return err
		}
		for _, w := range credentialWarnings(cfg) {
			fmt.Println("警告:", w)
		}
		problems := collectProblems(cfg)
		fmt.Printf("配置文件: %s\n", c.String("config"))
		fmt.Printf("监听端口: %s  鉴权: %s\n", cfg.ListenPort, maskKeyForCLI(cfg.APIKey))
		if cfg.SubscriptionKey != "" {
			fmt.Printf("订阅凭据: %s（与 api-key 分离，泄露不影响管理接口）\n", maskKeyForCLI(cfg.SubscriptionKey))
		}
		fmt.Printf("订阅链接: %d 条 (本地) %d 条 (远程)\n", len(cfg.SubUrls), len(cfg.SubUrlsRemote))
		fmt.Printf("分组: %d 个 (启用 %d)\n", len(cfg.Groups), countEnabledGroups(cfg))
		if len(problems) == 0 {
			fmt.Println("校验结果: 通过")
			return nil
		}
		fmt.Printf("校验结果: 有%d个问题\n", len(problems))
		for _, p := range problems {
			fmt.Println("  -", p)
		}
		// 退出码 2 与「配置读不出来」（返回 error，走 main 的 1）区分开，
		// 让 CI / 容器脚本能分辨「语法坏了」与「内容不合格」。
		return cli.Exit(fmt.Sprintf("校验失败：%d 个问题", len(problems)), 2)
	},
}

// lastNonIndexSegment 返回路径里最后一个非数字下标段（小写）。
// 数字下标不携带字段语义：groups.0.urls.0 与 groups.0.urls 同为 urls，
// recipient-url.0 的末段虽是下标，字段仍是 recipient-url。
// 空路径或全为下标时返回空串。
func lastNonIndexSegment(path string) string {
	segs := strings.Split(path, ".")
	for i := len(segs) - 1; i >= 0; i-- {
		if _, err := strconv.Atoi(segs[i]); err == nil {
			continue
		}
		return strings.ToLower(segs[i])
	}
	return ""
}

// isSensitiveKeyPath 判断路径末段（跳过数字下标）是否为敏感键
// （api-key/subscription-key/github-token/recipient-url/local-content 等）。
// 与 isSensitiveYAMLKey 共用同一判据，只给 get/set 的敏感键输出套脱敏，
// validate 路径已脱敏不动。
func isSensitiveKeyPath(path string) bool {
	return isSensitiveYAMLKey(lastNonIndexSegment(path))
}

// redactURLForPrint 打印前剥掉 URL 查询串：订阅 URL 常把 token 写在
// ?token= 里，validate 报错原样打印等于把凭据送进终端滚动记录。
// url.Redacted() 只脱敏 userinfo、不动 query，故先 Redacted 再手动剥 query；
// 解析不了就退回截断到第一个 ?。
func redactURLForPrint(s string) string {
	if s == "" {
		return s
	}
	if u, err := url.Parse(s); err == nil {
		u.RawQuery = ""
		u.ForceQuery = false
		// 片段同样可能携带凭据（/bad#token=SECRET），含凭据键时一并清掉。
		if queryHasCredentialKey(u.Fragment) {
			u.Fragment = ""
		}
		return u.Redacted()
	}
	// 解析失败时 Redacted() 用不了：先截到 ?/#，再手动掩掉 :// 与 @ 之间的 userinfo。
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	if scheme := strings.Index(s, "://"); scheme >= 0 {
		if at := strings.Index(s[scheme+3:], "@"); at >= 0 {
			s = s[:scheme+3] + "***@" + s[scheme+3+at+1:]
		}
	}
	return s
}

// maskIfSensitive 若路径为敏感键则把值脱敏后返回，否则原样返回。
func maskIfSensitive(path, val string) string {
	if isSensitiveKeyPath(path) {
		return maskKeyForCLI(val)
	}
	return val
}

// normalizeSensitiveKeyName 把键名归一为「去 -/_ + 小写」形态，
// 使 api-key / api_key / apiKey / APIKey 等价，同时按等值判定
// 避免 max-tokens 这类含 token 子串的普通键被误掩。
func normalizeSensitiveKeyName(key string) string {
	k := strings.ToLower(strings.TrimSpace(key))
	k = strings.ReplaceAll(k, "-", "")
	k = strings.ReplaceAll(k, "_", "")
	return k
}

// sensitiveYAMLKeyNames 是归一后精确匹配的敏感键名集合。
var sensitiveYAMLKeyNames = map[string]bool{
	"apikey": true, "subscriptionkey": true, "githubtoken": true, "githubgistid": true,
	// recipient-url / local-content：通知渠道与本地导入文本都内嵌可直接冒用的凭据
	// （tgram bot token、bark 设备密钥、节点 URI 的用户名口令）。
	"recipienturl": true, "localcontent": true,
	"webdavpassword": true, "webdavusername": true, "sharepassword": true,
	"s3secretkey": true, "s3accessid": true, "workertoken": true, "mihomoapisecret": true,
	"ispcheckapikeyipapi": true, "ispcheckapikeyproxycheck": true,
	"ispcheckapikeyiplocate": true, "ispcheckapikeyipdata": true,
	"password": true, "secret": true, "token": true, "key": true,
	"accesstoken": true, "authtoken": true, "refreshtoken": true, "clientsecret": true,
	"code": true, "session": true,
}

// isSensitiveYAMLKey 判断单个 yaml 键名是否敏感（与 isSensitiveKeyPath 同口径，
// 但只看单个键名、不含点号路径拆段）。
func isSensitiveYAMLKey(key string) bool {
	return sensitiveYAMLKeyNames[normalizeSensitiveKeyName(key)]
}

// credentialQueryKeys 是 query 里算凭据的参数键名单（精确键名、大小写不敏感）。
// 来源：app 网关接受 token/api_key 两种凭据键（app/gateway.go:51,83），
// 访问日志打码名单含 token/api_key/apikey/key/secret/password/code（app/server.go:440）；
// 分享出口 utils.StripCredentialQueryParams 与 token/api_key 大小写不敏感比对
// （app/share_handler.go:474）。下划线形态 api_key/access_token 及
// auth_token/refresh_token/client_secret 同属 OAuth 凭据键名，一并收录；
// 复合键 max-tokens/max_tokens 精确匹配不命中，不误掩。
var credentialQueryKeys = map[string]bool{
	"token": true, "api-key": true, "apikey": true, "api_key": true,
	"secret": true, "password": true, "key": true,
	"access_token": true, "auth_token": true,
	"refresh_token": true, "client_secret": true,
	"code": true, "session": true,
}

// queryHasCredentialKey 判断 query 串是否含凭据键：按 & 与 = 切键后精确比对
// （归一小写后查名单）。max-tokens 这类复合键不命中（键名以 -/_ 分词、精确匹配才掩）。
// 无 = 的参数（?SECRET）不算 query 参数、不剥——两遍分歧按此最小口径。
func queryHasCredentialKey(q string) bool {
	for _, part := range strings.Split(q, "&") {
		k, _, hasEq := strings.Cut(part, "=")
		if !hasEq {
			continue
		}
		if dec, err := url.QueryUnescape(k); err == nil {
			k = dec
		}
		if credentialQueryKeys[strings.ToLower(strings.TrimSpace(k))] {
			return true
		}
	}
	return false
}

// isURLFieldPath 判断路径末段（跳过数字下标）是否为 URL 字段（urls/sub-urls/sub-urls-remote 等）。
func isURLFieldPath(path string) bool {
	switch lastNonIndexSegment(path) {
	case "urls", "sub-urls", "sub-urls-remote", "suburls", "suburlsremote":
		return true
	}
	return false
}

// stripURLQueryHonorsCredentialKeys 在 URL 字段路径上剥 query + 掩 userinfo。
// 绝对 URL 直接 Redacted 后剥 query；相对串仅当 query 含凭据键时剥，无 = 不剥。
func stripURLQueryHonorsCredentialKeys(s string, urlField bool) string {
	if s == "" {
		return s
	}
	u, err := url.Parse(s)
	if err != nil {
		// 解析失败：URL 字段截断到 ?/# 兜底；非 URL 字段仅凭据键命中才截断。
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			if urlField || queryHasCredentialKey(s[i+1:]) {
				return s[:i]
			}
		}
		return s
	}
	fragHasCredential := queryHasCredentialKey(u.Fragment)
	if u.Scheme == "" && u.Host == "" {
		if urlField || queryHasCredentialKey(u.RawQuery) || fragHasCredential {
			u.RawQuery = ""
			u.ForceQuery = false
			u.Fragment = ""
			return u.Redacted()
		}
		return s
	}
	// 绝对 URL：URL 字段全剥；非 URL 字段仅在凭据键命中或 userinfo 带密码时剥
	// （Redacted 只掩 userinfo 密码，query 保持原样以免误伤普通文本里的 ?）。
	if urlField || queryHasCredentialKey(u.RawQuery) || u.User != nil || fragHasCredential {
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		return u.Redacted()
	}
	return s
}

// stripURLQueryForRedact 剥掉字符串里 URL 的查询并脱敏 userinfo。
// 先 Redacted() 掩 userinfo 密码，再剥 query；非 URL 原样返回。
func stripURLQueryForRedact(s string) string {
	return stripURLQueryHonorsCredentialKeys(s, false)
}

// redactErrorToken 脱敏单个空白分隔的 token：
//   - 含 :// 的绝对 URL → redactURLForPrint（剥 query + 掩 userinfo 密码）；
//   - 无 scheme 但含 ? 且 query 中带 = 的相对/裸串（如 /foo?token=x、a?key=y）→
//     剥掉整个 query（url.Parse 对相对串也成立），无 ? 原样返回。
//
// 口径差异（保留 fail-safe 过剥，勿改成泄漏）：错误文本路径整剥 query，
// 比主脱敏路径（仅凭据键命中才剥普通串）更激进——错误文本进日志/终端，
// 过剥只丢可读性，泄漏则伤凭据；两条路径故意不同，不要为“一致”收窄此路径。
func redactErrorToken(tok string) string {
	if strings.Contains(tok, "://") {
		return redactURLForPrint(tok)
	}
	if i := strings.IndexByte(tok, '?'); i >= 0 {
		q := tok[i+1:]
		if strings.Contains(q, "=") {
			if u, err := url.Parse(tok); err == nil {
				u.RawQuery = ""
				u.ForceQuery = false
				u.Fragment = ""
				return u.Redacted()
			}
			return tok[:i]
		}
	}
	return tok
}

// redactErrorText 把错误文本里内嵌的 URL 脱敏：以空白为词边界逐词处理
// （绝对 URL、相对 ?token= 串都含 =，整词替换）；空白原样保留，无命中原样返回。
func redactErrorText(s string) string {
	var b strings.Builder
	pos := 0
	for pos < len(s) {
		// 空白段原样输出
		start := pos
		for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t' || s[pos] == '\n' || s[pos] == '\r') {
			pos++
		}
		b.WriteString(s[start:pos])
		if pos >= len(s) {
			break
		}
		start = pos
		for pos < len(s) && s[pos] != ' ' && s[pos] != '\t' && s[pos] != '\n' && s[pos] != '\r' {
			pos++
		}
		b.WriteString(redactErrorToken(s[start:pos]))
	}
	return b.String()
}

// redactYAMLValue 递归脱敏一个已解码为 any 的 yaml 值：
// 命中敏感键的值整体替换为脱敏串；其余字符串按 R3 口径剥 query：
// URL 字段（urls/sub-urls/sub-urls-remote）全剥，普通字符串仅 query 命中凭据键时剥；
// map/slice 递归处理。（ponytail: 用 any 树而非行级文本替换，
// 实现最短；键序/注释不保留是 subctl 既有 marshal 口径，本条不改。）
func redactYAMLValue(v any) any {
	return redactYAMLValueField(v, false)
}

func redactYAMLValueField(v any, urlField bool) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if isSensitiveYAMLKey(k) {
				out[k] = maskKeyForCLI(fmt.Sprint(val))
				continue
			}
			out[k] = redactYAMLValueField(val, isURLFieldPath(k))
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = redactYAMLValueField(val, urlField)
		}
		return out
	case string:
		return stripURLQueryHonorsCredentialKeys(t, urlField)
	default:
		return v
	}
}

// isWholeSectionPath 判断路径是否为整段/容器查询（get、get groups 等默认拒绝明文整段）。
// 无参 get 与顶层单字段、groups/list 等容器路径都算整段；具体标量/单序号路径不算。
func isWholeSectionPath(path string) bool {
	p := strings.TrimSpace(path)
	if p == "" {
		return true
	}
	segs := strings.Split(p, ".")
	// 顶层单字段（如 api-key、listen-port）与 groups.N.name 这类具体路径不算整段；
	// groups、groups.0、嵌套容器类路径算整段。
	if len(segs) == 1 {
		switch segs[0] {
		case "groups":
			return true
		}
		return false
	}
	// 具体标量路径：以合法字段名收尾且不是整段容器时放行；数字结尾多半是整段下标。
	last := segs[len(segs)-1]
	if _, err := strconv.Atoi(last); err == nil {
		return true // 如 groups.0（整段一个组）
	}
	// groups.0.name 等具体路径放行；其它以字段名收尾的嵌套容器路径再看是否还带子层级。
	// 简化：含 groups 的多段路径里，以字段名收尾且段数>=3 视为具体路径。
	for _, s := range segs {
		if s == "groups" {
			return len(segs) < 3
		}
	}
	return false
}

// getCmd 按点号路径读取配置值，如 groups.0.name。
// 整段查询（get、get groups、get groups.0 等）默认拒绝明文，
// 必须显式 --raw 才输出全文；默认给出脱敏整段（敏感键脱敏 + URL 剥 query）。
// 单键标量路径维持既有脱敏（maskSensitiveValue）。
var getCmd = &cli.Command{
	Name:  "get",
	Usage: "读取配置值，如: subctl get groups.0.name（整段加 --raw 才明文）",
	Flags: []cli.Flag{
		&cli.BoolFlag{Name: "raw", Usage: "明文输出整段配置（含敏感值），默认拒绝并只给脱敏整段"},
	},
	Action: func(c *cli.Context) error {
		if c.Args().Len() > 1 {
			return fmt.Errorf("用法: subctl get [--raw] <路径>")
		}
		raw := c.Bool("raw")
		// 无参整段 get：等价于整段查询，默认脱敏、--raw 才明文。
		if c.Args().Len() == 0 {
			cfg, err := loadConfig(c.String("config"))
			if err != nil {
				return err
			}
			if raw {
				out, err := yamlMarshal(cfg)
				if err != nil {
					return err
				}
				fmt.Print(out)
				return nil
			}
			data, err := yaml.Marshal(cfg)
			if err != nil {
				return fmt.Errorf("序列化整段配置失败: %w", err)
			}
			var decoded any
			if err := yaml.Unmarshal(data, &decoded); err != nil {
				return fmt.Errorf("解析整段配置失败: %w", err)
			}
			out, err := yamlMarshal(redactYAMLValue(decoded))
			if err != nil {
				return err
			}
			fmt.Print(out)
			return nil
		}
		path := c.Args().First()
		cfg, err := loadConfig(c.String("config"))
		if err != nil {
			return err
		}
		v, err := lookupPath(reflect.ValueOf(cfg), path)
		if err != nil {
			return err
		}
		// 整段/容器路径：默认脱敏输出，--raw 才明文。
		if isWholeSectionPath(path) {
			if raw {
				out, err := yamlMarshal(v.Interface())
				if err != nil {
					return err
				}
				fmt.Print(out)
				return nil
			}
			// 复用单键分支的同一判据：敏感键（含带下标的 recipient-url.0）
			// 逐叶子掩码；其余路径带 URL 字段信息递归脱敏
			// （groups.0.urls.0 这类带下标的标量单看值无法判断是 URL 字段）。
			out, err := yamlMarshal(maskSensitiveValue(v, path))
			if err != nil {
				return err
			}
			fmt.Print(out)
			return nil
		}
		out, err := yamlMarshal(maskSensitiveValue(v, path))
		if err != nil {
			return err
		}
		fmt.Print(out)
		return nil
	},
}

// maskSensitiveValue 若路径末段为敏感键则把标量值脱敏；非敏感字符串则剥 URL query；
// GLUE-8：非标量（slice/map/struct）一律走 redactYAMLValue 递归脱敏——
// 此前切片原样返回，`get sub-urls`/`get groups.0.urls` 会把 ?token= 全量打印。
func maskSensitiveValue(v reflect.Value, path string) any {
	cur := v
	for cur.Kind() == reflect.Pointer {
		if cur.IsNil() {
			return nil
		}
		cur = cur.Elem()
	}
	if cur.Kind() == reflect.String {
		s := cur.String()
		if isSensitiveKeyPath(path) {
			return maskKeyForCLI(s)
		}
		return stripURLQueryHonorsCredentialKeys(s, isURLFieldPath(path))
	}
	if cur.Kind() == reflect.Slice || cur.Kind() == reflect.Map || cur.Kind() == reflect.Struct {
		if raw, err := yaml.Marshal(v.Interface()); err == nil {
			var decoded any
			if err := yaml.Unmarshal(raw, &decoded); err == nil {
				// 敏感键的容器（如 recipient-url 整列表）整段都是凭据，逐叶子掩码；
				// 只按 URL 字段剥 query 会漏掉 tgram://token、bark://key 这类无 query 的凭据。
				if isSensitiveKeyPath(path) {
					return maskSensitiveLeaves(decoded)
				}
				return redactYAMLValueField(decoded, isURLFieldPath(path))
			}
		}
	}
	return v.Interface()
}

// maskSensitiveLeaves 对容器内每个字符串叶子整体掩码，保留容器结构。
// 用于「路径本身就是敏感键」的整段查询：列表里每一项都是独立凭据。
func maskSensitiveLeaves(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = maskSensitiveLeaves(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = maskSensitiveLeaves(val)
		}
		return t
	case string:
		return maskKeyForCLI(t)
	default:
		return v
	}
}

// setCmd 按点号路径写入配置值
var setCmd = &cli.Command{
	Name:  "set",
	Usage: "写入配置值，如: subctl set groups.0.enhanced-tag true",
	Action: func(c *cli.Context) error {
		if c.Args().Len() != 2 {
			return fmt.Errorf("用法: subctl set <路径> <值>")
		}
		path := c.Args().Get(0)
		raw := c.Args().Get(1)

		cfg, err := loadConfig(c.String("config"))
		if err != nil {
			return err
		}

		// 写入前归一枚举大小写并拦未知值：消费端 switch 精确匹配小写，
		// STAGE/DNS/OpenAI 这类变体校验放行后若原样落盘会走 default——须归一到 canonical。
		// validate 与 set 同判：校验仍大小写不敏感，落盘/生效值必为小写。
		if isRulePresetPath(path) && !config.IsKnownRulePreset(raw) {
			return fmt.Errorf("未知 rule-preset: %s（合法值: %s）", raw, strings.Join(config.KnownRulePresets(), ", "))
		}
		if isISPModePath(path) && !config.IsKnownISPMode(raw) {
			return fmt.Errorf("未知 isp-mode: %s（合法值: %s）", raw, strings.Join(config.KnownISPModes(), ", "))
		}
		if isProgressModePath(path) {
			if !config.IsKnownProgressMode(raw) {
				return fmt.Errorf("未知 progress-mode: %s（合法值: %s）", raw, strings.Join(config.KnownProgressModes(), ", "))
			}
			raw = config.NormalizeProgressMode(raw)
		}
		if isS3BucketLookupPath(path) {
			if !config.IsKnownS3BucketLookup(raw) {
				return fmt.Errorf("未知 s3-bucket-lookup: %s（合法值: %s）", raw, strings.Join(config.KnownS3BucketLookups(), ", "))
			}
			raw = config.NormalizeS3BucketLookup(raw)
		}
		if isPlatformsPath(path) {
			parts := strings.Split(raw, ",")
			for i, p := range parts {
				if p = strings.TrimSpace(p); !config.IsKnownPlatform(p) {
					return fmt.Errorf("未知 platforms 平台: %s（合法值: %s）", p, strings.Join(config.KnownPlatforms(), ", "))
				}
				parts[i] = strings.ToLower(p)
			}
			raw = strings.Join(parts, ",")
		}
		// C2 CLI：全局 separator 是普通 string，空串无法表达显式空，
		// 实际生效仍回落默认 "|"——直接拒绝并指路组级写法，避免“已写入”假成功。
		// 组级 groups.N.separator 空串是合法三态（建空指针），不受此拦。
		if isGlobalSeparatorPath(path) && strings.TrimSpace(raw) == "" {
			return fmt.Errorf("全局 separator 置空无效（全局为普通字符串，空串实际生效默认分隔符 \"|\"）：如需显式空请写组级 groups.<序号>.separator \"\"，如需改全局分隔符请填非空值")
		}
		// R1：普通 string 同样拦字面 null/~（yaml.Unmarshal 会解成 nil 再塞进 string
		// 字段而报错或写成空串，与组级 *string 的 null=清继承不是一回事）。
		// separator 的 null/~ 与空串同理拒绝并指路组级显式空写法；
		// node-prefix 等本就可置空的普通 string 写空串仍放行（走 setPath 的 string 分支）。
		if t, lerr := lookupPath(reflect.ValueOf(cfg), path); lerr == nil && t.Kind() != reflect.Ptr && t.Kind() == reflect.String {
			if trimmed := strings.TrimSpace(raw); trimmed == "null" || trimmed == "~" {
				return fmt.Errorf("普通字符串字段 %s 不能写字面 null/~（全局为普通字符串，无三态语义）：如需显式空请填空串，如需清继承请写组级指针字段", path)
			}
		}
		// 改名检测必须在 setPath 之前取旧名：改名会断订阅端点与默认分享，
		// 保存成功后要明确告警（subctl 不做分享迁移，WebUI 才会同步）。
		renameIdx, renameOld := -1, ""
		if idx, ok := groupNamePathIndex(path); ok && idx < len(cfg.Groups) {
			renameIdx, renameOld = idx, cfg.Groups[idx].Name
		}
		target, err := setPath(reflect.ValueOf(cfg), path, raw)
		if err != nil {
			return err
		}
		renameNew := ""
		if renameIdx >= 0 {
			renameNew = cfg.Groups[renameIdx].Name
		}
		normalizeEnumsForSave(cfg)
		// C4/C9：保存前全量校验每组——组名合法且不重名、preset 合法、
		// URL 合法、块类型已知、isp-mode 已知。任一失败中止不落盘，
		// 杜绝 ../evil 这类坏名经 set 直达磁盘。
		if err := validateGroupsForSave(cfg); err != nil {
			return err
		}
		// set 明确覆盖的字段允许旧值整体被替换：切片可缩短
		// （platforms 由 4 项改成 2 项），map 可换键集
		// （proxy-server-nameserver-policy 由 a/b 换成 c）。
		// 其余保存路径仍 fail-closed（磁盘切片超长、旧键丢失都会中止保存）。
		var allow []string
		switch target.Kind() {
		case reflect.Slice, reflect.Array, reflect.Map:
			allow = []string{path}
		}
		if err := saveConfig(c.String("config"), cfg, allow...); err != nil {
			return err
		}
		out, _ := yamlMarshal(maskSensitiveValue(target, path))
		fmt.Printf("已写入 %s = %s\n", path, maskIfSensitive(path, strings.TrimSpace(out)))
		if warn := groupRenameWarning(renameOld, renameNew); warn != "" {
			fmt.Println("WRN " + warn)
		}
		return nil
	},
}

// groupNamePathIndex 判断 path 是否为 groups.<下标>.name
// （大小写不敏感，兼容 yaml 键名与 Go 字段名），是则返回下标。
func groupNamePathIndex(path string) (int, bool) {
	segs := strings.Split(strings.TrimSpace(path), ".")
	if len(segs) != 3 || !strings.EqualFold(segs[0], "groups") || !strings.EqualFold(segs[2], "name") {
		return 0, false
	}
	idx, err := strconv.Atoi(segs[1])
	if err != nil || idx < 0 {
		return 0, false
	}
	return idx, true
}

// groupRenameWarning 在组名实际变化时给出后果清单，空串表示无需告警。
// subctl 只改配置文件：默认分享的迁移由启动补齐 / WebUI 保存触发，
// 因此这里必须说清「现在改了什么、什么还没跟上」，而不是静默保存。
func groupRenameWarning(oldName, newName string) string {
	oldName, newName = strings.TrimSpace(oldName), strings.TrimSpace(newName)
	if oldName == newName {
		return ""
	}
	return fmt.Sprintf("组名 %q 改为 %q：旧组的默认分享仍指向旧目录；新组的默认分享要等下次启动才补齐；订阅端点 /group/%s/ 立即变名。请改用 WebUI 完成迁移（它会同步默认分享）。",
		oldName, newName, newName)
}

// isRulePresetPath 判断 set 路径是否指向 rule-preset 字段。
func isRulePresetPath(path string) bool {
	segs := strings.Split(path, ".")
	last := segs[len(segs)-1]
	return last == "rule-preset" || strings.EqualFold(last, "RulePreset")
}

// isISPModePath 判断 set 路径是否指向 isp-mode 字段。
func isISPModePath(path string) bool {
	segs := strings.Split(path, ".")
	last := segs[len(segs)-1]
	return last == "isp-mode" || strings.EqualFold(last, "ISPMode")
}

// isProgressModePath 判断 set 路径是否指向 progress-mode 字段。
func isProgressModePath(path string) bool {
	segs := strings.Split(path, ".")
	last := segs[len(segs)-1]
	return last == "progress-mode" || strings.EqualFold(last, "ProgressMode")
}

// isS3BucketLookupPath 判断 set 路径是否指向 s3-bucket-lookup 字段。
func isS3BucketLookupPath(path string) bool {
	segs := strings.Split(path, ".")
	last := segs[len(segs)-1]
	return last == "s3-bucket-lookup" || strings.EqualFold(last, "S3BucketLookup")
}

// isPlatformsPath 判断 set 路径是否指向 platforms 字段。
func isPlatformsPath(path string) bool {
	segs := strings.Split(path, ".")
	last := segs[len(segs)-1]
	return last == "platforms" || strings.EqualFold(last, "Platforms")
}

// isGlobalSeparatorPath 判断路径是否直指全局 separator（单段），
// 与组级 groups.N.separator 区分：后者走 *string 三态，前者普通 string。
func isGlobalSeparatorPath(path string) bool {
	segs := strings.Split(strings.TrimSpace(path), ".")
	return len(segs) == 1 && (segs[0] == "separator" || strings.EqualFold(segs[0], "Separator"))
}

// validateGlobalsForSave 保存前校验全局枚举：全局 name-blocks 类型已知、
// 全局 isp-mode 已知。EffectiveNameBlocks 的静默过滤仅作运行时兜底，
// 入口（set/validate）必须在此与组级同口径拦截，禁止坏值落盘后被悄悄丢弃。
func validateGlobalsForSave(cfg *config.Config) error {
	if !config.IsKnownISPMode(cfg.ISPMode) {
		return fmt.Errorf("全局 isp-mode 未知: %s（合法值: %s）", cfg.ISPMode, strings.Join(config.KnownISPModes(), ", "))
	}
	if !config.IsKnownProgressMode(cfg.ProgressMode) {
		return fmt.Errorf("全局 progress-mode 未知: %s（合法值: %s）", cfg.ProgressMode, strings.Join(config.KnownProgressModes(), ", "))
	}
	if !config.IsKnownS3BucketLookup(cfg.S3BucketLookup) {
		return fmt.Errorf("全局 s3-bucket-lookup 未知: %s（合法值: %s）", cfg.S3BucketLookup, strings.Join(config.KnownS3BucketLookups(), ", "))
	}
	for _, p := range cfg.Platforms {
		if !config.IsKnownPlatform(p) {
			return fmt.Errorf("全局 platforms 未知平台: %s（合法值: %s）", p, strings.Join(config.KnownPlatforms(), ", "))
		}
	}
	for _, b := range cfg.NameBlocks {
		if !config.IsKnownNameBlockType(b.Type) {
			return fmt.Errorf("全局 name-blocks 未知类型: %s（合法值: %s）", b.Type, strings.Join(config.KnownNameBlockTypes(), ", "))
		}
	}
	return nil
}

// normalizeEnumsForSave 保存前把枚举归一为 canonical 小写：progress-mode、
// s3-bucket-lookup、isp-mode 与 platforms 每元素。校验虽大小写不敏感，
// 消费端 switch 精确匹配小写——不归一直落盘会在加载后走 default 分支。
func normalizeEnumsForSave(cfg *config.Config) {
	cfg.ProgressMode = config.NormalizeProgressMode(cfg.ProgressMode)
	cfg.S3BucketLookup = config.NormalizeS3BucketLookup(cfg.S3BucketLookup)
	cfg.ISPMode = config.NormalizeISPMode(cfg.ISPMode)
	cfg.Platforms = config.NormalizePlatforms(cfg.Platforms)
	for i := range cfg.Groups {
		if cfg.Groups[i].ISPMode != nil {
			v := config.NormalizeISPMode(*cfg.Groups[i].ISPMode)
			cfg.Groups[i].ISPMode = &v
		}
	}
}

// validateGroupsForSave 保存前全量校验（set/toggle 共用）：先走全局校验，
// 再走 collectProblems 全量口径（与 validate 同判：组 urls 为空、全局 sub-urls
// 不合法、listen-port 等一并拦截）；凭据空值按启动自愈警告放行，不在此拦截。
// 返回首个问题，错误文本统一脱敏。
func validateGroupsForSave(cfg *config.Config) error {
	if err := validateGlobalsForSave(cfg); err != nil {
		return err
	}
	if problems := collectProblems(cfg); len(problems) > 0 {
		return fmt.Errorf("配置校验未通过: %s", strings.Join(problems, "; "))
	}
	return nil
}

// groupsCmd 查看/启用/禁用分组
var groupsCmd = &cli.Command{
	Name:  "groups",
	Usage: "查看或操作分组",
	Subcommands: []*cli.Command{
		{
			Name:  "list",
			Usage: "列出所有分组",
			Action: func(c *cli.Context) error {
				cfg, err := loadConfig(c.String("config"))
				if err != nil {
					return err
				}
				if len(cfg.Groups) == 0 {
					fmt.Println("(没有配置任何分组)")
					return nil
				}
				for i, g := range cfg.Groups {
					state := "启用"
					if g.Enabled != nil && !*g.Enabled {
						state = "禁用"
					}
					rule := config.EffectiveRulePreset(g.RulePreset)
					fmt.Printf("[%d] %s (%s) %s | 优先级=%d 测活=%v 测速=%v 规则=%s URL数=%d\n",
						i, g.Name, g.Remark, state, g.Priority,
						groupBool(g.CheckAlive, true), groupBool(g.CheckSpeed, true),
						rule, len(g.URLs),
					)
				}
				return nil
			},
		},
		{
			Name:  "toggle",
			Usage: "启用或禁用分组: subctl groups toggle <组名> true",
			Action: func(c *cli.Context) error {
				if c.Args().Len() != 2 {
					return fmt.Errorf("用法: subctl groups toggle <组名> true|false")
				}
				name := c.Args().Get(0)
				on, err := strconv.ParseBool(c.Args().Get(1))
				if err != nil {
					return fmt.Errorf("状态必须是 true/false: %w", err)
				}
				cfg, err := loadConfig(c.String("config"))
				if err != nil {
					return err
				}
				for i := range cfg.Groups {
					if cfg.Groups[i].Name == name {
						cfg.Groups[i].Enabled = &on
						normalizeEnumsForSave(cfg)
						// R2：toggle 保存前走与 set 相同的全量校验（含全局），失败不落盘。
						if err := validateGroupsForSave(cfg); err != nil {
							return err
						}
						if err := saveConfig(c.String("config"), cfg); err != nil {
							return err
						}
						fmt.Printf("组 %s 已%s\n", name, map[bool]string{true: "启用", false: "禁用"}[on])
						return nil
					}
				}
				return fmt.Errorf("未找到组: %s", name)
			},
		},
	},
}

func groupBool(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

func countEnabledGroups(cfg *config.Config) int {
	n := 0
	for _, g := range cfg.Groups {
		if g.Enabled == nil || *g.Enabled {
			n++
		}
	}
	return n
}

// lookupPath 按点号路径读取配置字段（支持切片下标）
func lookupPath(root reflect.Value, path string) (reflect.Value, error) {
	cur := root
	for _, seg := range strings.Split(path, ".") {
		if seg == "" {
			continue
		}
		for cur.Kind() == reflect.Pointer {
			if cur.IsNil() {
				return reflect.Value{}, fmt.Errorf("路径 %s 指向空值", path)
			}
			cur = cur.Elem()
		}
		switch cur.Kind() {
		case reflect.Struct:
			f := cur.FieldByNameFunc(func(name string) bool {
				sf, ok := cur.Type().FieldByName(name)
				if !ok {
					return false
				}
				return fieldYAMLName(sf, seg)
			})
			if !f.IsValid() {
				return reflect.Value{}, fmt.Errorf("字段不存在: %s (在 %s)", seg, cur.Type().Name())
			}
			cur = f
		case reflect.Slice, reflect.Array:
			idx, err := strconv.Atoi(seg)
			if err != nil {
				return reflect.Value{}, fmt.Errorf("期望下标: %s", seg)
			}
			if idx < 0 || idx >= cur.Len() {
				return reflect.Value{}, fmt.Errorf("下标越界: %d (长度 %d)", idx, cur.Len())
			}
			cur = cur.Index(idx)
		default:
			return reflect.Value{}, fmt.Errorf("路径 %s 无法继续深入 (当前类型 %s)", seg, cur.Kind())
		}
	}
	return cur, nil
}

// fieldYAMLName 判断字段名是否能匹配该路径段（依据 yaml tag）
func fieldYAMLName(f reflect.StructField, seg string) bool {
	if f.Name == seg || strings.EqualFold(f.Name, seg) {
		return true
	}
	tag := f.Tag.Get("yaml")
	if tag == "" {
		return false
	}
	name := strings.Split(tag, ",")[0]
	return name == seg
}

// setPath 把 raw 解析为适当类型并写入路径。
func setPath(root reflect.Value, path string, raw string) (reflect.Value, error) {
	target, err := lookupPath(root, path)
	if err != nil {
		return reflect.Value{}, err
	}
	if target.Kind() == reflect.Slice && target.Type().Elem().Kind() == reflect.String {
		items, err := parseStringListValue(raw, path)
		if err != nil {
			return reflect.Value{}, err
		}
		target.Set(reflect.ValueOf(items).Convert(target.Type()))
		return target, nil
	}

	// 【修复 2026-11-30】指针字段解包后再按值类型分派。
	//
	// config.GroupConfig 的 Enabled / CheckAlive / CheckSpeed / MinSpeed /
	// NodePrefix / Suffix ... 全是 *bool / *int / *string（三态语义：nil=继承全局）。
	// 原实现没有 Ptr 分支，于是这些字段全部落到 default 的 yaml.Unmarshal 分支：
	//   *bool  → `cannot unmarshal bool into Go value of type *bool`，直接报错
	//   *string 且字段原本为空 → 静默写入 null 并打印「已写入 … = null」，**假成功**
	// 结果 subctl 声称的「无头精确改配置」对组级开关全部不可用，
	// 而组配置恰恰是这台工具最主要的用途。
	if target.Kind() == reflect.Ptr {
		trimmed := strings.TrimSpace(raw)
		// C1：仅 null/~ 表示清掉继承（置 nil）；空串对 *string 建空指针，
		// 才能表达 fetch-proxy:"" 强制直连、separator:"" 显式空。
		// bool/int 空串仍按清空继承（无有效空值语义）。
		if trimmed == "null" || trimmed == "~" {
			target.Set(reflect.Zero(target.Type()))
			return target, nil
		}
		if trimmed == "" && target.Type().Elem().Kind() != reflect.String {
			target.Set(reflect.Zero(target.Type()))
			return target, nil
		}
		elem := reflect.New(target.Type().Elem()).Elem()
		if err := setScalar(elem, raw); err != nil {
			return reflect.Value{}, err
		}
		target.Set(elem.Addr())
		return target, nil
	}

	if err := setScalar(target, raw); err != nil {
		return reflect.Value{}, err
	}
	return target, nil
}

// commaListFields 是 CLI 里按逗号分隔写入的 []string 字段（路径末段的 yaml 名）。
// 只有这些字段把逗号当分隔符：rules 这类列表的每个元素天然含逗号
// （一条分流规则就是 DOMAIN,example.com,DIRECT），一律切分会把规则拆成三条。
// 需要给任意字段一次写多个元素、或元素本身含逗号时用 YAML flow 语法：
// set groups.0.rule-overrides.rules '["DOMAIN,a,DIRECT", "MATCH,DIRECT"]'
var commaListFields = map[string]bool{
	"sub-urls": true, "sub-urls-remote": true, "urls": true,
	"platforms": true, "filter-protocols": true, "trusted-proxy-ips": true,
	"recipient-url": true, "nameserver": true, "proxy-server-nameserver": true,
	"node-type": true, "node-loc": true, "ghproxy-group": true,
	"regex-filter": true, "regex-sort": true,
}

// parseStringListValue 把 set 命令的单个字符串参数解析成 []string。
// 显式 flow 列表（[...]）优先于逗号约定；空值表示清空。
func parseStringListValue(raw, path string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "[") {
		var items []string
		if err := yaml.Unmarshal([]byte(trimmed), &items); err != nil {
			return nil, fmt.Errorf("值 %q 无法解析为字符串列表: %w", raw, err)
		}
		return items, nil
	}
	if trimmed == "" {
		return []string{}, nil
	}
	field := path
	if i := strings.LastIndex(field, "."); i >= 0 {
		field = field[i+1:]
	}
	if !commaListFields[field] {
		return []string{trimmed}, nil
	}
	parts := strings.Split(raw, ",")
	items := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			items = append(items, p)
		}
	}
	return items, nil
}

// setScalar 按 target 的 Kind 把字符串 raw 解析并写入 target。
// 从 setPath 抽出，供指针字段解包后复用同一套类型分派。
func setScalar(target reflect.Value, raw string) error {
	var v any
	switch target.Kind() {
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("值 %q 不是 bool", raw)
		}
		v = b
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("值 %q 不是整数", raw)
		}
		if target.OverflowInt(n) {
			return fmt.Errorf("值 %q 超出 %s 的可表示范围", raw, target.Type())
		}
		v = n
	case reflect.String:
		v = raw
	default:
		// 复杂类型（结构体 / map / 切片等）交给 yaml 解析
		if err := yaml.Unmarshal([]byte(raw), target.Addr().Interface()); err != nil {
			return fmt.Errorf("值 %q 无法解析为 %s: %w", raw, target.Kind(), err)
		}
		return nil
	}
	target.Set(reflect.ValueOf(v).Convert(target.Type()))
	return nil
}

// maskKeyForCLI 把凭据打码后再输出。
//
// 为什么必须打码：subctl validate 的输出经常被用户原样贴进 issue、聊天
// 或工单里做排障。把 api-key 明文打印到终端，等于让它经「复制粘贴」离开
// 那台机器。长度 <= 12 时全掩码，更长的只留首尾各 2 个字符便于人工核对
// 「是不是同一个值」，同时不足以被复原。
func maskKeyForCLI(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(未设置)"
	}
	if len(s) <= 12 {
		return "***"
	}
	return s[:2] + "***" + s[len(s)-2:]
}

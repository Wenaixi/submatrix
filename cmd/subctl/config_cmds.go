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

// validateCmd 校验配置文件语法与关键字段
var validateCmd = &cli.Command{
	Name:  "validate",
	Usage: "校验配置文件的语法与关键字段",
	Action: func(c *cli.Context) error {
		cfg, err := loadConfig(c.String("config"))
		if err != nil {
			return err
		}

		var problems []string
		if cfg.ListenPort == "" {
			problems = append(problems, "listen-port 为空")
		}
		if cfg.APIKey == "" {
			problems = append(problems, "api-key 为空")
		}
		// C5：与 ensureCredentials 同口径——subscription-key 留空或与 api-key
		// 等值时启动会自动生成/拆分，validate 只强告警不判失败（problems），
		// 避免把「启动即自愈」说成「校验不通过」误拦 CI。
		if strings.TrimSpace(cfg.SubscriptionKey) == "" {
			fmt.Println("警告: subscription-key 为空，启动时将自动生成独立凭据（永不回退 api-key）")
		} else if cfg.SubscriptionKey == cfg.APIKey {
			fmt.Println("警告: subscription-key 与 api-key 等值，隔离未生效，启动时将自动拆分生成独立凭据")
		}
		if !config.IsKnownISPMode(cfg.ISPMode) {
			problems = append(problems, fmt.Sprintf("全局 isp-mode 未知: %s（合法值: %s）", cfg.ISPMode, strings.Join(config.KnownISPModes(), ", ")))
		}
		for _, b := range cfg.NameBlocks {
			if !config.IsKnownNameBlockType(b.Type) {
				problems = append(problems, fmt.Sprintf("全局 name-blocks 未知类型: %s（合法值: %s）", b.Type, strings.Join(config.KnownNameBlockTypes(), ", ")))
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
			if seen[g.Name] {
				problems = append(problems, "组名重复: "+g.Name)
			}
			seen[g.Name] = true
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
			if len(g.URLs) == 0 && strings.TrimSpace(g.LocalContent) == "" {
				problems = append(problems, "组 "+g.Name+" 没有任何订阅 URL")
			}
		}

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

// isSensitiveKeyPath 判断路径的末段是否为敏感键（api-key/subscription-key/github-token 等）。
// 沿用 maskKeyForCLI 的脱敏判定，只给 get/set 的敏感键输出套脱敏，
// validate 路径已脱敏不动。
func isSensitiveKeyPath(path string) bool {
	segs := strings.Split(path, ".")
	last := segs[len(segs)-1]
	switch last {
	case "api-key", "subscription-key", "github-token", "APIKey", "SubscriptionKey", "GithubToken",
		"share-password", "s3-access-id", "s3-secret-key", "webdav-password":
		return true
	}
	// 兜底：末段含 key/token/password/secret 子串（不区分大小写）也算敏感。
	lower := strings.ToLower(last)
	for _, kw := range []string{"api-key", "subscription-key", "github-token", "password", "secret", "token"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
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
		return u.Redacted()
	}
	if i := strings.IndexByte(s, '?'); i >= 0 {
		return s[:i]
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

// isSensitiveYAMLKey 判断单个 yaml 键名是否敏感（与 isSensitiveKeyPath 同口径，
// 但只看单个键名、不含点号路径拆段）。
func isSensitiveYAMLKey(key string) bool {
	switch key {
	case "api-key", "subscription-key", "github-token", "APIKey", "SubscriptionKey", "GithubToken",
		"share-password", "s3-access-id", "s3-secret-key", "webdav-password":
		return true
	}
	lower := strings.ToLower(key)
	for _, kw := range []string{"api-key", "subscription-key", "github-token", "password", "secret", "token"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// stripURLQueryForRedact 剥掉字符串里 URL 的查询并脱敏 userinfo。
// 先 Redacted() 掩 userinfo 密码，再剥 query；非 URL 原样返回。
func stripURLQueryForRedact(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		// 解析失败但含 ? 的整串仍可能藏 token，按位置截断兜底。
		if i := strings.IndexByte(s, '?'); i >= 0 {
			return s[:i]
		}
		return s
	}
	if u.Scheme == "" && u.Host == "" {
		// 相对/裸串（/foo?token=x）：query 带 = 才剥，避免误伤普通含 ? 文本。
		if strings.Contains(u.RawQuery, "=") {
			u.RawQuery = ""
			u.ForceQuery = false
			u.Fragment = ""
			return u.Redacted()
		}
		return s
	}
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.Redacted()
}

// redactErrorToken 脱敏单个空白分隔的 token：
//   - 含 :// 的绝对 URL → redactURLForPrint（剥 query + 掩 userinfo 密码）；
//   - 无 scheme 但含 ? 且 query 中带 = 的相对/裸串（如 /foo?token=x、a?key=y）→
//     剥掉整个 query（url.Parse 对相对串也成立），无 ? 原样返回。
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
// 命中敏感键的值整体替换为脱敏串；其余字符串若能解析为带 query 的 URL
// 则剥 query；map/slice 递归处理。（ponytail: 用 any 树而非行级文本替换，
// 实现最短；键序/注释不保留是 subctl 既有 marshal 口径，本条不改。）
func redactYAMLValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if isSensitiveYAMLKey(k) {
				out[k] = maskKeyForCLI(fmt.Sprint(val))
				continue
			}
			out[k] = redactYAMLValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = redactYAMLValue(val)
		}
		return out
	case string:
		return stripURLQueryForRedact(t)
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
			data, err := yaml.Marshal(v.Interface())
			if err != nil {
				return err
			}
			var decoded any
			if err := yaml.Unmarshal(data, &decoded); err != nil {
				return fmt.Errorf("解析取值失败: %w", err)
			}
			// yaml 顶层标量/数组都走同一脱敏：标量时 maskSensitiveValue 已处理单键，
			// 容器时 redactYAMLValue 递归脱敏；两者叠加无害（标量 string 由 redact 剥 query）。
			out, err := yamlMarshal(redactYAMLValue(decoded))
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
		return stripURLQueryForRedact(s)
	}
	if cur.Kind() == reflect.Slice || cur.Kind() == reflect.Map || cur.Kind() == reflect.Struct {
		if raw, err := yaml.Marshal(v.Interface()); err == nil {
			var decoded any
			if err := yaml.Unmarshal(raw, &decoded); err == nil {
				return redactYAMLValue(decoded)
			}
		}
	}
	return v.Interface()
}

// setCmd 按点号路径写入配置值
var setCmd = &cli.Command{
	Name:  "set",
	Usage: "写入配置值，如: subctl set rename-node false",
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

		// 写入前拦未知枚举，避免坏值落盘后静默回退。
		if isRulePresetPath(path) && !config.IsKnownRulePreset(raw) {
			return fmt.Errorf("未知 rule-preset: %s（合法值: %s）", raw, strings.Join(config.KnownRulePresets(), ", "))
		}
		if isISPModePath(path) && !config.IsKnownISPMode(raw) {
			return fmt.Errorf("未知 isp-mode: %s（合法值: %s）", raw, strings.Join(config.KnownISPModes(), ", "))
		}
		// C2 CLI：全局 separator 是普通 string，空串无法表达显式空，
		// 实际生效仍回落默认 "|"——直接拒绝并指路组级写法，避免“已写入”假成功。
		// 组级 groups.N.separator 空串是合法三态（建空指针），不受此拦。
		if isGlobalSeparatorPath(path) && strings.TrimSpace(raw) == "" {
			return fmt.Errorf("全局 separator 置空无效（全局为普通字符串，空串实际生效默认分隔符 \"|\"）：如需显式空请写组级 groups.<序号>.separator \"\"，如需改全局分隔符请填非空值")
		}
		target, err := setPath(reflect.ValueOf(cfg), path, raw)
		if err != nil {
			return err
		}
		// C4/C9：保存前全量校验每组——组名合法且不重名、preset 合法、
		// URL 合法、块类型已知、isp-mode 已知。任一失败中止不落盘，
		// 杜绝 ../evil 这类坏名经 set 直达磁盘。
		if err := validateGroupsForSave(cfg); err != nil {
			return err
		}
		if err := saveConfig(c.String("config"), cfg); err != nil {
			return err
		}
		out, _ := yamlMarshal(maskSensitiveValue(target, path))
		fmt.Printf("已写入 %s = %s\n", path, maskIfSensitive(path, strings.TrimSpace(out)))
		return nil
	},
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
	for _, b := range cfg.NameBlocks {
		if !config.IsKnownNameBlockType(b.Type) {
			return fmt.Errorf("全局 name-blocks 未知类型: %s（合法值: %s）", b.Type, strings.Join(config.KnownNameBlockTypes(), ", "))
		}
	}
	return nil
}

// validateGroupsForSave 保存前全量校验每组（set 入口专用）：
// 组名合法（ValidateGroupName）且不重名、rule-preset 已知（空走默认）、
// 每条 URL 合法、name-blocks 类型已知、isp-mode 已知。
// 全局枚举由 validateGlobalsForSave 一并把关；错误文本统一脱敏，返回首个问题。
func validateGroupsForSave(cfg *config.Config) error {
	if err := validateGlobalsForSave(cfg); err != nil {
		return err
	}
	seen := make(map[string]bool, len(cfg.Groups))
	for _, g := range cfg.Groups {
		if err := config.ValidateGroupName(g.Name); err != nil {
			return fmt.Errorf("组名不合法: %s: %s", g.Name, redactErrorText(err.Error()))
		}
		if seen[g.Name] {
			return fmt.Errorf("组名重复: %s", g.Name)
		}
		seen[g.Name] = true
		if !config.IsKnownRulePreset(g.RulePreset) {
			return fmt.Errorf("组 %s 未知 rule-preset: %s（合法值: %s）", g.Name, g.RulePreset, strings.Join(config.KnownRulePresets(), ", "))
		}
		for _, u := range g.URLs {
			if err := config.ValidateSubURL(u); err != nil {
				return fmt.Errorf("组 %s 订阅 URL 不合法 %s: %s", g.Name, redactURLForPrint(u), redactErrorText(err.Error()))
			}
		}
		for _, b := range g.NameBlocks {
			if !config.IsKnownNameBlockType(b.Type) {
				return fmt.Errorf("组 %s name-blocks 未知类型: %s（合法值: %s）", g.Name, b.Type, strings.Join(config.KnownNameBlockTypes(), ", "))
			}
		}
		if g.ISPMode != nil && !config.IsKnownISPMode(*g.ISPMode) {
			return fmt.Errorf("组 %s 未知 isp-mode: %s（合法值: %s，空串表示继承）", g.Name, *g.ISPMode, strings.Join(config.KnownISPModes(), ", "))
		}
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
		parts := strings.Split(raw, ",")
		items := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				items = append(items, p)
			}
		}
		target.Set(reflect.ValueOf(items))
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

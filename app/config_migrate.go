package app

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"log/slog"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// v1/v2 统一视图：json/js 可能是字符串，也可能是列表
type singBoxConfigUnified struct {
	Version string `yaml:"version"`
	JSON    any    `yaml:"json"`
	JS      any    `yaml:"js"`
}

// 仅解析迁移相关字段
type migrateConfigView struct {
	SingboxLatest singBoxConfigUnified `yaml:"singbox-latest"`
	SingboxExtra  singBoxConfigUnified `yaml:"singbox-extra"`

	SingboxOld singBoxConfigUnified `yaml:"singbox-old"`

	KeepSuccessProxies *bool `yaml:"keep-success-proxies"`

	// rename-node 是大开关，已被拆成 enhanced-tag / unify-name / node-prefix 独立子项。
	// 这里仅用于检测旧配置是否存在，走 rewriteRenameNode 迁移。
	RenameNode *bool `yaml:"rename-node"`

	SubProcess struct {
		ResolveDomain any `yaml:"resolve-domain"`
	} `yaml:"sub-process"`

	MihomoOverwriteURL string `yaml:"mihomo-overwrite-url"`
	CronExpression     string `yaml:"cron-expression"`
	// 迁移期判断 Sub-Store 是否启用用它，不能用全局配置：
	// migrateConfig 在 loadConfig 之前执行，那时全局配置还是空的。
	SubStorePort string `yaml:"sub-store-port"`

	// 节点命名的四个散装旧字段。迁移完成后这些键从配置里删除，
	// 名字形态改由 name-blocks 的有序块列表决定。
	// 这里用指针区分「没配」与「配了 false」——只有真正配过的才迁移，
	// 否则新的空配置会被迁移逻辑凭空写出一堆块。
	EnhancedTag *bool   `yaml:"enhanced-tag"`
	UnifyName   *bool   `yaml:"unify-name"`
	NodePrefix  *string `yaml:"node-prefix"`
	Suffix      *string `yaml:"suffix"`
}

// singBoxConfigV1 仅用于重写 YAML 文本（json/js 统一为 []string）
type singBoxConfigV1 struct {
	Version string   `yaml:"version"`
	JSON    []string `yaml:"json"`
	JS      []string `yaml:"js"`
}

// migrateConfig 检测配置文件中的旧格式字段，若存在则原地升级并保存。
func (app *App) migrateConfig() error {
	// 整段「读-迁移改写-预检-写回」进 configWriteMu（AC-01）：
	// 迁移在启动链路最先跑，但与此同时热重载轮询/并发保存也可能在
	// 读同一份原文；无锁时迁移写回会静默覆盖并发写者的改动。
	// 本函数不调用 loadConfig / reload，无嵌套持锁问题。
	return app.withConfigWrite(func() error {
		return app.migrateConfigLocked()
	})
}

// migrateConfigLocked 是 migrateConfig 的锁内实现，调用方必须已持有 configWriteMu。
func (app *App) migrateConfigLocked() error {
	data, err := os.ReadFile(app.configPath)
	if err != nil {
		// appcore-12：只有文件不存在才放行；其余读错误显式返回，
		// 不得拿零值视图静默跑完全部迁移后回写。
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取配置文件做迁移失败: %w", err)
	}

	content := string(data)
	needWrite := false

	// 记录迁移类别
	migrated := []string{}

	var view migrateConfigView
	if err := yaml.Unmarshal(data, &view); err != nil {
		return fmt.Errorf("解析配置文件做迁移失败: %w", err)
	}

	// keep-success-proxies -> use-last-result
	if view.KeepSuccessProxies != nil {
		content = rewriteKeepSuccessProxies(
			content,
			*view.KeepSuccessProxies,
		)

		needWrite = true
		migrated = append(migrated, "keep-success-proxies")
		slog.Debug("keep-success-proxies 已迁移到新配置结构")
	}

	// rename-node（大开关）→ enhanced-tag / 删除
	// 旧语义：rename-node: true = 开启智能改名（国旗+国家角标）。
	// 迁移：true → enhanced-tag: true（沿用旧默认改名体验）；
	//       false → 删除该行（子项独立生效，全部关闭=不改名，与旧行为一致）。
	// 顶点与组内缩进都处理（rewriteRenameNode 按行匹配，保留原缩进）。
	if view.RenameNode != nil {
		content = rewriteRenameNode(content, *view.RenameNode)
		needWrite = true
		migrated = append(migrated, "rename-node")
		slog.Info("rename-node 已迁移为独立子项（enhanced-tag/unify-name/node-prefix）")
	}

	// 组名统一：display-name → remark（值不变，去掉组名与展示名的双字段）
	if newContent, changed := renameKeyLine(content, "display-name", "remark"); changed {
		content = newContent
		needWrite = true
		migrated = append(migrated, "display-name→remark")
	}

	// 节点标签：tag → suffix（后缀独立成键、移入命名模块）
	if newContent, changed := renameKeyLine(content, "tag", "suffix"); changed {
		content = newContent
		needWrite = true
		migrated = append(migrated, "tag→suffix")
	}

	// 节点命名：四个散装字段 → name-blocks 有序块列表。
	//
	// 必须放在 rename-node 与 tag→suffix 之后：那两步会新生成 enhanced-tag / suffix，
	// 先跑块迁移会漏掉它们，配置里留下半迁移状态。
	//
	// 组内的旧字段在 groups 列表里，顶层 view 解析不到，这里按行扫描整份文本。
	if hasAnyLegacyNameKey(content) {
		if newContent, changed := migrateLegacyNameFields(content); changed {
			content = newContent
			needWrite = true
			migrated = append(migrated, "name-blocks")
			slog.Info("旧命名字段已迁移为 name-blocks 块列表")
		}
	}

	// 死字段清账：两个键零消费点，直接删行。
	// 只有真正删掉行时才置 needWrite：注释或值里出现 `append-original-name:` 这类
	// 字面量时 dropKeyLineChanged 返回 changed=false，不得触发写盘与备份轮换。
	for _, deadKey := range []string{"append-original-name", "tag-ip-type"} {
		if newContent, changed := dropKeyLineChanged(content, deadKey); changed {
			content = newContent
			needWrite = true
			migrated = append(migrated, deadKey)
		}
	}

	// 自动升级 singbox-latest 到 1.14（支持 v1/v2）
	if view.SingboxLatest.Version != "" {
		latestVer := strings.TrimSpace(view.SingboxLatest.Version)
		latestJSON := extractString(view.SingboxLatest.JSON)
		latestJS := extractString(view.SingboxLatest.JS)

		isOfficialJSON := strings.Contains(latestJSON, "sinspired/sub-store-template")
		isOfficialJS := strings.Contains(latestJS, "sinspired/sub-store-template")

		major, minor := parseVersion(latestVer)

		needUpgrade :=
			versionLess(latestVer, 1, 14) ||
				(isOfficialJSON && (major != 1 || minor != 14)) ||
				(isOfficialJS && (major != 1 || minor != 14))

		if needUpgrade {
			slog.Info("singbox-latest 配置迁移到 1.14.x")

			newCfg := singBoxConfigV1{
				Version: "1.14",
				JSON: []string{
					"https://raw.githubusercontent.com/sinspired/sub-store-template/main/1.14.x/sing-box.json",
				},
				JS: []string{
					"https://raw.githubusercontent.com/sinspired/sub-store-template/main/1.14.x/sing-box.js",
				},
			}

			content = rewriteSingboxBlock(content, "singbox-latest", "singbox-latest", newCfg)
			needWrite = true
			migrated = append(migrated, "singbox")
		}

	}

	// singbox-old → extra 配置
	// singbox-old → singbox-extra 配置迁移
	if view.SingboxOld.Version != "" {
		oldVer := strings.TrimSpace(view.SingboxOld.Version)
		oldJSON := extractString(view.SingboxOld.JSON)
		oldJS := extractString(view.SingboxOld.JS)

		isOfficialJSON := strings.Contains(oldJSON, "sinspired/sub-store-template")
		isOfficialJS := strings.Contains(oldJS, "sinspired/sub-store-template")

		oldMajor, oldMinor := parseVersion(oldVer)

		var newCfg singBoxConfigV1
		doRewrite := true

		// 如果是官方 1.11 → 升级到 1.15-pre
		if oldMajor == 1 && oldMinor == 11 && (isOfficialJSON || isOfficialJS) {
			slog.Info("singbox-old 配置迁移到 singbox-extra (1.15.x)")
			newCfg = singBoxConfigV1{
				Version: "1.15-pre",
				JSON: []string{
					"https://raw.githubusercontent.com/sinspired/sub-store-template/main/1.15.x/sing-box.json",
				},
				JS: []string{
					"https://raw.githubusercontent.com/sinspired/sub-store-template/main/1.15.x/sing-box.js",
				},
			}
		} else {
			// 保持原版本，只改 key 名。
			//
			// app-core-7：config.SingBoxConfig 的 json/js 是单值 string
			//（config/config.go），迁成列表会让整份配置无法加载，只保留首项
			// 又会静默丢地址。这两个字段已无运行时消费方，宁可跳过迁移保留
			// 原文，也不做不可见的删减。
			oldJSONs := extractStrings(view.SingboxOld.JSON)
			oldJSs := extractStrings(view.SingboxOld.JS)
			if len(oldJSONs) > 1 || len(oldJSs) > 1 {
				slog.Warn("singbox-old 的 json/js 含多个地址，配置结构只支持单值，跳过该块迁移以保留原文",
					"json_count", len(oldJSONs), "js_count", len(oldJSs))
				doRewrite = false
			} else {
				newCfg = singBoxConfigV1{
					Version: oldVer,
					JSON:    oldJSONs,
					JS:      oldJSs,
				}
			}
		}

		if doRewrite {
			// 重写块：把 singbox-old 改成 singbox-extra
			content = rewriteSingboxBlock(content, "singbox-old", "singbox-extra", newCfg)
			needWrite = true
			migrated = append(migrated, "singbox-extra")
		}
	}

	// resolve-domain 布尔 → 新对象格式迁移（含注释）
	// 这里用统一视图判断类型：bool = 旧格式；map = 新格式
	switch v := view.SubProcess.ResolveDomain.(type) {
	case bool:
		content = rewriteResolveDomain(content, v)
		needWrite = true
		migrated = append(migrated, "resolve-domain")
	case map[string]any, map[any]any:
		// 已是新对象格式，跳过
	default:
		// 不存在或其他类型，跳过
	}

	// 迁移 mihomo-overwrite-url 文件名
	if view.MihomoOverwriteURL != "" {
		old := view.MihomoOverwriteURL

		// 只替换文件名，不动前缀
		new := old

		if before, ok := strings.CutSuffix(old, "Sinspired_Rules_CDN.yaml"); ok {
			new = before + "Mihomo-Rules-CDN.yaml"
		} else if strings.HasSuffix(old, "Sinspired_Rules_Lite_CDN.yaml") {
			new = strings.TrimSuffix(old, "Sinspired_Rules_Lite_CDN.yaml") + "Mihomo-Rules-Lite-CDN.yaml"
		}

		if new != old {
			content = rewriteMihomoOverwriteURL(content, new)
			needWrite = true
			migrated = append(migrated, "mihomo-overwrite-url")
			slog.Debug("mihomo-overwrite-url 已迁移为新规则文件名")
		}
	}

	// 迁移 cron-expression 频率
	if strings.TrimSpace(view.CronExpression) == "0 4,16 * * *" {
		newCron := "0 4 */2 * *"
		content = rewriteCronExpression(content, newCron)
		needWrite = true
		migrated = append(migrated, "cron-expression")
		slog.Debug("cron-expression 已迁移为每两天的凌晨四点")
	}

	// 补齐测速地址：缺省时写 random，避免所有组的测速被静默关掉。
	// 仅在配置文件里完全没有该键、或键存在但值为空时补；
	// 用户显式写成 "" 或具体地址都不动。
	if newContent, changed := ensureSpeedTestURL(content); changed {
		content = newContent
		needWrite = true
		migrated = append(migrated, "speed-test-url")
		slog.Info("speed-test-url 缺省，已补为 random（内置测速地址随机挑选）")
	}

	// 写回文件
	//
	// 【修复 2026-11-30】写前做两层保护：
	//  1. YAML 合法性校验 —— 迁移是纯文本行操作，很容易写出重复键
	//     （rewriteRenameNode 曾经在 enhanced-tag 已存在时再写一条，
	//     goccy 报 `mapping key already defined`，服务再也起不来）。
	//     校验不通过就不写盘，宁可迁移不生效也不能把配置毁掉。
	//  2. 原子写 —— 这是启动链路必经的一步，裸 os.WriteFile 在断电/磁盘满/
	//     OOM kill 时会留下半截 config.yaml，同样导致服务起不来。
	if needWrite {
		typed := *config.OriginDefaultConfig
		if perr := yaml.Unmarshal([]byte(content), &typed); perr != nil {
			slog.Error("迁移后的配置无法解析，已放弃写回（原文件保持不变）", "error", perr)
			return perr
		}
		if _, berr := backupConfigFile(app.configPath); berr != nil {
			slog.Warn("迁移写盘前备份失败，继续写入", "err", berr)
		}
		if err := writeFileAtomic(app.configPath, []byte(content), 0o600); err != nil {
			slog.Error("配置文件迁移失败", "error", err)
			return err
		}
		joined := ""
		if len(migrated) == 1 {
			joined = migrated[0]
		} else if len(migrated) > 1 {
			joined = strings.Join(migrated, ",")
		}

		slog.Info("配置文件迁移完成", "config", joined)
	}

	return nil
}

// parseVersion 提取主版本号（major.minor）
// 支持：1.14 / 1.14.x / 1.14.33 / v1.14 / v1.14.12 / v1.14
func parseVersion(raw string) (major int, minor int) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0
	}

	// 提取数字版本：匹配 1.14 / v1.14 / 1.14.x / 1.14.33
	re := regexp.MustCompile(`(\d+)\.(\d+)`)
	m := re.FindStringSubmatch(raw)
	if len(m) < 3 {
		return 0, 0
	}

	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	return
}

// versionLess 判断是否低于目标版本（major.minor）
func versionLess(raw string, targetMajor, targetMinor int) bool {
	major, minor := parseVersion(raw)
	if major == 0 && minor == 0 {
		return true // 无效版本 → 视为过旧
	}
	if major < targetMajor {
		return true
	}
	if major == targetMajor && minor < targetMinor {
		return true
	}
	return false
}

// 提取字符串或列表的第一个元素
func extractString(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case []any:
		if len(val) > 0 {
			if s, ok := val[0].(string); ok {
				return s
			}
		}
	}
	return ""
}

// extractStrings 取字符串或列表的全部字符串元素。
//
// app-core-7：extractString 只取首项，迁移「只改 key 名」的分支会把多地址
// 配置静默压成一条。非字符串元素跳过（与 extractString 的类型断言同口径）。
func extractStrings(v any) []string {
	switch val := v.(type) {
	case string:
		return []string{val}
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// firstOrEmpty 取列表首项，空列表返回空串（避免下标越界）。
func firstOrEmpty(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// rewriteSingboxBlock 在原始 yaml 文本中找到指定 singbox 块并替换。
func rewriteSingboxBlock(content, blockKey, newBlockKey string, v1 singBoxConfigV1) string {
	lines := strings.Split(content, "\n")
	var newLines []string

	inBlock := false
	blockIndent := -1

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// 匹配目标块的起始位置
		if !inBlock && trimmed == blockKey+":" {
			inBlock = true
			blockIndent = len(line) - len(strings.TrimLeft(line, " \t"))

			// 原地安全重命名 BlockKey，不影响前面的缩进
			if newBlockKey != "" && blockKey != newBlockKey {
				line = strings.Replace(line, blockKey+":", newBlockKey+":", 1)
			}
			newLines = append(newLines, line)
			continue
		}

		if inBlock {
			if trimmed == "" {
				newLines = append(newLines, line)
				continue
			}

			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			// 缩进回到或小于块起始级别，说明已离开该区块
			if indent <= blockIndent {
				inBlock = false
			} else {
				keyIndent := strings.Repeat(" ", indent)
				switch {
				case strings.HasPrefix(trimmed, "version:"):
					newLines = append(newLines, keyIndent+"version: \""+v1.Version+"\"")
					continue

				case strings.HasPrefix(trimmed, "json:"):
					// app-core-7：必须加引号，否则 URL 里的 `#` 被当注释截断。
					newLines = append(newLines, keyIndent+"json: "+quoteYAMLScalar(firstOrEmpty(v1.JSON)))
					// 清除多行数组残余
					i = skipArrayElements(lines, i+1, indent)
					continue

				case strings.HasPrefix(trimmed, "js:"):
					newLines = append(newLines, keyIndent+"js: "+quoteYAMLScalar(firstOrEmpty(v1.JS)))
					// 清除多行数组残余
					i = skipArrayElements(lines, i+1, indent)
					continue

				default:
					newLines = append(newLines, line)
					continue
				}
			}
		}

		// 不在修改目标块内的，原样保留
		newLines = append(newLines, line)
	}

	return strings.Join(newLines, "\n")
}

// skipArrayElements 用于向后探测并跳过属于原 json/js 的列表元素 (如 `- url...`)
func skipArrayElements(lines []string, startIndex int, keyIndent int) int {
	lastIndex := startIndex - 1
	for j := startIndex; j < len(lines); j++ {
		line := lines[j]
		if strings.TrimSpace(line) == "" {
			lastIndex = j
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))

		// 如果是 `- xxx` 列表项且缩进 >= key，或是单纯因为折行导致的更大缩进，都认为是同一级配置，予以前跳。
		isListItem := strings.HasPrefix(strings.TrimSpace(line), "-")
		if (isListItem && indent >= keyIndent) || indent > keyIndent {
			lastIndex = j
			continue
		}
		// 遇到新的同级或上级 key，停止跳过
		break
	}
	return lastIndex
}

// rewriteResolveDomain resolve-domain: bool → 新对象格式迁移（标准 YAML 注释风格）
func rewriteResolveDomain(content string, oldValue bool) string {
	lines := strings.Split(content, "\n")

	// 找到 sub-process 块
	blockStart := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "sub-process:" {
			blockStart = i
			break
		}
	}
	if blockStart < 0 {
		return content
	}

	blockIndent := len(lines[blockStart]) - len(strings.TrimLeft(lines[blockStart], " \t"))

	for i := blockStart + 1; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent <= blockIndent {
			break
		}

		if strings.HasPrefix(strings.TrimSpace(line), "resolve-domain:") {

			keyIndent := strings.Repeat(" ", indent)

			newBlock := []string{
				keyIndent + "  # DNS 解析操作",
				keyIndent + "resolve-domain:",
				keyIndent + "  # 是否开启 DNS 解析",
				keyIndent + "  enable: " + strings.ToLower(strconv.FormatBool(oldValue)),
				keyIndent + "  # DNS 服务商（ali / cloudflare / google）",
				keyIndent + "  provider: ali",
				keyIndent + "  # 并发数，默认10，在代理软件中不要超过20",
				keyIndent + "  concurrency: 10",
				keyIndent + "  # 超时（毫秒），默认8000",
				keyIndent + "  timeout: 8000",
				keyIndent + "  # EDNS 设置",
				keyIndent + "  edns: \"\"",
				keyIndent + "  # 解析类型 ipv4 / ipv6",
				keyIndent + "  type: ipv4",
				keyIndent + "  # 缓存策略",
				keyIndent + "  cache: enable",
				keyIndent + "  # 缓存时长(秒)",
				keyIndent + "  cache-ttl: 3600",
			}

			lines[i] = newBlock[0]

			newLines := append([]string{}, lines[:i+1]...)
			newLines = append(newLines, newBlock[1:]...)
			newLines = append(newLines, lines[i+1:]...)
			return strings.Join(newLines, "\n")
		}
	}

	return content
}

// rewriteMihomoOverwriteURL 在原始 YAML 文本中替换 mihomo-overwrite-url 的值
func rewriteMihomoOverwriteURL(content, newURL string) string {
	lines := strings.Split(content, "\n")

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "mihomo-overwrite-url:") {

			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			keyIndent := strings.Repeat(" ", indent)

			lines[i] = keyIndent + "mihomo-overwrite-url: " + newURL
			return strings.Join(lines, "\n")
		}
	}

	return content
}

// ensureAPIKeyPersisted 在 api-key 为空且将生成随机值时，把生成的值写进配置。
//
// 【修复 2026-12-04】此前 ensureAPIKey 只把随机 key 写进内存：
//
//	config.yaml.example 默认 `api-key: ''` → 首次启动生成随机 key（仅内存）
//	→ 重启后磁盘上仍为空 → 再生成一个新 key
//
// 后果是每次重启 api-key 都变，而 subscription-key 留空时
// SubscriptionToken() 直接回退到 api-key —— **所有订阅链接随每次重启集体失效**。
// 日志又用 maskSecret 打码，用户拿不到新 key，只能手动去翻配置文件。
//
// 这类「内存态随机值必须落盘才稳定」的问题仍走同一条迁移链，
// 共享 YAML 预检 + 原子写的保护。
//
// 只处理「键存在但值为空」与「键完全缺失」两种情况；
// 用户显式写了非空值、或通过环境变量 API_KEY 提供时都不动
// （env 是部署者显式提供的稳定来源，不需要也不应该写进配置文件）。
func ensureAPIKeyPersisted(content, generatedKey string) (string, bool) {
	return ensureTopLevelSecretPersisted(content, "api-key", generatedKey, func(existing string) bool {
		return existing != ""
	})
}

// ensureSubscriptionKeyPersisted 与 ensureAPIKeyPersisted 同构：把自动生成的
// 订阅专用凭据写进配置。
//
// 【安全修复 2026-12-13】此前 subscription-key 留空时 SubscriptionToken()
// 回退到 api-key，于是每份订阅产物都内嵌管理凭据。现在留空即自动生成独立值
// 并落盘，跨重启稳定，且永不与管理凭据同值。
//
// 【修复 APPWEB-1】判据必须与生成端一致，且读的是磁盘值：api-key 与
// subscription-key 相等时同样要替换。旧实现只判空，等值配置下生成端每次
// 启动/热重载都换新值、磁盘却永远保持旧值，此前分发的订阅链接全部 401。
func ensureSubscriptionKeyPersisted(content, generatedKey string) (string, bool) {
	apiKey := topLevelScalarValue(content, "api-key")
	return ensureTopLevelSecretPersisted(content, "subscription-key", generatedKey, func(existing string) bool {
		return !needReplaceSubscriptionKey(existing, apiKey)
	})
}

// needReplaceSubscriptionKey 是订阅凭据「是否需要重新生成/写回」的唯一判据。
//
// 生成端（server.go 的 ensureSubscriptionKey）判内存值，写回端
// （ensureSubscriptionKeyPersisted）判磁盘值，两处必须一致：
// 曾经生成端判「空或等于 api-key」、写回端只判空，于是两者相等时
// 内存每轮被换成新值、磁盘永远是旧值，/group 鉴权、provider 直链与导出接口
// 读的都是内存值，重启或保存后此前分发的订阅链接全部失效。
//
// 非空且与 api-key 不同的独立值一律保留：那是用户自己的选择。
func needReplaceSubscriptionKey(sub, api string) bool {
	sub = strings.TrimSpace(sub)
	return sub == "" || sub == strings.TrimSpace(api)
}

// topLevelScalarValue 取顶层键的标量值（剥引号与行尾注释）；键缺失返回空串。
func topLevelScalarValue(content, key string) string {
	for _, line := range strings.Split(content, "\n") {
		if hasTopLevelKey(line, key) {
			_, value, _ := topLevelScalar(line, key)
			return value
		}
	}
	return ""
}

// ensureTopLevelSecretPersisted 是上面两个函数的共同实现：定位顶层键，
// keep(existing) 为假时用生成值重写，键完全缺失时追加到文件末尾。
//
// keep 由调用方给出策略（api-key 只填空值；subscription-key 还要拆开与
// api-key 等值的配置），本函数只做文本改写，不自行决定是否覆盖用户的值。
func ensureTopLevelSecretPersisted(content, key, generatedKey string, keep func(existing string) bool) (string, bool) {
	if strings.TrimSpace(generatedKey) == "" {
		return content, false
	}

	lines := strings.Split(content, "\n")
	cr := ""
	if strings.HasSuffix(content, "\r\n") || strings.Contains(content, "\r\n") {
		cr = "\r"
	}

	foundIdx := -1
	for i, line := range lines {
		// 只认顶层键：必须顶格，避免误改到 isp-check-api-key-ipapi 这类子键
		if hasTopLevelKey(line, key) {
			foundIdx = i
			break
		}
	}

	if foundIdx >= 0 {
		// 【修复 2026-12-12】取值必须剥行尾注释与引号（见 topLevelScalar）。
		// 配置写成 [api-key: # 待填]（键 + 行尾注释，YAML 解析结果是 null）时，
		// 旧实现取到 "# 待填" 判非空、认定用户已配置直接返回；而内存里的
		// APIKey 是空的，于是 ensureAPIKey 每次热重载/重启都生成新的随机值，
		// 全量订阅链接与外部脚本凭证集体失效，日志又用 maskSecret 打码。
		_, value, _ := topLevelScalar(lines[foundIdx], key)
		if keep(value) {
			return content, false // 调用方的策略要求保留现值
		}
		lines[foundIdx] = setTopLevelScalar(lines[foundIdx], key, generatedKey, cr)
		return strings.Join(lines, "\n"), true
	}

	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + key + `: "` + generatedKey + `"` + cr + "\n", true
}

// ensureSpeedTestURL 保证顶层 speed-test-url 有可用值。
//
// 该键留空会让所有组的测速静默关闭（config/group.go 的
// CheckSpeed = global.SpeedTestURL != ""），而空白配置里不写这个键时
// 用户根本无从察觉测速没开。这里在启动时补 random（从内置测速地址里随机挑），
// 显式留空（写成 ""）则视为用户有意关闭，不覆盖。
func ensureSpeedTestURL(content string) (string, bool) {
	lines := strings.Split(content, "\n")
	cr := ""
	if strings.HasSuffix(content, "\r\n") || strings.Contains(content, "\r\n") {
		cr = "\r"
	}

	foundIdx := -1
	for i, line := range lines {
		// 只认顶格键：组内同名子键不属于这一层配置，误改会把该行挪到顶层。
		if hasTopLevelKey(line, "speed-test-url") {
			foundIdx = i
			break
		}
	}

	if foundIdx >= 0 {
		// 有该键：剥掉行尾注释后「什么都没写」才补。
		// 写成 '' / "" 或具体地址都视为用户意图，保持原样。
		//
		// 【修复 2026-12-12】此前不剥注释：写成 [speed-test-url: # 关闭测速] 时
		// 取到 "# 关闭测速" 判非空而跳过，而 YAML 侧该键解析成 null →
		// SpeedTestURL 为空 → config/group.go 的 CheckSpeed 让所有组静默关掉测速。
		raw, _, _ := topLevelScalar(lines[foundIdx], "speed-test-url")
		// null / ~ 是 YAML 空值（解析后 SpeedTestURL 为空、所有组测速被关闭），
		// 与「什么都没写」同处理；显式 '' / "" 或具体地址仍视为用户意图。
		if raw != "" && !yamlNullLiteral(raw) {
			return content, false
		}
		lines[foundIdx] = setTopLevelScalar(lines[foundIdx], "speed-test-url", "random", cr)
		return strings.Join(lines, "\n"), true
	}

	// 没有该键：追加到文件末尾
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + `speed-test-url: "random"` + cr + "\n", true
}

// stripInlineComment 剥掉 YAML 行尾注释（「空白 + #」之后的部分）。
//
// 引号内的 # 属于值，不剥；URL 片段（.../t.bin#frag）不以空白开头，
// 也不会被当成注释截断 —— 判据是「空白 + #」而不是裸 #。
// inlineCommentIndex 返回行内注释起始的 '#' 下标（引号内的 # 不算），
// 无注释返回 -1。剥离与「保留注释」两侧共用同一判据（app-core-3）。
func inlineCommentIndex(s string) int {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return i
		}
	}
	return -1
}

func stripInlineComment(s string) string {
	if i := inlineCommentIndex(s); i >= 0 {
		return strings.TrimRight(s[:i], " \t")
	}
	return s
}

// hasTopLevelKey 判断该行是否是顶格（零缩进）的 key: 行。
func hasTopLevelKey(line, key string) bool {
	body := strings.TrimSuffix(line, "\r")
	if len(body)-len(strings.TrimLeft(body, " \t")) != 0 {
		return false
	}
	return strings.HasPrefix(body, key+":")
}

// yamlNullLiteral 判断 raw 是否是未加引号的 YAML 空值字面量
// （null / Null / NULL / ~）。raw 是剥掉行尾注释后的原文（含引号），
// 因此带引号的 "null" 不会被误判。
func yamlNullLiteral(raw string) bool {
	switch strings.ToLower(raw) {
	case "null", "~":
		return true
	}
	return false
}

// topLevelScalar 取顶格键 key 的标量部分。
//
// raw 是剥掉行尾注释后的原始文本（含引号）：raw 为空表示「键后什么都没写」，
// 这是「用户留空待填」的判据；raw 非空而 value 为空则形如 ” 或 ""（显式空值）。
// indent 是原行缩进，重写时必须保留，否则键会被挪到顶层破坏 YAML 结构。
func topLevelScalar(line, key string) (raw, value, indent string) {
	body := strings.TrimSuffix(line, "\r")
	indent = body[:len(body)-len(strings.TrimLeft(body, " \t"))]
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(body), key+":"))
	raw = strings.TrimSpace(stripInlineComment(rest))
	value = strings.Trim(raw, "\"'")
	// 未加引号的 null / ~ 在 YAML 语义里是空值：不能当成「已配置」，
	// 否则 api-key/subscription-key 每轮重启换新、speed-test-url 被静默关闭。
	if yamlNullLiteral(raw) {
		value = ""
	}
	return raw, value, indent
}

// setTopLevelScalar 用「原缩进 + key: "val"」重写整行，并保留行尾 \r。
// 原行尾注释一并丢弃：值已被替换，旧注释描述的是旧值。
func setTopLevelScalar(line, key, val, cr string) string {
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	return indent + key + ": \"" + val + "\"" + cr
}

// rewriteCronExpression 在原始 YAML 文本中替换 cron-expression 的值
func rewriteCronExpression(content, newCron string) string {
	lines := strings.Split(content, "\n")

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "cron-expression:") {

			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			keyIndent := strings.Repeat(" ", indent)

			// YAML 中含有通配符(如 *)的字符串建议加双引号避免被识别为 Alias 抛错
			lines[i] = keyIndent + "cron-expression: \"" + newCron + "\""
			return strings.Join(lines, "\n")
		}
	}

	return content
}

// rewriteKeepSuccessProxies 迁移旧配置
//
// keep-success-proxies: true
//
// ->
//
// use-last-result: true
// use-history-result: false
func rewriteKeepSuccessProxies(content string, oldValue bool) string {
	lines := strings.Split(content, "\n")

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "keep-success-proxies:") {
			start := i

			// 回溯删除紧邻的注释
			for start > 0 {
				prev := strings.TrimSpace(lines[start-1])

				if strings.HasPrefix(prev, "#") || prev == "" {
					start--
					continue
				}

				break
			}

			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			keyIndent := strings.Repeat(" ", indent)

			newBlock := []string{
				"",
				keyIndent + "# 是否加载上次检测结果(all.yaml)",
				keyIndent + "use-last-result: " + strconv.FormatBool(oldValue),
				"",
				keyIndent + "# 是否加载并保存历史检测结果(history.yaml)",
				keyIndent + "use-history-result: false",
			}

			out := append([]string{}, lines[:start]...)
			out = append(out, newBlock...)
			out = append(out, lines[i+1:]...)

			return strings.Join(out, "\n")
		}
	}

	return content
}

// rewriteRenameNode 把旧大开关 rename-node 迁移到独立子项：
//   - oldValue=true  → 该行替换为同缩进的 enhanced-tag: true（沿用「默认改名」体验）
//   - oldValue=false → 删除该行（及紧邻上方的注释）
//
// 替换前先移除同缩进的已有 enhanced-tag 行：旧配置可能同时有
// `rename-node: true` 与手动开过的 `enhanced-tag: true`，不删会写出重复键。
//
// 按行匹配 + 保留缩进，因此顶层与组内（如 groups: 下的嵌套）都能正确处理。
func rewriteRenameNode(content string, oldValue bool) string {
	lines := strings.Split(content, "\n")

	// 【修复 2026-11-30】遍历**所有** rename-node，而不是命中第一处就返回。
	//
	// 原实现 `return` 在第一处，而配置文件里「组级」与「顶层」通常各有一处
	// rename-node —— 结果每次启动只迁完第一处，需要启动两次才迁完
	// （每次都伴随一次配置写盘与可能的恢复循环）。
	//
	// 实现方式：逐行重建输出。遇到 rename-node 行就按块边界规则决定
	// 「写一条 enhanced-tag」还是「只删掉这一行」；其它行原样保留。
	// 这样天然不会写出重复键（每个 rename-node 只在其所属块内补一次），
	// 也不会跨块误删（块的判定只看缩进层级）。
	var out []string
	out = make([]string, 0, len(lines))

	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "rename-node:") {
			out = append(out, lines[i])
			continue
		}

		// 回溯删除紧邻上方的注释（与 rewriteKeepSuccessProxies 一致）。
		// 由于 out 是逐行累积的，这里等价于把 out 尾部满足条件的行弹出。
		for len(out) > 0 {
			prev := out[len(out)-1]
			pt := strings.TrimSpace(prev)
			if strings.HasPrefix(pt, "#") || pt == "" {
				out = out[:len(out)-1]
				continue
			}
			break
		}

		// 保留原缩进
		indent := len(lines[i]) - len(strings.TrimLeft(lines[i], " \t"))
		keyIndent := strings.Repeat(" ", indent)

		// 【修复 2026-11-30】此前这里有两个叠加缺陷：
		//
		// ① 只在 rename-node **之后**找同缩进的 enhanced-tag，看不到**之前**的。
		//    配置写 `enhanced-tag: false` 在 `rename-node: true` 之上时，
		//    迁移会写出两个同缩进 enhanced-tag，goccy 报
		//    `mapping key "enhanced-tag" already defined`，服务再也起不来。
		//
		// ② 扫描循环一直跑到文件末尾、没有块边界判断，
		//    会删掉**后续所有组**同缩进的 enhanced-tag，
		//    导致第二组及之后的组静默回退到全局默认值。
		//
		// 现在：只在「同一个 YAML 块」内去重，且前后都看。
		// 块边界的判据与 hasKeyAtIndent 完全一致（lineIndent < indent 才算出块），
		// 因此同缩进的兄弟键（enabled / enhanced-tag / ...）都算在同一个块内。
		blockStart := 0
		for j := i - 1; j >= 0; j-- {
			lineIndent := len(lines[j]) - len(strings.TrimLeft(lines[j], " \t"))
			if lineIndent < indent && strings.TrimSpace(lines[j]) != "" {
				blockStart = j + 1
				break
			}
		}
		blockEnd := len(lines)
		for j := i + 1; j < len(lines); j++ {
			lineIndent := len(lines[j]) - len(strings.TrimLeft(lines[j], " \t"))
			if strings.TrimSpace(lines[j]) != "" && lineIndent < indent {
				blockEnd = j
				break
			}
		}

		// 在本块内寻找已存在的同缩进 enhanced-tag（前或后）
		hasEnhancedTag := false
		for j := blockStart; j < blockEnd; j++ {
			if j == i {
				continue
			}
			lineIndent := len(lines[j]) - len(strings.TrimLeft(lines[j], " \t"))
			if lineIndent == indent && strings.HasPrefix(strings.TrimSpace(lines[j]), "enhanced-tag:") {
				hasEnhancedTag = true
				break
			}
		}

		// 已存在同块 enhanced-tag 时：只删除 rename-node 行本身，不写出新键。
		// 这保留了用户已经写好的 enhanced-tag 值（可能是 false），
		// 而不是用迁移默认的 true 覆盖它。
		//
		// 注意：回溯删除的注释行在 [start, i) 区间内，这里要一并跳过，
		// 因此尾部不能简单 append(lines[i+1:]) —— 那样会把注释也留下。
		// 外层循环会在 i 前进时自然跳过 rename-node 行（我们在这里不 append 它）。
		if oldValue && !hasEnhancedTag {
			out = append(out, keyIndent+"enhanced-tag: true")
		}
		// 不 append lines[i]：那一行就是 rename-node，要被删掉。
		continue
	}

	return strings.Join(out, "\n")
}

// renameKeyLine 把每一处「旧键」按行改写成「新键」，保留原缩进与原值。
// 匹配用 trimmed 前缀，因此顶层与 groups: 下的嵌套都覆盖；
// 原文里若已存在同缩进的目标键，则删除旧键而不写出重复键。
// 返回改写后的内容与「是否真的发生了改写」，供调用方决定是否写回文件。
func renameKeyLine(content, oldKey, newKey string) (string, bool) {
	lines := strings.Split(content, "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, oldKey+":") {
			continue
		}
		// 只改键名，值原样保留（含行尾注释）
		valuePart := strings.TrimPrefix(trimmed, oldKey+":")
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		// 保留行尾 \r：Windows 下配置是 CRLF，丢弃会让该行变 LF、全文件行尾混杂
		eol := ""
		if strings.HasSuffix(line, "\r") {
			eol = "\r"
		}
		// 同一块内若已有目标键，说明配置里两个键并存，此时删除旧键而不是再写一个
		if hasKeyAtIndent(lines, i, newKey, indent) {
			lines[i] = eol
			changed = true
			continue
		}
		lines[i] = strings.Repeat(" ", indent) + newKey + ":" + valuePart + eol
		changed = true
	}
	return strings.Join(lines, "\n"), changed
}

// hasKeyAtIndent 判断 lines[idx] 所在的 YAML 块内是否存在指定缩进的键。
// 判重必须限定在同一个块内：整份文件里每个组都有同样的缩进，
// 若按整文件搜索，第二组的 display-name 会被第一组已生成的 remark 当成重复键而误删。
// 块的起点 = 向上回溯直到遇到缩进更浅的行（该行即块头）。
func hasKeyAtIndent(lines []string, idx int, key string, indent int) bool {
	start := 0
	for j := idx - 1; j >= 0; j-- {
		lineIndent := len(lines[j]) - len(strings.TrimLeft(lines[j], " \t"))
		if lineIndent < indent && strings.TrimSpace(lines[j]) != "" {
			start = j + 1
			break
		}
	}
	for j := start; j < len(lines); j++ {
		lineIndent := len(lines[j]) - len(strings.TrimLeft(lines[j], " \t"))
		trimmed := strings.TrimSpace(lines[j])
		if trimmed == "" {
			continue
		}
		if lineIndent < indent {
			break // 走出当前块
		}
		if lineIndent == indent && strings.HasPrefix(trimmed, key+":") {
			return true
		}
	}
	return false
}

// dropKeyLine 保留旧签名供既有调用方/单测使用；需要判断是否真的改动时用
// dropKeyLineChanged。
func dropKeyLine(content, key string) string {
	out, _ := dropKeyLineChanged(content, key)
	return out
}

// dropKeyLineChanged 删除每一处指定键，连同紧邻上方属于该字段的注释块，
// 并返回「是否真的删掉了行」。用于清理零消费点的死字段
// （append-original-name / tag-ip-type）。
//
// 只删「key 行 + 它上方的连续注释」，不碰空行，也不碰键行之后的注释
// —— 那些注释很可能属于下一个字段，误删会连累无关配置的说明。
//
// 返回 changed 而不是让调用方用 strings.Contains 判存在：注释或标量值里
// 出现 `key:` 字面量时并不会被删，若据此置 needWrite 会无改动写盘并轮换 .bak。
func dropKeyLineChanged(content, key string) (string, bool) {
	lines := strings.Split(content, "\n")
	// 先标记所有要删除的行号
	drop := make([]bool, len(lines))
	changed := false
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), key+":") {
			continue
		}
		drop[i] = true
		changed = true
		// 回溯删除紧邻上方的连续注释（遇到空行或非注释即停）
		for j := i - 1; j >= 0; j-- {
			prev := strings.TrimSpace(lines[j])
			if !strings.HasPrefix(prev, "#") {
				break
			}
			drop[j] = true
		}
	}
	if !changed {
		return content, false
	}
	kept := make([]string, 0, len(lines))
	for i, line := range lines {
		if drop[i] {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n"), true
}

// replaceTopLevelSection 用新内容替换 YAML 文本里某个顶层键的整段，其余行原样保留。
//
// 【为什么需要它】
// saveGroupsHandler 与 toggleGroupHandler 原先的做法是
// yaml.Unmarshal 整份文件成 map、改 groups 键、再 yaml.Marshal 写回。
// 实测 goccy/go-yaml 的 Marshal 不保留注释：124 字节的样本重新序列化后只剩
// 48 字节，注释全部消失。于是用户在 WebUI 点一次「启用/禁用某个组」，
// config.yaml 里 400 行注释（那本身就是这个项目的配置文档）就永久没了，
// 且不可恢复。
//
// 本函数只替换目标顶层键的**值区间**，文件里其它所有行——包括注释、空行、
// 别的键的排版与行尾注释——都原样保留，与 config_migrate.go 全程走行级
// 文本操作的既有口径一致。
//
// 参数：
//
//	content  - 原始 YAML 全文（可能含 CRLF）
//	key      - 顶层键名，不含冒号
//	newBlock - 该键的完整新内容，**必须自带 "key:" 行**，且行尾风格与原文一致
//
// 返回替换后的全文。若原文里找不到该键，把整段追加到末尾（调用方负责判断
// 是否属于异常情况）。
func replaceTopLevelSection(content, key, newBlock string) string {
	lines := strings.Split(content, "\n")
	crlf := strings.Contains(content, "\r\n")

	// 拆行后每行末尾残留 \r（CRLF 文件），判前缀前必须剥掉，
	// 否则 "groups:\r" 匹配不上 "groups:"，整个函数找不到目标段。
	stripCR := func(s string) string {
		if crlf {
			return strings.TrimSuffix(s, "\r")
		}
		return s
	}

	// 定位顶层键所在行：行首零缩进、以 "key:" 开头
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(stripCR(line), key+":") {
			start = i
			break
		}
	}
	if start < 0 {
		// 没有该键：追加到末尾，前置一个空行分隔。
		//
		// 行尾必须整段跟随原文（app-core-5）：旧实现 block 转 CRLF 后最后一行
		// 仍不含 \r，return 里补的是裸 "\n"；原文无结尾换行时分隔符也是裸 LF。
		// 两种都会让 CRLF 文件末尾混入 LF。
		eol := "\n"
		if crlf {
			eol = "\r\n"
		}
		block := strings.ReplaceAll(newBlock, "\n", eol)
		if !strings.HasSuffix(block, eol) {
			block += eol
		}
		if strings.HasSuffix(content, "\n") {
			return content + block
		}
		return content + eol + block
	}

	// 找段结束：下一个「行首零缩进且形如 key:」的顶层键；注释与空行归属前一键，
	// 因此遇到注释不算结束（它们可能属于下一键的说明，也可能是本段内部的说明）。
	// 这里取「下一个顶层键所在行」为界，注释随下一键一起保留在尾部。
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		raw := stripCR(lines[i])
		// 顶层键判据：零缩进、非空、非注释、非列表项、含冒号。
		//
		// 「非列表项」这一条是关键：groups 段的内容形如
		//   - name: hneko
		// 首字符是 '-' 而非缩进，若只看「非空非注释含冒号」，
		// 列表项会被误判成新的顶层键，导致本段只替换到第一个列表项为止，
		// 后面的组原样留在文件里（实测表现为新旧组同时存在）。
		if len(raw) > 0 && raw[0] != ' ' && raw[0] != '\t' && raw[0] != '-' &&
			!strings.HasPrefix(raw, "#") && strings.Contains(raw, ":") {
			end = i
			break
		}
	}

	// 把原段尾部的**注释与空行**留回去（它们常是给下一个键的说明）
	tailStart := end
	for tailStart > start+1 {
		t := strings.TrimSpace(stripCR(lines[tailStart-1]))
		if t == "" || strings.HasPrefix(t, "#") {
			tailStart--
			continue
		}
		break
	}

	block := newBlock
	if crlf {
		// 先把 \n 转成 \r\n，再按 \n 拆行，这样每行末尾都带 \r。
		// 关键：拆行后**最后一行也要带 \r**，否则它与后续行 Join 时
		// 会变成裸 LF，破坏整个文件的 CRLF 一致性（Windows 下编辑器会显示「混合行尾」）。
		block = strings.ReplaceAll(block, "\n", "\r\n")
	}
	blockLines := strings.Split(block, "\n")
	if crlf && len(blockLines) > 0 {
		last := len(blockLines) - 1
		if !strings.HasSuffix(blockLines[last], "\r") {
			blockLines[last] += "\r"
		}
	}

	out := make([]string, 0, len(lines)+len(blockLines))
	out = append(out, lines[:start]...)
	out = append(out, blockLines...)
	out = append(out, lines[tailStart:]...)
	return strings.Join(out, "\n")
}

// marshalGroupsBlock 把组配置序列化成 "groups:" 开头的 YAML 段。
//
// 组配置本身是结构化数据，用 yaml.Marshal 生成值部分是安全且正确的；
// 会丢注释的是**整份文件**级别的 Marshal，而不是这一小段。
// 这里只产出一个块，由 replaceTopLevelSection 嵌回原文件。
//
// NameBlocks/FilterProtocols 三态须在落盘层保住：nil（未配，继承默认）省略键、
// 显式空写 `name-blocks: []` / `filter-protocols: []`、非空写列表。
// 字段 tag 无 omitempty 时 goccy 把 nil 写成 `[]`，重载后 nil 变非 nil 空，
// 静默冲掉默认继承（name-blocks 的默认块列表、filter-protocols 的默认 [http]）。
// tag 加 omitempty 会连显式空一并省略，同样压平三态，故只在此处按 nil 与否删键，
// 其余字段照常整段序列化。
func marshalGroupsBlock(groups []config.GroupConfig) (string, error) {
	wrapper := map[string]any{"groups": groups}
	out, err := yaml.Marshal(wrapper)
	if err == nil {
		out, err = dropNilTristateKeys(out, groups)
	}
	if err != nil {
		return "", err
	}
	// goccy 输出的顶层键顺序不稳定，这里只可能有一个键，直接返回即可。
	// 但要确保以 "groups:" 开头（wrapper 只有一个键，正常就是）。
	s := string(out)
	if !strings.HasPrefix(s, "groups:") {
		// 极端兜底：重新拼装
		inner, err2 := yaml.Marshal(groups)
		if err2 != nil {
			return "", err2
		}
		s = "groups:\n" + string(inner)
	}
	return strings.TrimRight(s, "\n"), nil
}

// dropNilTristateKeys 把 marshalGroupsBlock 输出中 nil 组的
// name-blocks / filter-protocols 键删掉。仅当某组的对应字段为 nil 时才走
// 通用 map 重序列化；无 nil 字段时原样返回，落盘文本与改动前逐字一致。
func dropNilTristateKeys(out []byte, groups []config.GroupConfig) ([]byte, error) {
	hasNil := false
	for _, g := range groups {
		if g.NameBlocks == nil || g.FilterProtocols == nil {
			hasNil = true
			break
		}
	}
	if !hasNil {
		return out, nil
	}
	var probe struct {
		Groups []map[string]any `yaml:"groups"`
	}
	if err := yaml.Unmarshal(out, &probe); err != nil {
		return nil, err
	}
	if len(probe.Groups) != len(groups) {
		return out, nil
	}
	for i, g := range groups {
		if g.NameBlocks == nil {
			delete(probe.Groups[i], "name-blocks")
		}
		if g.FilterProtocols == nil {
			delete(probe.Groups[i], "filter-protocols")
		}
	}
	return yaml.Marshal(map[string]any{"groups": probe.Groups})
}

// hasAnyLegacyNameKey 判断配置文本里是否还有任何旧的命名字段。
//
// 判据是「行内出现 key:」且该行不是 name-blocks 段内部的列表项——
// 后者形如 `- type: custom`，不含冒号前的旧键名，不会被误判。
func hasAnyLegacyNameKey(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		body := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if body == "" || strings.HasPrefix(body, "#") {
			continue
		}
		body = strings.TrimPrefix(body, "- ")
		for _, k := range legacyNameKeys {
			if strings.HasPrefix(body, k+":") {
				return true
			}
		}
	}
	return false
}

// nameBlocksForLegacy 把旧命名字段换算成一个有序块列表。
//
// 换算规则（与旧 switch 的优先级语义保持一致）：
//   - unify-name: true  → groupName + index（旧行为就是「基础名 + 自动补序号」）
//   - enhanced-tag: true → country（角标已并入国家块，由保留的 enhanced-tag 决定是否显示）
//   - node-prefix 非空   → 前置 custom 块（旧行为是加在名字最前面）
//   - suffix 非空        → 末尾 custom 块（旧行为是追加在标签末尾）
//
// 返回值是「按块位置排好的列表」，前后顺序即名字形态。
func nameBlocksForLegacy(unifyName, enhancedTag bool, nodePrefix, suffix string) []config.NameBlock {
	blocks := make([]config.NameBlock, 0, 6)

	// 前缀永远在最前（旧实现是 name = prefix + base）
	if p := strings.TrimSpace(nodePrefix); p != "" {
		blocks = append(blocks, config.NameBlock{Type: config.NameBlockCustom, Text: p})
	}

	switch {
	case unifyName:
		// 统一命名丢弃国家/角标，只用基础名 + 序号
		blocks = append(blocks,
			config.NameBlock{Type: config.NameBlockGroupName},
			config.NameBlock{Type: config.NameBlockIndex},
		)
	case enhancedTag:
		// 旧增强角标只产出国旗 + 角标；现在国家角标已并入 country 块，
		// 所以只写一个 country 块，由启用的 enhanced-tag 决定是否带角标。
		blocks = append(blocks,
			config.NameBlock{Type: config.NameBlockCountry},
		)
	default:
		// 两者都没开：保持机场原始名，块列表里用 rawName 表达
		blocks = append(blocks, config.NameBlock{Type: config.NameBlockRawName})
	}

	// 后缀在标签末尾；旧命名链路在统一命名时跳过 suffix，迁移保持一致。
	if !unifyName {
		if s := strings.TrimSpace(suffix); s != "" {
			blocks = append(blocks, config.NameBlock{Type: config.NameBlockCustom, Text: s})
		}
	}
	return blocks
}

// legacyNameValues 是旧命名字段在某个作用域解析后的生效值。
type legacyNameValues struct {
	unify, enhanced bool
	prefix, suffix  string
}

// parseYAMLNullableString 解析可能为 null/~/空的字符串键：null/~/空视为未设（继承），
// 带引号的空串 "" / ” 算显式空串覆盖。
func parseYAMLNullableString(raw string) (val string, set bool) {
	t := strings.TrimSpace(raw)
	if t == "" || t == "~" || strings.EqualFold(t, "null") {
		return "", false
	}
	return unquoteYAML(t), true
}

// legacyNameKeys 是本次迁移要清理的旧键。
// 顺序无关，全部删掉——名字形态已经完全由 name-blocks 表达。
//
// enhanced-tag 不在此列：角标已并入 country 块，它现在是决定国家块是否带角标的
// 活开关（组级/全局均可配），迁移必须保留它，否则旧配置的角标会静默消失。
// 迁移生成块时仍会读取同作用域的 enhanced-tag 值来决定是否放 country 块。
var legacyNameKeys = []string{"unify-name", "node-prefix", "suffix"}

// migrateLegacyNameFields 把配置文件里的旧命名字段改写为 name-blocks 块列表。
//
// 幂等：已经迁移过的块里如果存在 name-blocks，就不再处理该块，只清残留旧键。
// 保留 CRLF：所有行级改写都带行尾 \r，与 config_migrate.go 全程口径一致。
//
// 结构处理方式：
//   - 顶格（缩进 0）的旧键属于全局配置
//   - 更深缩进的旧键属于某个组，写在该组自己的缩进层级下
//
// 返回改写后的全文与是否发生变化。
func migrateLegacyNameFields(content string) (string, bool) {
	lines := strings.Split(content, "\n")

	// 第一遍：收集每个块的旧字段值，并标记要删除的旧键行。
	// 用「缩进相同且连续」来界定块，而不是靠缩进深浅猜层级——
	// 全局块缩进为 0，组块是 "    "（组头 "  - name:" 的子层），
	// 但同一缩进也可能属于相邻的不同组，所以要按行推进。
	type pendingWrite struct {
		at     int
		indent string
		blocks []config.NameBlock
	}
	var writes []pendingWrite
	drop := make([]bool, len(lines))
	changed := false

	// 全局旧命名字段的生效值：组级值为 null/缺省时继承它（与 ResolveGroup 同口径）。
	// 不先解析的话，像「全局 enhanced-tag/unify-name true + 组里只有 suffix」的旧配置
	// 会生成 rawName+suffix 块，丢掉角标或统一命名，升级后节点名悄悄变样。
	globalLegacy := legacyNameValues{}
	for _, line := range lines {
		body := strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(body)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(body, " ") || strings.HasPrefix(body, "\t") {
			continue
		}
		k, v, ok := splitYAMLKeyValue(trimmed)
		if !ok {
			continue
		}
		switch k {
		case "enhanced-tag":
			if val, set := parseYAMLBoolTri(v); set {
				globalLegacy.enhanced = val
			}
		case "unify-name":
			if val, set := parseYAMLBoolTri(v); set {
				globalLegacy.unify = val
			}
		case "node-prefix":
			if val, set := parseYAMLNullableString(v); set {
				globalLegacy.prefix = val
			}
		case "suffix":
			if val, set := parseYAMLNullableString(v); set {
				globalLegacy.suffix = val
			}
		}
	}

	for i := 0; i < len(lines); i++ {
		if drop[i] {
			continue
		}
		body := strings.TrimSuffix(lines[i], "\r")
		trimmed := strings.TrimSpace(body)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, _, ok := splitYAMLKeyValue(strings.TrimPrefix(trimmed, "- "))
		if !ok || !isLegacyNameKey(key) {
			continue
		}
		indent := body[:len(body)-len(strings.TrimLeft(body, " \t"))]

		// 读取同作用域的 enhanced-tag（活字段，不删除）。旧键可能排在它前面或后面，
		// 因此向前后两个方向扫到缩进变浅为止；只看同缩进行，嵌套子内容跳过。
		enhanced := false
		enhancedSet := false
		for step := -1; step <= 1; step += 2 {
			for j := i + step; j >= 0 && j < len(lines); j += step {
				jb := strings.TrimSuffix(lines[j], "\r")
				jt := strings.TrimSpace(jb)
				if jt == "" || strings.HasPrefix(jt, "#") {
					continue
				}
				jIndent := jb[:len(jb)-len(strings.TrimLeft(jb, " \t"))]
				if len(jIndent) < len(indent) {
					break
				}
				if len(jIndent) > len(indent) {
					continue
				}
				k, v, ok := splitYAMLKeyValue(strings.TrimPrefix(jt, "- "))
				if ok && k == "enhanced-tag" {
					// 只有显式 true/false 才算组级覆盖；null/空继承全局。
					if val, set := parseYAMLBoolTri(v); set {
						enhanced = val
						enhancedSet = true
					}
					step = 2 // 找到即跳出两个方向
					break
				}
			}
		}
		// 从当前位置向后扫描同缩进的连续字段，收集旧键的值
		unify := false
		unifySet := false
		prefix, suffix := "", ""
		prefixSet, suffixSet := false, false
		last := i
		for j := i; j < len(lines); j++ {
			jb := strings.TrimSuffix(lines[j], "\r")
			jt := strings.TrimSpace(jb)
			if jt == "" || strings.HasPrefix(jt, "#") {
				continue
			}
			jIndent := jb[:len(jb)-len(strings.TrimLeft(jb, " \t"))]
			// 缩进比本块浅：已经离开这个块
			if len(jIndent) < len(indent) {
				break
			}
			// 缩进比本块深：是上一字段的子内容，跳过但不结束块
			if len(jIndent) > len(indent) {
				continue
			}
			k, v, ok := splitYAMLKeyValue(strings.TrimPrefix(jt, "- "))
			if !ok || !isLegacyNameKey(k) {
				// 同缩进的非旧键（如组的 urls:）：它属于组本身，不是本块的旧字段，
				// 但块还未结束——继续往后找，直到缩进变浅。
				continue
			}
			switch k {
			case "unify-name":
				if val, set := parseYAMLBoolTri(v); set {
					unify = val
					unifySet = true
				}
			case "node-prefix":
				if val, set := parseYAMLNullableString(v); set {
					prefix = val
					prefixSet = true
				}
			case "suffix":
				if val, set := parseYAMLNullableString(v); set {
					suffix = val
					suffixSet = true
				}
			}
			drop[j] = true
			changed = true
			last = j
		}

		// 该块已有 name-blocks 就只删旧键，不重复生成
		hasBlocks := hasKeyAtIndent(lines, i, "name-blocks", len(indent))
		if !hasBlocks {
			// 组级未显式设置（null/缺省/显式空）时继承全局生效值；显式 false 或
			// 带引号空串覆盖全局。
			eff := globalLegacy
			if unifySet {
				eff.unify = unify
			}
			if enhancedSet {
				eff.enhanced = enhanced
			}
			if prefixSet {
				eff.prefix = prefix
			}
			if suffixSet {
				eff.suffix = suffix
			}
			writes = append(writes, pendingWrite{
				at:     i,
				indent: indent,
				blocks: nameBlocksForLegacy(eff.unify, eff.enhanced, eff.prefix, eff.suffix),
			})
		}
		i = last
	}

	if !changed {
		return content, false
	}

	// 从后往前插入块段，避免行号偏移
	for w := len(writes) - 1; w >= 0; w-- {
		p := writes[w]
		eol := ""
		if strings.HasSuffix(lines[p.at], "\r") {
			eol = "\r"
		}
		blockLines := renderNameBlocks(p.indent, p.blocks, eol)
		lines = append(lines[:p.at], append(blockLines, lines[p.at:]...)...)
		shift := len(blockLines)
		drop = insertBoolAt(drop, p.at, shift)
	}

	kept := make([]string, 0, len(lines))
	for i, line := range lines {
		if i < len(drop) && drop[i] {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n"), true
}

// isLegacyNameKey 判断键名是否属于本次要迁移/清理的旧命名字段。
func isLegacyNameKey(key string) bool {
	for _, k := range legacyNameKeys {
		if key == k {
			return true
		}
	}
	return false
}

// insertBoolAt 在布尔切片 at 处插入 shift 个 false，用于行号平移。
func insertBoolAt(src []bool, at, shift int) []bool {
	out := make([]bool, 0, len(src)+shift)
	out = append(out, src[:at]...)
	for range shift {
		out = append(out, false)
	}
	out = append(out, src[at:]...)
	return out
}

// renderNameBlocks 按缩进渲染 name-blocks 段，行尾跟随原文件风格。
func renderNameBlocks(indent string, blocks []config.NameBlock, eol string) []string {
	out := make([]string, 0, len(blocks)+1)
	out = append(out, indent+"name-blocks:"+eol)
	itemIndent := indent + "  "
	for _, b := range blocks {
		if b.Type == config.NameBlockCustom {
			// custom 块带 text，用块风格写更接近手写配置
			out = append(out, itemIndent+"- type: "+b.Type+eol)
			out = append(out, itemIndent+"  text: "+quoteYAMLScalar(b.Text)+eol)
			continue
		}
		out = append(out, itemIndent+"- { type: "+b.Type+" }"+eol)
	}
	return out
}

// splitYAMLKeyValue 把 "key: value" 拆成键与原始值。
func splitYAMLKeyValue(s string) (key, val string, ok bool) {
	idx := strings.Index(s, ":")
	if idx < 0 {
		return "", "", false
	}
	return strings.TrimSpace(s[:idx]), stripInlineComment(strings.TrimSpace(s[idx+1:])), true
}

// parseYAMLBool 解析 YAML 布尔字面量，无法识别时按 false。
func parseYAMLBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "1", "on":
		return true
	}
	return false
}

// parseYAMLBoolTri 区分显式布尔值与未设（null/~/空）：第二返回值 false 表示未设、继承上层。
func parseYAMLBoolTri(raw string) (val bool, set bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "1", "on":
		return true, true
	case "false", "no", "0", "off":
		return false, true
	}
	return false, false
}

// unquoteYAML 去掉包裹标量的引号。
func unquoteYAML(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 {
		if (raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '\'' && raw[len(raw)-1] == '\'') {
			return raw[1 : len(raw)-1]
		}
	}
	return raw
}

// quoteYAMLScalar 把标量一律输出为双引号形式，避免 YAML 解析歧义。
//
// 不枚举「需要引号的字符」白名单：YAML 的指示符
// （- ? : , [ ] { } # & * ! | > ' " % @ `）与隐式类型
// （null/~/true/数字/十六进制）都会改变裸标量的解析结果。漏一个不是语法
// 错误，而是静默改值或解析失败后永久卡住迁移（app-core-4）。
//
// 双引号标量只解释转义序列，因此反斜杠、双引号、换行、回车、制表符必须
// 逐一转义，否则 `C:\new` 会被读成 `C:` + 换行 + `ew`。
func quoteYAMLScalar(s string) string {
	escaped := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		"\n", `\n`,
		"\r", `\r`,
		"\t", `\t`,
	).Replace(s)
	return `"` + escaped + `"`
}

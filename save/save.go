// Package save 保存检测结果
package save

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/assets"
	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
)

func ReadFileIfExists(path string) ([]byte, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil, nil
	}
	return os.ReadFile(path)
}

func mergeMihomoTemplate(templateData []byte, proxies []map[string]any) ([]byte, error) {
	if len(strings.TrimSpace(string(templateData))) == 0 {
		return nil, fmt.Errorf("mihomo 覆写模板为空")
	}

	merged := make(map[string]any)
	if err := yaml.Unmarshal(templateData, &merged); err != nil {
		return nil, fmt.Errorf("解析 mihomo 覆写模板失败: %w", err)
	}
	templateData = nil //nolint:ineffassign
	merged["proxies"] = proxies
	result, err := yaml.Marshal(merged)
	merged = nil  //nolint:ineffassign
	proxies = nil //nolint:ineffassign
	return result, err
}

func fetchMihomoTemplate() ([]byte, error) {
	source := strings.TrimSpace(config.GlobalConfig.MihomoOverwriteURL)
	if source == "" {
		// 默认模板同样按实际 listen-port 拼，硬编码 8199 在改端口后会失配。
		source = config.LocalBaseURL() + "/Mihomo-Rules-CDN.yaml"
	}

	// 【安全修复 2026-11-10】本地文件读取限制在 output/ 目录内，并拒绝绝对路径与 ..
	// 修掉「mihomo-overwrite-url 写绝对路径 → os.ReadFile 任意文件读取」链（HIGH）。
	if !strings.Contains(source, "://") {
		// 仅允许相对路径（如 output/template.yaml），不允许绝对路径/盘符/上级目录。
		// 统一在产物根下解析，杜绝读任意文件。
		if filepath.IsAbs(source) || strings.Contains(source, "..") || strings.Contains(source, ":") {
			return nil, fmt.Errorf("本地模板路径不合法（仅允许产物目录内相对路径）: %s", source)
		}
		// 【修复 2026-11-30】用 saver.OutputPath，不用写死的字面量 "output"。
		//
		// 原先这里 filepath.Join("output", source)：用户把 output-dir 配成
		// 非默认值（如 /data/out）并写相对路径模板时，程序会去读
		// ./output/xxx（多半不存在）→ 模板加载失败 → 命中降级分支写成纯节点列表
		// → 29 个策略组与全部分流规则静默消失，只留一条 Warn。
		// 同文件的 readLocalMihomoTemplate 用的就是 saver.OutputPath，两条路径口径本应一致。
		saver, err := method.NewLocalSaver()
		if err != nil {
			return nil, fmt.Errorf("获取产物目录失败: %w", err)
		}
		localPath := filepath.Join(saver.OutputPath, source)
		return os.ReadFile(localPath)
	}

	// 仅允许 http/https 协议，杜绝 file:// / gopher:// 等（SSRF 加固）
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("模板地址协议不允许: %s", source)
	}

	if utils.IsLocalURL(source) {
		if data, err := readLocalMihomoTemplate(source); err == nil && len(data) > 0 {
			return data, nil
		}
		return nil, fmt.Errorf("本地模板不可达: %s", source)
	}

	return fetchAny(
		utils.WarpURL(source, utils.IsGhProxyAvailable),
		utils.WarpURL(source, false),
	)
}

func readLocalMihomoTemplate(source string) ([]byte, error) {
	u, err := url.Parse(source)
	if err != nil {
		return nil, err
	}
	filename := path.Base(u.Path)
	if filename == "." || filename == "/" || filename == "" {
		return nil, fmt.Errorf("无效的 mihomo 覆写模板路径: %s", source)
	}

	saver, err := method.NewLocalSaver()
	if err != nil {
		return nil, err
	}

	candidate := filepath.Join(saver.OutputPath, filename)
	return ReadFileIfExists(candidate)
}

func newProxyClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{}
	if proxyStr := config.GlobalConfig.SystemProxy; proxyStr != "" {
		if proxyURL, err := url.Parse(proxyStr); err != nil {
			slog.Warn("解析系统代理 URL 失败，不使用代理", "proxy_url", proxyStr, "err", err)
		} else {
			transport.Proxy = http.ProxyURL(proxyURL)
		}
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

func fetchURL(client *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "clash.meta")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("状态码异常: %d", resp.StatusCode)
	}
	return body, nil
}

func fetchAny(proxyPrefixURL, directURL string) ([]byte, error) {
	type attempt struct {
		label  string
		client *http.Client
		url    string
	}

	directClient := &http.Client{Timeout: 20 * time.Second}
	sysClient := newProxyClient(20 * time.Second)

	attempts := []attempt{
		{"GithubProxy", directClient, proxyPrefixURL},
		{"系统代理", sysClient, directURL},
		{"裸直连", directClient, directURL},
	}

	seen := make(map[string]struct{})
	for _, a := range attempts {
		if _, dup := seen[a.url+a.label]; dup {
			continue
		}
		seen[a.url+a.label] = struct{}{}

		data, err := fetchURL(a.client, a.url)
		if err != nil {
			slog.Warn("拉取失败，尝试下一策略", "策略", a.label, "url", a.url, "err", err)
			continue
		}
		slog.Debug("拉取成功", "策略", a.label, "url", a.url)
		return data, nil
	}
	return nil, fmt.Errorf("所有策略均不可达: %s", directURL)
}

// deduplicateByProxyKey 通过物理连结参数精准去重
// 由于传入的 proxies 已经按 history_score 降序排列，
// 这个去重过程会天然保留相同物理节点中分数最高的那一个
func deduplicateByProxyKey(proxies []map[string]any) []map[string]any {
	seen := make(map[string]bool)
	var result []map[string]any

	for _, p := range proxies {
		// 兜底清理可能残留的旧标签
		delete(p, "sub_was_succeed")
		delete(p, "sub_from_history")

		key := utils.GenerateProxyKey(p)
		if !seen[key] {
			seen[key] = true
			result = append(result, p)
		}
	}

	// 在历史节点物理去重后，再进行一次名称唯一性处理
	utils.RenameDuplicateNodes(result)

	return result
}

// resolveIndexPlaceholders 把节点名里的 index 占位符换成真实序号。
//
// 【为什么序号要在这里填】
// check 层拼名字时不知道一个节点最终排第几（那取决于整组有多少个同形态节点，
// 且编号要在落盘前统一做）。所以 check 层只在 index 块所在位置留占位符，
// 由本函数按「去掉占位符后的名字」分组，组内从 1 递增填回去。
//
// 这修正了旧实现的核心 bug：序号原先被 RenameDuplicateNodes 追加到整串名字末尾，
// 于是 mtf 组 + 后缀「免费A」会产出 mtf|免费A-1，而用户把 index 块排在组名后面
// 时期望的是 mtf-1|免费A。
//
// 首个节点保留裸名、后续补 -1/-2 —— 与 RenameDuplicateNodes 的既有规则一致
// （utils/dedup.go 首次出现记 1，第二次从 1 起搜）。这样即使不走 index 块，
// 两种编号口径也一致。
func resolveIndexPlaceholders(nodes []map[string]any, separator string) {
	if separator == "" {
		separator = config.DefaultNameSeparator
	}
	// 分组键必须用「去掉占位符后的完整名字」，而不是含占位符的原始串。
	//
	// 原实现拿含占位符的串做键，于是 `mtf\x00index\x00|机房` 与
	// `mtf\x00index\x00|住宅` 成了两个不同的键，各自从 1 重新计数 ——
	// 同一组里出现两个 `mtf-1`（一个带机房、一个带住宅）。
	//
	// 序号的语义是「整组第几个节点」，理应跨 ISP/平台等可变标签连续编号：
	// 第 1 个是机房节点就是 mtf-1|机房，第 2 个是住宅节点就是 mtf-2|住宅。
	// 用去占位符后的名字做键，配合下面的 map 分组，正好实现这一点。
	seen := make(map[string]int)
	for _, n := range nodes {
		name, _ := n["name"].(string)
		if !strings.Contains(name, config.NameIndexPlaceholder) {
			continue
		}
		// 分组键只取「占位符之前的部分」，也就是序号所依附的那个基名。
		//
		// 不能只把占位符删掉了事：`mtf\x00index\x00|机房` 与
		// `mtf\x00index\x00|住宅` 删掉占位符后仍是 `mtf|机房` / `mtf|住宅`
		// 两个不同的键，各自从 1 重来，同组照样出现两个 mtf-1。
		//
		// 序号语义是「整组第几个节点」，与后面跟什么可变标签无关，
		// 所以键只保留占位符左侧的基名（此处为 mtf），右侧一律忽略。
		left, _, _ := strings.Cut(name, config.NameIndexPlaceholder)
		key := left
		// 第一个节点：占位符换成空，并把两侧分隔符合并掉
		if seen[key] == 0 {
			seen[key] = 1
			n["name"] = stripIndexPlaceholder(name, "", separator)
			continue
		}
		// 后续节点：填入组内递增序号
		next := seen[key]
		seen[key] = next + 1
		n["name"] = stripIndexPlaceholder(name, strconv.Itoa(next), separator)
	}
}

// stripIndexPlaceholder 用 seq 替换名字里的全部占位符，并清理掉因此产生的脏分隔符。
//
// 占位符两侧通常会各有一个分隔符（`mtf|<idx>|免费A`）。替换成空时左右会粘成
// `mtf||免费A`，替换成序号时是 `mtf|1|免费A`——前者必须把两侧分隔符并成一个。
func stripIndexPlaceholder(name, seq, separator string) string {
	if seq == "" {
		// 裸名：占位符整段删掉。
		// index 块是贴在上一段尾部的（mtf\x00index\x00），删掉就是 mtf，
		// 不需要处理两侧分隔符。
		name = strings.ReplaceAll(name, config.NameIndexPlaceholder, "")
		// 兜底：序号块排在第一位时占位符自成一段，删掉后可能留下首尾分隔符
		name = strings.TrimPrefix(name, separator)
		return strings.TrimSuffix(name, separator)
	}
	// 序号紧贴上一段，用短横线连接，与 RenameDuplicateNodes 的 -N 形态一致
	return strings.ReplaceAll(name, config.NameIndexPlaceholder, "-"+seq)
}

// sanitizeProxyForYAML 清洗节点字典，防止外部源中由于 !!binary 导致的类型不匹配与序列化崩溃
// sanitizeProxyForYAML 把节点 map 里的非字符串值清洗成 YAML 可安全序列化的形态。
//
// 关键点：[]byte 必须递归到任意深度。此前只处理顶层与一层 []any，
// 而 ws-opts / plugin-opts / reality-opts 这类嵌套 map 里的 []byte
// 会被 YAML 编成 !!binary，客户端无法解析。
func sanitizeProxyForYAML(raw map[string]any) map[string]any {
	if raw == nil {
		return nil
	}
	clean := make(map[string]any, len(raw))
	for k, v := range raw {
		clean[k] = sanitizeYAMLValue(v)
	}
	// 顶层已知的标量键统一转字符串。
	// 其余字符串键（sni / uuid / ws-opts.path / ws-opts.Host / reality 等）由
	// sanitizeYAMLValue 递归转成 string，sequence 层靠 yaml.Marshal 的
	// IsNeedQuoted 自动加引号（含 : 、# 、* 或首字符 - 时都会加），
	// 因此不需要逐键枚举白名单——枚举法容易漏项，已实测 goccy 能正确转义。
	for _, stringKey := range []string{"cipher", "password", "server", "name", "raw_name", "type", "network"} {
		if val, exists := clean[stringKey]; exists && val != nil {
			if _, isStr := val.(string); !isStr {
				clean[stringKey] = fmt.Sprintf("%v", val)
			}
		}
	}
	return clean
}

// sanitizeYAMLValue 递归清洗任意层级的值：[]byte → string，map 与切片逐层下钻。
func sanitizeYAMLValue(v any) any {
	switch val := v.(type) {
	case []byte:
		return string(val)
	case map[string]any:
		if val == nil {
			return nil
		}
		out := make(map[string]any, len(val))
		for k, inner := range val {
			out[k] = sanitizeYAMLValue(inner)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = sanitizeYAMLValue(elem)
		}
		return out
	default:
		return val
	}
}

// fetchTemplateByPreset 根据规则预设标识符加载对应的分流规则模板
func fetchTemplateByPreset(preset, overwriteURL string) ([]byte, error) {
	preset = strings.ToLower(strings.TrimSpace(preset))

	// 新版「骨架 + 规则包」预设：拼装后返回完整模板。
	// 骨架不含 proxy-providers，因此产物里不会有带凭据的远端直链。
	if pack, ok := assets.EmbeddedRulePack(preset); ok {
		return buildSkeletonTemplate(pack)
	}

	switch preset {
	case config.RulePresetDirectPure:
		return nil, nil // 纯节点直通模式
	case config.RulePresetProLite:
		return fetchLocalOrAssetTemplate("Mihomo-Rules-Lite-CDN.yaml")
	case config.RulePresetACL4SSR:
		return fetchLocalOrAssetTemplate("ACL4SSR_Online_Full.yaml")
	case config.RulePresetCustom:
		if strings.TrimSpace(overwriteURL) != "" {
			return fetchAny(
				utils.WarpURL(overwriteURL, utils.IsGhProxyAvailable),
				utils.WarpURL(overwriteURL, false),
			)
		}
		return fetchLocalOrAssetTemplate("Mihomo-Rules-CDN.yaml")
	case config.RulePresetProFull, "":
		// 默认使用完整规则模板（126 策略组 + 流媒体/AI 全分流，静态化资产）
		return fetchLocalOrAssetTemplate("Mihomo-Rules-126.yaml")
	default:
		return nil, fmt.Errorf("未知 rule-preset %q", preset)
	}
}

// buildSkeletonTemplate 把公共骨架与规则包合并成一份完整模板。
//
// 为什么用 YAML 合并而不是文本拼接：两者都是完整 YAML 文档，
// 直接首尾相接会产生重复的顶层键或非法缩进。这里解析成 map，
// 让规则包的 rule-providers 与 rules 覆盖骨架的对应键，再序列化。
//
// 规则包只应提供 rule-providers 与 rules 两个键；其他键若出现，
// 会覆盖骨架值 —— 这是刻意的，允许某个规则包按需微调。
func buildSkeletonTemplate(packData []byte) ([]byte, error) {
	merged := make(map[string]any)
	if err := yaml.Unmarshal(assets.EmbeddedMihomoBase, &merged); err != nil {
		return nil, fmt.Errorf("解析 mihomo 骨架失败: %w", err)
	}
	if len(strings.TrimSpace(string(packData))) > 0 {
		var pack map[string]any
		if err := yaml.Unmarshal(packData, &pack); err != nil {
			return nil, fmt.Errorf("解析规则包失败: %w", err)
		}
		for k, v := range pack {
			merged[k] = v
		}
	}
	return yaml.Marshal(merged)
}

// fetchLocalOrAssetTemplate 优先从 output 读取本地副本，其次从 assets/ 嵌入资产目录读取
func fetchLocalOrAssetTemplate(filename string) ([]byte, error) {
	saver, err := method.NewLocalSaver()
	if err == nil {
		candidate := filepath.Join(saver.OutputPath, filename)
		if data, err := ReadFileIfExists(candidate); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	// 其次读工作目录下的 assets/（本机直接跑二进制时存在）
	assetCandidate := filepath.Join("assets", filename)
	if data, err := os.ReadFile(assetCandidate); err == nil && len(data) > 0 {
		return data, nil
	}
	// 再次用 go:embed 的二进制内嵌副本：容器镜像里没有 assets/ 目录，
	// 这条路径是容器环境下唯一能拿到内置模板的来源。
	if embedded, ok := embeddedTemplate(filename); ok {
		return embedded, nil
	}
	return fetchMihomoTemplate()
}

// embeddedTemplate 按文件名返回 go:embed 打进二进制的内置模板。
// 容器镜像不含 assets/ 目录，这是容器内唯一的本地兜底来源。
func embeddedTemplate(filename string) ([]byte, bool) {
	switch filename {
	case "ACL4SSR_Online_Full.yaml":
		return assets.EmbeddedOverrideYamlACL4SSR, true
	case "Mihomo-Rules-CDN.yaml":
		return assets.EmbeddedOverrideYamlSinspiredRulesCDN, true
	case "Mihomo-Rules-Lite-CDN.yaml":
		return assets.EmbeddedOverrideYamlSinspiredRulesLiteCDN, true
	case "Mihomo-Rules-126.yaml":
		// 126 是 pro_full（前端新建组的默认预设）真正要用的模板。
		// 此前这一支缺失，而 assets/assets.go 也没有对应的 //go:embed，
		// 导致容器内四层兜底（output → assets/ 目录 → 嵌入 → HTTP 自拉）全部失效，
		// 默认预设静默降级成不含任何 proxy-groups/rules 的裸节点列表。
		return assets.EmbeddedOverrideYaml126, true
	}
	return nil, false
}

// allowedOverrideProviderFields 是 rule-providers 覆盖允许的字段白名单。
var allowedOverrideProviderFields = map[string]bool{
	"type": true, "behavior": true, "format": true, "url": true,
	"interval": true, "proxy": true, "path": true, "header": true,
}

// applyRuleOverrides 把组级规则覆盖应用到渲染结果上。
// providers 按名与预设条目浅合并（同名字段覆盖、其余保留）；
// rules 非空整段替换。未知字段报错指名，不静默放行。
func applyRuleOverrides(content []byte, ov *config.RuleOverrides) ([]byte, error) {
	var m map[string]any
	if err := yaml.Unmarshal(content, &m); err != nil {
		return nil, fmt.Errorf("规则覆盖应用失败（渲染结果不可解析）: %w", err)
	}
	if len(ov.Providers) > 0 {
		rps, _ := m["rule-providers"].(map[string]any)
		if rps == nil {
			rps = map[string]any{}
			m["rule-providers"] = rps
		}
		for name, fields := range ov.Providers {
			base, _ := rps[name].(map[string]any)
			if base == nil {
				base = map[string]any{}
			}
			for k, v := range fields {
				if !allowedOverrideProviderFields[k] {
					return nil, fmt.Errorf("规则覆盖包含未知 provider 字段 %q（provider %s）", k, name)
				}
				base[k] = v
			}
			rps[name] = base
		}
	}
	if len(ov.Rules) > 0 {
		rules := make([]any, len(ov.Rules))
		for i, r := range ov.Rules {
			rules[i] = r
		}
		m["rules"] = rules
	}
	return yaml.Marshal(m)
}

// BuildGroupMihomoYAMLPreview 渲染组 mihomo.yaml 预览（不落盘）。
// 供 app 层预检接口调用：渲染形态与落盘一致，含规则覆盖与引用校验；
// 凭据由调用方按下载期口径注入（本函数产物直链不含凭据）。
func BuildGroupMihomoYAMLPreview(grp config.ResolvedGroupConfig) ([]byte, error) {
	return buildGroupMihomoYAML(grp, nil)
}

// buildGroupMihomoYAML 将单组节点合并进组专属或内置的 Mihomo 规则模板中
func buildGroupMihomoYAML(grp config.ResolvedGroupConfig, proxies []map[string]any) ([]byte, error) {
	templateData, err := fetchTemplateByPreset(grp.RulePreset, grp.OverwriteURL)
	if err != nil {
		return nil, err
	}
	if len(templateData) == 0 {
		return yaml.Marshal(map[string]any{"proxies": proxies})
	}
	content := string(templateData)
	// 126 组模板的 proxy-providers 用 {{ProviderURL}} 占位符，
	// 落盘时替换为"本组的公网产物地址"（public-url 或本机兜底），
	// 使 ProviderALL 等始终指向当前组自身的产物。
	content = strings.ReplaceAll(content, "{{ProviderURL}}", groupProviderURL(grp))
	// 残留检查：拼写/大小写出入或 public-url 异常都会让占位符留到客户端
	// 变成字面量 URL 拉取失败且服务端无感知，必须在落盘前拦下。
	if strings.Contains(content, "{{") {
		return nil, fmt.Errorf("模板占位符残留未替换（检查 {{ProviderURL}} 拼写与 public-url）")
	}
	merged, mErr := mergeMihomoTemplate([]byte(content), proxies)
	if mErr != nil {
		return nil, mErr
	}
	// 规则覆盖（Task 4）：在替换占位符后的模板上、合并 proxies 之前应用——
	// 这里合并已发生，故再解析回 map 做覆盖（providers 浅合并、rules 整段替换）。
	if grp.RuleOverrides != nil {
		merged, err = applyRuleOverrides(merged, grp.RuleOverrides)
		if err != nil {
			return nil, err
		}
	}
	// 引用完整性校验：悬空 RULE-SET / provider 引用在落盘前拦下并指名条目，
	// 不再把坏模板分发给客户端才暴露（Task 4）。
	if err := validateRenderedTemplate(merged); err != nil {
		return nil, err
	}
	return merged, nil
}

// providerTokenPatternStrict 匹配 provider 直链里的 token 查询参数，用于落盘剥离。
var providerTokenPatternStrict = regexp.MustCompile(`(\?|&)token=[^&"'\s#]*`)

// stripProviderTokens 从待落盘的模板文本中删除所有 token 查询参数。
//
// 【安全修复 2026-12-13】这是「产物绝不内嵌凭据」的最后一道保险。
//
// 前面已经做了两件事：新预设的骨架不含 proxy-providers；gateway 下载期
// 会按当前订阅凭据重写 token。但这两条都只覆盖已知路径 ——
// 用户可以用 custom 预设指向任意外部模板，也可以自己把模板放进 output/，
// 那些模板里完全可能有 {{ProviderURL}} 或写死带 token 的直链。
//
// 因此在这里无条件剥掉一次：命中即删整个 token 参数，保留 ? / & 的合法性。
// 剥的只是磁盘文件：客户端经 /group 下载时网关按当前订阅凭据重新注入
// （app/gateway.go rewriteOwnProviderTokens），因此剥除与可刷新不矛盾。
// 分享出口走 /share 没有网关注入层，出门前由 serveShareFile 再剥一次兜底。
func stripProviderTokens(content string) (string, bool) {
	// 先做廉价的快速排除，再以「替换后是否真的变化」为准。
	//
	// 不能用 Contains 直接返回 true：`- name: token=abc` 这种节点名里出现的
	// token= 并不是 URL 参数，正则会原样返回；若按 Contains 判定，就会
	// 谎报「已剥离」并在日志里写一条误导性的 Warn。changed 必须反映真实改动。
	if !strings.Contains(content, "token=") {
		return content, false
	}
	cleaned := providerTokenPatternStrict.ReplaceAllString(content, "")
	return cleaned, cleaned != content
}

// groupProviderURL 计算组 mihomo.yaml 中 proxy-providers 指向的本组产物地址。
func validPublicBase(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '"' || r == '\'' || r == '#' || r == '?' || r == '\\' {
			return false
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Host == "" {
		return false
	}
	// userinfo 会让直链变成带凭据的 URL，且 provider 拉取时无人填写，拒掉更安全
	if u.User != nil {
		return false
	}
	return true
}

func groupProviderURL(grp config.ResolvedGroupConfig) string {
	baseRaw := strings.TrimSpace(config.GlobalConfig.PublicURL)
	base := ""
	if baseRaw != "" {
		if !validPublicBase(baseRaw) {
			slog.Warn("public-url 不合规，拒绝拼 provider 直链", "组", grp.Name, "public-url", baseRaw)
			return ""
		}
		base = strings.TrimRight(baseRaw, "/")
	} else {
		// 未配置 public-url 时退回本机（仅用于本地导入场景）
		base = config.LocalBaseURL()
	}
	// 凭据只在网关下载期注入（app/gateway.go rewriteOwnProviderTokens），
	// 落盘直链永不含凭据：这是「产物绝不内嵌凭据」取舍与客户端可刷新的唯一
	// 不矛盾形态——此前落盘拼 token 再被 stripProviderTokens 剥掉、网关又
	// 只替换已有值不追加，盘上 token 恒为空、客户端刷新必 401。
	providerURL := base + "/group/" + grp.Name + "/all.yaml"
	// 【历史修复 2026-11-30】直链曾在此拼 token 后 URL 编码；拼进
	// assets/Mihomo-Rules-126.yaml 的 `url: "{{ProviderURL}}"` 时若 token 含 `"`，
	// 落盘后的 YAML 直接解析失败 → mergeMihomoTemplate 报错 →
	// 命中降级分支写成纯节点列表，**29 个策略组与全部分流规则静默消失**，
	// 而日志只有一条 Warn、前端仍显示「检测成功」。
	// api-key / subscription-key 由用户手填，没有字符集约束，必须在这里兜住。
	return providerURL
}

// 旧版曾有 replaceProviderToken/refreshProviderToken：落盘拼 token、
// 零可用轮次再刷盘。凭据链改为「盘上不落、网关注入」后两者失去对象，已删。

// validGroupName 是组名白名单的最后一道防线。
//
// app 层入口（gateway / server / share_handler）已有同样的正则校验，
// 但 SaveGroup 是 save 包的直接落盘点，subctl、手改 config.yaml、
// 以及未来的新调用方都能绕过入口校验。组名会被拼进文件路径，
// 一旦允许 ../ 或绝对路径就是任意目录写入，因此这里必须再校验一次。
var groupNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// windowsReservedNames 是 Windows 保留设备名（不区分大小写）。
// 这些名字无法作为目录名创建，而本项目发布 Windows 二进制，
// 组名一旦命中就会「组永远不落盘、界面却不报错」。
var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// validGroupName 判断组名是否可安全用作目录名。
func validGroupName(name string) bool {
	if !groupNamePattern.MatchString(name) {
		return false
	}
	return !windowsReservedNames[strings.ToUpper(name)]
}

// SaveGroup 保存单个组的检测结果到 groups/<name>/ 目录。
//   - all.yaml     纯节点列表（供 proxy-providers 引用）
//   - mihomo.yaml  按组规则预设融合后的完整配置
//   - history.yaml 本组历史节点评分池（保留 sub_url）
//
// results 为本组本次检测成功节点；historyPool 为本组历史池（含失败但仍有分数的节点）。
func SaveGroup(grp config.ResolvedGroupConfig, results []check.Result, historyPool []map[string]any) {
	if grp.Name == "" {
		return
	}
	if !validGroupName(grp.Name) {
		slog.Error("组名非法（含非法字符或是 Windows 保留名），拒绝落盘", "组名", grp.Name)
		return
	}

	// 【修复 2026-11-30】零可用节点时不清空磁盘上已有的产物。
	//
	// 此前这里没有任何守卫：当本轮所有节点测活失败（订阅源拉取成功但全体握手失败、
	// 机场临时故障、网络抖动都会造成这种局面）时，CheckGroup 返回空 results 且 err==nil，
	// 于是本函数照常往下走，writeGroupYAML 把 `{proxies: []}` **原子覆盖**掉上一份可用的
	// all.yaml。而与此同时：
	//   - all-raw.yaml / nodes-view.json 因 `len(rawList) > 0` 不成立而**跳过写入**，保留旧内容
	//   - 六个多格式文件同样因 `len(proxiesList) > 0` 不成立而跳过
	// 结果是同一组目录里 all.yaml 是空的、其余产物还是旧的完整列表，两套互相矛盾；
	// 而上一份可用订阅已被覆盖，无法恢复（use-last-result 回灌能力已随按组重构删除）。
	//
	// 【修复 2026-12-01，本日二次修正】零可用节点时不要覆盖 all.yaml / mihomo.yaml，
	// 但**必须继续写 all-raw.yaml / nodes-view.json / history.yaml**。
	//
	// 第一次修的时候我把守卫放在函数入口、直接 return 了整个 SaveGroup ——
	// 那是错的：全 skipped 的组（协议全部命中 filter-protocols）里，
	// all-raw.yaml 本该保留全部原始节点（「取消过滤即可恢复」是它的设计语义），
	// 被我一起跳过后这个恢复能力就没了。回归 TestSaveGroupAllSkipped 直接打回。
	//
	// 正确的语义是：
	//   - all.yaml / mihomo.yaml 是「给客户端直接用的当前可用集」，
	//     本轮零可用时用空列表覆盖它会毁掉上一份可用订阅 → 跳过
	//   - all-raw / nodes-view / history 是「原始池与内部视图」，
	//     它们本就该反映本轮的真实状态 → 照常写
	//
	// 判据必须是 countAlive（真正 alive 的节点数），不是 len(results)：
	// results 里可以全是 slow / skipped，那种情况下结果非空但产物会是空的。
	//
	// 【修复 2026-12-04】去掉残留的 `&& len(historyPool) == 0`。
	// 8e76f4f 把判据从 len(results) 改成 countAlive，但漏删了 historyPool 这一半，
	// 于是守卫只在「本轮零可用**且**历史池也为空」时生效。
	// 只要组引用过自己的 history.yaml，历史池就会长期非空（scoreAndRecycle 不断续命），
	// 这条分支永远走不到——恰好是最需要它生效的组（长期运行、有历史积累）失效。
	// 实测：第一轮 1 个 alive，第二轮零可用 + historyPool 非空 → all.yaml 被覆盖成空。
	// historyPool 只影响 history.yaml，不参与 proxiesList 构建，不该决定是否覆盖当前可用集。
	skipPrimaryArtifacts := countAlive(results) == 0
	if skipPrimaryArtifacts {
		slog.Warn("本轮无可用节点，保留 all.yaml / mihomo.yaml 的磁盘现状（其余产物照常更新）",
			"组", grp.Name, "结果条数", len(results))
	}

	saver, err := method.NewLocalSaver()
	if err != nil {
		slog.Error("获取保存目录失败", "err", err)
		return
	}
	groupDir := filepath.Join(saver.OutputPath, "groups", grp.Name)
	if err := os.MkdirAll(groupDir, 0755); err != nil {
		slog.Error("创建组输出目录失败", "dir", groupDir, "err", err)
		return
	}

	// 1. 按 _state 分流：
	//    all.yaml 只放「真正可用」的节点（alive）——客户端直用，不能混入禁用的
	//    nodes-view.json 放全部三种状态（alive/skipped/slow），供前端节点明细页展示
	//    死节点根本不在这里（check 层就没送出来），符合「存活过滤=硬删除」
	//
	// 注意：_state / _state_reason 是本项目的内部标记，只用于前端展示，
	// 不能写进 all.yaml / all-raw.yaml——那是给客户端直接加载的配置，
	// 混入未知字段会污染客户端的节点定义。落盘前统一剥离。
	proxiesList := make([]map[string]any, 0, len(results)) // 仅 alive，供客户端直用
	rawList := make([]map[string]any, 0, len(results))     // 全量视图（alive+skipped+slow，含内部标记）
	// 速度与 rawList 一一对应的下标表。
	//
	// 为什么不直接写进节点 map：stripInternalState 只剥 _state/_state_reason，
	// 塞进去的 speed 会跟着进 all-raw.yaml，污染客户端看到的节点定义。
	// 而 buildNodeViewPayload 的输入正是 rawList，它此前读 n["speed"]——
	// 但全仓从来没有任何地方写过这个键，所以节点明细页的速度列恒显示「—」。
	// 这里用独立切片把 Result.Speed 带过去，产物与视图各取所需。
	rawSpeeds := make([]int, 0, len(results))
	// proxiesList[i] 对应 rawList 的下标，编号后据此回填名字（防止两套编号错位）
	proxiesRawIdx := make([]int, 0, len(results))
	for _, r := range results {
		if r.Proxy == nil {
			continue
		}
		clean := sanitizeProxyForYAML(r.Proxy)
		// 判定状态：_state 优先；没有则回退看旧标记 skipped:
		// 两套标记并存是因为 _state 是本轮新增的（携带可读原因），
		// 而 skipped 是既有字段，历史产物与部分测试仍只带它。
		// 两者都缺省时视为 alive（成功路径不写标记）。
		state, _ := clean["_state"].(string)
		if state == "" {
			if skipped, _ := clean["skipped"].(bool); skipped {
				state = "skipped"
				clean["_state"] = state
				if _, ok := clean["_state_reason"]; !ok {
					clean["_state_reason"] = "协议在过滤列表内"
				}
			} else {
				state = "alive"
				clean["_state"] = state
			}
		}
		rawList = append(rawList, clean)
		rawSpeeds = append(rawSpeeds, r.Speed)
		// 只有 alive 进 all.yaml；skipped/slow 是软禁用，只出现在视图里
		if state == "alive" {
			proxiesList = append(proxiesList, stripInternalState(clean))
			proxiesRawIdx = append(proxiesRawIdx, len(rawList)-1)
		}
	}

	// 1b-0. 先填 index 块占位符：序号必须落在 index 块的位置上，
	// 不能等 RenameDuplicateNodes 追加到整串名字末尾。
	// 必须在 1b 之前做，否则去重会把 `mtf|\x00index\x00|免费A` 整串当成一个名字编号。
	resolveIndexPlaceholders(rawList, grp.EffectiveSeparator())

	// 1b. 名称唯一化：必须在 SuccessLimit 截取之前做。
	// 统一命名（unify-name）下同组节点基础名完全相同，靠这一步自动追加 -1 / -2。
	// 此前只有历史池做了唯一化，主产物从来没做，导致统一命名后一堆同名节点无法区分。
	//
	// 【修复 2026-12-04】只对 rawList（全集）编号一次，proxiesList 按记录的
	// rawList 下标回填同一个名字。原先两次独立调用 RenameDuplicateNodes：
	// rawList 是全集、proxiesList 是 alive 子集，编号空间不同。当 skipped
	// 排在 alive 之前时，同一节点在 all.yaml 叫 node、在 nodes-view 里叫 node-1。
	utils.RenameDuplicateNodes(rawList)
	for i, rawIdx := range proxiesRawIdx {
		if rawIdx < len(rawList) {
			if name, ok := rawList[rawIdx]["name"].(string); ok {
				proxiesList[i]["name"] = name
			}
		}
	}

	// 2. 单组节点上限（仅截取已检测列表，raw 全量保留）
	if grp.SuccessLimit > 0 && len(proxiesList) > int(grp.SuccessLimit) {
		slog.Info("单组节点上限生效", "组", grp.Name, "原数量", len(proxiesList), "截取后", grp.SuccessLimit)
		proxiesList = proxiesList[:grp.SuccessLimit]
	}

	// 3. 落盘 all.yaml（已检测）与 mihomo.yaml（融合规则）。
	//    skipPrimaryArtifacts 时**只在目标文件已存在**的前提下跳过：
	//    已有可用订阅不能被空的覆盖（这是守卫的全部意义）；
	//    但若磁盘上压根没有 all.yaml（新组首轮就全 skipped），
	//    必须正常写出空列表 —— 否则 /group/<name>/all.yaml 永远 404，
	//    客户端连「这个组存在但没有可用节点」都看不到。
	//    回归 TestSaveGroupAllSkipped 断言的是「all.yaml 存在且 proxies 为空」。
	allYamlExists := false
	if _, statErr := os.Stat(filepath.Join(groupDir, "all.yaml")); statErr == nil {
		allYamlExists = true
	}
	if skipPrimaryArtifacts && allYamlExists {
		slog.Warn("已有 all.yaml 且本轮无可用节点，保留其磁盘现状不覆盖", "组", grp.Name)
		// 盘上 mihomo.yaml 不再含凭据（凭据只在网关下载期注入），轮换凭据无需刷盘。
	} else {
		if writeGroupYAML(grp, proxiesList) {
			slog.Info("组产物已落盘", "组", grp.Name, "节点", len(proxiesList), "历史", len(historyPool))
		} else {
			// 主产物未写全（磁盘满/权限不足等），不打印成功日志误导排障
			slog.Error("组产物落盘不完整", "组", grp.Name)
		}
	}

	// 4. 落盘 all-raw.yaml（全量原始，含 skipped / slow 等软禁用节点）。
	// 写盘前剥离内部标记：这是客户端可加载的配置，不能带 _state。
	//
	// 【修复 2026-12-04】去掉 `len(rawList) > 0` 条件（DO-04）。
	// all-raw / nodes-view 的语义是「本轮原始池的真实状态」，与 all.yaml 的
	// 「保护上一份可用订阅」完全不同。原实现空结果时整段跳过，
	// 导致磁盘上留着上一轮的 all-raw.yaml 与 nodes-view.json：
	// 前端节点明细页继续显示早已不存在的节点，而 all.yaml 却是空的，两套矛盾。
	// 现在空结果也显式写空列表，三者口径一致。
	{
		stripped := make([]map[string]any, 0, len(rawList))
		for _, n := range rawList {
			stripped = append(stripped, stripInternalState(n))
		}
		if data, err := yaml.Marshal(map[string]any{"proxies": stripped}); err != nil {
			slog.Error("序列化全量原始节点失败", "组", grp.Name, "err", err)
		} else {
			writeGroupFile(filepath.Join(groupDir, "all-raw.yaml"), data)
		}

		// 4b. 同时落一份 JSON 给前端「节点明细」页：浏览器侧解析 YAML 不便，
		// JSON 直接 JSON.parse 即可。只保留展示需要的字段，减小体积。
		if data, err := json.Marshal(buildNodeViewPayload(grp.Name, rawList, rawSpeeds)); err != nil {
			slog.Error("序列化节点视图失败", "组", grp.Name, "err", err)
		} else {
			writeGroupFile(filepath.Join(groupDir, "nodes-view.json"), data)
		}
	}

	// 5. 落盘 history.yaml（组历史池，按分数降序已由 check 层保证）
	{
		pool := make([]map[string]any, 0, len(historyPool))
		for _, p := range historyPool {
			if p == nil {
				continue
			}
			typ := strings.ToLower(fmt.Sprintf("%v", p["type"]))
			if grp.MatchesProtocol(typ) {
				continue
			}
			// 【修复 2026-12-04】落盘前剥离内部标记。
			// historyPool 节点带着 _state/_state_reason（check 层评分需要），
			// 但 history.yaml 是落盘产物，与 all.yaml / all-raw.yaml 同口径，
			// 不该把内部字段写出去。此前这里只调 sanitizeProxyForYAML，
			// 而它只清洗类型不删键，_state 就跟着进了文件。
			pool = append(pool, sanitizeProxyForYAML(stripInternalState(p)))
		}
		// 历史池里的节点同样可能带着 index 占位符（它们是从本轮结果回收的），
		// 落盘前必须填成真实序号，否则 history.yaml 里会留下 NUL 字符。
		resolveIndexPlaceholders(pool, grp.EffectiveSeparator())
		deduped := deduplicateByProxyKey(pool)
		if deduped == nil {
			deduped = []map[string]any{}
		}
		if data, err := yaml.Marshal(map[string]any{"proxies": deduped}); err != nil {
			slog.Error("序列化组历史池失败", "组", grp.Name, "err", err)
		} else {
			writeGroupFile(filepath.Join(groupDir, "history.yaml"), data)
		}
	}

	// 6. 产出各客户端平台的配置格式（Surge / Loon / QX / sing-box / Stash / Egern）。
	// 用 converter 包在本地转，不依赖任何外部服务：客户端按平台直接取对应文件。
	// 失败只记日志不影响主产物 —— YAML 已经在上面落盘了，多格式是增强不是必需。
	if len(proxiesList) > 0 {
		writeGroupMultiFormat(groupDir, grp, proxiesList)
	}

	// 成功日志已在调用 writeGroupYAML 之后打印（据其返回值决定），此处不再重复
}

// countAlive 统计结果集中「真正 alive」的节点数，与下方落盘循环同一套口径：
// _state 优先；缺失时回退看 skipped:bool；两者都缺省视为 alive。
//
// 存在的理由：SaveGroup 的零节点守卫必须看这个数，而不是 len(results)。
// results 里可以全是 slow / skipped，那种情况下 len 非零但产物会是空的。
func countAlive(results []check.Result) int {
	n := 0
	for _, r := range results {
		if r.Proxy == nil {
			continue
		}
		st, _ := r.Proxy["_state"].(string)
		if st == "" {
			if skipped, _ := r.Proxy["skipped"].(bool); skipped {
				continue
			}
			// 两个标记都没有 → alive
		} else if st != "alive" {
			continue
		}
		n++
	}
	return n
}

// stripInternalState 返回去掉内部标记字段的节点副本。
// _state / _state_reason 只服务于前端展示与分流决策，
// 写进客户端配置（all.yaml / all-raw.yaml）会污染节点定义。
func stripInternalState(n map[string]any) map[string]any {
	out := make(map[string]any, len(n))
	for k, v := range n {
		// 【修复 2026-11-30】skipped 与 _state/_state_reason 同属内部标记，必须一起剥离。
		//
		// proxy/group_fetch.go 给被 filter-protocols 命中的节点打 `skipped: true`，
		// 本文件下方据此推导出 `_state="skipped"`。但原先只删 _state / _state_reason，
		// `skipped` 被原样写进 all-raw.yaml —— 而 all-raw.yaml 按设计是
		// 「取消过滤即可恢复」的**客户端可加载配置**，由 gateway 直接对外分发。
		// 本函数上方的注释已写明「内部标记不能写进 all.yaml / all-raw.yaml」，
		// skipped 正是同一类标记，只是漏了。
		//
		// 【修复 2026-12-06】raw_name 同样必须剥离。
		//
		// check/check.go 的 updateProxyName 在重命名前把机场原名写进
		// res.Proxy["raw_name"]，用于前端「节点明细」展示溯源。
		// 但它是**程序内部字段**，不属于 Clash/Mihomo 的 proxy schema。
		// 实测客户端解析 all.yaml 时在第 6 行（raw_name 所在行）报错——
		// 因为该字段不在客户端认可的字段集里，严格校验的解析器会直接拒绝整个节点。
		// 节点明细页不需要从这里读：buildNodeViewPayload 的输入是未剥离的 rawList
		// （见上方 rawList = append(rawList, clean)），本函数返回的是新 map，
		// 剥离不影响明细页拿 raw_name。
		if k == "_state" || k == "_state_reason" || k == "skipped" || k == "raw_name" {
			continue
		}
		out[k] = v
	}
	return out
}

// nodeViewItem 是前端「节点明细」页需要的字段子集。
// 刻意不导出完整节点 map：里面有密码/UUID/私钥等凭据，
// 前端展示只需要状态、名称、协议、地区、速度这些无敏感信息。
// State 原样透传节点 _state；buildNodeViewPayload 计数时未知状态计入 skipped（保 total 不变式）。
type nodeViewItem struct {
	Name    string `json:"name"`
	RawName string `json:"raw_name,omitempty"` // 重命名前的原始名（机场自己的命名，含 |标签 后缀）
	Type    string `json:"type"`
	State   string `json:"state"`            // alive | skipped | slow
	Reason  string `json:"reason,omitempty"` // 软禁用原因（可恢复的提示）
	SERVER  string `json:"server,omitempty"` // 服务器地址（不是凭据）
	Port    any    `json:"port,omitempty"`
	Speed   int    `json:"speed,omitempty"` // KB/s，仅测过速的有值
	Network string `json:"network,omitempty"`
}

type nodeViewPayload struct {
	Group   string         `json:"group"`
	Total   int            `json:"total"`
	Alive   int            `json:"alive"`
	Skipped int            `json:"skipped"`
	Slow    int            `json:"slow"`
	Nodes   []nodeViewItem `json:"nodes"`
}

// buildNodeViewPayload 从全量节点 map 提炼出前端展示用的小结构。
// 绝不含 password/uuid/private-key 等凭据字段。
//
// speeds 与 nodes 按下标一一对应，承载 check 层测出的速度（KB/s）。
// 速度不能写进节点 map：stripInternalState 只剥 _state，写进 map 的 speed
// 会跟着进 all-raw.yaml，污染客户端看到的节点定义。
func buildNodeViewPayload(groupName string, nodes []map[string]any, speeds []int) nodeViewPayload {
	payload := nodeViewPayload{
		Group: groupName,
		Total: len(nodes),
		Nodes: make([]nodeViewItem, 0, len(nodes)),
	}
	for i, n := range nodes {
		state, _ := n["_state"].(string)
		if state == "" {
			state = "alive"
		}
		switch state {
		case "alive":
			payload.Alive++
		case "skipped":
			payload.Skipped++
		case "slow":
			payload.Slow++
		default:
			slog.Warn("未知节点状态，计入 skipped", "group", groupName, "state", state)
			payload.Skipped++
		}
		item := nodeViewItem{
			State:   state,
			Reason:  toStringField(n["_state_reason"]),
			Name:    toStringField(n["name"]),
			RawName: toStringField(n["raw_name"]),
			Type:    toStringField(n["type"]),
			SERVER:  toStringField(n["server"]),
			Network: toStringField(n["network"]),
		}
		item.Port = n["port"]
		// 速度来自 check 层的 Result.Speed，经独立切片传入。
		// 此前这里读 n["speed"]，但全仓从未有代码写过该键，
		// 于是节点明细页的速度列恒显示「—」。
		if i < len(speeds) {
			item.Speed = speeds[i]
		}
		payload.Nodes = append(payload.Nodes, item)
	}
	return payload
}

// toStringField 安全地把 map 里的值转成字符串（缺失或 nil 返回空串）。
func toStringField(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// writeGroupFile 落盘单个组文件并检查写入结果。
// 原先一律 `_ = os.WriteFile`，磁盘满/权限不足时静默失败，日志却照打「已落盘」，
// 对外长期提供陈旧产物且无法定位。返回是否成功，供调用方决定是否打印成功日志。
//
// 用「写临时文件 + rename」而不是直接写目标路径：
// 组产物是客户端反复拉取的订阅文件，直接覆盖时若进程在写一半被杀
// （容器重启、OOM），留下的是半截 YAML，客户端会解析失败。
// rename 在同一文件系统内是原子的，保证要么旧版完整、要么新版完整。
//
// 【修复 2026-12-04】临时名加随机后缀（DO-02）：
// 原先固定 `path + ".tmp"`，两处并发写同一路径时会在同一临时文件上互覆 ——
// 一个写出半截，另一个 rename 走它，落盘内容可能是两次写入的混合。
// 固定名还让崩溃残留的 .tmp 被下一次写入直接覆盖，无法区分。
func writeGroupFile(path string, data []byte) bool {
	// 写盘前留最近 2 版备份（.prev / .prev2），与配置文件的 .bak 语义区分；
	// 备份失败不阻断主写入（产物仍要分发），但留 Warn 不静默。
	if _, err := os.Stat(path); err == nil {
		_ = os.Remove(path + ".prev2")
		_ = os.Rename(path+".prev", path+".prev2")
		if bak, rerr := os.ReadFile(path); rerr == nil {
			if werr := os.WriteFile(path+".prev", bak, 0644); werr != nil {
				slog.Warn("组产物备份失败（继续写入主产物）", "path", path, "err", werr)
			}
		}
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, rand.Uint64())
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		slog.Error("组产物写入失败", "path", path, "err", err)
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		slog.Error("组产物重命名失败", "path", path, "err", err)
		_ = os.Remove(tmp)
		return false
	}
	return true
}

// writeGroupFileAtomic 与 writeGroupFile 相同，只是把失败记成 Warn 而非 Error。
// 给「增强产物」用：多格式配置写失败不影响主产物，不该在日志里冒充致命错误。
func writeGroupFileAtomic(path string, data []byte) bool {
	tmp := fmt.Sprintf("%s.tmp.%d", path, rand.Uint64())
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		slog.Warn("增强产物写入失败", "path", path, "err", err)
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		slog.Warn("增强产物重命名失败", "path", path, "err", err)
		_ = os.Remove(tmp)
		return false
	}
	return true
}

// writeGroupYAML 把一组节点写入 groups/<name>/all.yaml 与 mihomo.yaml（按规则预设融合）。
// writeGroupYAML 把一组节点写入 groups/<name>/all.yaml 与 mihomo.yaml（按规则预设融合）。
// 返回是否所有目标文件都写成功：调用方据此决定是否打印「已落盘」，
// 否则磁盘满/权限不足时日志仍报成功，正是 writeGroupFile 想解决的问题。
func writeGroupYAML(grp config.ResolvedGroupConfig, proxiesList []map[string]any) bool {
	if !validGroupName(grp.Name) {
		slog.Error("组名非法（含非法字符或是 Windows 保留名），拒绝落盘", "组名", grp.Name)
		return false
	}
	saver, err := method.NewLocalSaver()
	if err != nil {
		slog.Error("获取保存目录失败", "err", err)
		return false
	}

	groupDir := filepath.Join(saver.OutputPath, "groups", grp.Name)
	if err := os.MkdirAll(groupDir, 0755); err != nil {
		slog.Error("创建组输出目录失败", "dir", groupDir, "err", err)
		return false
	}

	// 节点上限已在 SaveGroup 截取（本函数为内部落盘点，不再重复截取）

	allYamlData, err := yaml.Marshal(map[string]any{"proxies": proxiesList})
	if err != nil {
		slog.Error("序列化组节点失败，跳过写入", "组", grp.Name, "err", err)
		return false
	}
	allOK := writeGroupFile(filepath.Join(groupDir, "all.yaml"), allYamlData)

	if grp.RulePreset == config.RulePresetDirectPure {
		return writeGroupFile(filepath.Join(groupDir, "mihomo.yaml"), allYamlData) && allOK
	}

	mihomoData, err := buildGroupMihomoYAML(grp, proxiesList)
	// 【安全修复 2026-12-13】落盘前无条件剥离 token 查询参数。
	//
	// 这是最后一道保险：新预设的骨架本就不含 proxy-providers，但 custom 预设
	// 与用户放进 output/ 的自建模板都可能在直链里写死凭据。mihomo.yaml 会由
	// /share 分发（该路由不做下载期 token 重写），一旦带凭据就等于把订阅钥
	// 随分享链接一起给出去。因此不依赖任何上游假设，落盘这一处统一剥掉。
	if err == nil && len(mihomoData) > 0 {
		if cleaned, stripped := stripProviderTokens(string(mihomoData)); stripped {
			mihomoData = []byte(cleaned)
			slog.Warn("落盘前已剥离 mihomo.yaml 中的 token 参数（产物不内嵌凭据）",
				"group", grp.Name, "preset", grp.RulePreset)
		}
	}
	switch {
	case err == nil && len(mihomoData) > 0:
		return writeGroupFile(filepath.Join(groupDir, "mihomo.yaml"), mihomoData) && allOK
	case err != nil:
		// 模板渲染/校验失败：旧产物在则保留它并打明确 Warn（不覆盖、不降级），
		// 避免坏模板下一轮把上一份可用订阅冲掉；不存在才降级写裸节点列表。
		mihomoPath := filepath.Join(groupDir, "mihomo.yaml")
		if _, statErr := os.Stat(mihomoPath); statErr == nil {
			slog.Warn("合并组规则模板失败，保留磁盘旧 mihomo.yaml 不覆盖",
				"group", grp.Name, "preset", grp.RulePreset, "err", err)
			return allOK
		}
		slog.Warn("合并组规则模板失败，降级保存纯节点列表",
			"group", grp.Name, "preset", grp.RulePreset, "err", err)
		return writeGroupFile(mihomoPath, allYamlData) && allOK
	default:
		// err == nil 且模板为空：仅纯节点模式（direct_pure 已提前 return），视为异常但可降级
		slog.Warn("规则模板为空，降级保存纯节点列表", "group", grp.Name, "preset", grp.RulePreset)
		return writeGroupFile(filepath.Join(groupDir, "mihomo.yaml"), allYamlData) && allOK
	}
}

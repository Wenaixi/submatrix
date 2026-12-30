// Package save 保存检测结果
package save

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/assets"
	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/converter/model"
	proxyutils "github.com/Wenaixi/submatrix/proxy"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
)

func ReadFileIfExists(path string) ([]byte, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil, nil
	}
	return os.ReadFile(path)
}

// parseMihomoTemplate 把模板解析成 map；空模板在这里一次性拒绝，
// 避免后续每一步各自判空。
func parseMihomoTemplate(templateData []byte) (map[string]any, error) {
	if len(strings.TrimSpace(string(templateData))) == 0 {
		return nil, fmt.Errorf("mihomo 覆写模板为空")
	}
	merged := make(map[string]any)
	if err := yaml.Unmarshal(templateData, &merged); err != nil {
		return nil, fmt.Errorf("解析 mihomo 覆写模板失败: %w", err)
	}
	return merged, nil
}

// scanTemplatePlaceholders 结构化全字段扫 {{}}（S3，override 后）：
// provider url+path 不分 type、策略组名、rules 串——任一残留报错。
// 目标字段为非 string 但其内嵌字符串含 {{}} 时递归扫字符串节点报错；纯数字/bool 不误拦。
func scanTemplatePlaceholders(content []byte) error {
	var m map[string]any
	if err := yaml.Unmarshal(content, &m); err != nil {
		return fmt.Errorf("占位符扫描失败（渲染结果不可解析）: %w", err)
	}
	return scanTemplatePlaceholdersMap(m)
}

// scanTemplatePlaceholdersMap 是 scanTemplatePlaceholders 的「已解析」形态：
// 与引用校验共用同一次 Unmarshal 结果，不再对同一份大模板重复解析。
func scanTemplatePlaceholdersMap(m map[string]any) error {
	hit := func(where string, v any) error {
		if s, frag, ok := findPlaceholderString(v); ok {
			return fmt.Errorf("模板占位符残留未替换（%s）: %q", where, frag+":"+s)
		}
		return nil
	}
	for _, section := range []string{"proxy-providers", "rule-providers"} {
		providers, _ := m[section].(map[string]any)
		for name, pv := range providers {
			if placeholderRe.MatchString(name) {
				return fmt.Errorf("模板占位符残留未替换（%s.%s）: %q", section, name, name)
			}
			pm, ok := pv.(map[string]any)
			if !ok {
				continue
			}
			for _, field := range []string{"url", "path", "header", "payload"} {
				if err := hit(section+"."+name+"."+field, pm[field]); err != nil {
					return err
				}
			}
		}
	}
	if groups, ok := m["proxy-groups"].([]any); ok {
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			if !ok {
				continue
			}
			if err := hit("proxy-groups.name", gm["name"]); err != nil {
				return err
			}
		}
	}
	if rules, ok := m["rules"].([]any); ok {
		for _, r := range rules {
			if err := hit("rules", r); err != nil {
				return err
			}
		}
	}
	if subs, ok := m["sub-rules"].(map[string]any); ok {
		for key, sv := range subs {
			if placeholderRe.MatchString(key) {
				return fmt.Errorf("模板占位符残留未替换（sub-rules.%s）: %q", key, key)
			}
			sm, ok := sv.(map[string]any)
			if !ok {
				continue
			}
			if rs, ok := sm["rules"].([]any); ok {
				for _, r := range rs {
					if err := hit("sub-rules."+key+".rules", r); err != nil {
						return err
					}
				}
			}
		}
	}
	// 全树递归兜底：provider 值非 map（字符串照样扫）、health-check.url
	// 以及任意嵌套字段里的占位符残留都不得漏网。
	// proxies 键由 findPlaceholderString 跳过（节点数据与引用列表，不是模板残留）。
	if s, frag, ok := findPlaceholderString(m); ok {
		return fmt.Errorf("模板占位符残留未替换（全树 %s）: %q", frag, s)
	}
	return nil
}

// findPlaceholderString 递归查值内嵌字符串节点是否含占位符（纯数字/bool 返回 false 不误拦）。
//
// 跳过所有名为 proxies 的键：顶层 proxies 是真实节点数据（name / password /
// ws-path 由机场或用户命名，含 {{x}} 不是模板残留），proxy-groups[].proxies
// 只是节点名的引用列表。把它们当模板残留会把整份 mihomo 降级成裸节点列表，
// 策略组与规则全丢，而日志只有一条 Warn。
func findPlaceholderString(v any) (string, string, bool) {
	switch val := v.(type) {
	case string:
		if placeholderRe.MatchString(val) {
			return val, "string", true
		}
	case []any:
		for _, e := range val {
			if s, frag, ok := findPlaceholderString(e); ok {
				return s, "list." + frag, true
			}
		}
	case map[string]any:
		for k, inner := range val {
			if k == "proxies" {
				continue
			}
			if placeholderRe.MatchString(k) {
				return k, "map.key", true
			}
			if s, frag, ok := findPlaceholderString(inner); ok {
				return s, "map." + k + "." + frag, true
			}
		}
	}
	return "", "", false
}

func fetchMihomoTemplate() ([]byte, error) {
	source := strings.TrimSpace(config.Current().MihomoOverwriteURL)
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
		saver, err := method.NewLocalSaver()
		if err != nil {
			return nil, fmt.Errorf("获取产物目录失败: %w", err)
		}
		localPath := filepath.Join(saver.OutputPath, source)
		data, err := readFileWithinDir(saver.OutputPath, localPath)
		if err != nil {
			return nil, err
		}
		return data, nil
	}

	// 仅允许 http/https 协议，杜绝 file:// / gopher:// 等（SSRF 加固）
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("模板地址协议不允许: %s", source)
	}

	if utils.IsLoopbackLiteralURL(source) {
		if data, err := readLocalMihomoTemplate(source); err == nil && len(data) > 0 {
			return data, nil
		}
		return nil, fmt.Errorf("本地模板不可达: %s", source)
	}

	return fetchAny(
		utils.WarpURL(source, utils.IsGhProxyAvailable.Load()),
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
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return nil, nil
	}
	return readFileWithinDir(saver.OutputPath, candidate)
}

// guardedDialContext 是 save 远程模板的最小拨号守卫（S8）：
// transport.Proxy 可配时拨号目标是代理端点，故仅在无代理时做解析后 IP 校验：
// 解析 hostname 得到 IP 集，任一私网 IP 即拒；校验通过后直拨已解析 IP:port，
// 不再以原 hostname 二次 DialContext——二次解析存在 TOCTOU 窗口（校验时公网 IP、
// 拨号时重绑定到私网 IP）。直拨 IP 不影响 TLS：纯 Dial 层只决定 TCP 目标，
// http.Transport 的 TLS ServerName 由请求 URL 的 Host 决定，与拨号地址无关。
// 例外与 proxy/fetch.go 的 guardDialer 同口径：仅本程序 listen-port 上的回环/
// 未指定地址放行（组间自拉），其余端口全拒。
func guardedDialContext(allowPrivate bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !allowPrivate {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			_, port, _ := net.SplitHostPort(addr)
			h := strings.TrimSpace(strings.ToLower(host))
			listenPort := ""
			if config.Current() != nil {
				listenPort = config.ListenPortNumber(config.Current().ListenPort)
			}
			var ips []net.IP
			var dialTargets []string
			if ip := net.ParseIP(stripIPv6Zone(h)); ip != nil {
				ips = []net.IP{ip}
				dialTargets = []string{net.JoinHostPort(h, port)}
			} else {
				addrs, lerr := lookupIPAddr(ctx, h)
				if lerr != nil {
					return nil, lerr
				}
				for _, a := range addrs {
					ips = append(ips, a.IP)
					hostPart := a.IP.String()
					if a.Zone != "" {
						hostPart += "%" + a.Zone
					}
					dialTargets = append(dialTargets, net.JoinHostPort(hostPart, port))
				}
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("域名解析无可用地址: %s", host)
			}
			for _, ip := range ips {
				if !utils.IsInternalIP(ip) {
					continue
				}
				if listenPort != "" && port == listenPort && (ip.IsLoopback() || ip.IsUnspecified()) {
					continue
				}
				return nil, fmt.Errorf("拒绝连接本地/内网地址: %s", addr)
			}
			// 按顺序尝试全部已校验 IP（不再二次解析，也不只拨首个）。
			var lastErr error
			for _, target := range dialTargets {
				conn, derr := dialGuardedAddr(ctx, network, target)
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
				if ctx.Err() != nil {
					return nil, derr
				}
			}
			return nil, lastErr
		}
		return dialGuardedAddr(ctx, network, addr)
	}
}

// stripIPv6Zone 剥掉 IPv6 zone 后缀（fe80::1%eth0 → fe80::1）供 ParseIP 判定，
// 拨号与输出仍保留原始带 zone 值。
func stripIPv6Zone(host string) string {
	if i := strings.IndexByte(host, '%'); i > 0 {
		return host[:i]
	}
	return host
}

// dialGuardedAddr 是实际拨号点（测试可替身断言按序尝试全部 IP）。
var dialGuardedAddr = func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	return d.DialContext(ctx, network, addr)
}

// lookupIPAddr 是可替身的解析点（测试注入重绑定场景：先公网后私网）。
var lookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// guardedTransport 组装远程模板 transport：限 3 跳 + https→http 降级拒绝在 CheckRedirect。
func guardedTransport(proxyStr string) (*http.Transport, *http.Client) {
	tr := &http.Transport{}
	allowPrivate := proxyStr != ""
	if proxyStr != "" {
		if proxyURL, err := url.Parse(proxyStr); err == nil && proxyURL.Host != "" {
			tr.Proxy = http.ProxyURL(proxyURL)
		} else {
			allowPrivate = false
		}
	}
	if !allowPrivate {
		tr.DialContext = guardedDialContext(false)
	} else {
		tr.DialContext = guardedDialContext(true)
	}
	cl := &http.Client{
		Transport: tr,
		Timeout:   20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("远程模板重定向次数超限: %s", redactURLForLog(req.URL.String()))
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
				return fmt.Errorf("拒绝 https→http 降级重定向: %s", redactURLForLog(req.URL.String()))
			}
			return nil
		},
	}
	return tr, cl
}

func newProxyClient(timeout time.Duration) *http.Client {
	_, cl := guardedTransport(config.Current().SystemProxy)
	cl.Timeout = timeout
	return cl
}

// maxRemoteTemplateBytes 是远程模板的体积上限（10MB）：
// 与 converter/script 的下载上限（10<<20）同口径，模板再大也不该整份读进内存。
const maxRemoteTemplateBytes = 10 << 20

// redactURLForLog 去掉 URL 的查询串、片段与密码：模板地址可能是带 token
// 的私有地址，而失败日志会长期保留在 /api/logs。解析失败时按 '?' 截断兜底。
func redactURLForLog(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if i := strings.IndexByte(raw, '?'); i >= 0 {
			return raw[:i]
		}
		return raw
	}
	u.RawQuery = ""
	u.Fragment = ""
	if u.User != nil {
		u.User = url.User(u.User.Username())
	}
	return u.String()
}

func fetchURL(client *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "clash.meta")

	resp, err := client.Do(req)
	if err != nil {
		// *url.Error 的 Error() 含完整目标 URL（可能带凭据查询串），只保留底层原因。
		if ue, ok := err.(*url.Error); ok {
			return nil, fmt.Errorf("请求失败: %w", ue.Err)
		}
		return nil, err
	}
	defer resp.Body.Close()

	// 【修复 saveconv-8】远程模板体积上限 10MB（与 converter/script 下载上限 10<<20 同口径）。
	// LimitReader 多读 1 字节判定超限，避免无上限 ReadAll 把超大响应体整份读进内存。
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteTemplateBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxRemoteTemplateBytes {
		return nil, fmt.Errorf("远程模板体积超出上限 %d 字节: %s", maxRemoteTemplateBytes, redactURLForLog(u))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("状态码异常: %d", resp.StatusCode)
	}
	return body, nil
}

// readFileWithinDir 读 root 内文件，EvalSymlinks 后目标仍须在 root 内（S8 symlink 逃逸）。
func readFileWithinDir(root, target string) ([]byte, error) {
	evalPath, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, fmt.Errorf("模板文件不可达: %w", err)
	}
	evalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("产物目录不可达: %w", err)
	}
	rel, err := filepath.Rel(evalRoot, evalPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("本地模板符号链接逃逸出产物目录: %s", target)
	}
	return os.ReadFile(evalPath)
}

func fetchAny(proxyPrefixURL, directURL string) ([]byte, error) {
	type attempt struct {
		label  string
		client *http.Client
		url    string
	}

	_, directClient := guardedTransport("")
	sysClient := newProxyClient(20 * time.Second)

	attempts := []attempt{
		{"GithubProxy", directClient, proxyPrefixURL},
		{"系统代理", sysClient, directURL},
		{"裸直连", directClient, directURL},
	}

	// 去重键必须是「URL + client」而不是「URL + label」：
	// ghproxy 不可用时 WarpURL 原样返回直连地址，GithubProxy 与裸直连
	// 两次 attempt 的目标与 client 完全相同，仅 label 不同；
	// 按 label 去重等于没去重，同一模板会被拉两次。
	type attemptKey struct {
		url    string
		client *http.Client
	}
	seen := make(map[attemptKey]struct{})
	for _, a := range attempts {
		key := attemptKey{url: a.url, client: a.client}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		data, err := fetchURL(a.client, a.url)
		if err != nil {
			slog.Warn("拉取失败，尝试下一策略", "策略", a.label, "url", redactURLForLog(a.url), "err", err)
			continue
		}
		slog.Debug("拉取成功", "策略", a.label, "url", redactURLForLog(a.url))
		return data, nil
	}
	return nil, fmt.Errorf("所有策略均不可达: %s", redactURLForLog(directURL))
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
	// S4：名称唯一化不在此做——history 落盘在排序+截断后先 resolveIndexPlaceholders
	// 编号，再 RenameDuplicateNodes 兜底纯重名；在此先编号会与截断后序号错位。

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
	// 调用方传入 grp.EffectiveSeparator()，默认与显式空串的区分已在那层完成；
	// 此处不得再把显式空串回落成默认 "|"，否则与 config 口径不一致。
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
		// 【S6 边界】键=占位符左侧；默认序 speed 在 index 右侧已连续（双路确认）。
		// 仅用户把可变块放 index 前时左侧含可变文本会重号——任务要求不破默认行为，
		// 故不改键逻辑，仅注释+测试断言该边界（见 TestIndexVariableBeforeIndexBoundary）。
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
		// 裸名：占位符整段删掉，只清理「因删除而暴露」的拼接分隔符。
		//
		// 不能无条件 TrimPrefix/TrimSuffix：index 块是贴在上一段尾部的，
		// rawName 自带的首尾分隔符（如 "|HK"）属于节点名本身，
		// 不是拼接产物，裁掉就是改用户的节点名。
		return dropIndexPlaceholder(name, separator)
	}
	// 序号紧贴上一段，用短横线连接，与 RenameDuplicateNodes 的 -N 形态一致
	return strings.ReplaceAll(name, config.NameIndexPlaceholder, "-"+seq)
}

// dropIndexPlaceholder 删除全部 index 占位符，并按占位符的实际位置处理相邻分隔符：
//   - 占位符在开头：右侧多出的那一个分隔符是块间拼接符，裁掉一个；
//   - 占位符居中且左右各有一个分隔符：合并成一个。
//
// 占位符在结尾时左侧分隔符一律保留：check 层把占位符直接贴在上一段尾部
// （check.go 的 index 块，占位符前不插分隔符），该分隔符属于节点名本身
// （如 rawName 自带的 "HK|"），裁掉就是改用户的节点名。
// 其余位置的分隔符同样不动。
func dropIndexPlaceholder(name, separator string) string {
	ph := config.NameIndexPlaceholder
	for {
		i := strings.Index(name, ph)
		if i < 0 {
			return name
		}
		before, after := name[:i], name[i+len(ph):]
		atStart := i == 0
		atEnd := i+len(ph) == len(name)
		leftSep := separator != "" && strings.HasSuffix(before, separator)
		rightSep := separator != "" && strings.HasPrefix(after, separator)
		switch {
		case atStart && rightSep:
			after = strings.TrimPrefix(after, separator)
		case !atStart && !atEnd && leftSep && rightSep:
			after = strings.TrimPrefix(after, separator)
		}
		name = before + after
	}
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
	clean, _ := sanitizeYAMLValue(raw).(map[string]any)
	coerceTopLevelScalarKeys(clean)
	return clean
}

// coerceTopLevelScalarKeys 把顶层已知的标量键统一转成字符串。
// 其余字符串键（sni / uuid / ws-opts.path / ws-opts.Host / reality 等）由
// sanitizeYAMLValue 递归转成 string，sequence 层靠 yaml.Marshal 的
// IsNeedQuoted 自动加引号（含 : 、# 、* 或首字符 - 时都会加），
// 因此不需要逐键枚举白名单——枚举法容易漏项，已实测 goccy 能正确转义。
func coerceTopLevelScalarKeys(clean map[string]any) {
	for _, stringKey := range []string{"cipher", "password", "server", "name", "raw_name", "type", "network"} {
		if val, exists := clean[stringKey]; exists && val != nil {
			if _, isStr := val.(string); !isStr {
				clean[stringKey] = fmt.Sprintf("%v", val)
			}
		}
	}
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
	case map[string]string:
		if val == nil {
			return nil
		}
		out := make(map[string]any, len(val))
		for k, inner := range val {
			out[k] = sanitizeYAMLValue(inner)
		}
		return out
	case map[string][]string:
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
	case []map[string]any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = sanitizeYAMLValue(elem)
		}
		return out
	case []map[string]string:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = sanitizeYAMLValue(elem)
		}
		return out
	case []string:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = elem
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
			// 【修复 saveconv-8】远程 custom 模板复用 http/https scheme 闸，
			// 与 fetchMihomoTemplate 的远程分支同口径，杜绝 file:// 等协议被当模板拉取。
			u, err := url.Parse(overwriteURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				return nil, fmt.Errorf("自定义模板地址协议不允许: %s", overwriteURL)
			}
			return fetchAny(
				utils.WarpURL(overwriteURL, utils.IsGhProxyAvailable.Load()),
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
	base, err := parseSkeletonBase()
	if err != nil {
		return nil, fmt.Errorf("解析 mihomo 骨架失败: %w", err)
	}
	// 复制顶层：规则包会覆盖同名键，不能改动缓存里的骨架 map。
	merged := make(map[string]any, len(base)+2)
	for k, v := range base {
		merged[k] = v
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

// skeletonBaseOnce 缓存公共骨架的解析结果：骨架是编译期固定的嵌入资产，
// 每次渲染都重新解析纯属浪费。解析失败的结论同样缓存（资产不会中途变化）。
var (
	skeletonBaseOnce sync.Once
	skeletonBase     map[string]any
	skeletonBaseErr  error
)

func parseSkeletonBase() (map[string]any, error) {
	skeletonBaseOnce.Do(func() {
		skeletonBase = make(map[string]any)
		skeletonBaseErr = yaml.Unmarshal(assets.EmbeddedMihomoBase, &skeletonBase)
	})
	return skeletonBase, skeletonBaseErr
}

// fetchLocalOrAssetTemplate 按 docs-site/docs/Rules.md 的优先级取模板：
// 全局 mihomo-overwrite-url → output 本地副本 → assets 磁盘副本 → 内置 embed → HTTP 自拉。
func fetchLocalOrAssetTemplate(filename string) ([]byte, error) {
	// 显式配置的 mihomo-overwrite-url 优先级最高（文档「模板来源的优先级」#1）：
	// 用户显式配置就是想覆盖其余来源，包括 output/ 下的同名副本。
	// 拉取失败只告警并继续回退，坏 URL 不能让整份规则消失。
	if source := strings.TrimSpace(config.Current().MihomoOverwriteURL); source != "" {
		data, err := fetchMihomoTemplate()
		if err == nil && len(data) > 0 {
			return data, nil
		}
		if err == nil {
			err = fmt.Errorf("模板内容为空")
		}
		// 回环 URL 指向本机自身（默认配置就是它）：本地模板文件不存在属正常形态，
		// 降到 Debug 避免默认部署每次落盘都告警；真正的远程失败必须可见。
		if utils.IsLoopbackLiteralURL(source) {
			slog.Debug("mihomo-overwrite-url 不可用，回退本地/内置模板", "file", filename, "url", source, "err", err)
		} else {
			slog.Warn("mihomo-overwrite-url 拉取失败，回退本地/内置模板", "file", filename, "url", source, "err", err)
		}
	}
	saver, err := method.NewLocalSaver()
	if err == nil {
		candidate := filepath.Join(saver.OutputPath, filename)
		if data, err := readFileWithinDir(saver.OutputPath, candidate); err == nil && len(data) > 0 {
			// saveconv-10：output 同名模板会遮蔽 embed 内置版，优先级语义不变，
			// 仅加可观测，避免「改了内置模板却不生效」无从排查。
			slog.Warn("规则模板命中 output 本地副本（遮蔽内置 embed）", "file", filename, "source", candidate)
			return data, nil
		}
	}
	// 其次读工作目录下的 assets/（本机直接跑二进制时存在）
	assetCandidate := filepath.Join("assets", filename)
	if data, err := readFileWithinDir("assets", assetCandidate); err == nil && len(data) > 0 {
		// r8saveconv-8：磁盘 assets 分支同格式遮蔽 Warn，source 标 assets 候选路径，
		// 与 output 分支口径对齐（它同样遮蔽 embed，改了内置模板不生效需可观测）。
		slog.Warn("规则模板命中 assets 磁盘副本（遮蔽内置 embed）", "file", filename, "source", assetCandidate)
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

// applyRuleOverrides 把组级规则覆盖应用到已解析的渲染结果上。
// providers 按名与预设条目浅合并（同名字段覆盖、其余保留）；
// rules 非空整段替换。未知字段报错指名，不静默放行。
func applyRuleOverrides(m map[string]any, ov *config.RuleOverrides) error {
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
					return fmt.Errorf("规则覆盖包含未知 provider 字段 %q（provider %s）", k, name)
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
	return nil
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
	providerURL := groupProviderURL(grp)
	// 【修复 r8saveconv-4】空直链检查仅当模板含 {{ProviderURL}} 时执行 fail-fast：
	// public-url 不合规时 groupProviderURL 返回空串，且模板确实需要直链时
	// 才会把 url:"" 写进产物；不含占位符的模板（骨架预设）不应被空直链误拦。
	if strings.Contains(content, "{{ProviderURL}}") && strings.TrimSpace(providerURL) == "" {
		return nil, fmt.Errorf("组 provider 直链为空（检查 public-url 配置），拒绝落盘本轮模板")
	}
	content = strings.ReplaceAll(content, "{{ProviderURL}}", providerURL)
	// 残留检查：拼写/大小写出入或 public-url 异常都会让占位符留到客户端
	// 变成字面量 URL 拉取失败且服务端无感知，必须在落盘前拦下。
	if strings.Contains(content, "{{") {
		return nil, fmt.Errorf("模板占位符残留未替换（检查 {{ProviderURL}} 拼写与 public-url）")
	}
	merged, mErr := parseMihomoTemplate([]byte(content))
	if mErr != nil {
		return nil, mErr
	}
	merged["proxies"] = proxies
	if grp.RuleOverrides != nil {
		if err := applyRuleOverrides(merged, grp.RuleOverrides); err != nil {
			return nil, err
		}
	}
	// S3：override 后结构化全字段扫占位符（此前检查在 override 之前、validate 只查 type=http 的 url）。
	// 扫描与引用校验共用上面这一次解析结果，不再对同一份模板重复 Unmarshal。
	if err := scanTemplatePlaceholdersMap(merged); err != nil {
		return nil, err
	}
	// 引用完整性校验：悬空 RULE-SET / provider 引用在落盘前拦下并指名条目，
	// 不再把坏模板分发给客户端才暴露（Task 4）。
	if err := validateRenderedTemplateMap(merged); err != nil {
		return nil, err
	}
	return yaml.Marshal(merged)
}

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
	// 判定与剥离共用 utils 语义：键名先百分号解码再比对 token/api_key
	// （大小写不敏感），保证 ?%74oken=secret 等编码形态也剥掉。
	return utils.StripCredentialQueryParams(content)
}

// groupProviderURL 计算组 mihomo.yaml 中 proxy-providers 指向的本组产物地址。
func groupProviderURL(grp config.ResolvedGroupConfig) string {
	baseRaw := strings.TrimSpace(config.Current().PublicURL)
	base, external := config.ExternalBaseURL()
	if !external {
		if baseRaw != "" && !config.IsLoopbackBaseURL(baseRaw) {
			// 非回环但未通过校验（字符集/scheme/host 非法）：保持既有 fail-fast，
			// 让模板渲染期拒绝落盘，绝不把坏基址写进客户端 YAML。
			slog.Warn("public-url 不合规，拒绝拼 provider 直链", "组", grp.Name, "public-url", baseRaw)
			return ""
		}
		if baseRaw != "" {
			// 显式回环等同未配置：保留本机自拉回退，只警告，
			// 不把回环地址当公网直链写进产物。
			slog.Warn("public-url 指向本机地址，按未配置处理，provider 直链回退本机自拉",
				"组", grp.Name, "public-url", baseRaw, "回退", config.LocalBaseURL())
		}
		// 未配置 public-url 时退回本机（仅用于本地导入场景）。
		// 盘上的回环直链是既定的本地自拉语义：客户端经 /group 下载时，
		// 网关 renderMihomoForClient 会把本机基址替换成请求基址再下发。
		base = config.LocalBaseURL()
	}
	// 凭据只在网关下载期注入（app/gateway.go rewriteOwnProviderTokens），
	// 落盘直链永不含凭据：这是「产物绝不内嵌凭据」取舍与客户端可刷新的唯一
	// 不矛盾形态——此前落盘拼 token 再被 stripProviderTokens 剥掉、网关又
	// 只替换已有值不追加，盘上 token 恒为空、客户端刷新必 401。
	providerURL := base + "/group/" + grp.Name + "/all.yaml"
	// 【历史修复 2026-11-30】直链曾在此拼 token 后 URL 编码；拼进
	// assets/Mihomo-Rules-126.yaml 的 `url: "{{ProviderURL}}"` 时若 token 含 `"`，
	// 落盘后的 YAML 直接解析失败 → 模板合并报错 →
	// 命中降级分支写成纯节点列表，**29 个策略组与全部分流规则静默消失**，
	// 而日志只有一条 Warn、前端仍显示「检测成功」。
	// api-key / subscription-key 由用户手填，没有字符集约束，必须在这里兜住。
	return providerURL
}

// 旧版曾有 replaceProviderToken/refreshProviderToken：落盘拼 token、
// 零可用轮次再刷盘。凭据链改为「盘上不落、网关注入」后两者失去对象，已删。

// validGroupName 是组名白名单的最后一道防线。
//
// app 层入口（gateway / server / share_handler）已有同样的校验，
// 但 SaveGroup 是 save 包的直接落盘点，subctl、手改 config.yaml、
// 以及未来的新调用方都能绕过入口校验。组名会被拼进文件路径，
// 一旦允许 ../ 或绝对路径就是任意目录写入，因此这里必须再校验一次。
//
// 判据统一走 config.ValidateGroupName（全仓唯一实现，含 Windows 保留名），
// 不再在 save 里维护第二份正则与保留名表，避免两处口径漂移。
func validGroupName(name string) bool {
	return config.ValidateGroupName(name) == nil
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
	// 主产物 port 闸（S9）：免检直通可达坏 port，未过滤时 all.yaml/mihomo.yaml 会带非法端口。
	// 只能在此过滤 alive 集合；rawList/history 视图口径不变（过滤仅作用于 proxiesList，
	// 实现方式：alive 判定后端口非法者同时标 skipped 保留于 rawList）。
	badPortCount := 0
	for _, r := range results {
		if r.Proxy == nil {
			continue
		}
		// 判据唯一真源在 check.IsAliveResult（_state 优先、缺失回退 skipped:bool、
		// 都缺省视为 alive）。port 用 converter/model 同口径解析后判 1-65535。
		isAlive := check.IsAliveResult(r)
		if isAlive && !validProxyPort(r.Proxy) {
			badPortCount++
			r.Proxy["_state"] = "skipped"
			r.Proxy["_state_reason"] = "端口非法"
		}
	}
	if badPortCount > 0 {
		slog.Warn("端口非法节点已跳过，未写入主产物", "组", grp.Name, "数量", badPortCount)
	}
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
	rawList := make([]map[string]any, 0, len(results)) // 全量视图（alive+skipped+slow，含内部标记）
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
		// 判定状态统一委托 check.NodeState（_state 优先、缺失回退 skipped:bool、
		// 都缺省视为 alive）。两套标记并存是因为 _state 是本轮新增的（携带可读
		// 原因），而 skipped 是既有字段，历史产物与部分测试仍只带它。
		// 判定本身不在本层复刻——节点明细页曾因此与 all.yaml 口径分叉。
		state := check.NodeState(clean)
		if _, ok := clean["_state"]; !ok {
			// 补写 _state 是为了让后续只认 _state 的消费者（前端视图）看到
			// 与落盘一致的结论；原因文案只在确实因协议过滤跳过时补。
			if state == "skipped" {
				if _, ok := clean["_state_reason"]; !ok {
					clean["_state_reason"] = "协议在过滤列表内"
				}
			}
			clean["_state"] = state
		}
		rawList = append(rawList, clean)
		rawSpeeds = append(rawSpeeds, r.Speed)
		// 只有 alive 进 all.yaml；skipped/slow 是软禁用，只出现在视图里。
		// 这里只记下标不立即剥离：剥离统一放到编号之后做一次（见 1c），
		// 否则 alive 节点会被 all 与 all-raw 各剥一次。
		if state == "alive" {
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
	// 1c. 全量剥离内部标记只做一次，all.yaml 与 all-raw.yaml 共用这批副本：
	// 旧实现 alive 节点被剥两次（all 一次、all-raw 一次）、其余一次，
	// 现在每个节点恰好一次，all.yaml 按 rawList 下标从同一批副本里取。
	// 必须放在 RenameDuplicateNodes 之后：先剥后编号会让 all-raw 留下旧名字。
	strippedRaw := make([]map[string]any, len(rawList))
	for i, n := range rawList {
		strippedRaw[i] = stripInternalState(n)
	}
	// 仅 alive，供客户端直用。
	proxiesList := make([]map[string]any, 0, len(proxiesRawIdx))
	for _, rawIdx := range proxiesRawIdx {
		proxiesList = append(proxiesList, strippedRaw[rawIdx])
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
	// S1：all/mihomo 分文件判存。零可用时 all 已存在则不覆盖；mihomo 被删则用当前轮节点集（空 proxiesList）重建。
	mihomoYamlExists := false
	if _, statErr := os.Stat(filepath.Join(groupDir, "mihomo.yaml")); statErr == nil {
		mihomoYamlExists = true
	}
	// S1 同代补建完成标志：取 writeGroupMultiFormat 的真实返回值。
	// 主产物补建成功而六格式全失败时必须为 false，否则后续会误以为六格式已同代。
	s1Rebuilt := false
	// sixInSync 记录六格式是否与主产物同代。
	// true 表示六格式对应磁盘上的主产物（旧代保留或本轮已同步重写），
	// 此时任何删除六格式的分支都不得执行；false 才允许删旧防跨代分发。
	sixInSync := true
	switch {
	case skipPrimaryArtifacts && allYamlExists && mihomoYamlExists:
		slog.Warn("已有 all.yaml/mihomo.yaml 且本轮无可用节点，保留其磁盘现状不覆盖", "组", grp.Name)
	case skipPrimaryArtifacts && allYamlExists && !mihomoYamlExists:
		// 同代补建（S1）：用旧 all 节点集（而非本轮空 proxiesList）在内存构建 mihomo，
		// 先还原旧 all 成功后再写 mihomo，最后用同集重写六格式多产物，保证六产物同代。
		// 旧 all 不可解析时绝不用空集补建空 mihomo（跨代+清掉可用订阅），只 Warn 保留旧 all。
		allPath := filepath.Join(groupDir, "all.yaml")
		oldAll, rerr := os.ReadFile(allPath)
		ok := false
		oldCount := 0
		if rerr == nil {
			var oldDoc map[string]any
			var oldProxies []map[string]any
			uerr := yaml.Unmarshal(oldAll, &oldDoc)
			if uerr == nil {
				arr, isArr := oldDoc["proxies"].([]any)
				if !isArr {
					// 缺键或非 []any：解析成功但旧代理集为空不可信，视同不可解析，只 Warn 不补建。
					slog.Warn("已有 all.yaml 的 proxies 缺失或非列表，不补建 mihomo.yaml（保留旧 all）", "组", grp.Name)
				} else {
					for _, e := range arr {
						if mm, ok3 := e.(map[string]any); ok3 {
							oldProxies = append(oldProxies, mm)
						}
					}
					if len(oldProxies) == 0 && len(arr) > 0 {
						slog.Warn("已有 all.yaml 的 proxies 列表无合法节点，不补建 mihomo.yaml（保留旧 all）", "组", grp.Name)
					} else {
						oldCount = len(oldProxies)
						// 先构建 mihomo 于内存，避免构建失败留下半代。
						_, mihomoData, berr := buildGroupYAMLData(grp, oldProxies)
						if berr != nil {
							slog.Error("构建补建 mihomo.yaml 失败", "组", grp.Name, "err", berr)
						} else if !writeGroupFile(allPath, oldAll) {
							// 还原旧 all 成功后才允许写 mihomo：还原失败不写 mihomo，防止半代。
							slog.Error("还原已有 all.yaml 失败", "组", grp.Name)
						} else if !writeGroupFile(filepath.Join(groupDir, "mihomo.yaml"), mihomoData) {
							slog.Error("补建 mihomo.yaml 写入失败", "组", grp.Name)
						} else {
							ok = true
							// 六格式必须与补建后的主产物同代：取真实返回值，
							// 失败即标记不同代，由末尾分支删旧。
							s1Rebuilt = writeGroupMultiFormat(groupDir, grp, oldProxies)
							sixInSync = s1Rebuilt
						}
					}
				}
			}
			if uerr != nil {
				slog.Warn("已有 all.yaml 不可解析，不补建 mihomo.yaml（保留旧 all）", "组", grp.Name, "err", uerr)
			}
		}
		if ok {
			slog.Info("组产物已落盘（补缺失 mihomo.yaml，已有 all.yaml 保留）", "组", grp.Name, "节点", oldCount, "历史", len(historyPool))
		} else {
			slog.Error("组产物落盘不完整", "组", grp.Name)
		}
	case skipPrimaryArtifacts && !allYamlExists && mihomoYamlExists:
		// S1 的对称情形：mihomo 在而 all 丢。
		// 不能落进 default 用本轮空 proxiesList 重写 mihomo——那会把上一份可用的
		// 内联节点清空。改为从 mihomo 内联 proxies 重建 all.yaml，mihomo 原样保留；
		// 六格式与 mihomo 同代，一并保留。
		mihomoPath := filepath.Join(groupDir, "mihomo.yaml")
		oldMihomo, rerr := os.ReadFile(mihomoPath)
		restored := false
		restoredCount := 0
		if rerr != nil {
			slog.Warn("读取已有 mihomo.yaml 失败，保留其磁盘现状", "组", grp.Name, "err", rerr)
		} else {
			var oldDoc map[string]any
			if uerr := yaml.Unmarshal(oldMihomo, &oldDoc); uerr != nil {
				slog.Warn("已有 mihomo.yaml 不可解析，不重建 all.yaml（保留 mihomo）", "组", grp.Name, "err", uerr)
			} else {
				arr, _ := oldDoc["proxies"].([]any)
				rebuilt := make([]map[string]any, 0, len(arr))
				for _, e := range arr {
					if mm, ok3 := e.(map[string]any); ok3 {
						rebuilt = append(rebuilt, mm)
					}
				}
				if len(rebuilt) == 0 && len(arr) > 0 {
					slog.Warn("已有 mihomo.yaml 的 proxies 列表无合法节点，不重建 all.yaml（保留 mihomo）", "组", grp.Name)
				} else if allData, merr := yaml.Marshal(map[string]any{"proxies": rebuilt}); merr != nil {
					slog.Error("序列化 mihomo 内联节点失败", "组", grp.Name, "err", merr)
				} else if writeGroupFile(filepath.Join(groupDir, "all.yaml"), allData) {
					restored = true
					restoredCount = len(rebuilt)
				} else {
					slog.Error("重建 all.yaml 失败（mihomo 保留不动）", "组", grp.Name)
				}
			}
		}
		if restored {
			slog.Info("组产物已补建缺失 all.yaml（mihomo 保留）", "组", grp.Name, "节点", restoredCount)
		}
	default:
		primaryOK := writeGroupYAML(grp, proxiesList)
		if primaryOK {
			slog.Info("组产物已落盘", "组", grp.Name, "节点", len(proxiesList), "历史", len(historyPool))
		} else {
			slog.Error("组产物落盘不完整", "组", grp.Name)
		}
		switch {
		case !skipPrimaryArtifacts && len(proxiesList) > 0:
			// 成对写成功才动六格式：all 写失败时六格式若先跨代，
			// 客户端会拿到「旧 all + 新六格式」的矛盾组合。
			if primaryOK {
				sixInSync = writeGroupMultiFormat(groupDir, grp, proxiesList)
			}
		case skipPrimaryArtifacts && primaryOK:
			// 新组无旧主产物：主产物已按空集写出，六格式没有对应内容，删旧。
			sixInSync = false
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
		// 直接复用 1c 已剥离好的全量副本：内容与再剥一次完全相同。
		if data, err := yaml.Marshal(map[string]any{"proxies": strippedRaw}); err != nil {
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
			// 【修复 2026-12-04】落盘前剥离内部标记。
			// historyPool 节点带着 _state/_state_reason（check 层评分需要），
			// 但 history.yaml 是落盘产物，与 all.yaml / all-raw.yaml 同口径，
			// 不该把内部字段写出去。此前这里只调 sanitizeProxyForYAML，
			// 而它只清洗类型不删键，_state 就跟着进了文件。
			// 剥离与类型清洗合成一趟遍历（旧实现串行两次整份深拷贝）。
			pool = append(pool, stripAndSanitizeProxyForYAML(p, stripOptions{
				keepSubURLAndScore: true,
				keepRawName:        true,
			}))
		}
		// S7：按 history_score 降序截断 TopN；上限 5000 与既有「大组数千节点」量级一致（free 组曾数千节点），
		// 截断保证 history.yaml 体积有界，缺 type/缺分数按 0 分处理不擅自改过期滤判定。
		sortHistoryByScoreDesc(pool)
		deduped := deduplicateByProxyKey(pool)
		if len(deduped) > maxHistoryPoolSize {
			slog.Warn("历史池超上限截断", "组", grp.Name, "原数量", len(deduped), "截取后", maxHistoryPoolSize)
			deduped = deduped[:maxHistoryPoolSize]
		}
		if deduped == nil {
			deduped = []map[string]any{}
		}
		// S4：排序+去重+截断之后再编号（序号在最终保留集上连续，且占位符最终落盘前必清）。
		resolveIndexPlaceholders(deduped, grp.EffectiveSeparator())
		utils.RenameDuplicateNodes(deduped)
		if data, err := yaml.Marshal(map[string]any{"proxies": deduped}); err != nil {
			slog.Error("序列化组历史池失败", "组", grp.Name, "err", err)
		} else {
			writeGroupFile(filepath.Join(groupDir, "history.yaml"), data)
		}
	}

	// 6. 六格式（Surge / Loon / QX / sing-box / Stash / Egern）已在上面按分支处理：
	//    常规路径在有 alive 且主产物成对写成功后重写；
	//    S1 补建带 oldProxies 重写并回填 sixInSync。
	// 这里只剩一种收尾：主产物本轮已被重写、六格式却没跟上（如 S1 主产物补建成功
	// 但多格式全失败）时，删旧六文件防止跨代分发。
	//
	// 反方向同样重要：主产物保留旧代时（全坏 port、旧 all 不可解析、仅有 mihomo），
	// 六格式必须与主产物同存，不能凭本轮 badPortCount 单方面删掉上一代的六文件。
	if !sixInSync {
		removed, failed := 0, 0
		for _, t := range multiFormatTargets {
			if rerr := os.Remove(filepath.Join(groupDir, t.file)); rerr == nil {
				removed++
			} else if !os.IsNotExist(rerr) {
				failed++
				slog.Warn("旧多格式产物删除失败，仍会继续分发", "组", grp.Name, "文件", t.file, "err", rerr)
			}
		}
		if failed > 0 {
			slog.Warn("六格式与主产物跨代，旧多格式产物未全部移除", "组", grp.Name, "已移除", removed, "未移除", failed)
		} else {
			slog.Warn("六格式与主产物跨代，已移除旧多格式产物", "组", grp.Name, "数量", removed)
		}
	}

	// 成功日志已在调用 writeGroupYAML 之后打印（据其返回值决定），此处不再重复
}

// countAlive 统计结果集中「真正 alive」的节点数，判据唯一真源在 check.CountAlive：
// _state 优先；缺失时回退看 skipped:bool；两者都缺省视为 alive。
//
// 存在的理由：SaveGroup 的零节点守卫必须看这个数，而不是 len(results)。
// results 里可以全是 slow / skipped，那种情况下 len 非零但产物会是空的。
func countAlive(results []check.Result) int {
	return check.CountAlive(results)
}

// validProxyPort 复用 converter/model.ParsePort 唯一真源，保证主产物与六格式端口闸一致。
//
// mieru 例外：它的端口是 port 与 port-range 二选一（mihomo adapter/outbound/mieru.go
// 明确拒绝两者并存）。只带合法 port-range 的节点在 proxy/parse 层已被保留，
// 这里必须同样放行，否则 alive 节点会被标成 skipped/端口非法、不进主产物。
// 判据与 proxy/parse/normalize.go 的 validMieruPortRange 对齐。
func validProxyPort(p map[string]any) bool {
	if _, ok := model.ParsePort(p["port"]); ok {
		return true
	}
	t, _ := p["type"].(string)
	return t == "mieru" && validMieruPortRange(p["port-range"])
}

// validMieruPortRange 校验 mieru 的 port-range 是否可被 mihomo 接受：
// 格式必须是 "begin-end"，begin/end 均在 1-65535 且 begin <= end；非字符串判非法。
// 与 proxy/parse/normalize.go 同名函数保持同一口径（该包不便反向依赖 save）。
func validMieruPortRange(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	begin, end, ok := strings.Cut(strings.TrimSpace(s), "-")
	if !ok {
		return false
	}
	b, okB := utils.ParsePort(strings.TrimSpace(begin))
	e, okE := utils.ParsePort(strings.TrimSpace(end))
	return okB && okE && b <= e
}

// maxHistoryPoolSize 是 history 落盘 TopN 上限（S7）：与既有「大组数千节点」量级一致的 5000，
// 保证 history.yaml 体积有界；超限按 history_score 降序保留头部。
const maxHistoryPoolSize = 5000

// stripOptions 控制内部字段剥离口径（S5）。
type stripOptions struct {
	keepSubURLAndScore bool // history 保留 sub_url/history_score
	keepRawName        bool // history 保留 raw_name：读取端靠它把成品名还原成机场原名，缺了会在成品名上再拼一次、名字滚雪球
	sanitizeValues     bool // 同一趟遍历顺便做 sanitizeYAMLValue（history 落盘省一次深拷贝）
}

// stripInternalState 返回去掉内部标记字段的节点副本（默认 all/all-raw 口径）。
func stripInternalState(n map[string]any) map[string]any {
	return stripInternalStateOpts(n, stripOptions{})
}

// stripAndSanitizeProxyForYAML 一趟遍历同时完成 strip 与 sanitize。
// 旧实现在 history 落盘前串行调用两次（strip → sanitize），每一步都是整份深拷贝；两步互不依赖，合并后只拷一次。
func stripAndSanitizeProxyForYAML(n map[string]any, opts stripOptions) map[string]any {
	if n == nil {
		return nil
	}
	opts.sanitizeValues = true
	out := stripInternalStateOpts(n, opts)
	coerceTopLevelScalarKeys(out)
	return out
}

// stripInternalStateOpts 递归删 _ 前缀键；顶层三元数据键在 all 口径剥除、history 口径保留 sub_url/history_score。
// 白名单核查（grep 生产者）：合法下划线 mihomo 字段无——_state/_state_reason 为内部标记，_dk 为 utils 去重缓存（dedup.go:12，
// 调用方须清理）；其余 _domain/_req 等仅 converter 脚本内部键，不进节点 map。故无白名单、_ 前缀全删。
func stripInternalStateOpts(n map[string]any, opts stripOptions) map[string]any {
	if n == nil {
		return nil
	}
	out := make(map[string]any, len(n))
	for k, v := range n {
		if shouldStripKey(k, true, opts) {
			continue
		}
		out[k] = stripValue(v, opts)
	}
	return out
}

func shouldStripKey(k string, topLevel bool, opts stripOptions) bool {
	if strings.HasPrefix(k, "_") {
		return true
	}
	if topLevel {
		switch k {
		case "sub_url", "history_score":
			if opts.keepSubURLAndScore {
				return false
			}
			return true
		case "raw_name":
			return !opts.keepRawName
		case "group_proxy", "skipped":
			return true
		}
	}
	return false
}

// stripValue 递归删嵌套 map 的 _ 前缀键（嵌套层不删顶层三元数据键）。
func stripValue(v any, opts stripOptions) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, inner := range val {
			if shouldStripKey(k, false, opts) {
				continue
			}
			out[k] = stripValue(inner, opts)
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(val))
		for k, inner := range val {
			if shouldStripKey(k, false, opts) {
				continue
			}
			out[k] = stripValue(inner, opts)
		}
		return out
	case map[string][]string:
		out := make(map[string]any, len(val))
		for k, inner := range val {
			if shouldStripKey(k, false, opts) {
				continue
			}
			out[k] = stripValue(inner, opts)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = stripValue(e, opts)
		}
		return out
	case []map[string]any:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = stripValue(e, opts)
		}
		return out
	case []map[string]string:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = stripValue(e, opts)
		}
		return out
	case []string:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = e
		}
		return out
	default:
		if opts.sanitizeValues {
			return sanitizeYAMLValue(v)
		}
		return v
	}
}

// historyScoreOf 取节点历史分，口径统一在 utils.NormalizeHistoryScore：
// 字符串按数值解析（"12" → 12），NaN/Inf/非数值按「无分数」处理为 0，
// 与 check 层评分、history 载入共用同一实现。
func historyScoreOf(p map[string]any) float64 {
	n, _ := utils.NormalizeHistoryScore(p["history_score"])
	return float64(n)
}

func sortHistoryByScoreDesc(pool []map[string]any) {
	if len(pool) < 2 {
		return
	}
	// 先算一次分数再排序：比较器里每次重取 history_score 并 ParseFloat，
	// n=5000 时约 6 万次重复解析，而分数在整个排序过程中不会变。
	// 用带分数的条目排序、最后写回 pool，保证稳定排序的语义不变。
	type scoredNode struct {
		node  map[string]any
		score float64
	}
	items := make([]scoredNode, len(pool))
	for i, p := range pool {
		items[i] = scoredNode{node: p, score: historyScoreOf(p)}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].score > items[j].score
	})
	for i := range items {
		pool[i] = items[i].node
	}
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
	// Source 是节点来源订阅的净地址（sub_url：无查询串、无 userinfo），
	// 供前端按订阅链接汇总对照；不能放原始订阅 URL，避免把 token 带到界面。
	Source string `json:"source,omitempty"`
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
		// 判定统一委托 check.NodeState：_state 优先、缺失回退 skipped:bool、
		// 都缺省视为 alive。此前这里自己写一份只认 `_state` 的实现，
		// 于是只带 skipped:true 的节点（协议过滤直通路径）在 all.yaml 里被排除、
		// 在这个视图里却被算作可用——两处口径分叉。
		state := check.NodeState(n)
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
			// 历史池里的旧 sub_url 可能仍带查询串/userinfo（旧版未脱敏），
			// 出口前统一按当前 stripQuery 口径清洗，绝不把凭据带进 nodes-view。
			Source: proxyutils.CanonicalSourceKey(toStringField(n["sub_url"])),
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

// linkGroupArtifact 是备份硬链接的入口。
// 单独成变量只为了让测试能注入「文件系统不支持硬链接」的分支：
// 生产路径永远是 os.Link，与 readGroupArtifact 的注入模式一致。
var linkGroupArtifact = os.Link

// syncGroupArtifact 是 rename 前刷盘的入口。
// 单独成变量只为了让测试注入 Sync 失败（磁盘满、断电无法在单测里真实构造）：
// 生产路径永远是文件句柄自己的 Sync。
var syncGroupArtifact = func(f *os.File) error { return f.Sync() }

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
	// 先读一次旧内容：既用于判断内容是否真的变化，也作为硬链接不可用时的备份源。
	// 旧实现无条件「读旧文件 + 写 .prev + 写新文件」，同样的内容被重复落盘时
	// 白白付出 1 读 2 写 3 rename；这里把读的结果复用起来。
	old, readErr := os.ReadFile(path)
	exists := readErr == nil
	// 内容完全相同时跳过整轮备份与重写。
	// 例外 nodes-view.json：前端会展示它的 mtime，必须保持每次落盘都刷新。
	// 注意这不改变 .prev 语义：内容没变就不算新版本，更早的备份反而更有价值。
	if exists && bytes.Equal(old, data) && filepath.Base(path) != "nodes-view.json" {
		return true
	}
	// 写盘前留最近 2 版备份（.prev / .prev2），与配置文件的 .bak 语义区分；
	// 备份失败不阻断主写入（产物仍要分发），但留 Warn 不静默。
	if exists {
		_ = os.Remove(path + ".prev2")
		_ = os.Rename(path+".prev", path+".prev2")
		// 优先硬链接：.prev 与主产物共享同一 inode，零拷贝且原子。
		// 随后主产物由 rename 换成新 inode，.prev 仍指向旧内容，备份语义不变。
		// 不支持硬链接的文件系统（exFAT、部分网络盘、权限受限）回退为整份复制。
		if lerr := linkGroupArtifact(path, path+".prev"); lerr != nil {
			// saveconv-14：回退路径同走 tmp+rename 原子写，进程在半截写入被杀
			// 时旧 .prev 不被截断；失败已 Warn 且不阻断主写（下方继续）。
			tmpPrev := fmt.Sprintf("%s.prev.tmp.%d", path, rand.Uint64())
			if werr := os.WriteFile(tmpPrev, old, 0644); werr != nil {
				// r8saveconv-9：WriteFile 失败也可能留下半截 tmp，一并删掉。
				_ = os.Remove(tmpPrev)
				slog.Warn("组产物备份失败（继续写入主产物）", "path", path, "err", werr)
			} else if werr := os.Rename(tmpPrev, path+".prev"); werr != nil {
				slog.Warn("组产物备份失败（继续写入主产物）", "path", path, "err", werr)
				_ = os.Remove(tmpPrev)
			}
		}
	} else if readErr != nil && !os.IsNotExist(readErr) {
		// 读失败但不是「文件不存在」：不阻断主写入，留一条线索。
		slog.Warn("组产物旧内容读取失败，跳过备份", "path", path, "err", readErr)
	}
	if err := writeGroupFileTmp(path, data); err != nil {
		slog.Error("组产物写入失败", "path", path, "err", err)
		return false
	}
	return true
}

// writeGroupFileAtomic 与 writeGroupFile 相同，只是把失败记成 Warn 而非 Error。
// 给「增强产物」用：多格式配置写失败不影响主产物，不该在日志里冒充致命错误。
func writeGroupFileAtomic(path string, data []byte) bool {
	if err := writeGroupFileTmp(path, data); err != nil {
		slog.Warn("增强产物写入失败", "path", path, "err", err)
		return false
	}
	return true
}

// writeGroupFileTmp 把 data 写成同目录唯一临时文件，刷盘并关闭后再原子 rename 到 path。
// 协议与 save/method/stats.go 的 writeFileAtomic 一致：写 → Sync → Close（检查错误）→ rename。
// 缺了 rename 前的 Sync，崩溃时序下文件名可能指向尚未落定的空/半截内容；
// Close 的错误同样必须检查，它可能携带延迟报告的写入失败。
func writeGroupFileTmp(path string, data []byte) error {
	tmp := fmt.Sprintf("%s.tmp.%d", path, rand.Uint64())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	// rename 之前先把数据刷盘，否则崩溃时序下文件名可能指向空内容。
	if err := syncGroupArtifact(f); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := method.RenameWithRetry(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// buildGroupYAMLData 在内存中构建 all 与 mihomo 两份产物字节（不落盘）。
// 供 writeGroupYAML 成对写盘与 S1 补建分支「先构建、后还原 all、再写 mihomo」复用。
func buildGroupYAMLData(grp config.ResolvedGroupConfig, proxiesList []map[string]any) ([]byte, []byte, error) {
	allYamlData, err := yaml.Marshal(map[string]any{"proxies": proxiesList})
	if err != nil {
		return nil, nil, err
	}
	// ponytail: 先构建 mihomo 成功再成对写；失败才写新 all + 裸节点 mihomo（同代），禁止跨代旧 mihomo 与新 all 矛盾。
	mihomoData := allYamlData
	if grp.RulePreset != config.RulePresetDirectPure {
		pendingMihomo, pendingErr := buildGroupMihomoYAML(grp, proxiesList)
		if pendingErr == nil && len(pendingMihomo) > 0 {
			if cleaned, stripped := stripProviderTokens(string(pendingMihomo)); stripped {
				pendingMihomo = []byte(cleaned)
				slog.Warn("落盘前已剥离 mihomo.yaml 中的 token 参数（产物不内嵌凭据）",
					"group", grp.Name, "preset", grp.RulePreset)
			}
			mihomoData = pendingMihomo
		} else if pendingErr != nil {
			slog.Warn("合并组规则模板失败，降级保存纯节点列表（与新 all 同代）",
				"group", grp.Name, "preset", grp.RulePreset, "err", pendingErr)
		} else {
			slog.Warn("规则模板为空，降级保存纯节点列表", "group", grp.Name, "preset", grp.RulePreset)
		}
	}
	return allYamlData, mihomoData, nil
}

// readGroupArtifact 是成对写盘读取旧 all 字节的入口。
// 单独成变量只为了让测试能注入「文件存在但读取失败」（权限错误）：
// 生产路径永远是 os.ReadFile，没有其它实现。
var readGroupArtifact = os.ReadFile

// writeGroupArtifact / writeGroupArtifactAtomic 是成对写盘的写入入口。
// 单独成变量只为了让测试注入「mihomo 写失败」「回滚失败」「重试成功」
// 这类磁盘上难以构造的半代场景；生产路径永远是下面两个真实实现。
var (
	writeGroupArtifact       = writeGroupFile
	writeGroupArtifactAtomic = writeGroupFileAtomic
)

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

	allYamlData, mihomoData, err := buildGroupYAMLData(grp, proxiesList)
	if err != nil {
		slog.Error("序列化组节点失败，跳过写入", "组", grp.Name, "err", err)
		return false
	}
	// 成对写盘：all 写失败（磁盘满、Windows 上文件被占导致 rename 失败）时
	// 绝不写 mihomo，否则磁盘上会是「旧 all + 新 mihomo」跨代组合。
	// writeGroupFile 失败时不碰目标文件，旧 all 原样保留。
	allPath := filepath.Join(groupDir, "all.yaml")
	oldAll, oldAllErr := readGroupArtifact(allPath)
	if oldAllErr != nil && !os.IsNotExist(oldAllErr) {
		// 读失败不等于没有旧文件：此时无法暂存旧字节用于回滚，
		// 若照常覆盖，mihomo 再失败就只能删掉一份仍可能可用的 all。
		// 直接放弃本轮成对写盘，all / mihomo 都保持磁盘现状。
		slog.Error("读取旧 all.yaml 失败，放弃本轮成对写盘", "组", grp.Name, "err", oldAllErr)
		return false
	}
	hasOldAll := oldAllErr == nil
	if !writeGroupArtifact(allPath, allYamlData) {
		return false
	}
	mihomoPath := filepath.Join(groupDir, "mihomo.yaml")
	if !writeGroupArtifact(mihomoPath, mihomoData) {
		// 反方向同样必须成对：mihomo 写失败时新 all 已经落盘，
		// 不回滚就是「新 all + 旧 mihomo」跨代组合（sixInSync 仍为 true，
		// 六格式也留在旧代）。用写盘前暂存的旧字节原子还原；
		// 原本没有 all.yaml 时删掉新文件，不留下孤立的 all。
		rolledBack := false
		if hasOldAll {
			rolledBack = writeGroupArtifactAtomic(allPath, oldAll)
		} else {
			rerr := os.Remove(allPath)
			rolledBack = rerr == nil || os.IsNotExist(rerr)
		}
		if rolledBack {
			return false
		}
		// 回滚失败：磁盘上是「新 all + 旧 mihomo」，而调用方 sixInSync 仍为 true，
		// 错配会被长期冻结。先重试写 mihomo，成功即两者同为新代，
		// 按成功返回让六格式跟随新代重写。
		if writeGroupArtifact(mihomoPath, mihomoData) {
			return true
		}
		// 重试仍失败：删掉新 all。只剩旧 mihomo 时，下一轮会走
		// 「仅 mihomo」补齐分支从内联节点重建 all，属可自愈状态；
		// 留着新 all 反而与旧 mihomo / 六格式长期错配。
		if rerr := os.Remove(allPath); rerr == nil || os.IsNotExist(rerr) {
			return false
		}
		slog.Error("mihomo 写失败且 all.yaml 无法回滚或删除，产物可能跨代错配", "组", grp.Name)
		return false
	}
	return true
}

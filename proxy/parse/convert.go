package parse

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"bufio"
	"bytes"

	"github.com/Wenaixi/submatrix/utils"
	"github.com/samber/lo"

	"net/url"

	"github.com/goccy/go-yaml"
	"github.com/metacubex/mihomo/common/convert"
)

var (
	v2rayRegexOnce         sync.Once
	v2rayLinkRegexCompiled *regexp.Regexp
)

var (
	// mdLinkRegex 匹配 Markdown 链接语法: [描述](https://...)
	mdLinkRegex = regexp.MustCompile(`\[([^\]]*)\]\((https?://[^\s)]+)\)`)

	// `https://...` 内联代码块
	mdInlineCodeURLRegex = regexp.MustCompile("`(https?://[^`\\s]+)`")

	// ``` 或 ~~~ 围栏代码块内的内容
	mdFenceBlockRegex = regexp.MustCompile("(?s)(?:```|~~~)[^\\n]*\\n(.+?)(?:```|~~~)")

	// 通用 http/https URL（用于代码块内逐行扫描）
	plainURLRegex = regexp.MustCompile(`https?://[^\s"'<>\)\]]+`)
)

// fullParseMaxBytes 「整份文档一次性 unmarshal」的体积上限。
//
// goccy/go-yaml 解析前要建整份 token 与 AST，峰值约为原文的 100~150 倍
// （yamlchunk.go 头顶的实测：4.4MB / 5 万节点一次性 Unmarshal 峰值 500~600MB）。
// 订阅上限默认 50MB，若在分块解析之前先做一次整份 unmarshal，
// 放大就发生在防护之前，分块防线等于不存在。
//
// 8MB 是「这条整份解析路径仍然安全」的经验上限（约 0.8~1.2GB 峰值）。
// 超过它的正文交给分块（Clash）与行级解析；真实 sing-box 配置远小于该量级。
//
// ponytail: 8MB 内整份解析峰值约 1.2GB/并发，属已接受取舍（R3 推翻「绕上限」后定案，
// 本批不设新上限、不改判定逻辑）。当前调用链为串行（FetchGroupProxies 逐 URL
// 同步解析、预检逐条串行试拉），无现成解析并发闸，故总峰值即单份峰值；
// 若将来改成并发解析，必须先按「单份峰值 × 并发数」算总峰值并加并发闸，
// 或把 looksStructured 统一到全部整份入口后再谈收紧上限。
const fullParseMaxBytes = 8 << 20

// flowPendingMaxBytes 多行 flow 续拼缓冲的字节上限（4MB）：pending 无上限时，
// 畸形输入可让内存与逐行扫描成本无限增长；超过即按失败丢弃并记录原因，不再续拼。
const flowPendingMaxBytes = 4 << 20

// ParseSingBoxWithMetadata 解析带注释元数据的 Sing-Box 配置文件
// 处理形如 #profile-title: ... 开头，主体为 JSON 的文件
func ParseSingBoxWithMetadata(data []byte) []map[string]any {
	return ParseSingBoxWithMetadataWithCounter(data, nil)
}

// ParseSingBoxWithMetadataWithCounter 是 ParseSingBoxWithMetadata 的 per-call 计数版本。
func ParseSingBoxWithMetadataWithCounter(data []byte, fc *FailCounter) []map[string]any {
	// 快速特征检测：必须包含 outbounds 关键字。
	//
	// 同时收紧体积与结构两道守卫，避免抢在分块/行级解析之前做整份 AST 放大：
	//   - 体积：超过 fullParseMaxBytes 直接放弃，交给分块路径；
	//   - 结构：用同包 looksStructured，而不是「首个字符必须是 '{'」——
	//     后者会误伤 YAML 形态的 sing-box 配置（outbounds: 顶格写）。
	// looksStructured 偏保守，误判只会退回慢路径，不会丢数据。
	if len(data) > fullParseMaxBytes ||
		!bytes.Contains(data, []byte("outbounds")) ||
		!looksStructured(data) {
		return nil
	}

	// 【安全修复 2026-12-06】YAML 别名防护必须放在最前面。
	//
	// 这个函数是所有解析入口中**最先执行**的一个（parse.go 与 stream.go 都在
	// 其它分支之前先调它），但原先唯独它没有 hasYamlAlias 检查。
	// 同包另外六处（convert.go:715/817、parse.go:67、stream.go:82、yamlchunk.go:166）
	// 都做了这道防护，只漏了这里 —— 而最先执行的入口恰恰是防护最该覆盖的位置。
	//
	// 危害：goccy 的别名是**横向指数膨胀**，深度只加 1，因此 maxDecodeDepth=10000
	// 那条限制完全不奏效。实测一份 600 字节、定义 &a0..&a7 十叉膨胀链的订阅，
	// 经 ConvertSingBoxOutbounds 原样透传进节点字段后，
	// 在 utils.GenerateProxyKey 的 fmt.Sprint(v) 处展开成百万级对象，
	// 最终在 save 层递归拷贝时 fatal error: cannot allocate memory（进程级崩溃，
	// recover 拦不住）。攻击面是公网的免费订阅源，不需要任何凭据。
	if hasYamlAlias(data) {
		slog.Warn("订阅含 YAML 别名引用，跳过解析（防别名炸弹）",
			"size", len(data))
		return nil
	}

	// 1. 清洗注释行
	var cleanBuf bytes.Buffer
	cleanBuf.Grow(len(data)) // 清洗后体积不超过原文，一次预分配避免反复扩容
	scanner := bufio.NewScanner(bytes.NewReader(data))
	// 与同包另四处同口径：默认 64KB 上限会让超长行（整段 outbounds 挤一行、
	// 或超长 base64）导致 Scan 静默提前结束，后续内容全部丢失且零日志。
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		// scanner.Bytes() 在下次 Scan 前有效；Buffer.Write 会拷贝，无需转 string。
		line := scanner.Bytes()
		trimmed := bytes.TrimSpace(line)
		// 忽略以 # 开头的行 (元数据)
		if len(trimmed) > 0 && trimmed[0] == '#' {
			continue
		}
		cleanBuf.Write(line)
		cleanBuf.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		slog.Warn("解析 Sing-Box 订阅时读取失败", "error", err, "size", len(data))
		return nil
	}

	// 2. 解析 JSON/YAML
	var config map[string]any
	// 使用 yaml.Unmarshal 因为它兼容 JSON 且容错性更好
	if err := yaml.Unmarshal(cleanBuf.Bytes(), &config); err != nil {
		return nil
	}

	// 3. 提取 outbounds 并转换
	if outbounds, ok := config["outbounds"].([]any); ok {
		return ConvertSingBoxOutboundsWithCounter(outbounds, fc)
	}

	return nil
}

// strVal 把 map 里的值安全转成字符串，nil 返回空串。
//
// 不能用 fmt.Sprint(v)：它对 nil 返回 "<nil>"，而 "<nil>" 是**非空字符串**，
// 于是 lo.CoalesceOrEmpty(a, b) 永远取第一个参数，所有兜底分支全部失效。
// normalize.go 里专门有 `server == "<nil>"` 的拦截，反证这个值真的出现过——
// 但那是在终点丢弃节点，源头仍生成了无效值。这里从源头修正。
func strVal(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// ConvertSingBoxOutbounds 将 Sing-Box 的 outbounds 转换为 Clash 代理节点
func ConvertSingBoxOutbounds(outbounds []any) []map[string]any {
	return ConvertSingBoxOutboundsWithCounter(outbounds, nil)
}

// ConvertSingBoxOutboundsWithCounter 是 ConvertSingBoxOutbounds 的 per-call 计数版本：
// NormalizeNode 判无效的节点逐个计入 fc。
func ConvertSingBoxOutboundsWithCounter(outbounds []any, fc *FailCounter) []map[string]any {
	res := make([]map[string]any, 0, len(outbounds))
	ignoredTypes := map[string]struct{}{
		"selector": {}, "urltest": {}, "direct": {}, "block": {}, "dns": {},
	}

	for _, ob := range outbounds {
		m, ok := ob.(map[string]any)
		if !ok {
			continue
		}
		typ := strings.ToLower(fmt.Sprint(m["type"]))
		if _, skip := ignoredTypes[typ]; skip {
			continue
		}

		// 端口走严格解析：443.5 这类小数必须整节点丢弃并计失败，
		// 不能截断成 443 后当成合法端口写进客户端配置。
		port, portOK := utils.ParsePort(m["server_port"])
		if !portOK {
			addLineFail(fc, 1)
			continue
		}
		conv := map[string]any{
			"server": lo.CoalesceOrEmpty(strVal(m["server"]), strVal(m["server_address"])),
			"port":   port,
			"name":   strVal(m["tag"]),
		}

		switch typ {
		case "shadowsocks":
			conv["type"] = "ss"
			conv["cipher"] = m["method"]
			conv["password"] = m["password"]
		case "vmess":
			conv["type"] = "vmess"
			conv["uuid"] = m["uuid"]
			conv["alterId"] = m["alter_id"]
			conv["cipher"] = "auto"
		case "vless":
			conv["type"] = "vless"
			conv["uuid"] = m["uuid"]
			conv["flow"] = m["flow"]
		case "trojan":
			conv["type"] = "trojan"
			conv["password"] = m["password"]
		case "hysteria2", "hy2":
			conv["type"] = "hysteria2"
			conv["password"] = m["password"]
			if obfs, ok := m["obfs"].(map[string]any); ok {
				// sing-box 的 obfs 是 {type, password} 对象；mihomo 只在
				// obfs（类型名）非空时才启用混淆，只写 obfs-password 会被忽略，
				// 节点按无混淆连接必然握手失败。
				if typ, ok := obfs["type"].(string); ok && typ != "" {
					conv["obfs"] = typ
				}
				conv["obfs-password"] = obfs["password"]
			}
		case "tuic":
			conv["type"] = "tuic"
			conv["uuid"] = m["uuid"]
			conv["password"] = m["password"]
			conv["congestion-controller"] = m["congestion_controller"]

		case "snell":
			// Snell v4 支持 UDP，使用 obfs
			conv["type"] = "snell"
			conv["psk"] = m["password"]
			conv["version"] = m["version"]
			if obfsOpts, ok := m["obfs_opts"].(map[string]any); ok {
				conv["obfs-opts"] = map[string]any{
					"mode": obfsOpts["mode"],
					"host": obfsOpts["host"],
				}
			}

		case "ssh":
			conv["type"] = "ssh"
			conv["username"] = lo.CoalesceOrEmpty(strVal(m["user"]), "root")
			conv["password"] = m["password"]
			if pk, ok := m["private_key"].(string); ok && pk != "" {
				conv["private-key"] = pk
				conv["private-key-passphrase"] = m["private_key_passphrase"]
			}
			if hostKey, ok := m["host_key"].([]any); ok {
				keys := make([]string, 0, len(hostKey))
				for _, k := range hostKey {
					if s, ok := k.(string); ok {
						keys = append(keys, s)
					}
				}
				conv["host-key"] = keys
			}

		case "anytls":
			conv["type"] = "anytls"
			conv["password"] = m["password"]
			conv["idle-session-check-interval"] = m["idle_session_check_interval"]
			conv["idle-session-timeout"] = m["idle_session_timeout"]
			conv["min-idle-session"] = m["min_idle_session"]

		case "mieru":
			conv["type"] = "mieru"
			conv["username"] = m["username"]
			conv["password"] = m["password"]
			conv["transport"] = m["transport"] // "TCP" or "UDP"

		case "sudoku":
			// Sudoku: 较新协议，字段参考 Sing-Box outbound
			conv["type"] = "sudoku"
			conv["password"] = m["password"]

		case "masque":
			conv["type"] = "masque"
			// MASQUE 使用 HTTP/3，通常通过 URL 配置
			if u, ok := m["url"].(string); ok {
				conv["url"] = u
			}

		case "wireguard", "wg":
			conv["type"] = "wireguard"
			conv["private-key"] = m["private_key"]
			conv["public-key"] = m["peer_public_key"]
			conv["pre-shared-key"] = m["pre_shared_key"]
			conv["mtu"] = m["mtu"]
			if peers, ok := m["peers"].([]any); ok && len(peers) > 0 {
				if peer, ok := peers[0].(map[string]any); ok {
					conv["public-key"] = peer["public_key"]
					conv["pre-shared-key"] = peer["pre_shared_key"]
					if ep, ok := peer["server"].(string); ok {
						conv["server"] = ep
					}
				}
			}
			if addrs, ok := m["local_address"].([]any); ok {
				ips := make([]string, 0, len(addrs))
				for _, a := range addrs {
					if s, ok := a.(string); ok {
						ips = append(ips, s)
					}
				}
				conv["ip"] = strings.Join(ips, ",")
			}

		// ────────────────────────────────────────────────────────────────
		default:
			conv["type"] = typ
		}

		// 传输层处理（vmess/vless/trojan/anytls/ssh 等共用）
		if tr, ok := m["transport"].(map[string]any); ok {
			trType := strings.ToLower(fmt.Sprint(tr["type"]))
			switch trType {
			case "ws":
				conv["network"] = "ws"
				conv["ws-opts"] = map[string]any{"path": tr["path"], "headers": tr["headers"]}
			case "grpc":
				conv["network"] = "grpc"
				conv["grpc-opts"] = map[string]any{
					"grpc-service-name": lo.CoalesceOrEmpty(
						strVal(tr["service_name"]),
						strVal(tr["serviceName"]),
					),
				}
			case "http":
				conv["network"] = "http"
			case "httpupgrade":
				conv["network"] = "httpupgrade"
				conv["httpupgrade-opts"] = map[string]any{
					"path": tr["path"],
					"host": tr["host"],
				}
			}
		}

		// TLS 处理
		if tlsMap, ok := m["tls"].(map[string]any); ok {
			conv["tls"] = true
			// sni 与 servername 双写。
			//
			// mihomo 的字段 tag 按协议不同：vmess/vless 认 servername，
			// 而 trojan/hysteria2/tuic/anytls 只认 sni（已核对 mihomo v1.19.33
			// 的 adapter/outbound/trojan.go:52 与 hysteria2.go:53，均为
			// `proxy:"sni,omitempty"`）。此前这里对所有协议只写 servername，
			// 于是后四类节点的 SNI 被 structure 解码器静默丢弃，
			// serverName 回落成 server IP，证书绑域名时握手直接失败。
			// 双写不会有害：mihomo 对未知键是忽略而非报错。
			conv["servername"] = tlsMap["server_name"]
			conv["sni"] = tlsMap["server_name"]
			conv["skip-cert-verify"] = tlsMap["insecure"]
			if reality, ok := tlsMap["reality"].(map[string]any); ok && reality["enabled"] == true {
				conv["reality-opts"] = map[string]any{
					"public-key": reality["public_key"],
					"short-id":   extractShortID(reality["short_id"]),
				}
			}
		}

		if NormalizeNode(conv) {
			res = append(res, conv)
		} else {
			addLineFail(fc, 1)
		}
	}
	return res
}

// ConvertProtocolMap 处理非标准 JSON ({"vless": [...], "hysteria": [...]})
func ConvertProtocolMap(con map[string]any) []map[string]any {
	return convertProtocolMapC(con, nil)
}

// hasKnownProtocolKey 判断 map 是否含任一已知协议键：命中即说明这是
// 「协议名作 key」的非标准 JSON，映射分支已经消费了整份内容，
// 调用方不得再对同一份 JSON 走行级解析（同一行走两条路会把坏项计两次）。
func hasKnownProtocolKey(con map[string]any) bool {
	for key := range con {
		if _, ok := protocolSchemes[strings.ToLower(key)]; ok {
			return true
		}
	}
	return false
}

// ConvertProtocolMapWithCounter 是 ConvertProtocolMap 的 per-call 计数版本：
// JSON 源的链接转换失败只累加到 fc（调用方每次新建、只认胜出路那一份），
// 与 ParseSubscriptionDataStreamWithCounter / ParseSubscriptionDataWithCounter 同传口径。
// 旧签名转发 nil 保持兼容。
func ConvertProtocolMapWithCounter(con map[string]any, fc *FailCounter) []map[string]any {
	return convertProtocolMapC(con, fc)
}

func convertProtocolMapC(con map[string]any, fc *FailCounter) []map[string]any {
	var allLinks []string

	// 遍历 Map，查找已知协议
	for key, val := range con {
		prefix, isKnown := protocolSchemes[strings.ToLower(key)]
		if !isKnown {
			continue
		}

		// 优化：手动类型断言，避免反射带来的额外开销
		switch v := val.(type) {
		case []string:
			for _, item := range v {
				item = strings.TrimSpace(item)
				if item == "" {
					continue
				}
				if strings.Contains(item, "://") {
					allLinks = append(allLinks, FixupProxyLink(item))
				} else {
					host, port := SplitHostPortLoose(item)
					if host != "" && port != "" {
						allLinks = append(allLinks, prefix+host+":"+port)
					} else {
						addLineFail(fc, 1)
					}
				}
			}
		case []any:
			for _, s := range v {
				if str, ok := s.(string); ok {
					str = strings.TrimSpace(str)
					if str == "" {
						continue
					}
					if strings.Contains(str, "://") {
						allLinks = append(allLinks, FixupProxyLink(str))
					} else {
						host, port := SplitHostPortLoose(str)
						if host != "" && port != "" {
							allLinks = append(allLinks, prefix+host+":"+port)
						} else {
							addLineFail(fc, 1)
						}
					}
				} else {
					// 非字符串项无法构成链接，按单条坏项计入本次调用。
					addLineFail(fc, 1)
				}
			}
		}
	}

	if len(allLinks) == 0 {
		return nil
	}

	// 这里 subURL 传空即可，因为协议已经在 key 中确定并拼接好了
	nodes, _ := parseProxyLinksAndConvertC(allLinks, "", fc) // ← 忽略 batchDeduped
	return nodes
}

// ParseProxyLinksAndConvert 统一处理链接列表
// 能够同时处理 WireGuard, SSR (手动解析) 和 V2Ray/Clash 支持的标准协议 (调用 Mihomo)
// subURL 用于在猜测协议时提供上下文 (例如文件名包含 socks5)
//
// 返回值：(去重后的节点列表, 批次级别去重掉的节点数量)
func ParseProxyLinksAndConvert(links []string, subURL string) ([]map[string]any, int) {
	return parseProxyLinksAndConvertC(links, subURL, nil)
}

func parseProxyLinksAndConvertC(links []string, subURL string, fc *FailCounter) ([]map[string]any, int) {
	var finalNodes []map[string]any
	var batchLinks []string
	var directNodes []map[string]any // 用于存放免解析直接组装的节点
	var batchDeduped int

	// 获取文件名推测的协议（作为上下文参考）
	fileGuessedScheme := guessSchemeByURL(subURL)

	// if len(links) < 2 {
	// 	// 拼接所有行并进行 Base64 解码
	// 	joined := strings.Join(links, "")
	// 	decodedBytes := convert.DecodeBase64([]byte(joined))
	// 	decodedStr := string(decodedBytes)

	// 	// 按行拆分成 []string
	// 	links = strings.Split(strings.TrimSpace(decodedStr), "\n")
	// }

	slog.Debug("统一处理链接列表", "subURL", stripURLForLog(subURL), "猜测协议", fileGuessedScheme, "条数", len(links))

	// 逐链接的 Debug 日志即使级别未开启，也会为每个参数做一次接口装箱分配；
	// 几十万条链接时这是一笔可观的垃圾，提前判断一次。
	debugOn := slog.Default().Enabled(context.Background(), slog.LevelDebug)
	hasMieru := false // 是否存在 mieru:// 链接：只有它才需要 ConvertsV2RayExtra

	for _, link := range links {
		link = strings.TrimSpace(link)
		if link == "" {
			continue
		}

		// 1. 优先处理手动解析的协议 (WG, SSR)
		if strings.HasPrefix(link, "wireguard://") || strings.HasPrefix(link, "wg://") {
			if node := ParseWireGuardURI(link); node != nil {
				finalNodes = append(finalNodes, node)
			} else {
				addLineFail(fc, 1)
			}
			continue
		}

		if strings.HasPrefix(link, "ssr://") {
			if node := ParseSSRURI(link); node != nil {
				finalNodes = append(finalNodes, node)
			} else {
				addLineFail(fc, 1)
			}
			continue
		}

		// 2. 标准化链接或智能扩展 IP:Port
		if strings.Contains(link, "://") {
			if debugOn {
				slog.Debug("处理标准链接", "raw", stripURLForLog(subURL), "link类型", linkScheme(link))
			}
			if !hasMieru && len(link) >= 8 && strings.EqualFold(link[:8], "mieru://") {
				hasMieru = true
			}
			// 已有协议头，进行简单修复
			batchLinks = append(batchLinks, FixupProxyLink(link))
		} else {
			// 处理纯 IP:Port 或域名:Port
			host, port := SplitHostPortLoose(link)
			// slog.Debug("分离端口", "host", host, "port", port)

			// 简单的合法性校验，防止将普通文本误判为节点
			if host != "" && port != "" {
				if isDigit(port) {
					if pNum, err := strconv.Atoi(port); err == nil {
						prefix, isKnown := protocolSchemes[fileGuessedScheme]

						// 只有当文件名暗示了明确的、非通用的代理协议 (如 vmess, ss, hysteria) 时，才使用单一前缀。
						// 如果是 "" (未知)，则进入 Else 分支进行激进猜测。
						if isKnown {
							if debugOn {
								slog.Debug("通过文件名猜测到协议", "raw", stripURLForLog(subURL), "type", fileGuessedScheme)
							}
							batchLinks = append(batchLinks, prefix+host+":"+port)
						} else {
							if debugOn {
								slog.Debug("未发现协议，同时生成http(s)/socks5协议", "raw", stripURLForLog(subURL), "数量", len(links))
							}
							// 直接组装对象，绕过字符串 URI 拼装和 Mihomo 解析
							if fileGuessedScheme != "all" {
								baseName := fmt.Sprintf("Auto-%s:%s", host, port)

								// TODO: 使用配置文件控制
								// (无协议或 http/https)
								// 同时生成 3 种最常见的标准代理协议，交给后续连通性测试去筛选
								// HTTPS
								directNodes = append(directNodes, map[string]any{
									"type": "http", "server": host, "port": pNum, "tls": true, "name": baseName + "-HTTPS",
								})

								if len(links) < 100000 {
									// HTTP
									directNodes = append(directNodes, map[string]any{
										"type": "http", "server": host, "port": pNum, "tls": false, "name": baseName + "-HTTP",
									})
									// SOCKS5
									directNodes = append(directNodes, map[string]any{
										"type": "socks5", "server": host, "port": pNum, "name": baseName + "-SOCKS5",
									})
								}
							}
						}
					}
				}
			}
		}
	}

	// 初始化并发去重工具
	batchLinks = lo.Uniq(batchLinks)
	seen := make(map[string]struct{}, len(batchLinks)+len(directNodes))
	var mu sync.Mutex

	appendUnique := func(nodes []map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		for _, n := range nodes {
			k := utils.NodeKey(n)
			if _, dup := seen[k]; dup {
				batchDeduped++
				continue
			}
			seen[k] = struct{}{}
			finalNodes = append(finalNodes, n)
		}
	}

	// 处理之前跳过解析直接组装的 Node
	if len(directNodes) > 0 {
		var validDirect []map[string]any
		for _, n := range directNodes {
			if NormalizeNode(n) { // 经过一层标准洗礼以防万一
				validDirect = append(validDirect, n)
			}
		}
		appendUnique(validDirect)
	}

	// 3. 并发分块转换剩余链接
	if len(batchLinks) > 0 {
		const chunkSize = 10000
		var wg sync.WaitGroup

		for i := 0; i < len(batchLinks); i += chunkSize {
			end := min(i+chunkSize, len(batchLinks))
			chunk := batchLinks[i:end]

			wg.Add(1)
			go func(c []string) {
				defer wg.Done()
				data := []byte(strings.Join(c, "\n"))

				var chunkNodes []map[string]any
				// 标准转换
				stdFailed := false
				if nodes, err := convert.ConvertsV2Ray(data); err == nil && len(nodes) > 0 {
					slog.Debug("标准转换成功", "数量", len(nodes))
					chunkNodes = append(chunkNodes, toNormalizeNodesWithCounter(nodes, fc)...)
				} else if err != nil {
					stdFailed = true
				}
				// 扩展转换：目前只处理 mieru://，没有 mieru 链接时它只会白白把整块数据
				// 转成 string、按行切分一遍，然后返回「格式无效」
				extraSaved := 0
				if hasMieru {
					if nodes, err := ConvertsV2RayExtra(data); err == nil && len(nodes) > 0 {
						slog.Debug("扩展转换成功", "数量", len(nodes))
						extraSaved = len(nodes)
						chunkNodes = append(chunkNodes, toNormalizeNodesWithCounter(nodes, fc)...)
					}
				}
				// 坏行计数：整块 err 的口径是「标准转换一个节点都没解出」
				// （ConvertsV2Ray 逐行跳过坏链接，只有全失败才返回错误），
				// 因此标准产出恒为 0。此时按「非空行数 − Extra 产出数」计坏（下限 0）：
				// 被 Extra 救回的 mieru 行不是坏行，不能再按非空行数全算成坏；
				// 一块两条坏链仍计 2。整份数据调用点（stream/parse）以块级 1 次为上限，
				// 避免把 YAML/HTML 正文的每行都当坏节点。
				if stdFailed {
					nonEmpty := 0
					for _, line := range c {
						if strings.TrimSpace(line) != "" {
							nonEmpty++
						}
					}
					if bad := nonEmpty - extraSaved; bad > 0 {
						addLineFail(fc, bad)
					}
				}

				appendUnique(chunkNodes)
			}(chunk)
		}
		wg.Wait()
	}

	slog.Debug("解析数量", "finalNodes", len(finalNodes), "批次去重", batchDeduped)
	return finalNodes, batchDeduped
}

// ParseWireGuardURI 解析 wireguard:// 链接
func ParseWireGuardURI(link string) map[string]any {
	u, err := url.Parse(link)
	if err != nil {
		return nil
	}

	port, portOK := utils.ParsePort(u.Port())
	if !portOK {
		// 端口非法时整节点丢弃：调用方按 nil 计入失败。
		return nil
	}
	node := map[string]any{
		"type":        "wireguard",
		"name":        strings.TrimPrefix(u.Fragment, "#"),
		"server":      u.Hostname(),
		"port":        port,
		"private-key": u.User.Username(),
		"udp":         true,
	}

	q := u.Query()
	if pub := q.Get("publickey"); pub != "" {
		node["public-key"] = pub
	}
	if psk := q.Get("presharedkey"); psk != "" {
		node["pre-shared-key"] = psk
	}
	if mtu := q.Get("mtu"); mtu != "" {
		node["mtu"] = ToIntPort(mtu)
	}
	if addr := q.Get("address"); addr != "" {
		// Mihomo 依赖标准的 CIDR 格式
		if !strings.Contains(addr, "/") {
			addr += "/32" // 如果订阅没有提供掩码，主动补充默认掩码
		}
		node["ip"] = addr
	}

	if res := q.Get("reserved"); res != "" {
		var reserved []int
		for p := range strings.SplitSeq(res, ",") {
			// 处理可能的 URL 编码
			if i, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
				reserved = append(reserved, i)
			}
		}
		if len(reserved) > 0 {
			node["reserved"] = reserved
		}
	}
	return node
}

// ParseSSRURI 解析 ssr:// 链接 (Base64解码 + 参数提取)
func ParseSSRURI(link string) map[string]any {
	content := strings.TrimPrefix(link, "ssr://")
	// 清理末尾可能的备注标记
	if idx := strings.Index(content, "#"); idx > 0 {
		content = content[:idx]
	}

	decoded := string(TryDecodeBase64([]byte(strings.TrimSpace(content))))
	parts := strings.SplitN(decoded, "/?", 2)

	// 格式: host:port:protocol:method:obfs:password_base64
	fields := strings.Split(parts[0], ":")
	if len(fields) < 6 {
		return nil
	}

	n := len(fields)
	port, portOK := utils.ParsePort(fields[n-5])
	if !portOK {
		// 端口非法时整节点丢弃：调用方按 nil 计入失败。
		return nil
	}
	node := map[string]any{
		"type":     "ssr", // 兼容性处理
		"server":   strings.Join(fields[:n-5], ":"),
		"port":     port,
		"cipher":   fields[n-3],
		"password": string(TryDecodeBase64([]byte(fields[n-1]))),
		"protocol": fields[n-4],
		"obfs":     fields[n-2],
	}

	if len(parts) > 1 {
		for pair := range strings.SplitSeq(parts[1], "&") {
			kv := strings.SplitN(pair, "=", 2)
			if len(kv) == 2 {
				val := string(TryDecodeBase64([]byte(kv[1])))
				switch kv[0] {
				case "remarks":
					node["name"] = val
				case "obfsparam":
					node["obfs-param"] = val
				case "protoparam":
					node["protocol-param"] = val
				}
			}
		}
	}
	// 默认名称
	if node["name"] == nil || node["name"] == "" {
		node["name"] = "ssr-" + toString(node["server"])
	}
	return node
}

// ConvertGeneralJSONArray 处理通用对象数组 (主要是 Shadowsocks 导出的配置文件)
// 兼容标准 Clash 节点对象和旧式 Shadowsocks (SIP008) 导出格式
// 输入: [{"server": "...","server_port": 1234, ...}, {"type": "vmess", ...}]
func ConvertGeneralJSONArray(list []any) []map[string]any {
	return ConvertGeneralJSONArrayWithCounter(list, nil)
}

// ConvertGeneralJSONArrayWithCounter 是 ConvertGeneralJSONArray 的 per-call 计数版本：
// NormalizeNode 判无效的节点逐个计入 fc。
func ConvertGeneralJSONArrayWithCounter(list []any, fc *FailCounter) []map[string]any {
	var nodes []map[string]any
	// convertListToNodes(list) // 删除：返回值未接收，且后续逻辑需要手动映射字段

	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		// 1. 如果已经包含 "type" 字段，视为标准/已转换的节点，直接保留
		if _, hasType := m["type"]; hasType {
			// 复制一份 map 避免修改原始数据（可选）
			node := m
			// 如果有 remarks 且没有 name，进行映射
			if name, ok := m["remarks"].(string); ok && name != "" && node["name"] == nil {
				node["name"] = name
			}
			if NormalizeNode(node) {
				nodes = append(nodes, node)
			} else {
				addLineFail(fc, 1)
			}

			continue
		}

		// 2. 识别旧式 Shadowsocks 格式 (无 type, 有 server_port 和 method)
		// 格式特征: server_port, method, password
		if _, hasPort := m["server_port"]; hasPort {
			if _, hasMethod := m["method"]; hasMethod {
				// 这是一个 Shadowsocks 节点
				port, portOK := utils.ParsePort(m["server_port"])
				if !portOK {
					addLineFail(fc, 1)
					continue
				}
				node := map[string]any{
					"type":     "ss",
					"server":   m["server"],
					"port":     port,
					"cipher":   m["method"], // method -> cipher
					"password": m["password"],
				}

				// 处理插件 (Simple-obfs / V2ray-plugin)
				if plugin, ok := m["plugin"]; ok {
					node["plugin"] = plugin
				}
				if pluginOpts, ok := m["plugin_opts"]; ok {
					node["plugin-opts"] = pluginOpts
				}

				// 命名处理：remarks -> name
				if name, ok := m["remarks"].(string); ok && name != "" {
					node["name"] = name
				} else {
					node["name"] = fmt.Sprintf("ss-%v:%d", m["server"], port)
				}

				if NormalizeNode(node) {
					nodes = append(nodes, node)
				} else {
					addLineFail(fc, 1)
				}
			}
		}
	}
	return nodes
}

// linkScheme 只取链接的协议头供日志使用，不记正文与凭据。
func linkScheme(link string) string {
	if i := strings.Index(link, "://"); i > 0 {
		return link[:i]
	}
	return ""
}

func convertListToNodes(list []any) []map[string]any {
	slog.Debug("convertListToNodes", "nodes", len(list))
	res := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			res = append(res, m)
		}
	}
	slog.Debug("convertListToNodes", "res", len(res))
	return res
}

// FailCounter 是一次解析调用专属的行级失败计数器（per-call）。
//
// 此前只有进程级 LineFailCount，调用方靠 Load() 前后差值取增量；
// Probe 与检测拉取并行时，差值会把另一路的失败串算进来。
// 现在解析入口每次调用新建一个 FailCounter，内部计数点只往它上面加，
// 两路并发各算各的，不再串扰。ParseProxyLinksAndConvert 内部有并发分块，
// 计数点可能并行执行，故底层仍用 atomic，且只属于本次调用。
type FailCounter struct {
	n atomic.Int64
}

// NewFailCounter 新建一次调用专属的失败计数器。
func NewFailCounter() *FailCounter { return &FailCounter{} }

// Add 给计数器增加 n 次失败（n<=0 时忽略）。
func (c *FailCounter) Add(n int) {
	if c != nil && n > 0 {
		c.n.Add(int64(n))
	}
}

// Load 返回累计失败次数。
func (c *FailCounter) Load() int {
	if c == nil {
		return 0
	}
	return int(c.n.Load())
}

// LineFailCount 保留为进程级总量，仅供既有测试与观测读取；
// 生产计数以 FailCounter 为准，不再靠它的差值归属任何一路。
var LineFailCount atomic.Int64

// addLineFail 同时累加本次调用的计数器与进程级总量。
// fc 为 nil 时走旧的全局增量路径（无计数器的直调入口），总量仍保持可观察。
func addLineFail(fc *FailCounter, n int) {
	if fc != nil {
		fc.Add(n)
	}
	if n > 0 {
		LineFailCount.Add(int64(n))
	}
}

// parseFailSnapshot 返回指定计数器的当前值；fc 为 nil 时回退进程级总量。
func parseFailSnapshot(fc *FailCounter) int64 {
	if fc != nil {
		return fc.n.Load()
	}
	return LineFailCount.Load()
}

// salvageBlockItems 按顶层 "- " 列表项切分块内容，逐条拼回 proxies 块解析。
// 返回保住的节点数；整块解析失败时坏条目只丢自己，好条目保留。
func salvageBlockItems(block []byte, nodes *[]map[string]any) int {
	return salvageBlockItemsC(block, nodes, nil)
}

// salvageIdentityIndex 预生成「规范化身份 → 条目索引」映射，供 flow 败集与 salvage
// 败集对账。旧实现对每条坏行都遍历全部 salvage 条目并逐条规范化
// （O(坏行×条目×长度)）；这里切分只做一次、身份只规范化一次，坏行查表为 O(行长)。
//
// 与旧 flowBadSalvageIndex 的语义等价（属性测试对照保证）：
//   - 精确表登记整条（多行拼接）与单行身份；
//   - 前缀表登记身份的「边界前缀」（边界为 , } ] 且不在引号内），只用于回答
//     「坏行是否恰好是某个身份的边界前缀」；反方向（身份是坏行的边界前缀）
//     由坏行枚举自身边界前缀查精确表回答，不能拿前缀表回查（两条互不为前缀
//     的文本可能共享同一段前缀，会误判同条）。
//   - 旧实现按条目顺序返回首个命中，故查询取全部候选中的最小下标；
//     两张表都先到先得，与条目顺序一致。
//
// 用前缀树而不是 map[string]int：Go 对字符串键做全串哈希，长行上逐个前缀插入
// 仍是 O(L²)；前缀树每字节只走一步，建表与查询总代价都是 O(总字节)。
type salvageTrieNode struct {
	first  *salvageTrieNode // 首个子节点
	next   *salvageTrieNode // 同级下一个
	b      byte
	exact  int // 整条身份结束于此的条目下标；-1 表示无
	prefix int // 在此登记过边界前缀的最小条目下标；-1 表示无
}

// maxSalvageIndexBytes 是 salvage 身份索引的登记字节预算。
//
// 索引节点数不超过已登记身份的规范化字节总数，故预算同时是节点数上限：
// 无预算时 9MB 块实测约 576MB 堆（每节点约 40-48 字节），块可到订阅上限
// （默认 50MB）时可到 GB 级。超预算后停止登记，已登记部分保留；
// lookup 对未登记身份返回 -1，坏行会被保守地多计一次失败，而不是被吞掉。
const maxSalvageIndexBytes = fullParseMaxBytes

type salvageIdentityIndex struct {
	root       salvageTrieNode
	registered int  // 已登记身份的规范化字节数，供预算判断与测试断言
	maxBytes   int  // 登记预算
	stopped    bool // 预算耗尽后不再登记
}

func newSalvageIdentityIndex(items [][]string) *salvageIdentityIndex {
	return newSalvageIdentityIndexWithBudget(items, maxSalvageIndexBytes)
}

// newSalvageIdentityIndexWithBudget 以指定登记预算构建索引，预算便于测试与小内存部署。
func newSalvageIdentityIndexWithBudget(items [][]string, maxBytes int) *salvageIdentityIndex {
	x := &salvageIdentityIndex{maxBytes: maxBytes}
	x.root.exact, x.root.prefix = -1, -1
	for i, item := range items {
		joined := make([]string, 0, len(item))
		for _, ln := range item {
			if s := strings.TrimSpace(ln); s != "" {
				joined = append(joined, s)
			}
		}
		x.register(strings.Join(joined, " "), i)
		for _, ln := range item {
			x.register(ln, i)
		}
	}
	return x
}

// register 登记一条身份：整条文本登记到终端节点，每个引号外边界前缀登记到路径节点。
func (x *salvageIdentityIndex) register(raw string, i int) {
	if x.stopped {
		return
	}
	s := normalizeFlowIdentity(raw)
	if s == "" {
		return
	}
	// 预算按规范化字节数累计：每个字节最多建一个节点，故它同时约束节点数。
	// 超限即停止登记（已登记部分保留）；未登记身份查不到，坏行会被多计失败，
	// 方向是保守的，不会吞掉被丢弃的节点。
	if x.registered+len(s) > x.maxBytes {
		x.stopped = true
		return
	}
	x.registered += len(s)
	n := &x.root
	var q flowQuoteScan
	for k := 0; k < len(s); k++ {
		if q.boundaryAt(s, k) && n.prefix < 0 {
			n.prefix = i
		}
		n = n.child(s[k])
		q.step(s, k)
	}
	if n.exact < 0 {
		n.exact = i
	}
}

// child 返回字节 b 对应的子节点，不存在则创建。
func (n *salvageTrieNode) child(b byte) *salvageTrieNode {
	for c := n.first; c != nil; c = c.next {
		if c.b == b {
			return c
		}
	}
	c := &salvageTrieNode{b: b, exact: -1, prefix: -1}
	c.next = n.first
	n.first = c
	return c
}

// find 返回字节 b 对应的子节点，不存在返回 nil。
func (n *salvageTrieNode) find(b byte) *salvageTrieNode {
	for c := n.first; c != nil; c = c.next {
		if c.b == b {
			return c
		}
	}
	return nil
}

// lookup 返回坏行对应的 salvage 条目下标；-1 表示无法对应（flow 独有条目）。
// 候选 = 坏行整条、坏行的边界前缀（查精确表）、坏行本身作为某身份的边界前缀；
// 取最小下标以复现旧实现的「按条目顺序首个命中」。
func (x *salvageIdentityIndex) lookup(flowText string) int {
	t := normalizeFlowIdentity(flowText)
	if t == "" {
		return -1
	}
	best := -1
	consider := func(i int) {
		if i >= 0 && (best < 0 || i < best) {
			best = i
		}
	}
	n := &x.root
	var q flowQuoteScan
	for k := 0; k < len(t); k++ {
		if n != nil && q.boundaryAt(t, k) {
			consider(n.exact)
		}
		if n != nil {
			n = n.find(t[k])
		}
		q.step(t, k)
	}
	if n != nil {
		consider(n.exact)
		consider(n.prefix)
	}
	return best
}

// flowQuoteScan 前向维护 flow 文本的引号状态，用于判定边界字节是否在引号外。
// 与 byteInsideQuote 在边界字符位置上的结论一致（成对单引号按转义处理）；
// 一次扫描只前进不回头，register/lookup 因此是线性的。
type flowQuoteScan struct {
	inSingle, inDouble, esc, skipNext bool
}

// boundaryAt 报告 s[k] 是否是引号外的 flow 分隔符。
func (q *flowQuoteScan) boundaryAt(s string, k int) bool {
	if k == 0 || q.inSingle || q.inDouble {
		return false
	}
	switch s[k] {
	case ',', '}', ']':
		return true
	}
	return false
}

// step 消费 s[k]，推进引号状态。
func (q *flowQuoteScan) step(s string, k int) {
	c := s[k]
	if q.esc {
		q.esc = false
		return
	}
	if q.inDouble {
		if c == '\\' {
			q.esc = true
		} else if c == '"' {
			q.inDouble = false
		}
		return
	}
	if q.inSingle {
		if q.skipNext {
			q.skipNext = false
			return
		}
		if c == '\'' {
			if k+1 < len(s) && s[k+1] == '\'' {
				q.skipNext = true
			} else {
				q.inSingle = false
			}
		}
		return
	}
	switch c {
	case '"':
		q.inDouble = true
	case '\'':
		q.inSingle = true
	}
}

// normalizeFlowIdentity 规范化 flow 条目文本用于身份比较：折叠引号外的连续空白为
// 单个空格，保留引号内原文（引号内的逗号/花括号/空格不参与边界判定）。
func normalizeFlowIdentity(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	inSingle, inDouble, esc := false, false, false
	pendingSpace := false
	writeByte := func(c byte) {
		if pendingSpace && b.Len() > 0 {
			b.WriteByte(' ')
		}
		pendingSpace = false
		b.WriteByte(c)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if esc {
			b.WriteByte(c)
			esc = false
			continue
		}
		if inDouble {
			b.WriteByte(c)
			if c == '\\' {
				esc = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			b.WriteByte(c)
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					b.WriteByte(s[i+1])
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		switch c {
		case ' ', '\t', '\r', '\n':
			pendingSpace = true
		case '"':
			writeByte(c)
			inDouble = true
		case '\'':
			writeByte(c)
			inSingle = true
		default:
			writeByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// byteInsideQuote 判断 s 的 pos 位置是否位于单/双引号内部（忽略转义）。
func byteInsideQuote(s string, pos int) bool {
	inSingle, inDouble, esc := false, false, false
	for i := 0; i < pos && i < len(s); i++ {
		c := s[i]
		if esc {
			esc = false
			continue
		}
		if inDouble {
			if c == '\\' {
				esc = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < pos && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		}
	}
	return inSingle || inDouble
}

// sameFlowItemByPrefix 判断两行文本是否以「前缀 + 分隔边界」关系构成同一 flow 条目。
// 边界定义：较短行是较长行的前缀且紧跟字符为 ','、'}'、']' 或文本结束（整行相等由调用方先判）。
// 仅前缀后紧跟 '/'、':'、字母数字等普通字符，或边界字符落在引号内部时不算同条。
func sameFlowItemByPrefix(a, b string) bool {
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	if short == "" || len(short) >= len(long) {
		return false
	}
	if !strings.HasPrefix(long, short) {
		return false
	}
	if byteInsideQuote(long, len(short)) {
		return false
	}
	switch long[len(short)] {
	case ',', '}', ']':
		return true
	}
	return false
}

// splitSalvageItems 是 salvageBlockItemsC 前半段切分（供计数合并取条目身份复用，同一切分、同一身份）。
// 按顶层形态切分：条目行若位于「以冒号结尾的映射键」之下（如 headers: 下的 - Host:），
// 或处于已识别的嵌套列表缩进，则并入当前条目；其余条目行（含单行完整 flow）成新条。
func splitSalvageItems(block []byte) [][]string {
	text := string(block)
	lines := strings.Split(text, "\n")
	var items [][]string
	var cur []string
	var curFlow flowScanState // 当前条目内未闭合 flow 的引号/深度状态
	inItems := false
	baseIndent := -1
	nestedIndents := map[int]bool{}
	prevTrim := ""
	prevIndent := -1
	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "proxies:") {
			inItems = true
			continue
		}
		if !inItems {
			continue
		}
		if trim == "" || strings.HasPrefix(trim, "#") {
			if cur != nil {
				cur = append(cur, ln)
				curFlow.scanBlockLine([]byte(ln))
			}
			continue
		}
		indent := lineIndent(ln)
		isItem := isTopLevelItemLine(trim)
		// 冒号键之后的更深（或同级 YAML 风格）列表项是嵌套值，不是新的顶层节点。
		underKey := isMappingKeyLine(prevTrim) && indent >= prevIndent
		if underKey && isItem {
			nestedIndents[indent] = true
		}
		nested := nestedIndents[indent] || underKey
		// 未闭合 flow 内的行一律并入当前条目：引号标量里的续行可能形如
		// 「- key: ...」，按 isItem 切开会把一条拆成多条，败集索引随之错位。
		flowOpen := curFlow.depth > 0
		if isItem && !nested && !flowOpen {
			// 单行完整 flow（花括号已闭合）即使缩进异常也单独成条；
			// 其余顶层形态（带键行/- 等）同样成条，嵌套项已在上面排除。
			if cur != nil {
				items = append(items, cur)
			}
			cur = []string{ln}
			curFlow = flowScanState{}
			curFlow.scanBlockLine([]byte(ln))
			if baseIndent < 0 || indent < baseIndent {
				baseIndent = indent
			}
		} else if cur != nil {
			cur = append(cur, ln)
			curFlow.scanBlockLine([]byte(ln))
		} else if isItem {
			cur = []string{ln}
			curFlow = flowScanState{}
			curFlow.scanBlockLine([]byte(ln))
			if baseIndent < 0 || indent < baseIndent {
				baseIndent = indent
			}
		}
		prevTrim = trim
		prevIndent = indent
	}
	if cur != nil {
		items = append(items, cur)
	}
	return items
}

// lineIndent 返回行首缩进字符（空格/Tab）数。
func lineIndent(s string) int {
	n := 0
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	return n
}

// isMappingKeyLine 判断一行是否为以冒号结尾的 YAML 映射键行（如 headers:）。
func isMappingKeyLine(trim string) bool {
	if trim == "" || strings.HasPrefix(trim, "#") {
		return false
	}
	if strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "-\t") {
		trim = strings.TrimSpace(trim[1:])
	}
	return strings.HasSuffix(trim, ":")
}

// isTopLevelItemLine 判断一行是否为顶层节点条目行（-salvage 切分用，简易规则边界见 salvageBlockItemsC 注释）。
// 顶层条目形态：剥行首「-」后内容以键名同行（name:/type:/server: 等）或 flow「{」起（- {…}）；
// 嵌套列表条目（如 ws-opts 头列表的「- Host: x」）同以键名同行起，单看本行无法区分，
// 还要结合缩进集合判定（见下）。
func isTopLevelItemLine(trim string) bool {
	if trim == "-" {
		return true
	}
	if !strings.HasPrefix(trim, "- ") && !strings.HasPrefix(trim, "-\t") {
		return false
	}
	rest := strings.TrimSpace(trim[1:])
	if rest == "" {
		return true
	}
	if strings.HasPrefix(rest, "{") {
		return true
	}
	// 键名同行形态：key: 形式（key 只含字母数字下划线与连字符，冒号后接空白或行尾）。
	i := strings.Index(rest, ":")
	if i > 0 {
		key := rest[:i]
		okKey := true
		for _, c := range key {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				okKey = false
				break
			}
		}
		if okKey && (i+1 >= len(rest) || rest[i+1] == ' ' || rest[i+1] == '\t') {
			return true
		}
	}
	return false
}

func salvageBlockItemsC(block []byte, nodes *[]map[string]any, fc *FailCounter) int {
	_, saved := salvageBlockItemsWithFails(block, nodes, fc)
	return saved
}

// salvageBlockItemsWithFails 在 salvageBlockItemsC 基础上返回每条目坏节点数（索引→坏数）：
// 切分条目按顺序编号，解析失败或 NormalizeNode 失败累计到该条目名下并与 fc 同源累加，
// 供调用方取「salvage 败集 ∪ flow 败集」并集作最终 failed（同一条目两种尝试只计一次）。
func salvageBlockItemsWithFails(block []byte, nodes *[]map[string]any, fc *FailCounter) (map[int]int, int) {
	failedItems, saved, _ := salvageBlockItemsWithItems(block, nodes, fc)
	return failedItems, saved
}

// salvageBlockItemsWithItems 同 salvageBlockItemsWithFails，并返回切分后的条目，
// 供调用方复用同一次切分做败集对账（不再第二次 splitSalvageItems）。
func salvageBlockItemsWithItems(block []byte, nodes *[]map[string]any, fc *FailCounter) (map[int]int, int, [][]string) {
	failedItems := map[int]int{}
	items := splitSalvageItems(block)
	if len(items) == 0 {
		return failedItems, 0, items
	}
	saved := 0
	for idx, item := range items {
		chunk := "proxies:\n" + strings.Join(item, "\n") + "\n"
		// 单条目同样受整块解析上限约束：salvage 是整块失败后的兜底，
		// 若某条目自身就有几十 MB，逐条 Unmarshal 的放大倍数与整块相同。
		if len(chunk) > fullParseMaxBytes {
			failedItems[idx]++
			addLineFail(fc, 1)
			slog.Warn("proxies 逐项重试条目超过解析上限，跳过该条目",
				"bytes", len(chunk), "limit", fullParseMaxBytes)
			continue
		}
		var c struct {
			Proxies []map[string]any `yaml:"proxies"`
		}
		if err := yaml.Unmarshal([]byte(chunk), &c); err != nil {
			failedItems[idx]++
			addLineFail(fc, 1)
			slog.Warn("proxies 逐项重试条目解析失败，跳过该条目", "errType", fmt.Sprintf("%T", err))
			continue
		}
		for _, p := range c.Proxies {
			if NormalizeNode(p) {
				*nodes = append(*nodes, p)
				saved++
			} else {
				failedItems[idx]++
				addLineFail(fc, 1)
			}
		}
	}
	// flow 形态单条若未被块式切分命中，由调用方走 ParseYamlFlowList 补救。
	return failedItems, saved, items
}

// ExtractAndParseProxies 提取分散的 proxies: 块并解析
func ExtractAndParseProxies(data []byte) []map[string]any {
	return extractAndParseProxiesC(data, nil)
}

func extractAndParseProxiesC(data []byte, fc *FailCounter) []map[string]any {
	// 【安全修复 2026-11-30】含 YAML 别名（*）的数据一律跳过本入口。
	//
	// 这里原先是别名防护的唯一缺口：stream.go / parse.go / yamlchunk.go 的整体解析
	// 路径都有 hasYamlAlias 检测，但行级解析器没有。别名在 goccy Unmarshal 里是共享
	// 引用（同一指针，内存不涨），但落盘时 save 的 yaml.Marshal 无法共享、必须逐份写出，
	// 于是展开后的全部内容要同时存在于输出缓冲区。实测 915 字节的别名词典
	// 在 Marshal 阶段可分配到 11 GB，足以打挂容器。
	if hasYamlAlias(data) {
		return nil
	}
	// 没有 proxies: 就不可能有块，省掉整份数据的逐行扫描
	if !bytes.Contains(data, []byte("proxies:")) {
		return nil
	}
	var nodes []map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(data))
	// 【修复 2026-12-01】必须设行缓冲上限并检查 Err()。
	//
	// bufio.Scanner 的默认单行上限是 64KB（bufio.MaxScanTokenSize）。
	// base64 编码的长节点行、或把整段 proxies 挤在一行的订阅很容易超过它：
	// 一旦超限，`scanner.Scan()` 直接返回 false 结束循环，
	// **后续所有 proxies: 块静默消失**，且因为从不检查 `scanner.Err()`，
	// 日志里一个字都没有 —— 用户只会看到「节点变少了」却查不到原因。
	//
	// 同文件的 ParseYamlFlowList(:1103) 与另两处（:811/:917）都设了
	// 2~4MB 的 Buffer 并检查 Err，只有这里漏了。现在对齐。
	//
	// 上限取 4MB：与 ParseYamlFlowList 一致，远高于任何真实订阅的单行长度，
	// 同时不至于让畸形输入把内存撑爆（整份数据本身还有上层的 50MB 限制）。
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var buffer bytes.Buffer
	inBlock := false

	// 解析缓冲区的辅助函数
	parseBuf := func() {
		if buffer.Len() == 0 {
			return
		}
		block := buffer.Bytes()
		var c struct {
			Proxies []map[string]any `yaml:"proxies"`
		}
		// 块级体积闸：proxies: 块由逐行累积而来，本身没有字节上限
		// （单行受 4MB 行缓冲约束，但块可以累积到整份订阅的大小）。
		// 整块 Unmarshal 的 goccy 峰值约为原文的 100~150 倍（见 fullParseMaxBytes），
		// 超限时不建 AST，与整块解析失败同路：交给下面的逐项 salvage / flow 兜底。
		var parseErr error
		if len(block) > fullParseMaxBytes {
			parseErr = fmt.Errorf("proxies 块 %d 字节超过整块解析上限 %d", len(block), fullParseMaxBytes)
			slog.Warn("proxies 块超过整块解析上限，改为逐项解析",
				"bytes", len(block), "limit", fullParseMaxBytes)
		} else {
			parseErr = yaml.Unmarshal(block, &c)
		}
		if parseErr == nil {
			for _, p := range c.Proxies {
				if NormalizeNode(p) {
					nodes = append(nodes, p)
				} else {
					addLineFail(fc, 1)
				}
			}
		} else {
			// 整块失败不丢好节点：逐项重试。先按顶层列表项切分逐条解析（块式条目），
			// 保不住再复用 ParseYamlFlowList 逐行隔离坏行。
			// 失败只记类型与计数，绝不回显原文（可能含节点凭据）。
			slog.Warn("proxies 块整块解析失败，逐项重试保好节点", "errType", fmt.Sprintf("%T", parseErr))
			// salvage 与 flow 是对同一批条目的两种解析尝试，最终 failed 只按「被丢弃坏节点数」计一次：
			// salvage 已逐条按坏节点数计入 fc（salvageFails 存每条目坏数）后，flow 只补 salvage
			// 未覆盖的坏条目。flow 产出的节点按 GenerateProxyKey 去重采纳；flow 失败按规范化后的
			// 条目文本映射回 salvage 索引，命中即不重复计（同一条目哪怕 salvage 解出多个坏节点也已计入）。
			beforeSalvage := parseFailSnapshot(fc)
			savedBefore := len(nodes)
			salvageFails, salvageSaved, salvageItems := salvageBlockItemsWithItems(block, &nodes, fc)
			_ = salvageSaved
			salvageDropped := len(salvageFails) > 0
			if salvageDropped {
				flowFC := NewFailCounter()
				flowNodes, flowBadLines := parseYamlFlowListWithBad(block, flowFC)
				seenFlow := make(map[string]struct{}, len(nodes))
				for _, n := range nodes {
					seenFlow[utils.GenerateProxyKey(n)] = struct{}{}
				}
				for _, p := range flowNodes {
					if !NormalizeNode(p) {
						continue
					}
					k := utils.GenerateProxyKey(p)
					if _, dup := seenFlow[k]; dup {
						continue
					}
					seenFlow[k] = struct{}{}
					nodes = append(nodes, p)
				}
				// 败集并集：salvage 败集（索引序，大小 = salvage 已计失败条目数，已写入 fc）
				// 与 flow 独有败集（salvage 未尝试的 flow 形态坏条目逻辑行数）合并。
				// fc 当前已含 salvage 失败数；只把并集中 flow 独有部分补进 fc，恒等于
				// 「被丢弃条目数」——同一条目两种尝试只计一次，不再做启发式减法。
				identityIndex := newSalvageIdentityIndex(salvageItems)
				flowOnlyFails := 0
				flowSeenBad := map[string]bool{}
				for _, badLine := range flowBadLines {
					if identityIndex.lookup(badLine) >= 0 {
						continue // 已被 salvage 尝试/计数（同一条目两种尝试只计一次）
					}
					key := normalizeFlowIdentity(badLine)
					if key == "" || flowSeenBad[key] {
						continue
					}
					flowSeenBad[key] = true
					flowOnlyFails++
				}
				if flowOnlyFails > 0 {
					addLineFail(fc, flowOnlyFails)
				}
				_ = beforeSalvage
			} else if len(nodes) == savedBefore {
				before := parseFailSnapshot(fc)
				salvaged := parseYamlFlowListC(block, fc)
				for _, p := range salvaged {
					if NormalizeNode(p) {
						nodes = append(nodes, p)
					} else {
						addLineFail(fc, 1)
					}
				}
				if parseFailSnapshot(fc) == before {
					// flow 也未记失败（如纯块式坏块）时补 1 次整块失败计数。
					addLineFail(fc, 1)
				}
			}
		}
		buffer.Reset()
	}

	for scanner.Scan() {
		line := scanner.Text()
		trim := strings.TrimSpace(line)

		// 块开始
		if strings.HasPrefix(line, "proxies:") {
			if inBlock {
				parseBuf()
			}
			inBlock = true
			buffer.WriteString(line)
			buffer.WriteString("\n")
			continue
		}

		if inBlock {
			// 保持块内容收集：空行、注释、或有缩进的行
			switch {
			case trim == "", strings.HasPrefix(trim, "#"):
				buffer.WriteString(line)
				buffer.WriteString("\n")
			case strings.HasPrefix(line, " "), strings.HasPrefix(line, "\t"):
				buffer.WriteString(line)
				buffer.WriteString("\n")
			default:
				// 缩进结束，块结束
				inBlock = false
				parseBuf()
			}

		}
	}
	// 处理文件末尾的块
	if inBlock {
		parseBuf()
	}

	// 【修复 2026-12-01】扫描中途出错必须留痕，不能静默丢节点。
	// 最常见的是单行超过 Buffer 上限（已提到 4MB，但仍可能被更极端的数据触发），
	// 也可能是底层 Reader 读错误。没有这条日志时，用户只能看到「节点变少了」。
	if err := scanner.Err(); err != nil {
		addLineFail(fc, 1)
		slog.Warn("解析 proxies 块时扫描中断，其后内容可能丢失", "err", err, "已解析节点", len(nodes))
	}
	return nodes
}

// ParseYamlFlowList 逐行解析 YAML 流式列表 (容错模式)
// 专门处理格式错误或缩进错误的 Clash 格式列表，例如：
// - {name: ...}
//
// 为控制内存，每 flowChunkLines 行为一块解析（见 clashChunkItems 的说明）；
// 某一块解析失败时逐行重试，只丢弃损坏的行，而不是让整份订阅的节点全部作废。
func ParseYamlFlowList(data []byte) []map[string]any {
	return parseYamlFlowListC(data, nil)
}

// flowBraceDepth 数 flow 文本的「{」减「}」：大于 0 表示条目未闭合（多行 flow 的首行）。
// 引号内的花括号不计入深度（节点名含 {}/, 等字符时不会被误判为结构边界）。
func flowBraceDepth(b []byte) int {
	depth, _ := flowDepthAndClose(b)
	return depth
}

// flowScanState 是 flow 扫描的可续状态：多行 flow 续拼时引号/转义状态必须跨行延续，
// 否则下一行开头的引号会被当成「新开的引号」，引号内的花括号又会被误算成结构边界。
type flowScanState struct {
	depth    int
	inSingle bool
	inDouble bool
	esc      bool
	sawClose bool
	// inComment 跨片段保留「注释已开始且尚未遇到换行」的状态：
	// 多行 flow 续拼的片段之间没有换行，注释一旦开始就不会结束，
	// 与整段重扫的结果完全一致。
	inComment bool
}

// quoteBoundary 判断位置 i 是否处于词元边界：引号只能在这里开启。
// 判据与 yamlchunk.go 的 hasYamlAlias 边界一致（行首或前一字节为空白/结构分隔符），
// 使 `John's`、`it's` 这类撇号被当作普通字符而不是引号起点。
func quoteBoundary(b []byte, i int) bool {
	if i <= 0 {
		return true
	}
	switch b[i-1] {
	case ' ', '\t', '\n', '\r', '[', '{', ',', ':', '-':
		return true
	}
	return false
}

// scan 扫描一段文本并推进状态（引号内的花括号不计入深度）。
//
// 引号只在词元边界开启：`John's` 的撇号前是字母，若当成单引号起点，
// 整行会永远停在「引号内」，后续条目的花括号全被忽略、条目被并吞。
// 引号外、空白之后的 `#` 起注释，注释到行尾（或本段缓冲末尾），其中的
// 花括号/引号不参与结构扫描。
func (s *flowScanState) scan(b []byte) {
	inComment := s.inComment
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inComment {
			if c == '\n' {
				inComment = false
			}
			continue
		}
		if s.esc {
			s.esc = false
			continue
		}
		if s.inDouble {
			if c == '\\' {
				s.esc = true
			} else if c == '"' {
				s.inDouble = false
			}
			continue
		}
		if s.inSingle {
			if c == '\'' {
				if i+1 < len(b) && b[i+1] == '\'' {
					i++
					continue
				}
				s.inSingle = false
			}
			continue
		}
		switch c {
		case '#':
			// 与 YAML 注释口径一致：行首或前一字节为空白才算注释起始，
			// 标量内部的 #（如 URL 片段）仍是普通字符。
			if i == 0 || b[i-1] == ' ' || b[i-1] == '\t' || b[i-1] == '\n' || b[i-1] == '\r' {
				inComment = true
			}
		case '"':
			if quoteBoundary(b, i) {
				s.inDouble = true
			}
		case '\'':
			if quoteBoundary(b, i) {
				s.inSingle = true
			}
		case '{':
			s.depth++
		case '}':
			s.depth--
			s.sawClose = true
		}
	}
	s.inComment = inComment
}

// scanBlockLine 续扫一行块式文本：只有当前 flow 尚未闭合（depth>0）时才延续引号状态。
// 块式行之间引号不跨行：节点名里的撇号（John's）不是 YAML 引号，
// 若把它带到后续行，整段 proxies 会被永久并成一条。
func (s *flowScanState) scanBlockLine(b []byte) {
	if s.depth <= 0 {
		s.depth = 0
		s.inSingle, s.inDouble, s.esc, s.sawClose = false, false, false, false
	}
	// 块式行彼此独立：注释到行尾即结束，不跨行延续。
	s.inComment = false
	s.scan(b)
}

// flowDepthAndClose 引号感知地扫描 flow 文本，返回花括号深度与是否在引号外见过闭合「}」。
func flowDepthAndClose(b []byte) (int, bool) {
	var st flowScanState
	st.scan(b)
	return st.depth, st.sawClose
}

// isFlowItemStart 判断一行是否是新的 flow 条目行（"- {" 起头）。
func isFlowItemStart(line []byte) bool {
	t := bytes.TrimSpace(line)
	if bytes.HasPrefix(t, []byte("-")) {
		t = bytes.TrimSpace(t[1:])
	}
	return bytes.HasPrefix(t, []byte("{"))
}

// parseYamlFlowListWithBad 是 parseYamlFlowListC 的败集版本：额外返回 flow 实际尝试失败的逻辑条目文本清单。
// 调用方用它与 salvage 败集取并集（同一条目两种尝试只计一次），fc 子计数器只作该子路失败数的可观值。
func parseYamlFlowListWithBad(data []byte, fc *FailCounter) ([]map[string]any, []string) {
	nodes, bad := parseYamlFlowListImpl(data, fc)
	return nodes, bad
}

func parseYamlFlowListC(data []byte, fc *FailCounter) []map[string]any {
	nodes, _ := parseYamlFlowListImpl(data, fc)
	return nodes
}

func parseYamlFlowListImpl(data []byte, fc *FailCounter) ([]map[string]any, []string) {
	var badLines []string // flow 实际尝试失败的逻辑条目文本（败集并集用，只记文本不回显给上层）
	// 【安全修复 2026-11-30】含 YAML 别名（*）的数据一律跳过本入口。
	// 原因与 ExtractAndParseProxies 同一处（见其上方的详细说明）：
	// 别名在 Unmarshal 阶段是共享引用不占内存，但会被原样带进节点 map，
	// 最终在 save 的 yaml.Marshal 阶段逐份展开写出，1 KB 输入可占 11 GB。
	if hasYamlAlias(data) {
		return nil, badLines
	}
	// 每个节点行都要同时含 "{" 和 "}"，整份数据里没有就不用扫描了
	if bytes.IndexByte(data, '{') < 0 {
		return nil, badLines
	}

	const flowChunkLines = clashChunkItems

	var nodes []map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(data))

	// 这里的 buffer 用于 scanner，防止单行过长导致 panic
	// 默认 64k 对于 flow yaml 通常足够，如果遇到超长行可能会需要调整，但一般代理配置不会单行超 64k
	scanner.Buffer(make([]byte, 64*1024), 2048*1024)

	var (
		batchYaml bytes.Buffer // 当前块收集到的有效 flow 节点行
		offs      []int        // 每一行在 batchYaml 中的起始偏移，用于坏块逐行重试
	)

	// badTextOf 按偏移取 batchYaml 中对应逻辑条目的文本（败集映射 salvage 索引用）。
	badTextOf := func(b []byte, s, e int) string {
		if s < 0 || e > len(b) || s >= e {
			return ""
		}
		return string(b[s:e])
	}
	collect := func(list []map[string]any) {
		for _, m := range list {
			// 利用我们刚才修改的 bool 返回值直接拦截
			if NormalizeNode(m) {
				nodes = append(nodes, m)
			} else {
				addLineFail(fc, 1)
			}
		}
	}

	flush := func() {
		if len(offs) == 0 {
			return
		}
		b := batchYaml.Bytes()
		var tmp []map[string]any
		if err := yaml.Unmarshal(b, &tmp); err == nil {
			collect(tmp)
		} else {
			// 块内有坏行：逐行重试，隔离坏行
			for i, s := range offs {
				e := len(b)
				if i+1 < len(offs) {
					e = offs[i+1]
				}
				var one []map[string]any
				if err := yaml.Unmarshal(b[s:e], &one); err == nil {
					collect(one)
				} else {
					if t := badTextOf(b, s, e); t != "" {
						badLines = append(badLines, t)
					}
					addLineFail(fc, 1)
				}
			}
		}
		batchYaml.Reset()
		offs = offs[:0]
	}

	// pending 收集多行 flow 的未闭合条目：首行有「{」无「}」时逐行续拼，直到出现闭合「}」。
	// 旧逻辑要求单行同时含 {}，两行 flow 项在首行被 continue、次行也不是条目行，
	// 整条静默丢失且不计数。现在未闭合就续行；拼到新条目行或文件尾仍未闭合则计数+Warn。
	var pending []byte
	var pendingState flowScanState // pending 的引号/转义/深度/注释状态，续拼时只扫新片段
	emitFlow := func(clean []byte) {
		// 多行 pending 首行仍带行首「- 」，统一剥掉后再拼「- {…}」，避免「- - {…}」。
		if bytes.HasPrefix(clean, []byte("-")) {
			clean = bytes.TrimSpace(clean[1:])
		}
		// 500 行批同样受字节预算约束：单行上限 2MB 时，500 行最坏可达 1GB。
		if batchYaml.Len() > 0 && batchYaml.Len()+len(clean)+2 > clashChunkBytes {
			flush()
		}
		offs = append(offs, batchYaml.Len())
		batchYaml.WriteString("- ")
		batchYaml.Write(clean)
		batchYaml.WriteString("\n")
		if len(offs) >= flowChunkLines {
			flush()
		}
	}
	flushPendingFail := func() {
		if len(pending) > 0 {
			badLines = append(badLines, string(pending))
			addLineFail(fc, 1)
			slog.Warn("多行 flow 条目未闭合，跳过该条目", "errType", "flow-unclosed")
			pending = nil
		}
	}

	for scanner.Scan() {
		// scanner.Bytes() 的底层切片在下次 Scan 前一直有效；rawLine 只在本轮内用于
		// isFlowItemStart 判断，pending 续拼也是 append 拷贝，因此不需要再 Clone 一份。
		rawLine := scanner.Bytes()
		lineBytes := bytes.TrimSpace(scanner.Bytes())

		// 多行 flow 续拼中：先判是否是新的条目行；是则上一条未闭合先计数再处理新行，
		// 否则把本行拼进 pending，闭合（花括号深度回 0 且出现「}」）时整体 emit。
		if len(pending) > 0 {
			if isFlowItemStart(rawLine) {
				flushPendingFail()
			} else {
				pending = append(pending, ' ')
				pending = append(pending, lineBytes...)
				// 只扫新追加的片段（空格 + 本行）：引号/转义/深度/注释状态跨行延续，
				// 与整段重扫等价。旧实现每行都重扫整个 pending，O(L²)。
				// 空格必须先扫：上一片段以转义符结尾时，它会被当作被转义字符消费掉。
				pendingState.scan([]byte{' '})
				pendingState.scan(lineBytes)
				if len(pending) > flowPendingMaxBytes {
					// 上限保护：超限即丢弃并计失败，避免无界内存与无界扫描。
					badLines = append(badLines, string(pending))
					addLineFail(fc, 1)
					slog.Warn("多行 flow 条目超过字节上限，丢弃该条目",
						"errType", "flow-pending-too-large", "limit", flowPendingMaxBytes)
					pending = nil
					pendingState = flowScanState{}
					continue
				}
				if pendingState.depth <= 0 && pendingState.sawClose {
					emitFlow(pending)
					pending = nil
					pendingState = flowScanState{}
				}
				continue
			}
		}

		// 1. 结构特征检查：必须包含 key-value 分隔符 ":" 以及 flow 格式的特征 "{", "}"
		if len(lineBytes) == 0 || !bytes.Contains(lineBytes, []byte(":")) {
			continue
		}

		// 无「{」的行不是 flow 条目行；flow 未闭合（引号感知）进入多行续拼（见上方 pending）。
		// 闭合判定不能用 bytes.Contains("}")：`- {name: "a}b",` 的 } 在引号内，
		// 会被误当成已闭合而提前 emit（解析必败），续行又因不是条目行被丢弃。
		if !bytes.Contains(lineBytes, []byte("{")) {
			continue
		}
		var lineState flowScanState
		lineState.scan(lineBytes)
		if lineState.depth > 0 || !lineState.sawClose {
			if isFlowItemStart(rawLine) {
				pending = append([]byte(nil), lineBytes...)
				pendingState = lineState
				continue
			}
			continue
		}

		// 2. 核心字段预检 (The CPU Saver)
		// 绝大多数有效代理节点都必须包含 "server" (ss/trojan/shadowsocks) 或 "uuid" (vmess/vless)
		// 这一步能过滤掉绝大多数无效行（如注释、metadata、纯配置项），极大降低 yaml.Unmarshal 的调用频率
		if !bytes.Contains(lineBytes, []byte("server")) && !bytes.Contains(lineBytes, []byte("uuid")) {
			continue
		}

		// 3. 格式归一化：处理行首可能的 "- "
		cleanBytes := lineBytes
		if bytes.HasPrefix(cleanBytes, []byte("-")) {
			cleanBytes = bytes.TrimSpace(cleanBytes[1:])
		}

		// 再次确认是对象结构 "{ ... }"
		if !bytes.HasPrefix(cleanBytes, []byte("{")) {
			// 如果去掉了 "-" 后不是以 "{" 开头，说明可能是 "- name: xxx" 这种 block 格式
			// 或者格式错乱。这里只处理标准的 flow json/yaml 对象
			continue
		}

		// 4. 构造合法的 YAML 列表项字符串
		// 只有通过了上述所有检查，才进行 string 转换和拼接，这是必要的开销
		// 构造形式： "- { ... }"
		emitFlow(cleanBytes)
	}
	flushPendingFail()
	flush()

	// 【修复 2026-12-04】补 scanner.Err() 检查（与 C-43 同型缺陷）。
	// Scanner 默认单行上限 64KB，虽已 Buffer 到 2MB，但超长行仍会 Err。
	// 不检查的后果是**静默丢失**：扫描在中途停止，后续所有节点行
	// 都不会被收集，而函数照常返回已收集的部分，调用方看不出异常。
	// 同文件其余三处（ExtractAndParseProxies / ParseSingBoxWithMetadata 等）
	// 都有这道检查，只这里漏了。
	if err := scanner.Err(); err != nil {
		addLineFail(fc, 1)
		slog.Warn("逐行 YAML 解析扫描中断，结果可能不完整", "err", err)
	}

	if len(nodes) > 0 {
		slog.Debug("使用逐行 YAML 容错解析成功", "count", len(nodes))
	}

	return nodes, badLines
}

// ParseV2RayJSONLines 解析 xray-json
// 这是一个简化的实现，提取核心字段
func ParseV2RayJSONLines(data []byte) []map[string]any {
	return ParseV2RayJSONLinesWithCounter(data, nil)
}

// ParseV2RayJSONLinesWithCounter 是 ParseV2RayJSONLines 的 per-call 计数版本。
func ParseV2RayJSONLinesWithCounter(data []byte, fc *FailCounter) []map[string]any {
	// 每行都必须含 "protocol" 才会被处理，整份数据里都没有就不用扫描了
	if !bytes.Contains(data, []byte(`"protocol"`)) {
		return nil
	}
	var nodes []map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(data))

	// 增加缓冲区以处理长行 JSON
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// if !strings.HasPrefix(line, "{") || !strings.Contains(line, "outbound") {
		// 只要是以 { 开头，且包含 "protocol" 字段，就尝试解析
		if !strings.HasPrefix(line, "{") || !strings.Contains(line, "\"protocol\"") {
			continue
		}

		// 别名防护与另五入口同口径：逐行短路，含别名的行整行跳过（PC-11）。
		if hasYamlAlias([]byte(line)) {
			continue
		}
		var out map[string]any
		// 使用 YAML 解析器兼容 JSON
		if yaml.Unmarshal([]byte(line), &out) != nil {
			addLineFail(fc, 1)
			continue
		}

		// 再次确认 protocol 字段存在
		protocol, _ := out["protocol"].(string)
		if protocol == "" {
			continue
		}

		// 提取 settings.vnext (VLESS/VMess 通常结构)
		settings, _ := out["settings"].(map[string]any)
		vnext, _ := settings["vnext"].([]any)

		// 如果没有 vnext，可能是 shadowsocks 或其他协议，结构不同，暂不处理或根据需要扩展
		if len(vnext) == 0 {
			// TODO: 可以增加对 shadowsocks (servers) 的支持
			continue
		}

		// 必须判断是否为 map
		serverConf, ok := vnext[0].(map[string]any)
		if !ok {
			continue
		}

		address := fmt.Sprint(serverConf["address"])
		port, portOK := utils.ParsePort(serverConf["port"])
		if !portOK {
			addLineFail(fc, 1)
			continue
		}

		users, _ := serverConf["users"].([]any)
		if len(users) == 0 {
			continue
		}
		userConf, _ := users[0].(map[string]any)
		uuid := fmt.Sprint(userConf["id"])

		// 构建基础节点
		// 优先使用 tag 作为名称，如果没有则使用 address
		name := lo.CoalesceOrEmpty(strVal(out["tag"]), strVal(out["ps"]), "v2ray-json")

		node := map[string]any{
			"name":   name,
			"server": address,
			"port":   port,
			"uuid":   uuid,
		}

		// 协议映射
		switch strings.ToLower(protocol) {
		case "vmess":
			node["type"] = "vmess"
			node["alterId"] = ToIntPort(userConf["alterId"])
			node["cipher"] = "auto"
		case "vless":
			node["type"] = "vless"
			if flow, ok := userConf["flow"].(string); ok {
				node["flow"] = flow
			}
		default:
			// 暂不支持其他协议或非标准协议名
			continue
		}

		// 提取 StreamSettings
		if stream, ok := out["streamSettings"].(map[string]any); ok {
			node["network"] = stream["network"]

			// 安全设置
			security := fmt.Sprint(stream["security"])
			switch security {
			case "tls":
				node["tls"] = true
				if tlsSet, ok := stream["tlsSettings"].(map[string]any); ok {
					node["servername"] = tlsSet["serverName"]
					// 处理 ALPN
					// if _, ok := tlsSet["alpn"].([]any); ok {
					// 	// 需要将 []any 转为 string 用于指纹，或 Clash 需要 []string
					// 	// 这里暂时忽略，Mihomo 通常能自动协商，或者手动提取
					// }
					// 处理指纹
					if fp, ok := tlsSet["fingerprint"].(string); ok {
						node["client-fingerprint"] = fp
					}
				}
			case "reality":
				// 处理 Reality
				node["tls"] = true // reality 基于 tls
				if realitySet, ok := stream["realitySettings"].(map[string]any); ok {
					node["servername"] = realitySet["serverName"]
					node["reality-opts"] = map[string]any{
						"public-key": fmt.Sprintf("%v", realitySet["publicKey"]),
						"short-id":   extractShortID(realitySet["shortId"]),
					}
					if fp, ok := realitySet["fingerprint"].(string); ok {
						node["client-fingerprint"] = fp
					}
				}
			}

			// WS Settings
			if wsSet, ok := stream["wsSettings"].(map[string]any); ok {
				wsOpts := map[string]any{
					"path": wsSet["path"],
				}
				if headers, ok := wsSet["headers"].(map[string]any); ok {
					wsOpts["headers"] = headers
				}
				node["ws-opts"] = wsOpts
			}

			// GRPC Settings
			if grpcSet, ok := stream["grpcSettings"].(map[string]any); ok {
				node["grpc-opts"] = map[string]any{
					"grpc-service-name": grpcSet["serviceName"],
				}
			}

			// TCP Settings (HTTP Obfuscation)
			if tcpSet, ok := stream["tcpSettings"].(map[string]any); ok {
				if header, ok := tcpSet["header"].(map[string]any); ok {
					if fmt.Sprint(header["type"]) == "http" {
						// 构造 Mihomo 的 tcp-opts 结构
						tcpOpts := map[string]any{
							"header": map[string]any{
								"mode": "http",
							},
						}

						// 提取 Request 参数
						if req, ok := header["request"].(map[string]any); ok {
							// 提取 Headers (Host)
							if headers, ok := req["headers"].(map[string]any); ok {
								// V2Ray JSON 中 Host 通常是数组 ["xxx.com"]，Mihomo 兼容数组或字符串
								tcpOpts["header"].(map[string]any)["headers"] = headers
							}
							// // 提取 Path (通常不需要，但为了完整性)
							// if paths, ok := req["path"].([]any); ok && len(paths) > 0 {
							// 	// 这里简化处理，Mihomo 这里的 path 好像主要用于 HTTP 验证，通常留空或默认
							// }
						}
						node["tcp-opts"] = tcpOpts
					}
				}
			}
		}

		if NormalizeNode(node) {
			nodes = append(nodes, node)
		} else {
			addLineFail(fc, 1)
		}
	}
	// 检查扫描错误：某行超过 2MB 缓冲时 Scan 提前返回 false（ErrTooLong），
	// 后续行不再被处理。打警告让「节点数比预期少」可被定位；
	// 仍返回已解析部分（本函数设计为尽力而为）。
	if err := scanner.Err(); err != nil {
		addLineFail(fc, 1)
		slog.Warn("V2Ray JSON 行解析提前结束", "err", err, "已解析", len(nodes))
	}
	return nodes
}

// ParseSurfboardProxies 解析 Surge/Surfboard 格式
// 复用 ParseBracketKVProxies 的逻辑
func ParseSurfboardProxies(data []byte) []map[string]any {
	return ParseBracketKVProxies(data)
}

// ParseBracketKVProxies 解析自定义格式: [Type] Name = key=val, ...
// 兼容 Surge / Surfboard / Quantumult X 的 [Proxy] 格式
func ParseBracketKVProxies(data []byte) []map[string]any {
	return ParseBracketKVProxiesWithCounter(data, nil)
}

// ParseBracketKVProxiesWithCounter 是 ParseBracketKVProxies 的 per-call 计数版本。
func ParseBracketKVProxiesWithCounter(data []byte, fc *FailCounter) []map[string]any {
	var nodes []map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(data))
	// 必须放大缓冲区：默认上限是 bufio.MaxScanTokenSize（64KB）。
	// base64 编码的订阅常常是「一整行几百 KB 的超长字符串」，
	// 用默认值会让 Scan 直接返回 ErrTooLong、整份内容一个节点都提取不出来。
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		lineBytes := bytes.TrimSpace(scanner.Bytes())

		// 先在 []byte 上做整行判据：空行、注释、JSON、逐行链接到这里就能排除，
		// 不必为它们分配 string（逐行链接订阅的绝大多数行属于最后一类）。
		if len(lineBytes) == 0 || lineBytes[0] == '#' ||
			(len(lineBytes) > 1 && lineBytes[0] == '/' && lineBytes[1] == '/') {
			continue
		}
		// 以 { 开头的行是 JSON，跳过（防止误判 V2Ray JSON）
		if lineBytes[0] == '{' {
			continue
		}
		// 必须包含 = 才是 KV 格式；vless://…?type=ws 这类链接的 "=" 在查询参数里，
		// "=" 之前会带着 "://"，同样在字节层排除。
		eq := bytes.IndexByte(lineBytes, '=')
		if eq < 0 || bytes.Contains(lineBytes[:eq], []byte("://")) {
			continue
		}

		// 只有确定要按 KV 解析的行才转 string。
		line := string(lineBytes)
		left, right, _ := strings.Cut(line, "=")

		left = strings.TrimSpace(left)
		right = strings.TrimSpace(right)

		// 2. 解析名称
		name := left
		// 处理 [Proxy] 块中的 Tag 情况，如 "NodeName" = ...
		if idx := strings.LastIndexByte(left, ']'); idx >= 0 {
			name = strings.TrimSpace(left[idx+1:])
		}
		name = strings.Trim(name, "\"")
		if name == "" {
			name = "Unknown"
		}

		args := strings.Split(right, ",")
		if len(args) < 3 {
			continue
		}

		// 对分割后的字段进行 TrimSpace，防止 " 443" 解析失败
		typeStr := strings.ToLower(strings.TrimSpace(args[0]))
		serverStr := strings.TrimSpace(args[1])
		portStr := strings.TrimSpace(args[2]) // 修复 port: 0 的核心
		port, portOK := utils.ParsePort(portStr)
		if !portOK {
			addLineFail(fc, 1)
			continue
		}

		node := map[string]any{
			"name":   name,
			"type":   typeStr,
			"server": serverStr,
			"port":   port,
		}

		// 兼容 Shadowsocks 写法
		if typeStr == "shadowsocks" {
			node["type"] = "ss"
		}

		// 如果 name 是 Unknown，尝试用 server 补全
		if name == "Unknown" && serverStr != "" {
			node["name"] = serverStr
		}

		// 解析 KV 参数
		for _, kv := range args[3:] {
			// 【关键】对参数也进行 TrimSpace
			kv = strings.TrimSpace(kv)
			if k, v, ok := strings.Cut(kv, "="); ok {
				key := strings.ToLower(strings.TrimSpace(k))
				val := strings.TrimSpace(v)

				switch key {
				case "username", "uuid":
					node["uuid"] = val
				case "password", "passwd":
					node["password"] = val
				case "method", "cipher", "encrypt-method":
					node["cipher"] = val
				case "sni", "servername":
					node["servername"] = val
				case "udp", "tfo", "tls", "skip-cert-verify":
					node[key] = ToBool(val)
				case "obfs-host":
					node["servername"] = val // 兼容 obfs-host
				case "ws":
					if val == "true" {
						node["network"] = "ws"
					}
				case "ws-path":
					node["ws-path"] = val
				case "ws-headers":
					node["ws-headers"] = val
				}
			}
		}

		if NormalizeNode(node) {
			nodes = append(nodes, node)
		} else {
			addLineFail(fc, 1)
		}
	}
	if err := scanner.Err(); err != nil {
		addLineFail(fc, 1)
		slog.Warn("[Proxy] 格式解析提前结束", "err", err, "已解析", len(nodes))
	}
	return nodes
}

// ToNormalizeNodes 将 Mihomo 的转换结果进行标准化输出，并过滤掉无效节点
func ToNormalizeNodes(list []map[string]any) []map[string]any {
	return toNormalizeNodesWithCounter(list, nil)
}

// toNormalizeNodesWithCounter 是 ToNormalizeNodes 的 per-call 计数版本：
// NormalizeNode 判无效的节点逐个计入 fc。
func toNormalizeNodesWithCounter(list []map[string]any, fc *FailCounter) []map[string]any {
	if list == nil {
		return nil
	}
	var res []map[string]any
	for _, v := range list {
		// 只有合法节点才会被加入最终结果
		if NormalizeNode(v) {
			res = append(res, v)
		} else {
			addLineFail(fc, 1)
		}
	}
	return res
}

// ExtractV2RayLinks 正则提取逻辑
func ExtractV2RayLinks(data []byte) []string {
	var links []string
	v2rayRegexOnce.Do(func() {
		// 动态构建正则，匹配所有已知协议头
		schemes := make([]string, 0, len(protocolSchemes))
		seen := make(map[string]bool)
		for _, p := range protocolSchemes {
			s := strings.TrimSuffix(strings.ToLower(p), "://")
			if !seen[s] && s != "" {
				schemes = append(schemes, regexp.QuoteMeta(s))
				seen[s] = true
			}
		}
		// 模式: 单词边界 + 协议 + :// + 非空白/引号/括号字符
		pattern := `(?i)\b(` + strings.Join(schemes, `|`) + `)://[^\s"'<>\)\]]+`
		v2rayLinkRegexCompiled = regexp.MustCompile(pattern)
	})

	// 没有 "://" 就不可能匹配到任何链接，省掉对整份数据的正则扫描
	if !bytes.Contains(data, []byte("://")) {
		return links
	}

	// 直接在 []byte 上匹配，避免 string(data) 整份拷贝
	matches := v2rayLinkRegexCompiled.FindAll(data, -1)
	if len(matches) == 0 {
		return links
	}

	// 简单清洗结果
	debugOn := slog.Default().Enabled(context.Background(), slog.LevelDebug)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		s := string(m)
		t := strings.Trim(s, "\"'`,;：")
		if t != "" {
			if debugOn {
				slog.Debug("正则捕获", "类型", linkScheme(t))
			}
			out = append(out, t)
		}
	}
	return lo.Uniq(out)
}

// ExtractMarkdownURLs 从 Markdown 文本中提取订阅 URL，按优先级依次尝试：
// 1. 标准链接语法 [描述](url)
// 2. 内联代码块 `url`
// 3. 围栏代码块 ``` url ```
func ExtractMarkdownURLs(data []byte) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)

	addURL := func(raw string) {
		u := strings.TrimSpace(raw)
		if _, ok := seen[u]; ok {
			return
		}

		// -> 增加 DoH / DNS 过滤逻辑 <-
		if IsIgnoredURL(u) {
			return
		}

		if parsed, err := url.Parse(u); err == nil && parsed.Host != "" {
			seen[u] = struct{}{}
			out = append(out, u)
		}
	}

	// 1. 标准 Markdown 链接: [描述](https://...)
	for _, m := range mdLinkRegex.FindAllSubmatch(data, -1) {
		addURL(string(m[2]))
	}

	// 2. 内联代码块: `https://...`
	for _, m := range mdInlineCodeURLRegex.FindAllSubmatch(data, -1) {
		addURL(string(m[1]))
	}

	// 3. 围栏代码块内逐行扫描
	for _, block := range mdFenceBlockRegex.FindAllSubmatch(data, -1) {
		for _, u := range plainURLRegex.FindAll(block[1], -1) {
			addURL(string(u))
		}
	}

	return out
}

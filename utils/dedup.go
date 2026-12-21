package utils

import (
	"fmt"
	"strconv"
	"strings"
)

// nodeKeyField 用于在节点 map 上缓存已计算出的去重 key。
// 同一个节点会在「订阅内去重 → 跨解析器去重 → 批次内去重 → 全局去重」
// 最多 4 层逻辑里被检查，缓存后只需真正计算一次 GenerateProxyKey。
const nodeKeyField = "_dk"

// 域名/IP 允许集：字母、数字、点、横线、下划线、冒号(IPv6)。
// 下划线主机名（如 SRV 目标、内部别名）在野外真实存在，纳入允许集（PROXY-10）；
// 长度上限仍由 cleanDomain 的 128 收口。非 ASCII 字节一律不允许。
func isDomainByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case c == '.', c == '-', c == '_', c == ':':
		return true
	}
	return false
}

// GenerateProxyKey 生成代理节点的唯一指纹 (智能去重版 V3)
func GenerateProxyKey(p map[string]any) string {
	var sb strings.Builder
	sb.Grow(192)

	// 基础数据提取

	// Server 地址：只小写地址部分。
	// IPv6 zone（%ETH0）是接口名，Linux 下区分大小写，整串 ToLower 会把
	// %ETH0 与 %eth0 误并成同一物理节点。
	serverAddr := ""
	if v, ok := p["server"]; ok {
		// 常见形态是 string，直接取；其余类型仍走 fmt.Sprint 保持原语义。
		s, isStr := v.(string)
		if !isStr {
			s = fmt.Sprint(v)
		}
		if i := strings.IndexByte(s, '%'); i >= 0 {
			serverAddr = strings.ToLower(s[:i]) + s[i:]
		} else {
			serverAddr = strings.ToLower(s)
		}
	}

	// 提取 SNI 和 Host
	rawSNI := ""
	if v, ok := p["servername"].(string); ok {
		rawSNI = v
	}
	if v, ok := p["sni"].(string); ok {
		rawSNI = v
	}

	rawHost := ""
	if opts, ok := p["ws-opts"].(map[string]any); ok {
		if h, k := opts["headers"].(map[string]any); k {
			if v, k2 := h["Host"].(string); k2 {
				rawHost = v
			}
		}
	}
	// xhttp 的 Host 同样决定入口分流（PROXY-10），与 ws-opts 同路径提取。
	if opts, ok := p["xhttp-opts"].(map[string]any); ok {
		if h, k := opts["headers"].(map[string]any); k {
			if v, k2 := h["Host"].(string); k2 && v != "" {
				rawHost = v
			}
		}
	}
	if v, ok := p["host"].(string); ok {
		rawHost = v
	}
	if opts, ok := p["obfs-opts"].(map[string]any); ok {
		if v, k := opts["host"].(string); k {
			rawHost = v
		}
	}

	// 清洗并转小写
	sni := cleanDomain(rawSNI)
	host := cleanDomain(rawHost)

	// 只有当 SNI 为空，但 Host 有效时，才将 Host 视为 SNI
	// 解决 sni=example.com 与 (no sni, host=example.com) 无法合并的问题
	if sni == "" && host != "" {
		sni = host
	}

	// 如果 SNI/Host 等于 Server IP，视为无效
	// 解决: sni=1.2.3.4 与 sni=空 无法合并的问题
	if sni == serverAddr {
		sni = ""
	}
	if host == serverAddr {
		host = ""
	}

	// 构建 Key (Type|Server|Port) ---
	if v, ok := p["type"].(string); ok {
		sb.WriteString(strings.ToLower(v))
	}
	sb.WriteByte('|')
	sb.WriteString(serverAddr)
	sb.WriteByte('|')
	if v, ok := p["port"]; ok {
		// 与 fmt.Fprint 输出完全一致：整数走 strconv，其余类型回退 fmt。
		switch port := v.(type) {
		case int:
			sb.WriteString(strconv.Itoa(port))
		case int64:
			sb.WriteString(strconv.FormatInt(port, 10))
		case uint64:
			sb.WriteString(strconv.FormatUint(port, 10))
		default:
			fmt.Fprint(&sb, v)
		}
	}

	sb.WriteByte('|')

	// 身份凭证 (核心 ID)：uuid/password 互替保留既有回退（VMess 旧节点常两者混用去重），
	// 其余一切存在凭据无条件写入——同密码异 username 是不同账号，本会静默合并丢节点（PC-3/PC-23）。
	foundCred := writeStringWithPrefix(&sb, p, "uuid", "id:")
	if !foundCred {
		foundCred = writeStringWithPrefix(&sb, p, "password", "pw:")
	}
	writeStringWithPrefix(&sb, p, "psk", "psk:")
	writeStringWithPrefix(&sb, p, "token", "tok:")
	writeStringWithPrefix(&sb, p, "username", "usr:")
	writeStringWithPrefix(&sb, p, "cipher", "cipher:")

	writeStringWithPrefix(&sb, p, "auth-str", "auth:")
	writeStringWithPrefix(&sb, p, "private-key", "pk:")
	writeStringWithPrefix(&sb, p, "flow", "flow:") // XTLS Flow 必须区分

	// SSR 握手参数：同服务器/端口/密码/加密方式下，protocol/obfs 及其参数
	// 不同就是互斥的连通方式，缺失会在去重时静默丢掉另一个节点（config-utils-r2）。
	writeStringWithPrefix(&sb, p, "protocol", "ssrp:")
	writeStringWithPrefix(&sb, p, "protocol-param", "ssrpp:")
	writeStringWithPrefix(&sb, p, "obfs", "ssro:")
	writeStringWithPrefix(&sb, p, "obfs-param", "ssrop:")

	// VMess alterId：0（AEAD）与 64（legacy）握手方式不同，必须区分；
	// 但缺失与 0 等价，只写非零值，避免把本就等价的两条拆开。
	alterID := p["alterId"]
	if alterID == nil {
		alterID = p["alter_id"]
	}
	if alterID != nil {
		var s string
		switch a := alterID.(type) {
		case int:
			s = strconv.Itoa(a)
		case int64:
			s = strconv.FormatInt(a, 10)
		case uint64:
			s = strconv.FormatUint(a, 10)
		case string:
			s = strings.TrimSpace(a)
		default:
			s = strings.TrimSpace(fmt.Sprint(a))
		}
		if s != "" && s != "0" && s != "<nil>" {
			sb.WriteString("aid:")
			sb.WriteString(s)
			sb.WriteByte('|')
		}
	}

	// 似乎不用代理连接,仅仅是 ios,safari这些指纹
	// writeStringWithPrefix(&sb, p, "client-fingerprint", "fp:")

	// 网络与传输
	writeStringWithPrefix(&sb, p, "network", "net:")
	writeStringWithPrefix(&sb, p, "transport", "net:")

	// TLS 状态必须区分 (ws 和 wss 是两码事)
	if v, ok := p["tls"]; ok && isTrue(v) {
		sb.WriteString("tls:1|")
	} else {
		sb.WriteString("tls:0|")
	}

	// 路径 Path (严格区分)
	// Path 决定了 Nginx/Xray 的分流，不同的 Path 就是不同的入口
	path := ""
	if opts, ok := p["ws-opts"].(map[string]any); ok {
		if v, k := opts["path"].(string); k {
			path = v
		}
	} else if opts, ok := p["http-opts"].(map[string]any); ok {
		if v, k := opts["path"].(string); k {
			path = v
		}
	} else if opts, ok := p["grpc-opts"].(map[string]any); ok {
		if v, k := opts["grpc-service-name"].(string); k {
			path = v
		}
	} else if opts, ok := p["h2-opts"].(map[string]any); ok {
		// h2 的 path 决定入口分流，必须进指纹（PROXY-10）。
		if v, k := opts["path"].(string); k {
			path = v
		}
	} else if opts, ok := p["xhttp-opts"].(map[string]any); ok {
		// xhttp 的 path 参与去重
		if v, k := opts["path"].(string); k {
			path = v
		}
		// mode 不同（stream/packet/auto）代表不同的传输行为，必须区分
		if mode, k := opts["mode"].(string); k && mode != "" {
			sb.WriteString("xmode:")
			sb.WriteString(mode)
			sb.WriteByte('|')
		}
	}

	if path != "" {
		cleanedPath := cleanPath(path)
		if cleanedPath != "" && cleanedPath != "/" {
			sb.WriteString("path:")
			sb.WriteString(cleanedPath)
			sb.WriteByte('|')
		}
	}

	// 最终写入 SNI/Host
	if sni != "" {
		sb.WriteString("sni:")
		sb.WriteString(sni)
		sb.WriteByte('|')
	}

	// 只有当 Host 存在且与 SNI 不同时 (CDN 场景)，Host 才有区分意义
	// 如果它们相同，上面的 SNI 已经包含了这个信息
	if host != "" && host != sni {
		sb.WriteString("host:")
		sb.WriteString(host)
		sb.WriteByte('|')
	}

	// Reality 公钥 + short-id（同一公钥不同 short-id 是不同入口）
	if opts, ok := p["reality-opts"].(map[string]any); ok {
		writeStringWithPrefix(&sb, opts, "public-key", "rea:")
		writeStringWithPrefix(&sb, opts, "short-id", "reas:")
	}
	// obfs 密码：hysteria2/salamander 同服异 obfs-password 是不同连通方式
	if opts, ok := p["obfs-opts"].(map[string]any); ok {
		writeStringWithPrefix(&sb, opts, "password", "obfspw:")
	}
	// 插件：plugin 与 plugin-opts（mode/host 等配置差异影响连通）
	writeStringWithPrefix(&sb, p, "plugin", "plugin:")
	if opts, ok := p["plugin-opts"].(map[string]any); ok {
		writeStringWithPrefix(&sb, opts, "mode", "plugmode:")
		writeStringWithPrefix(&sb, opts, "host", "plughost:")
		writeStringWithPrefix(&sb, opts, "password", "plugpw:")
		writeStringWithPrefix(&sb, opts, "path", "plugpath:")
	}

	return sb.String()
}

// NodeKey 返回节点的去重 key，并写入缓存字段。
// 注意：调用方必须保证节点在最终对外输出前调用 DeleteNodeKey 清理掉该字段，
// 否则它会污染写出去的代理配置（YAML/JSON）。
func NodeKey(p map[string]any) string {
	if v, ok := p[nodeKeyField]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	k := GenerateProxyKey(p)
	p[nodeKeyField] = k
	return k
}

// DeleteNodeKey 清除 NodeKey 写入的缓存字段。
func DeleteNodeKey(p map[string]any) {
	delete(p, nodeKeyField)
}

// DeduplicateNodes 节点去重
func DeduplicateNodes(nodes []map[string]any) []map[string]any {
	if len(nodes) == 0 {
		return nodes
	}
	seen := make(map[string]struct{}, len(nodes))
	out := nodes[:0]
	for _, n := range nodes {
		k := NodeKey(n)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		// 注意：这里曾有一段「重名 +序号」逻辑，但 nameCount 建在了循环体内，
		// 每次迭代都是空 map，exists 恒为 false，整段是死代码。
		// 重名处理由后续的 RenameDuplicateNodes 负责（它把 nameCount 建在循环外，是正确的）。
		out = append(out, n)
	}
	return out
}

// cleanDomain 验证并清洗域名，统一小写
func cleanDomain(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 128 {
		return ""
	}
	// 移除可能存在的 URL 编码残留 (简单处理)
	// 如果数据源已经是解码过的，这步可以省略
	// if strings.Contains(s, "%") {
	// 	// 这里假设外部已经做了解码，如果没有，需要 url.QueryUnescape
	// 	// 为安全起见，如果不符合域名正则，直接丢弃
	// }

	for i := 0; i < len(s); i++ {
		if !isDomainByte(s[i]) {
			return ""
		}
	}
	return strings.ToLower(s)
}

// cleanPath 移除 ? 及其后面的 Query 参数
func cleanPath(path string) string {
	if before, _, ok := strings.Cut(path, "?"); ok {
		return before
	}
	return path
}

// writeStringWithPrefix 把一个字段写进指纹，带类型前缀以免不同类型撞车。
//
// 【修复 2026-12-06】凭据值不得转小写。
//
// 原实现对 credential 值统一 ToLower 后入指纹。而 SS/Trojan/Hysteria 的
// password 是**大小写敏感**的：两个仅大小写不同的密码是两个不同账号，
// 会被算成同一节点并被 DeduplicateNodes 丢掉一个，用户少拿到可用节点且零日志。
// 这与项目「GenerateProxyKey 含密码、同 IP 不同账号保留」的既定语义相反。
//
// 只有明确大小写不敏感的字段（type、server 域名）才该规范化，
// 那些在各自的写入点单独处理，不在这个通用函数里做。
func writeStringWithPrefix(sb *strings.Builder, m map[string]any, key, prefix string) bool {
	val, ok := m[key]
	if !ok || val == nil {
		return false
	}
	if s, ok := val.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return false
		}
		sb.WriteString(prefix)
		sb.WriteString(s)
		sb.WriteByte('|')
		return true
	}
	s := fmt.Sprint(val)
	if s == "" {
		return false
	}
	sb.WriteString(prefix)
	sb.WriteString(s)
	sb.WriteByte('|')
	return true
}

func isTrue(v any) bool {
	switch val := v.(type) {
	case bool:
		return val
	case int:
		return val != 0
	case string:
		val = strings.ToLower(val)
		return val == "true" || val == "1"
	}
	return false
}

// RenameDuplicateNodes 确保节点列表中的 name 绝对唯一（不删除节点，仅加序号重命名）
func RenameDuplicateNodes(nodes []map[string]any) {
	nameCount := make(map[string]int, len(nodes))
	for _, n := range nodes {
		// 空名统一兜底为 node 再去重（CHECK-05 第二道防线，防其他生产者）。
		if nameRaw, ok := n["name"]; ok {
			if name, ok := nameRaw.(string); ok && strings.TrimSpace(name) == "" {
				n["name"] = "node"
			}
		}
		if nameRaw, ok := n["name"]; ok {
			if name, ok := nameRaw.(string); ok {
				if count, exists := nameCount[name]; exists {
					// 发现重名，循环寻找可用的新名称
					var newName string
					for i := count; ; i++ {
						newName = name + "-" + strconv.Itoa(i)
						if _, has := nameCount[newName]; !has {
							nameCount[name] = i + 1 // 更新下一次搜索起点
							nameCount[newName] = 1  // 记录新名字
							n["name"] = newName     // 覆盖节点原名
							break
						}
					}
				} else {
					nameCount[name] = 1 // 首次出现
				}
			}
		}
	}
}

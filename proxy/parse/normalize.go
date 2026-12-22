package parse

import (
	"encoding/hex"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/Wenaixi/submatrix/utils"
)

// NormalizeNode 统一清洗节点字段并验证节点合法性
// 将各种非标准或类型不确定的字段转换为 Clash/Mihomo 标准格式
// 返回 bool 表示该节点是否为有效节点（有效返回 true，无效应当丢弃）
func NormalizeNode(m map[string]any) bool {
	if m == nil {
		return false
	}

	// 清掉可能存在的旧指纹缓存：parse 层的 drainLine 会在归一化之前就调
	// utils.NodeKey 并把结果写进缓存字段。本函数会改写 type / tls 等
	// 指纹相关字段（https→http+tls、trojan 补 tls），若不清缓存，
	// 后续 NodeKey 会命中「归一化前」的过期值，使等价节点算出不同指纹，
	// 去重失效导致同一节点在结果里重复存活。
	utils.DeleteNodeKey(m)

	// 1. 端口转换：严格解析成功才写成 int；失败保留原值，不做 443.5→443、
	//    "+443"→443 这类有损改写，交由下游严格闸判定（utils.ParsePort 唯一真源）。
	if p, ok := m["port"]; ok {
		if n, valid := utils.ParsePort(p); valid {
			m["port"] = n
		}
	}

	// 1b. mtu / alterId：严格整数归一，与端口同一口径（utils.ParseStrictInt）。
	// 异型值（"64.5"、64.5、非数字字符串）绝不能原样进产物：严格客户端会因为
	// alter_id: "64" 或 64.5 拒绝整份订阅。解析失败即省略该字段并计数，
	// 宁可丢一个可选参数，也不分发会被整份拒绝的配置。
	droppedNumeric := 0
	for _, field := range []string{"mtu", "alterId", "alter_id"} {
		val, exists := m[field]
		if !exists {
			continue
		}
		n, valid := utils.ParseStrictInt(val)
		// 负数对 mtu/alterId 都没有意义；mtu 另有下限 1（0 不是合法 MTU）。
		if !valid || n < 0 || (field == "mtu" && n == 0) {
			delete(m, field)
			droppedNumeric++
			continue
		}
		m[field] = n
	}
	if droppedNumeric > 0 {
		slog.Debug("已省略非法的 mtu/alterId", "name", m["name"], "数量", droppedNumeric)
	}

	// 2. Mihomo decoder 在处理非 bool 类型的布尔字段时可能 panic
	for _, field := range []string{
		"tls", "udp", "skip-cert-verify", "tfo",
		"allow-insecure", "xudp", "reuse-addr", "disable-sni",
	} {
		if val, ok := m[field]; ok {
			// 如果已经是 bool，跳过，避免不必要的写入
			if _, isBool := val.(bool); !isBool {
				m[field] = ToBool(val)
			}
		}
	}

	// 3. 协议类型：统一小写
	tObj, hasType := m["type"]
	if !hasType {
		return false // 连 type 都没有的节点绝对是无效的
	}
	t := strings.ToLower(fmt.Sprintf("%v", tObj))
	m["type"] = t

	// 4. 协议特定的必要修正
	switch t {
	case "https":
		// Mihomo 不认识 "https" type，转换为标准写法
		m["type"] = "http"
		m["tls"] = true
		t = "http" // 同步更新 t，方便后面的终极校验
	case "trojan":
		// 来源数据经常漏 tls 字段，Trojan 协议本身强依赖 TLS
		if _, hasTLS := m["tls"]; !hasTLS {
			m["tls"] = true
		}

	case "http":
		// 443 端口的 http 节点大概率是 HTTPS，补充推断。
		// 用严格解析：443.5 / "+443" 不是 443，不能因有损截断而误开 TLS。
		if _, hasTLS := m["tls"]; !hasTLS {
			if n, ok := utils.ParsePort(m["port"]); ok && n == 443 {
				m["tls"] = true
			}
		}
	case "vmess", "vless":
		// V2Ray 格式用 security:"tls" 表达 TLS，Clash 格式用 tls:true
		if val, ok := m["security"].(string); ok && strings.EqualFold(val, "tls") {
			if _, hasTLS := m["tls"]; !hasTLS {
				m["tls"] = true
			}
		}
		// xhttp 网络的 path 必须在 xhttp-opts 内，不能放顶层
		if net, ok := m["network"].(string); ok && net == "xhttp" {
			xhttpOpts, _ := m["xhttp-opts"].(map[string]any)
			if xhttpOpts == nil {
				xhttpOpts = map[string]any{}
			}
			if _, hasPath := xhttpOpts["path"]; !hasPath {
				xhttpOpts["path"] = "/"
			}
			m["xhttp-opts"] = xhttpOpts
		}

	case "hysteria2", "hy2":
		// mihomo 的类型注册表没有 hy2 别名，必须归一为标准名，
		// 否则坏 type 会被免检直通写进产物，客户端整份配置加载失败。
		m["type"] = "hysteria2"
		t = "hysteria2"
		// 下划线字段名 → 连字符字段名
		if val, exists := m["obfs_password"]; exists {
			m["obfs-password"] = val
			delete(m, "obfs_password")
		}

	// WireGuard 致命参数拦截
	case "wireguard", "wg":
		// 同上：wg 不是 mihomo 认识的类型名。
		m["type"] = "wireguard"
		t = "wireguard"
		pk, _ := m["private-key"].(string)
		pubk, _ := m["public-key"].(string)

		if pk == "" || pubk == "" {
			m["type"] = "invalid"
			t = "invalid"
			slog.Debug("发现缺失公钥或私钥的畸形 WireGuard 节点，已拦截", "name", m["name"])
		}
	}

	// WS 扁平字段整合：ws-path / ws-headers → ws-opts
	normalizeWsFields(m)

	// 5. 终极有效性校验
	if t == "" || t == "invalid" {
		return false
	}

	server := strings.TrimSpace(fmt.Sprintf("%v", m["server"]))
	_, portOK := utils.ParsePort(m["port"])
	// mieru 的端口是 port 与 port-range 二选一（mihomo adapter/outbound/mieru.go
	// 明确拒绝两者并存）。只带合法 port-range 的节点与带 port 的节点同样有效。
	if !portOK && t == "mieru" {
		portOK = validMieruPortRange(m["port-range"])
	}

	// 豁免本地和特殊策略类型（direct, reject, dns 等）
	if t != "direct" && t != "reject" && t != "dns" {
		if server == "" || server == "<nil>" || !portOK {
			return false
		}
	}
	// 校验用的是去空白后的值，产物也必须写同一个值：否则 server: " 1.2.3.4"
	// 能通过校验，却把带空白的 server 原样写进订阅，客户端连接必然失败。
	if server != "" && server != "<nil>" {
		m["server"] = server
	}
	// name 同理：非字符串（数字、bool 等）原样进产物会让客户端解码失败，
	// 统一成字符串。
	if v, ok := m["name"]; ok {
		m["name"] = strVal(v)
	}

	return true
}

// validMieruPortRange 校验 mieru 的 port-range 是否可被 mihomo 接受。
//
// 口径对齐 mihomo adapter/outbound/mieru.go：格式必须是 "begin-end"，
// begin/end 均在 1-65535 且 begin <= end；非字符串（YAML 里的整数等）
// 解码进 string 字段时就会失败，这里同样判非法。
//
// 消费方不只本文件：save/save.go 的 validProxyPort 同样需要这条判据，
// 否则节点能过解析却在落盘前被标成 skipped（端口非法）。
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

func normalizeWsFields(m map[string]any) {
	// 只有当明确存在 key 时才进行后续 map 分配操作
	pathV, hasPath := m["ws-path"]
	headV, hasHead := m["ws-headers"]

	if !hasPath && !hasHead {
		return
	}

	if hasPath {
		delete(m, "ws-path")
	}
	if hasHead {
		delete(m, "ws-headers")
	}

	wsOpts, ok := m["ws-opts"].(map[string]any)
	if !ok {
		// 懒分配：仅在需要时创建 map
		wsOpts = make(map[string]any, 2)
	}

	if hasPath {
		wsOpts["path"] = pathV
	}
	if hasHead {
		wsOpts["headers"] = mergeWsHeaders(wsOpts["headers"], headV)
	}

	m["ws-opts"] = wsOpts
	if _, ok := m["network"]; !ok {
		m["network"] = "ws"
	}
}

// mergeWsHeaders 把 ws-headers 归一成 mihomo 要求的 map 形态。
//
// ws-headers 的唯一生产者是 convert.go 的行式解析（Surge / Quantumult X 的
// `ws-headers=Host:cdn.example.com`），写入的是字符串。原先不做类型判断
// 直接搬进 ws-opts.headers，产物 YAML 出现 headers: "Host: a.com" 时该 proxy
// 反序列化报 cannot unmarshal !!str into map[string]string，
// provider 型订阅会整份加载失败，而不只是丢一个节点。
//
// 另一条后果：utils.GenerateProxyKey 依赖 headers 的 map 形态取 Host，
// 字符串形态下 Host 不进指纹，同 IP 不同 CDN host 的节点会被误判重复。
func mergeWsHeaders(existing, incoming any) any {
	var add map[string]any
	switch v := incoming.(type) {
	case string:
		add = parseWsHeaderString(v)
	case map[string]any:
		add = v
	default:
		// 其它形态无从解析，原样保留，让下游的报错可见
		return incoming
	}

	base, ok := existing.(map[string]any)
	if !ok || len(base) == 0 {
		return add
	}
	// 已有 map 只补/覆盖，不整块替换：上游可能已经给了别的 header。
	for k, v := range add {
		base[k] = v
	}
	return base
}

// parseWsHeaderString 解析 Surge / Quantumult X 的 ws-headers 字符串。
//
// 形态：`Host:cdn.example.com`、`Host:a.com|X-Real-IP:1.2.3.4`。
// 以 '|' 分组、每组按第一个 ':' 切成 key/value（漏掉分组会把后续 header 一起
// 吞进 Host 值）；整组没有 ':' 时按 Host 处理，兼容历史写法。
func parseWsHeaderString(s string) map[string]any {
	headers := make(map[string]any, 2)
	for _, part := range strings.Split(s, "|") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, ":")
		if !ok {
			headers["Host"] = part
			continue
		}
		if k = strings.TrimSpace(k); k == "" {
			continue
		}
		headers[k] = strings.TrimSpace(v)
	}
	return headers
}

// FixupProxyLink 修复非标准链接头
func FixupProxyLink(link string) string {
	// 常见错误：hy:// 应为 hysteria://
	if len(link) > 4 {
		if strings.HasPrefix(link, "hy://") {
			return "hysteria://" + link[5:]
		}
		if strings.HasPrefix(link, "hy2://") {
			return "hysteria2://" + link[6:]
		}
	}
	return link
}

// ToIntPort 严格解析普通数值字段（mtu / alterId），与端口共用 utils 的同一套
// 数值口径：整数/无符号整数按平台 int 收窄，浮点只接受有限整值，
// 字符串必须是纯十进制数字。解析失败返回 0：
//   - mtu 的 0 不是合法值，由 NormalizeNode 判为无效并省略；
//   - alterId 的 0 是合法默认值。
//
// 这里刻意不做 443.5→443 这类有损截断：调用方拿到 0 后字段会被省略，
// 而不是带着一个看似正常的错误值进产物。
func ToIntPort(v any) int {
	n, ok := utils.ParseStrictInt(v)
	if !ok {
		return 0
	}
	return n
}

// ToBool 极其宽容的布尔值转换函数
func ToBool(v any) bool {
	if v == nil {
		return false
	}

	// 快速路径
	if b, ok := v.(bool); ok {
		return b
	}

	// 转字符串
	s := strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", v)))

	// 匹配常见为 true 的情况
	if s == "true" || s == "1" || s == "yes" || s == "on" {
		return true
	}
	return false
}

func toString(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case bool:
		if val {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

// 辅助函数：快速检查字符串是否全为数字
func isDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// extractShortID 从 Reality 配置中提取 short-id，
// 兼容字符串、字符串数组、[]any 数组及数字等格式，
// 始终返回字符串（short-id 是十六进制字符串，数字形式无意义）
func extractShortID(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case []byte:
		// REALITY 的 short-id 是二进制串，必须以十六进制输出。
		// 若落到 default 分支用 %v，会得到 "[1 2 3]" 这种非法值，节点握手必然失败。
		return hex.EncodeToString(val)
	case []string:
		if len(val) > 0 {
			return val[0]
		}
		return ""
	case []any:
		if len(val) > 0 {
			return fmt.Sprintf("%v", val[0])
		}
		return ""
	case nil:
		return ""
	default:
		// 数字等其他类型：强制转字符串，并记录日志便于排查
		s := fmt.Sprintf("%v", val)
		slog.Debug("extractShortID: 非预期类型，已转换为字符串",
			"type", fmt.Sprintf("%T", v), "value", s)
		return s
	}
}

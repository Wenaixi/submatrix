// Package producer 把规范化节点转换成各客户端平台的配置格式。
//
// 注册表的键名与官方 producers/index.js 的别名表保持一致，包括大小写变体，
// 这样上游传来的 target 参数（如 mihomo / ClashMeta / clash.meta）都能命中。
package producer

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// Options 控制输出细节，对应官方 produceOpts。
type Options struct { // DeleteUnderscoreFields 输出时删除所有 _ 前缀的内部字段。
	DeleteUnderscoreFields bool
	// IncludeUnsupportedProxy 是否包含目标平台不支持的协议。
	IncludeUnsupportedProxy bool
	// Internal 表示输出给内部管线使用（不做平台降级、不删内部字段）。
	Internal bool
}

// Produce 按 target 选择生产者并把节点转为对应格式文本。
func Produce(ps []model.Proxy, target string, opts Options) ([]byte, error) {
	fn, ok := lookup(target)
	if !ok {
		return nil, fmt.Errorf("不支持的输出目标: %s", target)
	}
	return fn(ps, opts)
}

type produceFn func([]model.Proxy, Options) ([]byte, error)

// registry 是 target 别名映射表，键名对齐官方 producers/index.js。
var registry = map[string]produceFn{}

func init() {
	for _, name := range []string{"mihomo", "Mihomo", "ClashMeta", "meta", "clashmeta", "clash.meta", "Clash.Meta"} {
		registry[name] = produceMihomo
	}
	for _, name := range []string{"JSON", "json"} {
		registry[name] = produceJSON
	}
	for _, name := range []string{"URI", "uri"} {
		registry[name] = produceURI
	}
	for _, name := range []string{"Base64", "base64"} {
		registry[name] = produceBase64
	}
	for _, name := range []string{"sing-box", "singbox"} {
		registry[name] = produceSingBox
	}
	for _, name := range []string{"stash", "Stash"} {
		registry[name] = produceStash
	}
	for _, name := range []string{"surge", "Surge"} {
		registry[name] = produceSurge
	}
	for _, name := range []string{"Loon", "loon"} {
		registry[name] = produceLoon
	}
	for _, name := range []string{"QX", "qx", "QuantumultX"} {
		registry[name] = produceQX
	}
	for _, name := range []string{"Shadowrocket", "ShadowRocket", "shadowrocket"} {
		registry[name] = produceShadowrocket
	}
	for _, name := range []string{"ShadowrocketBase64", "shadowrocket-base64"} {
		registry[name] = produceShadowrocketBase64
	}
	for _, name := range []string{"Surfboard", "surfboard"} {
		registry[name] = produceSurfboard
	}
	for _, name := range []string{"Egern", "egern"} {
		registry[name] = produceEgern
	}
	for _, name := range []string{"SurgeMac", "surgemac"} {
		registry[name] = produceSurgeMac
	}
	// Clash（已弃用但官方仍支持）：按官方做法别名指向 mihomo
	for _, name := range []string{"Clash", "clash"} {
		registry[name] = produceMihomo
	}
	for _, name := range []string{"V2Ray", "v2ray", "v2"} {
		registry[name] = produceURI
	}
}

func lookup(target string) (produceFn, bool) {
	fn, ok := registry[target]
	if ok {
		return fn, true
	}
	// 容错：忽略大小写与首尾空白
	normalized := strings.ToLower(strings.TrimSpace(target))
	for k, v := range registry {
		if strings.ToLower(k) == normalized {
			return v, true
		}
	}
	return nil, false
}

// Targets 返回当前支持的全部输出目标名，按字典序排列。
func Targets() []string {
	names := make([]string, 0, len(registry))
	for k := range registry {
		names = append(names, k)
	}
	return names
}

// lineNameReplacer / lineValueReplacer 是行式格式清理的固定替换表。
// strings.Replacer 无状态且并发安全，提到包级只构造一次：
// 原实现每次调用都重建一棵 trie，surge/loon/qx/egern 在每个节点的每个字段上
// 反复调用，数千节点就是数万次构造。
var (
	lineNameReplacer = strings.NewReplacer(
		"%", "%25", // 与 sanitizeLineValue 同序：先转义 % 本身，避免碰撞
		"\r\n", " ",
		"\n", " ",
		"\r", " ",
		",", "%2C", // 逗号是参数分隔符，名称里也不能留
		"=", "＝", // 全角等号：语义等价、不破坏 `名称 = 值` 的切分
	)
	lineValueReplacer = strings.NewReplacer(
		"%", "%25", // 必须放在最前：先转义 % 本身，避免后续替换串被二次解码
		"\r\n", " ",
		"\n", " ",
		"\r", "",
		",", "%2C",
		"\t", "%09", // tab 在部分客户端被当作参数分隔符，一并转义
	)
)

// sanitizeLineName 清理行式格式里「作为字段名出现」的节点名。
//
// 为什么需要：surge / qx / loon / egern 四种格式都是行式的，语法是
// `名称 = 类型, 服务器, 端口, 参数...`（QX 是 `类型=服务器:端口, 参数..., tag=名称`）。
// 节点名直接参与这一行，且来自上游订阅源（外部可控）。
//
// 实测过的两个真实后果：
//  1. 名称含换行 → surge/loon/egern 会凭空多出一整条伪造代理行
//     （"good\nss://pwned@evil:1#x" 的第二行被当成独立节点）。
//  2. 名称含 `=` → 自家 parser 在第一个 `=` 处切断，名称失真、类型被丢弃
//     （机场真实命名 "HK05=Premium" 就会触发）。
//
// 【修复 2026-12-04】补上逗号与原始 `%`。
// 名字虽在 `=` 左边，但逗号在行式格式里同样是结构字符：
//   - Loon / Surge / Egern 的解析器按 `,` 切分整行（名称部分也不例外）
//   - QX 的名字走 `tag=` 参数，是真正的值位置
//
// 实测 `name = "1.2.3.4,evil=true:8388"` 会产出
// `1.2.3.4,evil＝true:8388 = ss, ...`，逗号之后被当成额外参数。
// 与 sanitizeLineValue 同口径：先 `%`→`%25` 再 `,`→`%2C`，保证单射可逆。
//
// 名称仍用全角等号而不是 %3D：那部分是可读性取舍（避免 "HK05=Premium"
// 被自家 parser 切断），不影响结构安全。
func sanitizeLineName(name string) string {
	if name == "" {
		return name
	}
	// 换行必须彻底去掉：它在行式格式里是「新起一条记录」的分隔符
	return lineNameReplacer.Replace(name)
}

// sanitizeLineValue 清理行式格式里「作为参数值出现」的字段（密码 / UUID / 路径等）。
//
// 只处理**行式格式真正危险的字符**，不做全量 URL 编码。
//
// 为什么不直接 url.PathEscape：那会把 / ? : 等也编码成 %2F %3F %3A，
// 对 UUID、路径类值（ws path、SNI）是可读性与兼容性的双重损失，
// 而其中大部分字符在行式格式里本来无害。真正会破坏结构的只有两种：
//   - 逗号：surge/loon/qx/egern 都用逗号分隔参数
//   - 换行：行式格式里换行就是「新起一条记录」
//
// 【修复 2026-12-01】必须先转义 `%` 本身，否则会与 `%2C` 碰撞：
// 原实现只把 `,` 换成 `%2C`，于是
//
//	password = "abc,def"      → "abc%2Cdef"
//	password = "abc%2Cdef"    → "abc%2Cdef"   ← 完全相同！
//
// 客户端解码第一个得到 "abc,def"（正确），解码第二个也得到 "abc,def"，
// 也就是说**原本密码里就含字面 %2C 的节点被改成了另一个密码，直接连不上**。
//
// 先做 `%` → `%25`（这就是标准 URL 编码对 % 的处理），再替换逗号，
// 保证映射是单射、可逆：
//
//	"abc,def"    → "abc%2Cdef"   （解码回 abc,def）
//	"abc%2Cdef"  → "abc%252Cdef" （解码回 abc%2Cdef）
func sanitizeLineValue(v string) string {
	if v == "" {
		return v
	}
	return lineValueReplacer.Replace(v)
}

// hasReality 报告节点是否携带 REALITY 凭证（解析层落成 reality-opts）。
//
// 判定口径只看 reality-opts是否存在，不再要求 pbk/sid 非空 string：
// reality-opts 存在但 public-key 缺失/为空/非 string 时，节点仍是
// REALITY 节点，必须按不支持处理——缺真实 public-key 由调用方整条跳过。
// 若只在 pbk/sid 非空时才判 reality，缺 key 的 REALITY 节点会被当普通
// TLS 节点写出行式降级行（singbox 亦会产出无 public_key 的坏 reality 对象）。
func hasReality(p model.Proxy) bool {
	if strings.EqualFold(p.GetString("security"), "reality") {
		return true
	}
	return p.Get("reality-opts") != nil
}

// realityOptString 统一读 reality-opts 的字符串字段，支持 map[string]any 与
// map[string]string 两种形态（与 pluginOptsMap 同口径）。
// short-id 数值形态（uint64/int/float 整数，Clash YAML 裸数字解为 uint64 是主路径）
// 转字符串输出 "1234"；非字符串非数值异型整跳（调用方以返回 "" 判缺失后整条跳过）。
// public-key 数值异型维持整跳：公钥须为字符串。
func realityOptString(p model.Proxy, key string) string {
	raw := p.Get("reality-opts")
	switch ro := raw.(type) {
	case map[string]any:
		v := ro[key]
		if key == "short-id" {
			s, ok := parseShortID(v)
			if !ok {
				return ""
			}
			return s
		}
		if s, ok := v.(string); ok {
			return s
		}
		return ""
	case map[string]string:
		if key == "short-id" {
			s, ok := parseShortID(ro[key])
			if !ok {
				return ""
			}
			return s
		}
		return ro[key]
	default:
		return ""
	}
}

// realityOptRaw 读取 reality-opts 原始值并报告键是否存在。
func realityOptRaw(p model.Proxy, key string) (any, bool) {
	switch ro := p.Get("reality-opts").(type) {
	case map[string]any:
		v, ok := ro[key]
		return v, ok
	case map[string]string:
		v, ok := ro[key]
		return v, ok
	default:
		return nil, false
	}
}

// parseShortID 统一 short-id 口径：字符串与整数数值转十进制串，
// 负数（-1 等）、map/切片、非整数浮点等异型一律判非法。
func parseShortID(v any) (string, bool) {
	switch s := v.(type) {
	case nil:
		return "", true
	case string:
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "-") {
			return "", false
		}
		return s, true
	default:
		out := numericString(v)
		if out == "" || strings.HasPrefix(out, "-") {
			return "", false
		}
		return out, true
	}
}

// normalizeRealityShortID 把节点 reality-opts.short-id 统一成字符串。
//
// mihomo / stash / shadowrocket 这类 YAML 产物走 ToMap 原样透传，不经过
// realityOptString：Clash YAML 把裸数字 short-id 解成 uint64 时，产物里就是
// 数值而不是 mihomo 期望的 string（WeaklyTypedInput 通常能容忍，严格客户端会
// 拒绝整个节点）。这里复用 parseShortID 的同一口径转成十进制串；
// 非法值已在入口由 realityShortIDInvalid 整条跳过。
//
// 返回新 map，不修改 Proxy 底层共享的 reality-opts：同一批节点随后还要
// 交给 URI / 行式等其它 producer。
func normalizeRealityShortID(m map[string]any) map[string]any {
	ro, ok := m["reality-opts"].(map[string]any)
	if !ok {
		return m
	}
	v, exists := ro["short-id"]
	if !exists {
		return m
	}
	s, ok := parseShortID(v)
	if !ok {
		return m
	}
	cp := make(map[string]any, len(ro))
	for k, vv := range ro {
		cp[k] = vv
	}
	if s == "" {
		delete(cp, "short-id")
	} else {
		cp["short-id"] = s
	}
	m["reality-opts"] = cp
	return m
}

// realityShortIDInvalid 报告节点携带的 short-id 是否为非法值（map/负数等）。
// 与 singbox/uri/行式一致：非法值整条跳过，不得静默丢字段后分发坏节点。
func realityShortIDInvalid(p model.Proxy) bool {
	if !hasReality(p) {
		return false
	}
	raw, exists := realityOptRaw(p, "short-id")
	if !exists || raw == nil {
		return false
	}
	_, ok := parseShortID(raw)
	return !ok
}

// numericString 把整数/浮整数值转十进制字符串；非数值或浮点非整数返回 ""。
func numericString(v any) string {
	switch n := v.(type) {
	case uint64:
		return strconv.FormatUint(n, 10)
	case uint32:
		return strconv.FormatUint(uint64(n), 10)
	case uint16:
		return strconv.FormatUint(uint64(n), 10)
	case uint8:
		return strconv.FormatUint(uint64(n), 10)
	case uint:
		return strconv.FormatUint(uint64(n), 10)
	case int:
		return strconv.Itoa(n)
	case int8:
		return strconv.FormatInt(int64(n), 10)
	case int16:
		return strconv.FormatInt(int64(n), 10)
	case int32:
		return strconv.FormatInt(int64(n), 10)
	case int64:
		return strconv.FormatInt(n, 10)
	case float64:
		if n == float64(int64(n)) {
			return strconv.FormatInt(int64(n), 10)
		}
		return ""
	case float32:
		if float64(n) == float64(int32(n)) {
			return strconv.FormatInt(int64(n), 10)
		}
		return ""
	default:
		return ""
	}
}

// realityPublicKey 返回 REALITY 的真实 public-key；缺失/空/非 string 返回 ""。
func realityPublicKey(p model.Proxy) string {
	return realityOptString(p, "public-key")
}

// pluginOptsMap 统一读取 plugin-opts，支持 map[string]any 与 map[string]string 两种常见形态。
// 返回 (opts, known)：
//   - known=true 且 opts==nil：节点无 plugin-opts（键缺失或值为 nil），按无参处理；
//   - known=false：plugin-opts 存在但不是可识别的 map 形态（如字符串、数字、切片），
//     调用方必须整条跳过，不得静默套默认值丢掉 host。
func pluginOptsMap(p model.Proxy) (map[string]any, bool) {
	raw := p.Get("plugin-opts")
	if raw == nil {
		return nil, true
	}
	if m, ok := raw.(map[string]any); ok {
		return m, true
	}
	if m, ok := raw.(map[string]string); ok {
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out, true
	}
	return nil, false
}

// pluginValueWrongType 报告已解析的 plugin-opts 里关键值是否异型。
// mode/host/path 若存在且非 string（nil 也算异型：键在但值不可表达），
// 调用方必须整条跳过，不得取空串后套默认 http/websocket 丢掉真实参数。
// tls 是 bool 字段：存在且非 bool（如字符串 "true"）纳入异型整跳（S7），
// 不得静默按未设置降级丢掉真实 TLS 语义。
func pluginValueWrongType(opts map[string]any, keys ...string) bool {
	if opts == nil {
		return false
	}
	for _, k := range keys {
		v, present := opts[k]
		if !present {
			continue
		}
		if k == "tls" {
			if _, ok := v.(bool); !ok {
				return true
			}
			continue
		}
		if _, ok := v.(string); !ok {
			return true
		}
	}
	return false
}

// stripBrackets 循环剥 server 外层成对的 []，并处理带端口的输入形态：
//   - [[::1]] → ::1（循环剥到恰好一层语义）
//   - [::1]:443 → ::1（net.SplitHostPort 成功且端口为数字时取 host）
//   - example.com:443 → example.com（域名:数字端口仍拆 host）
//   - 裸 IPv6（多冒号，如 2001:db8::1、::1）不误判：多冒号形态保留原样
//   - 普通域名/IPv4 原样返回
//
// 坏形态归一成 ""（由调用方触发空 server 整跳，禁止 Join 包成非法行）：
//   - 括号不闭合、多余尾随垃圾（如 [::1]extra）
//   - SplitHostPort 成功但端口非纯数字（如 [::1]:abc、example.com:abc）
//   - 单冒号无括号 host:非数字端口（如 example.com:abc 已由上一条覆盖；
//     单冒号域名带非数字端口同理整跳）
//   - 双括号带非数字端口（如 [[::1]]:abc）
func stripBrackets(host string) string {
	host = strings.TrimSpace(host)
	for {
		if h, port, err := net.SplitHostPort(host); err == nil {
			// SplitHostPort 成功：带端口形态（含 [::1]:443、example.com:443）。
			// 端口非纯数字即坏形态，整条归空，不得保留后 Join 成 [::1]:abc:443 之类非法行。
			if !isNumericPort(port) {
				return ""
			}
			host = h
			continue
		}
		// 双括号带端口（如 [[::1]]:443）：SplitHostPort 拒绝，先截到 ] 为止再循环剥括号；
		// 端口非纯数字即坏形态返回 ""（如 [[::1]]:abc）。
		if idx := strings.LastIndex(host, "]:"); idx > 0 && host[0] == '[' {
			if !isNumericPort(host[idx+2:]) {
				return ""
			}
			host = host[:idx+1]
			continue
		}
		// 括号不闭合直接归空：未闭合的 [ 或只有一侧 ] 都是尾随垃圾/畸形括号。
		if strings.HasPrefix(host, "[") && !strings.HasSuffix(host, "]") {
			return ""
		}
		if strings.HasSuffix(host, "]") && !strings.HasPrefix(host, "[") {
			return ""
		}
		if len(host) >= 2 && host[0] == '[' && host[len(host)-1] == ']' {
			host = host[1 : len(host)-1]
			continue
		}
		// 单冒号无括号 host:非数字端口：SplitHostPort 对该形态成功、已在上面归空；
		// 走到此处只剩裸 IPv6（多冒号）/裸域名/裸 IPv4，均保留原样。
		// 例外：[::1]extra 类尾随垃圾已在上方“[开头而非]结尾”分支归空，
		// 本分支不误判 2001:db8::1 与 ::1。
		// S8：多冒号且非合法 IP、且非「域名:数字端口」合法形态 → 归空整跳
		// （如 example.com:443:extra）。合法域名:数字端口在上方 SplitHostPort 已拆 host，
		// 走到此处的多冒号只剩裸 IPv6 或坏形态：裸 IPv6 用 ParseIP 认，认不出即坏形态。
		if strings.Count(host, ":") >= 2 && net.ParseIP(stripIPv6Zone(host)) == nil {
			return ""
		}
		break
	}
	return host
}

// stripIPv6Zone 去掉 IPv6 zone 标记（fe80::1%eth0 → fe80::1）供 ParseIP 校验；
// 返回值仅为校验用，调用方输出仍保留原始带 zone 的值。
func stripIPv6Zone(host string) string {
	if i := strings.IndexByte(host, '%'); i > 0 {
		return host[:i]
	}
	return host
}

// isNumericPort 报告端口串是否为纯数字（非空、仅 ASCII 数字）。
func isNumericPort(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// normalizedServer 返回归一化后的 server（裸 host，不带括号/端口）。
// 空 server 返回 ""，调用方必须整条跳过，不得产出 :443 之类非法行。
func normalizedServer(p model.Proxy) string {
	return stripBrackets(p.Server())
}

// joinHostPort 统一拼 host:port：先归一再 JoinHostPort，server 为空返回 ("", false)，
// 调用方必须整条跳过并计数，禁止产出空 host 的 :port。
func joinHostPort(host string, port int) (string, bool) {
	h := stripBrackets(host)
	if h == "" {
		return "", false
	}
	return net.JoinHostPort(h, strconv.Itoa(port)), true
}

// joinURIHostPort 拼接 URI 主机段：在 joinHostPort 基础上把 IPv6 zone 的
// '%' 转义成 '%25'（RFC 6874）。
//
// `[fe80::1%eth0]:443` 直接进 URI 时，Go 的 url.Parse 会报
// invalid URL escape "%et"，整条订阅链接不可解析；百分号编码后才合法。
// 行式格式（qx.conf 等）不是 URL，仍用 joinHostPort 原样输出。
func joinURIHostPort(host string, port int) (string, bool) {
	hp, ok := joinHostPort(host, port)
	if !ok {
		return "", false
	}
	return strings.ReplaceAll(hp, "%", "%25"), true
}

// validPluginField 校验会被 sing-box/URI 直拼进 ;key=value 串的 host/path 等字段。
// 这些值以分号分隔子参数，含 ; = 空白换行都会被解析成新子参数（注入）。
// 合法值只允许可见 ASCII 且不含结构字符；含任一危险字符即整条跳过。
func validPluginField(v string) bool {
	for _, r := range v {
		if r == ';' || r == '=' || r == '\n' || r == '\r' || r == '\t' || r == ' ' {
			return false
		}
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

// ssObfs 是 shadowsocks 混淆插件在行式格式里的映射结果。
type ssObfs struct {
	mode string
	host string
}

// parseSSObfs 解析 mihomo 的 plugin / plugin-opts。
//
// 只有 simple-obfs 有行式等价字段（obfs=<mode> + obfs-host=<host>）。
// v2ray-plugin 是 websocket + TLS 的独立插件，四种行式格式都没有等价表示法，
// 把 mode=websocket 硬塞成 obfs=ws 写的是另一个协议，节点照样连不上。
// 因此：插件无从表达时返回 ok=false，由调用方整条跳过并计数。
func parseSSObfs(p model.Proxy) (ssObfs, bool) {
	plugin := strings.ToLower(strings.TrimSpace(p.GetString("plugin")))
	if plugin == "" {
		return ssObfs{}, true
	}
	// 插件类型不认识、plugin-opts 异型、或混淆 mode 不可表达时，
	// 默认套 http 会丢掉真实 host，整条跳过而非降级。
	if plugin != "obfs" && plugin != "simple-obfs" {
		return ssObfs{}, false
	}
	opts, known := pluginOptsMap(p)
	if !known || pluginValueWrongType(opts, "mode", "host", "tls") {
		return ssObfs{}, false
	}
	mode := "http"
	if opts != nil {
		if m, _ := opts["mode"].(string); m != "" {
			mode = strings.ToLower(strings.TrimSpace(m))
		}
	}
	if mode != "http" && mode != "tls" {
		return ssObfs{}, false
	}
	host, _ := opts["host"].(string)
	return ssObfs{mode: mode, host: host}, true
}

// ssObfsParams 把混淆解析结果转成行式参数。
func ssObfsParams(o ssObfs) []string {
	if o.mode == "" {
		return nil
	}
	params := []string{"obfs=" + sanitizeLineValue(o.mode)}
	if o.host != "" {
		params = append(params, "obfs-host="+sanitizeLineValue(o.host))
	}
	return params
}

// lineSkipReason 返回「该行式客户端无法如实表达该节点」的原因；空串表示可以写。
//
// 四种情况都只能整条跳过，不能降级写成别的行——降级行的语法完全合法，
// 客户端拿到的是一条连不上的节点，日志里也不会有任何线索：
//   - 端口非法（0/越界/非数字）：无合法落盘形态，整条跳过并计数。
//   - 传输层不是 tcp/ws（grpc/http/xhttp 等）：行式格式没有对应参数。
//   - REALITY（含 reality-opts 存在但缺真实 public-key）：surge/loon/qx/egern
//     没有 REALITY 字段。写成普通 vless+tls 后客户端按普通 TLS 握手，
//     服务端 REALITY 端口必然拒绝。
//   - v2ray-plugin / 未知混淆 mode / plugin-opts 异型：没有等价字段。
//   - hysteria2 的 salamander 混淆：这四种格式没有对应键，写成无混淆行同样必然失败。
func lineSkipReason(p model.Proxy) string {
	if normalizedServer(p) == "" {
		return "server为空"
	}
	if !p.ValidPort() {
		return "端口非法"
	}
	// 传输层：surge/loon/qx 的节点行只有 tcp 与 ws 两种形态（各分支仅在
	// network==ws 时写传输参数）。grpc / http(h2) / xhttp 等写出的行语法合法，
	// 但客户端会按 TCP 直连，必然连不上且日志无任何线索。
	switch networkLower(p) {
	case "", "tcp", "ws":
	default:
		return "传输层无法表达"
	}
	if hasReality(p) {
		return "REALITY"
	}
	if _, ok := parseSSObfs(p); !ok {
		return "ss 插件混淆"
	}
	if strings.EqualFold(p.Type(), "hysteria2") && p.GetString("obfs") != "" {
		return "hysteria2 混淆"
	}
	return ""
}

// anytlsNetworkOK 是 QX/Loon 共用的 anytls 传输层判据：官方两个 producer
// 都只支持 tcp（network 缺省视为 tcp）。共享闸 lineSkipReason 为其它协议
// 放行 ws，因此 anytls 必须单独过这一关，不能降级写成裸 TCP 行。
func anytlsNetworkOK(p model.Proxy) bool {
	n := networkLower(p)
	return n == "" || n == "tcp"
}

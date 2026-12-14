// Package producer 把规范化节点转换成各客户端平台的配置格式。
//
// 注册表的键名与官方 producers/index.js 的别名表保持一致，包括大小写变体，
// 这样上游传来的 target 参数（如 mihomo / ClashMeta / clash.meta）都能命中。
package producer

import (
	"fmt"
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
	replacer := strings.NewReplacer(
		"%", "%25", // 与 sanitizeLineValue 同序：先转义 % 本身，避免碰撞
		"\r\n", " ",
		"\n", " ",
		"\r", " ",
		",", "%2C", // 逗号是参数分隔符，名称里也不能留
		"=", "＝", // 全角等号：语义等价、不破坏 `名称 = 值` 的切分
	)
	return replacer.Replace(name)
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
	replacer := strings.NewReplacer(
		"%", "%25", // 必须放在最前：先转义 % 本身，避免后续替换串被二次解码
		"\r\n", " ",
		"\n", " ",
		"\r", "",
		",", "%2C",
		"\t", "%09", // tab 在部分客户端被当作参数分隔符，一并转义
	)
	return replacer.Replace(v)
}

// hasReality 报告节点是否携带 REALITY 凭证（解析层落成 reality-opts）。
func hasReality(p model.Proxy) bool {
	if strings.EqualFold(p.GetString("security"), "reality") {
		return true
	}
	ro, ok := p.Get("reality-opts").(map[string]any)
	if !ok {
		return false
	}
	pbk, _ := ro["public-key"].(string)
	sid, _ := ro["short-id"].(string)
	return pbk != "" || sid != ""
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
	plugin := strings.ToLower(p.GetString("plugin"))
	if plugin == "" {
		return ssObfs{}, true
	}
	if plugin != "obfs" && plugin != "simple-obfs" {
		return ssObfs{}, false
	}
	opts, _ := p.Get("plugin-opts").(map[string]any)
	mode := "http"
	if opts != nil {
		if m, _ := opts["mode"].(string); m != "" {
			mode = strings.ToLower(m)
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
// 三种情况都只能整条跳过，不能降级写成别的行——降级行的语法完全合法，
// 客户端拿到的是一条连不上的节点，日志里也不会有任何线索：
//   - REALITY：surge/loon/qx/egern 没有 REALITY 字段。写成普通 vless+tls 后
//     客户端按普通 TLS 握手，服务端 REALITY 端口必然拒绝。
//   - v2ray-plugin / 未知混淆 mode：没有等价字段。
//   - hysteria2 的 salamander 混淆：这四种格式没有对应键，写成无混淆行同样必然失败。
func lineSkipReason(p model.Proxy) string {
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

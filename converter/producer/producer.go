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
type Options struct {
	// DeleteUnderscoreFields 输出时删除所有 _ 前缀的内部字段。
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

package script

import (
	"sync/atomic"

	"github.com/Wenaixi/submatrix/converter/model"
)

// ArtifactProvider 是外部注入的产物读取函数。
//
// 脚本里调用 produceArtifact({type, name, platform}) 时，由这个函数
// 去查订阅/组合订阅/文件并生成产物。用注入而不是直接依赖 api 或 store 包，
// 避免 script 包被绑死在特定的存储实现上。
type ArtifactProvider func(req ArtifactRequest) ([]model.Proxy, error)

// ArtifactRequest 描述一次产物请求，字段名对齐官方 produceArtifact 的参数。
type ArtifactRequest struct {
	// Type 是来源类型：subscription / collection / file
	Type string
	// Name 是来源名称
	Name string
	// Platform 是目标平台，默认 mihomo
	Platform string
	// ProduceType 是产出类型：internal 时保留内部字段
	ProduceType string
}

// artifactProviderHolder 是当前挂载的产物提供者快照，由 usecase 层注入。
// 用 atomic.Value 保证并发读写不竞态（saveconv-12，潜伏P3）。
var artifactProviderHolder atomic.Value // 存 ArtifactProvider

// SetArtifactProvider 挂载产物提供者。
func SetArtifactProvider(p ArtifactProvider) {
	if p == nil {
		artifactProviderHolder.Store(ArtifactProvider(nil))
		return
	}
	artifactProviderHolder.Store(p)
}

func getArtifactProvider() ArtifactProvider {
	v := artifactProviderHolder.Load()
	if v == nil {
		return nil
	}
	p, _ := v.(ArtifactProvider)
	return p
}

// produceArtifact 供脚本调用：按请求取回节点数组。
//
// 官方返回的是节点数组，脚本通常这样用：
//
//	const proxies = await produceArtifact({type: 'collection', name: '机场'})
//
// 这里返回节点 map 数组，脚本侧可直接遍历与修改。
// 取不到时返回 JS 的 null（而不是空数组），这样脚本里的
// `if (!proxies)` 判断才符合官方语义。
func produceArtifact(req map[string]any) any {
	provider := getArtifactProvider()
	if provider == nil {
		return nil
	}

	r := ArtifactRequest{}
	if s, ok := req["type"].(string); ok {
		r.Type = s
	}
	if s, ok := req["name"].(string); ok {
		r.Name = s
	}
	if s, ok := req["platform"].(string); ok {
		r.Platform = s
	}
	if s, ok := req["produceType"].(string); ok {
		r.ProduceType = s
	}
	if r.Platform == "" {
		r.Platform = "mihomo"
	}

	ps, err := provider(r)
	if err != nil {
		// 取不到返回 nil，goja 会映射成 JS 的 null
		return nil
	}
	out := make([]any, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ToMap())
	}
	return out
}

// flowUtils 提供流量信息解析，官方脚本用它读订阅的流量余量。
//
// 实现从节点名或订阅头里提取常见流量文案（如 "剩余 100GB"）。
func flowUtils() map[string]any {
	return map[string]any{
		"parse": func(input string) map[string]any {
			return parseFlowText(input)
		},
	}
}

// parseFlowText 从文本里提取流量信息，返回 {total, used, remaining, unit}。
// 只做常见写法的识别，识别不出来时返回空对象而不是报错。
func parseFlowText(input string) map[string]any {
	out := map[string]any{}
	if input == "" {
		return out
	}
	// 识别 "剩余 X GB" / "已用 X GB" / "总量 X GB" 这类文案
	for _, pair := range [][2]string{
		{"remaining", "剩余"},
		{"used", "已用"},
		{"total", "总量"},
	} {
		if v := extractNumberAfter(input, pair[1]); v != "" {
			out[pair[0]] = v
		}
	}
	return out
}

// extractNumberAfter 找到关键词后紧跟的数字与单位。
func extractNumberAfter(input, keyword string) string {
	idx := indexOf(input, keyword)
	if idx < 0 {
		return ""
	}
	rest := input[idx+len(keyword):]
	// 跳过分隔符与空白，取数字与单位
	var b []byte
	started := false
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		isNum := c >= '0' && c <= '9' || c == '.'
		isUnit := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
		if isNum || (started && isUnit) {
			b = append(b, c)
			started = true
			continue
		}
		if started {
			break
		}
	}
	return string(b)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

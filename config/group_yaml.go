package config

import (
	"fmt"

	"github.com/goccy/go-yaml"
)

// StripNilGroupTristateKeys 从已序列化的配置中删除三态字段为 nil 的组键。
//
// NameBlocks 与 FilterProtocols 的字段 tag 不带 omitempty 时，goccy 会把 nil
// 切片写成 `[]`，重载后变成非 nil 空切片，静默冲掉默认继承（name-blocks 的
// 默认块列表、filter-protocols 的默认 [http]）。本函数按 groups 的源字段
// 是否为 nil 决定删键还是保留：nil 删键，显式空与自定义原样保留。
// 没有任何 nil 字段时直接返回原入参切片，不解析、不重排。
// 需要走探针时严格核对：groups 必须是等长切片、每项必须是 map，任何异常都
// 返回错误（fail-closed），由调用方决定中止保存。
func StripNilGroupTristateKeys(marshaled []byte, groups []GroupConfig) ([]byte, error) {
	hasNil := false
	for _, g := range groups {
		if g.NameBlocks == nil || g.FilterProtocols == nil {
			hasNil = true
			break
		}
	}
	if !hasNil {
		return marshaled, nil
	}
	var probe map[string]any
	if err := yaml.Unmarshal(marshaled, &probe); err != nil {
		return nil, err
	}
	rawGroups, ok := probe["groups"].([]any)
	if !ok || len(rawGroups) != len(groups) {
		return nil, fmt.Errorf("序列化探针与组数不符（探针=%v 组数=%d），已中止保存", len(rawGroups), len(groups))
	}
	for i, raw := range rawGroups {
		if _, ok := raw.(map[string]any); !ok {
			return nil, fmt.Errorf("序列化探针第 %d 组不是 map，已中止保存", i)
		}
	}
	for i, g := range groups {
		m := rawGroups[i].(map[string]any)
		if g.NameBlocks == nil {
			delete(m, "name-blocks")
		}
		if g.FilterProtocols == nil {
			delete(m, "filter-protocols")
		}
	}
	probe["groups"] = rawGroups
	return yaml.Marshal(probe)
}

// Package model 定义 Sub-Store 的规范化节点模型。
//
// 设计要点：节点字段集合以 mihomo 口径为基准，同时必须能无损透传未知字段，
// 因为官方 Sub-Store 的输入解析器会把源平台（Surge / Loon / QX 等）的专有字段
// 原样带进内部结构，再由输出生产者决定丢弃还是改写。丢掉未知字段会导致
// 「读进来再吐出去」的往返过程失真。
package model

import (
	"fmt"
	"math"
	"strings"
)

// Proxy 是一个规范化后的代理节点。
// 底层用 map 保存全部字段，保证未知字段透传；常用字段通过访问器读写。
type Proxy struct {
	data map[string]any
}

// Normalize 把原始 map 转成 Proxy，并补齐最小必要字段。
// 传入的 map 不会被改写（会做一次浅拷贝）。
func Normalize(raw map[string]any) Proxy {
	data := make(map[string]any, len(raw)+1)
	for k, v := range raw {
		data[k] = v
	}
	p := Proxy{data: data}
	if p.Name() == "" {
		if srv := p.Server(); srv != "" {
			p.data["name"] = fmt.Sprintf("%s:%d", srv, p.Port())
		} else {
			p.data["name"] = "未命名节点"
		}
	}
	return p
}

// Name 返回节点名。
func (p Proxy) Name() string { return p.str("name") }

// Type 返回节点协议类型（ss / vmess / vless / trojan / hysteria2 等）。
func (p Proxy) Type() string { return p.str("type") }

// Server 返回节点地址。
func (p Proxy) Server() string { return p.str("server") }

// Port 返回节点端口，兼容 int / float64 / string 三种来源写法。
func (p Proxy) Port() int { return p.int("port") }

// ValidPort 报告端口是否落在合法范围 1-65535。
// Port() 对溢出、非数字、负值一律收敛成 0 或越界值，无法从返回值本身
// 区分「缺失」与「非法」，因此所有落盘路径必须先过这道闸再写出，
// 避免 0 端口或越界端口生成非法配置。
func (p Proxy) ValidPort() bool {
	port := p.Port()
	return port >= 1 && port <= 65535
}

// Set 写入一个字段。
func (p Proxy) Set(key string, v any) { p.data[key] = v }

// Get 读取一个字段的原始值。
func (p Proxy) Get(key string) any { return p.data[key] }

// GetString 读取字符串字段。
func (p Proxy) GetString(key string) string { return p.str(key) }

// ToMap 返回底层字段的浅拷贝，供输出生产者使用。
func (p Proxy) ToMap() map[string]any {
	out := make(map[string]any, len(p.data))
	for k, v := range p.data {
		out[k] = v
	}
	return out
}

// Delete 删除一个字段。
func (p Proxy) Delete(key string) { delete(p.data, key) }

// Clone 深拷贝基础字段（值类型字段按值复制，嵌套 map/slice 共享引用）。
// 用于算子管线中避免误改上游节点。
func (p Proxy) Clone() Proxy {
	return Normalize(p.ToMap())
}

func (p Proxy) str(key string) string {
	switch v := p.data[key].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

// int 读取整数，兼容各种解码器产出的数字类型。
//
// 为什么必须覆盖这么多种：本包原先只用 yaml.v3，它把 YAML 整数解码为 int；
// 而 goccy/go-yaml 解码为 uint64。若只认 int，同一份 YAML 换库后会静默
// 得到 0（节点 port 变成 0，下游生成非法配置），且不报任何错误。
// JSON 解码器产出 float64，其它场景还可能遇到 int32 / uint32，
// 统一在此收口，避免每个调用点各自断言。
func (p Proxy) int(key string) int {
	switch v := p.data[key].(type) {
	case int:
		return v
	case int8:
		return int(v)
	case int16:
		return int(v)
	case int32:
		return int(v)
	case int64:
		return int(v)
	case uint:
		return int(v)
	case uint8:
		return int(v)
	case uint16:
		return int(v)
	case uint32:
		return int(v)
	case uint64:
		// 大值先判上界再转换：int(v) 对超过 MaxInt 的 uint64 会静默回绕成负数。
		// goccy 把 YAML 裸数字解成 uint64，所以这条路径是真实可触达的。
		if v > math.MaxInt {
			return 0
		}
		return int(v)
	case float32:
		return int(v)
	case float64:
		return int(v)
	case string:
		return atoiSafe(v)
	default:
		return 0
	}
}

func atoiSafe(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	// 累加前检查上界。此前没有任何范围判断，Go 的整数溢出是静默回绕：
	// 端口写成 "9999999999999999999" 会变成一个负数或任意值，
	// 下游据此生成非法配置，且全程不报错。端口合法范围本就很小，
	// 这里用 math.MaxInt/10 做保守的前置判断即可。
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		d := int(r - '0')
		if n > (math.MaxInt-d)/10 {
			return 0 // 溢出，按无效输入处理（端口为 0 会在下游被拒）
		}
		n = n*10 + d
	}
	return n
}

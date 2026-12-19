// Package model 定义 Sub-Store 的规范化节点模型。
//
// 设计要点：节点字段集合以 mihomo 口径为基准，同时必须能无损透传未知字段，
// 因为官方 Sub-Store 的输入解析器会把源平台（Surge / Loon / QX 等）的专有字段
// 原样带进内部结构，再由输出生产者决定丢弃还是改写。丢掉未知字段会导致
// 「读进来再吐出去」的往返过程失真。
package model

import (
	"fmt"

	"github.com/Wenaixi/submatrix/utils"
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
// 非法端口返回 0：范围与回绕判定统一由 ParsePort 收口。
func (p Proxy) Port() int {
	n, _ := ParsePort(p.data["port"])
	return n
}

// ValidPort 报告端口是否落在合法范围 1-65535。
// Port() 对溢出、非数字、负值一律收敛成 0 或越界值，无法从返回值本身
// 区分「缺失」与「非法」，因此所有落盘路径必须先过这道闸再写出，
// 避免 0 端口或越界端口生成非法配置。
func (p Proxy) ValidPort() bool {
	_, ok := ParsePort(p.data["port"])
	return ok
}

// ParsePort 是端口解析与合法性校验的唯一真源（1-65535）。
// 实现下沉到 utils.ParsePort，与 proxy/parse 共用同一套：
// 数值范围、浮点整值、字符串纯数字与 32 位窄化回绕都在那里判定。
func ParsePort(v any) (int, bool) { return utils.ParsePort(v) }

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

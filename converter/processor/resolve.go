package processor

import (
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Wenaixi/submatrix/converter/model"
)

// Resolver 是可注入的域名解析函数，便于测试时替换为桩。
// 生产环境用系统解析器；若配置了 DoH 可自行替换实现。
type Resolver func(host string) ([]string, error)

// DefaultResolver 用系统解析器把域名解析为 IPv4/IPv6 地址列表。
func DefaultResolver(host string) ([]string, error) {
	return net.LookupHost(host)
}

// resolveDomainDefault 是算子注册表里使用的默认实现。
func resolveDomainDefault(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	return ResolveDomain(ps, args, DefaultResolver)
}

// ResolveDomain 把节点里的域名解析为 IP。
//
// 语义与官方一致：原域名写入 _domain 字段，server 改写为解析出的 IP；
// 解析出多个 IP 时按官方做法裂变成多个节点。只处理 server 是域名的节点，
// 已经是 IP 的节点原样返回；解析失败时保留原节点，绝不丢数据。
//
// 解析函数通过参数注入，便于测试替换为桩而不打真实 DNS。
func ResolveDomain(ps []model.Proxy, args map[string]any, resolve Resolver) ([]model.Proxy, error) {
	if resolve == nil {
		resolve = DefaultResolver
	}
	disableIPv6 := argBool(args, "disable-ipv6") || argBool(args, "ipv4-only")
	concurrent := argInt(args, "concurrent", 8)
	if concurrent <= 0 {
		concurrent = 8
	}

	out := make([]model.Proxy, 0, len(ps))
	// 先按序并发解析，再按原始顺序组装结果，保证输出顺序稳定
	type result struct {
		proxies []model.Proxy
		err     error
	}
	results := make([]result, len(ps))

	sem := make(chan struct{}, concurrent)
	var wg sync.WaitGroup
	for i, p := range ps {
		server := p.Server()
		if isIP(server) || server == "" {
			results[i] = result{proxies: []model.Proxy{p}}
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, p model.Proxy, server string) {
			defer wg.Done()
			defer func() { <-sem }()
			ips, err := resolveWithTimeout(resolve, server)
			if err != nil || len(ips) == 0 {
				// 解析失败保持原节点，不丢数据
				results[i] = result{proxies: []model.Proxy{p}}
				return
			}
			var out []model.Proxy
			for _, ip := range ips {
				if disableIPv6 && isIPv6Addr(ip) {
					continue
				}
				c := p.Clone()
				c.Set("_domain", server)
				c.Set("server", ip)
				out = append(out, c)
			}
			if len(out) == 0 {
				out = []model.Proxy{p}
			}
			results[i] = result{proxies: out}
		}(i, p, server)
	}
	wg.Wait()

	for _, r := range results {
		out = append(out, r.proxies...)
	}
	return out, nil
}

// resolveWithTimeout 在 5 秒上限内等待解析结果。
//
// 已知局限：net.LookupHost 不接受 context，取消不了底层查询，
// 因此超时返回后那个 goroutine 仍会跑到系统 DNS 自己返回为止。
// 这里用缓冲 1 的 channel 保证它写完就退出，不会永久阻塞；
// 真正的并发上限由调用方的 sem（默认 8）承担——超时的查询占用配额，
// 但数量被封顶，不会无限累积。
func resolveWithTimeout(resolve Resolver, host string) ([]string, error) {
	type res struct {
		ips []string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		ips, err := resolve(host)
		ch <- res{ips, err}
	}()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.ips, r.err
	case <-timer.C:
		return nil, fmt.Errorf("解析 %s 超时", host)
	}
}

func isIP(s string) bool { return net.ParseIP(s) != nil }

func isIPv6Addr(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() == nil
}

// argInt 从算子参数里读一个整数，缺失或类型不对时返回默认值。
//
// 字符串分支只扫一次并检查错误：此前写成「先 Sscanf 到 new(int) 只验格式，
// 再第二次 Sscanf 到 out 却不查 err」，第二次失败时 out 保持零值返回 0。
// 当前唯一调用方 concurrent 有 `<=0 则取 8` 的兜底掩盖了它，
// 但那是调用方的防御，不该依赖——工具函数自己必须正确。
func argInt(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		var out int
		if _, err := fmt.Sscanf(v, "%d", &out); err == nil {
			return out
		}
	}
	return def
}

package check

import (
	"context"
	"net"
	"strings"
	"time"
)

// isForbiddenDialTarget 判断测活拨号目标是否属于「本机/内网/链路本地」。
//
// 为什么需要它：拨号目标来自节点数据的 server 字段，节点列表由外部订阅源提供，
// 是不可信数据。没有这道拦截时，一个恶意订阅源返回
// 「server=127.0.0.1:6379 / 10.x.x.x:5432 / 192.168.x.x:22」的节点列表，
// 就能借检测流程做内网端口扫描——检测结果里的「存活/超时」即扫描输出。
//
// 与 proxy/fetch.go 的 guardDialer 口径保持一致：两边都拦，
// 避免「拉取拦了、连接没拦」这种半截防护。
//
// 域名会做一次 DNS 解析再判定，以挡住 127.0.0.1.nip.io 这类
// 「文本上不是 IP、解析后是回环」的绕过。解析失败按允许处理（放行），
// 因为此时连接必然失败，不会造成信息泄漏；宁可让节点自然判失败，
// 也不要在 DNS 抖动时把正常节点误杀。
func isForbiddenDialTarget(host string) bool {
	host = strings.TrimSpace(host)
	host = strings.Trim(host, "[]") // IPv6 字面量形如 [::1]
	if host == "" {
		return true
	}

	// 字面 IP：直接判定，无需 DNS
	if ip := net.ParseIP(host); ip != nil {
		return isDangerousIP(ip)
	}

	// 裸主机名（不含点）视为本机别名，如 localhost、mypc
	if !strings.Contains(host, ".") {
		return true
	}

	// 域名：解析后判定。这里给 2 秒上限，避免 DNS 慢导致测活整体变慢。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		// 解析失败 = 连接必然失败，放行让节点自己判死
		return false
	}
	for _, a := range addrs {
		if isDangerousIP(a.IP) {
			return true
		}
	}
	return false
}

// isDangerousIP 判断单个 IP 是否属于不应被拨号的目标范围。
func isDangerousIP(ip net.IP) bool {
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return true
	}
	// 云元数据地址 169.254.169.254 已落在 LinkLocal 段内，上面的判断覆盖到了。
	return false
}

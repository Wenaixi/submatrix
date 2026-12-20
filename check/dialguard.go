package check

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// dialTargetDialer 是拨号守卫需要的内层能力，与 mihomo 的 C.Dialer 同形
// （proxy_dialer.go 里有对 C.Dialer 的静态断言）。抽成最小接口便于测试替身。
type dialTargetDialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	ListenPacket(ctx context.Context, network, address string, rAddrPort netip.AddrPort) (net.PacketConn, error)
}

// guardedDialer 是真正拨号点的私网守卫：解析一次、校验、随后只拨校验过的 IP。
//
// 为什么必须下沉到这里：CreateClient 的预检用 net.DefaultResolver 解析一次，
// 而 mihomo 拨号时（直连或经组前置代理）还会再解析一次，两次之间是 DNS
// rebinding 窗口，allow-private-targets 的拦截可被绕过。预检只保留为快速失败，
// 真正的钉扎在本类型：校验与连接用的是同一份解析结果，域名不再交给内层
// （尤其代理）二次解析。
type guardedDialer struct {
	inner  dialTargetDialer
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

// allowPrivateDialTargets 与预检同一口径：配置缺失按不允许处理。
func allowPrivateDialTargets() bool {
	return config.GlobalConfig != nil && config.GlobalConfig.AllowPrivateTargets
}

// lookupHostAddrs 解析域名。守卫通过 lookup 字段调用它，测试可注入替身。
func lookupHostAddrs(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// DialContext 解析一次目标，校验通过后只对解析出的 IP 拨号。
// 内层可能是直连，也可能是组前置代理：两者拿到的都是 IP，不再自行解析。
func (d *guardedDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}

	// 显式允许私网目标时保持原样透传：没有需要防的 rebinding 策略，
	// 且内网域名可能只有代理侧能解析，改写会把可用配置改坏。
	if allowPrivateDialTargets() {
		return d.inner.DialContext(ctx, network, address)
	}

	ips, err := d.resolveDialHost(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("拒绝拨号 %s：无法确认目标地址：%w", address, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("拒绝拨号 %s：未解析出任何地址", address)
	}
	// 任一解析结果落进内网即整体拒绝：DNS 轮询/多 A 记录不能成为混入私网的通道。
	for _, ip := range ips {
		if isDangerousIP(net.IP(ip.AsSlice())) {
			return nil, fmt.Errorf("拒绝连接到本机/内网地址: %s（如属自建内网节点请开启 allow-private-targets）", ip)
		}
	}

	// 多地址并行竞速：任一成功即可用，其余立即取消。所有地址都来自上面
	// 同一份校验结果，竞速不改变安全语义。顺序尝试会让首个黑洞地址吞掉
	// 整个 ctx 预算，双栈节点在某一族不可达时会从「可用」变成「超时判死」，
	// 与 mihomo 原生 parallelDialContext 的行为不一致。
	type dialOutcome struct {
		conn net.Conn
		err  error
	}
	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	outcomes := make(chan dialOutcome, len(ips))
	for _, ip := range ips {
		go func(ip netip.Addr) {
			conn, dialErr := d.inner.DialContext(dialCtx, network, net.JoinHostPort(ip.String(), port))
			outcomes <- dialOutcome{conn: conn, err: dialErr}
		}(ip)
	}

	var lastErr error
	remaining := len(ips)
	for remaining > 0 {
		out := <-outcomes
		remaining--
		if out.err == nil {
			cancel()
			// 取消后收齐剩余结果：迟到的成功连接必须关闭，否则会泄漏。
			for ; remaining > 0; remaining-- {
				if late := <-outcomes; late.err == nil && late.conn != nil {
					late.conn.Close()
				}
			}
			return out.conn, nil
		}
		lastErr = out.err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("目标 %s 无可用地址", address)
	}
	return nil, lastErr
}

// resolveDialHost 把拨号目标解析成 IP 列表：字面 IP 直接返回，
// 裸主机名按本机别名拒绝（与 isForbiddenDialTarget 同口径），其余走 lookup。
func (d *guardedDialer) resolveDialHost(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip := net.ParseIP(host); ip != nil {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return nil, fmt.Errorf("无法解析 IP 字面量 %q", host)
		}
		return []netip.Addr{addr.Unmap()}, nil
	}
	if !strings.Contains(host, ".") {
		return nil, fmt.Errorf("裸主机名 %q 按本机别名处理", host)
	}
	lookup := d.lookup
	if lookup == nil {
		lookup = lookupHostAddrs
	}
	return lookup(ctx, host)
}

// ListenPacket 校验 mihomo 已解析好的远端地址后再打开 UDP 套接字。
// 与 DialContext 同一理由：这里的 rAddrPort 就是真正要发包的地址，
// 不能只信更早的预检。
func (d *guardedDialer) ListenPacket(ctx context.Context, network, address string, rAddrPort netip.AddrPort) (net.PacketConn, error) {
	if !allowPrivateDialTargets() {
		if !rAddrPort.IsValid() {
			return nil, fmt.Errorf("拒绝打开 UDP 套接字：缺少已解析的远端地址")
		}
		if isDangerousIP(net.IP(rAddrPort.Addr().AsSlice())) {
			return nil, fmt.Errorf("拒绝连接到本机/内网地址: %s（如属自建内网节点请开启 allow-private-targets）", rAddrPort)
		}
	}
	return d.inner.ListenPacket(ctx, network, address, rAddrPort)
}

// directDialer 是未配置组代理时的内层拨号器：普通直连，UDP 走本地套接字。
type directDialer struct {
	dialer net.Dialer
}

func (d *directDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dialer.DialContext(ctx, network, address)
}

func (d *directDialer) ListenPacket(ctx context.Context, network, address string, _ netip.AddrPort) (net.PacketConn, error) {
	var lc net.ListenConfig
	return lc.ListenPacket(ctx, network, address)
}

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
//
// 用 utils.IsInternalIP 作为唯一口径：此前这里各自写了一遍 IsPrivate 判断，
// 而 Go 的 IsPrivate 不含 100.64.0.0/10（CGNAT），导致该段可被拨号。
func isDangerousIP(ip net.IP) bool {
	return utils.IsInternalIP(ip)
}

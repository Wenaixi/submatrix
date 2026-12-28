package check

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"golang.org/x/net/proxy"
)

// GroupProxyDialer 支持 HTTP(CONNECT) 与 SOCKS5 协议的组级前置代理拨号器
type GroupProxyDialer struct {
	proxyURL *url.URL
}

// NewGroupProxyDialer 解析代理地址字符串并构造 GroupProxyDialer。
//
// 只接受 http / socks5 / socks5h。https 代理必须先与代理建立 TLS 再发 CONNECT，
// 当前实现只会明文 TCP + 明文 CONNECT；静默按明文处理会把 Proxy-Authorization
// 直接暴露在链路上，且对 TLS 监听必然握手失败，因此在此显式拒绝。
func NewGroupProxyDialer(rawURL string) (*GroupProxyDialer, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("empty proxy URL")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "http://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy URL: %w", err)
	}
	switch scheme := strings.ToLower(u.Scheme); scheme {
	case "http", "socks5", "socks5h":
	case "https":
		return nil, fmt.Errorf("https 组代理尚未支持：当前只会明文 HTTP CONNECT，拒绝明文发送代理凭据")
	default:
		return nil, fmt.Errorf("不支持的组代理协议 %q（支持 http / socks5 / socks5h）", u.Scheme)
	}
	return &GroupProxyDialer{proxyURL: u}, nil
}

// completeProxyAddr 补全代理地址的缺省端口。
// IPv6 字面量（[::1]）本身含冒号，不能用 strings.Contains(addr, ":") 判断
// 「已有端口」：旧实现对 [::1] 不补端口，DialContext 直接得到
// missing port in address，整组节点拨号失败（CC-08）。
func completeProxyAddr(proxyAddr, scheme string) string {
	host, port, err := net.SplitHostPort(proxyAddr)
	if err != nil {
		host, port = strings.Trim(proxyAddr, "[]"), ""
	}
	if port == "" {
		if scheme == "socks5" || scheme == "socks5h" {
			port = "1080"
		} else {
			port = "8080"
		}
	}
	return net.JoinHostPort(host, port)
}

// DialContext 通过指定前置代理向目标远程地址发起连接
func (d *GroupProxyDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	scheme := strings.ToLower(d.proxyURL.Scheme)
	proxyAddr := completeProxyAddr(d.proxyURL.Host, scheme)

	var directDialer net.Dialer
	if scheme == "socks5" || scheme == "socks5h" {
		var auth *proxy.Auth
		if d.proxyURL.User != nil {
			auth = &proxy.Auth{
				User:     d.proxyURL.User.Username(),
				Password: "",
			}
			if pass, ok := d.proxyURL.User.Password(); ok {
				auth.Password = pass
			}
		}
		socksDialer, err := proxy.SOCKS5("tcp", proxyAddr, auth, &directDialer)
		if err != nil {
			return nil, err
		}
		if ctxDialer, ok := socksDialer.(proxy.ContextDialer); ok {
			return ctxDialer.DialContext(ctx, network, addr)
		}
		return socksDialer.Dial(network, addr)
	}

	// 默认为 HTTP CONNECT 隧道代理（https 已在构造时显式拒绝，不会走到这里）
	conn, err := directDialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("connect to http proxy %s failed: %w", proxyAddr, err)
	}

	connectReq := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n", addr, addr)
	if d.proxyURL.User != nil {
		user := d.proxyURL.User.Username()
		pass, _ := d.proxyURL.User.Password()
		auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		connectReq += fmt.Sprintf("Proxy-Authorization: Basic %s\r\n", auth)
	}
	connectReq += "User-Agent: SubMatrix/1.0\r\n\r\n"

	// 握手 deadline 取 ctx 截止时间与 10 秒上限的较小值：代理不回包时
	// 不能固定卡满 10 秒（组级默认连接超时只有 8 秒），检测被取消时也要能中断。
	deadline := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	// ctx 取消时关闭连接，让阻塞中的 Write/ReadResponse 立刻返回；
	// 握手成功后 stop 撤销回调，连接交还调用方。（CC-06）
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if _, err := conn.Write([]byte(connectReq)); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write CONNECT request to proxy %s failed: %w", proxyAddr, err)
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	_ = conn.SetDeadline(time.Time{})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read CONNECT response from proxy %s failed: %w", proxyAddr, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("http proxy %s returned status %d %s", proxyAddr, resp.StatusCode, resp.Status)
	}

	return conn, nil
}

// ListenPacket 实现 C.Dialer 接口。
//
// 配了组前置代理时绝不静默直连：hysteria2/tuic 的 QUIC 握手走这里，
// 直接建本地 UDP socket 等于绕过组代理去连节点（CC-01）。
// HTTP CONNECT 只能承载 TCP，明确 fail-closed；
// SOCKS5 的 UDP ASSOCIATE 尚未实现，同样 fail-closed 而不是假装成功。
func (d *GroupProxyDialer) ListenPacket(ctx context.Context, network, addr string, _ netip.AddrPort) (net.PacketConn, error) {
	if d != nil && d.proxyURL != nil {
		scheme := strings.ToLower(d.proxyURL.Scheme)
		if scheme == "socks5" || scheme == "socks5h" {
			// TODO: 实现 SOCKS5 UDP ASSOCIATE 后再放开；当前宁可检测失败也不直连。
			return nil, fmt.Errorf("组代理 %s 暂不支持 UDP 转发（SOCKS5 UDP ASSOCIATE 未实现），拒绝直连", scheme)
		}
		return nil, fmt.Errorf("组代理 %s 不支持 UDP 转发（HTTP CONNECT 只能承载 TCP），拒绝直连", scheme)
	}
	var lc net.ListenConfig
	return lc.ListenPacket(ctx, network, addr)
}

// 接口静态检查
var _ C.Dialer = (*GroupProxyDialer)(nil)
var _ C.Dialer = (*guardedDialer)(nil)

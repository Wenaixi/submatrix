package check

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestNewGroupProxyDialer(t *testing.T) {
	// 测试解析 HTTP
	d, err := NewGroupProxyDialer("http://127.0.0.1:10808")
	if err != nil || d == nil {
		t.Fatalf("failed to create http dialer: %v", err)
	}

	// 测试解析 SOCKS5
	d2, err2 := NewGroupProxyDialer("socks5://user:pass@127.0.0.1:1080")
	if err2 != nil || d2 == nil {
		t.Fatalf("failed to create socks5 dialer: %v", err2)
	}

	// 测试空代理
	_, err3 := NewGroupProxyDialer("")
	if err3 == nil {
		t.Fatalf("expected error on empty proxy URL")
	}
}

func TestGroupProxyDialer_HTTP_CONNECT(t *testing.T) {
	// 启动一个模拟的本地 HTTP CONNECT 代理服务器
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "hijack not supported", http.StatusInternalServerError)
				return
			}
			clientConn, _, err := hijacker.Hijack()
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			_ = clientConn.Close()
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	dialer, err := NewGroupProxyDialer(ts.URL)
	if err != nil {
		t.Fatalf("failed to create dialer: %v", err)
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatalf("failed to dial through proxy: %v", err)
	}
	defer conn.Close()
}

// TestGroupProxyDialerConnectHonorsContext 锁定 CC-06：
// CONNECT 握手必须受 ctx 约束（截止时间优先、取消可中断），不能固定卡满 10 秒。
func TestGroupProxyDialerConnectHonorsContext(t *testing.T) {
	// 只接受连接、从不回包的代理：握手会一直等响应。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	held := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			held <- c // 故意不回包
		}
	}()
	defer func() {
		for {
			select {
			case c := <-held:
				_ = c.Close()
			default:
				return
			}
		}
	}()

	d, err := NewGroupProxyDialer("http://" + ln.Addr().String())
	if err != nil {
		t.Fatalf("dialer: %v", err)
	}

	// 1) ctx 截止时间必须优先于固定的 10 秒上限。
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := d.DialContext(ctx, "tcp", "example.com:443"); err == nil {
		t.Fatal("代理不回包时应失败")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("握手应受 ctx 截止时间约束，实际阻塞 %v", elapsed)
	}

	// 2) 没有截止时间时，取消也必须能中断阻塞中的读。
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel2()
	}()
	start = time.Now()
	if _, err := d.DialContext(ctx2, "tcp", "example.com:443"); err == nil {
		t.Fatal("取消后应失败")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("取消应中断握手，实际阻塞 %v", elapsed)
	}
}

// TestCompleteProxyAddr 锁定 CC-08：IPv6 字面量本身含冒号，
// 不能据此认定已有端口；缺端口时必须补默认端口。
func TestCompleteProxyAddr(t *testing.T) {
	cases := []struct{ in, scheme, want string }{
		{"[::1]", "http", "[::1]:8080"},
		{"[::1]", "socks5", "[::1]:1080"},
		{"[::1]:3128", "http", "[::1]:3128"},
		{"example.com", "http", "example.com:8080"},
		{"example.com:1080", "http", "example.com:1080"},
		{"127.0.0.1", "socks5h", "127.0.0.1:1080"},
	}
	for _, c := range cases {
		if got := completeProxyAddr(c.in, c.scheme); got != c.want {
			t.Fatalf("completeProxyAddr(%q, %q) = %q，期望 %q", c.in, c.scheme, got, c.want)
		}
	}
}

// TestGroupProxyDialerListenPacketFailsClosed 锁定 CC-01：
// 配了组前置代理时，ListenPacket 绝不能静默建本地 UDP socket 直连节点
// （hysteria2/tuic 的 QUIC 握手会走这里，直连等于绕过组代理）。
func TestGroupProxyDialerListenPacketFailsClosed(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:10808", "socks5://127.0.0.1:1080"} {
		d, err := NewGroupProxyDialer(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		pc, err := d.ListenPacket(context.Background(), "udp", "", netip.MustParseAddrPort("1.1.1.1:443"))
		if err == nil {
			_ = pc.Close()
			t.Fatalf("%s: 配了组代理时 ListenPacket 必须 fail-closed，不得静默直连", raw)
		}
	}
}

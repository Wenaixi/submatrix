package check

import (
	"context"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

func TestIsForbiddenDialTargetTable(t *testing.T) {
	cases := []struct {
		name string
		host string
		want bool
	}{
		{"空", "", true},
		{"回环字面", "127.0.0.1", true},
		{"私网10", "10.0.0.5", true},
		{"私网172", "172.16.0.5", true},
		{"私网192", "192.168.1.5", true},
		{"CGNAT", "100.64.0.5", true},
		{"链路本地元数据", "169.254.169.254", true},
		{"未指定", "0.0.0.0", true},
		{"回环v6字面", "::1", true},
		{"回环v6括号", "[::1]", true},
		{"裸主机名", "localhost", true},
		{"公网字面", "8.8.8.8", false},
		{"DNS解析回环", "localhost.", true},
		{"DNS解析失败放行", "nonexistent.invalid.", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isForbiddenDialTarget(tc.host); got != tc.want {
				t.Errorf("isForbiddenDialTarget(%q)=%v，期望 %v", tc.host, got, tc.want)
			}
		})
	}
}

func TestCreateClientDialGuardSwitch(t *testing.T) {
	old := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = old })
	mk := func(server string) map[string]any {
		return map[string]any{"name": "t", "type": "ss", "server": server, "port": 8388, "cipher": "aes-128-gcm", "password": "x"}
	}
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	if c := CreateClient(mk("127.0.0.1"), 500); c != nil {
		c.Close()
		t.Fatal("开关 false 时 server=127.0.0.1 应被拒（nil）")
	}
	config.GlobalConfig = &config.Config{AllowPrivateTargets: true}
	c := CreateClient(mk("127.0.0.1"), 500)
	if c == nil {
		t.Fatal("开关 true 时 server=127.0.0.1 应放行建客户端")
	}
	c.Close()

	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	pc := CreateClient(mk("8.8.8.8"), 500)
	if pc == nil {
		t.Fatal("公网 server 应建客户端成功")
	}
	defer pc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := pc.baseTransport.DialContext(ctx, "tcp", "127.0.0.1:443")
	if err == nil || !strings.Contains(err.Error(), "拒绝连接到本机/内网地址") {
		t.Fatalf("DialContext 层应拒回环，err=%v", err)
	}

	config.GlobalConfig = &config.Config{AllowPrivateTargets: true}
	pc2 := CreateClient(mk("8.8.8.8"), 500)
	if pc2 == nil {
		t.Fatal("公网 server 应建客户端成功（true）")
	}
	defer pc2.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	_, err2 := pc2.baseTransport.DialContext(ctx2, "tcp", "127.0.0.1:443")
	if err2 != nil && strings.Contains(err2.Error(), "拒绝连接到本机/内网地址") {
		t.Fatalf("开关 true 时 DialContext 不应拒回环，err=%v", err2)
	}
}

// recordingDialer 记录内层拨号器实际收到的地址，用于证明守卫只传校验过的 IP。
type recordingDialer struct {
	mu     sync.Mutex
	addrs  []string
	listen netip.AddrPort
}

func (r *recordingDialer) DialContext(_ context.Context, _, address string) (net.Conn, error) {
	r.mu.Lock()
	r.addrs = append(r.addrs, address)
	r.mu.Unlock()
	return stubConn{}, nil
}

func (r *recordingDialer) ListenPacket(_ context.Context, _, _ string, rAddrPort netip.AddrPort) (net.PacketConn, error) {
	r.mu.Lock()
	r.listen = rAddrPort
	r.mu.Unlock()
	return stubPacketConn{}, nil
}

func (r *recordingDialer) addrsSnapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.addrs...)
}

// stubConn / stubPacketConn 是最小接口实现，只为让记录型拨号器返回非 nil 值。
type stubConn struct{}

func (stubConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (stubConn) Write(b []byte) (int, error)      { return len(b), nil }
func (stubConn) Close() error                     { return nil }
func (stubConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (stubConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (stubConn) SetDeadline(time.Time) error      { return nil }
func (stubConn) SetReadDeadline(time.Time) error  { return nil }
func (stubConn) SetWriteDeadline(time.Time) error { return nil }

type stubPacketConn struct{}

func (stubPacketConn) ReadFrom([]byte) (int, net.Addr, error)    { return 0, nil, io.EOF }
func (stubPacketConn) WriteTo(b []byte, _ net.Addr) (int, error) { return len(b), nil }
func (stubPacketConn) Close() error                              { return nil }
func (stubPacketConn) LocalAddr() net.Addr                       { return &net.UDPAddr{} }
func (stubPacketConn) SetDeadline(time.Time) error               { return nil }
func (stubPacketConn) SetReadDeadline(time.Time) error           { return nil }
func (stubPacketConn) SetWriteDeadline(time.Time) error          { return nil }

// TestGuardedDialerPinsResolvedIP 锁定「解析一次、只拨校验过的 IP」：
// 第一次解析给公网、第二次给私网，守卫必须只解析一次并把第一次的 IP 交给内层，
// 绝不把域名交给代理/内层二次解析（否则两次解析之间就是 rebinding 窗口）。
func TestGuardedDialerPinsResolvedIP(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	t.Cleanup(func() { config.GlobalConfig = old })

	lookups := 0
	rec := &recordingDialer{}
	d := &guardedDialer{
		inner: rec,
		lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != "node.example" {
				t.Fatalf("解析的主机名=%q，期望 node.example", host)
			}
			lookups++
			if lookups == 1 {
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	if _, err := d.DialContext(context.Background(), "tcp", "node.example:443"); err != nil {
		t.Fatalf("公网目标应放行: %v", err)
	}
	if lookups != 1 {
		t.Fatalf("解析次数=%d，期望恰 1", lookups)
	}
	if got := rec.addrsSnapshot(); len(got) != 1 || got[0] != "93.184.216.34:443" {
		t.Fatalf("内层拨号地址=%v，期望只拨校验过的 93.184.216.34:443", got)
	}
}

// TestGuardedDialerRejectsPrivateResolution 锁定拨号点的私网拦截：
// 域名字面上不是 IP，但解析结果是内网，必须拒绝且不触达内层拨号器。
func TestGuardedDialerRejectsPrivateResolution(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	t.Cleanup(func() { config.GlobalConfig = old })

	rec := &recordingDialer{}
	d := &guardedDialer{
		inner: rec,
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	if _, err := d.DialContext(context.Background(), "tcp", "rebind.example:443"); err == nil {
		t.Fatal("解析到回环地址必须拒绝")
	}
	if got := rec.addrsSnapshot(); len(got) != 0 {
		t.Fatalf("拒绝后不得触达内层拨号器，实际拨了 %v", got)
	}
}

// TestGuardedDialerRejectsMixedResolution：解析出公网+内网混合时必须整体拒绝（fail-closed）。
func TestGuardedDialerRejectsMixedResolution(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	t.Cleanup(func() { config.GlobalConfig = old })

	d := &guardedDialer{
		inner: &recordingDialer{},
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("10.0.0.5"),
			}, nil
		},
	}
	if _, err := d.DialContext(context.Background(), "tcp", "mixed.example:443"); err == nil {
		t.Fatal("解析结果含内网地址时必须整体拒绝")
	}
}

// TestGuardedDialerAllowPrivatePassesThrough：显式允许私网时不做改写，
// 保留「域名交给内层解析」的原语义（内网域名可能只有代理侧能解析）。
func TestGuardedDialerAllowPrivatePassesThrough(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{AllowPrivateTargets: true}
	t.Cleanup(func() { config.GlobalConfig = old })

	rec := &recordingDialer{}
	d := &guardedDialer{
		inner: rec,
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			t.Fatal("allow-private-targets 开启时不应自行解析")
			return nil, nil
		},
	}
	if _, err := d.DialContext(context.Background(), "tcp", "inner.example:443"); err != nil {
		t.Fatalf("应放行: %v", err)
	}
	if got := rec.addrsSnapshot(); len(got) != 1 || got[0] != "inner.example:443" {
		t.Fatalf("内层地址=%v，期望原样透传", got)
	}
}

// TestGuardedDialerListenPacketValidatesResolvedAddr 锁定 UDP 拨号点：
// mihomo 已把远端解析成 rAddrPort，守卫直接校验它；私网拒绝、公网放行。
func TestGuardedDialerListenPacketValidatesResolvedAddr(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	t.Cleanup(func() { config.GlobalConfig = old })

	rec := &recordingDialer{}
	d := &guardedDialer{inner: rec, lookup: func(context.Context, string) ([]netip.Addr, error) {
		t.Fatal("ListenPacket 不应再次解析")
		return nil, nil
	}}
	if _, err := d.ListenPacket(context.Background(), "udp", "", netip.MustParseAddrPort("10.0.0.5:443")); err == nil {
		t.Fatal("私网 rAddrPort 必须拒绝")
	}
	if rec.listen.IsValid() {
		t.Fatal("拒绝后不得触达内层")
	}
	want := netip.MustParseAddrPort("93.184.216.34:443")
	if _, err := d.ListenPacket(context.Background(), "udp", "", want); err != nil {
		t.Fatalf("公网 rAddrPort 应放行: %v", err)
	}
	if rec.listen != want {
		t.Fatalf("内层收到 rAddrPort=%v，期望 %v", rec.listen, want)
	}
}

// TestGuardedDialerListenPacketThroughGroupProxyFailsClosed：
// 配了组代理时 UDP 没有可用的代理承载，必须报错而不是本地直连（与 CC-01 同一约束）。
func TestGuardedDialerListenPacketThroughGroupProxyFailsClosed(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	t.Cleanup(func() { config.GlobalConfig = old })

	gd, err := NewGroupProxyDialer("http://127.0.0.1:10808")
	if err != nil {
		t.Fatal(err)
	}
	d := &guardedDialer{inner: gd, lookup: lookupHostAddrs}
	if _, err := d.ListenPacket(context.Background(), "udp", "", netip.MustParseAddrPort("93.184.216.34:443")); err == nil {
		t.Fatal("组代理下的 UDP 必须 fail-closed")
	}
}

// racingDialer：blockAddr 上的拨号阻塞到 ctx 结束（模拟黑洞地址），
// 其余地址立即成功。用可注入的内层拨号器验证并行竞速，不依赖真实网络。
type racingDialer struct {
	blockAddr string
	mu        sync.Mutex
	attempted []string
}

func (r *racingDialer) DialContext(ctx context.Context, _, address string) (net.Conn, error) {
	r.mu.Lock()
	r.attempted = append(r.attempted, address)
	r.mu.Unlock()
	if address == r.blockAddr {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return stubConn{}, nil
}

func (r *racingDialer) ListenPacket(context.Context, string, string, netip.AddrPort) (net.PacketConn, error) {
	return stubPacketConn{}, nil
}

func (r *racingDialer) attemptedSnapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.attempted...)
}

// TestGuardedDialerRacesAddresses 锁定多地址并行竞速：
// 首个解析地址黑洞（阻塞到 ctx 结束）时，第二个地址仍必须在 ctx 截止前成功。
// 顺序尝试的旧实现会把整个 ctx 耗在第一个地址上，最终超时判失败。
func TestGuardedDialerRacesAddresses(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	t.Cleanup(func() { config.GlobalConfig = old })

	inner := &racingDialer{blockAddr: "93.184.216.34:443"}
	d := &guardedDialer{
		inner: inner,
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("8.8.8.8"),
			}, nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	conn, err := d.DialContext(ctx, "tcp", "dual.example:443")
	if err != nil {
		t.Fatalf("首个地址黑洞时第二个地址应竞速成功，实际失败: %v", err)
	}
	conn.Close()

	// 两个地址都必须被尝试过：竞速不是「只拨第一个」。
	if got := inner.attemptedSnapshot(); len(got) != 2 {
		t.Fatalf("内层拨号次数=%d（%v），期望两个地址都被尝试", len(got), got)
	}
}

// trackedConn 是可观测 Close 的连接替身。
type trackedConn struct {
	stubConn
	mu     sync.Mutex
	closed bool
}

func (c *trackedConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return nil
}

func (c *trackedConn) wasClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// lateSuccessDialer：blockAddr 上的拨号阻塞到 ctx 结束后仍返回成功连接，
// 模拟竞速中「迟到的成功」；其余地址立即成功。
type lateSuccessDialer struct {
	blockAddr string
	lateConn  net.Conn
}

func (d *lateSuccessDialer) DialContext(ctx context.Context, _, address string) (net.Conn, error) {
	if address == d.blockAddr {
		<-ctx.Done()
		return d.lateConn, nil
	}
	return stubConn{}, nil
}

func (d *lateSuccessDialer) ListenPacket(context.Context, string, string, netip.AddrPort) (net.PacketConn, error) {
	return stubPacketConn{}, nil
}

// TestGuardedDialerClosesLateSuccess 锁定竞速收尾：
// 落败地址在 ctx 取消后才返回的成功连接必须被关闭，否则每次双栈竞速都泄漏一个连接。
// 只断言「两地址都被尝试且成功返回」抓不到这类泄漏。
func TestGuardedDialerClosesLateSuccess(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	t.Cleanup(func() { config.GlobalConfig = old })

	late := &trackedConn{}
	inner := &lateSuccessDialer{blockAddr: "93.184.216.34:443", lateConn: late}
	d := &guardedDialer{
		inner: inner,
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("8.8.8.8"),
			}, nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	conn, err := d.DialContext(ctx, "tcp", "dual.example:443")
	if err != nil {
		t.Fatalf("首个地址迟到成功前，另一个地址应先竞速成功: %v", err)
	}
	if conn == late {
		t.Fatal("黑洞地址不应竞速获胜")
	}
	conn.Close()

	// DialContext 返回前已收齐剩余结果，这里无需等待。
	if !late.wasClosed() {
		t.Fatal("迟到的成功连接未被关闭：连接泄漏")
	}
}

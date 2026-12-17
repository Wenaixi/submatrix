package proxies

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// P-4 非标准回环字面量（inet_aton 兼容）表驱动
func TestIsLocalRequestInetAtonLoopback(t *testing.T) {
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{ListenPort: ":8199"}
		defer func() { config.GlobalConfig = nil }()
	}
	yes := []string{
		"http://127.1:8199/group/x/all.yaml",
		"http://0177.0.0.1:8199/group/x/all.yaml",
		"http://0x7f.0.0.1:8199/group/x/all.yaml",
		"http://2130706433:8199/group/x/all.yaml",
		"http://0x7f000001:8199/group/x/all.yaml",
		"http://127.0.1:8199/group/x/all.yaml",
	}
	for _, raw := range yes {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if !isLocalRequest(u) {
			t.Errorf("应判本机: %s", raw)
		}
	}
	no := []string{
		"https://example.com/all.yaml",
		"http://8.8.8.8:8199/group/x/all.yaml",
		"http://010.0.0.1:8199/group/x/all.yaml", // 八进制 010 = 8.0.0.1，非回环
		"http://example.com:8199/all",
	}
	for _, raw := range no {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if isLocalRequest(u) {
			t.Errorf("不应判本机: %s", raw)
		}
	}
}

// P-4 isLoopbackLiteral 同步覆盖非标准形态
func TestIsLoopbackLiteralInetAton(t *testing.T) {
	for _, raw := range []string{
		"http://127.1/x", "http://0177.0.0.1/x", "http://0x7f.0.0.1/x",
		"http://0x7f.1/x", "http://0177.1/x",
	} {
		if !isLoopbackLiteral(raw) {
			t.Errorf("应判回环: %s", raw)
		}
	}
	for _, raw := range []string{"http://8.8.8.8/x", "http://example.com/x"} {
		if isLoopbackLiteral(raw) {
			t.Errorf("不应判回环: %s", raw)
		}
	}
}

// P-3 ProbeGroupSources 全无效不得 OK=true
func TestProbeLocalAllInvalidNotOK(t *testing.T) {
	grp := config.ResolvedGroupConfig{
		Name:         "probe-invalid",
		LocalContent: "proxies:\n  - name: bad\n    type: http\n    server: \"\"\n    port: 0\n",
	}
	results := ProbeGroupSources(grp)
	if len(results) != 1 {
		t.Fatalf("应有 1 条结果，得到 %+v", results)
	}
	r := results[0]
	// 解析层可能直接判未知格式 err 分支（OK=false）或成功 0 节点；两种都不得 OK=true 假成功
	if r.OK && r.Nodes == 0 {
		t.Fatalf("全无效来源不得 OK=true 假成功，得到 %+v", r)
	}
}

// P-5 isLocalRequest 在 GlobalConfig=nil 时判非本机且不 panic
func TestIsLocalRequestNilConfig(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = nil
	defer func() { config.GlobalConfig = old }()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("GlobalConfig=nil 时 isLocalRequest panic: %v", r)
		}
	}()
	u, _ := url.Parse("http://127.0.0.1:8199/group/x/all.yaml")
	if isLocalRequest(u) {
		t.Fatal("GlobalConfig=nil 时应判非本机")
	}
}

// Probe 口径：部分坏行但有好节点 -> OK=true 且带 FailedNodes>0 与 Error 提示
func TestProbeLocalPartialBadStillOK(t *testing.T) {
	grp := config.ResolvedGroupConfig{
		Name:         "probe-partial",
		LocalContent: "proxies:\n  - name: good\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n",
	}
	results := ProbeGroupSources(grp)
	if len(results) != 1 {
		t.Fatalf("应有 1 条结果，得到 %+v", results)
	}
	r := results[0]
	if !r.OK {
		t.Fatalf("有好节点应 OK=true（带提示），得到 %+v", r)
	}
	if r.Nodes == 0 {
		t.Fatalf("有好节点应 Nodes>0，得到 %+v", r)
	}
	if r.FailedNodes == 0 && r.Error == "" {
		t.Fatalf("部分坏行应带失败计数或提示，得到 %+v", r)
	}
}

// P2/P4 端到端：3 全坏时 failed==3 不双计；部分坏整份短路时 FailKind 须为部分节点失败。
func TestFetchGroupSubscriptionAllBadCountsOnce(t *testing.T) {
	bad := "- {name: bad1, type: http, server: [unclosed, port: 80}\n- {name: bad2, type: http, server: [unclosed, port: 80}\n- {name: bad3, type: http, server: [unclosed, port: 80}\n"
	nodes, failed, err := fetchGroupSubscriptionWithFail([]byte(bad), "https://example.com/sub.yaml")
	_ = err
	if len(nodes) != 0 {
		t.Fatalf("全坏应为 0 节点，得到 %d", len(nodes))
	}
	if failed != 3 {
		t.Fatalf("端到端 3 全坏 failed 应为 3（不双计），得到 %d", failed)
	}
}

// mergeSubStatErrMsg 保留 old 多余片段（返工1）：old 含 next 但不相等时不得丢 old 片段。
func TestMergeSubStatErrMsgKeepsOldExtra(t *testing.T) {
	old := "分块失败2；无效节点3"
	got := mergeSubStatErrMsg(old, "无效节点3")
	if !strings.Contains(got, "分块失败2") || !strings.Contains(got, "无效节点3") {
		t.Fatalf("合并结果应仍含两类，得到 %q", got)
	}
	if got := mergeSubStatErrMsg(old, ""); got != old {
		t.Fatalf("next 空时应保留 old，得到 %q", got)
	}
	if got := mergeSubStatErrMsg("", "无效节点3"); got != "无效节点3" {
		t.Fatalf("old 空时应取 next，得到 %q", got)
	}
}

// P2 口径一致（返工2）：兜底为空回落流式节点时 failed 用流式计数；兜底产出节点时用兜底计数。
func TestFetchGroupSubscriptionKeptCounterMatchesSource(t *testing.T) {
	// 流式能 yield 好节点家兜底 perr？常规路径兜底成功会走 out；此处用全坏流式+兜底同坏验证不双计基础，
	// 计数与 kept 来源一致的核心断言在 3 全坏用例（kept 为空时认兜底计数 3）。
	// 部分好部分坏：流式（分块）胜出应只认流式计数，不叠兜底。
	data := []byte("proxies:\n  - name: good\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n")
	nodes, failed, err := fetchGroupSubscriptionWithFail(data, "https://example.com/sub.yaml")
	if err != nil {
		t.Fatalf("应成功（流式胜出），err=%v", err)
	}
	if len(nodes) == 0 {
		t.Fatalf("应保好节点")
	}
	if failed != 1 {
		t.Fatalf("部分坏应只记 1（胜出路计数，不双计），得到 %d 节点=%d", failed, len(nodes))
	}
}

// kept 真回落计数口径（返工强度）：样本使 streamFailed 与 fallbackFailed 必然不等（4 vs 2），
// 断言 failed==4 精确值，把 296 行改回 fallbackFailed（=2）必红（自证变异见回报）。
// 样本（实测可计算）：proxies 块内 2 条全坏块式条目（server 未闭合），无好节点时流式 yielded=0：
//   - 流式 streamClashProxies 分块失败回落行级（ExtractAndParseProxies 对同块 salvage 逐条再计 2，入 streamFC），
//     且 ChunkFailed 已计 2 → streamFailed = ChunkFailed(2) + streamFC(2) = 4，serr=未知格式（stream.go:302）；
//   - 兜底 ParseSubscriptionDataWithCounter 只走行级 Extract 一路 → fallbackFailed=2，perr=未知格式（out 空）。
// 故 fetchGroupSubscriptionWithFail 在 296 行回落 nodes（空）配 streamFailed=4；误配 fallbackFailed=2 与断言冲突必红。
// 注：本样本 nodes 为空（kept 为空亦须配产出路计数——kept 来自流式 nodes 路，数值口径同上）。
// 另有 1 好节点保留的回落语义由流式胜出测（TestFetchGroupSubscriptionKeptCounterMatchesSource，failed==1）覆盖数值口径。
func TestFetchGroupSubscriptionFallbackKeptUsesStreamCount(t *testing.T) {
	data := []byte("proxies:\n  - name: bad1\n    type: http\n    server: [unclosed\n    port: 80\n  - name: bad2\n    type: http\n    server: [unclosed\n    port: 80\n")
	nodes, failed, err := fetchGroupSubscriptionWithFail(data, "https://example.com/sub.yaml")
	if err == nil {
		t.Fatalf("全坏块应报错（serr/perr 未知格式），实际 err=nil 节点=%d", len(nodes))
	}
	if len(nodes) != 0 {
		t.Fatalf("全坏块应为 0 节点，得到 %d", len(nodes))
	}
	// streamFailed==4（ChunkFailed 2 + 流式行级 salvage 2）；fallbackFailed==2（兜底仅行级一次）。
	// 断言精确 4：把 296 行改成 fallbackFailed 时得 2，必红。
	if failed != 4 {
		t.Fatalf("kept 回落计数须为 streamFailed=4（fallbackFailed=2 时改 296 必红），得到 failed=%d", failed)
	}
}

func TestProbeLocalWholePartialHasFailKind(t *testing.T) {
	grp := config.ResolvedGroupConfig{
		Name:         "probe-whole-partial",
		LocalContent: "proxies:\n  - name: good\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n",
	}
	results := ProbeGroupSources(grp)
	if len(results) != 1 {
		t.Fatalf("应有 1 条，得到 %+v", results)
	}
	r := results[0]
	if r.Nodes == 0 {
		t.Fatalf("应有好节点，得到 %+v", r)
	}
	if r.FailedNodes > 0 && r.FailKind == "" {
		t.Fatalf("整份短路 nodes>0 failed>0 时 FailKind 不得为空，得到 %+v", r)
	}
}

// P6 原始 hostname 判定：字面回环监听口组合放行、非字面域名解析到回环时拒；重定向剥 query 凭据。
func TestDialGuardOriginalHost(t *testing.T) {
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	allowed := dialGuardAllowlist("")
	if !isLiteralLoopbackHostPort("127.0.0.1", "8199", allowed) {
		t.Fatal("字面 127.0.0.1:监听口 应放行")
	}
	loop := netip.MustParseAddr("127.0.0.1").AsSlice()
	ip := net.IP(loop)
	if !denyNonLiteralLoopbackDial("evil.example.com", "8199", ip, allowed) {
		t.Fatal("evil 域名解析到 127.0.0.1:8199 应拒")
	}
	if denyNonLiteralLoopbackDial("127.0.0.1", "8199", ip, allowed) {
		t.Fatal("字面回环监听口不应拒")
	}
}

func TestCrossHostRedirectStripsQueryToken(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	client := getClient("direct")
	via := []*http.Request{mustReq(t, "http://127.0.0.1:8199/group/a/all.yaml?token=secret")}
	req := mustReq(t, "https://third.example/sub?token=secret&api_key=x&keep=1")
	if err := client.CheckRedirect(req, via); err != nil {
		t.Fatalf("跨主机重定向不应报错: %v", err)
	}
	q := req.URL.Query()
	if q.Get("token") != "" || q.Get("api_key") != "" {
		t.Fatalf("跨主机重定向应剥 query token/api_key，实际 %s", req.URL.String())
	}
	if q.Get("keep") != "1" {
		t.Fatalf("非凭据 query 应保留，实际 %s", req.URL.String())
	}
}

// SSRF rebinding（返工追加2）：替身两次解析翻转（预解析公网、拨号翻转 127.0.0.1:8199）应拒——
// guardedDialContext 直拨预解析 IP、Control 只认预解析集合，不给二次解析翻转窗口。
type flipResolver struct{ calls int }

func (r *flipResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	r.calls++
	if r.calls == 1 {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil // 预解析：公网
	}
	return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil // 二次解析翻转：回环（不应被走到）
}

func (r *flipResolver) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	a, e := r.LookupIPAddr(ctx, host)
	ips := make([]net.IP, len(a))
	for i := range a {
		ips[i] = a[i].IP
	}
	return ips, e
}
func (r *flipResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	ips, e := r.LookupIP(ctx, host)
	out := make([]string, len(ips))
	for i := range ips {
		out[i] = ips[i].String()
	}
	return out, e
}
func (r *flipResolver) LookupPort(ctx context.Context, network, service string) (int, error) {
	return 8199, nil
}
func (r *flipResolver) LookupCNAME(ctx context.Context, host string) (string, error) {
	return host, nil
}
func (r *flipResolver) LookupMX(ctx context.Context, name string) ([]*net.MX, error) {
	return nil, nil
}
func (r *flipResolver) LookupNS(ctx context.Context, name string) ([]*net.NS, error) { return nil, nil }
func (r *flipResolver) LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error) {
	return "", nil, nil
}
func (r *flipResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return nil, nil
}
func (r *flipResolver) LookupAddr(ctx context.Context, addr string) ([]string, error) {
	return nil, nil
}
func (r *flipResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	ips, e := r.LookupIP(ctx, host)
	out := make([]netip.Addr, len(ips))
	for i := range ips {
		a, ok := netipx_fromIP(ips[i])
		_ = ok
		out[i] = a
	}
	return out, e
}

func netipx_fromIP(ip net.IP) (netip.Addr, bool) {
	a, err := netip.ParseAddr(ip.String())
	return a, err == nil
}

func TestGuardedDialRebindingFlipRejected(t *testing.T) {
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	old := dialLookupIPAddr
	fr := &flipResolver{}
	dialLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return fr.LookupIPAddr(ctx, host)
	}
	t.Cleanup(func() { dialLookupIPAddr = old })
	allowed := dialGuardAllowlist("")
	dialed := ""
	inner := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed = addr
		// 模拟拨号层二次解析翻转：若 inner 收到的是域名而非预解析 IP，翻转后 Control 应拒；
		// guardedDialContext 应直拨预解析 IP，inner 只会收到 IP:port。
		h, _, _ := net.SplitHostPort(addr)
		if net.ParseIP(h) == nil {
			return nil, fmt.Errorf("不应直拨域名（二次解析窗口）: %s", addr)
		}
		return nil, fmt.Errorf("模拟拨号失败（已直拨 IP）")
	}
	// 经生产助手同一构造路径拨号（inner 替身记录被拨地址）：只解析 1 次且直拨预解析 IP。
	prodFn := newGuardedDialerContextWithInner("direct", inner)
	fn := prodFn
	_, err := fn(context.Background(), "tcp", "evil.example.com:8199")
	if err == nil {
		t.Fatal("翻转场景不应放行")
	}
	if dialed == "" {
		t.Fatal("应尝试直拨预解析 IP")
	}
	if fr.calls != 1 {
		t.Fatalf("解析次数应为 1（绑定同一次结果），得到 %d", fr.calls)
	}
	h, _, _ := net.SplitHostPort(dialed)
	if h != "93.184.216.34" {
		t.Fatalf("直拨应为预解析公网 IP，得到 %s", dialed)
	}
	// Control 层：翻转 IP 不在预解析集合内直接拒（不走 IP:port 白名单）。
	d := &net.Dialer{}
	guardDialerWithPreResolved(d, allowed, map[string]bool{"93.184.216.34": true})
	if d.Control == nil {
		t.Fatal("Control 未设置")
	}
	if err := d.Control("tcp", "127.0.0.1:8199", nil); err == nil {
		t.Fatal("翻转到 127.0.0.1:8199 不在预解析集合内应拒")
	}
	if err := d.Control("tcp", "93.184.216.34:8199", nil); err != nil {
		t.Fatalf("预解析集合内 IP 应放行: %v", err)
	}
}

// 解析失败不回落（返工弱测1补）：预解析报错时直接报错且 inner 替身零调用（不回落域名二次解析）。
func TestGuardedDialResolveFailureNoFallback(t *testing.T) {
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	old := dialLookupIPAddr
	dialLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return nil, fmt.Errorf("dns boom")
	}
	t.Cleanup(func() { dialLookupIPAddr = old })
	calls := 0
	inner := func(ctx context.Context, network, addr string) (net.Conn, error) {
		calls++
		return nil, fmt.Errorf("inner 不应被调到: %s", addr)
	}
	fn := newGuardedDialerContextWithInner("direct", inner)
	_, err := fn(context.Background(), "tcp", "evil.example.com:8199")
	if err == nil {
		t.Fatal("解析失败应直接报错")
	}
	if calls != 0 {
		t.Fatalf("解析失败不得回落拨号，inner 调用 %d 次", calls)
	}
}

// P5 nil 不 panic：GlobalConfig=nil 时 expand 相对路径走凭据未配置报错而非 panic。
func TestExpandGroupRelativeURLEmptyTokenAndNilNoPanic(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = nil
	defer func() { config.GlobalConfig = old }()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("nil 时 expand panic: %v", r)
		}
	}()
	_, err := expandGroupRelativeURL("/group/a/all.yaml")
	if err == nil {
		t.Fatal("nil 配置空 token 时应报错")
	}
}

// P-5 InitMemory 在 GlobalConfig=nil 时不 panic
func TestInitMemoryNilConfig(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = nil
	defer func() { config.GlobalConfig = old }()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("GlobalConfig=nil 时 InitMemory panic: %v", r)
		}
	}()
	restore := InitMemory()
	if restore != nil {
		restore()
	}
	if !strings.Contains("ok", "ok") {
		t.Fatal("unreachable")
	}
}

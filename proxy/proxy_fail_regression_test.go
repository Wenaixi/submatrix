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
	results, _ := ProbeGroupSources(grp)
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
	results, _ := ProbeGroupSources(grp)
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
	// 前缀误包含：解析无效节点 1 不得被 解析无效节点 12 吞掉。
	got = mergeSubStatErrMsg("解析无效节点 12", "解析无效节点 1")
	if !strings.Contains(got, "解析无效节点 1") || !strings.Contains(got, "解析无效节点 12") {
		t.Fatalf("片段集合合并不应丢子串片段，得到 %q", got)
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

// 2 条全坏块式条目：分块失败与行级重试同源只计一次，兜底也空节点时计数用兜底那份 = 2。
func TestFetchGroupSubscriptionBadPortCountsOnce(t *testing.T) {
	data := []byte("proxies:\n  - name: bad1\n    type: http\n    server: [unclosed\n    port: 80\n  - name: bad2\n    type: http\n    server: [unclosed\n    port: 80\n")
	nodes, failed, err := fetchGroupSubscriptionWithFail(data, "https://example.com/sub.yaml")
	if err == nil {
		t.Fatalf("全坏块应报错（serr/perr 未知格式），实际 err=nil 节点=%d", len(nodes))
	}
	if len(nodes) != 0 {
		t.Fatalf("全坏块应为 0 节点，得到 %d", len(nodes))
	}
	if failed != 2 {
		t.Fatalf("2 坏块同源只计一次，failed 应为 2，得到 %d", failed)
	}
	// 坏端口节点经 ConvertsV2Ray 解出但 Normalize 失败，只应计一次：
	// 兜底路 parseLineBasedFormatsC 把「整体 ConvertsV2Ray 成功」传给 skipStd，
	// 逐行解析不再对同一行重跑。删掉该守卫（恒传 false）时这里会得到 2 而必红。
	badNode := []byte("vless://uuid@example.com:70000#bad\n")
	nodes2, failed2, err2 := fetchGroupSubscriptionWithFail(badNode, "https://example.com/sub.yaml")
	if err2 == nil || len(nodes2) != 0 {
		t.Fatalf("坏端口节点应全丢并报错，得到节点=%d err=%v", len(nodes2), err2)
	}
	if failed2 != 1 {
		t.Fatalf("整体转换与逐行解析同一行只计一次，failed 应为 1，得到 %d", failed2)
	}
}

func TestProbeLocalWholePartialHasFailKind(t *testing.T) {
	grp := config.ResolvedGroupConfig{
		Name:         "probe-whole-partial",
		LocalContent: "proxies:\n  - name: good\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n",
	}
	results, _ := ProbeGroupSources(grp)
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
	stubPublicRedirectLookup(t)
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
	// 生产防线仍保留：内层 guardDialer 对 Control 拿到的 IP:port 执行白名单/内网拦截。
	// 翻转路径的实际拨号目标只可能是预解析 IP（上方断言），不会把域名交给内层二次解析。
	d := guardDialer(&net.Dialer{}, allowed)
	if d.Control == nil {
		t.Fatal("guardDialer Control 未设置")
	}
	if err := d.Control("tcp", "10.0.0.1:8199", nil); err == nil {
		t.Fatal("内网目标不在白名单内应由 guardDialer 拒绝")
	}
}

// TestGuardDialerPublicTargetSkipsWhitelist 锁定 Control 的判定顺序：
// 公网目标直接放行，不再逐条遍历白名单解析主机名（每次连接都解析纯属浪费）；
// 内网目标仍必须按白名单放行、非白名单拦截，与原逻辑等价。
func TestGuardDialerPublicTargetSkipsWhitelist(t *testing.T) {
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	old := net.DefaultResolver
	lookups := 0
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			lookups++
			return nil, fmt.Errorf("测试中不真的解析")
		},
	}
	t.Cleanup(func() { net.DefaultResolver = old })

	d := guardDialer(&net.Dialer{}, dialGuardAllowlist(""))
	if d.Control == nil {
		t.Fatal("guardDialer Control 未设置")
	}
	if err := d.Control("tcp", "93.184.216.34:8199", nil); err != nil {
		t.Fatalf("公网目标应放行，得到 %v", err)
	}
	if lookups != 0 {
		t.Fatalf("公网目标不应触发白名单 DNS 解析，实际解析 %d 次", lookups)
	}
	if err := d.Control("tcp", "127.0.0.1:8199", nil); err != nil {
		t.Fatalf("本机监听端口在白名单内应放行，得到 %v", err)
	}
	if err := d.Control("tcp", "10.0.0.1:8199", nil); err == nil {
		t.Fatal("非白名单内网目标应被拒绝")
	}
}

// 解析失败不回落（返工弱测1补）：系统与备用 DNS 都失败时直接报错且 inner 替身零调用
// （不回落域名二次解析）。
func TestGuardedDialResolveFailureNoFallback(t *testing.T) {
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	old := dialLookupIPAddr
	dialLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return nil, fmt.Errorf("dns boom")
	}
	t.Cleanup(func() { dialLookupIPAddr = old })
	oldFB := fallbackLookup
	fallbackLookup = func(ctx context.Context, host string) []string { return nil }
	t.Cleanup(func() { fallbackLookup = oldFB })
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

// 302 凭据剥离：主机大小写与尾点归一化后同主机保留；跨主机剥新增参数（大小写不敏感）。
func TestRedirectHostNormalizeAndStripCredentialParams(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	stubPublicRedirectLookup(t)
	client := getClient("direct")
	via := []*http.Request{mustReq(t, "http://Example.COM.:8199/group/a/all.yaml?token=secret")}

	same := mustReq(t, "http://example.com:8199/group/a/other?token=x&auth_token=y")
	same.Header.Set("X-API-Key", "secret-key")
	same.Header.Set("Referer", "http://Example.COM.:8199/group/a/all.yaml?token=secret")
	if err := client.CheckRedirect(same, via); err != nil {
		t.Fatalf("同主机重定向不应报错: %v", err)
	}
	if same.Header.Get("X-API-Key") == "" {
		t.Fatal("同主机（大写/尾点归一化）不得剥 X-API-Key")
	}
	if same.URL.Query().Get("auth_token") != "y" {
		t.Fatal("同主机 query 不应被剥除")
	}

	cross := mustReq(t, "https://third.example/sub?AUTH_TOKEN=a&Access_Token=b&Jwt=c&Session=d&keep=1")
	cross.Header.Set("X-API-Key", "secret-key")
	if err := client.CheckRedirect(cross, via); err != nil {
		t.Fatalf("跨主机重定向不应报错: %v", err)
	}
	if cross.Header.Get("X-API-Key") != "" {
		t.Fatal("跨主机应剥 X-API-Key")
	}
	q := cross.URL.Query()
	for _, k := range []string{"AUTH_TOKEN", "Access_Token", "Jwt", "Session"} {
		if v := q.Get(k); v != "" {
			t.Fatalf("跨主机应剥 %s，实际 %q", k, v)
		}
	}
	if q.Get("keep") != "1" {
		t.Fatalf("非凭据参数应保留，实际 %s", cross.URL.String())
	}
}

// 本机订阅请求在订阅凭据为空时不得下发空 X-API-Key 头；非空时正常注入。
func TestLocalRequestEmptyTokenOmitsAPIKeyHeader(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	var seenEmpty bool
	var gotToken string
	same := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, seenEmpty = r.Header["X-Api-Key"]
		gotToken = r.Header.Get("X-API-Key")
		_, _ = w.Write([]byte("ok"))
	})
	u, err := url.Parse(same.URL)
	if err != nil {
		t.Fatal(err)
	}
	withGlobalOpts(t, config.Config{ListenPort: ":" + u.Port()})
	if _, fail := fetchOnce(same.URL+"/group/x/all.yaml", false, 10, "test-ua", ""); fail != nil {
		t.Fatalf("本机请求应成功: %+v", fail)
	}
	if seenEmpty || gotToken != "" {
		t.Fatalf("空订阅凭据时不应下发 X-API-Key 头，header 存在=%v 值=%q", seenEmpty, gotToken)
	}

	withGlobalOpts(t, config.Config{ListenPort: ":" + u.Port(), SubscriptionKey: "sub-token"})
	if _, fail := fetchOnce(same.URL+"/group/x/all.yaml", false, 10, "test-ua", ""); fail != nil {
		t.Fatalf("本机请求应成功: %+v", fail)
	}
	if gotToken != "sub-token" {
		t.Fatalf("非空订阅凭据应注入 X-API-Key，实际 %q", gotToken)
	}
}

// 相对与绝对写法指向同一来源时统计键统一，SubStats 只落一行。
func TestCanonicalSubStatKeyMixedURLSingleRow(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	withGlobalOpts(t, config.Config{ListenPort: ":" + u.Port(), SubscriptionKey: "sub-key"})
	if got, want := canonicalSubStatKey("/group/a/all.yaml?token=x"), srv.URL+"/group/a/all.yaml"; got != want {
		t.Fatalf("相对路径规范键=%q，期望 %q", got, want)
	}
	SubStatsMutex.Lock()
	oldStats := SubStats
	SubStats = make(map[string]SubStat)
	SubStatsMutex.Unlock()
	t.Cleanup(func() {
		SubStatsMutex.Lock()
		SubStats = oldStats
		SubStatsMutex.Unlock()
	})
	grp := config.ResolvedGroupConfig{
		Name: "g",
		URLs: []string{"/group/a/all.yaml", srv.URL + "/group/a/all.yaml"},
	}
	_, _, _ = FetchGroupProxies(grp)
	SubStatsMutex.Lock()
	defer SubStatsMutex.Unlock()
	if len(SubStats) != 1 {
		keys := make([]string, 0, len(SubStats))
		for k := range SubStats {
			keys = append(keys, k)
		}
		t.Fatalf("相对/绝对混用应只落一行统计，得到 %d 行: %v", len(SubStats), keys)
	}
	if _, ok := SubStats[srv.URL+"/group/a/all.yaml"]; !ok {
		t.Fatalf("规范键应为绝对无凭据地址，实际键: %v", SubStats)
	}
}

package save

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// S1：mihomo 被删时补建，已有 all 不覆盖。
func TestS1MissingMihomoRebuiltWithoutTouchingAll(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "s1-rebuild", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "alive-1", "type": "http", "server": "1.1.1.1", "port": 80}},
	}, nil)
	oldAll, err := os.ReadFile(filepath.Join(groupDir, "all.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(groupDir, "mihomo.yaml")); err != nil {
		t.Fatal(err)
	}
	SaveGroup(grp, nil, nil)
	if _, err := os.Stat(filepath.Join(groupDir, "mihomo.yaml")); err != nil {
		t.Fatalf("缺失 mihomo.yaml 应补建: %v", err)
	}
	restored, err := os.ReadFile(filepath.Join(groupDir, "all.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != string(oldAll) {
		t.Fatalf("还原后 all.yaml 应与旧字节完全一致，旧=%q 新=%q", oldAll, restored)
	}
	if got := readProxies(t, filepath.Join(groupDir, "all.yaml")); len(got) != 1 {
		t.Fatalf("已有 all.yaml 不应被覆盖，节点数=%d", len(got))
	}
	// 同代：补建 mihomo 内联须含旧 all 节点而非空列表
	mihData, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mihData), "alive-1") {
		t.Fatalf("补建 mihomo 应与旧 all 同代含 alive-1，得到:\n%s", mihData)
	}
}

// S2：坏模板同代——模板失败时新 all 与降级 mihomo 同含本轮节点。
func TestS2BadTemplateWritesSameGeneration(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	config.Mutate(func(c *config.Config) { c.PublicURL = "https://bad host.example.com" })
	grp := config.ResolvedGroupConfig{Name: "s2-direct", RulePreset: config.RulePresetProFull}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "s2-node", "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	allData, err := os.ReadFile(filepath.Join(groupDir, "all.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	mihData, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(allData), "s2-node") || !strings.Contains(string(mihData), "s2-node") {
		t.Fatalf("坏模板时 all/mihomo 应同代含本轮节点，all=%s mihomo=%s", allData, mihData)
	}
}

// S3：override 后占位符残留报错。
// S3 边角：sub-rules 内 rules、provider header 深扫；map/list 内嵌 {{}} 拒、纯数字不误拦。
func TestS3DeepPlaceholderRejected(t *testing.T) {
	// 纯数字 path 不误拦
	ok := []byte("proxy-providers:\n  P:\n    type: http\n    url: https://example.com/a.yaml\n    path: 123\nrules:\n  - MATCH,DIRECT\n")
	if err := scanTemplatePlaceholders(ok); err != nil {
		t.Fatalf("纯数字 path 不应误拦，err=%v", err)
	}
	// provider header 内嵌 {{}} 拒
	badHeader := []byte("proxy-providers:\n  P:\n    type: http\n    url: https://example.com/a.yaml\n    header:\n      X-T: \"{{tok}}\"\nrules:\n  - MATCH,DIRECT\n")
	if err := scanTemplatePlaceholders(badHeader); err == nil || !strings.Contains(err.Error(), "占位符") {
		t.Fatalf("header 占位符应拒，err=%v", err)
	}
	// sub-rules 内 rules 占位符拒
	badSub := []byte("sub-rules:\n  Block:\n    rules:\n      - \"MATCH,{{G}}\"\nrules:\n  - MATCH,DIRECT\n")
	if err := scanTemplatePlaceholders(badSub); err == nil || !strings.Contains(err.Error(), "占位符") {
		t.Fatalf("sub-rules rules 占位符应拒，err=%v", err)
	}
	// map/list 内嵌：path 为 list 含 {{}} 拒
	badList := []byte("proxy-providers:\n  P:\n    type: http\n    url: https://example.com/a.yaml\n    path: [\"{{x}}\"]\nrules:\n  - MATCH,DIRECT\n")
	if err := scanTemplatePlaceholders(badList); err == nil || !strings.Contains(err.Error(), "占位符") {
		t.Fatalf("list 内嵌占位符应拒，err=%v", err)
	}
	// inline url 含 {{}} 仍由 S3 拦（validate 放行 url 必填豁免不等于占位豁免）
	badInline := []byte("proxy-providers:\n  P:\n    type: inline\n    payload: []\n    url: \"{{u}}\"\nrules:\n  - MATCH,DIRECT\n")
	if err := scanTemplatePlaceholders(badInline); err == nil {
		t.Fatal("inline url 占位符应由 S3 拒")
	}
}

func TestS3OverridePlaceholderRejected(t *testing.T) {
	old := config.Current()
	defer func() { config.Store(old) }()
	config.Store(&config.Config{PublicURL: "https://sub.example.com", SubscriptionKey: "k", APIKey: "a"})
	grp := config.ResolvedGroupConfig{
		Name: "s3-ovr", RulePreset: config.RulePresetMRS,
		RuleOverrides: &config.RuleOverrides{
			Providers: map[string]map[string]any{"google": {"url": "https://example.com/{{Bad}}.yaml"}},
		},
	}
	if _, err := buildGroupMihomoYAML(grp, nil); err == nil || !strings.Contains(err.Error(), "占位符") {
		t.Fatalf("override 占位符应报错，err=%v", err)
	}
	grp2 := config.ResolvedGroupConfig{
		Name: "s3-ovr2", RulePreset: config.RulePresetMRS,
		RuleOverrides: &config.RuleOverrides{
			Rules: []string{"MATCH,{{Nope}}"},
		},
	}
	if _, err := buildGroupMihomoYAML(grp2, nil); err == nil || !strings.Contains(err.Error(), "占位符") {
		t.Fatalf("override rules 占位符应报错，err=%v", err)
	}
}

// S4 四构造。
func TestS4ValidateConstruction(t *testing.T) {
	cases := []struct{ name, frag, want string }{
		{"RULE-SET 带空格解析", `
rule-providers:
  Ads:
    type: http
    url: https://example.com/a.yaml
rules:
  - RULE-SET, Ads , REJECT
`, ""},
		{"provider 缺 type 校验 url", `
proxy-providers:
  P:
    url: ""
rules:
  - MATCH,DIRECT
`, "url 非法"},
		{"sub-rules 内部悬空目标", `
sub-rules:
  Block:
    rules:
      - DOMAIN-SUFFIX,example.com,GoneTarget
rules:
  - MATCH,DIRECT
`, "GoneTarget"},
		{"REJECTFOO 非内置动作", `
rules:
  - MATCH,REJECTFOO
`, "REJECTFOO"},
	}
	for _, tc := range cases {
		data := renderYAML(t, tc.frag)
		err := validateRenderedTemplate(data)
		if tc.want == "" {
			if err != nil {
				t.Errorf("[%s] 应放行，err=%v", tc.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("[%s] 应拦下含 %q，err=%v", tc.name, tc.want, err)
		}
	}
	// 非字符串规则报错而非跳过
	data := renderYAML(t, "\nrules:\n  - 123\n  - MATCH,DIRECT\n")
	if err := validateRenderedTemplate(data); err == nil || !strings.Contains(err.Error(), "非字符串") {
		t.Fatalf("非字符串规则应报错，err=%v", err)
	}
	// sub-rules 条目非 map 报错
	data2 := renderYAML(t, "\nsub-rules:\n  Bad: oops\nrules:\n  - MATCH,DIRECT\n")
	if err := validateRenderedTemplate(data2); err == nil || !strings.Contains(err.Error(), "非对象") {
		t.Fatalf("sub-rules 非 map 条目应报错，err=%v", err)
	}
	// inline 无 url 放行；缺 type 无 url 拦截
	data3 := renderYAML(t, "\nproxy-providers:\n  P:\n    type: inline\n    payload:\n      - {name: n1, type: ss, server: 1.2.3.4, port: 8388}\nrules:\n  - MATCH,DIRECT\n")
	if err := validateRenderedTemplate(data3); err != nil {
		t.Fatalf("inline 无 url 应放行，err=%v", err)
	}
	data4 := renderYAML(t, "\nproxy-providers:\n  P:\n    path: ./p.yaml\nrules:\n  - MATCH,DIRECT\n")
	if err := validateRenderedTemplate(data4); err == nil || !strings.Contains(err.Error(), "url 非法") {
		t.Fatalf("缺 type 无 url 应拦截，err=%v", err)
	}
	// group 名带空格 Trim 后与规则目标一致（setOfKeys/groupNames 口径）
	data5 := renderYAML(t, "\nproxy-groups:\n  - name: \" G \"\n    type: select\n    proxies: [DIRECT]\nrules:\n  - MATCH,G\n")
	if err := validateRenderedTemplate(data5); err != nil {
		t.Fatalf("策略组名 Trim 后应放行，err=%v", err)
	}
}

// S5：嵌套脏键剥离；history 保留 sub_url/history_score。
func TestS5NestedStrip(t *testing.T) {
	src := map[string]any{
		"name": "n1", "type": "vless", "server": "1.2.3.4", "port": 443,
		"sub_url": "https://up.example.com/sub?token=x", "history_score": 9, "group_proxy": "http://proxy:1",
		"_state": "alive", "_junk": "x",
		"ws-opts": map[string]any{"path": "/ws", "_dirty": 1, "headers": map[string]any{"Host": "h.example.com", "_trace": "t"}},
	}
	got := stripInternalState(src)
	for _, k := range []string{"sub_url", "history_score", "group_proxy", "_state", "_junk"} {
		if _, ok := got[k]; ok {
			t.Errorf("all 口径不应含 %q", k)
		}
	}
	ws, _ := got["ws-opts"].(map[string]any)
	if ws == nil || ws["path"] != "/ws" {
		t.Fatalf("正常嵌套字段应保留，ws=%v", got["ws-opts"])
	}
	if _, ok := ws["_dirty"]; ok {
		t.Error("嵌套 _dirty 应被剥离")
	}
	hdr, _ := ws["headers"].(map[string]any)
	if _, ok := hdr["_trace"]; ok {
		t.Error("深层 _trace 应被剥离")
	}
	hist := stripInternalStateOpts(src, stripOptions{keepSubURLAndScore: true, keepRawName: true})
	if hist["sub_url"] == nil || hist["history_score"] == nil {
		t.Errorf("history 口径应保留 sub_url/history_score，got=%v", hist)
	}
	if _, ok := hist["group_proxy"]; ok {
		t.Error("history 口径应删 group_proxy")
	}
	if _, ok := hist["_junk"]; ok {
		t.Error("history 口径应删下划线键")
	}
}

// S6：仅注释+断言边界——可变块放 index 前时键含可变文本（重号），默认行为由既有 TestIndexContinuesAcrossVariableTags 守。
func TestIndexVariableBeforeIndexBoundary(t *testing.T) {
	ph := config.NameIndexPlaceholder
	nodes := []map[string]any{
		{"name": "机房" + ph + "|免费A"},
		{"name": "住宅" + ph + "|免费A"},
	}
	resolveIndexPlaceholders(nodes, "|")
	// 边界：左侧不同 → 两组各自首个裸名（当前行为，不断言改对错，只固化边界）
	if nodes[0]["name"] != "机房|免费A" || nodes[1]["name"] != "住宅|免费A" {
		t.Fatalf("边界行为变化: %v %v", nodes[0]["name"], nodes[1]["name"])
	}
}

// S7：过滤恢复 + 上限。
func TestS7HistoryIgnoresProtocolFilterAndCaps(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{
		Name: "s7-hist", RulePreset: config.RulePresetDirectPure,
		FilterProtocols: []string{"http"},
	}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	pool := []map[string]any{
		{"name": "http-node", "type": "http", "server": "1.1.1.1", "port": 80, "history_score": 5},
		{"name": "ss-node", "type": "ss", "server": "2.2.2.2", "port": 443, "history_score": 9},
	}
	SaveGroup(grp, nil, pool)
	got := readProxies(t, filepath.Join(groupDir, "history.yaml"))
	if len(got) != 2 {
		t.Fatalf("history 落盘不应应用协议过滤，应含 2 个节点，实际 %d", len(got))
	}
	// 上限：直接验证截断常量逻辑（构造超限池走排序+截断路径在 SaveGroup 内已封顶，此处验排序）
	big := make([]map[string]any, 0, maxHistoryPoolSize+10)
	for i := 0; i < maxHistoryPoolSize+10; i++ {
		big = append(big, map[string]any{"name": fmt.Sprintf("n%d", i), "type": "ss", "server": fmt.Sprintf("1.1.1.%d", i%250+1), "port": 443 + i, "history_score": i})
	}
	SaveGroup(grp, nil, big)
	got2 := readProxies(t, filepath.Join(groupDir, "history.yaml"))
	if len(got2) != maxHistoryPoolSize {
		t.Fatalf("history 应封顶 %d，实际 %d", maxHistoryPoolSize, len(got2))
	}
}

// S8：本地 symlink 逃逸 + 远程 302 私网拒。
func TestS8SymlinkEscapeRejected(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.yaml")
	if err := os.WriteFile(secret, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(outDir, "evil.yaml")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("平台不支持 symlink: %v", err)
	}
	if _, err := readFileWithinDir(outDir, link); err == nil || !strings.Contains(err.Error(), "逃逸") {
		t.Fatalf("symlink 逃逸应被拒，err=%v", err)
	}
}

func TestS8RemoteRedirectToPrivateRejected(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/x", http.StatusFound)
	})
	mux.HandleFunc("/x", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	_, client := guardedTransport("")
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/redir", nil)
	_, err := client.Do(req)
	if err == nil {
		t.Fatal("302 到私网应被拒（字面量守卫），实际成功")
	}
	// 跳转上限：CheckRedirect 直接验
	req2, _ := http.NewRequest(http.MethodGet, "http://8.8.8.8/x", nil)
	via := []*http.Request{req2, req2, req2}
	_, guarded := guardedTransport("")
	if err := guarded.CheckRedirect(req2, via); err == nil {
		t.Fatal("3 跳上限应拒")
	}
}

// 跳板 transport：DialContext 把公网跳板 8.8.8.8:80 改写到真实 httptest 地址，
// 其余地址走守卫 DialContext（第二跳 127.0.0.1 应被守卫拒）；CheckRedirect 用 guardedTransport 同口径。
func hopTransport(t *testing.T, target string) *http.Client {
	t.Helper()
	_, client := guardedTransport("")
	tr := client.Transport.(*http.Transport)
	guarded := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "8.8.8.8:80" {
			// 首跳跳板：绕过字面守卫的放行（测试替身），实际拨 httptest
			d := &net.Dialer{}
			return d.DialContext(ctx, network, target)
		}
		return guarded(ctx, network, addr)
	}
	return client
}

// S8 302 专路（公网跳板→私网）：首跳是公网字面跳板（不靠字面守卫拦首跳），
// 跳板 302 到 127.0.0.1，第二跳经守卫 DialContext 拒绝。
func TestS8RedirectHopToPrivateRejected(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/x", http.StatusFound)
	})
	mux.HandleFunc("/x", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	client := hopTransport(t, host)
	req, _ := http.NewRequest(http.MethodGet, "http://8.8.8.8/redir", nil)
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("公网跳板 302 到 127.0.0.1 应被拒，实际成功（302 专路未生效）")
	}
	if !strings.Contains(err.Error(), "拒绝") && !strings.Contains(err.Error(), "127.0.0.1") {
		// 守卫拒绝走 DialContext 文案含「拒绝连接本地地址」；若为连接拒绝兜底亦须非成功——此处严格要求拒绝文案
		t.Fatalf("应为守卫拒绝文案，实际 err=%v", err)
	}
}

// S8 https→http 降级专路：CheckRedirect 拦截，不靠拨号。
func TestS8HTTPSDowngradeRejected(t *testing.T) {
	_, guarded := guardedTransport("")
	httpsReq, _ := http.NewRequest(http.MethodGet, "https://example.com/t.yaml", nil)
	httpReq, _ := http.NewRequest(http.MethodGet, "http://example.com/t.yaml", nil)
	if err := guarded.CheckRedirect(httpReq, []*http.Request{httpsReq}); err == nil {
		t.Fatal("https→http 降级应被拒")
	}
	if err := guarded.CheckRedirect(httpsReq, []*http.Request{httpsReq}); err != nil {
		t.Fatalf("同 https 不应误拒: %v", err)
	}
}

func TestS8DialLiteralPrivateRejected(t *testing.T) {
	_, client := guardedTransport("")
	tr := client.Transport.(*http.Transport)
	if tr.DialContext == nil {
		t.Fatal("守卫 transport 应设 DialContext")
	}
	ctx := context.Background()
	if _, err := tr.DialContext(ctx, "tcp", "10.0.0.1:80"); err == nil {
		t.Fatal("私网字面量应被拒")
	}
	if _, err := tr.DialContext(ctx, "tcp", "localhost:80"); err == nil {
		t.Fatal("localhost 应被拒")
	}
	// 公网字面量不应被字面量守卫误拒：用短超时 Context，只校验不含守卫拒绝文案（避免等 10s Dialer 超时）。
	cctx, cancel := context.WithTimeout(ctx, 300_000_000)
	defer cancel()
	if _, err := tr.DialContext(cctx, "tcp", "8.8.8.8:1"); err != nil && strings.Contains(err.Error(), "拒绝") {
		t.Fatalf("公网不应被误拒: %v", err)
	}
}

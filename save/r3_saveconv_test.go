package save

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/converter/model"
)

// R3-01：旧 all 的 proxies 缺失/非 []any 视为不可解析，只 Warn 不补建；
// 补建时先构建 mihomo 于内存，还原旧 all 成功后再写 mihomo（无半代）。
func TestR3S1OldAllMissingOrNonListNoRebuild(t *testing.T) {
	for _, tc := range []struct{ name, oldAll string }{
		{"proxies缺失", "rules:\n  - MATCH,DIRECT\n"},
		{"proxies非列表", "proxies: not-a-list\n"},
		{"proxies为map", "proxies: {a: 1}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outDir := saveGroupTestEnv(t)
			grp := config.ResolvedGroupConfig{Name: "r3-s1-" + tc.name, RulePreset: config.RulePresetDirectPure}
			groupDir := filepath.Join(outDir, "groups", grp.Name)
			if err := os.MkdirAll(groupDir, 0o755); err != nil {
				t.Fatal(err)
			}
			oldAll := []byte(tc.oldAll)
			if err := os.WriteFile(filepath.Join(groupDir, "all.yaml"), oldAll, 0o644); err != nil {
				t.Fatal(err)
			}
			SaveGroup(grp, nil, nil)
			if _, err := os.Stat(filepath.Join(groupDir, "mihomo.yaml")); !os.IsNotExist(err) {
				t.Fatalf("旧 all 不可解析时不应补建 mihomo.yaml，stat err=%v", err)
			}
			got, _ := os.ReadFile(filepath.Join(groupDir, "all.yaml"))
			if string(got) != string(oldAll) {
				t.Fatalf("旧 all 应原样保留，got=%q", got)
			}
		})
	}
}

func TestR3S1RebuildPreservesAllBeforeMihomo(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r3-s1-rebuild", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "old-node", "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	oldAll, err := os.ReadFile(filepath.Join(groupDir, "all.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(groupDir, "mihomo.yaml")); err != nil {
		t.Fatal(err)
	}
	SaveGroup(grp, nil, nil)
	gotAll, _ := os.ReadFile(filepath.Join(groupDir, "all.yaml"))
	if string(gotAll) != string(oldAll) {
		t.Fatalf("补建后 all.yaml 应与旧字节一致")
	}
	mih, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil || !strings.Contains(string(mih), "old-node") {
		t.Fatalf("补建 mihomo 应含旧节点，err=%v content=%s", err, mih)
	}
}

// R3-02：模板深扫覆盖 provider 非 map、health-check.url 与全树。
// proxy-groups[].proxies 与顶层 proxies 是节点名引用/真实节点数据，不在扫描范围
// （节点名可合法含 {{x}}，误报会让整份 mihomo 降级成裸节点列表）。
func TestR3TemplateDeepPlaceholderScan(t *testing.T) {
	cases := []struct{ name, doc string }{
		{"provider值非map", "proxy-providers:\n  P: \"pre{{x}}post\"\nrules:\n  - MATCH,DIRECT\n"},
		{"health-check.url", "health-check:\n  url: \"https://example.com/{{hc}}\"\nrules:\n  - MATCH,DIRECT\n"},
		{"全树深层嵌套", "deep:\n  nested:\n    - k: \"{{deep}}\"\nrules:\n  - MATCH,DIRECT\n"},
	}
	for _, tc := range cases {
		if err := scanTemplatePlaceholders([]byte(tc.doc)); err == nil || !strings.Contains(err.Error(), "占位符") {
			t.Errorf("[%s] 应报占位符残留，err=%v", tc.name, err)
		}
	}
	// 节点名引用不误报：proxy-groups[].proxies 与顶层 proxies 里的 {{x}} 都放行。
	nodeRefs := []byte("proxies:\n  - name: \"{{x}}\"\n    type: ss\n    server: 1.2.3.4\n    port: 443\nproxy-groups:\n  - name: G\n    type: select\n    proxies: [\"{{x}}\", DIRECT]\nrules:\n  - MATCH,G\n")
	if err := scanTemplatePlaceholders(nodeRefs); err != nil {
		t.Fatalf("节点名/组内引用含占位符不应误报: %v", err)
	}
	ok := []byte("proxy-providers:\n  P:\n    type: http\n    url: https://example.com/a.yaml\nrules:\n  - MATCH,DIRECT\n")
	if err := scanTemplatePlaceholders(ok); err != nil {
		t.Fatalf("正常模板不应误报: %v", err)
	}
}

// R3-03：直调 validate 时 inline/file 的 url 为 list/map 应报错而非 continue。
func TestR3ValidateInlineFileURLNonString(t *testing.T) {
	cases := []struct{ name, doc string }{
		{"inline url list", "proxy-providers:\n  P:\n    type: inline\n    url: [\"https://example.com/a.yaml\"]\nrules:\n  - MATCH,DIRECT\n"},
		{"inline url map", "proxy-providers:\n  P:\n    type: inline\n    url: {a: b}\nrules:\n  - MATCH,DIRECT\n"},
		{"file url list", "proxy-providers:\n  P:\n    type: file\n    url: [\"x\"]\nrules:\n  - MATCH,DIRECT\n"},
		{"file url map", "proxy-providers:\n  P:\n    type: file\n    url: {a: b}\nrules:\n  - MATCH,DIRECT\n"},
	}
	for _, tc := range cases {
		data := renderYAML(t, "\n"+tc.doc)
		err := validateRenderedTemplate(data)
		if err == nil || !strings.Contains(err.Error(), "url") {
			t.Errorf("[%s] 非字符串 url 应报错，err=%v", tc.name, err)
		}
	}
}

// R3-04：save 递归剥 _ 覆盖 map[string][]string 与 []any 深层 map[string]any。
func TestR3StripAndSanitizeDeepTypes(t *testing.T) {
	src := map[string]any{
		"name": "n1", "type": "ss", "server": "1.2.3.4", "port": 443,
		"extra": map[string][]string{"_drop": {"x"}, "keep": {"a", "b"}},
		"deep":  []any{map[string]any{"_deep": 1, "keep": "v", "bin": []byte("raw")}},
	}
	got := stripInternalState(src)
	extra, ok := got["extra"].(map[string]any)
	if !ok {
		t.Fatalf("extra 应归一为 map[string]any，got %T", got["extra"])
	}
	if _, bad := extra["_drop"]; bad {
		t.Error("map[string][]string 的 _drop 应被剥")
	}
	if extra["keep"] == nil {
		t.Error("map[string][]string 的 keep 应保留")
	}
	deep, _ := got["deep"].([]any)
	if len(deep) != 1 {
		t.Fatalf("deep 长度错: %v", deep)
	}
	dm, _ := deep[0].(map[string]any)
	if _, bad := dm["_deep"]; bad {
		t.Error("[]any 深层 map 的 _deep 应被剥")
	}
	if dm["keep"] != "v" {
		t.Error("[]any 深层 map 的 keep 应保留")
	}

	san := sanitizeYAMLValue(map[string][]string{"k": {"a"}})
	if _, ok := san.(map[string]any); !ok {
		t.Fatalf("sanitize map[string][]string 应归一 map[string]any，got %T", san)
	}
	sanDeep := sanitizeYAMLValue([]any{map[string]any{"bin": []byte("raw")}})
	if arr, ok := sanDeep.([]any); !ok || len(arr) != 1 {
		t.Fatalf("sanitize []any 结构错: %#v", sanDeep)
	} else if m, _ := arr[0].(map[string]any); m["bin"] != "raw" {
		t.Errorf("[]any 深层 map 的 []byte 应转 string，got %#v", m["bin"])
	}
}

// R3-05：端口解析统一真源，float 必须整数值，"+443" 与模型闸一致拒绝。
func TestR3ValidProxyPortMatchesModel(t *testing.T) {
	cases := []struct {
		port any
		want bool
	}{
		{443, true}, {int64(443), true}, {uint16(443), true},
		{float64(443), true}, {float32(443), true},
		{float64(443.5), false}, {float32(443.5), false},
		{"443", true}, {" 443 ", true}, {"+443", false}, {"-1", false},
		{"0", false}, {"65536", false}, {"9999999999999999999", false},
		{0, false}, {-1, false}, {65535, true}, {65536, false},
		{nil, false}, {true, false},
	}
	for _, tc := range cases {
		got := validProxyPort(map[string]any{"port": tc.port})
		_, modelOK := model.ParsePort(tc.port)
		if got != tc.want {
			t.Errorf("validProxyPort(%#v)=%v，want %v", tc.port, got, tc.want)
		}
		if got != modelOK {
			t.Errorf("validProxyPort(%#v)=%v 与 model.ParsePort=%v 不一致", tc.port, got, modelOK)
		}
		p := model.Normalize(map[string]any{"name": "n", "type": "ss", "server": "1.2.3.4", "port": tc.port})
		if p.ValidPort() != tc.want {
			t.Errorf("model.ValidPort(%#v)=%v，want %v", tc.port, p.ValidPort(), tc.want)
		}
	}
}

func TestR3HistoryScoreNumericTypes(t *testing.T) {
	cases := []struct {
		v    any
		want float64
	}{
		{int8(1), 1}, {int16(2), 2}, {uint8(3), 3}, {uint16(4), 4},
		{uint(5), 5}, {int(6), 6}, {int32(7), 7}, {uint32(8), 8},
	}
	for _, tc := range cases {
		if got := historyScoreOf(map[string]any{"history_score": tc.v}); got != tc.want {
			t.Errorf("historyScoreOf(%T %v)=%v，want %v", tc.v, tc.v, got, tc.want)
		}
	}
}

// R3-06：lookup 空集直接报错不再落 hostname 二次拨号；按序尝试全部已校验 IP。
func TestR3GuardedDialEmptyAndSequentialIPs(t *testing.T) {
	oldCfg := config.GlobalConfig
	oldLookup := lookupIPAddr
	oldDial := dialGuardedAddr
	t.Cleanup(func() {
		config.GlobalConfig = oldCfg
		lookupIPAddr = oldLookup
		dialGuardedAddr = oldDial
	})
	config.GlobalConfig = &config.Config{ListenPort: ":8199"}

	// 空集：直接报错且不发起任何拨号。
	lookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return nil, nil
	}
	dialCalls := 0
	dialGuardedAddr = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialCalls++
		return nil, os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := guardedDialContext(false)(ctx, "tcp", "empty.example:443"); err == nil || !strings.Contains(err.Error(), "无可用地址") {
		t.Fatalf("空集应报无可用地址，err=%v", err)
	}
	if dialCalls != 0 {
		t.Fatalf("空集不应再以 hostname 二次拨号，dialCalls=%d", dialCalls)
	}

	// 多 IP：首个失败后按序尝试下一个，成功即止。
	lookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{
			{IP: net.ParseIP("8.8.8.8")},
			{IP: net.ParseIP("1.1.1.1")},
			{IP: net.ParseIP("9.9.9.9")},
		}, nil
	}
	var tried []string
	dialCalls = 0
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	dialGuardedAddr = func(ctx context.Context, network, addr string) (net.Conn, error) {
		tried = append(tried, addr)
		dialCalls++
		if dialCalls < 3 {
			return nil, os.ErrDeadlineExceeded
		}
		return c1, nil
	}
	conn, err := guardedDialContext(false)(ctx, "tcp", "multi.example:443")
	if err != nil || conn == nil {
		t.Fatalf("按序尝试应在第三个 IP 成功，conn=%v err=%v", conn, err)
	}
	want := []string{"8.8.8.8:443", "1.1.1.1:443", "9.9.9.9:443"}
	if strings.Join(tried, ",") != strings.Join(want, ",") {
		t.Fatalf("应按序尝试全部 IP，tried=%v want=%v", tried, want)
	}
}

// R3-09：IPv6 zone 在守卫解析前剥除，保留原值输出。
func TestR3IPv6ZoneGuard(t *testing.T) {
	oldCfg := config.GlobalConfig
	oldLookup := lookupIPAddr
	oldDial := dialGuardedAddr
	t.Cleanup(func() {
		config.GlobalConfig = oldCfg
		lookupIPAddr = oldLookup
		dialGuardedAddr = oldDial
	})
	config.GlobalConfig = &config.Config{ListenPort: ":8199"}
	lookupCalled := 0
	lookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		lookupCalled++
		return nil, os.ErrNotExist
	}
	dialGuardedAddr = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := guardedDialContext(false)(ctx, "tcp", "[fe80::1%eth0]:443"); err == nil || !strings.Contains(err.Error(), "拒绝连接本地/内网地址") {
		t.Fatalf("fe80::1%%eth0 应识别为字面 IP 并因内网被拒，err=%v", err)
	}
	if lookupCalled != 0 {
		t.Fatalf("带 zone 的字面 IPv6 不应走 hostname 解析，lookupCalled=%d", lookupCalled)
	}
}

// R3-10：全坏 port + S1 补建同轮，六文件不得被后续删六分支删掉。
func TestR3BadPortWithS1RebuildKeepsSixFiles(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r3-badport-s1", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "old-good", "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	if err := os.Remove(filepath.Join(groupDir, "mihomo.yaml")); err != nil {
		t.Fatal(err)
	}
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "bad-port", "type": "ss", "server": "1.2.3.4", "port": 0, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	if _, err := os.Stat(filepath.Join(groupDir, "mihomo.yaml")); err != nil {
		t.Fatalf("S1 应补建 mihomo.yaml: %v", err)
	}
	for _, f := range multiFormatTargets {
		data, err := os.ReadFile(filepath.Join(groupDir, f.file))
		if err != nil {
			t.Fatalf("S1 补建后的 %s 不得被删: %v", f.file, err)
		}
		if !strings.Contains(string(data), "old-good") {
			t.Errorf("%s 应含补建旧节点 old-good: %s", f.file, string(data))
		}
	}
}

// E1：显式空分隔符不得在 save 层回落成默认 "|"。
func TestE1ExplicitEmptySeparatorNoFallback(t *testing.T) {
	nodes := []map[string]any{{"name": "|mtf" + config.NameIndexPlaceholder + "|"}}
	resolveIndexPlaceholders(nodes, "")
	if got := nodes[0]["name"].(string); got != "|mtf|" {
		t.Fatalf("显式空分隔符不应裁剪 | 字符，got=%q", got)
	}
}

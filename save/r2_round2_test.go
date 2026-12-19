package save

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

func TestR2S2PayloadAndMapKeyPlaceholders(t *testing.T) {
	badPayload := []byte("proxy-providers:\n  P:\n    type: inline\n    payload:\n      - name: \"{{x}}\"\n        type: ss\nrules:\n  - MATCH,DIRECT\n")
	if err := scanTemplatePlaceholders(badPayload); err == nil || !strings.Contains(err.Error(), "占位符") {
		t.Fatalf("payload {{x}} 应拒，err=%v", err)
	}
	badKey := []byte("proxy-providers:\n  P:\n    type: http\n    url: https://example.com/a.yaml\n    header:\n      \"{{k}}\": v\nrules:\n  - MATCH,DIRECT\n")
	if err := scanTemplatePlaceholders(badKey); err == nil || !strings.Contains(err.Error(), "占位符") {
		t.Fatalf("map 键 {{k}} 应拒，err=%v", err)
	}
	// 合法 inline 空 url 过 validate；inline url={{x}} 拒。
	okInline := renderYAML(t, "\nproxy-providers:\n  P:\n    type: inline\n    payload:\n      - {name: n1, type: ss, server: 1.2.3.4, port: 8388}\nrules:\n  - MATCH,DIRECT\n")
	if err := validateRenderedTemplate(okInline); err != nil {
		t.Fatalf("合法 inline 空 url 应过，err=%v", err)
	}
	badInlineURL := renderYAML(t, "\nproxy-providers:\n  P:\n    type: inline\n    payload: []\n    url: \"{{x}}\"\nrules:\n  - MATCH,DIRECT\n")
	if err := validateRenderedTemplate(badInlineURL); err == nil {
		t.Fatal("inline url={{x}} 应拒")
	}
}

func TestR2S3StripMapStringUnderscore(t *testing.T) {
	src := map[string]any{
		"name": "n1", "type": "vless", "server": "1.2.3.4", "port": 443,
		"ws-opts": map[string]any{"path": "/ws", "headers": map[string]string{"Host": "h.example.com", "_x": "gone"}},
	}
	got := stripInternalState(src)
	ws, _ := got["ws-opts"].(map[string]any)
	hdr, _ := ws["headers"].(map[string]any)
	if hdr == nil {
		t.Fatalf("headers 应归一为 map[string]any，got=%T %v", ws["headers"], ws["headers"])
	}
	if _, ok := hdr["_x"]; ok {
		t.Error("headers map[string]string 含 _x 应被剥")
	}
	if hdr["Host"] != "h.example.com" {
		t.Error("正常字段 Host 不应误伤")
	}
	// sanitizeYAMLValue 同型归一
	san := sanitizeProxyForYAML(map[string]any{"ws-opts": map[string]string{"_y": "1", "path": "/a"}})
	if _, ok := san["ws-opts"].(map[string]any); !ok {
		t.Errorf("sanitize 后应归一 map[string]any，got %T", san["ws-opts"])
	}
}

func TestR2S4HistoryScoreUint32Int32(t *testing.T) {
	if historyScoreOf(map[string]any{"history_score": uint32(7)}) != 7 {
		t.Fatal("uint32 分数应为 7")
	}
	if historyScoreOf(map[string]any{"history_score": int32(3)}) != 3 {
		t.Fatal("int32 分数应为 3")
	}
	pool := []map[string]any{
		{"history_score": uint32(1)},
		{"history_score": uint32(9)},
		{"history_score": int32(5)},
	}
	sortHistoryByScoreDesc(pool)
	if historyScoreOf(pool[0]) != 9 || historyScoreOf(pool[2]) != 1 {
		t.Fatalf("uint32/int32 排序错，got %v %v %v", historyScoreOf(pool[0]), historyScoreOf(pool[1]), historyScoreOf(pool[2]))
	}
}

func TestR2S1AllSkippedSixFormatsSameGeneration(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r2-s1-gen", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "r2-node", "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	for _, f := range multiFormatTargets {
		if _, err := os.Stat(filepath.Join(groupDir, f.file)); err != nil {
			t.Fatalf("首轮应产出 %s: %v", f.file, err)
		}
	}
	if err := os.Remove(filepath.Join(groupDir, "mihomo.yaml")); err != nil {
		t.Fatal(err)
	}
	SaveGroup(grp, nil, nil)
	for _, f := range multiFormatTargets {
		data, err := os.ReadFile(filepath.Join(groupDir, f.file))
		if err != nil {
			t.Fatalf("全 skipped 轮后 %s 应同代存在: %v", f.file, err)
		}
		if !strings.Contains(string(data), "r2-node") {
			t.Errorf("%s 应含旧节点 r2-node（同代），得到前200=%q", f.file, string(data)[:min(200, len(data))])
		}
	}
	mih, _ := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if !strings.Contains(string(mih), "r2-node") {
		t.Errorf("补建 mihomo 应含 r2-node，得到:\n%s", mih)
	}
}

func TestR2S1UnparsableOldAllNoEmptyMihomo(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r2-s1-bad", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "keep-me", "type": "http", "server": "1.1.1.1", "port": 80}},
	}, nil)
	if err := os.WriteFile(filepath.Join(groupDir, "all.yaml"), []byte("proxies: [unclosed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(groupDir, "mihomo.yaml")); err != nil {
		t.Fatal(err)
	}
	SaveGroup(grp, nil, nil)
	if _, err := os.Stat(filepath.Join(groupDir, "mihomo.yaml")); !os.IsNotExist(err) {
		t.Fatalf("旧 all 不可解析时不应补出空 mihomo，stat err=%v", err)
	}
}

func TestR2S9BadPortSixFilesRemoved(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r2-s9-badport", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "good", "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	for _, f := range multiFormatTargets {
		if _, err := os.Stat(filepath.Join(groupDir, f.file)); err != nil {
			t.Fatalf("首轮应有 %s: %v", f.file, err)
		}
	}
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "badport", "type": "ss", "server": "1.2.3.4", "port": 0, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	// 零可用轮不覆盖主产物，旧代 all/mihomo 仍在；六格式必须与主产物同存，
	// 不能凭本轮 badPortCount 单方面删掉上一代的六文件（那会留下旧 all + 无六格式）。
	for _, f := range multiFormatTargets {
		data, err := os.ReadFile(filepath.Join(groupDir, f.file))
		if err != nil {
			t.Errorf("主产物保留旧代时 %s 应同存: %v", f.file, err)
			continue
		}
		if !strings.Contains(string(data), "good") {
			t.Errorf("%s 应仍是旧代节点 good: %s", f.file, string(data))
		}
	}
}

// S5 TOCTOU 替身：域名先解析公网、重绑定私网的场景经直拨已校验 IP 应拒/不连私网。
// lookupIPAddr 第一次返回公网 IP、第二次返回私网 IP；旧实现校验后以 hostname 二次
// DialContext 会连到私网，新实现直拨首个已校验 IP（公网假 IP 连接失败，但绝不连私网）。
func TestR2S5RebindingRejected(t *testing.T) {
	old := config.GlobalConfig
	oldLookup := lookupIPAddr
	defer func() { config.GlobalConfig = old; lookupIPAddr = oldLookup }()
	config.GlobalConfig = &config.Config{ListenPort: ":8199"}
	calls := 0
	lookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		calls++
		if calls == 1 {
			return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
		}
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}
	_, client := guardedTransport("")
	dial := client.Transport.(*http.Transport).DialContext
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := dial(ctx, "tcp", "rebind.example.com:9")
	// 直拨 8.8.8.8:9：连接被拒/超时均可，但绝不能连到 127.0.0.1:9（那会是连接成功或被守卫拒文案含拒绝）。
	// 关键断言：只解析一次（calls==1）证明无二次解析窗口；且错误不含“拒绝连接”误判公网。
	if calls != 1 {
		t.Fatalf("应只解析一次（直拨已校验 IP），实际解析 %d 次", calls)
	}
	if conn != nil {
		conn.Close()
		t.Fatal("不应连通（公网假目标 8.8.8.8:9 无服务），实际连通说明走了私网重绑定")
	}
	if err != nil && strings.Contains(err.Error(), "拒绝连接本地") {
		t.Fatalf("公网 IP 不应被守卫误拒: %v", err)
	}
}

func TestR2S5DomainToPrivateRejected(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()
	config.GlobalConfig = &config.Config{ListenPort: ":8199"}
	// 直接调 DialContext：域名解析到 127.0.0.1 应拒（用 localhost 解析路径）。
	_, client := guardedTransport("")
	dial := client.Transport.(*http.Transport).DialContext
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := dial(ctx, "tcp", "localhost:9"); err == nil {
		t.Fatal("域名@localhost→127.0.0.1 应被解析后守卫拒")
	}
}

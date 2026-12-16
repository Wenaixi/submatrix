package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestEmptyProviderURLRejectsWrite 锁定 saveconv-1（S2 修订）：public-url 不合规时
// groupProviderURL 返回空，直链渲染期必须 fail-fast 拒绝落盘，
// 且模板失败时降级写裸节点 mihomo（与新 all 同代），禁止保留跨代旧 mihomo 与新 all 矛盾，
// 不得把 url:"" 的坏产物写出去。
func TestEmptyProviderURLRejectsWrite(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	dir := t.TempDir()
	// public-url 含空格不合规 → validPublicBase 拒绝 → groupProviderURL 返回空串
	config.GlobalConfig = &config.Config{PublicURL: "https://bad host.example.com", OutputDir: dir}

	groupDir := filepath.Join(dir, "groups", "g1")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldContent := []byte("# old good mihomo\nproxies: []\n")
	if err := os.WriteFile(filepath.Join(groupDir, "mihomo.yaml"), oldContent, 0o644); err != nil {
		t.Fatal(err)
	}

	grp := config.ResolvedGroupConfig{Name: "g1"}
	proxies := []map[string]any{{
		"name": "n1", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}}
	writeGroupYAML(grp, proxies)

	got, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatalf("读 mihomo.yaml: %v", err)
	}
	if string(got) == string(oldContent) {
		t.Fatalf("空直链模板失败时不应保留跨代旧 mihomo.yaml（应降级裸节点与新 all 同代），得到旧内容:\n%s", got)
	}
	if !strings.Contains(string(got), "n1") {
		t.Fatalf("降级 mihomo 应含本轮节点 n1（与新 all 同代），得到:\n%s", got)
	}
	if strings.Contains(string(got), `url: ""`) || strings.Contains(string(got), "url:''") {
		t.Fatalf("不得写出空 url 的坏产物:\n%s", got)
	}
}

// TestValidateRenderedProviderURL 锁定 saveconv-9：provider url 必须非空且为绝对 http/https。
func TestValidateRenderedProviderURL(t *testing.T) {
	cases := []struct{ name, frag, wantSub string }{
		{"empty url", `
proxy-providers:
  P:
    type: http
    url: ""
rules:
  - MATCH,DIRECT
`, "url"},
		{"relative url", `
proxy-providers:
  P:
    type: http
    url: /group/g/all.yaml
rules:
  - MATCH,DIRECT
`, "url"},
		{"file scheme url", `
proxy-providers:
  P:
    type: http
    url: file:///etc/passwd
rules:
  - MATCH,DIRECT
`, "url"},
	}
	for _, tc := range cases {
		data := renderYAML(t, tc.frag)
		err := validateRenderedTemplate(data)
		if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Errorf("[%s] 应拦下非法 provider url，得到 err=%v", tc.name, err)
		}
	}

	// file 类型 provider 用 path 不走 url，不应误拦
	data := renderYAML(t, `
proxy-providers:
  P:
    type: file
    path: ./proxy_provider/ALL.yaml
rules:
  - MATCH,DIRECT
`)
	if err := validateRenderedTemplate(data); err != nil {
		t.Errorf("file 类型 provider 不应被 url 校验误拦: %v", err)
	}
}

// TestValidateRenderedNonMatchTarget 锁定 saveconv-9：非 MATCH 规则末段目标同样必须存在。
func TestValidateRenderedNonMatchTarget(t *testing.T) {
	data := renderYAML(t, `
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT]
rules:
  - GEOIP,CN,GoneTarget
  - MATCH,G
`)
	err := validateRenderedTemplate(data)
	if err == nil || !strings.Contains(err.Error(), "GoneTarget") {
		t.Fatalf("应拦下非 MATCH 规则的悬空末段目标，得到 err=%v", err)
	}
}

func TestCustomTemplateSchemeRejected(t *testing.T) {
	for _, bad := range []string{"file:///etc/passwd", "ftp://example.com/t.yaml", "gopher://example.com/1"} {
		_, err := fetchTemplateByPreset(config.RulePresetCustom, bad)
		if err == nil {
			t.Errorf("custom 应拒绝非 http/https 模板地址 %q", bad)
		}
	}
}

// TestWriteGroupFilePrevAtomic 锁定 saveconv-14：.prev 经原子替换留存旧版，
// 且写入主文件后 .tmp 残片不得残留。
func TestWriteGroupFilePrevAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "all.yaml")
	if err := os.WriteFile(path, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !writeGroupFile(path, []byte("v2")) {
		t.Fatal("主写应成功")
	}
	prev, err := os.ReadFile(path + ".prev")
	if err != nil {
		t.Fatalf("读 .prev: %v", err)
	}
	if string(prev) != "v1" {
		t.Fatalf(".prev 应为旧版 v1，得到 %q", prev)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "v2" {
		t.Fatalf("主文件应为 v2，得到 %q", got)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp.") {
			t.Fatalf("临时文件残留: %s", e.Name())
		}
	}
}

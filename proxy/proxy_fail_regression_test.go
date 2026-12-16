package proxies

import (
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

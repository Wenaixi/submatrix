package proxies

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// withGlobalOpts 临时设置全局配置并在测试结束后还原。
func withGlobalOpts(t *testing.T, cfg config.Config) {
	t.Helper()
	old := config.GlobalConfig
	config.GlobalConfig = &cfg
	t.Cleanup(func() { config.GlobalConfig = old })
}

func TestExpandGroupRelativeURL(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		public  string
		apiKey  string
		want    string
		wantErr bool
	}{
		{
			name: "相对路径拼接公网域名与 token",
			raw:  "/group/free-a/all.yaml",
			public: "https://sub-s.wenxi.dev",
			apiKey: "wenxi-admin",
			want:  "https://sub-s.wenxi.dev/group/free-a/all.yaml?token=wenxi-admin",
		},
		{
			name: "相对路径且 public-url 带尾部斜杠",
			raw:  "/group/b/all.yaml",
			public: "https://example.com/",
			apiKey: "",
			want:  "https://example.com/group/b/all.yaml",
		},
		{
			name:   "相对路径且 public-url 为空时回退本机端口",
			raw:    "/group/a/all.yaml",
			public: "",
			apiKey: "k",
			want:   "http://127.0.0.1:8199/group/a/all.yaml?token=k",
		},
		{
			name: "绝对地址保留原样",
			raw:  "https://raw.githubusercontent.com/foo/bar/main/clash.yaml",
			public: "https://sub-s.wenxi.dev",
			apiKey: "k",
			want:  "https://raw.githubusercontent.com/foo/bar/main/clash.yaml",
		},
		{
			name: "拒绝指向本机 127.0.0.1 的绝对地址",
			raw:  "http://127.0.0.1:8199/group/a/all.yaml?token=x",
			public: "https://sub-s.wenxi.dev",
			wantErr: true,
		},
		{
			name: "拒绝 public-url 是本机地址",
			raw:  "/group/a/all.yaml",
			public: "http://127.0.0.1:8199",
			wantErr: true,
		},
		{
			name: "非路径非绝对地址",
			raw:  "group/a/all.yaml",
			public: "https://x.com",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 订阅 token 现在只来自 subscription-key（api-key 不再回退），
			// 因此这里把它填进 SubscriptionKey，语义与实现保持一致。
			withGlobalOpts(t, config.Config{PublicURL: tc.public, SubscriptionKey: tc.apiKey})
			got, err := expandGroupRelativeURL(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望报错但成功返回: %s", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("expandGroupRelativeURL(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestExpandGroupRelativeURLFallsBackToListenPort(t *testing.T) {
	// public-url 为空时回退本机地址，端口必须跟随 listen-port，
	// 否则改端口后组间引用会指向错误端口。
	for _, tc := range []struct {
		port string
		want string
	}{
		{":9000", "http://127.0.0.1:9000/group/a/all.yaml"},
		{"0.0.0.0:9100", "http://127.0.0.1:9100/group/a/all.yaml"},
		{"8080", "http://127.0.0.1:8080/group/a/all.yaml"},
		{"", "http://127.0.0.1:8199/group/a/all.yaml"},
	} {
		withGlobalOpts(t, config.Config{ListenPort: tc.port})
		got, err := expandGroupRelativeURL("/group/a/all.yaml")
		if err != nil {
			t.Fatalf("listen-port=%q 时回退不应报错: %v", tc.port, err)
		}
		if got != tc.want {
			t.Errorf("listen-port=%q: got %q, want %q", tc.port, got, tc.want)
		}
	}
}

func TestExpandGroupRelativeURLRejectsExplicitLocalPublicURL(t *testing.T) {
	// 显式把 public-url 配成本机地址仍视为误配，必须拒绝；
	// 只有「未配置」这一种情况才走本机兜底。
	for _, public := range []string{
		"http://127.0.0.1:8199",
		"http://localhost",
		"https://0.0.0.0",
	} {
		withGlobalOpts(t, config.Config{PublicURL: public})
		if _, err := expandGroupRelativeURL("/group/a/all.yaml"); err == nil {
			t.Errorf("public-url=%q 应被拒绝", public)
		}
	}
}

func TestExpandGroupRelativeURLRejectsLocalhost(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", APIKey: "k"})

	for _, raw := range []string{
		"http://localhost:8199/all.yaml",
		"http://127.0.0.1:8199/all.yaml",
		"http://[::1]:8199/all.yaml",
	} {
		if _, err := expandGroupRelativeURL(raw); err == nil {
			t.Errorf("应拒绝本机地址: %s", raw)
		}
	}
}

func TestFetchGroupProxiesEmptyURLs(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", APIKey: "k"})

	_, _, err := FetchGroupProxies(config.ResolvedGroupConfig{Name: "empty", URLs: nil})
	if err == nil || !strings.Contains(err.Error(), "没有配置") {
		t.Fatalf("空 URL 组应报错, got %v", err)
	}
}
func TestExpandGroupRelativeURLPathTraversal(t *testing.T) {
	// 极端：相对路径含 ../ 穿越 —— 应生成畸形 URL 但至少不 panic，
	// 实际会被网关白名单拦截（组名只允许 [A-Za-z0-9_-]），这里验证展开不引入额外危险
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", APIKey: "k"})

	// ../ 在路径里，展开后仍含 ../，需由网关的组名校验兜底
	got, err := expandGroupRelativeURL("/group/../../etc/passwd")
	if err != nil {
		t.Fatalf("含 ../ 不应报错（网关层拦截）: %v", err)
	}
	if got == "" {
		t.Fatalf("展开结果不能为空")
	}
	t.Logf("含 ../ 展开为: %s（网关 /group/:name 会拦截非法组名）", got)
}

func TestExpandGroupRelativeURLTokenNotDuplicated(t *testing.T) {
	// 极端：相对路径 URL 本身已带 ?token= 参数 —— 不应重复附加
	// 实际相对路径（/ 开头）不会带 query，但防御性验证绝对地址
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", APIKey: "k"})

	got, err := expandGroupRelativeURL("https://example.com/sub.yaml?token=preset")
	if err != nil {
		t.Fatalf("绝对地址带 token 不应报错: %v", err)
	}
	if got != "https://example.com/sub.yaml?token=preset" {
		t.Fatalf("带 token 绝对地址应原样保留, 实际 %s", got)
	}
}

func TestExpandGroupRelativeURLPublicURLTrailingSlash(t *testing.T) {
	// 极端：public-url 带多个尾部斜杠
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev///", SubscriptionKey: "k"})
	got, err := expandGroupRelativeURL("/group/a/all.yaml")
	if err != nil {
		t.Fatalf("尾部斜杠不应报错: %v", err)
	}
	if got != "https://sub-s.wenxi.dev/group/a/all.yaml?token=k" {
		t.Fatalf("尾部斜杠应归一, 实际 %s", got)
	}
}

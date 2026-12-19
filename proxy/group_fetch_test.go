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
			name:   "相对路径拼接公网域名与 token",
			raw:    "/group/free-a/all.yaml",
			public: "https://sub-s.wenxi.dev",
			apiKey: "wenxi-admin",
			want:   "https://sub-s.wenxi.dev/group/free-a/all.yaml?token=wenxi-admin",
		},
		{
			name:    "相对路径且 public-url 带尾部斜杠时空 token 报错不发裸请求",
			raw:     "/group/b/all.yaml",
			public:  "https://example.com/",
			apiKey:  "",
			wantErr: true,
		},
		{
			name:   "相对路径且 public-url 为空时回退本机端口",
			raw:    "/group/a/all.yaml",
			public: "",
			apiKey: "k",
			want:   "http://127.0.0.1:8199/group/a/all.yaml?token=k",
		},
		{
			name:   "绝对地址保留原样",
			raw:    "https://raw.githubusercontent.com/foo/bar/main/clash.yaml",
			public: "https://sub-s.wenxi.dev",
			apiKey: "k",
			want:   "https://raw.githubusercontent.com/foo/bar/main/clash.yaml",
		},
		{
			name:    "拒绝指向本机 127.0.0.1 的绝对地址",
			raw:     "http://127.0.0.1:8199/group/a/all.yaml?token=x",
			public:  "https://sub-s.wenxi.dev",
			wantErr: true,
		},
		{
			name:   "public-url 是本机地址时按未配置回退（不再拒绝）",
			raw:    "/group/a/all.yaml",
			public: "http://127.0.0.1:8199",
			apiKey: "k",
			want:   "http://127.0.0.1:8199/group/a/all.yaml?token=k",
		},
		{
			name:    "非路径非绝对地址",
			raw:     "group/a/all.yaml",
			public:  "https://x.com",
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

func TestExpandGroupRelativeURLEmptyTokenFails(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://example.com", SubscriptionKey: ""})
	_, err := expandGroupRelativeURL("/group/a/all.yaml")
	if err == nil {
		t.Fatal("空 token 时相对展开必须报错，不得发裸请求")
	}
	if !strings.Contains(err.Error(), "凭据未配置") {
		t.Fatalf("空 token 报错应含凭据未配置，实际: %v", err)
	}
}

func TestExpandGroupRelativeURLFallsBackToListenPort(t *testing.T) {
	// public-url 为空时回退本机地址，端口必须跟随 listen-port，
	// 否则改端口后组间引用会指向错误端口。
	for _, tc := range []struct {
		port string
		want string
	}{
		{":9000", "http://127.0.0.1:9000/group/a/all.yaml?token=k"},
		{"0.0.0.0:9100", "http://127.0.0.1:9100/group/a/all.yaml?token=k"},
		{"8080", "http://127.0.0.1:8080/group/a/all.yaml?token=k"},
		{"", "http://127.0.0.1:8199/group/a/all.yaml?token=k"},
	} {
		withGlobalOpts(t, config.Config{ListenPort: tc.port, SubscriptionKey: "k"})
		got, err := expandGroupRelativeURL("/group/a/all.yaml")
		if err != nil {
			t.Fatalf("listen-port=%q 时回退不应报错: %v", tc.port, err)
		}
		if got != tc.want {
			t.Errorf("listen-port=%q: got %q, want %q", tc.port, got, tc.want)
		}
	}
}

func TestPublicBaseLoopbackFallsBackToLocal(t *testing.T) {
	// 显式把 public-url 配成本机地址等同未配置：必须回退本机自拉而不是报错，
	// 否则「写了 127.0.0.1」比「什么都不写」更糟（前者整组 0 节点）。
	for _, public := range []string{
		"http://127.0.0.1:8199",
		"http://localhost",
		"https://0.0.0.0",
	} {
		withGlobalOpts(t, config.Config{PublicURL: public, SubscriptionKey: "k"})
		got, err := expandGroupRelativeURL("/group/a/all.yaml")
		if err != nil {
			t.Errorf("public-url=%q 不应报错，应回退本机自拉: %v", public, err)
			continue
		}
		want := config.LocalBaseURL() + "/group/a/all.yaml?token=k"
		if got != want {
			t.Errorf("public-url=%q: got %q, want %q", public, got, want)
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

// TestValidateRuntimeConsistencyPROXY4 回归 PROXY-4：保存校验与运行时展开口径一致。
func TestValidateRuntimeConsistencyPROXY4(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", SubscriptionKey: "k"})

	cases := []struct {
		raw       string
		wantValid bool
	}{
		{"http://127.0.0.1:8199/group/x/all.yaml", false},
		{"/group/x/all.yaml#tag", true},
		{"https://mirror.example.com/group/x/history.yaml", true}, // 绝对外站：保存放行、运行时按第三方原样拉取，结论一致均为「可拉」
	}
	for _, c := range cases {
		valid := config.ValidateSubURL(c.raw) == nil
		_, err := expandGroupRelativeURL(c.raw)
		runtimeOK := err == nil
		if valid != c.wantValid {
			t.Errorf("ValidateSubURL(%q) valid=%v, want %v", c.raw, valid, c.wantValid)
		}
		if runtimeOK != c.wantValid {
			t.Errorf("expandGroupRelativeURL(%q) ok=%v (err=%v), want %v", c.raw, runtimeOK, err, c.wantValid)
		}
	}

	// 相对 #tag：fragment 不进请求行，token 拼进查询串且 fragment 保留在扩展结果中。
	got, err := expandGroupRelativeURL("/group/x/all.yaml#tag")
	if err != nil {
		t.Fatalf("带 fragment 的相对路径应展开: %v", err)
	}
	if !strings.Contains(got, "token=k") || !strings.HasSuffix(got, "#tag") {
		t.Errorf("展开应拼 token 且保留 fragment: %q", got)
	}
	// history 相对形态：保存与运行时一致拒绝。
	if err := config.ValidateSubURL("/group/x/history.yaml"); err == nil {
		t.Error("相对 history 应被保存层拒绝")
	}
	if _, err := expandGroupRelativeURL("/group/x/history.yaml"); err == nil {
		t.Error("相对 history 应被运行时拒绝")
	}
	// 外站绝对 history 路径：不再按本程序产物判异源（与保存放行一致，原样拉取）。
	hist, err := expandGroupRelativeURL("https://mirror.example.com/group/x/history.yaml")
	if err != nil {
		t.Fatalf("外站 history 绝对地址应原样返回: %v", err)
	}
	if hist != "https://mirror.example.com/group/x/history.yaml" {
		t.Errorf("外站 history 应原样返回，实际 %q", hist)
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
	// 回归 r8proxyconf-9：执行层同口径复用 ValidateSubURL，相对路径穿越在展开阶段
	// 直接拒绝（此前只靠网关组名白名单兜底，执行层会拼出畸形可拉取地址）。
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", SubscriptionKey: "k"})

	for _, raw := range []string{
		"/group/../../etc/passwd",
		"/group/../etc/all.yaml",
		"/other/path.yaml",
		"/group/a/history.yaml",
	} {
		if _, err := expandGroupRelativeURL(raw); err == nil {
			t.Errorf("相对路径 %q 应被执行层拒绝", raw)
		}
	}
	// PROXY-4 后带 query 的相对产物路径放行，运行时覆盖为当前 token（不残留旧值），
	// 与 appendSubscriptionToken 的 Set 语义一致；旧断言「带 query 应拒绝」已随口径收敛更新。
	gotQ, err := expandGroupRelativeURL("/group/a/all.yaml?token=old")
	if err != nil {
		t.Fatalf("带 query 的相对产物路径应放行: %v", err)
	}
	if strings.Contains(gotQ, "token=old") {
		t.Errorf("旧 token 应被当前 token 覆盖: %q", gotQ)
	}
	// 合法相对路径仍正常展开拼 token。
	got, err := expandGroupRelativeURL("/group/a/all.yaml")
	if err != nil {
		t.Fatalf("合法相对路径不应报错: %v", err)
	}
	if !strings.Contains(got, "/group/a/all.yaml") {
		t.Fatalf("展开结果应含合法产物路径: %s", got)
	}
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

// TestIsLoopbackIPLiteralDelegatesToConfig 锁定回环判定只有一份实现（R5）：
// proxy 侧必须与 config 侧同真同假，尤其是 inet_aton 形态。
// 修复前 proxy 认 127.1 / 0177.0.0.1 / 0x7f.1，config 不认，
// 于是这些地址能通过 ValidateSubURL 却在拉取时被拒。
func TestLoopbackIPLiteralDelegatesToConfig(t *testing.T) {
	hosts := []string{
		"127.0.0.1", "127.1", "0177.0.0.1", "0x7f.1", "0x7f000001",
		"2130706433", "localhost", "0.0.0.0", "0", "::1", "::ffff:127.0.0.1",
		"8.8.8.8", "example.com", "127.0.0.300", "1.2.3.4.5", "08",
	}
	for _, h := range hosts {
		if got, want := isLoopbackIPLiteral(h), config.IsLoopbackHostLiteral(h); got != want {
			t.Errorf("两端口径漂移 %q: proxy=%v config=%v", h, got, want)
		}
	}
	// 三个曾经「校验放行、运行期拒绝」的具体形态必须被判回环。
	for _, h := range []string{"127.1", "0177.0.0.1", "0x7f.1"} {
		if !isLoopbackIPLiteral(h) {
			t.Errorf("inet_aton 形态 %q 必须判回环", h)
		}
	}
}

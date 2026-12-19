package save

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R7：public-url 的口径统一收进 config.ExternalBaseURL / IsLoopbackBaseURL。
// 回环的 inet_aton、尾点写法以及空主机（http://:8199）一律等同未配置，
// provider 直链回退本机自拉，绝不把指不到外部主机的地址写进产物。
func TestPublicBaseUnusableFallsBackToLocal(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	for _, pub := range []string{
		"http://127.1:8199",
		"http://0177.0.0.1:8199",
		"http://0x7f.1:8199",
		"http://2130706433:8199",
		"http://127.0.0.1.:8199",
		"http://localhost.:8199",
		"http://:8199",
	} {
		config.GlobalConfig = &config.Config{PublicURL: pub, ListenPort: ":8899"}
		got := groupProviderURL(config.ResolvedGroupConfig{Name: "g"})
		want := "http://127.0.0.1:8899/group/g/all.yaml"
		if got != want {
			t.Errorf("public-url=%q 应按未配置处理, got %q want %q", pub, got, want)
		}
	}
}

// 含会破坏 YAML/URL 的字符时保持 fail-fast：返回空串，由渲染期拒绝落盘，
// 坏字符绝不进入客户端 YAML。
func TestPublicBaseBadCharsNotInjected(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	for _, pub := range []string{
		`https://evil"host.example.com`,
		"https://bad host.example.com",
		"https://sub.example.com?x=1",
	} {
		config.GlobalConfig = &config.Config{PublicURL: pub, ListenPort: ":8899"}
		got := groupProviderURL(config.ResolvedGroupConfig{Name: "g"})
		if got != "" {
			t.Errorf("public-url=%q 不合规时应拒绝拼直链, got %q", pub, got)
		}
	}
}

// 正常公网地址仍原样作为基址。
func TestPublicBaseValidUsedAsIs(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	config.GlobalConfig = &config.Config{PublicURL: "https://sub.example.com/", ListenPort: ":8899"}
	got := groupProviderURL(config.ResolvedGroupConfig{Name: "g"})
	want := "https://sub.example.com/group/g/all.yaml"
	if got != want {
		t.Fatalf("合法公网基址应原样使用, got %q want %q", got, want)
	}
}

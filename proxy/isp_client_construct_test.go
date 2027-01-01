package proxies

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/oschwald/maxminddb-golang/v2"
)

// ispCountingTransport 每次请求尝试都计数并返回错误：
// 测试只关心「有没有发出请求」，不依赖真实网络或固定 provider 数量。
type ispCountingTransport struct {
	attempts atomic.Int32
}

func (t *ispCountingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.attempts.Add(1)
	return nil, errors.New("测试替身拒绝网络请求")
}

// TestNewIPInfoClientUsesResolvedGroupISPCheck 钉在客户端真实构造的 options 上：
// ipinfo.ISPConfig.ISPCheck 只取 ResolveGroup 输出的 groupISPCheck，
// 不得再与全局 config.Current().ISPCheck 求或。
//
// 这是基线护栏：现行生产实现已是 `ISPCheck: groupISPCheck`，基线应绿；
// 把实现改回 `c.ISPCheck || groupISPCheck` 时 (全局 true, 组级 false) 会发出请求而变红。
//
// 不并行：每个用例都要发布新的全局配置快照，测试结束恢复，避免污染包内其它测试。
func TestNewIPInfoClientUsesResolvedGroupISPCheck(t *testing.T) {
	prev := config.Current()
	t.Cleanup(func() { config.Store(prev) })

	cases := []struct {
		name          string
		global        bool
		groupResolved bool
		wantRequests  bool
	}{
		{name: "全局true_组级false_不请求", global: true, groupResolved: false, wantRequests: false},
		{name: "全局false_组级false_不请求", global: false, groupResolved: false, wantRequests: false},
		{name: "全局false_组级true_发起请求", global: false, groupResolved: true, wantRequests: true},
		{name: "全局true_组级true_发起请求", global: true, groupResolved: true, wantRequests: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			config.Store(&config.Config{ISPCheck: c.global, ISPCheckAPIKeyIPAPI: "test-key"})
			rt := &ispCountingTransport{}
			client := &http.Client{Transport: rt}

			cli, err := NewIPInfoClient(client, &maxminddb.Reader{}, []string{"https://isp-a.example"}, []string{"https://geo-a.example"}, c.groupResolved)
			if err != nil {
				t.Fatalf("NewIPInfoClient 构造失败: %v", err)
			}
			if cli == nil {
				t.Fatal("NewIPInfoClient 返回了 nil 客户端")
			}
			_ = cli.GetISPInfo("203.0.113.1")
			if err := cli.Close(); err != nil {
				t.Fatalf("关闭 ipinfo 客户端失败: %v", err)
			}

			got := rt.attempts.Load()
			if c.wantRequests {
				if got == 0 {
					t.Fatalf("全局=%v 组级解析=%v 时 ISPCheck 应生效并发出 ISP 请求，实际请求数 0", c.global, c.groupResolved)
				}
				return
			}
			if got != 0 {
				t.Fatalf("全局=%v 组级解析=%v 时 ISPCheck 必须关闭、不得发出 ISP 请求，实际请求数 %d；组级显式 false 不能被全局 true 覆盖", c.global, c.groupResolved, got)
			}
		})
	}
}

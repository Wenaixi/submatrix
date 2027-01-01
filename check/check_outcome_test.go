package check

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestCheckGroupReportsCandidatesAndSources 锁定 CheckGroup 返回本组候选数与本次来源：
// 候选数 = 拉取去重后的节点数 + 历史池补入数，必须是合并之后、开始测活之前的值；
// 来源只含本次拉取净键，不能事后用 ProxyCount 代替。
func TestCheckGroupReportsCandidatesAndSources(t *testing.T) {
	original := config.Current().Clone()
	t.Cleanup(func() { config.Store(original) })

	const groupName = "outcome-group"
	feedYAML := "proxies:\n" +
		"  - name: feed-ss-1\n    type: ss\n    server: 10.20.0.1\n    port: 8388\n    cipher: aes-256-gcm\n    password: feed-password-1\n" +
		"  - name: feed-ss-2\n    type: ss\n    server: 10.20.0.2\n    port: 8388\n    cipher: aes-256-gcm\n    password: feed-password-2\n"
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/group/feed/all.yaml" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		_, _ = w.Write([]byte(feedYAML))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("解析 httptest 地址失败: %v", err)
	}
	port := u.Port()
	if port == "" {
		t.Fatal("httptest 地址缺少端口")
	}

	outDir := t.TempDir()
	config.Mutate(func(c *config.Config) {
		c.OutputDir = outDir
		c.ListenPort = ":" + port
		c.PublicURL = ""
		c.SubscriptionKey = "test-sub-key"
		if c.Concurrent <= 0 {
			c.Concurrent = 8
		}
	})

	// 历史节点与本轮订阅节点指纹不同（server 与密码都不同），必须补入候选池。
	histDir := filepath.Join(outDir, "groups", groupName)
	if err := os.MkdirAll(histDir, 0o755); err != nil {
		t.Fatalf("创建历史目录失败: %v", err)
	}
	historyYAML := "proxies:\n" +
		"  - name: hist-ss-only\n    type: ss\n    server: 10.20.9.9\n    port: 8388\n    cipher: aes-256-gcm\n    password: history-password\n    history_score: 12\n"
	if err := os.WriteFile(filepath.Join(histDir, "history.yaml"), []byte(historyYAML), 0o644); err != nil {
		t.Fatalf("写入 history.yaml 失败: %v", err)
	}

	grp := config.ResolvedGroupConfig{
		Name:             groupName,
		URLs:             []string{"/group/feed/all.yaml"},
		CheckAlive:       false,
		UseHistoryResult: true,
	}
	results, _, outcome, err := CheckGroup(grp)
	if err != nil {
		t.Fatalf("免检组 CheckGroup 不应失败: %v", err)
	}
	if hits.Load() == 0 {
		t.Fatal("应通过本机 httptest 真实拉取订阅，实际未收到请求")
	}
	if outcome.Candidates != 3 {
		t.Fatalf("Candidates=%d，期望 3（拉取去重后 2 个 + 历史补入 1 个）", outcome.Candidates)
	}
	wantSource := srv.URL + "/group/feed/all.yaml"
	if len(outcome.Sources) != 1 {
		t.Fatalf("本次来源应只有 1 条 net key，实际 %d: %+v", len(outcome.Sources), outcome.Sources)
	}
	if outcome.Sources[0].Source != wantSource {
		t.Fatalf("来源净键=%q，期望 %q", outcome.Sources[0].Source, wantSource)
	}
	if outcome.Sources[0].Error != "" {
		t.Fatalf("本次拉取成功，来源错误应为空，实际 %q", outcome.Sources[0].Error)
	}
	if len(results) != outcome.Candidates {
		t.Fatalf("免检直通应交付全部候选：results=%d Candidates=%d", len(results), outcome.Candidates)
	}
}

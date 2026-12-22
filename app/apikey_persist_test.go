package app

// 本文件锁定 api-key 随机生成后的持久化（CAND-21，2026-12-04）。
//
// config.yaml.example 默认 `api-key: ''`，首次部署走随机生成分支。
// 原实现只写内存：重启后磁盘仍为空、再生成新 key，
// 而 subscription-key 留空时 SubscriptionToken() 回退到 api-key
// —— 所有订阅链接随每次重启集体失效。

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

func TestEnsureAPIKeyPersistedFillsEmpty(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		changed bool
	}{
		{"空值填充", "api-key: ''\nother: 1\n", "api-key: \"GENERATED\"\nother: 1\n", true},
		{"双引号空值", "api-key: \"\"\n", "api-key: \"GENERATED\"\n", true},
		{"键缺失时追加", "other: 1\n", "other: 1\napi-key: \"GENERATED\"\n", true},
		{"已有值不动", "api-key: \"user-set\"\n", "api-key: \"user-set\"\n", false},
		// 子键不能被误改：isp-check-api-key-ipapi 是另一个配置项
		{"不误改子键", "isp-check-api-key-ipapi: ''\n", "isp-check-api-key-ipapi: ''\napi-key: \"GENERATED\"\n", true},
		{"CRLF 保留", "api-key: ''\r\nother: 1\r\n", "api-key: \"GENERATED\"\r\nother: 1\r\n", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, changed := ensureAPIKeyPersisted(c.in, "GENERATED")
			if changed != c.changed {
				t.Fatalf("changed=%v, want %v（内容 %q）", changed, c.changed, got)
			}
			if got != c.want {
				t.Errorf("内容不符:\n  期望 %q\n  实际 %q", c.want, got)
			}
		})
	}
}

// TestEnsureAPIKeyPersistedEmptyKeyNoop 空生成值必须原样返回，不能写空引号。
func TestEnsureAPIKeyPersistedEmptyKeyNoop(t *testing.T) {
	in := "api-key: ''\n"
	got, changed := ensureAPIKeyPersisted(in, "")
	if changed || got != in {
		t.Fatalf("生成值为空时不该改动，got=%q changed=%v", got, changed)
	}
}

// TestPersistGeneratedAPIKeyWritesFile 端到端：真的写进文件。
func TestPersistGeneratedAPIKeyWritesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: ''\nlisten-port: \":8199\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{configPath: path}
	app.persistGeneratedSecret("myrandomkey", ensureAPIKeyPersisted)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var probe map[string]any
	if err := yaml.Unmarshal(data, &probe); err != nil {
		t.Fatalf("写回后的配置无法解析: %v", err)
	}
	if probe["api-key"] != "myrandomkey" {
		t.Fatalf("api-key 未写入: %v", probe["api-key"])
	}
	// 其它键必须原样保留
	if probe["listen-port"] != ":8199" {
		t.Fatalf("写回时丢失了其它配置: %v", probe["listen-port"])
	}
}

// TestEnsureSubscriptionKeyPersistedPolicy 锁定写回端与生成端同一判据（APPWEB-1）：
// 磁盘上 subscription-key 与 api-key 等值时，生成的独立值必须真的写回；
// 用户自己的独立值必须原样保留。
func TestEnsureSubscriptionKeyPersistedPolicy(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		changed bool
	}{
		{
			"等值时替换",
			"api-key: \"K\"\nsubscription-key: \"K\"\n",
			"api-key: \"K\"\nsubscription-key: \"GENERATED\"\n",
			true,
		},
		{
			"独立值保持原样",
			"api-key: \"K\"\nsubscription-key: \"user-sub\"\n",
			"api-key: \"K\"\nsubscription-key: \"user-sub\"\n",
			false,
		},
		{
			"空值填充",
			"api-key: \"K\"\nsubscription-key: ''\n",
			"api-key: \"K\"\nsubscription-key: \"GENERATED\"\n",
			true,
		},
		{
			"CRLF 等值替换保留行尾",
			"api-key: \"K\"\r\nsubscription-key: \"K\"\r\n",
			"api-key: \"K\"\r\nsubscription-key: \"GENERATED\"\r\n",
			true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, changed := ensureSubscriptionKeyPersisted(c.in, "GENERATED")
			if changed != c.changed {
				t.Fatalf("changed=%v, want %v（内容 %q）", changed, c.changed, got)
			}
			if got != c.want {
				t.Errorf("内容不符:\n  期望 %q\n  实际 %q", c.want, got)
			}
		})
	}
}

// TestEnsureCredentialsPersistsSubscriptionKeyAcrossReload 端到端（APPWEB-1）：
// 用户把订阅凭据配成与管理凭据相同的值时，ensureCredentials 必须把新生成的
// 独立值写进磁盘，否则每次启动/热重载都会重新生成、此前分发的订阅链接全部失效。
// 第二次启动（从磁盘重载后再跑）不得再换值。
func TestEnsureCredentialsPersistsSubscriptionKeyAcrossReload(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	seed := "api-key: \"K\"\nsubscription-key: \"K\"\nlisten-port: \":8199\"\n"
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}

	app := New("", "", path)
	if err := app.InitConfigLoad(); err != nil {
		t.Fatal(err)
	}
	app.ensureCredentials()

	first, _ := readTopLevelConfig(t, path)["subscription-key"].(string)
	if first == "" || first == "K" {
		t.Fatalf("等值时生成的独立订阅凭据未写回磁盘，磁盘值=%q", first)
	}
	if api, _ := readTopLevelConfig(t, path)["api-key"].(string); api != "K" {
		t.Fatalf("写回订阅凭据时不得改动 api-key，磁盘值=%q", api)
	}

	// 模拟重启：从磁盘重载，再跑一次 ensureCredentials，值必须不变。
	if err := app.loadConfig(); err != nil {
		t.Fatal(err)
	}
	before := config.Current().SubscriptionKey
	app.ensureCredentials()
	after := config.Current().SubscriptionKey
	if after != before {
		t.Fatalf("跨重启不稳定：重载后再生成，%q -> %q", before, after)
	}
	if got, _ := readTopLevelConfig(t, path)["subscription-key"].(string); got != first {
		t.Fatalf("重启后磁盘订阅凭据被改写：%q -> %q", first, got)
	}
}

// readTopLevelConfig 读取并解析配置文件，供端到端断言用。
func readTopLevelConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var probe map[string]any
	if err := yaml.Unmarshal(data, &probe); err != nil {
		t.Fatalf("配置无法解析: %v\n%s", err, data)
	}
	return probe
}

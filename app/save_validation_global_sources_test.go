package app

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

// noGroupsConfig 生成无 groups 的整份配置：用于锁「仅当无分组时才校验全局
// sub-urls/sub-urls-remote」这条与 subctl 一致的判据。
func noGroupsConfig(extraTopLevel string) string {
	return "api-key: 'k'\nshare-password: 'pw-123456789'\n" + extraTopLevel
}

// TestUpdateConfigRejectsInvalidListenPort 锁定 WebUI 整份保存的监听端口校验：
// 显式非法端口此前可 200 落盘，运行期静默回落 8199 或跳过 HTTP。
// 先能红：旧实现 updateConfig 不校验 listen-port，全部返回 200 并写盘。
func TestUpdateConfigRejectsInvalidListenPort(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{"端口越界", "listen-port: ':70000'\n"},
		{"端口非数字", "listen-port: ':abc'\n"},
		{"显式空串", "listen-port: \"\"\n"},
		{"host 端口非法", "listen-port: 'host:abc'\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := updateConfigTestApp(t)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			w := postConfig(t, app, globalEnumConfig(tc.line))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("非法 listen-port 应 400，实际 %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "listen-port") {
				t.Fatalf("错误文案应点名 listen-port，实际 body=%s", w.Body.String())
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatal("被拒绝的 listen-port 配置仍写入了磁盘")
			}
		})
	}
}

// TestUpdateConfigAcceptsValidListenPorts 锁定省略端口（probe 默认 :8199）与
// 显式合法写法保持 200，避免新增校验误伤。
func TestUpdateConfigAcceptsValidListenPorts(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{"省略使用默认端口", ""},
		{"冒号端口", "listen-port: ':8199'\n"},
		{"监听地址端口", "listen-port: '0.0.0.0:9000'\n"},
		{"回环地址端口", "listen-port: '127.0.0.1:9100'\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := updateConfigTestApp(t)
			w := postConfig(t, app, globalEnumConfig(tc.line))
			if w.Code != http.StatusOK {
				t.Fatalf("合法 listen-port 应 200，实际 %d body=%s", w.Code, w.Body.String())
			}
		})
	}
}

// TestUpdateConfigRejectsInvalidGlobalSourcesWithoutGroups 锁定无分组时的
// 全局订阅来源逐条校验（与 subctl 同口径）。sub-urls-remote 无运行期消费点，
// 但同口径校验保证两个入口对同一份配置的接受集合一致。
// 先能红：旧实现 updateConfig 不校验全局来源，均返回 200 并写盘。
func TestUpdateConfigRejectsInvalidGlobalSourcesWithoutGroups(t *testing.T) {
	cases := []struct {
		name    string
		extra   string
		wantSub string
		secret  string
	}{
		{
			name:    "sub-urls 非法 scheme",
			extra:   "sub-urls:\n  - 'file:///etc/passwd'\n",
			wantSub: "sub-urls",
		},
		{
			name:    "sub-urls 回环地址且响应不得回显 token",
			extra:   "sub-urls:\n  - 'http://127.0.0.1:8199/sub?token=SECRET'\n",
			wantSub: "sub-urls",
			secret:  "SECRET",
		},
		{
			name:    "sub-urls-remote 非法 scheme",
			extra:   "sub-urls-remote:\n  - 'file:///etc/passwd'\n",
			wantSub: "sub-urls-remote",
		},
		{
			name:    "sub-urls 空白条目按 subctl 口径拒绝",
			extra:   "sub-urls:\n  - '   '\n",
			wantSub: "sub-urls",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := updateConfigTestApp(t)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			w := postConfig(t, app, noGroupsConfig(tc.extra))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("非法全局来源应 400，实际 %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.wantSub) {
				t.Fatalf("错误文案应点名 %s，实际 body=%s", tc.wantSub, w.Body.String())
			}
			if tc.secret != "" && strings.Contains(w.Body.String(), tc.secret) {
				t.Fatalf("响应不得回显 URL 查询串中的凭据，实际 body=%s", w.Body.String())
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatal("被拒绝的全局来源配置仍写入了磁盘")
			}
		})
	}
}

// TestUpdateConfigAcceptsGlobalSourcesEdges 锁定新增来源校验的边界：
// 有分组时全局来源被忽略（与 subctl 一致，不阻塞保存）；无分组时合法来源、
// 无来源与显式空数组保持 200（不搬 subctl 的「至少一个来源」总量闸）。
func TestUpdateConfigAcceptsGlobalSourcesEdges(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{
			name:    "有分组时忽略非法全局来源",
			content: globalEnumConfig("sub-urls:\n  - 'file:///etc/passwd'\n"),
		},
		{
			name:    "无分组合法全局来源",
			content: noGroupsConfig("sub-urls:\n  - 'https://example.com/sub.yaml'\n"),
		},
		{
			name:    "无分组无来源仍可保存",
			content: noGroupsConfig(""),
		},
		{
			name:    "无分组显式空数组",
			content: noGroupsConfig("sub-urls: []\nsub-urls-remote: []\n"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := updateConfigTestApp(t)
			w := postConfig(t, app, tc.content)
			if w.Code != http.StatusOK {
				t.Fatalf("该边界应 200，实际 %d body=%s", w.Code, w.Body.String())
			}
		})
	}
}

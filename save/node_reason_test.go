package save

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// TestSaveGroupWritesReasonCodesAndStripsInternals 走真实 SaveGroup，
// 锁定协议/地区/端口非法原因码、旧兼容 skipped 归 unknown 且不伪造中文原因，
// alive/slow 不输出原因码，公开 YAML 不含内部键。
func TestSaveGroupWritesReasonCodesAndStripsInternals(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "reason-codes", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	results := []check.Result{
		{Proxy: map[string]any{
			"name": "proto-skip", "type": "ss", "server": "10.0.0.1", "port": 8388,
			"cipher": "aes-256-gcm", "password": "p",
			"skipped": true, "_state": "skipped",
			"_state_reason":      "协议 ss 在过滤列表内",
			"_state_reason_code": "protocol_filter",
		}},
		{Proxy: map[string]any{
			"name": "region-skip", "type": "ss", "server": "10.0.0.2", "port": 8388,
			"cipher": "aes-256-gcm", "password": "p",
			"skipped": true, "_state": "skipped",
			"_state_reason":      "地区不在允许列表内",
			"_state_reason_code": "region_filter",
		}},
		{Proxy: map[string]any{
			"name": "bad-port", "type": "ss", "server": "10.0.0.3", "port": 0,
			"cipher": "aes-256-gcm", "password": "p",
		}},
		{Proxy: map[string]any{
			"name": "legacy-skip", "type": "ss", "server": "10.0.0.4", "port": 8388,
			"cipher": "aes-256-gcm", "password": "p", "skipped": true,
		}},
		{Proxy: map[string]any{
			"name": "alive-stale-code", "type": "ss", "server": "10.0.0.5", "port": 8388,
			"cipher": "aes-256-gcm", "password": "p",
			"_state": "alive", "_state_reason_code": "protocol_filter",
		}},
		{Proxy: map[string]any{
			"name": "slow-stale-code", "type": "ss", "server": "10.0.0.6", "port": 8388,
			"cipher": "aes-256-gcm", "password": "p",
			"_state": "slow", "_state_reason": "速度低于门槛", "_state_reason_code": "region_filter",
		}},
	}
	SaveGroup(grp, results, nil)

	data, err := os.ReadFile(filepath.Join(groupDir, "nodes-view.json"))
	if err != nil {
		t.Fatalf("nodes-view.json 缺失: %v", err)
	}
	var view struct {
		Total   int `json:"total"`
		Alive   int `json:"alive"`
		Skipped int `json:"skipped"`
		Slow    int `json:"slow"`
		Nodes   []struct {
			Server     string `json:"server"`
			State      string `json:"state"`
			Reason     string `json:"reason"`
			ReasonCode string `json:"reason_code"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(data, &view); err != nil {
		t.Fatalf("nodes-view.json 解析失败: %v\n%s", err, data)
	}
	if view.Total != 6 || view.Alive != 1 || view.Skipped != 4 || view.Slow != 1 {
		t.Fatalf("三态计数不符：total=%d alive=%d skipped=%d slow=%d，期望 6/1/4/1",
			view.Total, view.Alive, view.Skipped, view.Slow)
	}
	if view.Total != view.Alive+view.Skipped+view.Slow {
		t.Fatalf("total 不变式被破坏：total=%d alive=%d skipped=%d slow=%d",
			view.Total, view.Alive, view.Skipped, view.Slow)
	}

	type wantNode struct {
		state      string
		reason     string
		reasonCode string
	}
	want := map[string]wantNode{
		"10.0.0.1": {state: "skipped", reason: "协议 ss 在过滤列表内", reasonCode: "protocol_filter"},
		"10.0.0.2": {state: "skipped", reason: "地区不在允许列表内", reasonCode: "region_filter"},
		"10.0.0.3": {state: "skipped", reason: "端口非法", reasonCode: "port_invalid"},
		"10.0.0.4": {state: "skipped", reason: "", reasonCode: "unknown"},
		"10.0.0.5": {state: "alive", reason: "", reasonCode: ""},
		"10.0.0.6": {state: "slow", reason: "速度低于门槛", reasonCode: ""},
	}
	gotServers := make(map[string]bool, len(view.Nodes))
	for _, n := range view.Nodes {
		w, ok := want[n.Server]
		if !ok {
			t.Errorf("nodes-view 出现未预期节点: %+v", n)
			continue
		}
		gotServers[n.Server] = true
		if n.State != w.state || n.Reason != w.reason || n.ReasonCode != w.reasonCode {
			t.Errorf("节点 %s = {state:%q reason:%q reason_code:%q}，期望 {state:%q reason:%q reason_code:%q}",
				n.Server, n.State, n.Reason, n.ReasonCode, w.state, w.reason, w.reasonCode)
		}
	}
	if len(gotServers) != len(want) {
		t.Errorf("nodes-view 节点集合不完整：实际 %v，期望 %d 个", gotServers, len(want))
	}

	var raw struct {
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("nodes-view 原始结构解析失败: %v", err)
	}
	for _, n := range raw.Nodes {
		server, _ := n["server"].(string)
		if server == "10.0.0.5" || server == "10.0.0.6" {
			if _, exists := n["reason_code"]; exists {
				t.Fatalf("alive/slow 节点不应输出 reason_code，实际 %v", n)
			}
		}
	}

	allYAML, err := os.ReadFile(filepath.Join(groupDir, "all.yaml"))
	if err != nil {
		t.Fatalf("all.yaml 缺失: %v", err)
	}
	if !strings.Contains(string(allYAML), "alive-stale-code") {
		t.Fatalf("all.yaml 应包含本轮 alive 节点，实际:\n%s", allYAML)
	}
	if strings.Contains(string(allYAML), "_state_reason_code") {
		t.Fatalf("all.yaml 不得包含内部原因码键:\n%s", allYAML)
	}
	allRaw, err := os.ReadFile(filepath.Join(groupDir, "all-raw.yaml"))
	if err != nil {
		t.Fatalf("all-raw.yaml 缺失: %v", err)
	}
	if !strings.Contains(string(allRaw), "proto-skip") || !strings.Contains(string(allRaw), "legacy-skip") {
		t.Fatalf("all-raw.yaml 应保留原始节点，实际:\n%s", allRaw)
	}
	if strings.Contains(string(allRaw), "_state_reason_code") {
		t.Fatalf("all-raw.yaml 不得包含内部原因码键:\n%s", allRaw)
	}
}

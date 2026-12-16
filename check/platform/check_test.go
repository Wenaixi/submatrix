package platform

import (
	"context"
	"net/http"
	"os"
	"testing"
)

// requireNetwork 是外网测试的统一门控。
//
// 【修复 2026-12-04】同目录的 cloudflare_test.go 早已有 NETWORK_TEST 门控，
// 但本文件与 speed_test.go 三条测试没有 —— 无网络环境下必然失败，
// 让「全仓测试」这条基线不可信（每次都要人工分辨哪条红是环境问题）。
func requireNetwork(t *testing.T) {
	t.Helper()
	if os.Getenv("NETWORK_TEST") == "" {
		t.Skip("跳过外网测试（设置 NETWORK_TEST=1 启用）")
	}
}

func TestCheckGemini(t *testing.T) {
	requireNetwork(t)
	client := &http.Client{}

	status, err := CheckGemini(context.Background(), client)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	t.Logf("Region: %s | IsEU: %v | Access: %v", status.Region, status.IsEU, status.Access)

	if status.Region == "" {
		t.Error("expected non-empty Region")
		return
	}

	// 模拟 check.go 标签生成逻辑，nodeCountry 为节点 IP 归属（留空模拟一致/不一致两种场景）
	for _, nodeCountry := range []string{status.Region, "XX"} {
		tag := geminiTag(status, nodeCountry)
		t.Logf("nodeCountry=%-4s → tag=%q", nodeCountry, tag)
	}
}

// geminiTag 与 check.go 中标签生成逻辑保持一致
func geminiTag(g GeminiStatus, nodeCountry string) string {
	if g.Region == "" {
		return ""
	}
	switch g.Access {
	case AccessBlocked:
		return ""
	case AccessSuspect:
		return "GMˀ"
	default: // AccessNormal
		tag := "GM"
		if g.IsEU {
			tag = "GM⁻"
		}
		if g.Region != nodeCountry {
			tag = tag + "-" + g.Region
		}
		return tag
	}
}

func TestCheckCopilot_Success(t *testing.T) {
	requireNetwork(t)
	// 使用默认 http.Client
	client := &http.Client{}

	Copilot, CopilotAPI, err := CheckCopilot(context.Background(), client)

	if err != nil {
		t.Fatal(err)
	}

	t.Logf("Copilot API: %v", CopilotAPI)

	if !Copilot {
		t.Errorf("expected true, got false")
	}
}

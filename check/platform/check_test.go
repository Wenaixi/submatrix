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

	// Gemini 标签逻辑已抽到 check.GeminiTag（生产 platformTagsFor 共用同一函数），
	// 五态表驱动在 check 包内 TestGeminiTag 覆盖；此处仅保留外网冒烟。
	_ = status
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

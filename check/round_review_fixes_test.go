package check

// 本轮审查循环修复的回归测试：
//   - cc-S1 全局合并报告的 check_info 必须用整轮口径，不能是最后一组的值
//   - cc-S2 https 组代理必须显式拒绝，不得静默按明文 HTTP CONNECT 发送凭据
//   - cc-S3 私网拒绝日志的 name 字段必须是节点名，不是类型断言的 bool

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestGlobalReportCheckInfoSpansWholeRound 锁定 cc-S1：
// CheckStartTime/CheckDuration/CheckTrafficTotal/UP/DOWN/TotalBytes 都是组级值，
// 每组被覆盖，而 WriteGlobalAnalysisReport 在所有组之后才跑。全局报告若继续读
// 这些包级值，check_info 只会是最后一组的时间与流量，与同文件的全局 alive_count
// 口径矛盾。
func TestGlobalReportCheckInfoSpansWholeRound(t *testing.T) {
	var captured []byte
	origSave := saveStats
	saveStats = func(b []byte, _ string, _ string) error {
		captured = append([]byte(nil), b...)
		return nil
	}
	defer func() { saveStats = origSave }()

	// 保存并还原组级包变量（生产里由最后一组写入）。
	oldStart, oldDur, oldTraffic := CheckStartTime, CheckDuration, CheckTrafficTotal
	oldUP, oldDOWN, oldBytes := UP.Load(), DOWN.Load(), TotalBytes.Load()
	oldEnd := GetCheckEndTime()
	defer func() {
		CheckStartTime, CheckDuration, CheckTrafficTotal = oldStart, oldDur, oldTraffic
		UP.Store(oldUP)
		DOWN.Store(oldDOWN)
		TotalBytes.Store(oldBytes)
		SetCheckEndTime(oldEnd)
	}()

	ResetGlobalAliveNodes() // 轮次入口：清零轮级统计并记开始时间
	// 第一组结束：流量并入轮级累计。
	addRoundTraffic(100, 200, 300)
	// 最后一组结束：组级值被覆盖成 12s / 900 字节。
	CheckStartTime = time.Now()
	CheckDuration = 12 * time.Second
	CheckTrafficTotal = "900 B"
	UP.Store(400)
	DOWN.Store(500)
	TotalBytes.Store(900)
	addRoundTraffic(400, 500, 900)

	// 把轮开始时间拨到 10 分钟前：断言整轮耗时而不是最后一组的 12s。
	roundStatsMu.Lock()
	roundStartTime = time.Now().Add(-10 * time.Minute)
	roundStatsMu.Unlock()

	CollectGroupAliveNodes([]Result{{Proxy: map[string]any{
		"name": "🇺🇸US_1|A", "type": "http", "server": "1.2.3.4", "port": 443,
	}}}, "g1")

	WriteGlobalAnalysisReport(1)
	body := string(captured)
	if !strings.Contains(body, "check_duration_raw: 600") {
		t.Fatalf("全局报告耗时应为整轮 600s，不能是最后一组的 12s；报告片段: %.600s", body)
	}
	if !strings.Contains(body, "check_traffic_total_raw: 1200") {
		t.Fatalf("全局报告流量应为整轮累加 1200，不能是最后一组的 900；报告片段: %.600s", body)
	}
	if !strings.Contains(body, "check_traffic_upload_raw: 500") ||
		!strings.Contains(body, "check_traffic_download_raw: 700") {
		t.Fatalf("全局报告上行/下行应为整轮累加 500/700；报告片段: %.600s", body)
	}
	ResetGlobalAliveNodes()
}

// TestNewGroupProxyDialerRejectsHTTPS 锁定 cc-S2：
// 当前 CONNECT 实现只建明文 TCP，https 代理必须先与代理完成 TLS 握手。
// 不支持就必须显式报错，绝不能把 Proxy-Authorization 明文发出去。
func TestNewGroupProxyDialerRejectsHTTPS(t *testing.T) {
	if d, err := NewGroupProxyDialer("https://user:pass@127.0.0.1:8443"); err == nil {
		t.Fatalf("https 组代理应显式报错，不得静默按明文 HTTP CONNECT 处理，得到 %#v", d)
	}
	if _, err := NewGroupProxyDialer("ftp://127.0.0.1:21"); err == nil {
		t.Fatal("未知 scheme 应报错，不能一律当 HTTP 明文代理")
	}
}

// TestCreateClientPrivateTargetLogUsesNodeName 锁定 cc-S3：
// 私网拒绝日志用于定位「哪个节点被拦」，name 字段不能是类型断言的 ok（bool）。
func TestCreateClientPrivateTargetLogUsesNodeName(t *testing.T) {
	old := config.Current()
	config.Store(&config.Config{AllowPrivateTargets: false})
	t.Cleanup(func() { config.Store(old) })

	var buf strings.Builder
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })

	if c := CreateClient(map[string]any{
		"name": "🇭🇰HK_1|内网", "type": "ss", "server": "127.0.0.1",
		"port": 8388, "cipher": "aes-128-gcm", "password": "x",
	}, 500); c != nil {
		c.Close()
		t.Fatal("私网目标应被拒绝")
	}
	out := buf.String()
	if !strings.Contains(out, "HK_1") {
		t.Fatalf("拒绝日志应包含节点名；实际日志: %s", out)
	}
	if strings.Contains(out, "name=true") || strings.Contains(out, "name=false") {
		t.Fatalf("name 字段不能是类型断言的 bool；实际日志: %s", out)
	}
}

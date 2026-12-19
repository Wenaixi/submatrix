package check

import (
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestR5IPRiskBudgetSegments 锁定 iprisk 单许可最坏串行公式：
// max(1,N)+1（GetProxyCountry：MeAPI 重试 + 主客户端）+ MediaCheckMaxRetries
// （CheckIPRisk 的 withRetry 轮数），默认 3 时为 max(1,N)+4。
func TestR5IPRiskBudgetSegments(t *testing.T) {
	for _, tc := range []struct{ n, want int }{
		{0, 5}, {1, 5}, {2, 6}, {3, 7}, {6, 10}, {9, 13},
	} {
		if got := ipriskBudgetSegments(tc.n); got != tc.want {
			t.Fatalf("ipriskBudgetSegments(%d)=%d，期望 %d（max(1,N)+1+%d）", tc.n, got, tc.want, MediaCheckMaxRetries)
		}
	}
	// N 不能恒过：重试次数增加时最坏段数不得减少。
	for n := 1; n <= 8; n++ {
		if ipriskBudgetSegments(n) < ipriskBudgetSegments(n-1) {
			t.Fatalf("ipriskBudgetSegments 随 N 递减：N=%d", n)
		}
	}
}

// TestR5MediaGateBudgetExact 锁定动态预算精确公式：
// max(MaxRetries×serialRequestsPerAttempt, ipriskBudgetSegments(N))×t + 120s。
// N=6 时至少 10t+120s（旧固定公式 9t+120s 会低估）；默认 N=3 保持旧值。
func TestR5MediaGateBudgetExact(t *testing.T) {
	for _, tm := range []int{1, 10, 30} {
		for _, n := range []int{0, 1, 3, 5, 6, 9} {
			serial := max(MediaCheckMaxRetries*serialRequestsPerAttempt, ipriskBudgetSegments(n))
			want := time.Duration(tm)*time.Second*time.Duration(serial) +
				time.Duration(MediaCheckMaxRetries-1)*60*time.Second
			if got := mediaGateBudget(tm, n); got != want {
				t.Fatalf("mediaGateBudget(%d,%d)=%v，期望 %v", tm, n, got, want)
			}
		}
	}
	// 默认配置保持不变：N=3 精确等于旧公式 9t+120s。
	if got, want := mediaGateBudget(10, 3), time.Duration(MediaCheckMaxRetries*serialRequestsPerAttempt)*10*time.Second+120*time.Second; got != want {
		t.Fatalf("默认 N=3 预算 %v，应与旧公式一致 %v", got, want)
	}
	// 关键下限：N=6 至少 10t+120s。
	if got := mediaGateBudget(10, 6); got < 10*time.Second+120*time.Second {
		t.Fatalf("N=6 预算 %v 应 ≥10t+120s", got)
	}
	// 预算随 N 单调不减。
	for n := 1; n <= 8; n++ {
		if mediaGateBudget(10, n) < mediaGateBudget(10, n-1) {
			t.Fatalf("预算随 N 递减：N=%d", n)
		}
	}
}

// TestR5MediaGateBudgetFromConfig 锁定生产入口真的读配置：
// sub-urls-retry=6 时预算必须按 10 段算，写死默认值即红。
func TestR5MediaGateBudgetFromConfig(t *testing.T) {
	old := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = old })

	config.GlobalConfig = &config.Config{SubUrlsReTry: 6}
	if got, want := mediaGateBudgetFromConfig(10), 10*10*time.Second+120*time.Second; got != want {
		t.Fatalf("N=6 配置下生产预算 %v，期望 %v", got, want)
	}
	config.GlobalConfig = &config.Config{SubUrlsReTry: 3}
	if got, want := mediaGateBudgetFromConfig(10), 9*10*time.Second+120*time.Second; got != want {
		t.Fatalf("N=3 配置下生产预算 %v，期望 %v", got, want)
	}
	config.GlobalConfig = nil
	if got, want := mediaGateBudgetFromConfig(10), 9*10*time.Second+120*time.Second; got != want {
		t.Fatalf("配置未加载时预算 %v，期望默认 %v", got, want)
	}
}

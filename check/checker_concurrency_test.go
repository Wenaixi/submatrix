package check

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestResultBufferSizeDecoupledFromSuccessLimit 锁定 CC-11：
// resultChan 容量只需覆盖在途结果，不能随用户填的 success-limit 巨型值分配。
func TestResultBufferSizeDecoupledFromSuccessLimit(t *testing.T) {
	cases := []struct {
		limit int32
		media int
		want  int
	}{
		{1_000_000_000, 8, 8}, // 巨大上限不得放大缓冲
		{2, 8, 2},             // 小上限仍是有效约束
		{0, 8, 8},             // 不限制 → 自动值
		{-5, 8, 8},            // 负数按自动值（make 负数会 panic）
		{0, 0, 1},             // 防御性下限
	}
	for _, c := range cases {
		if got := resultBufferSize(c.limit, c.media); got != c.want {
			t.Fatalf("resultBufferSize(%d, %d) = %d，期望 %d", c.limit, c.media, got, c.want)
		}
	}
}

// TestConcurrencyFieldsAppliedIndependently 锁定 CC-12：
// 三个并发字段必须逐项生效，不能因另两项为 0 就把显式值一并退回自动模式。
func TestConcurrencyFieldsAppliedIndependently(t *testing.T) {
	mustConfigForTest(t)
	oldAlive, oldSpeed, oldMedia := config.Current().AliveConcurrent,
		config.Current().SpeedConcurrent, config.Current().MediaConcurrent
	oldConc := config.Current().Concurrent
	defer func() {
		config.Mutate(func(c *config.Config) { c.AliveConcurrent = oldAlive })
		config.Mutate(func(c *config.Config) { c.SpeedConcurrent = oldSpeed })
		config.Mutate(func(c *config.Config) { c.MediaConcurrent = oldMedia })
		config.Mutate(func(c *config.Config) { c.Concurrent = oldConc })
	}()
	config.Mutate(func(c *config.Config) { c.Concurrent = 50 })
	grp := config.ResolvedGroupConfig{Name: "g"}

	// 基准：三项全自动
	config.Mutate(func(c *config.Config) { c.AliveConcurrent, c.SpeedConcurrent, c.MediaConcurrent = 0, 0, 0 })
	base := NewProxyChecker(500, grp)

	// 只填测活：该值必须生效，测速/媒体保持自动
	wantAlive := min(base.aliveConcurrent+3, 500)
	config.Mutate(func(c *config.Config) { c.AliveConcurrent = wantAlive })
	pc := NewProxyChecker(500, grp)
	if pc.aliveConcurrent != wantAlive {
		t.Fatalf("只填 alive-concurrent 时应用显式值 %d，实得 %d（被静默忽略）", wantAlive, pc.aliveConcurrent)
	}
	if pc.speedConcurrent != base.speedConcurrent {
		t.Fatalf("speed 应保持自动值 %d，实得 %d", base.speedConcurrent, pc.speedConcurrent)
	}
	if pc.mediaConcurrent != base.mediaConcurrent {
		t.Fatalf("media 应保持自动值 %d，实得 %d", base.mediaConcurrent, pc.mediaConcurrent)
	}

	// 只填媒体：同理
	config.Mutate(func(c *config.Config) { c.AliveConcurrent = 0 })
	config.Mutate(func(c *config.Config) { c.MediaConcurrent = 7 })
	pc2 := NewProxyChecker(500, grp)
	if pc2.mediaConcurrent != 7 {
		t.Fatalf("只填 media-concurrent 时应用显式值 7，实得 %d", pc2.mediaConcurrent)
	}
	if pc2.aliveConcurrent != base.aliveConcurrent {
		t.Fatalf("alive 应保持自动值 %d，实得 %d", base.aliveConcurrent, pc2.aliveConcurrent)
	}
}

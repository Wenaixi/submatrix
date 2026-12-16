package check

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check/platform"
)

func retryable429After(d time.Duration) error {
	return fmt.Errorf("wrap: %w", &platform.RetryableStatusError{
		StatusCode: 429, RetryAfter: d, Source: "test",
	})
}

func TestYourRetryAfterTests(t *testing.T) {
	if d := platform.RetryAfterFromError(retryable429After(2 * time.Second)); d != 2*time.Second {
		t.Fatalf("前置：RetryAfterFromError 应取到 2s，实得 %v", d)
	}

	// 退避下限：Retry-After=2s 时，实际等待 = max(expBackoff,RetryAfter) 封顶 60s。
	if w := retryWaitDuration(1, retryable429After(2*time.Second)); w < 2*time.Second || w > 60*time.Second {
		t.Fatalf("attempt=1+RetryAfter=2s 等待 %v 应在 [2s,60s]", w)
	}
	if w := retryWaitDuration(2, retryable429After(2*time.Second)); w < 2*time.Second || w > 60*time.Second {
		t.Fatalf("attempt=2+RetryAfter=2s 等待 %v 应在 [2s,60s]", w)
	}
	// 封顶 60s。
	if w := retryWaitDuration(1, retryable429After(120*time.Second)); w != 60*time.Second {
		t.Fatalf("RetryAfter=120s 应封顶 60s，实得 %v", w)
	}
	// 非 429：保持原有量级（i=1:200~500ms，i=2:800~1100ms），且抖动允许。
	if w := retryWaitDuration(1, errors.New("plain")); w < 200*time.Millisecond || w > 500*time.Millisecond {
		t.Fatalf("非429 attempt=1 等待 %v 应保持原量级 200~500ms", w)
	}
	if w := retryWaitDuration(2, errors.New("plain")); w < 800*time.Millisecond || w > 1100*time.Millisecond {
		t.Fatalf("非429 attempt=2 等待 %v 应保持原量级 800~1100ms", w)
	}

	// 行为级下限：假 fn 前两轮返 429+RetryAfter=2s、第三轮成功，
	// 墙钟应 >= 两段重试等待下限（真睡约 4s），且恰调用 3 次。
	{
		calls := 0
		start := time.Now()
		err := withRetry(context.Background(), func() error {
			calls++
			if calls <= 2 {
				return retryable429After(2 * time.Second)
			}
			return nil
		})
		el := time.Since(start)
		if err != nil {
			t.Fatalf("第三轮应成功，实得 err=%v", err)
		}
		if calls != 3 {
			t.Fatalf("应恰 3 次（MediaCheckMaxRetries 不变），实得 %d", calls)
		}
		if el < 4*time.Second {
			t.Fatalf("429+RetryAfter=2s 两段等待下限应 >=4s，实得 %v", el)
		}
	}

	// ctx 取消可中断等待：已取消 ctx 时第 2 轮前应立即返回，不真睡下限。
	{
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		start := time.Now()
		err := withRetry(ctx, func() error {
			calls++
			return retryable429After(2 * time.Second)
		})
		el := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("已取消 ctx 应返回 context.Canceled，实得 %v", err)
		}
		if calls != 1 {
			t.Fatalf("取消后不应再调 fn，应恰 1 次，实得 %d", calls)
		}
		if el >= 1*time.Second {
			t.Fatalf("ctx 取消后应立即返回，实得耗时 %v", el)
		}
	}
}

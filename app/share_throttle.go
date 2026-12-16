package app

// 加密分享密码失败退避（APPWEB-3）：复刻 loginThrottle 的窗口+冷却语义。
// 此前 sub-verify 桶只有 60/min 固定窗口重置，无累计封禁，可永久续杯猜解。
// 本桶参数对齐登录：5 次失败 / 10 分钟窗口 / 5 分钟冷却；来源用 getClientIP。
// allow 预占、成功清零、失败计数——语义与登录一致。

import (
	"sync"
	"time"
)

const (
	shareThrottleMaxFailures = 5
	shareThrottleWindow      = 10 * time.Minute
	shareThrottleCooldown    = 5 * time.Minute
	shareThrottleMaxEntries  = 4096
)

type shareThrottleEntry struct {
	failures     int
	pending      int
	firstFailure time.Time
	blockedUntil time.Time
}

type shareThrottle struct {
	lock    sync.Mutex
	entries map[string]*shareThrottleEntry
	// nowFn 可注入以便测试冷却到期（沿用 login_throttle 的可测写法思路）。
	nowFn func() time.Time
}

func (t *shareThrottle) now() time.Time {
	if t.nowFn != nil {
		return t.nowFn()
	}
	return time.Now()
}

func (t *shareThrottle) allow(source string) bool {
	now := t.now()
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.entries == nil {
		t.entries = make(map[string]*shareThrottleEntry)
	}
	st := t.entries[source]
	if st != nil && now.Before(st.blockedUntil) {
		return false
	}
	expired := st != nil && (!st.blockedUntil.IsZero() || now.Sub(st.firstFailure) > shareThrottleWindow)
	if expired && st.pending == 0 {
		delete(t.entries, source)
		st = nil
	} else if expired {
		st.failures = 0
		st.blockedUntil = time.Time{}
		st.firstFailure = now
	}
	if st == nil {
		if len(t.entries) >= shareThrottleMaxEntries {
			t.gcLocked(now)
			if len(t.entries) >= shareThrottleMaxEntries {
				return false
			}
		}
		t.entries[source] = &shareThrottleEntry{firstFailure: now, pending: 1}
		return true
	}
	if st.failures+st.pending >= shareThrottleMaxFailures {
		return false
	}
	st.pending++
	return true
}

func (t *shareThrottle) fail(source string) bool {
	now := t.now()
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.entries == nil {
		t.entries = make(map[string]*shareThrottleEntry)
	}
	st := t.entries[source]
	if st == nil {
		if len(t.entries) >= shareThrottleMaxEntries {
			t.gcLocked(now)
			if len(t.entries) >= shareThrottleMaxEntries {
				return false
			}
		}
		st = &shareThrottleEntry{firstFailure: now}
		t.entries[source] = st
	} else if now.Sub(st.firstFailure) > shareThrottleWindow {
		st.firstFailure = now
		st.failures = 1
		st.blockedUntil = time.Time{}
		if st.pending > 0 {
			st.pending--
		}
		return true
	} else if st.pending > 0 {
		st.pending--
	}
	st.failures++
	if st.failures >= shareThrottleMaxFailures {
		st.blockedUntil = now.Add(shareThrottleCooldown)
	}
	return true
}

func (t *shareThrottle) release(source string) {
	t.lock.Lock()
	defer t.lock.Unlock()
	st := t.entries[source]
	if st == nil || st.pending == 0 {
		return
	}
	st.pending--
	if st.failures == 0 && st.pending == 0 && st.blockedUntil.IsZero() {
		delete(t.entries, source)
	}
}

func (t *shareThrottle) success(source string) {
	t.lock.Lock()
	defer t.lock.Unlock()
	delete(t.entries, source)
}

func (t *shareThrottle) gcLocked(now time.Time) {
	for k, st := range t.entries {
		if st.pending == 0 && now.Sub(st.firstFailure) > shareThrottleWindow && now.After(st.blockedUntil) {
			delete(t.entries, k)
		}
	}
}

// 包级单例：加密分享两入口共用同一桶，防止换端点绕过。
var globalShareThrottle = &shareThrottle{entries: make(map[string]*shareThrottleEntry)}

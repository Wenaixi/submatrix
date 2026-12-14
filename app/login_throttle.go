package app

// 本文件实现登录失败的按来源退避。
//
// 为什么需要：登录校验走 bcrypt cost 12，单次约 200-400ms。这个「慢」本身是
// 防离线爆破的正确设计，但它同时让登录接口成为廉价的 DoS 开关——
// 攻击者只需并发打几千次错误密码，CPU 就被 bcrypt 吃满，正常管理操作随之卡死。
//
// 策略取舍：
//   - 按来源（IP）计数，不用全局计数器：单管理员模型下，一个来源被限流
//     不该影响另一个来源登录，也让「管理员自己输错几次」不会拖累别人。
//   - 达到阈值后在冷却期内直接 429，不再执行 bcrypt（这才是省 CPU 的关键，
//     否则「限流了但每次仍跑 bcrypt」等于没限）。
//   - 冷却期到期自动恢复：一次误操作不能把管理员永久锁在门外。
//   - 成功登录清零。
//
// 内存上限：条目数封顶，超出时先清一遍已过期的，仍超则失败关闭：
// 新来源直接拒绝（不跑 bcrypt）。绝不整体重置——重置会把已封禁来源
// 的记录一起清掉，攻击者灌满 4096 个来源即可解封自己（见 fail 注释）。
// 按来源记录的条目只与活跃攻击源数量相关，记录本身只有几个字节，
// 不需要 LRU。

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	// loginThrottleMaxFailures 是同一来源在窗口内允许的连续失败次数。
	// 取 5：正常人手滑两三次不会触发，脚本爆破会立刻被拦。
	loginThrottleMaxFailures = 5
	// loginThrottleWindow 是失败计数的滑动窗口。
	loginThrottleWindow = 10 * time.Minute
	// loginThrottleCooldown 是达到阈值后的封禁时长。
	loginThrottleCooldown = 5 * time.Minute
	// loginThrottleMaxEntries 是记录表的条目上限；表满且清不出空间时
	// allow 对新来源返回 false（失败关闭），不重置整表。
	loginThrottleMaxEntries = 4096
)

// loginThrottleEntry 是单个来源的失败记录。
type loginThrottleEntry struct {
	failures     int
	firstFailure time.Time
	blockedUntil time.Time
}

// loginThrottle 是按来源的登录失败记录表。
type loginThrottle struct {
	lock    sync.Mutex
	entries map[string]*loginThrottleEntry
}

// loginThrottle 是 App 字段（见 app.go）。

// allow 判断该来源当前是否允许执行登录校验。
// 返回 false 表示应直接返回 429，且不执行 bcrypt。
func (t *loginThrottle) allow(source string, now time.Time) bool {
	t.lock.Lock()
	defer t.lock.Unlock()

	st := t.entries[source]
	if st == nil {
		// 表已满且清不出过期条目时，对新来源失败关闭。
		//
		// 此前这里无条件放行：攻击者换新 IP 即可让每次请求都先跑完
		// bcrypt（200-400ms CPU），表满后 fail() 又记不下新来源，
		// 限流在「新来源」这个最常见的攻击形态下完全失效。
		if len(t.entries) >= loginThrottleMaxEntries {
			t.gcLocked(now)
			if len(t.entries) >= loginThrottleMaxEntries {
				return false
			}
		}
		return true
	}
	if now.Before(st.blockedUntil) {
		return false
	}
	// 冷却已过：清掉封禁状态，允许重试（计数从零重新开始）
	if !st.blockedUntil.IsZero() {
		delete(t.entries, source)
		return true
	}
	// 窗口已过：旧计数不再具有参考价值
	if now.Sub(st.firstFailure) > loginThrottleWindow {
		delete(t.entries, source)
		return true
	}
	return true
}

// fail 记录一次失败，达到阈值时设置冷却截止时间。
// 返回 false 表示记录表已满且无法腾出空间，调用方应直接拒绝这次登录。
func (t *loginThrottle) fail(source string, now time.Time) bool {
	t.lock.Lock()
	defer t.lock.Unlock()

	if len(t.entries) >= loginThrottleMaxEntries {
		t.gcLocked(now)
		// 清理后仍然满：说明正被大量活跃来源灌表。
		// 此时**不能整体重置**——那会把已经封禁的来源一起清空，
		// 攻击者只需用 4096 个不同 IP 打一轮即可解除自己的封禁，
		// 限流就彻底失效。安全默认必须是失败关闭：拒绝新来源的记录请求。
		if len(t.entries) >= loginThrottleMaxEntries {
			return false
		}
	}

	st := t.entries[source]
	if st == nil || now.Sub(st.firstFailure) > loginThrottleWindow {
		st = &loginThrottleEntry{firstFailure: now}
		t.entries[source] = st
	}
	st.failures++
	if st.failures >= loginThrottleMaxFailures {
		st.blockedUntil = now.Add(loginThrottleCooldown)
	}
	return true
}

// success 清除该来源的失败记录。
func (t *loginThrottle) success(source string) {
	t.lock.Lock()
	defer t.lock.Unlock()
	delete(t.entries, source)
}

// gcLocked 清理已过期的条目。调用方必须已持有锁。
// 注意：这里只删过期的，绝不整体重置——重置会让被限流的攻击者
// 通过灌表解除自身封禁（见 fail 的注释）。
func (t *loginThrottle) gcLocked(now time.Time) {
	for k, st := range t.entries {
		expired := now.Sub(st.firstFailure) > loginThrottleWindow &&
			now.After(st.blockedUntil)
		if expired {
			delete(t.entries, k)
		}
	}
}

// loginThrottle 惰性初始化，避免 App 字面量构造（测试里很常见）漏填字段就 panic。
func (app *App) loginThrottleState() *loginThrottle {
	app.loginThrottleOnce.Do(func() {
		app.loginThrottle = &loginThrottle{entries: make(map[string]*loginThrottleEntry)}
	})
	return app.loginThrottle
}

// rejectThrottled 是 429 的统一响应。
// 返回 true 表示已写出响应，调用方应直接 return。
func rejectThrottled(c *gin.Context) bool {
	c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
		"error": "登录失败次数过多，请稍后再试",
	})
	return true
}

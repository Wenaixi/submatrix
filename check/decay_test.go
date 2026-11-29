package check

import (
	"testing"
)

// 原测试是「打印对比表 + 只在超过 1000 时报错」的伪测试：
//   else { t.Log("测试通过") }   —— 把「没失败」自我宣告为通过
// 且上界写死 1000，与函数真实的 base+amp 无关，任何回归都不会被捕获。
//
// 函数语义（见 decay.go）：结果 = base + amp * kernel(x)，
// kernel 满足 kernel(0)=0、kernel(∞)=1，因此：
//   f(0) = base；上界 = base+amp；下界 = base；且单调递增。

// 所有衰减函数共有的不变式。
func checkDecayInvariants(t *testing.T, name string, fn DecayFunc, amp, base float64) {
	t.Helper()

	lower := RoundInt(base)
	upper := RoundInt(base + amp)

	// f(0) 必须等于 base（kernel(0)=0）
	if got := RoundInt(fn(0)); got != lower {
		t.Errorf("%s: f(0) = %d，期望等于 base %d", name, got, lower)
	}

	prev := lower
	for x := 1000.0; x <= 100000; x += 1000 {
		v := RoundInt(fn(x))
		if v > upper {
			t.Errorf("%s: f(%v) = %d 超过上界 %d", name, x, v, upper)
		}
		if v < lower {
			t.Errorf("%s: f(%v) = %d 低于下界 %d", name, x, v, lower)
		}
		// kernel 单调递增，因此结果也必须单调不减
		if v < prev {
			t.Errorf("%s: 非单调，f(%v) = %d 小于前一点 %d", name, x, v, prev)
		}
		prev = v
	}

	// 大 x 时应向 上界 逼近，但不要求逼近到 99%：对数衰减收敛很慢
	// （kernel = ln(1+kx)/(1+ln(1+kx))，x=1e7、k=0.01 时 kernel≈0.92），
	// 这里只校验「已进入区间上部」，避免用不成立的期望去卡一个正确的实现。
	near := RoundInt(fn(1e7))
	if near < upper*60/100 || near > upper {
		t.Errorf("%s: f(1e7) = %d 应落在 [上界的 60%%, 上界 %d] 内", name, near, upper)
	}
}

func TestDecayInvariants(t *testing.T) {
	const amp = 500.0
	const base = 100.0

	funcs := []struct {
		name string
		fn   DecayFunc
	}{
		{"exp", NewExpDecay(amp, 0.001, base)},
		{"log", NewLogDecay(amp, 0.01, base)},
		{"power", NewPowerDecay(amp, 1.1, 32.0, base)},
		{"inv", NewInverseDecay(amp, 50.0, base)},
		{"tanh", NewTanhDecay(amp, 0.0004, base)},
	}

	for _, f := range funcs {
		checkDecayInvariants(t, f.name, f.fn, amp, base)
	}
}

// 具体取值：固定输入必须出固定结果，防止「参数调了但不变式仍成立」的静默漂移。
func TestLogDecayConcreteValues(t *testing.T) {
	fn := NewLogDecay(400, 0.005, 400)

	// kernel(0)=0 → f(0)=base=400
	if got := RoundInt(fn(0)); got != 400 {
		t.Errorf("x=0 应为 base 400，实际 %d", got)
	}
	// kernel(∞)→1，但对数衰减收敛慢：x=1e7、k=0.005 时 kernel≈0.92 → f≈766
	if got := RoundInt(fn(1e7)); got < 700 || got > 800 {
		t.Errorf("x 很大时应落在 [700, 800]（上界 800），实际 %d", got)
	}
	// 单调性抽查
	prev := 400
	for x := 100.0; x <= 10000; x += 100 {
		v := RoundInt(fn(x))
		if v < prev || v > 800 {
			t.Errorf("x=%v 时 %d 越界或非单调（前值 %d）", x, v, prev)
		}
		prev = v
	}
}

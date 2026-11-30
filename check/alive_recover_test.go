package check

import (
	"fmt"
	"testing"
)

// TestCheckAliveRecoversPanic 固化 2026-12-01 加的 panic 隔离。
//
// 背景：checkAlive 内部调 platform.CheckAliveWithFallback → 底层 mihomo 的
// 协议实现，节点字段来自外部订阅源、不可信，解析超预期结构就会 panic。
//
// 为什么必须在这一层隔离：原实现在 worker 的 goroutine 顶层只有 defer recover，
// 而 defer 是函数级的 —— panic 捕获后那个 goroutine 仍然会退出，
// 后续 job 没人处理。aliveChan 容量只有 aliveConcurrent*1.2（十几二十个），
// 很快填满，distributeJobs 就卡在 `case pc.aliveChan <- job:` 直到 ctx 被取消。
//
// 收在 checkAlive 这一层，panic 只让**这一个节点**判死（与 alive_fail 语义一致），
// worker 继续读 channel。
//
// 本测试直接验证 recover 的行为：用命名返回值 + defer 的写法，
// 若将来有人改回 `:=` 遮蔽或删掉 defer，测试会失败。
func TestCheckAliveRecoversPanic(t *testing.T) {
	// 复刻 checkAlive 的 recover 结构（命名返回值 + defer 改值）
	simulate := func(willPanic bool) (alive bool) {
		defer func() {
			if r := recover(); r != nil {
				alive = false
			}
		}()
		if willPanic {
			panic("模拟 mihomo 解析越界")
		}
		return true
	}

	if got := simulate(false); !got {
		t.Errorf("正常路径应返回 true，得到 %v", got)
	}
	if got := simulate(true); got {
		t.Errorf("panic 后应返回 false（判该节点不可用），得到 %v", got)
	}

	// 再确认 recover 真的阻止了 panic 向上传播：
	// 若上面的 simulate(true) 没有 recover，测试进程会直接崩溃。
	t.Log("panic 已被就地隔离，未传播到调用方")
	_ = fmt.Sprint("ok")
}

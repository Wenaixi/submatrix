package check

import (
	"context"
	"testing"
)

// TestLeakPathsConsistent 锁定回滚语义的最小面（助手直调）：
// speed 取消与 slow 的真驱动在 r3_leak_realpath_test.go（经 runSpeedStage 入口）；
// direct/skipped panic 因正常节点不可达注入（只能畸形触发），删手搓 defer 复刻，
// 改由 AST 接线断言 TestRollbackWiringAST 认 rollbackCountedJob，见 helperASTOnly。
func TestLeakPathsConsistent(t *testing.T) {
	newPC := func() *ProxyChecker {
		Available.Store(0)
		return &ProxyChecker{pt: NewProgressTracker(10), historyChan: make(chan map[string]any, 10)}
	}
	occupiedJob := func(pc *ProxyChecker) *ProxyJob {
		job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
		job.countedAvail.Store(true)
		pc.incrementAvailable()
		pc.tryCountAliveTrue(job)
		return job
	}
	assertZero := func(t *testing.T, pc *ProxyChecker, label string) {
		t.Helper()
		if pc.available.Load() != 0 || Available.Load() != 0 {
			t.Fatalf("%s: available 未回滚 实例=%d 包级=%d", label, pc.available.Load(), Available.Load())
		}
		if pc.pt.aliveDone.Load() != 0 || pc.pt.aliveSuccess.Load() != 0 {
			t.Fatalf("%s: alive 计数未回滚 done=%d succ=%d", label, pc.pt.aliveDone.Load(), pc.pt.aliveSuccess.Load())
		}
	}
	// drainedResults 计已投递 collector 的条数（slow 入 results 另计，此处只验名额口径）。
	drainHist := func(pc *ProxyChecker) {
		for len(pc.historyChan) > 0 {
			<-pc.historyChan
		}
	}

	// speed 取消与 slow 两路的真驱动（runSpeedStage 入口）见
	// TestSpeedStageCtxCancelRealPath / TestSpeedStageSlowRealPath。
	// 本表只保留助手最小语义：占名额计活后经统一助手回滚三计数归零、重复回滚不倒扣。
	// direct/skipped panic 不可达注入（正常节点 scoreAndRecycle/resultChan 不 panic），
	// 不再手搓 defer 复刻；接线由 TestRollbackWiringAST（认 rollbackCountedJob）+ 
	// TestDirectSkippedPanicASTOnly 说明兜底。
	t.Run("helper_rollback_once", func(t *testing.T) {
		pc := newPC()
		job := occupiedJob(pc)
		pc.rollbackCountedJob(job)
		assertZero(t, pc, "统一助手")
		pc.rollbackCountedJob(job)
		assertZero(t, pc, "统一助手二次")
		drainHist(pc)
	})
	_ = context.Background
}

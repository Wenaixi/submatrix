package check

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// CurrentStepName 用于 UI 显示当前阶段名称
var CurrentStepName atomic.Value
var Processed atomic.Uint32
var AliveCount atomic.Uint32 // 已测活总数（成功+失败）

// ProgressWeight 不同检测阶段的进度权重
type ProgressWeight struct {
	alive float64
	speed float64
	media float64
}

// ProgressTracker 存储每个阶段的检测进度信息
type ProgressTracker struct {
	totalJobs    atomic.Int32 // 恒定总任务数（ETA 与状态接口读此值）
	displayTotal atomic.Int32 // 阶段显示分母（refreshStage 写，与恒定总数分开）

	// 已检测数量（执行完计数）
	aliveDone atomic.Int32
	speedDone atomic.Int32
	mediaDone atomic.Int32

	// skippedDone 是协议过滤直通的节点数：单独计数，不占 SuccessLimit、
	// 不计 aliveSuccess（它没有真正测活，save 只把它写进 all-raw）。
	skippedDone atomic.Int32

	// 成功数量（通过计数）
	aliveSuccess atomic.Int32
	// aliveSuccessTotal 是测活成功数的单调累计（只增不减），供阶段推进判定。
	// aliveSuccess 会被测速阶段的 slow/达限回滚扣减（RollbackAliveSuccess），
	// FinishAliveStage 若直接读它，可能把「已交棒」误判成「无活节点」而提前终结进度。
	aliveSuccessTotal atomic.Int32
	speedSuccess      atomic.Int32

	// 当前处于 测活-测速-媒体检测 阶段
	currentStage atomic.Int32

	// 确保进度条输出完成
	finalized atomic.Bool

	// renameActive 记录本轮检测是否有任一重命名子项生效（UnifyName/EnhancedTag/NodePrefix）。
	// 替代旧的全局配置.RenameNode——那个读的是全局而非组级，不一致。
	renameActive atomic.Bool

	finishAliveOnce sync.Once
}

// SetRenameActive 记录本轮是否有任一重命名子项生效。
// 替代旧的全局配置.RenameNode（那是全局而非组级，不一致）。
func (pt *ProgressTracker) SetRenameActive(active bool) {
	pt.renameActive.Store(active)
}

// RenameActive 返回本轮重命名子项是否生效。
func (pt *ProgressTracker) RenameActive() bool {
	return pt.renameActive.Load()
}

// NewProgressTracker 初始化进度追踪器并重置外部原子变量。
func NewProgressTracker(total int) *ProgressTracker {
	pt := &ProgressTracker{}
	if total > math.MaxInt32 {
		total = math.MaxInt32
	}
	pt.totalJobs.Store(int32(total))
	pt.displayTotal.Store(int32(total))
	pt.currentStage.Store(0)

	ProxyCount.Store(uint32(total))
	Progress.Store(0)
	Available.Store(0)

	// 初始化进度权重
	progressWeight = getCheckWeight(speedON, mediaON)

	// 默认阶段名（根据配置）
	mode := config.Current().ProgressMode
	if mode == "stage" {
		CurrentStepName.Store("测活")
	} else {
		CurrentStepName.Store("进度")
	}

	return pt
}

// TotalJobs 返回恒定总任务数，供 ETA 与状态接口读取。
func (pt *ProgressTracker) TotalJobs() int32 {
	if pt == nil {
		return 0
	}
	return pt.totalJobs.Load()
}

// DisplayTotal 返回当前阶段显示分母。
func (pt *ProgressTracker) DisplayTotal() int32 {
	if pt == nil {
		return 0
	}
	return pt.displayTotal.Load()
}

func (pt *ProgressTracker) setDisplayTotal(n int32) {
	pt.displayTotal.Store(n)
}

// getCheckWeight 根据启用的检查来确定进度权重的分配。
func getCheckWeight(speedON, mediaON bool) ProgressWeight {
	w := ProgressWeight{alive: 85, speed: 10, media: 5} // 默认权重 (全部开启时)

	switch {
	case !speedON && !mediaON:
		w = ProgressWeight{alive: 100, speed: 0, media: 0}
	case !speedON:
		w = ProgressWeight{alive: 80, speed: 0, media: 20}
	case !mediaON:
		w = ProgressWeight{alive: 70, speed: 30, media: 0}
	}

	return w
}

// CountAlive 标记一个存活检测已完成，并更新进度。
func (pt *ProgressTracker) CountAlive(success bool) {
	pt.aliveDone.Add(1)
	Processed.Add(1)
	AliveCount.Add(1)
	if success {
		pt.aliveSuccess.Add(1)
		pt.aliveSuccessTotal.Add(1)
	}
	pt.refresh()
}

// RollbackAliveSuccess 回滚一次已计的 CountAlive(true)：与 CountAlive 数值对称递减。
// 仅由 abandonJob 在 countedAvail CAS 成功（确曾占名额并计活）时调用，保证
// aliveDone/aliveSuccess 与 results 分母一致；不单独暴露给普通路径。
func (pt *ProgressTracker) RollbackAliveSuccess() {
	for {
		cur := pt.aliveDone.Load()
		if cur <= 0 {
			break
		}
		if pt.aliveDone.CompareAndSwap(cur, cur-1) {
			break
		}
	}
	for {
		cur := pt.aliveSuccess.Load()
		if cur <= 0 {
			break
		}
		if pt.aliveSuccess.CompareAndSwap(cur, cur-1) {
			break
		}
	}
	for {
		cur := Processed.Load()
		if cur == 0 {
			break
		}
		if Processed.CompareAndSwap(cur, cur-1) {
			break
		}
	}
	for {
		cur := AliveCount.Load()
		if cur == 0 {
			break
		}
		if AliveCount.CompareAndSwap(cur, cur-1) {
			break
		}
	}
	pt.refresh()
}

// CountSkipped 记录一个协议过滤直通节点：它不是 alive，不占成功名额，
// 只计入独立的 skipped 进度（进度条把它当已处理，但不进入测速/媒体分母）。
func (pt *ProgressTracker) CountSkipped() {
	pt.skippedDone.Add(1)
	pt.refresh()
}

// CountSpeed 标记一个速度测试已完成，并更新进度。
func (pt *ProgressTracker) CountSpeed(success bool) {
	pt.speedDone.Add(1)
	if success {
		pt.speedSuccess.Add(1)
	}
	pt.refresh()
}

// CountMedia 标记一个媒体检测已完成，并更新进度。
func (pt *ProgressTracker) CountMedia() {
	pt.mediaDone.Add(1)
	pt.refresh()
}

// switchStage 切换进度阶段并清空 ETA 速率窗口：
// Progress 会从上一阶段的值换成新阶段的小数字，旧样本必须丢弃（CC-07）。
func (pt *ProgressTracker) switchStage(stage int32) {
	pt.currentStage.Store(stage)
	resetRateSamples()
}

// FinishAliveStage 在所有存活检测完成后，将追踪器转换到下一阶段。
func (pt *ProgressTracker) FinishAliveStage() {
	pt.finishAliveOnce.Do(func() {
		// 判据用单调累计而非可回滚的 aliveSuccess：测速并发中的 slow/达限
		// 回滚会在测活 wg.Wait 之后继续扣减 aliveSuccess，用它判会误终结进度。
		aliveSucc := int(pt.aliveSuccessTotal.Load())
		// 如果没有活节点，直接结束
		if aliveSucc <= 0 && (speedON || mediaON) {
			pt.Finalize()
			return
		}

		// 根据配置动态决定下一个阶段
		if speedON {
			pt.switchStage(1) // 进入测速阶段
		} else if mediaON {
			pt.switchStage(2) // 跳过测速，直接进入媒体检测阶段
		}

		if !speedON && !mediaON && pt.renameActive.Load() {
			pt.switchStage(-1)
		}

		pt.refresh()
	})
}

// FinishSpeedStage 在所有速度测试完成后，将追踪器转换到媒体检测阶段。
func (pt *ProgressTracker) FinishSpeedStage() {
	if !mediaON {
		if pt.renameActive.Load() {
			pt.switchStage(-1)
		}
		pt.refresh()
		return
	}
	speedSucc := int(pt.speedSuccess.Load())
	if speedON && speedSucc <= 0 {
		pt.Finalize()
		return
	}

	// 切换为媒体检测阶段
	if mediaON {
		pt.switchStage(2)
	} else {
		pt.Finalize()
	}

	pt.refresh()
}

// Finalize 确保进度被标记为 100% 完成。
func (pt *ProgressTracker) Finalize() {
	pt.finalized.Store(true)
	// 强制设置为 100%。终态写恒定总数：阶段刷新可能已把 ProxyCount 归零
	// （例如零活节点直接进入测速阶段），沿用 ProxyCount 会留下
	// Progress=1 而 ProxyCount=0 的矛盾终态。
	total := int(pt.totalJobs.Load())
	if total <= 0 {
		total = 1 // 防止除以0
	}
	ProxyCount.Store(uint32(total))
	pt.setDisplayTotal(int32(total))
	Progress.Store(uint32(total))
	pt.refresh()
}

// refresh 根据所选算法更新进度的统一入口。
func (pt *ProgressTracker) refresh() {
	// Finalize 之后进度已定格：refreshStage 不认 finalized，
	// 继续刷新会把 100% 改回阶段内的小数值（阶段模式与动态模式都会走到）。
	if pt.finalized.Load() {
		return
	}
	switch config.Current().ProgressMode {
	case "stage":
		pt.refreshStage()
	default:
		pt.refreshDynamic()
	}
}

// refreshDynamic 根据各阶段完成率的加权和来计算进度，支持中途停止信号
func (pt *ProgressTracker) refreshDynamic() {
	stopped := Successlimited.Load() || ForceClose.Load() || ProcessResults.Load() || pt.finalized.Load()

	// 1. 确定计算基数（分母）
	// 如果触发了限制（成功数达到 or 强制关闭），分母不再是总订阅数，而是“实际已测活数”
	// 这样进度条会瞬间适配到剩余任务上。
	realTotal := int(pt.totalJobs.Load())

	// 处理停止信号
	if stopped {
		pt.refreshStage()
		return
	}

	if realTotal <= 0 {
		return
	}

	// skipped 直通也算「已处理」，否则大量协议过滤节点会让测活阶段进度永远到不了 100%。
	aliveDone := int(pt.aliveDone.Load() + pt.skippedDone.Load())
	speedDone := int(pt.speedDone.Load())
	mediaDone := int(pt.mediaDone.Load())

	aliveSucc := int(pt.aliveSuccess.Load())
	speedSucc := int(pt.speedSuccess.Load())

	// 2. 计算各阶段完成率 (0.0 - 1.0)
	// 限制最大值为 1.0，防止因异步计数导致瞬间溢出
	ratio := func(done, total int) float64 {
		if total <= 0 {
			return 0
		}
		if r := float64(done) / float64(total); r < 1.0 {
			return r
		}
		return 1.0
	}

	rAlive := ratio(aliveDone, realTotal)

	// 测速完成率：分母为测活成功数
	rSpeed := 0.0
	if aliveSucc > 0 {
		rSpeed = ratio(speedDone, aliveSucc)
	}

	// 媒体检测的分母：如果有测速，则是测速成功数；否则是存活数
	mediaBase := aliveSucc
	if speedON {
		mediaBase = speedSucc
	}
	rMedia := 0.0
	if mediaBase > 0 {
		rMedia = ratio(mediaDone, mediaBase)
	}

	// 3. 约束系数 (Constraint)
	// 后一阶段的总体贡献不能超过前一阶段的进度。
	// 例如：测活只完成了 10%，那么测速即使完成了 100% (相对于已活节点)，
	// 它对总进度的贡献也应该受限于测活的 10%。

	// P_Total = (rAlive * wAlive) + (rSpeed * wSpeed * rAlive) + (rMedia * wMedia * rSpeed * rAlive)
	// 这种级联乘法能保证进度条平滑，不会因为后一阶段任务量少而瞬间跳变。

	pAlive := rAlive * progressWeight.alive
	pSpeed := 0.0
	pMedia := 0.0

	if speedON {
		pSpeed = rSpeed * progressWeight.speed * rAlive
		if mediaON {
			pMedia = rMedia * progressWeight.media * rSpeed * rAlive
		}
	} else if mediaON {
		// 没测速，媒体检测直接受限于测活
		pMedia = rMedia * progressWeight.media * rAlive
	}

	finalPercent := pAlive + pSpeed + pMedia

	// 4. 映射回数值
	if pt.finalized.Load() {
		finalPercent = 100.0
	}

	// 为了兼容 GUI/CLI 显示，将百分比映射回 realTotal
	// ProxyCount 存储当前的“有效总数”
	ProxyCount.Store(uint32(realTotal))
	pt.setDisplayTotal(int32(realTotal))

	mapped := uint32(math.Ceil(finalPercent / 100.0 * float64(realTotal)))
	Progress.Store(min(mapped, uint32(realTotal)))
}

// refreshStage 分阶段算法：分母动态切换
func (pt *ProgressTracker) refreshStage() {
	stage := int(pt.currentStage.Load())

	switch stage {
	case 0: // 存活检测阶段
		CurrentStepName.Store("测活")
		total := uint32(pt.totalJobs.Load())
		// 如果在测活阶段就停止了（比如强制停止），修正总数显示
		if ForceClose.Load() || Successlimited.Load() {
			done := uint32(pt.aliveDone.Load() + pt.skippedDone.Load())
			if done > 0 {
				total = done
			}
		}

		// skipped 直通同样算已处理，与 refreshDynamic 同一口径。
		done := min(uint32(pt.aliveDone.Load()+pt.skippedDone.Load()), total)

		ProxyCount.Store(total)
		pt.setDisplayTotal(int32(total))
		Progress.Store(done)

	case 1: // 测速阶段
		CurrentStepName.Store("测速")
		// 分母：上一阶段(Alive)的成功数
		total := uint32(pt.aliveSuccess.Load())
		if total == 0 {
			ProxyCount.Store(0)
			pt.setDisplayTotal(0)
			Progress.Store(0)
			return
		}

		done := min(uint32(pt.speedDone.Load()), total)

		ProxyCount.Store(total)
		pt.setDisplayTotal(int32(total))
		Progress.Store(done)

	case 2: // 媒体检测阶段
		CurrentStepName.Store("媒体")
		// 分母：上一阶段的成功数
		var base int32
		if speedON {
			base = pt.speedSuccess.Load()
		} else {
			base = pt.aliveSuccess.Load()
		}
		total := uint32(base)
		if total == 0 {
			ProxyCount.Store(0)
			Progress.Store(0)
			pt.setDisplayTotal(0)
			return
		}

		done := min(uint32(pt.mediaDone.Load()), total)

		ProxyCount.Store(total)
		pt.setDisplayTotal(int32(total))
		Progress.Store(done)
	case -1: // 重命名阶段
		CurrentStepName.Store("重命名")
		base := Available.Load()
		if base == 0 {
			ProxyCount.Store(0)
			pt.setDisplayTotal(0)
			Progress.Store(0)
			return
		}
		done := min(uint32(pt.mediaDone.Load()), base)
		ProxyCount.Store(base)
		pt.setDisplayTotal(int32(base))
		Progress.Store(done)
	}

	// 处理停止信号下的显示文字
	if ProcessResults.Load() {
		total := uint32(pt.aliveDone.Load())
		if total == 0 {
			ProxyCount.Store(0)
			pt.setDisplayTotal(0)
			Progress.Store(0)
			return
		}

		done := min(uint32(pt.aliveDone.Load()), total)

		ProxyCount.Store(total)
		pt.setDisplayTotal(int32(total))
		Progress.Store(done)
	}
}

var progressDone chan struct{}
var progressFinished chan struct{}

// StartProgress 启动进度显示，暴露给外部以便统一管理进度条生命周期
func StartProgress() {
	if !config.Current().PrintProgress {
		return
	}
	progressDone = make(chan struct{})
	progressFinished = make(chan struct{})

	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-progressDone:
				fmt.Print(renderProgressString())
				fmt.Println()
				close(progressFinished)
				return
			case <-ticker.C:
				fmt.Print(renderProgressString())
			}
		}
	}()
}

// StopProgress 停止进度显示
func StopProgress() {
	if !config.Current().PrintProgress {
		return
	}
	if progressDone != nil {
		close(progressDone)
		<-progressFinished
		progressDone = nil
		progressFinished = nil
	}
}

// renderProgressString 计算并格式化进度条字符串。
func renderProgressString() string {
	currentChecked := int(Progress.Load())
	total := int(ProxyCount.Load())
	available := Available.Load()
	etaSec := ETASeconds.Load()
	step := ""

	// 获取阶段名称
	if s, ok := CurrentStepName.Load().(string); ok {
		step = s
	}

	var percent float64
	if total == 0 {
		if ProcessResults.Load() || step == "保存配置" || step == "发送通知" {
			percent = 100
		}
	} else {
		percent = float64(currentChecked) / float64(total) * 100
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}

	// ETA 后缀：-1=计算中, 0=完成/空闲不显示, >0=剩余时间
	etaSuffix := ""
	switch {
	case etaSec == -1:
		etaSuffix = " ETA: \033[90m--:--\033[0m"
	case etaSec > 0:
		etaSuffix = " ETA: \033[36m" + FormatEta(etaSec) + "\033[0m"
	}

	barWidth := 40
	barFilled := min(int(percent/100*float64(barWidth)), barWidth) // 先限制不超过 barWidth

	bar := strings.Repeat("=", barFilled) + ">"
	padding := max(barWidth-len(bar), 0)
	bar += strings.Repeat(" ", padding)

	return "\r" + step +
		": [" + bar + "] " +
		strconv.FormatFloat(percent, 'f', 1, 64) + "% " +
		"(" + strconv.Itoa(currentChecked) + "/" + strconv.Itoa(total) + ") " +
		"可用: \033[32m" + strconv.Itoa(int(available)) + "\033[0m" +
		etaSuffix
}

// pad2 补零到两位数
func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

// FormatEta 预计检测剩余时间格式化
func FormatEta(sec int64) string {
	if sec <= 0 {
		return "0s"
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60

	switch {
	case h > 0:
		return strconv.FormatInt(h, 10) + "h" +
			pad2(m) + "m" +
			pad2(s) + "s"
	case m > 0:
		return strconv.FormatInt(m, 10) + "m" +
			pad2(s) + "s"
	default:
		return strconv.FormatInt(s, 10) + "s"
	}
}

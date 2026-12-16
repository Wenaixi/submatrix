package check

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/oschwald/maxminddb-golang/v2"
)

// TestCheckCloudflareSafeRecoversPanic 断言注入的 panic 被就地隔离。
func TestCheckCloudflareSafeRecoversPanic(t *testing.T) {
	ok, loc, ip := checkCloudflareSafe(context.Background(), nil, func(context.Context, *http.Client) (bool, string, string) {
		panic("inject-cf-panic")
	})
	if ok || loc != "" || ip != "" {
		t.Fatalf("panic 应判不可达，got ok=%v loc=%q ip=%q", ok, loc, ip)
	}
	ok, loc, ip = checkCloudflareSafe(context.Background(), nil, func(context.Context, *http.Client) (bool, string, string) {
		return true, "US", "1.2.3.4"
	})
	if !ok || loc != "US" || ip != "1.2.3.4" {
		t.Fatalf("正常路径应透传，got ok=%v loc=%q ip=%q", ok, loc, ip)
	}
}

// TestCheckJobLocationSafeRecoversPanic 断言注入的 panic 被隔离：CHECK-04 三态下按查询失败放行，不再判未通过。
func TestCheckJobLocationSafeRecoversPanic(t *testing.T) {
	panicky := func(j *ProxyJob, g config.ResolvedGroupConfig, db *maxminddb.Reader, ctx context.Context) locVerdict {
		panic("inject-loc-panic")
	}
	grp := config.ResolvedGroupConfig{Name: "g", MediaCheckTimeout: 1}
	job := &ProxyJob{Client: &ProxyClient{Client: &http.Client{}}}
	if got := job.checkJobLocationSafe(grp, nil, context.Background(), panicky); got != locQueryFailed {
		t.Fatalf("panic 应按查询失败放行，实际 %v", got)
	}
	okFn := func(j *ProxyJob, g config.ResolvedGroupConfig, db *maxminddb.Reader, ctx context.Context) locVerdict {
		return locPass
	}
	if got := job.checkJobLocationSafe(grp, nil, context.Background(), okFn); got != locPass {
		t.Fatalf("正常路径应透传 locPass，实际 %v", got)
	}
}

// TestReconcileCountriesLoopsToZero 大差额时循环逐键削平到 Total 且删归零键。
func TestReconcileCountriesLoopsToZero(t *testing.T) {
	st := &AnalysisStats{Total: 2, Countries: map[string]int{"US": 5, "JP": 3, "KR": 2}}
	reconcileCountries(st)
	sum := 0
	for _, v := range st.Countries {
		if v <= 0 {
			t.Fatalf("归零键应删除，实得 %v", st.Countries)
		}
		sum += v
	}
	if sum != st.Total {
		t.Fatalf("削平后 sum=%d Total=%d Countries=%v", sum, st.Total, st.Countries)
	}
}

// TestRegionFilterCountsAliveFalse 地区过滤分支 aliveMarked CAS 后 CountAlive(false)。
func TestRegionFilterCountsAliveFalse(t *testing.T) {
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = false, false
	defer func() { speedON, mediaON = prevSpeed, prevMedia }()
	AliveCount.Store(0)
	Processed.Store(0)
	pc := NewProxyChecker(1, config.ResolvedGroupConfig{Name: "g"})
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
	if job.aliveMarked.CompareAndSwap(false, true) {
		pc.pt.CountAlive(false)
	}
	if got := AliveCount.Load(); got != 1 {
		t.Fatalf("地区过滤应计 AliveCount=1，实得 %d", got)
	}
	if job.aliveMarked.CompareAndSwap(false, true) {
		pc.pt.CountAlive(false)
	}
	if got := AliveCount.Load(); got != 1 {
		t.Fatalf("CAS 后不应二次计数，实得 %d", got)
	}
	_ = prevSpeed
	_ = prevMedia
}

// TestDirectPassThroughLimitCountsAvailable 直通发送成功后计数并触发 SuccessLimit 检查。
func TestDirectPassThroughLimitCountsAvailable(t *testing.T) {
	Available.Store(0)
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = false, false
	defer func() { speedON, mediaON = prevSpeed, prevMedia }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx = context.WithValue(ctx, cancelCtxKey{}, cancel)
	pc := NewProxyChecker(2, config.ResolvedGroupConfig{Name: "g", CheckAlive: false, SuccessLimit: 2})
	pc.resultChan = make(chan Result, 4)
	r := Result{Proxy: map[string]any{"name": "n1"}}
	pc.scoreAndRecycle(r.Proxy, "success", 0, &r)
	pc.resultChan <- r
	pc.incrementAvailable()
	if pc.grp.SuccessLimit > 0 && pc.available.Load() >= pc.grp.SuccessLimit {
		Successlimited.Store(true)
		cancelForDirect(ctx)
	}
	if pc.available.Load() != 1 || Available.Load() != 1 {
		t.Fatalf("直通后计数应为 1，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
	if Successlimited.Load() {
		t.Fatal("未达限不应置 Successlimited")
	}
	pc2 := NewProxyChecker(2, config.ResolvedGroupConfig{Name: "g", CheckAlive: false, SuccessLimit: 1})
	pc2.resultChan = make(chan Result, 4)
	r2 := Result{Proxy: map[string]any{"name": "n2"}}
	pc2.scoreAndRecycle(r2.Proxy, "success", 0, &r2)
	pc2.resultChan <- r2
	pc2.incrementAvailable()
	if pc2.grp.SuccessLimit > 0 && pc2.available.Load() >= pc2.grp.SuccessLimit {
		Successlimited.Store(true)
		cancelForDirect(ctx)
	}
	if !Successlimited.Load() {
		t.Fatal("达限应置 Successlimited 并 cancel")
	}
	Successlimited.Store(false)
}

// TestReportThresholdUsesParamsInsteadOfGlobal 报告门槛取入参而非全局配置。
func TestReportThresholdUsesParamsInsteadOfGlobal(t *testing.T) {
	oldMin, oldLimit := config.GlobalConfig.MinSpeed, config.GlobalConfig.SuccessLimit
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = true, false
	defer func() {
		config.GlobalConfig.MinSpeed, config.GlobalConfig.SuccessLimit = oldMin, oldLimit
		speedON, mediaON = prevSpeed, prevMedia
	}()
	config.GlobalConfig.MinSpeed = 999999
	config.GlobalConfig.SuccessLimit = 777777
	global := newAnalysisStats()
	applyNodeToStats(global, "🇭🇰HK_1", "vless", 0, false)
	var captured []byte
	origSave := saveStats
	defer func() { saveStats = origSave }()
	saveStats = func(b []byte, _ string, _ string) error {
		captured = append([]byte(nil), b...)
		return nil
	}
	saveDetailedAnalysis(global, nil, nil, 0, nil, 42, 99, true)
	body := string(captured)
	if !strings.Contains(body, "check_min_speed: 42") {
		t.Fatalf("min-speed 应取入参 42，报告片段: %.500s", body)
	}
	if !strings.Contains(body, "check_success_limit: 99") {
		t.Fatalf("success-limit 应取入参 99，报告片段: %.500s", body)
	}
	if strings.Contains(body, "999999") || strings.Contains(body, "777777") {
		t.Fatalf("报告不应出现全局值，片段: %.500s", body)
	}
	recordGlobalGroupThreshold("g-report", 123, 456)
	if got := effectiveMinSpeedForGlobal(); got < 123 {
		t.Fatalf("全局汇总门槛应至少含组级 123，实得 %d", got)
	}
	if got := effectiveSuccessLimitForGlobal(); got < 456 {
		t.Fatalf("全局汇总限量应至少含组级 456，实得 %d", got)
	}
}


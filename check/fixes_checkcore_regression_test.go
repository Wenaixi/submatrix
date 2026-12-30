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

// TestRegionFilterCountsAliveFalse 地区过滤分支（runAliveStage 实际调用的
// handleRegionFiltered）的副作用：计一次非存活，且明细带 skipped 状态与原因。
func TestRegionFilterCountsAliveFalse(t *testing.T) {
	AliveCount.Store(0)
	Processed.Store(0)
	pc := NewProxyChecker(1, config.ResolvedGroupConfig{Name: "g"})
	pc.resultChan = make(chan Result, 4)
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
	pc.handleRegionFiltered(job)
	if got := AliveCount.Load(); got != 1 {
		t.Fatalf("地区过滤应计 AliveCount=1，实得 %d", got)
	}
	if got := Processed.Load(); got != 1 {
		t.Fatalf("地区过滤应计 Processed=1，实得 %d", got)
	}
	select {
	case r := <-pc.resultChan:
		if r.Proxy["_state"] != "skipped" || r.Proxy["_state_reason"] == "" {
			t.Fatalf("明细应带 skipped 状态与原因，实得 %v", r.Proxy)
		}
	default:
		t.Fatal("地区过滤节点必须进入 resultChan")
	}
}

// TestDirectPassThroughLimitCountsAvailable 驱动真实 distributeJobs 的免检直通路径：
// 达到 success-limit 时必须置 Successlimited、取消 ctx，且不再投递。
func TestDirectPassThroughLimitCountsAvailable(t *testing.T) {
	mustConfigForTest(t)
	oldMode := config.Current().ProgressMode
	config.Mutate(func(c *config.Config) { c.ProgressMode = "stage" })
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = false, false
	prevLimited := Successlimited.Load()
	prevAvail := Available.Load()
	defer func() {
		config.Mutate(func(c *config.Config) { c.ProgressMode = oldMode })
		speedON, mediaON = prevSpeed, prevMedia
		Successlimited.Store(prevLimited)
		Available.Store(prevAvail)
	}()
	Available.Store(0)
	grp := config.ResolvedGroupConfig{Name: "g", CheckAlive: false, SuccessLimit: 1}
	pc := NewProxyChecker(3, grp)
	pc.resultChan = make(chan Result, 8)
	ctx, cancel := context.WithCancel(context.Background())
	ctx = context.WithValue(ctx, cancelCtxKey{}, cancel)
	defer cancel()
	proxies := []map[string]any{
		{"name": "n1", "type": "ss", "server": "1.1.1.1", "port": 443, "cipher": "aes-128-gcm", "password": "p1"},
		{"name": "n2", "type": "ss", "server": "2.2.2.2", "port": 443, "cipher": "aes-128-gcm", "password": "p2"},
		{"name": "n3", "type": "ss", "server": "3.3.3.3", "port": 443, "cipher": "aes-128-gcm", "password": "p3"},
	}
	pc.distributeJobs(proxies, ctx)
	if !Successlimited.Load() {
		t.Fatal("达限必须置 Successlimited（删掉该段本测必红）")
	}
	if ctx.Err() == nil {
		t.Fatal("达限必须 cancel ctx")
	}
	if got := pc.available.Load(); got != 1 {
		t.Fatalf("达限后成功名额应为 1，实得 %d", got)
	}
	if got := len(pc.resultChan); got != 1 {
		t.Fatalf("达限后只应投递 1 条结果，实得 %d", got)
	}
}

// TestReportThresholdUsesParamsInsteadOfGlobal 报告门槛取入参而非全局配置。
func TestReportThresholdUsesParamsInsteadOfGlobal(t *testing.T) {
	oldMin, oldLimit := config.Current().MinSpeed, config.Current().SuccessLimit
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = true, false
	defer func() {
		config.Mutate(func(c *config.Config) { c.MinSpeed, c.SuccessLimit = oldMin, oldLimit })
		speedON, mediaON = prevSpeed, prevMedia
	}()
	config.Mutate(func(c *config.Config) { c.MinSpeed = 999999 })
	config.Mutate(func(c *config.Config) { c.SuccessLimit = 777777 })
	global := newAnalysisStats()
	applyNodeToStats(global, "🇭🇰HK_1", "vless", 0, false, NodeTag{})
	var captured []byte
	origSave := saveStats
	defer func() { saveStats = origSave }()
	saveStats = func(b []byte, _ string, _ string) error {
		captured = append([]byte(nil), b...)
		return nil
	}
	saveDetailedAnalysis(global, nil, nil, 0, nil, 42, 99, true, nil)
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

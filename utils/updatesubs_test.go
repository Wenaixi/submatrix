package utils

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// hangServer 返回一个永不应答的服务器，以及关闭它的函数。
// 半开连接正是本条要防的形态：TCP 建好但不回响应，不触发任何 error 分支。
func hangServer(t *testing.T) *httptest.Server {
	t.Helper()
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	t.Cleanup(func() {
		close(block)
		srv.Close()
	})
	return srv
}

func shortenSubsTimeouts(t *testing.T) {
	t.Helper()
	origVersion, origProviders, origPut, origBudget := versionTimeout, providersTimeout, providerPutTimeout, updateSubsBudget
	versionTimeout = 100 * time.Millisecond
	providersTimeout = 100 * time.Millisecond
	providerPutTimeout = 100 * time.Millisecond
	updateSubsBudget = 300 * time.Millisecond
	t.Cleanup(func() {
		versionTimeout, providersTimeout, providerPutTimeout, updateSubsBudget = origVersion, origProviders, origPut, origBudget
	})
}

// 对应 glue-03：请求必须受 context 约束，否则半开连接会冻住整条流水线。
func TestMakeRequestHonoursContextDeadline(t *testing.T) {
	srv := hangServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	if _, err := makeRequest(ctx, srv.Client(), http.MethodGet, srv.URL); err == nil {
		t.Fatal("上下文超时后 makeRequest 仍返回成功")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("context 超时未生效，耗时 %v", elapsed)
	}
}

// U6 回归：响应体超上限必须报错，不得无界读入内存。
func TestMakeRequestRejectsOversizedBody(t *testing.T) {
	orig := maxAPIResponseBytes
	maxAPIResponseBytes = 8
	t.Cleanup(func() { maxAPIResponseBytes = orig })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("0123456789abcdef"))
	}))
	defer srv.Close()

	if _, err := makeRequest(context.Background(), srv.Client(), http.MethodGet, srv.URL); err == nil {
		t.Fatal("响应体超限必须报错")
	}
}

// 组循环里同步调用的是 UpdateSubs()，它自己必须带预算，
// 不能指望调用方额外传 context。
func TestUpdateSubsGivesUpOnHungAPI(t *testing.T) {
	srv := hangServer(t)

	origCfg := *config.GlobalConfig
	t.Cleanup(func() { *config.GlobalConfig = origCfg })
	config.GlobalConfig.MihomoAPIURL = srv.URL
	config.GlobalConfig.MihomoAPISecret = "test-secret"

	shortenSubsTimeouts(t)

	start := time.Now()
	err := UpdateSubs()
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("远端卡死时 UpdateSubs 必须返回错误，而不是静默返回")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("UpdateSubs 未在总预算内返回，耗时 %v", elapsed)
	}
}

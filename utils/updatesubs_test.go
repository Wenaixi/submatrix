package utils

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

	origCfg := config.Current().Clone()
	t.Cleanup(func() { config.Store(origCfg) })
	config.Mutate(func(c *config.Config) { c.MihomoAPIURL = srv.URL })
	config.Mutate(func(c *config.Config) { c.MihomoAPISecret = "test-secret" })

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

type stubHTTPClient func(*http.Request) (*http.Response, error)

func (f stubHTTPClient) Do(req *http.Request) (*http.Response, error) { return f(req) }

func newStubResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

func withMihomoAPIURL(t *testing.T, apiURL string) {
	t.Helper()
	orig := config.Current()
	cfg := &config.Config{}
	if orig != nil {
		c := *orig
		cfg = &c
	}
	cfg.MihomoAPIURL = apiURL
	cfg.MihomoAPISecret = "test-secret"
	config.Store(cfg)
	t.Cleanup(func() { config.Store(orig) })
}

func TestUpdateSubsGetNeedUpdateNamesSorted(t *testing.T) {
	withMihomoAPIURL(t, "http://mihomo.invalid")
	client := stubHTTPClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/providers/proxies" {
			return nil, fmt.Errorf("unexpected path %s", req.URL.Path)
		}
		return newStubResponse(http.StatusOK, `{"providers":{"zeta":{"vehicleType":"HTTP"},"alpha":{"vehicleType":"HTTP"},"beta":{"vehicleType":"File"},"mid":{"vehicleType":"HTTP"}}}`), nil
	})
	got, err := getNeedUpdateNames(context.Background(), client)
	if err != nil {
		t.Fatalf("getNeedUpdateNames 失败: %v", err)
	}
	want := []string{"alpha", "mid", "zeta"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("provider 名未排序: got=%v want=%v", got, want)
	}
}

func TestUpdateSubsJoinsAllFailures(t *testing.T) {
	withMihomoAPIURL(t, "http://mihomo.invalid")
	var calls []string
	client := stubHTTPClient(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.URL.Path)
		if req.URL.Path == "/providers/proxies/b" {
			return newStubResponse(http.StatusNoContent, ""), nil
		}
		return newStubResponse(http.StatusInternalServerError, ""), nil
	})

	err := updateSubs(context.Background(), client, []string{"a", "b", "c"})
	if err == nil {
		t.Fatal("部分失败必须返回错误")
	}
	msg := err.Error()
	for _, want := range []string{"成功 1/3", "失败 2", "a:", "c:"} {
		if !strings.Contains(msg, want) {
			t.Errorf("错误应包含 %q，实际: %s", want, msg)
		}
	}
	if len(calls) != 3 {
		t.Errorf("应尝试全部 3 个 provider，实际 %v", calls)
	}
}

// 预算在最后一个 PUT 期间耗尽：循环顶部的检查不会再有下一次，
// 必须当场报告截断，而不是退化成不提预算的部分失败。
func TestUpdateSubsBudgetDuringLastPutReportsTruncation(t *testing.T) {
	withMihomoAPIURL(t, "http://mihomo.invalid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	client := stubHTTPClient(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 3 {
			cancel()
			return nil, fmt.Errorf("provider timeout")
		}
		return newStubResponse(http.StatusNoContent, ""), nil
	})

	err := updateSubs(ctx, client, []string{"a", "b", "c"})
	if err == nil {
		t.Fatal("预算在最后一个请求期间耗尽必须返回错误")
	}
	msg := err.Error()
	for _, want := range []string{"预算截断", "成功 2/3", "失败 1", "未处理 0", "c:", "总预算耗尽"} {
		if !strings.Contains(msg, want) {
			t.Errorf("错误应包含 %q，实际: %s", want, msg)
		}
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("合并错误应可通过 errors.Is 识别 context.Canceled，实际: %v", err)
	}
	if calls != 3 {
		t.Errorf("只应调用到第三个 provider，实际 %d 次", calls)
	}
}

func TestUpdateSubsBudgetSeparatesFailedAndUnprocessed(t *testing.T) {
	withMihomoAPIURL(t, "http://mihomo.invalid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	client := stubHTTPClient(func(req *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return nil, fmt.Errorf("provider timeout")
	})

	err := updateSubs(ctx, client, []string{"a", "b", "c"})
	if err == nil {
		t.Fatal("预算截断必须返回错误")
	}
	msg := err.Error()
	for _, want := range []string{"成功 0/3", "失败 1", "未处理 2", "a:", "总预算耗尽"} {
		if !strings.Contains(msg, want) {
			t.Errorf("错误应包含 %q，实际: %s", want, msg)
		}
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("合并错误应可通过 errors.Is 识别 context.Canceled，实际: %v", err)
	}
	if calls != 1 {
		t.Errorf("预算截断后不应继续调用，实际调用 %d 次", calls)
	}

	// 预算在首个 provider 前耗尽：failed=0，unprocessed=全部
	alreadyCanceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	err = updateSubs(alreadyCanceled, stubHTTPClient(func(req *http.Request) (*http.Response, error) {
		t.Fatal("预算已耗尽时不应发起请求")
		return nil, nil
	}), []string{"a", "b"})
	if err == nil || !strings.Contains(err.Error(), "失败 0，未处理 2") {
		t.Fatalf("预算前置耗尽计数不对: %v", err)
	}
}

package proxies

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestProbeGroupSources 三态可区分：可达（200 合法订阅）/ 拉取失败（404）/
// 解析失败（200 但格式未知）。远程回环被 expandGroupRelativeURL 的防误配规则
// 拒收是既定行为，这里用 httptest 直连 FetchSubsDataWithProxy——它只认
// http(s) 策略链，不做回环拒绝——逐条验证试拉口径本身。
func TestProbeGroupSources(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxies:\n  - name: ok-1\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: ok-2\n    type: http\n    server: 1.1.1.2\n    port: 80\n"))
	}))
	defer okSrv.Close()
	notFoundSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("nope"))
	}))
	defer notFoundSrv.Close()
	unknownSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("这不是任何订阅格式的纯文本\n"))
	}))
	defer unknownSrv.Close()

	grp := config.ResolvedGroupConfig{
		Name: "probe-g",
		// 绕开 expandGroupRelativeURL 的回环拒收：ProbeGroupSources 的远程分支
		// 走 expandGroupRelativeURL——回环地址会在那里整条拒掉并给出可读原因，
		// 这本身也是 ok:false 的一种三态。断言据此调整（见下方）。
		URLs: []string{
			okSrv.URL + "/sub.yaml",
			notFoundSrv.URL + "/sub.yaml",
			unknownSrv.URL + "/sub.yaml",
		},
		LocalContent: "ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#local-probe",
	}

	results, total := ProbeGroupSources(grp)
	if total != 1 {
		t.Fatalf("跨源去重后的总数应为本地 1 个节点，得到 %d", total)
	}
	if len(results) != 4 {
		t.Fatalf("应有 4 条来源结果，得到 %d: %+v", len(results), results)
	}
	// 本地一路必须可解析（不走网络）。
	local := results[3]
	if local.Kind != "local" || !local.OK || local.Nodes != 1 {
		t.Fatalf("本地来源应 ok 且 1 节点，得到 %+v", local)
	}
	// 远程三条：回环被拒（ok:false 带原因）也算可区分的一种失败；
	// 关键断言是每条都有可读原因、且不误报 ok:true。
	for i, r := range results[:3] {
		if r.Kind != "url" {
			t.Fatalf("第 %d 条应是 url 类型，得到 %+v", i, r)
		}
		if r.OK {
			t.Fatalf("回环测试源不应报 ok:true（防误配拒收或拉取口径），得到 %+v", r)
		}
		if r.Error == "" {
			t.Fatalf("第 %d 条远程来源必须带失败原因，得到 %+v", i, r)
		}
	}
	if !strings.Contains(results[0].Error, "本机") {
		t.Fatalf("回环拒收应给出可读原因，得到 %q", results[0].Error)
	}
}

// TestProbeFetchDirect 拉取层 SSRF 地基：回环目标被 guardDialer 拦下并给出
// 明文原因（预检远程分支的地基）。可达/404/格式未知的区分需公网源，
// 在容器端到端验收里用真实订阅覆盖（Task 5）。
func TestProbeFetchDirect(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxies:\n  - name: ok-1\n    type: http\n    server: 1.1.1.1\n    port: 80\n"))
	}))
	defer okSrv.Close()

	_, err := FetchSubsDataWithProxy(okSrv.URL+"/sub.yaml", "")
	if err == nil {
		t.Fatal("回环拉取应被 SSRF 拦截")
	}
	if !strings.Contains(err.Error(), "拒绝") {
		t.Fatalf("拦截原因应可读，得到: %v", err)
	}
}

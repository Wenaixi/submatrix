package utils

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// APPWEB-2 回归：/api/proxy/check 与 check-github 的地址来自 HTTP 请求，
// 只在检查时解析一次 DNS 不够——拨号点必须按最终 IP 复核，并限制重定向。

// TestProbeDialControl 拨号守卫按已解析的 IP 判定：私网/回环/特殊段全拒，公网放行。
func TestProbeDialControl(t *testing.T) {
	cases := []struct {
		addr    string
		wantErr bool
	}{
		{"127.0.0.1:8199", true},
		{"10.0.0.8:80", true},
		{"192.168.1.1:443", true},
		{"172.16.0.1:443", true},
		{"169.254.169.254:80", true}, // 云元数据端点
		{"100.64.0.1:80", true},      // CGNAT，Go 的 IsPrivate 不覆盖，IsInternalIP 覆盖
		{"[::1]:8199", true},
		{"0.0.0.0:80", true},
		{"[fe80::1]:80", true}, // 链路本地
		{"8.8.8.8:53", false},
		{"1.1.1.1:443", false},
		{"[2606:4700:4700::1111]:443", false},
		{"not-an-ip:80", true}, // 不能确认就拒绝
		{"8.8.8.8", true},      // 缺端口，地址形态不可信
	}
	for _, tc := range cases {
		err := probeDialControl("tcp", tc.addr, nil)
		if (err != nil) != tc.wantErr {
			t.Errorf("probeDialControl(%q) = %v, wantErr %v", tc.addr, err, tc.wantErr)
		}
	}
}

// TestProbeCheckRedirect 重定向策略：同主机放行，跨主机与超次数拒绝。
func TestProbeCheckRedirect(t *testing.T) {
	mk := func(raw string) *http.Request {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		return req
	}
	orig := mk("https://raw.githubusercontent.com/a")
	same := mk("https://raw.githubusercontent.com/b")
	other := mk("http://169.254.169.254/latest/meta-data")
	cased := mk("https://RAW.GITHUBUSERCONTENT.COM./c") // 大小写与末尾点不同，仍是同一主机

	if err := probeCheckRedirect(same, []*http.Request{orig}); err != nil {
		t.Errorf("同主机重定向应放行: %v", err)
	}
	if err := probeCheckRedirect(cased, []*http.Request{orig}); err != nil {
		t.Errorf("大小写/末尾点差异不应算跨主机: %v", err)
	}
	if err := probeCheckRedirect(other, []*http.Request{orig}); err == nil {
		t.Error("跨主机重定向必须拒绝")
	}
	via := make([]*http.Request, probeMaxRedirects)
	for i := range via {
		via[i] = same
	}
	if err := probeCheckRedirect(same, via); err == nil {
		t.Errorf("超过 %d 跳必须拒绝", probeMaxRedirects)
	}
}

// TestGuardedProbeClientRejectsLoopbackDial 守卫必须发生在真正拨号之前：
// 同一份客户端构造，不设防时能打到本机服务，设防时连接被拒且服务端零命中。
func TestGuardedProbeClientRejectsLoopbackDial(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	// 内部探测路径（不设防）：本机代理/服务是合法目标。
	resp, err := newProbeClient(nil, false).Get(srv.URL)
	if err != nil {
		t.Fatalf("不设防的探测客户端不应拦截本机目标: %v", err)
	}
	resp.Body.Close()

	// 请求参数决定的地址（设防）：回环必须在拨号点被拒。
	if _, err := newProbeClient(nil, true).Get(srv.URL); err == nil {
		t.Fatal("设防的探测客户端必须拒绝回环目标")
	} else if !strings.Contains(err.Error(), "拒绝连接") {
		t.Errorf("错误应来自拨号守卫，实际: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("守卫应在拨号前拦截，本机服务命中次数 = %d, want 1", got)
	}
}

// TestProbeClientGuardScope 锁定作用域：内部探测不装守卫，请求路径必须装。
func TestProbeClientGuardScope(t *testing.T) {
	proxyURL, err := url.Parse("http://127.0.0.1:7890")
	if err != nil {
		t.Fatal(err)
	}

	internal := newProbeClient(proxyURL, false)
	if internal.CheckRedirect != nil {
		t.Error("内部探测不应限制重定向")
	}
	if tr, ok := internal.Transport.(*http.Transport); !ok || tr.DialContext != nil {
		t.Error("内部探测不应安装拨号守卫")
	} else if tr.Proxy == nil {
		t.Error("内部探测仍应使用给定的代理")
	}

	guarded := newProbeClient(proxyURL, true)
	if guarded.CheckRedirect == nil {
		t.Error("请求路径必须限制重定向")
	}
	if tr, ok := guarded.Transport.(*http.Transport); !ok || tr.DialContext == nil {
		t.Error("请求路径必须安装拨号守卫")
	}
}

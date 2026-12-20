package proxies

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/assets"
	"github.com/sinspired/checkip/pkg/ipinfo"
)

func TestGetAnalyzed(t *testing.T) {
	// 使用 subs-check-pro 自己的 assets 包
	db, err := assets.OpenMaxMindDB("")
	if err != nil {
		t.Fatalf("打开 MaxMind 数据库失败: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("关闭 MaxMind 数据库失败: %v", err)
		}
	}()

	// 用本地 httptest 固定出口 IP，杜绝真实外网依赖：
	// 8.8.8.8 在 MaxMind 库里有 US 记录，且不在 Cloudflare CDN 段，
	// 因此 GetAnalyzed 全程只做本地查询，不会再触碰 CF trace 或 ISP 接口。
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("8.8.8.8"))
	}))
	defer srv.Close()

	cli, err := ipinfo.New(
		ipinfo.WithHTTPClient(srv.Client()),
		ipinfo.WithDBReader(db),
		ipinfo.WithIPAPIs(srv.URL),
		ipinfo.WithGeoAPIs(),
	)
	if err != nil {
		t.Fatalf("创建 ipinfo 客户端失败: %v", err)
	}
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	loc, ip, countryCodeTag, _, err := cli.GetAnalyzed(ctx, "", "")
	if err != nil {
		t.Fatalf("GetAnalyzed 不应依赖外网: %v", err)
	}
	// 删掉 WithIPAPIs(srv.URL) 会回落默认外网源：命中数 0，本断言即红。
	if n := hits.Load(); n != 1 {
		t.Fatalf("必须命中注入的本地端点，实际 %d 次", n)
	}
	if loc != "US" || ip != "8.8.8.8" || countryCodeTag != "US²" {
		t.Fatalf("出口信息不符: loc=%q ip=%q tag=%q", loc, ip, countryCodeTag)
	}
}

func TestLookupGeoIPDataWithMMDB(t *testing.T) {
	// 使用 subs-check-pro 自己的 assets 包
	db, err := assets.OpenMaxMindDB("")
	if err != nil {
		t.Errorf("打开 MaxMind 数据库失败: %v", err)
		// 数据库打开失败时，设置为 nil，后续代码会处理这种情况
		db = nil
	}

	// 确保数据库在函数结束时关闭
	if db != nil {
		defer func() {
			if err := db.Close(); err != nil {
				t.Errorf("关闭 MaxMind 数据库失败: %v", err)
			}
		}()
	}

	cli, err := ipinfo.New(
		ipinfo.WithHTTPClient(&http.Client{}),
		ipinfo.WithDBReader(db),
	)
	if err != nil {
		t.Errorf("%s", fmt.Sprintf("创建 ipinfo 客户端失败: %s", err))
	}
	defer cli.Close()

	ip := "2a09:bac5:3988:263c::3cf:59"

	ipData := ipinfo.CreateIPDataFromIP(ip)

	_, err = cli.LookupGeoIPDataWithMMDB(ipData)
	if err != nil {
		t.Errorf("获取 MaxMind 数据失败: %v", err)
	} else {
		t.Logf("IP: %s, Country Code: %s, City: %s", ip, ipData.CountryCode, ipData.CountryName)
		if ipData.CountryCode == "" {
			t.Error("未能获取有效国家代码")
		}
	}
}

// fixedTransport 记录实际发出的请求头并返回固定响应，用来验证 UA 真的被发送。
type fixedTransport struct {
	body  string
	gotUA string
}

func (f *fixedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.gotUA = req.Header.Get("User-Agent")
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(f.body)),
	}, nil
}

// TestGetCFProxySendsUserAgent 回归 P3-F3：构造了带 UA 的 req 却调用 httpClient.Get，
// req 与 UA 实际从未被使用。GetEdgeOneProxy 是同一处缺陷，共用本断言。
func TestGetCFProxySendsUserAgent(t *testing.T) {
	rt := &fixedTransport{body: "fl=1\nloc=HK\nip=1.2.3.4\n"}
	loc, ip := GetCFProxy(&http.Client{Transport: rt})
	if loc != "HK" || ip != "1.2.3.4" {
		t.Fatalf("trace 解析结果不符: loc=%q ip=%q", loc, ip)
	}
	if rt.gotUA == "" || rt.gotUA == "Go-http-client/1.1" {
		t.Errorf("UA 未随请求发送，实际 %q", rt.gotUA)
	}
}

func TestGetEdgeOneProxySendsUserAgent(t *testing.T) {
	rt := &fixedTransport{body: `{"eo":{"geo":{"countryCodeAlpha2":"JP"},"clientIp":"5.6.7.8"}}`}
	loc, ip := GetEdgeOneProxy(&http.Client{Transport: rt})
	if loc != "JP" || ip != "5.6.7.8" {
		t.Fatalf("edgeone 解析结果不符: loc=%q ip=%q", loc, ip)
	}
	if rt.gotUA == "" || rt.gotUA == "Go-http-client/1.1" {
		t.Errorf("UA 未随请求发送，实际 %q", rt.gotUA)
	}
}

package platform

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestFetchCFTrace(t *testing.T) {
	// 本测试要真实访问 CfCdnApis 里的十几个公网地址，与同文件的
	// TestGetCFTrace 一样属于外网依赖测试，按本文件既有约定门控。
	//
	// 不门控的后果：整包测试并发跑时，十几个 URL 共享同一个 10 秒 ctx，
	// 网络稍慢就全部超时，测试随机失败；而单独跑往往能过。
	// 这种「单独过、整包挂」的不稳定比测试本身更耗时。
	if os.Getenv("NETWORK_TEST") == "" {
		t.Skip("跳过外网测试（设置 NETWORK_TEST=1 启用）")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	httpClient := &http.Client{}
	success := false
	for _, url := range CfCdnApis {
		loc, ip := FetchCFTrace(httpClient, ctx, url)
		if loc == "" || ip == "" {
			t.Logf("%s GetCFProxy 失败: loc=%s, ip=%s", url, loc, ip)
		} else {
			t.Logf("%s GetCFProxy 成功: loc=%s, ip=%s", url, loc, ip)
			success = true
		}
	}
	if !success {
		t.Error("GetCFProxy 失败: 所有 url 均未获取到 loc 和 ip")
	}
}

func TestGetCFTrace(t *testing.T) {
	// 需要真实外网访问 Cloudflare，设置 NETWORK_TEST=1 才运行
	if os.Getenv("NETWORK_TEST") == "" {
		t.Skip("跳过外网测试（设置 NETWORK_TEST=1 启用）")
	}
	httpClient := &http.Client{Timeout: 10 * time.Second}
	loc, ip := GetCFTrace(context.Background(), httpClient)
	if loc == "" || ip == "" {
		t.Error("FetchCFProxy 失败: 未获取 loc 和 ip")
	} else {
		t.Logf("FetchCFProxy 成功: location=%s, IP=%s", loc, ip)
	}
}

func TestCheckCloudflare(t *testing.T) {
	// 需要真实外网访问 cloudflare.com，设置 NETWORK_TEST=1 才运行
	if os.Getenv("NETWORK_TEST") == "" {
		t.Skip("跳过外网测试（设置 NETWORK_TEST=1 启用）")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	ok, loc, ip := CheckCloudflareCtx(context.Background(), client)
	if ok {
		t.Log("CheckCloudflare 成功访问")
		if loc != "" && ip != "" {
			t.Logf("Location: %s, IP: %s", loc, ip)
		} else {
			t.Log("cloudflare.com 成功访问, 未获取 loc 和 ip")
		}
	} else {
		if loc == "" && ip == "" {
			t.Log("cloudflare.com 成功访问, 未获取 loc 和 ip")
		} else {
			t.Errorf("CheckCloudflare 不可用节点: Location=%s, IP=%s", loc, ip)
		}
	}
}

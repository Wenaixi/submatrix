package platform

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestCheckXLiveRealEndpoint 是 PLATFORM-6 的环境门控真实端点集成测试。
//
// 来源端点契约：POST https://api.x.com/1.1/guest/activate.json
// Authorization: Bearer <X_BEARER_TOKEN>，2xx 且响应含非空 guest_token 判可用。
//
// 无 X_BEARER_TOKEN 时 Skip；有值时用该值临时覆盖 xBearer 打真实端点留证
// （200+guest_token 或明确状态码失败）。替身 httptest 测试只能证请求形态，
// 不能证 bearer 在真实端点被接受，故本测试只在显式给 token 时运行。
func TestCheckXLiveRealEndpoint(t *testing.T) {
	token := os.Getenv("X_BEARER_TOKEN")
	if token == "" {
		t.Skip("未设置 X_BEARER_TOKEN，跳过真实端点复测（契约：POST https://api.x.com/1.1/guest/activate.json）")
	}
	orig := xBearer
	xBearer = token
	t.Cleanup(func() { xBearer = orig })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ok, err := CheckX(ctx, &http.Client{Timeout: 15 * time.Second})
	if err != nil {
		// 网络层失败记为端点不可达，不判 bearer 失效（与生产日志口径一致）。
		t.Fatalf("端点不可达（网络层错误，非 bearer 失效证据）: %v", err)
	}
	if !ok {
		t.Fatal("真实端点确定性拒绝：节点不可用或 bearer 已轮换失效（见生产 Warn 日志）")
	}
	t.Log("真实端点复测通过：2xx 且 guest_token 非空")
}

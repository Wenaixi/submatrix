package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

// xBearer X 前端公开 web bearer（与 disney 内嵌 Bearer 同形，来源：X web 前端 bundle）。
// 端点契约：POST + Authorization: Bearer https://api.x.com/1.1/guest/activate.json。
// 无 bearer 的 GET/POST 在真实端点恒 403。R8 PLATFORM-6：仓内无真实端点实测留证
// （替身测试只能证请求形态）；失效时全体确定性 false 且不重试，靠下方 Warn 区分
var xBearer = "AAAAAAAAAAAAAAAAAAAAANRILgAAAAAAnNwIzUejRCOuH5E6I8xnZz4puTs%3D1Zv7ttfk8LF81IUqCOyRhJOvx3TQT8yAVw6LJP4WOPmWOSo3PAA"

// xProbeURL 用 guest token 接口探测 X（Twitter）是否可用。
//
// 为什么不探测主页：主页对多数地区都返回 200，地区封锁体现为 /i/flow/login
// 之类的拦截页，靠 URL 特征判断容易随前端改版失效；guest/activate.json 是
// 被封锁地区会直接拒绝的接口，状态码本身就能给结论。
var xProbeURL = "https://api.x.com/1.1/guest/activate.json"

// CheckX 检测 X（Twitter）是否可访问。
//
// 返回 (true, nil) 表示可用；(false, nil) 是不可重试的确定性结论；
// (false, err) 表示网络或上游暂时性故障，交给调用方的 withRetry。
//
// 消费侧 checkOnePlatform 已调用本函数（P-1 修复后）。
func CheckX(ctx context.Context, httpClient *http.Client) (bool, error) {
	req, cancel, err := newPlatformRequest(ctx, "POST", xProbeURL, nil)
	if err != nil {
		return false, err
	}
	defer cancel()
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+xBearer)

	resp, err := httpClient.Do(req)
	if err != nil {
		// PLATFORM-6 可观测：网络层失败 = 端点不可达（节点出口或上游网络），
		// 不是 bearer 失效；保持原样返回 err 交 withRetry，不改判定语义。
		slog.Debug("X guest token 端点不可达", "err", err)
		return false, err
	}
	defer resp.Body.Close()

	// 2xx 只作前置：必须读到非空 guest_token 才算可用（挑战页/改版空 JSON 同为 2xx）。
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		if err != nil {
			return false, err
		}
		var payload struct {
			GuestToken string `json:"guest_token"`
		}
		if err := json.Unmarshal(body, &payload); err != nil || strings.TrimSpace(payload.GuestToken) == "" {
			return false, nil
		}
		return true, nil
	}
	if retryableStatus(resp.StatusCode) {
		return false, fmt.Errorf("%w: x guest token http status %d", ErrRetryableStatus, resp.StatusCode)
	}
	// 403/403 之外的 4xx：明确拒绝，不重试。
	// PLATFORM-6 可观测：确定性拒绝 = 节点不可用或 bearer 已被轮换失效，
	// 全体静默 false 时靠此 Warn 留痕（不改判定语义）；仅记状态码不记正文。
	slog.Warn("X guest token 被确定性拒绝（节点不可用或 bearer 失效）", "status", resp.StatusCode)
	return false, nil
}

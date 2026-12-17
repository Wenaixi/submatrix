package platform

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/Wenaixi/submatrix/utils"
	"github.com/metacubex/mihomo/common/convert"
)

// ipRiskURL 包级变量便于测试替换端点（httptest），生产值为 scamalytics 查询页。
var ipRiskURL = "https://scamalytics.com/ip"

func CheckIPRisk(ctx context.Context, httpClient *http.Client, ip string) (string, error) {
	// TODO: 增加 "https://www.abuseipdb.com/check/${LOCAL_IP}"
	req, cancel, err := newPlatformRequest(ctx, "GET", utils.JoinURL(ipRiskURL, ip), nil)
	if err != nil {
		return "", err
	}
	defer cancel()
	req.Header.Set("User-Agent", convert.RandUserAgent())
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	// 非 200 必须作为失败返回：旧实现落到函数尾部的 return "", nil，
	// 与「解析失败」共用同一个出口，等于把 403/429/5xx 报成「IP 无风险」。
	// 429/5xx 是上游暂时不可用，走 ErrRetryableStatus 交 withRetry；
	// 确定性 4xx（如 403）口径不动，仍回普通 error。
	if resp.StatusCode != http.StatusOK {
		if retryableStatus(resp.StatusCode) {
			return "", retryableStatusErrorWithRetryAfter("scamalytics", resp.StatusCode, resp.Header)
		}
		return "", fmt.Errorf("scamalytics status %d", resp.StatusCode)
	}

	// 读取响应内容
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil && err != io.EOF {
		return "", err
	}
	bodyStr := string(body)
	_, after, ok := strings.Cut(bodyStr, "IP Fraud Risk API")
	if !ok {
		return "", fmt.Errorf("未找到IP Fraud Risk API")
	}

	// 按字段名解析，不再依赖固定行号。口径：status 仅作存在性门槛（缺失即失败），输出只取 score——既定口径，不改行为。
	score := reFraudScore.FindStringSubmatch(after)
	status := reFraudStatus.FindStringSubmatch(after)
	if len(score) < 2 || len(status) < 2 {
		excerpt := after
		if len(excerpt) > 120 {
			excerpt = excerpt[:120]
		}
		return "", fmt.Errorf("IP Fraud Risk 字段解析失败: %q", excerpt)
	}
	return score[1] + "%", nil
}

var (
	// reFraudScore 与 reFraudStatus 按字段名取值，不再依赖固定行号。
	//
	// 旧实现取 lines[4]/lines[5]：页面多一行空行、版式调整或字段顺序变化就会取错
	// 字段；取不到时又静默返回空串，把「解析失败」伪装成「这个 IP 没有风险」。
	// 兼容 JSON 形态（"score": "82"）与页面形态（Fraud Score: 82）。
	reFraudScore  = regexp.MustCompile(`(?i)(?:"?fraud[ _]?score"?|"?score"?)\D{0,16}(\d{1,3})`)
	reFraudStatus = regexp.MustCompile(`(?i)"?status"?\D{0,16}(low|medium|high)`)
)

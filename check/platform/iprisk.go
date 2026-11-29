package platform

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/metacubex/mihomo/common/convert"
	"github.com/Wenaixi/submatrix/utils"
)

func CheckIPRisk(httpClient *http.Client, ip string) (string, error) {
	// TODO: 增加 "https://www.abuseipdb.com/check/${LOCAL_IP}"
	req, err := http.NewRequest("GET", utils.JoinURL("https://scamalytics.com/ip", ip), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", convert.RandUserAgent())
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == 200 {
		// 读取响应内容
		limitReader := io.LimitReader(resp.Body, 64*1024)
		body, err := io.ReadAll(limitReader)
		if err != nil && err != io.EOF {
			return "", err
		}
		bodyStr := string(body)
		_, after, ok := strings.Cut(bodyStr, "IP Fraud Risk API")
		if !ok {
			return "", fmt.Errorf("未找到IP Fraud Risk API")
		}
		// 从 "IP Fraud Risk API" 后的内容开始
		contentAfterAPI := after
		// 按行分割
		lines := strings.Split(contentAfterAPI, "\n")

		if len(lines) < 7 {
			return "", fmt.Errorf("IP Fraud Risk API响应格式不正确")
		}
		var score, rist string
		{
			score = secondField(strings.TrimSpace(lines[4]))
			rist = secondField(strings.TrimSpace(lines[5]))
		}

		if score != "" && rist != "" {
			// return score + "%" + " " + rist, nil   // 如果要同时输出 rist
			return score + "%", nil
		}

	}
	return "", nil
}

// secondField 取 "key: "value"," 形式里冒号后的第二段，并剥掉引号与逗号。
//
// 不能直接 strings.Split(s, ":")[1]：页面格式稍有变化（维护页、错误页、
// 或字段名里没有冒号）时 Split 只返回 1 个元素，取 [1] 直接索引越界 panic。
// 这个 panic 会发生在检测 worker 内部，配合 worker 无 recover 会让整轮检测
// 永久挂死，所以这里必须返回空串而不是让调用方去承担越界风险。
func secondField(s string) string {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) < 2 {
		return ""
	}
	out := strings.ReplaceAll(parts[1], "\"", "")
	out = strings.ReplaceAll(out, ",", "")
	return strings.TrimSpace(out)
}

package platform

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/goccy/go-json"
)

// disneyEndpoints 用变量便于 httptest 替换三步端点。
var (
	disneyDeviceURL  = "https://disney.api.edge.bamgrid.com/devices"
	disneyTokenURL   = "https://disney.api.edge.bamgrid.com/token"
	disneyGraphQLURL = "https://disney.api.edge.bamgrid.com/graph/v1/device/graphql"
)

// disneyStatusGate 统一一小步的状态码口径：
// 429/5xx 回可重试错误，确定性 4xx 回普通失败结论，2xx 放行读正文。
func disneyStatusGate(step string, code int) error {
	if code >= 200 && code < 300 {
		return nil
	}
	return fmt.Errorf("disney %s: http status %d", step, code)
}

func CheckDisney(httpClient *http.Client) (bool, error) {
	// 定义常量
	const (
		cookie    = "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Atoken-exchange&latitude=0&longitude=0&platform=browser&subject_token=DISNEYASSERTION&subject_token_type=urn%3Abamtech%3Aparams%3Aoauth%3Atoken-type%3Adevice"
		assertion = `{"deviceFamily":"browser","applicationRuntime":"chrome","deviceProfile":"windows","attributes":{}}`
		authBear  = "Bearer ZGlzbmV5JmJyb3dzZXImMS4wLjA.Cu56AgSfBTDag5NiRA81oLHkDZfu5L3CKadnefEAY84"
		userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/123.0.0.0 Safari/537.36"
	)

	// 第一步：获取 assertion token
	req, cancel, err := newPlatformRequest("POST", disneyDeviceURL, strings.NewReader(assertion))
	if err != nil {
		return false, err
	}
	defer cancel()

	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", authBear)
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if err := disneyStatusGate("devices", resp.StatusCode); err != nil {
		if retryableStatus(resp.StatusCode) {
			return false, err
		}
		return false, nil
	}

	limitReader := io.LimitReader(resp.Body, 64*1024)

	body, err := io.ReadAll(limitReader)

	// 忽略 EOF 错误
	if err != nil && err != io.EOF {
		return false, err
	}

	var assertionResp map[string]any
	if err := json.Unmarshal(body, &assertionResp); err != nil {
		return false, err
	}

	assertionToken, ok := assertionResp["assertion"].(string)
	if !ok {
		return false, fmt.Errorf("无法获取 assertion token")
	}

	// 第二步：获取 access token
	tokenData := strings.Replace(cookie, "DISNEYASSERTION", assertionToken, 1)
	req, cancel2, err := newPlatformRequest("POST", disneyTokenURL, strings.NewReader(tokenData))
	if err != nil {
		return false, err
	}
	defer cancel2()

	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", authBear)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err = httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if err := disneyStatusGate("token", resp.StatusCode); err != nil {
		if retryableStatus(resp.StatusCode) {
			return false, err
		}
		return false, nil
	}

	limitReader = io.LimitReader(resp.Body, 64*1024)

	body, err = io.ReadAll(limitReader)
	// 忽略 EOF 错误
	if err != nil && err != io.EOF {
		return false, err
	}

	var tokenResp map[string]any
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return false, err
	}

	if errDesc, ok := tokenResp["error_description"].(string); ok && errDesc == "forbidden-location" {
		return false, nil
	}

	refreshToken, ok := tokenResp["refresh_token"].(string)
	if !ok {
		return false, nil
	}

	// 第三步：检查区域
	// 用结构体组装请求体，由 json.Marshal 转义，禁止字符串拼 token
	// （token 含引号/反斜杠时会打坏 JSON 或注入变量）。
	gqlBody, err := func() ([]byte, error) {
		type gqlVars struct {
			Input struct {
				RefreshToken string `json:"refreshToken"`
			} `json:"input"`
		}
		type gqlReq struct {
			Query     string  `json:"query"`
			Variables gqlVars `json:"variables"`
		}
		var v gqlVars
		v.Input.RefreshToken = refreshToken
		return json.Marshal(gqlReq{Query: "mutation refreshToken($input: RefreshTokenInput!) {refreshToken(refreshToken: $input) {activeSession {sessionId}}}", Variables: v})
	}()
	if err != nil {
		return false, err
	}

	req, cancel3, err := newPlatformRequest("POST", disneyGraphQLURL, bytes.NewReader(gqlBody))
	if err != nil {
		return false, err
	}
	defer cancel3()

	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", authBear)

	resp, err = httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if err := disneyStatusGate("graphql", resp.StatusCode); err != nil {
		if retryableStatus(resp.StatusCode) {
			return false, err
		}
		return false, nil
	}

	limitReader = io.LimitReader(resp.Body, 64*1024)

	body, err = io.ReadAll(limitReader)
	// 忽略 EOF 错误
	if err != nil && err != io.EOF {
		return false, err
	}

	var gqlResp map[string]any
	if err := json.Unmarshal(body, &gqlResp); err != nil {
		return false, err
	}

	// 检查区域信息
	extensions, ok := gqlResp["extensions"].(map[string]any)
	if !ok {
		return false, nil
	}

	sdk, ok := extensions["sdk"].(map[string]any)
	if !ok {
		return false, nil
	}

	session, ok := sdk["session"].(map[string]any)
	if !ok {
		return false, nil
	}

	inSupportedLocation, _ := session["inSupportedLocation"].(bool)

	return inSupportedLocation, nil
}
